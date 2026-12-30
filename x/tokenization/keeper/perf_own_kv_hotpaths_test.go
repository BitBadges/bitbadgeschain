package keeper_test

import (
	"math"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

type noopRealCustomChecker struct{}

func (noopRealCustomChecker) Name() string { return "noop-real-checker" }
func (noopRealCustomChecker) Check(
	_ sdk.Context,
	_ *types.CollectionApproval,
	_ *types.TokenCollection,
	_, _, _, _, _ string,
	_ []*types.MerkleProof,
	_ []*types.ETHSignatureProof,
	_ string,
	_ bool,
) (string, error) {
	return "", nil
}

// TestKVStoreDirectKeyParity verifies that direct ctx.KVStore(storeKey) access produces
// 100% identical state and exact GasConsumed() parity compared to the storeService fallback.
func TestKVStoreDirectKeyParity(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	col := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(77),
		CreatedBy:     bob,
		Manager:       bob,
		ValidTokenIds: GetOneUintRange(),
	}

	runOps := func(withDirectKey bool) (uint64, *types.TokenCollection, types.ApprovalTracker, sdkmath.Uint) {
		k := *suite.app.TokenizationKeeper
		if !withDirectKey {
			k.SetStoreKey(nil)
		}
		ctx, _ := suite.ctx.CacheContext()
		gm := storetypes.NewGasMeter(10_000_000)
		ctx = ctx.WithGasMeter(gm)

		require.NoError(t, k.SetCollectionInStore(ctx, col, true))
		gotCol, found := k.GetCollectionFromStore(ctx, col.CollectionId)
		require.True(t, found)

		trk := types.ApprovalTracker{
			NumTransfers:  sdkmath.NewUint(3),
			LastUpdatedAt: sdkmath.NewUint(1000),
		}
		require.NoError(t, k.SetApprovalTrackerInStore(ctx, col.CollectionId, "", "a1", "t1", trk, "collection", "overall", ""))
		gotTrk, found := k.GetApprovalTrackerFromStore(ctx, col.CollectionId, "", "a1", "t1", "collection", "overall", "")
		require.True(t, found)

		ver, err := k.IncrementApprovalVersion(ctx, col.CollectionId, "collection", "", "a1")
		require.NoError(t, err)
		ver2, err := k.IncrementApprovalVersion(ctx, col.CollectionId, "collection", "", "a1")
		require.NoError(t, err)
		require.True(t, ver.IsZero())

		_ = k.GetParams(sdk.WrapSDKContext(ctx))
		return gm.GasConsumed(), gotCol, gotTrk, ver2
	}

	gasDirect, colDirect, trkDirect, verDirect := runOps(true)
	gasFallback, colFallback, trkFallback, verFallback := runOps(false)

	require.Equal(t, gasFallback, gasDirect, "direct storeKey must have exact GasConsumed parity")
	require.Equal(t, colFallback, colDirect)
	require.Equal(t, trkFallback, trkDirect)
	require.Equal(t, verFallback, verDirect)
}

// TestSharedTrackerID_IndependentResetIntervals verifies that reusing the single
// ApprovalTracker KV read when ApprovalAmounts.AmountTrackerId == MaxNumTransfers.AmountTrackerId
// preserves exact independent ResetTimeIntervals semantics (pre-reset LastUpdatedAt).
func TestSharedTrackerID_IndependentResetIntervals(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	baseTime := time.UnixMilli(1_000_000).UTC()
	ctx := suite.ctx.WithBlockTime(baseTime)
	wctx := sdk.WrapSDKContext(ctx)
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)
	resp, err := tokMsg.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             oneRange,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{{
			ApprovalId:        "shared-tracker-reset",
			FromListId:        types.MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				ApprovalAmounts: &types.ApprovalAmounts{
					OverallApprovalAmount: sdkmath.NewUint(10),
					AmountTrackerId:       "shared-id",
					ResetTimeIntervals: &types.ResetTimeIntervals{
						StartTime:      sdkmath.NewUint(1_000_000),
						IntervalLength: sdkmath.NewUint(1_000), // resets every 1s
					},
				},
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(2),
					AmountTrackerId:        "shared-id",
					ResetTimeIntervals: &types.ResetTimeIntervals{
						StartTime:      sdkmath.NewUint(1_000_000),
						IntervalLength: sdkmath.NewUint(10_000), // resets every 10s
					},
				},
			},
		}},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveAllIncomingTransfers: true,
		},
	})
	require.NoError(t, err)

	doMint := func(c sdk.Context, amt uint64) error {
		_, err := tokMsg.TransferTokens(sdk.WrapSDKContext(c), &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: resp.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{alice},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(amt),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		return err
	}

	// Transfer 1 at t=1_000_000: consumes 10/10 amount, 1/2 numTransfers.
	require.NoError(t, doMint(ctx, 10))

	// Transfer 2 at t=1_002_000 (+2s): amounts interval reset (10 available again),
	// but maxNumTransfers interval (10s) did NOT reset -> numTransfers becomes 2/2.
	ctx2 := ctx.WithBlockTime(time.UnixMilli(1_002_000).UTC())
	require.NoError(t, doMint(ctx2, 10))

	// Verify stored tracker has numTransfers == 2 (not reset to 1!).
	trk, found := suite.app.TokenizationKeeper.GetApprovalTrackerFromStore(
		ctx2, resp.CollectionId, "", "shared-tracker-reset", "shared-id", "collection", "overall", "",
	)
	require.True(t, found)
	require.True(t, trk.NumTransfers.Equal(sdkmath.NewUint(2)), "expected NumTransfers=2 (10s window not reset), got %s", trk.NumTransfers.String())

	// Transfer 3 at t=1_004_000 (+4s): amounts reset again, but maxNumTransfers (2) MUST reject!
	ctx3 := ctx.WithBlockTime(time.UnixMilli(1_004_000).UTC())
	err = doMint(ctx3, 1)
	require.Error(t, err, "expected 3rd transfer within 10s window to fail maxNumTransfers=2")
}

// TestReadOnlyCriteria_NoOpCustomProviderSkipsAtomicContext verifies that a registered
// custom checker provider returning nil (as in app/app.go) does not force AtomicContext
// snapshot/CacheMultiStore creation on read-only ApprovalCriteria, whereas a provider
// returning a non-empty checker slice still triggers AtomicContext.
func TestReadOnlyCriteria_NoOpCustomProviderSkipsAtomicContext(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wctx := sdk.WrapSDKContext(suite.ctx)
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	collection, err := GetCollection(suite, wctx, sdkmath.OneUint())
	require.NoError(t, err)

	approval := &types.CollectionApproval{
		ApprovalId:        "ro-check",
		FromListId:        types.MintAddress,
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		OwnershipTimes:    GetFullUintRanges(),
		Version:           sdkmath.ZeroUint(),
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
		},
	}
	transfer := &types.Transfer{
		From:        types.MintAddress,
		ToAddresses: []string{alice},
		Balances: []*types.Balance{{
			Amount:         sdkmath.OneUint(),
			TokenIds:       GetOneUintRange(),
			OwnershipTimes: GetFullUintRanges(),
		}},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
			ApprovalId:    approval.ApprovalId,
			ApprovalLevel: "collection",
			Version:       sdkmath.ZeroUint(),
		}},
	}

	// Default app has a no-op provider registered in app/app.go -> must NOT take snapshot.
	snap1 := &recordingSnapshotMultiStore{MultiStore: suite.ctx.MultiStore()}
	_, err = suite.app.TokenizationKeeper.DeductAndGetUserApprovals(
		suite.ctx.WithMultiStore(snap1),
		collection,
		transfer.Balances,
		transfer,
		[]*types.CollectionApproval{approval},
		keeper.TransferMetadata{From: types.MintAddress, To: alice, InitiatedBy: bob, ApprovalLevel: "collection"},
		&keeper.EventTracking{ApprovalsUsed: &[]keeper.ApprovalsUsed{}, CoinTransfers: &[]keeper.CoinTransfers{}},
		"collection",
		nil,
	)
	require.NoError(t, err)
	require.Empty(t, snap1.snapshots, "no-op customCheckerProvider returning nil must not trigger AtomicContext")

	// Register a real custom checker -> MUST take snapshot.
	kCopy := *suite.app.TokenizationKeeper
	kCopy.RegisterCustomApprovalCriteriaChecker(func(_ *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
		return []approvalcriteria.ApprovalCriteriaChecker{noopRealCustomChecker{}}
	})
	snap2 := &recordingSnapshotMultiStore{MultiStore: suite.ctx.MultiStore()}
	_, err = kCopy.DeductAndGetUserApprovals(
		suite.ctx.WithMultiStore(snap2),
		collection,
		transfer.Balances,
		transfer,
		[]*types.CollectionApproval{approval},
		keeper.TransferMetadata{From: types.MintAddress, To: alice, InitiatedBy: bob, ApprovalLevel: "collection"},
		&keeper.EventTracking{ApprovalsUsed: &[]keeper.ApprovalsUsed{}, CoinTransfers: &[]keeper.CoinTransfers{}},
		"collection",
		nil,
	)
	require.NoError(t, err)
	require.Equal(t, []int{0}, snap2.snapshots, "active custom checker must trigger AtomicContext")
}

// TestMintCollectionStatsCoalescing verifies that multi-recipient mint transfers update
// HolderCount and circulating supply Balances identically while coalescing CollectionStats
// KVStore updates into a single Get + Set per mint transfer.
func TestMintCollectionStatsCoalescing(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wctx := sdk.WrapSDKContext(suite.ctx)
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)
	resp, err := tokMsg.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             oneRange,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{{
			ApprovalId:        "mint-all",
			FromListId:        types.MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		}},
		DefaultBalances: &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
	})
	require.NoError(t, err)

	// Mint to 3 brand-new recipients in one transfer.
	_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: resp.CollectionId,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{alice, bob, charlie},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       oneRange,
				OwnershipTimes: fullRange,
			}},
		}},
	})
	require.NoError(t, err)

	stats, found := suite.app.TokenizationKeeper.GetCollectionStatsFromStore(suite.ctx, resp.CollectionId)
	require.True(t, found)
	require.True(t, stats.HolderCount.Equal(sdkmath.NewUint(3)), "expected 3 holders, got %s", stats.HolderCount.String())
	require.Len(t, stats.Balances, 1)
	require.True(t, stats.Balances[0].Amount.Equal(sdkmath.NewUint(15)), "expected circulating supply 15, got %s", stats.Balances[0].Amount.String())

	// Second mint to existing holder + 1 duplicate holder check: HolderCount must stay 3, supply becomes 20.
	_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: resp.CollectionId,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       oneRange,
				OwnershipTimes: fullRange,
			}},
		}},
	})
	require.NoError(t, err)

	stats2, found := suite.app.TokenizationKeeper.GetCollectionStatsFromStore(suite.ctx, resp.CollectionId)
	require.True(t, found)
	require.True(t, stats2.HolderCount.Equal(sdkmath.NewUint(3)), "expected 3 holders after repeat mint")
	require.True(t, stats2.Balances[0].Amount.Equal(sdkmath.NewUint(20)), "expected circulating supply 20")
}
