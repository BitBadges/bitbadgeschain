package keeper

import (
	"fmt"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestBuildChangedUserApprovalJSONMaps_Parity(t *testing.T) {
	fullRanges := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	mkOut := func(id string, end uint64) *types.UserOutgoingApproval {
		return &types.UserOutgoingApproval{
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(end)}},
			OwnershipTimes:    fullRanges,
			ApprovalId:        id,
			ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
		}
	}
	mkIn := func(id string, end uint64) *types.UserIncomingApproval {
		return &types.UserIncomingApproval{
			FromListId:        "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(end)}},
			OwnershipTimes:    fullRanges,
			ApprovalId:        id,
			ApprovalCriteria:  &types.IncomingApprovalCriteria{},
		}
	}

	// Outgoing parity
	outExisting := []*types.UserOutgoingApproval{mkOut("unchanged", 1), mkOut("edited", 2), mkOut("deleted", 3)}
	outUpdated := []*types.UserOutgoingApproval{mkOut("unchanged", 1), mkOut("edited", 20), mkOut("created", 4)}
	outChanges := ComputeOutgoingApprovalChanges(outExisting, outUpdated)
	gotOut := buildChangedOutgoingApprovalJSONMap(outChanges, outExisting, outUpdated)

	require.NotContains(t, gotOut, "unchanged")
	require.Len(t, gotOut, 3)
	fullOutNew := BuildOutgoingApprovalJSONMap(outUpdated)
	fullOutOld := BuildOutgoingApprovalJSONMap(outExisting)
	require.Equal(t, fullOutNew["created"], gotOut["created"])
	require.Equal(t, fullOutNew["edited"], gotOut["edited"])
	require.Equal(t, fullOutOld["deleted"], gotOut["deleted"])
	require.Nil(t, buildChangedOutgoingApprovalJSONMap(nil, outExisting, outUpdated))

	// Incoming parity
	inExisting := []*types.UserIncomingApproval{mkIn("unchanged", 1), mkIn("edited", 2), mkIn("deleted", 3)}
	inUpdated := []*types.UserIncomingApproval{mkIn("unchanged", 1), mkIn("edited", 20), mkIn("created", 4)}
	inChanges := ComputeIncomingApprovalChanges(inExisting, inUpdated)
	gotIn := buildChangedIncomingApprovalJSONMap(inChanges, inExisting, inUpdated)

	require.NotContains(t, gotIn, "unchanged")
	require.Len(t, gotIn, 3)
	fullInNew := BuildIncomingApprovalJSONMap(inUpdated)
	fullInOld := BuildIncomingApprovalJSONMap(inExisting)
	require.Equal(t, fullInNew["created"], gotIn["created"])
	require.Equal(t, fullInNew["edited"], gotIn["edited"])
	require.Equal(t, fullInOld["deleted"], gotIn["deleted"])
	require.Nil(t, buildChangedIncomingApprovalJSONMap(nil, inExisting, inUpdated))
}

func BenchmarkApprovalJSONMap_50Approvals_1Edited(b *testing.B) {
	fullRanges := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	existing := make([]*types.UserOutgoingApproval, 50)
	updated := make([]*types.UserOutgoingApproval, 50)
	for i := 0; i < 50; i++ {
		existing[i] = &types.UserOutgoingApproval{
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(uint64(i + 1))}},
			OwnershipTimes:    fullRanges,
			ApprovalId:        fmt.Sprintf("out-%d", i),
			ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
		}
		end := uint64(i + 1)
		if i == 49 {
			end = 999
		}
		updated[i] = &types.UserOutgoingApproval{
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(end)}},
			OwnershipTimes:    fullRanges,
			ApprovalId:        fmt.Sprintf("out-%d", i),
			ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
		}
	}
	changes := ComputeOutgoingApprovalChanges(existing, updated)

	b.Run("Before_FullMarshalBothMaps", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			m := BuildOutgoingApprovalJSONMap(updated)
			old := BuildOutgoingApprovalJSONMap(existing)
			for k, v := range old {
				if _, ok := m[k]; !ok {
					m[k] = v
				}
			}
		}
	})
	b.Run("After_ChangedOnlyJSONMap", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = buildChangedOutgoingApprovalJSONMap(changes, existing, updated)
		}
	})
}

func BenchmarkQueryCompute_BalanceAndWrappable(b *testing.B) {
	ctx := sdk.Context{}
	balances := make([]*types.Balance, 64)
	for i := 0; i < 64; i++ {
		tid := uint64(i + 1)
		balances[i] = &types.Balance{
			Amount:         sdkmath.NewUint(uint64(100 + i)),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(tid), End: sdkmath.NewUint(tid)}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		}
	}
	tokId := sdkmath.NewUint(32)
	tm := sdkmath.NewUint(1000)

	b.Run("GetBalanceForToken_Before_GetBalancesForIds", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			tr := &types.UintRange{Start: tokId, End: tokId}
			tmr := &types.UintRange{Start: tm, End: tm}
			if _, err := types.GetBalancesForIds(ctx, []*types.UintRange{tr}, []*types.UintRange{tmr}, balances); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("GetBalanceForToken_After_DirectScan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := queryBalanceForIdAndTime(tokId, tm, balances); err != nil {
				b.Fatal(err)
			}
		}
	})

	path := &types.AliasPath{
		Denom: "perf",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(10)},
			SideB: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(2),
					TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(3)}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				},
			},
		},
	}
	var k Keeper
	q := NewQuerier(&k)

	b.Run("Wrappable_Before_GetBalancesForIds", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := k.calculateMaxWrappableAmount(ctx, balances, path); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Wrappable_After_DirectIntersection", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := q.calculateMaxWrappableAmountFast(ctx, balances, path); err != nil {
				b.Fatal(err)
			}
		}
	})
}
