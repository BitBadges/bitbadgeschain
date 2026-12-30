package types

import (
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// TestBalance2D_1x1FastPath_ExactStateAndGasParity verifies that the zero-pool 1x1
// fast paths in getBalancesForIdsU64 and deleteBalancesU64 produce byte-for-byte
// identical results and exact GasConsumed() parity against the slow reference paths
// across all 2D rectangle overlap geometries (disjoint, identical, contained, partial).
func TestBalance2D_1x1FastPath_ExactStateAndGasParity(t *testing.T) {
	mkRange := func(s, e uint64) []*UintRange {
		return []*UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}}
	}
	mkCtx := func() sdk.Context {
		return sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	}

	cases := []struct {
		name      string
		balID     [2]uint64
		balTime   [2]uint64
		queryID   [2]uint64
		queryTime [2]uint64
	}{
		{"disjoint_id", [2]uint64{1, 5}, [2]uint64{1, 100}, [2]uint64{6, 10}, [2]uint64{1, 100}},
		{"disjoint_time", [2]uint64{1, 5}, [2]uint64{1, 50}, [2]uint64{1, 5}, [2]uint64{51, 100}},
		{"identical", [2]uint64{1, 1}, [2]uint64{1, math.MaxUint64}, [2]uint64{1, 1}, [2]uint64{1, math.MaxUint64}},
		{"query_superset_4_splits", [2]uint64{5, 10}, [2]uint64{20, 40}, [2]uint64{1, 20}, [2]uint64{10, 60}},
		{"bal_superset_4_splits", [2]uint64{1, 20}, [2]uint64{10, 60}, [2]uint64{5, 10}, [2]uint64{20, 40}},
		{"corner_overlap", [2]uint64{1, 10}, [2]uint64{1, 50}, [2]uint64{5, 15}, [2]uint64{25, 75}},
		{"left_edge_overlap", [2]uint64{1, 10}, [2]uint64{1, 100}, [2]uint64{1, 5}, [2]uint64{1, 100}},
		{"right_edge_overlap", [2]uint64{1, 10}, [2]uint64{1, 100}, [2]uint64{5, 10}, [2]uint64{1, 100}},
	}

	for _, tc := range cases {
		t.Run("GetBalancesForIds/"+tc.name, func(t *testing.T) {
			bals := []*Balance{{
				Amount:         sdkmath.NewUint(42),
				TokenIds:       mkRange(tc.balID[0], tc.balID[1]),
				OwnershipTimes: mkRange(tc.balTime[0], tc.balTime[1]),
			}}
			qID := mkRange(tc.queryID[0], tc.queryID[1])
			qTime := mkRange(tc.queryTime[0], tc.queryTime[1])

			fastCtx := mkCtx()
			gotFast, errFast := GetBalancesForIds(fastCtx, qID, qTime, bals)
			require.NoError(t, errFast)

			slowCtx := mkCtx()
			gotSlow, errSlow := getBalancesForIdsSlow(slowCtx, qID, qTime, bals)
			require.NoError(t, errSlow)

			require.Equal(t, slowCtx.GasMeter().GasConsumed(), fastCtx.GasMeter().GasConsumed(), "gas parity mismatch")
			require.Equal(t, len(gotSlow), len(gotFast), "output length mismatch")
			for i := range gotSlow {
				require.True(t, gotSlow[i].Amount.Equal(gotFast[i].Amount))
				require.Equal(t, gotSlow[i].TokenIds, gotFast[i].TokenIds)
				require.Equal(t, gotSlow[i].OwnershipTimes, gotFast[i].OwnershipTimes)
			}
		})

		t.Run("DeleteBalances/"+tc.name, func(t *testing.T) {
			bals := []*Balance{{
				Amount:         sdkmath.NewUint(42),
				TokenIds:       mkRange(tc.balID[0], tc.balID[1]),
				OwnershipTimes: mkRange(tc.balTime[0], tc.balTime[1]),
			}}
			qID := mkRange(tc.queryID[0], tc.queryID[1])
			qTime := mkRange(tc.queryTime[0], tc.queryTime[1])

			fastCtx := mkCtx()
			gotFast, errFast := DeleteBalances(fastCtx, qID, qTime, bals)
			require.NoError(t, errFast)

			slowCtx := mkCtx()
			gotSlow, errSlow := deleteBalancesSlow(slowCtx, qID, qTime, bals)
			require.NoError(t, errSlow)

			require.Equal(t, slowCtx.GasMeter().GasConsumed(), fastCtx.GasMeter().GasConsumed(), "gas parity mismatch")
			require.Equal(t, len(gotSlow), len(gotFast), "output length mismatch")
			for i := range gotSlow {
				require.True(t, gotSlow[i].Amount.Equal(gotFast[i].Amount))
				require.Equal(t, gotSlow[i].TokenIds, gotFast[i].TokenIds)
				require.Equal(t, gotSlow[i].OwnershipTimes, gotFast[i].OwnershipTimes)
			}
		})
	}
}

// TestBalance2DScratch_HighWaterClearing verifies that resetScratchSlice zeroes every
// previously populated element across swaps and re-slices so pooled scratch buffers
// never retain dangling *UintRange or *big.Int pointers.
func TestBalance2DScratch_HighWaterClearing(t *testing.T) {
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	r1 := &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}
	r2 := &UintRange{Start: sdkmath.NewUint(200), End: sdkmath.NewUint(300)}
	t1 := &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}
	t2 := &UintRange{Start: sdkmath.NewUint(200), End: sdkmath.NewUint(300)}

	first := []balanceRect2DU64{
		{idStart: 1, idEnd: 100, timeStart: 1, timeEnd: 100, amount: sdkmath.NewUint(10), origTokenId: r1, origOwnershipTime: t1},
		{idStart: 200, idEnd: 300, timeStart: 200, timeEnd: 300, amount: sdkmath.NewUint(20), origTokenId: r2, origOwnershipTime: t2},
	}
	second := []balanceRect2DU64{
		{idStart: 25, idEnd: 75, timeStart: 25, timeEnd: 75, amount: sdkmath.NewUint(1)},
		{idStart: 225, idEnd: 275, timeStart: 225, timeEnd: 275, amount: sdkmath.NewUint(1)},
	}

	s := getBalance2DScratch()
	require.True(t, overlapsAndNonOverlaps2DU64(ctx, first, second, s, true, true))

	resetScratchSlice(&s.overlaps, &s.usedOverlaps)
	resetScratchSlice(&s.inOld, &s.usedInOld)
	resetScratchSlice(&s.oldNext, &s.usedOldNext)
	resetScratchSlice(&s.inNew, &s.usedInNew)
	resetScratchSlice(&s.newNext, &s.usedNewNext)

	for _, sl := range [][]balanceRect2DU64{
		s.overlaps[:cap(s.overlaps)],
		s.inOld[:cap(s.inOld)],
		s.oldNext[:cap(s.oldNext)],
		s.inNew[:cap(s.inNew)],
		s.newNext[:cap(s.newNext)],
	} {
		for i, elem := range sl {
			require.Zero(t, elem, "stale element left at index %d after high-water clearing", i)
		}
	}
	balance2DScratchPool.Put(s)
}

// TestVerifyAllStandards_FailFastParity verifies that VerifyAllStandards (with failFast=true)
// produces the exact same sorted verified-standards slice as calling VerifyStandard
// (failFast=false) for every CanonicalVerifiableStandard across diverse collection shapes.
func TestVerifyAllStandards_FailFastParity(t *testing.T) {
	fullRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	multiRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}}

	collections := []*TokenCollection{
		nil,
		{},
		{
			CollectionId:  sdkmath.NewUint(1),
			ValidTokenIds: oneRange,
		},
		{
			CollectionId:  sdkmath.NewUint(2),
			ValidTokenIds: oneRange,
			Invariants: &CollectionInvariants{
				NoCustomOwnershipTimes: true,
				MaxSupplyPerId:         sdkmath.NewUint(1_000_000),
			},
		},
		{
			CollectionId:  sdkmath.NewUint(3),
			ValidTokenIds: multiRange,
			Invariants: &CollectionInvariants{
				NoCustomOwnershipTimes: true,
				MaxSupplyPerId:         sdkmath.NewUint(1),
			},
		},
		{
			CollectionId:  sdkmath.NewUint(4),
			IsArchived:    true,
			ValidTokenIds: oneRange,
			CollectionApprovals: []*CollectionApproval{{
				ApprovalId:        "mint",
				FromListId:        MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria:  &ApprovalCriteria{OverridesFromOutgoingApprovals: true},
			}},
		},
		{
			CollectionId:  sdkmath.NewUint(5),
			ValidTokenIds: oneRange,
			Invariants: &CollectionInvariants{
				DisablePoolCreation: true,
			},
			CollectionApprovals: []*CollectionApproval{{
				ApprovalId:        "2fa",
				FromListId:        MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					AutoDeletionOptions:            &AutoDeletionOptions{AllowPurgeIfExpired: true},
				},
			}},
		},
	}

	for idx, col := range collections {
		got := VerifyAllStandards(col)
		var expected []string
		if col != nil {
			for _, std := range CanonicalVerifiableStandards {
				if len(VerifyStandard(col, std)) == 0 {
					expected = append(expected, std)
				}
			}
		}
		require.Equal(t, expected, got, "VerifyAllStandards failFast parity mismatch for collection #%d", idx)
	}
}
