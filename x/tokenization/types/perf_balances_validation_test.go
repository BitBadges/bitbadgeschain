package types

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Benchmarks (realistic large bad-condition fixtures, 500-5,000 items)
// =============================================================================

func makeDistinctSameAmountBalances(n int) []*Balance {
	bals := make([]*Balance, n)
	for i := 0; i < n; i++ {
		id := uint64(i*2 + 1)
		t := uint64(i*3 + 10)
		bals[i] = &Balance{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(id), End: sdkmath.NewUint(id)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(t), End: sdkmath.NewUint(t + 1)}},
		}
	}
	return bals
}

func makeMergeableSameAmountBalances(n int) []*Balance {
	bals := make([]*Balance, n)
	for i := 0; i < n; i++ {
		// 200 distinct TokenIds groups interleaved across OwnershipTimes
		group := uint64(i%200)*10 + 1
		t := uint64(i*5 + 1)
		bals[i] = &Balance{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(group), End: sdkmath.NewUint(group + 2)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(t), End: sdkmath.NewUint(t + 1)}},
		}
	}
	return bals
}

func BenchmarkSetBalances_DistinctSameAmount1000(b *testing.B) {
	template := makeDistinctSameAmountBalances(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		in := DeepCopyBalances(template)
		b.StartTimer()
		if _, err := SetBalances(in, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSetBalances_MergeableSameAmount1000(b *testing.B) {
	template := makeMergeableSameAmountBalances(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		in := DeepCopyBalances(template)
		b.StartTimer()
		if _, err := SetBalances(in, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func makeTokenMetadataFixture(n int, reverse bool) []*TokenMetadata {
	out := make([]*TokenMetadata, n)
	for i := 0; i < n; i++ {
		idx := i
		if reverse {
			idx = n - 1 - i
		}
		s := uint64(idx*10 + 1)
		out[i] = &TokenMetadata{
			Uri:      fmt.Sprintf("https://example.com/meta/%d", idx),
			TokenIds: []*UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}},
		}
	}
	return out
}

func BenchmarkValidateTokenMetadata_Sorted1000(b *testing.B) {
	meta := makeTokenMetadataFixture(1000, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateTokenMetadata(meta, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateTokenMetadata_Unsorted1000(b *testing.B) {
	meta := makeTokenMetadataFixture(1000, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateTokenMetadata(meta, false); err != nil {
			b.Fatal(err)
		}
	}
}

func makeCollectionApprovalsFixture(n int) []*CollectionApproval {
	approvals := make([]*CollectionApproval, n)
	for i := 0; i < n; i++ {
		approvals[i] = &CollectionApproval{
			FromListId:        "All",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			TokenIds:          []*UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(uint64(i + 1))}},
			OwnershipTimes:    []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			ApprovalId:        fmt.Sprintf("approval-id-%05d", i),
		}
	}
	return approvals
}

func BenchmarkValidateCollectionApprovals_2000(b *testing.B) {
	approvals := makeCollectionApprovalsFixture(2000)
	ctx := sdk.Context{}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateCollectionApprovals(ctx, approvals, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateRangesAreValid_Sorted2000(b *testing.B) {
	ranges := make([]*UintRange, 2000)
	for i := 0; i < 2000; i++ {
		s := uint64(i*10 + 1)
		ranges[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateRangesAreValid(ranges, false, true); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateRangesAreValid_TailOverlap2000(b *testing.B) {
	ranges := make([]*UintRange, 2000)
	for i := 0; i < 2000; i++ {
		s := uint64(i*10 + 1)
		ranges[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}
	}
	// Make only the last two elements overlap (worst case for O(n^2) error-pair scan)
	ranges[1999] = &UintRange{Start: ranges[1998].End, End: ranges[1998].End.AddUint64(5)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateRangesAreValid(ranges, false, true); err == nil {
			b.Fatal("expected overlap error")
		}
	}
}

// =============================================================================
// Verbatim Legacy Reference Copies for Differential Parity Tests
// =============================================================================

func legacySetBalances(newBalancesToSet []*Balance, balances []*Balance) ([]*Balance, error) {
	newBalancesWithoutZeroes := []*Balance{}
	for _, balance := range newBalancesToSet {
		if balance.Amount.GT(sdkmath.NewUint(0)) {
			newBalancesWithoutZeroes = append(newBalancesWithoutZeroes, balance)
		}
	}
	if len(newBalancesWithoutZeroes) == 0 {
		return balances, nil
	}

	balances = append(balances, newBalancesWithoutZeroes...)

	var err error
	for _, balance := range balances {
		balance.OwnershipTimes, err = SortUintRangesAndMerge(balance.OwnershipTimes, false)
		if err != nil {
			return nil, err
		}

		balance.TokenIds, err = SortUintRangesAndMerge(balance.TokenIds, false)
		if err != nil {
			return nil, err
		}
	}

	sort.Slice(balances, func(i, j int) bool {
		return compareBalancesOrder(balances[i], balances[j]) < 0
	})

	newBalances := []*Balance{}
	for i := 0; i < len(balances); i++ {
		currBalance := balances[i]

		merged := false
		for _, existingBalance := range newBalances {
			if currBalance.Amount.Equal(existingBalance.Amount) {
				if compareSlices(currBalance.TokenIds, existingBalance.TokenIds) {
					existingBalance.OwnershipTimes = mergeNormalizedUintRanges(existingBalance.OwnershipTimes, currBalance.OwnershipTimes)
					merged = true
					break
				} else if compareSlices(currBalance.OwnershipTimes, existingBalance.OwnershipTimes) {
					existingBalance.TokenIds = mergeNormalizedUintRanges(existingBalance.TokenIds, currBalance.TokenIds)
					merged = true
					break
				}
			} else if currBalance.Amount.GT(existingBalance.Amount) {
				break
			}
		}

		if !merged {
			newBalances = append(newBalances, currBalance)
		}
	}

	return newBalances, err
}

func legacyValidateTokenMetadata(tokenMetadata []*TokenMetadata, canChangeValues bool) error {
	var err error
	handledTokenIds := []*UintRange{}
	if len(tokenMetadata) > 0 {
		for _, tm := range tokenMetadata {
			if tm == nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "token metadata is nil")
			}
			if err := ValidateURI(tm.Uri); err != nil {
				return err
			}
			err = legacyValidateRangesAreValid(tm.TokenIds, false, false)
			if err != nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "invalid IDIds")
			}
			if err := AssertRangesDoNotOverlapAtAll(handledTokenIds, tm.TokenIds); err != nil {
				return sdkerrors.Wrapf(err, "token metadata has duplicate token ids")
			}
			handledTokenIds = append(handledTokenIds, SortUintRangesAndMergeAdjacentAndIntersecting(tm.TokenIds)...)
			if canChangeValues {
				tm.TokenIds = SortUintRangesAndMergeAdjacentAndIntersecting(tm.TokenIds)
			}
		}
	}
	return nil
}

func legacyDoRangesOverlap(ids []*UintRange) bool {
	idsCopy := make([]*UintRange, len(ids))
	copy(idsCopy, ids)
	sortUintRanges(idsCopy)
	for i := 1; i < len(idsCopy); i++ {
		if idsCopy[i].Start.LTE(idsCopy[i-1].End) {
			return true
		}
	}
	return false
}

func legacyValidateRangesAreValid(tokenUintRanges []*UintRange, allowAllUints bool, errorOnEmpty bool) error {
	if len(tokenUintRanges) == 0 {
		if errorOnEmpty {
			return sdkerrors.Wrapf(ErrInvalidUintRangeSpecified, "ID ranges cannot be empty (length == 0)")
		}
	}

	for i, tokenUintRange := range tokenUintRanges {
		if tokenUintRange == nil {
			return sdkerrors.Wrapf(ErrRangesIsNil, "range at index %d is nil", i)
		}
		if tokenUintRange.Start.IsNil() || tokenUintRange.End.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has nil start and/or end", i)
		}
		if tokenUintRange.Start.GT(tokenUintRange.End) {
			return sdkerrors.Wrapf(ErrStartGreaterThanEnd, "range at index %d has start %s greater than end %s", i, tokenUintRange.Start.String(), tokenUintRange.End.String())
		}
		if !allowAllUints {
			if tokenUintRange.Start.IsZero() || tokenUintRange.End.IsZero() {
				return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has zero start and/or end", i)
			}
			if tokenUintRange.Start.GT(sdkmath.NewUint(MaxUint64Value)) || tokenUintRange.End.GT(sdkmath.NewUint(MaxUint64Value)) {
				maxValue := sdkmath.NewUint(MaxUint64Value)
				if tokenUintRange.Start.GT(maxValue) {
					return sdkerrors.Wrapf(ErrUintGreaterThanMax, "range at index %d has start %s greater than max %s", i, tokenUintRange.Start.String(), maxValue.String())
				}
				return sdkerrors.Wrapf(ErrUintGreaterThanMax, "range at index %d has end %s greater than max %s", i, tokenUintRange.End.String(), maxValue.String())
			}
		}
	}

	if legacyDoRangesOverlap(tokenUintRanges) {
		for i := 0; i < len(tokenUintRanges); i++ {
			for j := i + 1; j < len(tokenUintRanges); j++ {
				if tokenUintRanges[i] != nil && tokenUintRanges[j] != nil {
					if tokenUintRanges[i].Start.LTE(tokenUintRanges[j].End) && tokenUintRanges[j].Start.LTE(tokenUintRanges[i].End) {
						return sdkerrors.Wrapf(ErrRangesOverlap, "ranges at indices %d [%s-%s] and %d [%s-%s] overlap", i, tokenUintRanges[i].Start.String(), tokenUintRanges[i].End.String(), j, tokenUintRanges[j].Start.String(), tokenUintRanges[j].End.String())
					}
				}
			}
		}
		return sdkerrors.Wrapf(ErrRangesOverlap, "ranges overlap but could not identify specific overlapping pair")
	}

	return nil
}

func legacyValidateApprovalIDsPass(collectionApprovals []*CollectionApproval) error {
	for i, collectionApproval := range collectionApprovals {
		if collectionApproval == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "collection approved transfer is nil at index %d", i)
		}
	}

	for i := 0; i < len(collectionApprovals); i++ {
		if collectionApprovals[i].ApprovalId == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id is uninitialized at index %d", i)
		}

		if err := ValidateApprovalId(collectionApprovals[i].ApprovalId); err != nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "invalid approval id at index %d: %s", i, err.Error())
		}

		reservedApprovalIds := []string{
			"None", "All", "AllWithMint", "Mint", "Total", "Manager",
			"default-outgoing", "default-incoming", "self-initiated-outgoing", "self-initiated-incoming", "all-incoming", "all-incoming-transfers", "one-time-outgoing",
		}

		for _, reservedApprovalId := range reservedApprovalIds {
			if collectionApprovals[i].ApprovalId == reservedApprovalId {
				return sdkerrors.Wrapf(ErrInvalidRequest, "approval id can not be %s at index %d", reservedApprovalId, i)
			}
		}

		if strings.HasPrefix(collectionApprovals[i].ApprovalId, "AllWithout") {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id can not start with AllWithout at index %d: %s", i, collectionApprovals[i].ApprovalId)
		}

		for j := i + 1; j < len(collectionApprovals); j++ {
			if collectionApprovals[i].ApprovalId == collectionApprovals[j].ApprovalId {
				return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate approval ids at indices %d and %d: %s", i, j, collectionApprovals[i].ApprovalId)
			}
		}
	}
	return nil
}

// =============================================================================
// Differential + Property-Based Parity Tests (500+ Trials Each + Boundaries)
// =============================================================================

func cloneBalancesExact(src []*Balance) []*Balance {
	if src == nil {
		return nil
	}
	out := make([]*Balance, len(src))
	for i, b := range src {
		if b == nil {
			continue
		}
		var tids, otimes []*UintRange
		if b.TokenIds != nil {
			tids = make([]*UintRange, len(b.TokenIds))
			for j, r := range b.TokenIds {
				if r != nil {
					tids[j] = &UintRange{Start: r.Start, End: r.End}
				}
			}
		}
		if b.OwnershipTimes != nil {
			otimes = make([]*UintRange, len(b.OwnershipTimes))
			for j, r := range b.OwnershipTimes {
				if r != nil {
					otimes[j] = &UintRange{Start: r.Start, End: r.End}
				}
			}
		}
		out[i] = &Balance{
			Amount:         b.Amount,
			TokenIds:       tids,
			OwnershipTimes: otimes,
		}
	}
	return out
}

func assertErrorsIdentical(t *testing.T, want, got error, msg string) {
	t.Helper()
	if want == nil {
		require.NoError(t, got, msg)
		return
	}
	require.Error(t, got, msg)
	require.Equal(t, want.Error(), got.Error(), msg)
	// Verify cosmossdk.io/errors codespace/code equality when applicable
	if wantErr, ok := want.(*sdkerrors.Error); ok {
		gotErr, ok2 := got.(*sdkerrors.Error)
		require.True(t, ok2, msg)
		require.Equal(t, wantErr.ABCICode(), gotErr.ABCICode(), msg)
	}
}

func TestSetBalances_DifferentialParity_500TrialsAndBoundaries(t *testing.T) {
	bigVal1 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))
	bigVal2 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(2)))
	bigVal3 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(500)))

	// 1. Explicit boundary cases (0, 1, MaxUint64, uint256, nil vs empty, cascading merge key collisions)
	boundaryCases := []struct {
		name     string
		toSet    []*Balance
		existing []*Balance
	}{
		{
			name:     "nil_and_empty",
			toSet:    nil,
			existing: nil,
		},
		{
			name:     "all_zero_to_set_preserves_existing_nil",
			toSet:    []*Balance{{Amount: sdkmath.ZeroUint(), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}}},
			existing: nil,
		},
		{
			name:     "all_zero_to_set_preserves_existing_empty",
			toSet:    []*Balance{{Amount: sdkmath.ZeroUint()}},
			existing: []*Balance{},
		},
		{
			name: "nil_vs_empty_ranges_distinction",
			toSet: func() []*Balance {
				out := make([]*Balance, 14)
				for i := 0; i < 14; i++ {
					var tids, otimes []*UintRange
					if i%2 == 0 {
						tids = nil
					} else {
						tids = []*UintRange{}
					}
					if i%3 == 0 {
						otimes = nil
					} else {
						otimes = []*UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(uint64(i + 1))}}
					}
					out[i] = &Balance{Amount: sdkmath.NewUint(1), TokenIds: tids, OwnershipTimes: otimes}
				}
				return out
			}(),
		},
		{
			name: "zero_maxuint64_uint256_boundaries_and_adjacent",
			toSet: []*Balance{
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(1)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(1)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(math.MaxUint64 - 1), End: sdkmath.NewUint(math.MaxUint64 - 1)}}, OwnershipTimes: []*UintRange{{Start: bigVal1, End: bigVal1}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}}, OwnershipTimes: []*UintRange{{Start: bigVal1, End: bigVal1}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: bigVal1, End: bigVal1}}, OwnershipTimes: []*UintRange{{Start: bigVal2, End: bigVal2}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: bigVal1, End: bigVal1}}, OwnershipTimes: []*UintRange{{Start: bigVal3, End: bigVal3}}},
				// Force > 8 entries in minAmount bucket
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(10)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(10)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(20), End: sdkmath.NewUint(20)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(20), End: sdkmath.NewUint(20)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(30), End: sdkmath.NewUint(30)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(30), End: sdkmath.NewUint(30)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(40), End: sdkmath.NewUint(40)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(40), End: sdkmath.NewUint(40)}}},
				{Amount: sdkmath.NewUint(2), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}},
				{Amount: sdkmath.NewUint(2), TokenIds: []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}},
			},
		},
		{
			name: "mutated_key_collision_picks_earliest_index",
			toSet: []*Balance{
				// Construct > 8 same-amount entries where merging entry 1's TokenIds makes it equal entry 0's TokenIds,
				// then a subsequent entry with that TokenIds MUST merge into index 0 (earliest index), not index 1!
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(9), End: sdkmath.NewUint(9)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(50)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(50)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(60), End: sdkmath.NewUint(60)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(60), End: sdkmath.NewUint(60)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(70), End: sdkmath.NewUint(70)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(70), End: sdkmath.NewUint(70)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(80), End: sdkmath.NewUint(80)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(80), End: sdkmath.NewUint(80)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(90), End: sdkmath.NewUint(90)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(90), End: sdkmath.NewUint(90)}}},
				{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(100)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(100)}}},
			},
		},
	}

	for _, tc := range boundaryCases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotErr := SetBalances(cloneBalancesExact(tc.toSet), cloneBalancesExact(tc.existing))
			want, wantErr := legacySetBalances(cloneBalancesExact(tc.toSet), cloneBalancesExact(tc.existing))
			assertErrorsIdentical(t, wantErr, gotErr, tc.name)
			require.Equal(t, want, got, tc.name)
			require.Equal(t, want == nil, got == nil, tc.name)
		})
	}

	// 2. 600 deterministic seeded randomized differential trials
	rng := rand.New(rand.NewSource(20260410))
	for trial := 0; trial < 600; trial++ {
		nExisting := rng.Intn(8)
		nToSet := rng.Intn(40)
		// Bias heavily toward same-amount collisions + multi-amount mixes
		maxAmt := 1 + rng.Intn(4)
		if trial%3 == 0 {
			maxAmt = 1
		}

		genBal := func() *Balance {
			amt := uint64(rng.Intn(maxAmt + 1)) // includes 0
			genRanges := func() []*UintRange {
				mode := rng.Intn(10)
				if mode == 0 {
					return nil
				}
				if mode == 1 {
					return []*UintRange{}
				}
				k := 1 + rng.Intn(3)
				rs := make([]*UintRange, 0, k)
				cur := uint64(rng.Intn(6))
				for j := 0; j < k; j++ {
					span := uint64(rng.Intn(3))
					rs = append(rs, &UintRange{Start: sdkmath.NewUint(cur), End: sdkmath.NewUint(cur + span)})
					cur += span + 1 + uint64(rng.Intn(3))
				}
				// Occasionally shuffle range order
				if rng.Intn(3) == 0 {
					rng.Shuffle(len(rs), func(a, b int) { rs[a], rs[b] = rs[b], rs[a] })
				}
				return rs
			}
			return &Balance{
				Amount:         sdkmath.NewUint(amt),
				TokenIds:       genRanges(),
				OwnershipTimes: genRanges(),
			}
		}

		var existing []*Balance
		if nExisting > 0 {
			existing = make([]*Balance, nExisting)
			for i := range existing {
				existing[i] = genBal()
			}
		}
		var toSet []*Balance
		if nToSet > 0 {
			toSet = make([]*Balance, nToSet)
			for i := range toSet {
				toSet[i] = genBal()
			}
		}

		got, gotErr := SetBalances(cloneBalancesExact(toSet), cloneBalancesExact(existing))
		want, wantErr := legacySetBalances(cloneBalancesExact(toSet), cloneBalancesExact(existing))
		assertErrorsIdentical(t, wantErr, gotErr, fmt.Sprintf("trial %d", trial))
		require.Equal(t, want, got, "trial %d", trial)
		require.Equal(t, want == nil, got == nil, "trial %d nil parity", trial)
	}
}

func cloneTokenMetadata(src []*TokenMetadata) []*TokenMetadata {
	if src == nil {
		return nil
	}
	out := make([]*TokenMetadata, len(src))
	for i, tm := range src {
		if tm == nil {
			continue
		}
		var tids []*UintRange
		if tm.TokenIds != nil {
			tids = make([]*UintRange, len(tm.TokenIds))
			for j, r := range tm.TokenIds {
				if r != nil {
					tids[j] = &UintRange{Start: r.Start, End: r.End}
				}
			}
		}
		out[i] = &TokenMetadata{Uri: tm.Uri, TokenIds: tids}
	}
	return out
}

func TestValidateTokenMetadata_DifferentialParity_500TrialsAndBoundaries(t *testing.T) {
	boundaryCases := []struct {
		name string
		meta []*TokenMetadata
	}{
		{"nil_slice", nil},
		{"empty_slice", []*TokenMetadata{}},
		{"nil_entry", []*TokenMetadata{nil}},
		{"empty_token_ids_entries", []*TokenMetadata{
			{Uri: "https://a.com/1", TokenIds: nil},
			{Uri: "https://a.com/2", TokenIds: []*UintRange{}},
			{Uri: "https://a.com/3", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}},
		}},
		{"adjacent_and_maxuint64", []*TokenMetadata{
			{Uri: "https://a.com/1", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(6), End: sdkmath.NewUint(10)}}},
			{Uri: "https://a.com/2", TokenIds: []*UintRange{{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}}},
			{Uri: "https://a.com/3", TokenIds: []*UintRange{{Start: sdkmath.NewUint(11), End: sdkmath.NewUint(math.MaxUint64 - 1)}}},
		}},
		{"exact_boundary_overlap_at_maxuint64", []*TokenMetadata{
			{Uri: "https://a.com/1", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}},
			{Uri: "https://a.com/2", TokenIds: []*UintRange{{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}}},
		}},
		{"invalid_uri_before_overlap", []*TokenMetadata{
			{Uri: "https://a.com/1", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}},
			{Uri: "not a valid uri", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}},
		}},
		{"inverted_range_before_overlap", []*TokenMetadata{
			{Uri: "https://a.com/1", TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}},
			{Uri: "https://a.com/2", TokenIds: []*UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(1)}}},
		}},
	}

	for _, tc := range boundaryCases {
		for _, canChange := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_change_%v", tc.name, canChange), func(t *testing.T) {
				gotIn := cloneTokenMetadata(tc.meta)
				wantIn := cloneTokenMetadata(tc.meta)
				gotErr := ValidateTokenMetadata(gotIn, canChange)
				wantErr := legacyValidateTokenMetadata(wantIn, canChange)
				assertErrorsIdentical(t, wantErr, gotErr, tc.name)
				require.Equal(t, wantIn, gotIn, "mutation parity")
			})
		}
	}

	rng := rand.New(rand.NewSource(20260411))
	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(35)
		meta := make([]*TokenMetadata, n)
		// Generate either disjoint sorted, disjoint shuffled, or overlapping cases
		mode := trial % 4
		cur := uint64(1)
		for i := 0; i < n; i++ {
			k := rng.Intn(4)
			var rs []*UintRange
			if k == 0 && rng.Intn(2) == 0 {
				rs = []*UintRange{}
			} else {
				for j := 0; j < k; j++ {
					s := cur + uint64(rng.Intn(5))
					e := s + uint64(rng.Intn(4))
					rs = append(rs, &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)})
					cur = e + 1
				}
			}
			if mode == 3 && i > 0 && rng.Intn(5) == 0 && len(rs) > 0 {
				// Inject random overlap with earlier range
				s := uint64(1 + rng.Intn(int(cur)+1))
				e := s + uint64(rng.Intn(3))
				rs[0] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
			}
			// Occasionally shuffle ranges inside a single entry
			if rng.Intn(2) == 0 && len(rs) > 1 {
				rng.Shuffle(len(rs), func(a, b int) { rs[a], rs[b] = rs[b], rs[a] })
			}
			uri := fmt.Sprintf("https://example.com/%d", i)
			if rng.Intn(40) == 0 {
				uri = "bad uri"
			}
			meta[i] = &TokenMetadata{Uri: uri, TokenIds: rs}
		}
		if mode == 1 || mode == 2 {
			rng.Shuffle(len(meta), func(a, b int) { meta[a], meta[b] = meta[b], meta[a] })
		}
		if rng.Intn(30) == 0 && len(meta) > 0 {
			meta[rng.Intn(len(meta))] = nil
		}

		canChange := trial%2 == 0
		gotIn := cloneTokenMetadata(meta)
		wantIn := cloneTokenMetadata(meta)
		gotErr := ValidateTokenMetadata(gotIn, canChange)
		wantErr := legacyValidateTokenMetadata(wantIn, canChange)
		assertErrorsIdentical(t, wantErr, gotErr, fmt.Sprintf("trial %d", trial))
		require.Equal(t, wantIn, gotIn, "trial %d mutation parity", trial)
	}
}

func TestValidateRangesAreValid_And_DoRangesOverlap_DifferentialParity_500Trials(t *testing.T) {
	overMax := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))

	boundary := [][]*UintRange{
		nil,
		{},
		{nil},
		{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}},
		{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		{{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}},
		{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(6), End: sdkmath.NewUint(10)}},
		{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(5), End: sdkmath.NewUint(10)}},
		{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(10), End: sdkmath.NewUint(12)}},
		{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(12)}, {Start: sdkmath.NewUint(10), End: sdkmath.NewUint(5)}},
		{{Start: overMax, End: overMax}},
		// Multiple overlapping pairs where unsorted order matters for lexicographical (i, j)
		{
			{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(110)},
			{Start: sdkmath.NewUint(20), End: sdkmath.NewUint(30)},
			{Start: sdkmath.NewUint(25), End: sdkmath.NewUint(35)},
			{Start: sdkmath.NewUint(105), End: sdkmath.NewUint(115)},
		},
		{
			{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(60)},
			{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(20)},
			{Start: sdkmath.NewUint(15), End: sdkmath.NewUint(25)},
			{Start: sdkmath.NewUint(55), End: sdkmath.NewUint(58)},
			{Start: sdkmath.NewUint(52), End: sdkmath.NewUint(54)},
		},
	}

	for idx, rs := range boundary {
		for _, allowAll := range []bool{false, true} {
			for _, errOnEmpty := range []bool{false, true} {
				gotErr := ValidateRangesAreValid(rs, allowAll, errOnEmpty)
				wantErr := legacyValidateRangesAreValid(rs, allowAll, errOnEmpty)
				assertErrorsIdentical(t, wantErr, gotErr, fmt.Sprintf("boundary %d allowAll=%v errOnEmpty=%v", idx, allowAll, errOnEmpty))
			}
		}
		// Check DoRangesOverlap when no nil elements
		hasNil := false
		for _, r := range rs {
			if r == nil || r.Start.IsNil() || r.End.IsNil() {
				hasNil = true
				break
			}
		}
		if !hasNil {
			require.Equal(t, legacyDoRangesOverlap(rs), DoRangesOverlap(rs), "DoRangesOverlap boundary %d", idx)
		}
	}

	rng := rand.New(rand.NewSource(20260412))
	for trial := 0; trial < 600; trial++ {
		n := rng.Intn(40)
		rs := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			s := uint64(1 + rng.Intn(200))
			e := s + uint64(rng.Intn(8))
			if trial%10 == 0 && rng.Intn(10) == 0 {
				// Inverted range
				s, e = e+1, s
			}
			rs[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
		}
		if trial%3 == 0 {
			// Build strictly sorted disjoint with occasional tail overlap
			cur := uint64(1)
			for i := 0; i < n; i++ {
				span := uint64(rng.Intn(5))
				rs[i] = &UintRange{Start: sdkmath.NewUint(cur), End: sdkmath.NewUint(cur + span)}
				cur += span + 1 + uint64(rng.Intn(3))
			}
			if n >= 2 && trial%6 == 0 {
				rs[n-1].Start = rs[n-2].End
			}
		}

		// Snapshot input to prove zero mutation
		snap := DeepCopyRanges(rs)
		require.Equal(t, legacyDoRangesOverlap(rs), DoRangesOverlap(rs), "DoRangesOverlap trial %d", trial)
		require.True(t, reflect.DeepEqual(snap, rs), "DoRangesOverlap mutated input on trial %d", trial)

		gotErr := ValidateRangesAreValid(rs, trial%2 == 0, trial%4 == 0)
		wantErr := legacyValidateRangesAreValid(rs, trial%2 == 0, trial%4 == 0)
		assertErrorsIdentical(t, wantErr, gotErr, fmt.Sprintf("ValidateRangesAreValid trial %d", trial))
		require.True(t, reflect.DeepEqual(snap, rs), "ValidateRangesAreValid mutated input on trial %d", trial)
	}
}

func TestValidateCollectionApprovals_IDsDifferentialParity_500Trials(t *testing.T) {
	ctx := sdk.Context{}
	reserved := []string{
		"None", "All", "AllWithMint", "Mint", "Total", "Manager",
		"default-outgoing", "default-incoming", "self-initiated-outgoing",
		"self-initiated-incoming", "all-incoming", "all-incoming-transfers",
		"one-time-outgoing",
	}

	makeValidApproval := func(id string) *CollectionApproval {
		return &CollectionApproval{
			FromListId:        "All",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			TokenIds:          []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			OwnershipTimes:    []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			ApprovalId:        id,
		}
	}

	// Explicit priority edge case: duplicate at (0, 12) AND invalid ID at index 5 -> MUST report duplicate (0, 12)!
	priorityCase := make([]*CollectionApproval, 15)
	for i := range priorityCase {
		priorityCase[i] = makeValidApproval(fmt.Sprintf("ok-%d", i))
	}
	priorityCase[5].ApprovalId = "bad id!"
	priorityCase[12].ApprovalId = "ok-0"
	gotErr := ValidateCollectionApprovals(ctx, priorityCase, false)
	wantErr := legacyValidateApprovalIDsPass(priorityCase)
	assertErrorsIdentical(t, wantErr, gotErr, "duplicate at (0,12) must beat invalid ID at 5")

	// All reserved IDs
	for _, r := range reserved {
		list := make([]*CollectionApproval, 12)
		for i := range list {
			list[i] = makeValidApproval(fmt.Sprintf("id-%d", i))
		}
		list[10].ApprovalId = r
		gotErr := ValidateCollectionApprovals(ctx, list, false)
		wantErr := legacyValidateApprovalIDsPass(list)
		assertErrorsIdentical(t, wantErr, gotErr, "reserved "+r)
	}

	// 500 seeded randomized trials covering small (<=8) and large (>8) slices with mixed errors
	rng := rand.New(rand.NewSource(20260413))
	pool := append([]string{"", "bad!id", "AllWithoutBob", "AllWithout123", "valid-1", "valid-2", "valid-3", "valid-4", "valid-5", "valid-6", "valid-7", "valid-8", "valid-9", "valid-10"}, reserved...)
	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(30)
		list := make([]*CollectionApproval, n)
		for i := 0; i < n; i++ {
			if rng.Intn(40) == 0 {
				list[i] = nil
				continue
			}
			var id string
			if rng.Intn(3) == 0 {
				id = pool[rng.Intn(len(pool))]
			} else {
				id = fmt.Sprintf("app-%d", rng.Intn(n+5))
			}
			list[i] = makeValidApproval(id)
		}
		gotErr := ValidateCollectionApprovals(ctx, list, false)
		wantErr := legacyValidateApprovalIDsPass(list)
		assertErrorsIdentical(t, wantErr, gotErr, fmt.Sprintf("trial %d", trial))
	}
}
