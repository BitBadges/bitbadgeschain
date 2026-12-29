package keeper_test

import (
	"fmt"
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// refHandleAutoDeletions is a verbatim reference copy of the pre-optimization
// HandleAutoDeletions loop used to verify exact state AND exact GasMeter parity.
func refHandleAutoDeletions(
	k *keeper.Keeper,
	ctx sdk.Context,
	collection *types.TokenCollection,
	fromUserBalance *types.UserBalanceStore,
	toUserBalance *types.UserBalanceStore,
	approvalsUsed []keeper.ApprovalsUsed,
) (*types.UserBalanceStore, *types.UserBalanceStore, error) {
	isDeleteAfterOneUse := func(autoDeletionOptions *types.AutoDeletionOptions) bool {
		if autoDeletionOptions == nil {
			return false
		}
		return autoDeletionOptions.AfterOneUse
	}
	isDeleteAfterOverallMaxNumTransfers := func(
		autoDeletionOptions *types.AutoDeletionOptions,
		maxNum *types.MaxNumTransfers,
		approvalUsed keeper.ApprovalsUsed,
	) bool {
		if autoDeletionOptions == nil || !autoDeletionOptions.AfterOverallMaxNumTransfers {
			return false
		}
		if maxNum == nil || maxNum.OverallMaxNumTransfers.IsNil() || maxNum.OverallMaxNumTransfers.IsZero() {
			return false
		}
		if maxNum.AmountTrackerId == "" {
			return false
		}
		trackerDetails, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
			ctx,
			collection.CollectionId,
			approvalUsed.ApproverAddress,
			approvalUsed.ApprovalId,
			maxNum.AmountTrackerId,
			approvalUsed.ApprovalLevel,
			"overall",
			"",
			maxNum.ResetTimeIntervals,
			true,
		)
		if err != nil {
			return false
		}
		return trackerDetails.NumTransfers.GTE(maxNum.OverallMaxNumTransfers)
	}

	for _, approvalUsed := range approvalsUsed {
		switch approvalUsed.ApprovalLevel {
		case "incoming":
			newIncomingApprovals := []*types.UserIncomingApproval{}
			for _, incomingApproval := range toUserBalance.IncomingApprovals {
				if incomingApproval.ApprovalId != approvalUsed.ApprovalId {
					newIncomingApprovals = append(newIncomingApprovals, incomingApproval)
				} else {
					shouldDelete := false
					if incomingApproval.ApprovalCriteria != nil && incomingApproval.ApprovalCriteria.AutoDeletionOptions != nil {
						shouldDelete = isDeleteAfterOneUse(incomingApproval.ApprovalCriteria.AutoDeletionOptions)
					}
					if !shouldDelete && incomingApproval.ApprovalCriteria != nil {
						shouldDelete = isDeleteAfterOverallMaxNumTransfers(incomingApproval.ApprovalCriteria.AutoDeletionOptions, incomingApproval.ApprovalCriteria.MaxNumTransfers, approvalUsed)
					}
					if !shouldDelete {
						newIncomingApprovals = append(newIncomingApprovals, incomingApproval)
					}
				}
			}
			toUserBalance.IncomingApprovals = newIncomingApprovals
		case "outgoing":
			newOutgoingApprovals := []*types.UserOutgoingApproval{}
			for _, outgoingApproval := range fromUserBalance.OutgoingApprovals {
				if outgoingApproval.ApprovalId != approvalUsed.ApprovalId {
					newOutgoingApprovals = append(newOutgoingApprovals, outgoingApproval)
				} else {
					shouldDelete := false
					if outgoingApproval.ApprovalCriteria != nil && outgoingApproval.ApprovalCriteria.AutoDeletionOptions != nil {
						shouldDelete = isDeleteAfterOneUse(outgoingApproval.ApprovalCriteria.AutoDeletionOptions)
					}
					if !shouldDelete && outgoingApproval.ApprovalCriteria != nil {
						shouldDelete = isDeleteAfterOverallMaxNumTransfers(outgoingApproval.ApprovalCriteria.AutoDeletionOptions, outgoingApproval.ApprovalCriteria.MaxNumTransfers, approvalUsed)
					}
					if !shouldDelete {
						newOutgoingApprovals = append(newOutgoingApprovals, outgoingApproval)
					}
				}
			}
			fromUserBalance.OutgoingApprovals = newOutgoingApprovals
		case "collection":
			newCollectionApprovals := []*types.CollectionApproval{}
			edited := false
			for _, collectionApproval := range collection.CollectionApprovals {
				if collectionApproval.ApprovalId != approvalUsed.ApprovalId {
					newCollectionApprovals = append(newCollectionApprovals, collectionApproval)
				} else {
					shouldDelete := false
					if collectionApproval.ApprovalCriteria != nil && collectionApproval.ApprovalCriteria.AutoDeletionOptions != nil {
						shouldDelete = isDeleteAfterOneUse(collectionApproval.ApprovalCriteria.AutoDeletionOptions)
					}
					if !shouldDelete && collectionApproval.ApprovalCriteria != nil {
						shouldDelete = isDeleteAfterOverallMaxNumTransfers(collectionApproval.ApprovalCriteria.AutoDeletionOptions, collectionApproval.ApprovalCriteria.MaxNumTransfers, approvalUsed)
					}
					if !shouldDelete {
						newCollectionApprovals = append(newCollectionApprovals, collectionApproval)
					} else {
						edited = true
					}
				}
			}
			collection.CollectionApprovals = newCollectionApprovals
			if edited {
				if err := k.SetCollectionInStore(ctx, collection, false); err != nil {
					return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
				}
			}
		}
	}

	return fromUserBalance, toUserBalance, nil
}

// TestHandleAutoDeletions_GasAndStateParity verifies 100% identical state AND
// exact ctx.GasMeter().GasConsumed() parity across incoming, outgoing, and
// collection auto-deletions (including AfterOneUse, AfterOverallMaxNumTransfers
// KVStore tracker reads, multiple SetCollectionInStore writes, duplicate
// approvalsUsed entries, and nil/empty approval slices).
func TestHandleAutoDeletions_GasAndStateParity(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	baseCtx := suite.ctx
	wctx := sdk.WrapSDKContext(baseCtx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	collectionId := sdkmath.NewUint(1)
	k := suite.app.TokenizationKeeper

	// Seed approval trackers with varying NumTransfers so some hit threshold and some don't.
	for i := 0; i < 12; i++ {
		for _, lvl := range []string{"collection", "outgoing", "incoming"} {
			approver := ""
			if lvl == "outgoing" {
				approver = bob
			} else if lvl == "incoming" {
				approver = alice
			}
			require.NoError(t, k.SetApprovalTrackerInStore(
				baseCtx,
				collectionId,
				approver,
				fmt.Sprintf("%s-%d", lvl, i),
				fmt.Sprintf("trk-%d", i),
				types.ApprovalTracker{
					NumTransfers:  sdkmath.NewUint(uint64(i % 4)),
					LastUpdatedAt: sdkmath.NewUint(uint64(baseCtx.BlockTime().UnixMilli())),
				},
				lvl,
				"overall",
				"",
			))
		}
	}

	rng := rand.New(rand.NewSource(20261229))
	fullRanges := GetFullUintRanges()

	for trial := 0; trial < 40; trial++ {
		colOrig, found := k.GetCollectionFromStore(baseCtx, collectionId)
		require.True(t, found)

		nCol := rng.Intn(12)
		nOut := rng.Intn(12)
		nIn := rng.Intn(12)

		colApprovals := make([]*types.CollectionApproval, nCol)
		for i := 0; i < nCol; i++ {
			mode := rng.Intn(5)
			var crit *types.ApprovalCriteria
			switch mode {
			case 0:
				crit = nil
			case 1:
				crit = &types.ApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true}}
			case 2:
				crit = &types.ApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOverallMaxNumTransfers: true},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(2),
						AmountTrackerId:        fmt.Sprintf("trk-%d", i),
					},
				}
			case 3:
				crit = &types.ApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: false, AfterOverallMaxNumTransfers: true},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10), // won't delete, still reads tracker!
						AmountTrackerId:        fmt.Sprintf("trk-%d", i),
					},
				}
			case 4:
				crit = &types.ApprovalCriteria{}
			}
			colApprovals[i] = &types.CollectionApproval{
				FromListId:        "All",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        fmt.Sprintf("collection-%d", i),
				Version:           sdkmath.NewUint(0),
				ApprovalCriteria:  crit,
			}
		}

		outApprovals := make([]*types.UserOutgoingApproval, nOut)
		for i := 0; i < nOut; i++ {
			mode := rng.Intn(4)
			var crit *types.OutgoingApprovalCriteria
			switch mode {
			case 0:
				crit = nil
			case 1:
				crit = &types.OutgoingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true}}
			case 2:
				crit = &types.OutgoingApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOverallMaxNumTransfers: true},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(2),
						AmountTrackerId:        fmt.Sprintf("trk-%d", i),
					},
				}
			case 3:
				crit = &types.OutgoingApprovalCriteria{}
			}
			outApprovals[i] = &types.UserOutgoingApproval{
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        fmt.Sprintf("outgoing-%d", i),
				ApprovalCriteria:  crit,
			}
		}

		inApprovals := make([]*types.UserIncomingApproval, nIn)
		for i := 0; i < nIn; i++ {
			mode := rng.Intn(4)
			var crit *types.IncomingApprovalCriteria
			switch mode {
			case 0:
				crit = nil
			case 1:
				crit = &types.IncomingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true}}
			case 2:
				crit = &types.IncomingApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOverallMaxNumTransfers: true},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(2),
						AmountTrackerId:        fmt.Sprintf("trk-%d", i),
					},
				}
			case 3:
				crit = &types.IncomingApprovalCriteria{}
			}
			inApprovals[i] = &types.UserIncomingApproval{
				FromListId:        "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        fmt.Sprintf("incoming-%d", i),
				ApprovalCriteria:  crit,
			}
		}

		// Build approvalsUsed with possible duplicates and missing IDs
		nUsed := rng.Intn(18)
		used := make([]keeper.ApprovalsUsed, nUsed)
		levels := []string{"collection", "outgoing", "incoming"}
		for i := 0; i < nUsed; i++ {
			lvl := levels[rng.Intn(len(levels))]
			approver := ""
			if lvl == "outgoing" {
				approver = bob
			} else if lvl == "incoming" {
				approver = alice
			}
			used[i] = keeper.ApprovalsUsed{
				ApprovalId:      fmt.Sprintf("%s-%d", lvl, rng.Intn(14)),
				ApprovalLevel:   lvl,
				ApproverAddress: approver,
			}
		}

		// Run reference on isolated CacheContext with fresh GasMeter
		refCtx, _ := baseCtx.CacheContext()
		refCtx = refCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		refCol := *colOrig
		refCol.CollectionApprovals = append([]*types.CollectionApproval(nil), colApprovals...)
		refFrom := &types.UserBalanceStore{OutgoingApprovals: append([]*types.UserOutgoingApproval(nil), outApprovals...)}
		refTo := &types.UserBalanceStore{IncomingApprovals: append([]*types.UserIncomingApproval(nil), inApprovals...)}
		wantFrom, wantTo, wantErr := refHandleAutoDeletions(k, refCtx, &refCol, refFrom, refTo, used)
		wantGas := refCtx.GasMeter().GasConsumed()

		// Run live implementation on identical isolated CacheContext with fresh GasMeter
		liveCtx, _ := baseCtx.CacheContext()
		liveCtx = liveCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		liveCol := *colOrig
		liveCol.CollectionApprovals = append([]*types.CollectionApproval(nil), colApprovals...)
		liveFrom := &types.UserBalanceStore{OutgoingApprovals: append([]*types.UserOutgoingApproval(nil), outApprovals...)}
		liveTo := &types.UserBalanceStore{IncomingApprovals: append([]*types.UserIncomingApproval(nil), inApprovals...)}
		gotFrom, gotTo, gotErr := k.HandleAutoDeletions(liveCtx, &liveCol, liveFrom, liveTo, used)
		gotGas := liveCtx.GasMeter().GasConsumed()

		require.Equal(t, wantErr, gotErr, "trial %d error mismatch", trial)
		require.Equal(t, wantGas, gotGas, "trial %d GasConsumed mismatch! want=%d got=%d", trial, wantGas, gotGas)
		require.Equal(t, refCol.CollectionApprovals, liveCol.CollectionApprovals, "trial %d collection approvals mismatch", trial)
		require.Equal(t, wantFrom.OutgoingApprovals, gotFrom.OutgoingApprovals, "trial %d outgoing approvals mismatch", trial)
		require.Equal(t, wantTo.IncomingApprovals, gotTo.IncomingApprovals, "trial %d incoming approvals mismatch", trial)

		// Also verify persisted collection in KVStore matches byte-for-byte
		refStored, refFound := k.GetCollectionFromStore(refCtx, collectionId)
		liveStored, liveFound := k.GetCollectionFromStore(liveCtx, collectionId)
		require.Equal(t, refFound, liveFound, "trial %d stored found mismatch", trial)
		require.Equal(t, refStored.CollectionApprovals, liveStored.CollectionApprovals, "trial %d stored collection approvals mismatch", trial)
	}

	// Explicit duplicate ApprovalId edge case across all 3 levels (including K=1 and K>1)
	t.Run("duplicate_approval_ids_and_nil_slices", func(t *testing.T) {
		colOrig, found := k.GetCollectionFromStore(baseCtx, collectionId)
		require.True(t, found)

		dupOut := []*types.UserOutgoingApproval{
			{ApprovalId: "dup", ApprovalCriteria: &types.OutgoingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: false}}},
			{ApprovalId: "dup", ApprovalCriteria: &types.OutgoingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true}}},
			{ApprovalId: "keep"},
		}
		dupIn := []*types.UserIncomingApproval{
			{ApprovalId: "dup", ApprovalCriteria: &types.IncomingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true}}},
			{ApprovalId: "dup", ApprovalCriteria: &types.IncomingApprovalCriteria{AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: false}}},
		}
		used := []keeper.ApprovalsUsed{
			{ApprovalId: "dup", ApprovalLevel: "outgoing", ApproverAddress: bob},
			{ApprovalId: "dup", ApprovalLevel: "outgoing", ApproverAddress: bob},
			{ApprovalId: "dup", ApprovalLevel: "incoming", ApproverAddress: alice},
			{ApprovalId: "dup", ApprovalLevel: "incoming", ApproverAddress: alice},
			{ApprovalId: "missing", ApprovalLevel: "collection"},
		}

		refCtx, _ := baseCtx.CacheContext()
		refCtx = refCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		refCol := *colOrig
		refCol.CollectionApprovals = nil
		refFrom := &types.UserBalanceStore{OutgoingApprovals: append([]*types.UserOutgoingApproval(nil), dupOut...)}
		refTo := &types.UserBalanceStore{IncomingApprovals: append([]*types.UserIncomingApproval(nil), dupIn...)}
		wantFrom, wantTo, wantErr := refHandleAutoDeletions(k, refCtx, &refCol, refFrom, refTo, used)

		liveCtx, _ := baseCtx.CacheContext()
		liveCtx = liveCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		liveCol := *colOrig
		liveCol.CollectionApprovals = nil
		liveFrom := &types.UserBalanceStore{OutgoingApprovals: append([]*types.UserOutgoingApproval(nil), dupOut...)}
		liveTo := &types.UserBalanceStore{IncomingApprovals: append([]*types.UserIncomingApproval(nil), dupIn...)}
		gotFrom, gotTo, gotErr := k.HandleAutoDeletions(liveCtx, &liveCol, liveFrom, liveTo, used)

		require.Equal(t, wantErr, gotErr)
		require.Equal(t, refCtx.GasMeter().GasConsumed(), liveCtx.GasMeter().GasConsumed())
		require.Equal(t, refCol.CollectionApprovals, liveCol.CollectionApprovals)
		require.Equal(t, wantFrom.OutgoingApprovals, gotFrom.OutgoingApprovals)
		require.Equal(t, wantTo.IncomingApprovals, gotTo.IncomingApprovals)
	})

	// Explicit duplicate ApprovalId at collection level:
	// - First "dup-col" deletes via AfterOneUse (triggers SetCollectionInStore #1)
	// - Second "dup-col" stays retained via AfterOverallMaxNumTransfers (reads KVStore tracker on every use!)
	// - "seq-del" deletes on a later approvalsUsed entry (triggers SetCollectionInStore #2 with updated slice)
	t.Run("collection_level_duplicate_approval_ids_and_sequential_writes", func(t *testing.T) {
		colOrig, found := k.GetCollectionFromStore(baseCtx, collectionId)
		require.True(t, found)

		// Seed tracker for dup-col below threshold so it performs a KVStore read without deleting
		require.NoError(t, k.SetApprovalTrackerInStore(
			baseCtx,
			collectionId,
			"",
			"dup-col",
			"trk-dup-col",
			types.ApprovalTracker{
				NumTransfers:  sdkmath.NewUint(1),
				LastUpdatedAt: sdkmath.NewUint(uint64(baseCtx.BlockTime().UnixMilli())),
			},
			"collection",
			"overall",
			"",
		))

		dupCols := []*types.CollectionApproval{
			{
				FromListId:        "All",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        "dup-col",
				Version:           sdkmath.NewUint(0),
				ApprovalCriteria: &types.ApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true},
				},
			},
			{
				FromListId:        "All",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        "dup-col",
				Version:           sdkmath.NewUint(0),
				ApprovalCriteria: &types.ApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOverallMaxNumTransfers: true},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(5), // > 1 -> retained, reads tracker each time
						AmountTrackerId:        "trk-dup-col",
					},
				},
			},
			{
				FromListId:        "All",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        "seq-del",
				Version:           sdkmath.NewUint(0),
				ApprovalCriteria: &types.ApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true},
				},
			},
			{
				FromListId:        "All",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges,
				TokenIds:          fullRanges,
				OwnershipTimes:    fullRanges,
				ApprovalId:        "keep-col",
				Version:           sdkmath.NewUint(0),
			},
		}

		used := []keeper.ApprovalsUsed{
			{ApprovalId: "dup-col", ApprovalLevel: "collection"}, // deletes first dup-col (SetCollectionInStore #1), reads tracker for second dup-col
			{ApprovalId: "dup-col", ApprovalLevel: "collection"}, // first already deleted; reads tracker for second dup-col again (no store write)
			{ApprovalId: "seq-del", ApprovalLevel: "collection"}, // deletes seq-del (SetCollectionInStore #2)
			{ApprovalId: "dup-col", ApprovalLevel: "collection"}, // reads tracker for second dup-col a third time
		}

		refCtx, _ := baseCtx.CacheContext()
		refCtx = refCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		refCol := *colOrig
		refCol.CollectionApprovals = append([]*types.CollectionApproval(nil), dupCols...)
		refFrom := &types.UserBalanceStore{}
		refTo := &types.UserBalanceStore{}
		wantFrom, wantTo, wantErr := refHandleAutoDeletions(k, refCtx, &refCol, refFrom, refTo, used)

		liveCtx, _ := baseCtx.CacheContext()
		liveCtx = liveCtx.WithGasMeter(storetypes.NewGasMeter(100_000_000))
		liveCol := *colOrig
		liveCol.CollectionApprovals = append([]*types.CollectionApproval(nil), dupCols...)
		liveFrom := &types.UserBalanceStore{}
		liveTo := &types.UserBalanceStore{}
		gotFrom, gotTo, gotErr := k.HandleAutoDeletions(liveCtx, &liveCol, liveFrom, liveTo, used)

		require.NoError(t, wantErr)
		require.NoError(t, gotErr)
		require.Equal(t, refCtx.GasMeter().GasConsumed(), liveCtx.GasMeter().GasConsumed(), "exact GasConsumed parity")
		require.Greater(t, liveCtx.GasMeter().GasConsumed(), uint64(0))
		require.Equal(t, refCol.CollectionApprovals, liveCol.CollectionApprovals)
		require.Len(t, liveCol.CollectionApprovals, 2)
		require.Equal(t, "dup-col", liveCol.CollectionApprovals[0].ApprovalId)
		require.Equal(t, "keep-col", liveCol.CollectionApprovals[1].ApprovalId)
		require.Equal(t, wantFrom.OutgoingApprovals, gotFrom.OutgoingApprovals)
		require.Equal(t, wantTo.IncomingApprovals, gotTo.IncomingApprovals)

		refStored, refFound := k.GetCollectionFromStore(refCtx, collectionId)
		liveStored, liveFound := k.GetCollectionFromStore(liveCtx, collectionId)
		require.Equal(t, refFound, liveFound)
		require.Equal(t, refStored.CollectionApprovals, liveStored.CollectionApprovals)
	})
}

// TestDeductAndGetUserApprovals_SpecialPathsAndErrors verifies that hoisted
// IsBackingPathAddress / IsWrappingPathAddress checks and indexed error
// helpers preserve exact allow/deny semantics and error messages.
func TestDeductAndGetUserApprovals_SpecialPathsAndErrors(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	baseCtx := suite.ctx
	wctx := sdk.WrapSDKContext(baseCtx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	k := suite.app.TokenizationKeeper
	col, found := k.GetCollectionFromStore(baseCtx, sdkmath.NewUint(1))
	require.True(t, found)

	wrapAddr := alice
	col.CosmosCoinWrapperPaths = []*types.CosmosCoinWrapperPath{
		{Address: wrapAddr, Denom: "uwraptest"},
	}
	fullRanges := GetFullUintRanges()

	approvals := []*types.CollectionApproval{
		{
			FromListId:        "All",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          fullRanges,
			OwnershipTimes:    fullRanges,
			ApprovalId:        "deny-wrap",
			Version:           sdkmath.NewUint(0),
			ApprovalCriteria:  &types.ApprovalCriteria{AllowSpecialWrapping: false},
		},
		{
			FromListId:        "All",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          fullRanges,
			OwnershipTimes:    fullRanges,
			ApprovalId:        "allow-wrap",
			Version:           sdkmath.NewUint(0),
			ApprovalCriteria:  &types.ApprovalCriteria{AllowSpecialWrapping: true},
		},
	}

	transfer := &types.Transfer{
		From:        bob,
		ToAddresses: []string{wrapAddr},
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				OwnershipTimes: fullRanges,
			},
		},
	}
	meta := keeper.TransferMetadata{
		From:            bob,
		To:              wrapAddr,
		InitiatedBy:     bob,
		ApprovalLevel:   "collection",
		ApproverAddress: "",
	}

	// Only deny-wrap present + prioritized -> must fail with exact special wrapping error
	transferPrioritized := *transfer
	transferPrioritized.PrioritizedApprovals = []*types.ApprovalIdentifierDetails{
		{ApprovalId: "deny-wrap", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
	}
	ctxFail, _ := baseCtx.CacheContext()
	usedFail := []keeper.ApprovalsUsed{}
	coinsFail := []keeper.CoinTransfers{}
	_, err := k.DeductAndGetUserApprovals(ctxFail, col, transfer.Balances, &transferPrioritized, approvals[:1], meta, &keeper.EventTracking{
		ApprovalsUsed: &usedFail,
		CoinTransfers: &coinsFail,
	}, "collection", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "collection approval does not allow special wrapping operations")

	// Also verify auto-scan mode rejects deny-wrap cleanly
	ctxAutoFail, _ := baseCtx.CacheContext()
	usedAutoFail := []keeper.ApprovalsUsed{}
	coinsAutoFail := []keeper.CoinTransfers{}
	_, err = k.DeductAndGetUserApprovals(ctxAutoFail, col, transfer.Balances, transfer, approvals[:1], meta, &keeper.EventTracking{
		ApprovalsUsed: &usedAutoFail,
		CoinTransfers: &coinsAutoFail,
	}, "collection", nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "deny-wrap")

	// Both present with allow-wrap prioritized -> skips deny-wrap and succeeds via allow-wrap
	transferOk := *transfer
	transferOk.PrioritizedApprovals = []*types.ApprovalIdentifierDetails{
		{ApprovalId: "allow-wrap", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
	}
	ctxOk, _ := baseCtx.CacheContext()
	usedOk := []keeper.ApprovalsUsed{}
	coinsOk := []keeper.CoinTransfers{}
	_, err = k.DeductAndGetUserApprovals(ctxOk, col, transfer.Balances, &transferOk, approvals, meta, &keeper.EventTracking{
		ApprovalsUsed: &usedOk,
		CoinTransfers: &coinsOk,
	}, "collection", nil)
	require.NoError(t, err)
	require.Len(t, usedOk, 1)
	require.Equal(t, "allow-wrap", usedOk[0].ApprovalId)
}

// BenchmarkDeductAndGetUserApprovals_WrappingAndPrioritized benchmarks
// prioritized approval filtering and wrapper path lookup end-to-end inside
// DeductAndGetUserApprovals.
func BenchmarkDeductAndGetUserApprovals_WrappingAndPrioritized(b *testing.B) {
	suite := new(TestSuite)
	suite.SetT(&testing.T{})
	suite.SetupTest()
	baseCtx := suite.ctx
	wctx := sdk.WrapSDKContext(baseCtx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	if err := CreateCollections(suite, wctx, collectionsToCreate); err != nil {
		b.Fatal(err)
	}

	k := suite.app.TokenizationKeeper
	col, found := k.GetCollectionFromStore(baseCtx, sdkmath.NewUint(1))
	if !found {
		b.Fatal("collection not found")
	}

	// Add 128 wrapper paths so IsWrappingPathAddress does O(W) work if unhoisted
	col.CosmosCoinWrapperPaths = make([]*types.CosmosCoinWrapperPath, 128)
	for i := 0; i < 128; i++ {
		col.CosmosCoinWrapperPaths[i] = &types.CosmosCoinWrapperPath{
			Address: fmt.Sprintf("bb1wrapaddr%04d", i),
			Denom:   fmt.Sprintf("uwrap%d", i),
		}
	}

	// Add 128 collection approvals that fail time check except the last one (or all fail for error path)
	fullRanges := GetFullUintRanges()
	pastTimes := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}
	approvals := make([]*types.CollectionApproval, 128)
	prioritized := make([]*types.ApprovalIdentifierDetails, 128)
	for i := 0; i < 128; i++ {
		id := fmt.Sprintf("col-appr-%04d", i)
		times := pastTimes
		if i == 127 {
			times = fullRanges
		}
		approvals[i] = &types.CollectionApproval{
			FromListId:        "All",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     times,
			TokenIds:          fullRanges,
			OwnershipTimes:    fullRanges,
			ApprovalId:        id,
			Version:           sdkmath.NewUint(0),
			ApprovalCriteria:  &types.ApprovalCriteria{MustPrioritize: true},
		}
		prioritized[i] = &types.ApprovalIdentifierDetails{
			ApprovalId:      fmt.Sprintf("col-appr-%04d", 127-i),
			ApprovalLevel:   "collection",
			ApproverAddress: "",
			Version:         sdkmath.NewUint(0),
		}
	}
	col.CollectionApprovals = approvals

	transfer := &types.Transfer{
		From:        bob,
		ToAddresses: []string{alice},
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				OwnershipTimes: fullRanges,
			},
		},
		PrioritizedApprovals: prioritized,
	}
	meta := keeper.TransferMetadata{
		From:            bob,
		To:              alice,
		InitiatedBy:     bob,
		ApprovalLevel:   "collection",
		ApproverAddress: "",
	}

	b.Run("SuccessOnLastApproval_A128_P128_W128", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx, _ := baseCtx.CacheContext()
			approvalsUsed := []keeper.ApprovalsUsed{}
			coinTransfers := []keeper.CoinTransfers{}
			et := &keeper.EventTracking{
				ApprovalsUsed: &approvalsUsed,
				CoinTransfers: &coinTransfers,
			}
			_, err := k.DeductAndGetUserApprovals(ctx, col, transfer.Balances, transfer, approvals, meta, et, "collection", nil)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	// Failure path where all 128 prioritized approvals fail (exercises addToPotentialErrors + buildPotentialErrorsString)
	approvalsAllFail := make([]*types.CollectionApproval, 128)
	copy(approvalsAllFail, approvals)
	lastCopy := *approvals[127]
	lastCopy.TransferTimes = pastTimes
	approvalsAllFail[127] = &lastCopy

	b.Run("AllFailPrioritized_A128_P128_W128", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx, _ := baseCtx.CacheContext()
			approvalsUsed := []keeper.ApprovalsUsed{}
			coinTransfers := []keeper.CoinTransfers{}
			et := &keeper.EventTracking{
				ApprovalsUsed: &approvalsUsed,
				CoinTransfers: &coinTransfers,
			}
			_, err := k.DeductAndGetUserApprovals(ctx, col, transfer.Balances, transfer, approvalsAllFail, meta, et, "collection", nil)
			if err == nil {
				b.Fatal("expected failure")
			}
		}
	})
}
