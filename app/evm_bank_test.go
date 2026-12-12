package app

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

// farFutureUnix keeps the vesting account locked for the whole test without
// reading the clock: 2100-01-01T00:00:00Z.
const farFutureUnix = int64(4102444800)

// TestEVMBankRespectsLockedCoins checks that on the 18-decimal chain (where
// x/vm uses x/bank directly without x/precisebank), vesting-locked abadge
// remains protected across EVM balance queries and SetBalance writes.
func TestEVMBankRespectsLockedCoins(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)

	denom := appparams.BaseCoinUnit
	require.Equal(t, denom, evmtypes.GetEVMCoinDenom())
	require.Equal(t, denom, evmtypes.GetEVMCoinExtendedDenom())

	evmAddr := newEVMAddress(t)
	addr := sdk.AccAddress(evmAddr.Bytes())

	total := sdkmath.NewInt(1_000_000_000_000)
	locked := sdkmath.NewInt(400_000_000_000)
	spendable := total.Sub(locked)

	vesting := sdk.NewCoins(sdk.NewCoin(denom, locked))
	base, ok := app.AccountKeeper.NewAccountWithAddress(ctx, addr).(*authtypes.BaseAccount)
	require.True(t, ok)
	acc, err := vestingtypes.NewDelayedVestingAccount(base, vesting, farFutureUnix)
	require.NoError(t, err)
	app.AccountKeeper.SetAccount(ctx, acc)

	funds := sdk.NewCoins(sdk.NewCoin(denom, total))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, "mint", funds))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
	require.Equal(t, locked.String(), app.BankKeeper.LockedCoins(ctx, addr).AmountOf(denom).String(),
		"precondition: funds are locked")

	// EVMKeeper.GetAccount reports spendable balance (excluding locked coins) to
	// StateDB, while EVMKeeper.GetBalance reports total balance.
	evmAcct := app.EVMKeeper.GetAccount(ctx, evmAddr)
	require.NotNil(t, evmAcct)
	require.Equal(t, spendable.BigInt().String(), evmAcct.Balance.ToBig().String(),
		"EVM StateDB account balance must exclude vesting-locked coins")
	require.Equal(t, total.BigInt().String(), app.EVMKeeper.GetBalance(ctx, evmAddr).ToBig().String(),
		"EVMKeeper.GetBalance must report total balance")

	// Spend 5_000_000_000 abadge from spendable balance: locked portion remains intact.
	newSpendable := spendable.SubRaw(5_000_000_000)
	require.NoError(t, app.EVMKeeper.SetBalanceWithLocked(ctx, evmAddr, uint256.MustFromBig(newSpendable.BigInt()), locked.BigInt()))
	require.Equal(t, total.SubRaw(5_000_000_000).String(), app.BankKeeper.GetBalance(ctx, addr, denom).Amount.String())
	require.Equal(t, locked.String(), app.BankKeeper.LockedCoins(ctx, addr).AmountOf(denom).String())
}

// TestEVMBurnDestroyedBalanceOnEVMModuleAccount verifies CHAIN-H3 on the
// 18-decimal chain: BurnDestroyedBalance (called during EIP-6780 SELFDESTRUCT)
// writes to and burns from the blocked evm module account via x/bank's
// UncheckedSetBalance + BurnCoins without failing on BlockedAddr, while
// strictly conserving total supply == sum(all account balances).
func TestEVMBurnDestroyedBalanceOnEVMModuleAccount(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)

	denom := appparams.BaseCoinUnit
	evmModuleAddr := authtypes.NewModuleAddress(evmtypes.ModuleName)
	require.True(t, app.BankKeeper.BlockedAddr(evmModuleAddr), "precondition: evm module account is blocked")
	require.True(t, app.BankKeeper.GetBalance(ctx, evmModuleAddr, denom).Amount.IsZero(),
		"precondition: evm module starts with zero balance")

	// Fund a contract account with 3.5 BADGE (in 18-decimal abadge) so total supply increases.
	contractEVM := newEVMAddress(t)
	contractAcc := sdk.AccAddress(contractEVM.Bytes())
	initialFund, ok := sdkmath.NewIntFromString("3500000000000000000")
	require.True(t, ok)
	require.NoError(t, app.BankKeeper.MintCoins(ctx, "mint", sdk.NewCoins(sdk.NewCoin(denom, initialFund))))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", contractAcc, sdk.NewCoins(sdk.NewCoin(denom, initialFund))))

	supplyBefore := app.BankKeeper.GetSupply(ctx, denom).Amount

	// Simulate SELFDESTRUCT destroying 1.25 BADGE: zero out/reduce contract balance via UncheckedSetBalance,
	// then call BurnDestroyedBalance on the blocked evm module account.
	destroyed, ok := sdkmath.NewIntFromString("1250000000000000000")
	require.True(t, ok)
	remaining := initialFund.Sub(destroyed)
	require.NoError(t, app.BankKeeper.UncheckedSetBalance(ctx, contractAcc, sdk.NewCoin(denom, remaining)))
	require.NoError(t, app.EVMKeeper.BurnDestroyedBalance(ctx, destroyed.BigInt()))

	require.True(t, app.BankKeeper.GetBalance(ctx, evmModuleAddr, denom).Amount.IsZero(),
		"evm module account balance must return to zero after BurnDestroyedBalance")
	require.Equal(t, supplyBefore.Sub(destroyed).String(), app.BankKeeper.GetSupply(ctx, denom).Amount.String(),
		"total supply must decrease by exact destroyed amount")

	// Also verify full remaining burn (2.25 BADGE) leaves supply == sum(all balances).
	require.NoError(t, app.BankKeeper.UncheckedSetBalance(ctx, contractAcc, sdk.NewCoin(denom, sdkmath.ZeroInt())))
	require.NoError(t, app.EVMKeeper.BurnDestroyedBalance(ctx, remaining.BigInt()))
	require.Equal(t, supplyBefore.Sub(initialFund).String(), app.BankKeeper.GetSupply(ctx, denom).Amount.String())

	// Full bank supply conservation invariant check.
	sum := sdkmath.ZeroInt()
	app.BankKeeper.IterateAllBalances(ctx, func(_ sdk.AccAddress, c sdk.Coin) bool {
		if c.Denom == denom {
			sum = sum.Add(c.Amount)
		}
		return false
	})
	require.Equal(t, app.BankKeeper.GetSupply(ctx, denom).Amount.String(), sum.String(),
		"total bank supply must exactly equal sum of all account balances")
}
