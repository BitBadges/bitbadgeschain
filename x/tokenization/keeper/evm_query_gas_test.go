package keeper_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/evm/x/vm/statedb"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/tracing"
	"github.com/stretchr/testify/require"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func deployLargeStopContract(t *testing.T, app *bitbadgesapp.App, ctx sdk.Context, addr common.Address, codeSize int) {
	t.Helper()
	// Fill with JUMPDEST (0x5b) ending in STOP (0x00) so the bytecode is valid and non-empty.
	code := make([]byte, codeSize)
	for i := 0; i < len(code)-1; i++ {
		code[i] = 0x5b
	}
	code[len(code)-1] = 0x00

	setupCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	sdb := statedb.New(setupCtx, app.EVMKeeper, statedb.NewEmptyTxConfig())
	sdb.CreateAccount(addr)
	sdb.SetCode(addr, code, tracing.CodeChangeUnspecified)
	require.NoError(t, sdb.Commit())
	require.True(t, app.EVMKeeper.IsContract(setupCtx, addr))
}

func TestExecuteEVMQuery_IsolatedGasLimitReturnsErrorAndBillsParent(t *testing.T) {
	app := bitbadgesapp.Setup(false)
	ctx := app.BaseApp.NewContext(false)

	contractAddr := common.HexToAddress("0x000000000000000000000000000000000000beef")
	// 24 KiB contract: reading bytecode consumes >73,000 Cosmos KV gas, exceeding the 50,000 query limit.
	deployLargeStopContract(t, app, ctx, contractAddr, 24*1024)

	const queryGasLimit = uint64(50_000)
	queryCtx := ctx.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	gasBefore := queryCtx.GasMeter().GasConsumed()

	var (
		err      error
		panicked bool
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, err = app.TokenizationKeeper.ExecuteEVMQuery(queryCtx, contractAddr.Hex(), []byte{0x01, 0x02, 0x03, 0x04}, queryGasLimit)
	}()

	require.False(t, panicked, "ExecuteEVMQuery must not panic when isolated gas meter is exhausted")
	require.Error(t, err, "ExecuteEVMQuery must return an error when isolated gas meter is exhausted")
	require.GreaterOrEqual(t, queryCtx.GasMeter().GasConsumed()-gasBefore, queryGasLimit,
		"parent gas meter must still be charged the query gas limit")
}

func TestExecuteEVMQuery_IsolatedGasLimitAllowsApprovalFallback(t *testing.T) {
	app := bitbadgesapp.Setup(false)
	ctx := app.BaseApp.NewContext(false)

	contractAddr := common.HexToAddress("0x000000000000000000000000000000000000cafe")
	deployLargeStopContract(t, app, ctx, contractAddr, 24*1024)

	// Ensure test accounts exist.
	for _, addrStr := range []string{alice, bob} {
		addr := sdk.MustAccAddressFromBech32(addrStr)
		if app.AccountKeeper.GetAccount(ctx, addr) == nil {
			app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, addr))
		}
	}

	const queryGasLimit = uint64(50_000)
	msgServer := keeper.NewMsgServerImpl(app.TokenizationKeeper)

	createRes, err := msgServer.UniversalUpdateCollection(ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()), &types.MsgUniversalUpdateCollection{
		Creator:                   alice,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             GetFullUintRanges(),
		CollectionPermissions:     &types.CollectionPermissions{},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "failing-evm-query",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				Version:           sdkmath.ZeroUint(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					EvmQueryChallenges: []*types.EVMQueryChallenge{
						{
							ContractAddress: contractAddr.Hex(),
							Calldata:        "0x01020304",
							GasLimit:        sdkmath.NewUint(queryGasLimit),
						},
					},
				},
			},
			{
				ApprovalId:        "fallback-open",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				Version:           sdkmath.ZeroUint(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	})
	require.NoError(t, err)

	txCtx := ctx.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	gasBefore := txCtx.GasMeter().GasConsumed()

	var (
		transferErr error
		panicked    bool
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		_, transferErr = msgServer.TransferTokens(txCtx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: createRes.CollectionId,
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances: []*types.Balance{
						{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
							OwnershipTimes: GetFullUintRanges(),
						},
					},
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{
							ApprovalId:      "failing-evm-query",
							ApprovalLevel:   "collection",
							ApproverAddress: "",
							Version:         sdkmath.ZeroUint(),
						},
					},
				},
			},
		})
	}()

	require.False(t, panicked, "TransferTokens must not panic when an approval EVM query exhausts its isolated gas meter")
	require.NoError(t, transferErr, "TransferTokens should fall back to the subsequent valid approval")
	require.GreaterOrEqual(t, txCtx.GasMeter().GasConsumed()-gasBefore, queryGasLimit,
		"parent gas meter must include the failed approval EVM query gas")
}
