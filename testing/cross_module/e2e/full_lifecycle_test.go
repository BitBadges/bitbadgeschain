//go:build test
// +build test

package e2e

import (
	"math"
	"sync"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/testing/invariants"
	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	managersplitterkeeper "github.com/bitbadges/bitbadgeschain/x/managersplitter/keeper"
	managersplittertypes "github.com/bitbadges/bitbadgeschain/x/managersplitter/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sendmanagerkeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	sendmanagertypes "github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func fullTimeRange() []*tokenizationtypes.UintRange {
	return []*tokenizationtypes.UintRange{
		{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)},
	}
}

func singleTokenRange(id uint64) []*tokenizationtypes.UintRange {
	return []*tokenizationtypes.UintRange{
		{Start: sdkmath.NewUint(id), End: sdkmath.NewUint(id)},
	}
}

var (
	sharedLifecycleOnce  sync.Once
	sharedLifecycleApp   *app.App
	sharedLifecycleCtx   sdk.Context
	sharedLifecycleAddrs []sdk.AccAddress
)

func setupLifecycleEnv(t *testing.T) (
	*app.App,
	sdk.Context,
	[]sdk.AccAddress,
	tokenizationtypes.MsgServer,
	gammtypes.MsgServer,
	sendmanagertypes.MsgServer,
	managersplittertypes.MsgServer,
) {
	t.Helper()
	sharedLifecycleOnce.Do(func() {
		bbApp := app.Setup(false)
		ctx := bbApp.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0).UTC()).WithBlockHeight(10)

		// Deterministic test addresses.
		addrs := make([]sdk.AccAddress, 4)
		for i := range addrs {
			b := make([]byte, 20)
			b[0] = 0xAA
			b[19] = byte(i + 1)
			addr := sdk.AccAddress(b)
			addrs[i] = addr
			acc := bbApp.AccountKeeper.NewAccountWithAddress(ctx, addr)
			bbApp.AccountKeeper.SetAccount(ctx, acc)
			// Fund with ubadge (9-decimal production baseline: 100_000 BADGE = 100_000e9 ubadge) and uatom.
			funds := sdk.NewCoins(
				sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(100_000_000_000_000)),
				sdk.NewCoin("uatom", sdkmath.NewInt(100_000_000_000)),
			)
			require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", funds))
			require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
		}

		sharedLifecycleApp = bbApp
		sharedLifecycleCtx = ctx
		sharedLifecycleAddrs = addrs
	})

	sharedLifecycleApp.PoolManagerKeeper.ResetCaches()
	ctx, _ := sharedLifecycleCtx.CacheContext()
	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithEventManager(sdk.NewEventManager())

	addrs := make([]sdk.AccAddress, len(sharedLifecycleAddrs))
	copy(addrs, sharedLifecycleAddrs)

	tokSrv := tokenizationkeeper.NewMsgServerImpl(sharedLifecycleApp.TokenizationKeeper)
	gammSrv := gammkeeper.NewMsgServerImpl(&sharedLifecycleApp.GammKeeper)
	sendSrv := sendmanagerkeeper.NewMsgServerImpl(sharedLifecycleApp.SendmanagerKeeper)
	splitSrv := managersplitterkeeper.NewMsgServerImpl(sharedLifecycleApp.ManagerSplitterKeeper)

	return sharedLifecycleApp, ctx, addrs, tokSrv, gammSrv, sendSrv, splitSrv
}

// TestCrossModuleBackedAndWrappedTokenToGammPoolLifecycle exercises the full
// cross-module lifecycle spanning x/tokenization (wrapped + backed paths),
// x/sendmanager, x/poolmanager, x/gamm, x/bank, and x/precisebank, asserting
// AssertAllCoreInvariants after every state transition.
func TestCrossModuleBackedAndWrappedTokenToGammPoolLifecycle(t *testing.T) {
	bbApp, ctx, addrs, tokSrv, gammSrv, sendSrv, _ := setupLifecycleEnv(t)
	alice, bob, charlie := addrs[0], addrs[1], addrs[2]
	opts := invariants.DefaultInvariantOptions(alice, bob, charlie)

	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// =========================================================================
	// PART A: Wrapped Token -> x/sendmanager -> GAMM Balancer Pool (Multi-Hop
	//         Swaps, JoinPool, ExitPool) -> DeleteCollection Rejection -> Unwrap
	// =========================================================================
	const wrapperDenomSuffix = "gold"
	wrapperAddr := tokenizationkeeper.MustGenerateWrapperPathAddress(wrapperDenomSuffix)

	createWrapResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:      alice.String(),
		CollectionId: sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds: []*tokenizationtypes.UintRange{
			{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
		},
		UpdateManager: true,
		Manager:       alice.String(),
		UpdateCollectionPermissions: true,
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{
			CanDeleteCollection: []*tokenizationtypes.ActionPermission{}, // empty = permitted
		},
		UpdateCollectionMetadata: true,
		CollectionMetadata: &tokenizationtypes.CollectionMetadata{
			Uri: "ipfs://wrapped-gold-lifecycle",
		},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint-all",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "All",
				InitiatedByListId: alice.String(),
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				ApprovalId:        "user-transfers",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
			},
			{
				ApprovalId:        "wrap-gold",
				FromListId:        "AllWithoutMint",
				ToListId:          wrapperAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
			{
				ApprovalId:        "unwrap-gold",
				FromListId:        wrapperAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			MaxSupplyPerId: sdkmath.NewUint(10_000),
		},
		CosmosCoinWrapperPathsToAdd: []*tokenizationtypes.CosmosCoinWrapperPathAddObject{
			{
				Denom: wrapperDenomSuffix,
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					// 100 wrapped bank units <-> 1 tokenization token of ID 1
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(100)},
					SideB: []*tokenizationtypes.Balance{
						{
							Amount:         sdkmath.NewUint(1),
							TokenIds:       singleTokenRange(1),
							OwnershipTimes: fullTimeRange(),
						},
					},
				},
			},
		},
	})
	require.NoError(t, err, "creating wrapped collection must succeed")
	wrapCollID := createWrapResp.CollectionId
	wrappedBankDenom := tokenizationkeeper.WrappedDenomPrefix + wrapCollID.String() + ":" + wrapperDenomSuffix
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A2: Mint 1,000 tokens of ID 1 to alice.
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: wrapCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        tokenizationtypes.MintAddress,
				ToAddresses: []string{alice.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(1_000), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
			},
		},
	})
	require.NoError(t, err, "minting wrapped collection tokens must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A3: Wrap 600 tokens -> 60,000 wrapped bank coins (`badges:{id}:gold`).
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: wrapCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        alice.String(),
				ToAddresses: []string{wrapperAddr},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(600), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "wrap-gold", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
				},
			},
		},
	})
	require.NoError(t, err, "wrapping tokenization tokens into bank coin must succeed")
	require.Equal(t, sdkmath.NewInt(60_000), bbApp.BankKeeper.GetBalance(ctx, alice, wrappedBankDenom).Amount)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A4: Route 20,000 wrapped coins from alice to bob via x/sendmanager.
	_, err = sendSrv.SendWithAliasRouting(ctx, &sendmanagertypes.MsgSendWithAliasRouting{
		FromAddress: alice.String(),
		ToAddress:   bob.String(),
		Amount:      sdk.NewCoins(sdk.NewCoin(wrappedBankDenom, sdkmath.NewInt(20_000))),
	})
	require.NoError(t, err, "routing wrapped coin via x/sendmanager must succeed")
	require.Equal(t, sdkmath.NewInt(40_000), bbApp.BankKeeper.GetBalance(ctx, alice, wrappedBankDenom).Amount)
	require.Equal(t, sdkmath.NewInt(20_000), bbApp.BankKeeper.GetBalance(ctx, bob, wrappedBankDenom).Amount)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A5: Create two GAMM Balancer pools:
	//   Pool 1: wrappedBankDenom / ubadge (0.3% swap fee)
	//   Pool 2: ubadge / uatom (0.2% swap fee)
	pool1Msg := balancer.NewMsgCreateBalancerPool(
		alice,
		balancer.PoolParams{
			SwapFee: sdkmath.LegacyNewDecWithPrec(3, 3), // 0.3%
			ExitFee: sdkmath.LegacyZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin(wrappedBankDenom, sdkmath.NewInt(30_000))},
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(30_000_000_000))},
		},
	)
	pool1ID, err := bbApp.PoolManagerKeeper.CreatePool(ctx, pool1Msg)
	require.NoError(t, err, "creating wrappedDenom/ubadge GAMM pool must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	pool2Msg := balancer.NewMsgCreateBalancerPool(
		alice,
		balancer.PoolParams{
			SwapFee: sdkmath.LegacyNewDecWithPrec(2, 3), // 0.2%
			ExitFee: sdkmath.LegacyZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(50_000_000_000))},
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin("uatom", sdkmath.NewInt(50_000_000))},
		},
	)
	pool2ID, err := bbApp.PoolManagerKeeper.CreatePool(ctx, pool2Msg)
	require.NoError(t, err, "creating ubadge/uatom GAMM pool must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A6: Multi-hop swap (wrappedBankDenom -> ubadge -> uatom) by bob.
	p1Before := invariants.SnapshotBalancerPool(t, bbApp, ctx, pool1ID)
	p2Before := invariants.SnapshotBalancerPool(t, bbApp, ctx, pool2ID)

	swapRes, err := gammSrv.SwapExactAmountIn(ctx, &gammtypes.MsgSwapExactAmountIn{
		Sender: bob.String(),
		Routes: []poolmanagertypes.SwapAmountInRoute{
			{PoolId: pool1ID, TokenOutDenom: appparams.BaseCoinUnit},
			{PoolId: pool2ID, TokenOutDenom: "uatom"},
		},
		TokenIn:           sdk.NewCoin(wrappedBankDenom, sdkmath.NewInt(5_000)),
		TokenOutMinAmount: sdkmath.NewInt(1),
	})
	require.NoError(t, err, "multi-hop swap wrapped -> ubadge -> uatom must succeed")
	require.True(t, swapRes.TokenOutAmount.IsPositive())

	invariants.AssertConstantProductNonDecreasing(t, p1Before, invariants.SnapshotBalancerPool(t, bbApp, ctx, pool1ID))
	invariants.AssertConstantProductNonDecreasing(t, p2Before, invariants.SnapshotBalancerPool(t, bbApp, ctx, pool2ID))
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Reverse multi-hop swap (uatom -> ubadge -> wrappedBankDenom) by charlie.
	p1Before = invariants.SnapshotBalancerPool(t, bbApp, ctx, pool1ID)
	p2Before = invariants.SnapshotBalancerPool(t, bbApp, ctx, pool2ID)

	revSwapRes, err := gammSrv.SwapExactAmountIn(ctx, &gammtypes.MsgSwapExactAmountIn{
		Sender: charlie.String(),
		Routes: []poolmanagertypes.SwapAmountInRoute{
			{PoolId: pool2ID, TokenOutDenom: appparams.BaseCoinUnit},
			{PoolId: pool1ID, TokenOutDenom: wrappedBankDenom},
		},
		TokenIn:           sdk.NewCoin("uatom", sdkmath.NewInt(2_000_000)),
		TokenOutMinAmount: sdkmath.NewInt(1),
	})
	require.NoError(t, err, "reverse multi-hop swap uatom -> ubadge -> wrapped must succeed")
	require.True(t, revSwapRes.TokenOutAmount.IsPositive())

	invariants.AssertConstantProductNonDecreasing(t, p1Before, invariants.SnapshotBalancerPool(t, bbApp, ctx, pool1ID))
	invariants.AssertConstantProductNonDecreasing(t, p2Before, invariants.SnapshotBalancerPool(t, bbApp, ctx, pool2ID))
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A7: Bob joins Pool 1, then exits half his LP shares.
	pool1, err := bbApp.GammKeeper.GetPoolAndPoke(ctx, pool1ID)
	require.NoError(t, err)
	joinShares := pool1.GetTotalShares().Quo(sdkmath.NewInt(20)) // 5% of pool
	_, err = gammSrv.JoinPool(ctx, &gammtypes.MsgJoinPool{
		Sender:         bob.String(),
		PoolId:         pool1ID,
		ShareOutAmount: joinShares,
		TokenInMaxs: sdk.NewCoins(
			sdk.NewCoin(wrappedBankDenom, sdkmath.NewInt(10_000)),
			sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(10_000_000_000)),
		),
	})
	require.NoError(t, err, "JoinPool with wrapped token must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	lpDenom := gammtypes.GetPoolShareDenom(pool1ID)
	bobLP := bbApp.BankKeeper.GetBalance(ctx, bob, lpDenom).Amount
	require.True(t, bobLP.Equal(joinShares))

	exitShares := bobLP.Quo(sdkmath.NewInt(2))
	_, err = gammSrv.ExitPool(ctx, &gammtypes.MsgExitPool{
		Sender:        bob.String(),
		PoolId:        pool1ID,
		ShareInAmount: exitShares,
		TokenOutMins:  sdk.NewCoins(),
	})
	require.NoError(t, err, "ExitPool with wrapped token must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A8: DeleteCollection MUST be rejected while wrapped supply is outstanding in pool & users.
	_, err = tokSrv.DeleteCollection(ctx, &tokenizationtypes.MsgDeleteCollection{
		Creator:      alice.String(),
		CollectionId: wrapCollID,
	})
	require.Error(t, err, "DeleteCollection must fail while wrapper escrow holds tokens")
	require.Contains(t, err.Error(), "still escrows tokens")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step A9: Alice unwraps 10,000 wrapped coins (= 100 tokens) back to tokenization.
	require.True(t, bbApp.BankKeeper.GetBalance(ctx, alice, wrappedBankDenom).Amount.GTE(sdkmath.NewInt(10_000)))
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: wrapCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        wrapperAddr,
				ToAddresses: []string{alice.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(100), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "unwrap-gold", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
				},
			},
		},
	})
	require.NoError(t, err, "unwrapping wrapped coins back to tokenization tokens must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// =========================================================================
	// PART B: Backed Token (CosmosCoinBackedPath) -> Unback -> User Transfers ->
	//         DeleteCollection Rejection -> Full Back -> SendManager -> DeleteCollection Success
	// =========================================================================
	backedDenom := appparams.BaseCoinUnit // 9-decimal ubadge
	createBackedResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:      alice.String(),
		CollectionId: sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds: singleTokenRange(1),
		UpdateManager: true,
		Manager:       alice.String(),
		UpdateCollectionPermissions: true,
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{
			CanDeleteCollection: []*tokenizationtypes.ActionPermission{}, // empty = permitted
		},
		UpdateCollectionMetadata: true,
		CollectionMetadata: &tokenizationtypes.CollectionMetadata{
			Uri: "ipfs://backed-ubadge-lifecycle",
		},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			CosmosCoinBackedPath: &tokenizationtypes.CosmosCoinBackedPathAddObject{
				Conversion: &tokenizationtypes.Conversion{
					// 1,000 ubadge <-> 1 backed token of ID 1
					SideA: &tokenizationtypes.ConversionSideAWithDenom{
						Amount: sdkmath.NewUint(1_000),
						Denom:  backedDenom,
					},
					SideB: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
					},
				},
			},
		},
	})
	require.NoError(t, err, "creating backed collection must succeed")
	backedCollID := createBackedResp.CollectionId
	backedColl, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, backedCollID)
	require.True(t, found)
	backedAddr := backedColl.Invariants.CosmosCoinBackedPath.Address

	// Configure backed deposit (unback), backed withdrawal (back), and user-to-user approvals.
	_, err = tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   alice.String(),
		CollectionId:              backedCollID,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "unback-ubadge",
				FromListId:        backedAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
			{
				ApprovalId:        "back-ubadge",
				FromListId:        "AllWithoutMint",
				ToListId:          backedAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
			{
				ApprovalId:        "backed-p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimeRange(),
				TokenIds:          singleTokenRange(1),
				OwnershipTimes:    fullTimeRange(),
			},
		},
	})
	require.NoError(t, err, "adding backed approvals must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step B2: Alice unbacks 500,000 ubadge -> mints 500 backed tokens.
	aliceUbadgeBefore := bbApp.BankKeeper.GetBalance(ctx, alice, backedDenom).Amount
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: backedCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        backedAddr,
				ToAddresses: []string{alice.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(500), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "unback-ubadge", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
				},
			},
		},
	})
	require.NoError(t, err, "unbacking ubadge into backed tokens must succeed")
	require.Equal(t, aliceUbadgeBefore.Sub(sdkmath.NewInt(500_000)), bbApp.BankKeeper.GetBalance(ctx, alice, backedDenom).Amount)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step B3: Alice transfers 200 backed tokens to bob.
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: backedCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        alice.String(),
				ToAddresses: []string{bob.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(200), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
			},
		},
	})
	require.NoError(t, err, "transferring backed tokens alice -> bob must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step B4: DeleteCollection MUST fail while backed tokens circulate.
	_, err = tokSrv.DeleteCollection(ctx, &tokenizationtypes.MsgDeleteCollection{
		Creator:      alice.String(),
		CollectionId: backedCollID,
	})
	require.Error(t, err, "DeleteCollection must fail while backed tokens are in circulation")
	require.Contains(t, err.Error(), "backed tokens are still in circulation")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step B5: Alice backs 300 tokens and Bob backs 200 tokens -> full redemption to 0 supply.
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice.String(),
		CollectionId: backedCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        alice.String(),
				ToAddresses: []string{backedAddr},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(300), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "back-ubadge", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
				},
			},
		},
	})
	require.NoError(t, err, "alice backing 300 tokens must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	bobUbadgeBeforeBack := bbApp.BankKeeper.GetBalance(ctx, bob, backedDenom).Amount
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      bob.String(),
		CollectionId: backedCollID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        bob.String(),
				ToAddresses: []string{backedAddr},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(200), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "back-ubadge", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
				},
			},
		},
	})
	require.NoError(t, err, "bob backing 200 tokens must succeed")
	require.Equal(t, bobUbadgeBeforeBack.Add(sdkmath.NewInt(200_000)), bbApp.BankKeeper.GetBalance(ctx, bob, backedDenom).Amount)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Route redeemed ubadge from bob -> charlie via x/sendmanager.
	_, err = sendSrv.SendWithAliasRouting(ctx, &sendmanagertypes.MsgSendWithAliasRouting{
		FromAddress: bob.String(),
		ToAddress:   charlie.String(),
		Amount:      sdk.NewCoins(sdk.NewCoin(backedDenom, sdkmath.NewInt(200_000))),
	})
	require.NoError(t, err, "routing redeemed ubadge via x/sendmanager must succeed")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step B6: Now that all backed tokens are redeemed, DeleteCollection MUST succeed.
	_, err = tokSrv.DeleteCollection(ctx, &tokenizationtypes.MsgDeleteCollection{
		Creator:      alice.String(),
		CollectionId: backedCollID,
	})
	require.NoError(t, err, "DeleteCollection must succeed once backed circulating supply is zero")
	_, found = bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, backedCollID)
	require.False(t, found, "deleted backed collection must be removed from store")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)
}

// TestCrossModuleManagerSplitterControlsTokenization verifies delegated role
// separation, rejection of role escalation, real transfer enforcement after
// approval updates, and safe DeleteManagerSplitter semantics across
// x/managersplitter and x/tokenization.
func TestCrossModuleManagerSplitterControlsTokenization(t *testing.T) {
	bbApp, ctx, addrs, tokSrv, _, _, splitSrv := setupLifecycleEnv(t)
	admin, metaUpdater, approvalUpdater, outsider := addrs[0], addrs[1], addrs[2], addrs[3]
	opts := invariants.DefaultInvariantOptions(admin, metaUpdater, approvalUpdater, outsider)

	// Step 1: Create ManagerSplitter with strictly separated roles.
	createSplitResp, err := splitSrv.CreateManagerSplitter(ctx, &managersplittertypes.MsgCreateManagerSplitter{
		Admin: admin.String(),
		Permissions: &managersplittertypes.ManagerSplitterPermissions{
			CanUpdateCollectionMetadata: &managersplittertypes.PermissionCriteria{
				ApprovedAddresses: []string{metaUpdater.String()},
			},
			CanUpdateCollectionApprovals: &managersplittertypes.PermissionCriteria{
				ApprovedAddresses: []string{approvalUpdater.String()},
			},
		},
	})
	require.NoError(t, err, "creating ManagerSplitter must succeed")
	splitterAddr := createSplitResp.Address
	require.NotEmpty(t, splitterAddr)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step 2: Create an x/tokenization collection whose Manager is the ManagerSplitter address.
	createCollResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             admin.String(),
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
		UpdateManager:       true,
		Manager:             splitterAddr,
		UpdateCollectionPermissions: true,
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata: true,
		CollectionMetadata: &tokenizationtypes.CollectionMetadata{
			Uri: "ipfs://initial-meta",
		},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint-initial",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "All",
				InitiatedByListId: admin.String(),
				TransferTimes:     fullTimeRange(),
				TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
				OwnershipTimes:    fullTimeRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	})
	require.NoError(t, err, "creating collection managed by ManagerSplitter must succeed")
	collID := createCollResp.CollectionId
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Mint 50 tokens of ID 1 to metaUpdater so we can test transfer approvals later.
	_, err = tokSrv.TransferTokens(ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      admin.String(),
		CollectionId: collID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        tokenizationtypes.MintAddress,
				ToAddresses: []string{metaUpdater.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(50), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
			},
		},
	})
	require.NoError(t, err)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step 3: metaUpdater CAN update collection metadata via ManagerSplitter.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               metaUpdater.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                  splitterAddr,
			CollectionId:             collID,
			UpdateCollectionMetadata: true,
			CollectionMetadata: &tokenizationtypes.CollectionMetadata{
				Uri: "ipfs://updated-by-meta-role",
			},
		},
	})
	require.NoError(t, err, "metadata updater must be allowed to update collection metadata")
	coll, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, collID)
	require.True(t, found)
	require.Equal(t, "ipfs://updated-by-meta-role", coll.CollectionMetadata.Uri)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step 4: Unauthorized role escalations MUST fail cleanly.
	// 4a. metaUpdater attempts to update approvals -> denied.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               metaUpdater.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                   splitterAddr,
			CollectionId:              collID,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*tokenizationtypes.CollectionApproval{},
		},
	})
	require.Error(t, err, "metadata updater must not be able to update approvals")
	require.Contains(t, err.Error(), "canUpdateCollectionApprovals")

	// 4b. approvalUpdater attempts to escalate to UpdateCollectionPermissions (admin-only) -> denied.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               approvalUpdater.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                     splitterAddr,
			CollectionId:                collID,
			UpdateCollectionPermissions: true,
			CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		},
	})
	require.Error(t, err, "approval updater must not be able to escalate to UpdateCollectionPermissions")
	require.Contains(t, err.Error(), "only admin")

	// 4c. approvalUpdater attempts to hijack collection manager -> denied.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               approvalUpdater.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:       splitterAddr,
			CollectionId:  collID,
			UpdateManager: true,
			Manager:       approvalUpdater.String(),
		},
	})
	require.Error(t, err, "approval updater must not be able to change collection manager")
	require.Contains(t, err.Error(), "canUpdateManager")

	// 4d. outsider attempts to update metadata -> denied.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               outsider.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                  splitterAddr,
			CollectionId:             collID,
			UpdateCollectionMetadata: true,
			CollectionMetadata:       &tokenizationtypes.CollectionMetadata{Uri: "ipfs://pwned"},
		},
	})
	require.Error(t, err, "outsider must not be able to update collection metadata")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step 5: Before approvalUpdater adds a p2p approval, transferring metaUpdater -> outsider fails.
	transferToOutsider := &tokenizationtypes.MsgTransferTokens{
		Creator:      metaUpdater.String(),
		CollectionId: collID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        metaUpdater.String(),
				ToAddresses: []string{outsider.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(10), TokenIds: singleTokenRange(1), OwnershipTimes: fullTimeRange()},
				},
			},
		},
	}
	_, err = tokSrv.TransferTokens(ctx, transferToOutsider)
	require.Error(t, err, "transfer must fail before approvalUpdater grants collection approval")

	// Step 6: approvalUpdater grants a capped collection approval (max 2 transfers, max 25 total amount).
	cappedCriteria := &tokenizationtypes.ApprovalCriteria{
		MaxNumTransfers: &tokenizationtypes.MaxNumTransfers{
			OverallMaxNumTransfers: sdkmath.NewUint(2),
			AmountTrackerId:        "capped-p2p-tracker",
		},
		ApprovalAmounts: &tokenizationtypes.ApprovalAmounts{
			OverallApprovalAmount: sdkmath.NewUint(25),
			AmountTrackerId:       "capped-p2p-tracker",
		},
	}
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               approvalUpdater.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                   splitterAddr,
			CollectionId:              collID,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*tokenizationtypes.CollectionApproval{
				{
					ApprovalId:        "p2p-capped",
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullTimeRange(),
					TokenIds:          singleTokenRange(1),
					OwnershipTimes:    fullTimeRange(),
					ApprovalCriteria:  cappedCriteria,
				},
			},
		},
	})
	require.NoError(t, err, "approval updater must be allowed to update collection approvals")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Execute 1st and 2nd transfers and verify ApprovalTracker monotonicity & cap adherence!
	trackerBefore := &tokenizationtypes.ApprovalTracker{
		NumTransfers:  sdkmath.ZeroUint(),
		Amounts:       []*tokenizationtypes.Balance{},
		LastUpdatedAt: sdkmath.ZeroUint(),
	}

	_, err = tokSrv.TransferTokens(ctx, transferToOutsider)
	require.NoError(t, err, "1st transfer after approvalUpdater update must succeed")
	trackerAfter1, found := bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
		ctx, collID, "", "p2p-capped", "capped-p2p-tracker", "collection", "overall", "",
	)
	require.True(t, found, "approval tracker must be persisted after 1st transfer")
	invariants.AssertApprovalTrackerMonotonicity(t, trackerBefore, &trackerAfter1, cappedCriteria)
	require.Equal(t, sdkmath.NewUint(1), trackerAfter1.NumTransfers)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	_, err = tokSrv.TransferTokens(ctx, transferToOutsider)
	require.NoError(t, err, "2nd transfer within MaxNumTransfers=2 must succeed")
	trackerAfter2, found := bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
		ctx, collID, "", "p2p-capped", "capped-p2p-tracker", "collection", "overall", "",
	)
	require.True(t, found)
	invariants.AssertApprovalTrackerMonotonicity(t, &trackerAfter1, &trackerAfter2, cappedCriteria)
	require.Equal(t, sdkmath.NewUint(2), trackerAfter2.NumTransfers)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// 3rd transfer MUST fail because MaxNumTransfers=2 is exhausted!
	_, err = tokSrv.TransferTokens(ctx, transferToOutsider)
	require.Error(t, err, "3rd transfer exceeding MaxNumTransfers=2 must be rejected")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// Step 7: Safe DeleteManagerSplitter behavior:
	// 7a. Non-admin cannot delete splitter.
	_, err = splitSrv.DeleteManagerSplitter(ctx, &managersplittertypes.MsgDeleteManagerSplitter{
		Admin:   outsider.String(),
		Address: splitterAddr,
	})
	require.Error(t, err, "non-admin must not be able to delete ManagerSplitter")

	// 7b. Even admin CANNOT delete splitter while it still manages a collection (prevents bricking collection!).
	_, err = splitSrv.DeleteManagerSplitter(ctx, &managersplittertypes.MsgDeleteManagerSplitter{
		Admin:   admin.String(),
		Address: splitterAddr,
	})
	require.Error(t, err, "deleting ManagerSplitter while managing a collection must be rejected")
	require.Contains(t, err.Error(), "transfer collection management")
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)

	// 7c. Admin transfers collection management away from splitterAddr -> admin.
	_, err = splitSrv.ExecuteUniversalUpdateCollection(ctx, &managersplittertypes.MsgExecuteUniversalUpdateCollection{
		Executor:               admin.String(),
		ManagerSplitterAddress: splitterAddr,
		UniversalUpdateCollectionMsg: &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:       splitterAddr,
			CollectionId:  collID,
			UpdateManager: true,
			Manager:       admin.String(),
		},
	})
	require.NoError(t, err, "admin transferring collection management away from splitter must succeed")

	// 7d. Now admin CAN safely delete the ManagerSplitter.
	_, err = splitSrv.DeleteManagerSplitter(ctx, &managersplittertypes.MsgDeleteManagerSplitter{
		Admin:   admin.String(),
		Address: splitterAddr,
	})
	require.NoError(t, err, "deleting ManagerSplitter after transferring management must succeed")
	_, found = bbApp.ManagerSplitterKeeper.GetManagerSplitterFromStore(ctx, splitterAddr)
	require.False(t, found, "deleted ManagerSplitter must be removed from store")

	// Verify collection is still healthy and directly manageable by admin.
	coll, found = bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, collID)
	require.True(t, found)
	require.Equal(t, admin.String(), coll.Manager)
	invariants.AssertAllCoreInvariants(t, bbApp, ctx, opts)
}
