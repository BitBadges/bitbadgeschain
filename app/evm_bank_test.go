package app

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	precisebanktypes "github.com/cosmos/evm/contrib/x/precisebank/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

// farFutureUnix keeps the vesting account locked for the whole test without
// reading the clock: 2100-01-01T00:00:00Z.
const farFutureUnix = int64(4102444800)

// TestEVMBankKeeperRespectsLockedCoins checks the x/vm bank keeper on an
// account with vesting-locked funds: the locked amount is reported in
// extended units, a balance write only moves spendable funds, and a write
// that would reach into the locked portion is refused.
func TestEVMBankKeeperRespectsLockedCoins(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)
	bk := newEVMBankKeeper(app.PreciseBankKeeper)

	integerDenom := appparams.BaseCoinUnit
	extDenom := evmtypes.GetEVMCoinExtendedDenom()
	factor := sdkmath.NewIntFromBigInt(ubadgeToWeiFactor)

	addr := sdk.AccAddress(newEVMAddress(t).Bytes())
	const total, locked = int64(1_000), int64(400)
	vesting := sdk.NewCoins(sdk.NewCoin(integerDenom, sdkmath.NewInt(locked)))
	base, ok := app.AccountKeeper.NewAccountWithAddress(ctx, addr).(*authtypes.BaseAccount)
	require.True(t, ok)
	acc, err := vestingtypes.NewDelayedVestingAccount(base, vesting, farFutureUnix)
	require.NoError(t, err)
	app.AccountKeeper.SetAccount(ctx, acc)

	funds := sdk.NewCoins(sdk.NewCoin(integerDenom, sdkmath.NewInt(total)))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, "mint", funds))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
	require.Equal(t, sdkmath.NewInt(locked).String(),
		app.BankKeeper.LockedCoins(ctx, addr).AmountOf(integerDenom).String(), "precondition: funds are locked")

	// Locked coins come back scaled, under the EVM denom key x/vm reads.
	require.Equal(t, sdkmath.NewInt(locked).Mul(factor).String(),
		bk.LockedCoins(ctx, addr).AmountOf(integerDenom).String())

	// Spend 5 units: total 1000 -> 995, locked untouched.
	target := sdkmath.NewInt(total - 5).Mul(factor)
	require.NoError(t, bk.UncheckedSetBalance(ctx, addr, sdk.NewCoin(extDenom, target)))
	require.Equal(t, sdkmath.NewInt(total-5).String(), app.BankKeeper.GetBalance(ctx, addr, integerDenom).Amount.String())
	require.Equal(t, sdkmath.NewInt(locked).String(), app.BankKeeper.LockedCoins(ctx, addr).AmountOf(integerDenom).String())
	require.True(t, app.BankKeeper.GetAllBalances(ctx, addr).AmountOf(extDenom).IsZero())

	// A target below the locked amount would have to spend locked funds.
	require.Error(t, bk.UncheckedSetBalance(ctx, addr, sdk.NewCoin(extDenom, sdkmath.NewInt(locked-1).Mul(factor))))
	require.Equal(t, sdkmath.NewInt(total-5).String(), app.BankKeeper.GetBalance(ctx, addr, integerDenom).Amount.String(),
		"a refused write must not move anything")
}

// TestEVMBankKeeperUncheckedSetBalanceOnEVMModuleAccount verifies CHAIN-H3:
// UncheckedSetBalance on the blocked evm module account (e.g. during EIP-6780
// SELFDESTRUCT / BurnDestroyedBalance) mints/burns directly on evmtypes.ModuleName
// without failing on BlockedAddr, while strictly conserving total supply.
func TestEVMBankKeeperUncheckedSetBalanceOnEVMModuleAccount(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)
	bk := newEVMBankKeeper(app.PreciseBankKeeper)

	integerDenom := appparams.BaseCoinUnit
	extDenom := evmtypes.GetEVMCoinExtendedDenom()
	factor := precisebanktypes.ConversionFactor()
	evmModuleAddr := authtypes.NewModuleAddress(evmtypes.ModuleName)
	reserveAddr := authtypes.NewModuleAddress(precisebanktypes.ModuleName)
	require.True(t, app.BankKeeper.BlockedAddr(evmModuleAddr), "precondition: evm module account is blocked")

	// Effective extended-denom supply = (bank integer supply - precisebank reserve) * factor + sum(fractional balances).
	effectiveExtendedSupply := func() sdkmath.Int {
		intSupply := app.BankKeeper.GetSupply(ctx, integerDenom).Amount
		reserve := app.BankKeeper.GetBalance(ctx, reserveAddr, integerDenom).Amount
		fracSum := app.PreciseBankKeeper.GetTotalSumFractionalBalances(ctx)
		return intSupply.Sub(reserve).Mul(factor).Add(fracSum)
	}

	supplyBefore := effectiveExtendedSupply()
	intSupplyBefore := app.BankKeeper.GetSupply(ctx, integerDenom).Amount
	balBefore := app.PreciseBankKeeper.GetBalance(ctx, evmModuleAddr, extDenom).Amount
	require.True(t, balBefore.IsZero(), "precondition: evm module starts with zero balance")

	// 1. Positive delta (including fractional sub-ubadge wei): 3.5 ubadge in extended units.
	deltaUp := sdkmath.NewInt(3_500_000_000)
	require.NoError(t, bk.UncheckedSetBalance(ctx, evmModuleAddr, sdk.NewCoin(extDenom, deltaUp)))
	require.Equal(t, deltaUp.String(), app.PreciseBankKeeper.GetBalance(ctx, evmModuleAddr, extDenom).Amount.String())
	require.Equal(t, supplyBefore.Add(deltaUp).String(), effectiveExtendedSupply().String(),
		"total extended supply must increase by exact minted delta")

	// 2. Partial negative delta (burning 1.25 ubadge in extended units -> 2.25 ubadge remaining).
	targetMid := sdkmath.NewInt(2_250_000_000)
	require.NoError(t, bk.UncheckedSetBalance(ctx, evmModuleAddr, sdk.NewCoin(extDenom, targetMid)))
	require.Equal(t, targetMid.String(), app.PreciseBankKeeper.GetBalance(ctx, evmModuleAddr, extDenom).Amount.String())
	require.Equal(t, supplyBefore.Add(targetMid).String(), effectiveExtendedSupply().String(),
		"total extended supply must reflect exact burned delta")

	// 3. Full burn back to zero (simulating BurnDestroyedBalance on SELFDESTRUCT).
	require.NoError(t, bk.UncheckedSetBalance(ctx, evmModuleAddr, sdk.NewCoin(extDenom, sdkmath.ZeroInt())))
	require.True(t, app.PreciseBankKeeper.GetBalance(ctx, evmModuleAddr, extDenom).Amount.IsZero())
	require.Equal(t, supplyBefore.String(), effectiveExtendedSupply().String(),
		"burning back to zero must restore exact initial extended supply")
	require.Equal(t, intSupplyBefore.String(), app.BankKeeper.GetSupply(ctx, integerDenom).Amount.String(),
		"burning back to zero must restore exact initial integer bank supply")
	require.True(t, app.PreciseBankKeeper.GetTotalSumFractionalBalances(ctx).IsZero(),
		"no residual fractional balance may remain after burning back to zero")
}
