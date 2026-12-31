package app

import (
	"context"
	"encoding/json"
	"testing"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/evmbank"
	evmbanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// TestAppPreciseBankGRPCQueriesAndGenesisCompat verifies end-to-end wire
// compatibility on the full App:
//   - BaseApp GRPCQueryRouter routes /cosmos.evm.precisebank.v1.Query/Remainder
//     and /cosmos.evm.precisebank.v1.Query/FractionalBalance.
//   - Genesis JSON exports and re-imports cleanly under key "precisebank" with
//     {"balances":[...],"remainder":"..."}.
//   - Raw x/bank supply of the extended denom ("abadge") stays strictly zero.
func TestAppPreciseBankGRPCQueriesAndGenesisCompat(t *testing.T) {
	bbApp, ctx := setupSharedTestAppCtx()

	userAddr := sdk.AccAddress(newEVMAddress(t).Bytes())
	mintAmt := sdk.NewCoins(sdk.NewInt64Coin(evmbanktypes.ExtendedCoinDenom(), 300_000_000))
	require.NoError(t, bbApp.PreciseBankKeeper.MintCoins(ctx, evmtypes.ModuleName, mintAmt))
	require.NoError(t, bbApp.PreciseBankKeeper.SendCoinsFromModuleToAccount(ctx, evmtypes.ModuleName, userAddr, mintAmt))

	// Raw x/bank must never hold extended denom.
	require.True(t, bbApp.BankKeeper.GetSupply(ctx, evmbanktypes.ExtendedCoinDenom()).Amount.IsZero())

	// 1. ABCI gRPC query: /cosmos.evm.precisebank.v1.Query/Remainder
	remHandler := bbApp.GRPCQueryRouter().Route("/cosmos.evm.precisebank.v1.Query/Remainder")
	require.NotNil(t, remHandler, "GRPCQueryRouter must expose /cosmos.evm.precisebank.v1.Query/Remainder")
	remReqBytes, err := (&evmbanktypes.QueryRemainderRequest{}).Marshal()
	require.NoError(t, err)
	remAbciRes, err := remHandler(ctx, &abci.RequestQuery{
		Path: "/cosmos.evm.precisebank.v1.Query/Remainder",
		Data: remReqBytes,
	})
	require.NoError(t, err)
	var remRes evmbanktypes.QueryRemainderResponse
	require.NoError(t, remRes.Unmarshal(remAbciRes.Value))
	require.Equal(t, evmbanktypes.ExtendedCoinDenom(), remRes.Remainder.Denom)
	require.Equal(t, "700000000", remRes.Remainder.Amount.String())

	// 2. ABCI gRPC query: /cosmos.evm.precisebank.v1.Query/FractionalBalance
	fbHandler := bbApp.GRPCQueryRouter().Route("/cosmos.evm.precisebank.v1.Query/FractionalBalance")
	require.NotNil(t, fbHandler, "GRPCQueryRouter must expose /cosmos.evm.precisebank.v1.Query/FractionalBalance")
	fbReqBytes, err := (&evmbanktypes.QueryFractionalBalanceRequest{Address: userAddr.String()}).Marshal()
	require.NoError(t, err)
	fbAbciRes, err := fbHandler(ctx, &abci.RequestQuery{
		Path: "/cosmos.evm.precisebank.v1.Query/FractionalBalance",
		Data: fbReqBytes,
	})
	require.NoError(t, err)
	var fbRes evmbanktypes.QueryFractionalBalanceResponse
	require.NoError(t, fbRes.Unmarshal(fbAbciRes.Value))
	require.Equal(t, evmbanktypes.ExtendedCoinDenom(), fbRes.FractionalBalance.Denom)
	require.Equal(t, "300000000", fbRes.FractionalBalance.Amount.String())

	// 3. Hybrid query handler registered by Cosmos SDK GRPCQueryRouter.
	hybridRem := bbApp.GRPCQueryRouter().HybridHandlerByRequestName("cosmos.evm.precisebank.v1.QueryRemainderRequest")
	require.Len(t, hybridRem, 1)
	var hybridRemOut evmbanktypes.QueryRemainderResponse
	require.NoError(t, hybridRem[0](context.Context(ctx), &evmbanktypes.QueryRemainderRequest{}, &hybridRemOut))
	require.Equal(t, "700000000", hybridRemOut.Remainder.Amount.String())

	// 4. ModuleManager ExportGenesis -> Validate -> InitGenesis round-trip.
	rawExport := bbApp.ModuleManager.Modules[evmbanktypes.ModuleName].(evmbank.AppModule).ExportGenesis(ctx, bbApp.AppCodec())
	var rawMap map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rawExport, &rawMap))
	require.Contains(t, rawMap, "balances")
	require.Contains(t, rawMap, "remainder")

	var genState evmbanktypes.GenesisState
	bbApp.AppCodec().MustUnmarshalJSON(rawExport, &genState)
	require.NoError(t, genState.Validate())
	require.Equal(t, sdkmath.NewInt(700_000_000), genState.Remainder)
	require.Len(t, genState.Balances, 1)
	require.Equal(t, userAddr.String(), genState.Balances[0].Address)
	require.Equal(t, sdkmath.NewInt(300_000_000), genState.Balances[0].Amount)

	// Re-import into a fresh cache context after clearing precisebank store.
	reCtx, _ := ctx.CacheContext()
	bbApp.PreciseBankKeeper.DeleteFractionalBalance(reCtx, userAddr)
	bbApp.PreciseBankKeeper.DeleteRemainderAmount(reCtx)
	evmbank.InitGenesis(reCtx, bbApp.PreciseBankKeeper, bbApp.AccountKeeper, bbApp.BankKeeper, &genState)
	require.Equal(t, "300000000", bbApp.PreciseBankKeeper.GetFractionalBalance(reCtx, userAddr).String())
	require.Equal(t, "700000000", bbApp.PreciseBankKeeper.GetRemainderAmount(reCtx).String())
}
