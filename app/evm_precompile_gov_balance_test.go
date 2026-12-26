package app

import (
	"fmt"
	"math/big"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	cmn "github.com/cosmos/evm/precompiles/common"
	govprecompile "github.com/cosmos/evm/precompiles/gov"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
)

func TestEVMPrecompileGovModuleBalanceReconciliation(t *testing.T) {
	t.Run("sendmanager_send_to_gov", func(t *testing.T) {
		app := Setup(false)
		ctx := app.NewContext(false)
		require.NoError(t, app.EnableAllPrecompiles(ctx))

		denom := evmtypes.GetEVMCoinDenom()
		key, from := newFundedEVMAccount(t, app, ctx)
		fromAcc := sdk.AccAddress(from.Bytes())
		govAcc := authtypes.NewModuleAddress(govtypes.ModuleName)
		require.Len(t, govAcc, ethcommon.AddressLength)

		fromBefore := app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount
		govBefore := app.BankKeeper.GetBalance(ctx, govAcc, denom).Amount

		const amount = int64(1)
		msgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"%d"}]}`, govAcc.String(), denom, amount)
		input, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, msgJSON)
		require.NoError(t, err)

		precompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, app, from), precompileAddr, big.NewInt(0), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, app, 1, from, tx)
		require.Equal(t, uint32(0), res[0].Code, "tx failed: %s", res[0].Log)
		_ = ethLogs(t, res[0])

		ctx = app.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(res[0].GasUsed)), ubadgeToWeiFactor)
		wantFrom := fromBefore.Sub(sdkmath.NewInt(amount)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		wantGov := govBefore.Add(sdkmath.NewInt(amount))

		require.Equal(t, wantGov.String(), app.BankKeeper.GetBalance(ctx, govAcc, denom).Amount.String())
		require.Equal(t, wantFrom.String(), app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount.String())

		wantFromWei := new(big.Int).Mul(wantFrom.BigInt(), ubadgeToWeiFactor)
		evmRes, err := app.EVMKeeper.Balance(ctx, &evmtypes.QueryBalanceRequest{Address: from.Hex()})
		require.NoError(t, err)
		require.Equal(t, wantFromWei.String(), evmRes.Balance)
	})

	t.Run("gov_precompile_deposit", func(t *testing.T) {
		app := Setup(false)
		ctx := app.NewContext(false)
		require.NoError(t, app.EnableAllPrecompiles(ctx))

		denom := evmtypes.GetEVMCoinDenom()
		key, from := newFundedEVMAccount(t, app, ctx)
		fromAcc := sdk.AccAddress(from.Bytes())
		govAcc := authtypes.NewModuleAddress(govtypes.ModuleName)

		// Configure gov params to accept the chain's native EVM denom for deposits, matching mainnet.
		govParams, err := app.GovKeeper.Params.Get(ctx)
		require.NoError(t, err)
		govParams.MinDeposit = sdk.NewCoins(sdk.NewInt64Coin(denom, 10))
		require.NoError(t, app.GovKeeper.Params.Set(ctx, govParams))

		// Seed a deposit-period proposal directly in x/gov state.
		now := ctx.BlockTime()
		depositEnd := now.Add(24 * time.Hour)
		proposal, err := govv1.NewProposal(nil, 1, now, depositEnd, "", "title", "summary", fromAcc, false)
		require.NoError(t, err)
		require.NoError(t, app.GovKeeper.SetProposal(ctx, proposal))
		require.NoError(t, app.GovKeeper.ProposalID.Set(ctx, 2))

		fromBefore := app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount
		govBefore := app.BankKeeper.GetBalance(ctx, govAcc, denom).Amount

		const amount = int64(1)
		input, err := govprecompile.ABI.Pack(
			govprecompile.DepositMethod,
			from,
			uint64(1),
			[]cmn.Coin{{Denom: denom, Amount: big.NewInt(amount)}},
		)
		require.NoError(t, err)

		precompileAddr := ethcommon.HexToAddress(evmtypes.GovPrecompileAddress)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, app, from), precompileAddr, big.NewInt(0), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, app, 1, from, tx)
		require.Equal(t, uint32(0), res[0].Code, "tx failed: %s", res[0].Log)
		_ = ethLogs(t, res[0])

		ctx = app.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(res[0].GasUsed)), ubadgeToWeiFactor)
		wantFrom := fromBefore.Sub(sdkmath.NewInt(amount)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		wantGov := govBefore.Add(sdkmath.NewInt(amount))

		require.Equal(t, wantGov.String(), app.BankKeeper.GetBalance(ctx, govAcc, denom).Amount.String())
		require.Equal(t, wantFrom.String(), app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount.String())

		wantFromWei := new(big.Int).Mul(wantFrom.BigInt(), ubadgeToWeiFactor)
		evmRes, err := app.EVMKeeper.Balance(ctx, &evmtypes.QueryBalanceRequest{Address: from.Hex()})
		require.NoError(t, err)
		require.Equal(t, wantFromWei.String(), evmRes.Balance)
	})
}
