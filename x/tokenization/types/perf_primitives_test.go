package types

import (
	"errors"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Benchmarks
// =============================================================================

func BenchmarkRemoveAddressListFromAddressList(b *testing.B) {
	emptyWL := &AddressList{Whitelist: true, Addresses: []string{}}
	emptyBL := &AddressList{Whitelist: false, Addresses: []string{}}
	nonEmptyWL := &AddressList{
		Whitelist: true,
		Addresses: []string{
			"bb1e0w5t53nrq7p66fye6c8p0ynyhf6y24lke5430",
			"bb1jmjfq0tplp9tmx4v9uemw72y4d2wa5nrjmmk3q",
			"bb1xyxs3skf3f4jfqeuv89yyaqvjc6lffav9altme",
		},
	}
	nonEmptyBL := &AddressList{
		Whitelist: false,
		Addresses: []string{
			"bb1jmjfq0tplp9tmx4v9uemw72y4d2wa5nrjmmk3q",
			"bb15cftznlenkhfl0ykzwl525mczzrvt7y87thrwx",
		},
	}

	b.Run("BothEmpty_FF", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = RemoveAddressListFromAddressList(emptyBL, emptyBL)
		}
	})
	b.Run("EmptyToRemove_TF", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = RemoveAddressListFromAddressList(emptyWL, nonEmptyBL)
		}
	})
	b.Run("EmptyAddressList_TF", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = RemoveAddressListFromAddressList(nonEmptyWL, emptyBL)
		}
	})
	b.Run("NonEmpty_TF", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = RemoveAddressListFromAddressList(nonEmptyWL, nonEmptyBL)
		}
	})
}

func BenchmarkUniversalRemoveOverlapsBalances(b *testing.B) {
	ctx := sdk.Context{}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		toRemove := &UniversalPermissionDetails{
			TokenId:       &UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
			OwnershipTime: &UintRange{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(200)},
		}
		base := &UniversalPermissionDetails{
			TokenId:       &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)},
			OwnershipTime: &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)},
		}
		_, _ = UniversalRemoveOverlaps(ctx, toRemove, base)
	}
}

func BenchmarkSearchUintRangesForUint(b *testing.B) {
	makeSorted := func(n int) []*UintRange {
		rs := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			s := uint64(i*10 + 1)
			rs[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}
		}
		return rs
	}

	for _, tc := range []struct {
		name string
		n    int
		id   uint64
	}{
		{"Sorted16_Hit", 16, 83},
		{"Sorted128_Hit", 128, 643},
		{"Sorted128_Miss", 128, 648},
		{"Sorted1024_Hit", 1024, 5123},
	} {
		ranges := makeSorted(tc.n)
		target := sdkmath.NewUint(tc.id)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				found, err := SearchUintRangesForUint(target, ranges)
				if err != nil {
					b.Fatal(err)
				}
				_ = found
			}
		})
	}
}

func BenchmarkSetBalancesSortedMerge(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{"SameAmount64", 64},
		{"SameAmount256", 256},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				batch := make([]*Balance, tc.n)
				for j := 0; j < tc.n; j++ {
					tStart := uint64(j*3 + 1)
					batch[j] = &Balance{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
						OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(tStart), End: sdkmath.NewUint(tStart + 1)}},
					}
				}
				if _, err := SetBalances(batch, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// =============================================================================
// Differential Parity Tests (Reference vs Optimized)
// =============================================================================

func referenceRemoveAddressListFromAddressList(listToRemove *AddressList, addressList *AddressList) (*AddressList, *AddressList) {
	if listToRemove == nil {
		panic("listToRemove cannot be nil")
	}
	if addressList == nil {
		panic("addressList cannot be nil")
	}

	duplicates, inToRemoveButNotList := getDuplicatesAndNonDuplicates(listToRemove.Addresses, addressList.Addresses)
	_, inListButNotToRemove := getDuplicatesAndNonDuplicates(addressList.Addresses, listToRemove.Addresses)

	removed := &AddressList{}
	remaining := &AddressList{}

	switch {
	case listToRemove.Whitelist && addressList.Whitelist:
		removed.Whitelist = true
		removed.Addresses = duplicates
		remaining.Whitelist = true
		remaining.Addresses = inListButNotToRemove
	case !listToRemove.Whitelist && addressList.Whitelist:
		removed.Whitelist = true
		removed.Addresses = inListButNotToRemove
		remaining.Whitelist = true
		remaining.Addresses = duplicates
	case listToRemove.Whitelist && !addressList.Whitelist:
		removed.Whitelist = true
		removed.Addresses = inToRemoveButNotList
		remaining.Whitelist = false
		remaining.Addresses = append(remaining.Addresses, inListButNotToRemove...)
		remaining.Addresses = append(remaining.Addresses, inToRemoveButNotList...)
		remaining.Addresses = append(remaining.Addresses, duplicates...)
	case !listToRemove.Whitelist && !addressList.Whitelist:
		removed.Whitelist = false
		removed.Addresses = append(removed.Addresses, inListButNotToRemove...)
		removed.Addresses = append(removed.Addresses, inToRemoveButNotList...)
		removed.Addresses = append(removed.Addresses, duplicates...)
		remaining.Whitelist = true
		remaining.Addresses = inToRemoveButNotList
	}

	return remaining, removed
}

func TestRemoveAddressListFromAddressList_DifferentialParity(t *testing.T) {
	require.Panics(t, func() {
		RemoveAddressListFromAddressList(nil, &AddressList{})
	})
	require.Panics(t, func() {
		RemoveAddressListFromAddressList(&AddressList{}, nil)
	})

	addrSets := [][]string{
		nil,
		{},
		{"a"},
		{"b"},
		{"a", "b"},
		{"b", "c"},
		{"a", "b", "c"},
		{"a", "b", "a"},
	}

	for _, wl1 := range []bool{false, true} {
		for _, wl2 := range []bool{false, true} {
			for _, s1 := range addrSets {
				for _, s2 := range addrSets {
					copySlice := func(s []string) []string {
						if s == nil {
							return nil
						}
						out := make([]string, len(s))
						copy(out, s)
						return out
					}
					l1 := &AddressList{Whitelist: wl1, Addresses: copySlice(s1)}
					l2 := &AddressList{Whitelist: wl2, Addresses: copySlice(s2)}
					l1Ref := &AddressList{Whitelist: wl1, Addresses: copySlice(s1)}
					l2Ref := &AddressList{Whitelist: wl2, Addresses: copySlice(s2)}

					gotRem, gotRemoved := RemoveAddressListFromAddressList(l1, l2)
					wantRem, wantRemoved := referenceRemoveAddressListFromAddressList(l1Ref, l2Ref)

					require.Equal(t, wantRem, gotRem, "remaining mismatch wl=(%v,%v) s1=%v s2=%v", wl1, wl2, s1, s2)
					require.Equal(t, wantRemoved, gotRemoved, "removed mismatch wl=(%v,%v) s1=%v s2=%v", wl1, wl2, s1, s2)

					// Verify zero aliasing: mutating outputs must not mutate inputs or each other.
					if len(gotRem.Addresses) > 0 {
						orig0 := gotRem.Addresses[0]
						gotRem.Addresses[0] = "MUTATED_REM"
						require.Equal(t, s1, l1.Addresses, "mutating remaining mutated listToRemove")
						require.Equal(t, s2, l2.Addresses, "mutating remaining mutated addressList")
						if len(gotRemoved.Addresses) > 0 {
							require.NotEqual(t, "MUTATED_REM", gotRemoved.Addresses[0], "remaining and removed share backing array")
						}
						gotRem.Addresses[0] = orig0
					}
					if len(gotRemoved.Addresses) > 0 {
						gotRemoved.Addresses[0] = "MUTATED_REMOVED"
						require.Equal(t, s1, l1.Addresses, "mutating removed mutated listToRemove")
						require.Equal(t, s2, l2.Addresses, "mutating removed mutated addressList")
					}
				}
			}
		}
	}

	// Randomized differential check
	rng := rand.New(rand.NewSource(61003))
	pool := []string{"addr1", "addr2", "addr3", "addr4", "addr5", "addr6"}
	for iter := 0; iter < 500; iter++ {
		mk := func() *AddressList {
			n := rng.Intn(5)
			var addrs []string
			if n > 0 {
				addrs = make([]string, n)
				for i := range addrs {
					addrs[i] = pool[rng.Intn(len(pool))]
				}
			}
			return &AddressList{Whitelist: rng.Intn(2) == 0, Addresses: addrs}
		}
		a, b := mk(), mk()
		gotRem, gotRemoved := RemoveAddressListFromAddressList(a, b)
		wantRem, wantRemoved := referenceRemoveAddressListFromAddressList(a, b)
		require.Equal(t, wantRem, gotRem, "iter=%d remaining mismatch", iter)
		require.Equal(t, wantRemoved, gotRemoved, "iter=%d removed mismatch", iter)
	}
}

func TestSearchUintRangesForUint_DifferentialParity(t *testing.T) {
	u := sdkmath.NewUint
	r := func(s, e uint64) *UintRange { return &UintRange{Start: u(s), End: u(e)} }

	max256 := sdkmath.NewUintFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	max256Minus1 := max256.SubUint64(1)
	max256Minus2 := max256.SubUint64(2)

	cases := []struct {
		name   string
		ranges []*UintRange
		probes []sdkmath.Uint
	}{
		{
			name:   "empty",
			ranges: nil,
			probes: []sdkmath.Uint{u(0), u(1), u(math.MaxUint64)},
		},
		{
			name:   "boundaries_zero_and_maxuint64",
			ranges: []*UintRange{r(0, 0), r(1, 5), r(math.MaxUint64-2, math.MaxUint64-1), r(math.MaxUint64, math.MaxUint64)},
			probes: []sdkmath.Uint{u(0), u(1), u(5), u(6), u(math.MaxUint64 - 3), u(math.MaxUint64 - 2), u(math.MaxUint64 - 1), u(math.MaxUint64)},
		},
		{
			name:   "max256_boundaries",
			ranges: []*UintRange{{Start: u(0), End: u(10)}, {Start: max256Minus2, End: max256Minus1}, {Start: max256, End: max256}},
			probes: []sdkmath.Uint{u(0), u(11), max256Minus2, max256Minus1, max256},
		},
		{
			name:   "overlap_after_matching_range_must_error",
			ranges: []*UintRange{r(1, 10), r(20, 30), r(25, 35)},
			probes: []sdkmath.Uint{u(0), u(5), u(15), u(25), u(40)},
		},
		{
			name:   "touching_same_point_overlap_must_error",
			ranges: []*UintRange{r(1, 5), r(5, 10)},
			probes: []sdkmath.Uint{u(1), u(5), u(10)},
		},
		{
			name:   "unsorted_disjoint",
			ranges: []*UintRange{r(20, 30), r(1, 5), r(6, 10)},
			probes: []sdkmath.Uint{u(0), u(1), u(5), u(6), u(10), u(11), u(25), u(31)},
		},
		{
			name:   "inverted_single_and_multi",
			ranges: []*UintRange{r(10, 5), r(7, 8)},
			probes: []sdkmath.Uint{u(5), u(7), u(8), u(10)},
		},
		{
			name:   "inverted_after_valid",
			ranges: []*UintRange{r(1, 5), r(20, 15)},
			probes: []sdkmath.Uint{u(3), u(15), u(17), u(20)},
		},
		{
			name:   "nil_id_with_overlap_returns_error",
			ranges: []*UintRange{r(1, 10), r(5, 15)},
			probes: []sdkmath.Uint{{}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, probe := range tc.probes {
				gotFound, gotErr := SearchUintRangesForUint(probe, tc.ranges)
				wantFound, wantErr := searchUintRangesForUintSlow(probe, tc.ranges)
				require.Equal(t, wantFound, gotFound, "probe=%v", probe)
				require.Equal(t, wantErr == nil, gotErr == nil, "probe=%v gotErr=%v wantErr=%v", probe, gotErr, wantErr)
				if wantErr != nil {
					require.Equal(t, errors.Is(wantErr, ErrRangesOverlap), errors.Is(gotErr, ErrRangesOverlap))
				}
			}
		})
	}

	// 1,000 randomized differential cases (sorted, unsorted, adjacent, overlapping)
	rng := rand.New(rand.NewSource(61004))
	for iter := 0; iter < 1000; iter++ {
		n := rng.Intn(20)
		rs := make([]*UintRange, 0, n)
		cur := uint64(rng.Intn(5))
		allowOverlap := rng.Intn(4) == 0
		for i := 0; i < n; i++ {
			length := uint64(rng.Intn(6))
			s := cur
			e := s + length
			rs = append(rs, r(s, e))
			if allowOverlap && rng.Intn(3) == 0 {
				cur = s + uint64(rng.Intn(int(length)+1))
			} else {
				cur = e + uint64(rng.Intn(3)+1) // includes adjacent (+1) and gaps (+2,+3)
			}
		}
		if rng.Intn(3) == 0 {
			rng.Shuffle(len(rs), func(i, j int) { rs[i], rs[j] = rs[j], rs[i] })
		}

		for p := 0; p < 8; p++ {
			probe := u(uint64(rng.Intn(int(cur + 5))))
			gotFound, gotErr := SearchUintRangesForUint(probe, rs)
			wantFound, wantErr := searchUintRangesForUintSlow(probe, rs)
			require.Equal(t, wantFound, gotFound, "iter=%d probe=%s", iter, probe)
			require.Equal(t, wantErr == nil, gotErr == nil, "iter=%d probe=%s", iter, probe)
			if wantErr != nil {
				require.Equal(t, errors.Is(wantErr, ErrRangesOverlap), errors.Is(gotErr, ErrRangesOverlap))
			}
		}
	}
}

func referenceSetBalances(newBalancesToSet []*Balance, balances []*Balance) ([]*Balance, error) {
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
					existingBalance.OwnershipTimes = append(existingBalance.OwnershipTimes, currBalance.OwnershipTimes...)
					existingBalance.OwnershipTimes = SortUintRangesAndMergeAdjacentAndIntersecting(existingBalance.OwnershipTimes)
					merged = true
					break
				} else if compareSlices(currBalance.OwnershipTimes, existingBalance.OwnershipTimes) {
					existingBalance.TokenIds = append(existingBalance.TokenIds, currBalance.TokenIds...)
					existingBalance.TokenIds = SortUintRangesAndMergeAdjacentAndIntersecting(existingBalance.TokenIds)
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

func TestSetBalances_DifferentialParity(t *testing.T) {
	u := sdkmath.NewUint
	r := func(s, e uint64) *UintRange { return &UintRange{Start: u(s), End: u(e)} }

	bigBase := new(big.Int).Lsh(big.NewInt(1), 100)
	bigU := func(offset int64) sdkmath.Uint {
		return sdkmath.NewUintFromBigInt(new(big.Int).Add(bigBase, big.NewInt(offset)))
	}

	edgeCases := []struct {
		name     string
		existing []*Balance
		incoming []*Balance
	}{
		{
			name: "maxuint64_adjacent_and_gap",
			existing: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(0, 0), r(math.MaxUint64-3, math.MaxUint64-2)}},
			},
			incoming: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(math.MaxUint64-1, math.MaxUint64-1)}},
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(math.MaxUint64, math.MaxUint64)}},
			},
		},
		{
			name: "maxuint64_with_gap_before_max",
			existing: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(math.MaxUint64-5, math.MaxUint64-2)}},
			},
			incoming: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(math.MaxUint64, math.MaxUint64)}},
			},
		},
		{
			name: "over_64bit_uint_adjacent_and_gap",
			existing: []*Balance{
				{Amount: u(2), TokenIds: []*UintRange{{Start: bigU(0), End: bigU(10)}}, OwnershipTimes: []*UintRange{r(1, 5)}},
			},
			incoming: []*Balance{
				{Amount: u(2), TokenIds: []*UintRange{{Start: bigU(11), End: bigU(20)}, {Start: bigU(22), End: bigU(30)}}, OwnershipTimes: []*UintRange{r(1, 5)}},
			},
		},
		{
			name: "interleaved_multi_range_fallback",
			existing: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(1, 5), r(10, 15)}},
			},
			incoming: []*Balance{
				{Amount: u(1), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(6, 8)}},
			},
		},
		{
			name: "tail_containment_and_adjacent_extension",
			existing: []*Balance{
				{Amount: u(3), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(1, 200)}},
			},
			incoming: []*Balance{
				{Amount: u(3), TokenIds: []*UintRange{r(1, 1)}, OwnershipTimes: []*UintRange{r(10, 199), r(201, 210), r(212, 220)}},
			},
		},
		{
			name: "tokenid_cross_balance_merge",
			existing: []*Balance{
				{Amount: u(5), TokenIds: []*UintRange{r(1, 3)}, OwnershipTimes: []*UintRange{r(10, 20)}},
			},
			incoming: []*Balance{
				{Amount: u(5), TokenIds: []*UintRange{r(4, 6)}, OwnershipTimes: []*UintRange{r(10, 20)}},
				{Amount: u(5), TokenIds: []*UintRange{r(8, 10)}, OwnershipTimes: []*UintRange{r(10, 20)}},
			},
		},
	}

	for _, tc := range edgeCases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotErr := SetBalances(DeepCopyBalances(tc.incoming), DeepCopyBalances(tc.existing))
			want, wantErr := referenceSetBalances(DeepCopyBalances(tc.incoming), DeepCopyBalances(tc.existing))
			require.Equal(t, wantErr == nil, gotErr == nil)
			require.True(t, reflect.DeepEqual(want, got), "canonical output mismatch:\nwant=%+v\ngot=%+v", want, got)
		})
	}

	// 500 randomized differential cases checking exact canonical slice equality.
	rng := rand.New(rand.NewSource(61008))
	for iter := 0; iter < 500; iter++ {
		mkBatch := func(n int) []*Balance {
			batch := make([]*Balance, 0, n)
			for i := 0; i < n; i++ {
				batch = append(batch, &Balance{
					Amount:         u(uint64(rng.Intn(4))), // includes 0
					TokenIds:       randomDisjointRanges(rng, 20, 3),
					OwnershipTimes: randomDisjointRanges(rng, 20, 3),
				})
			}
			return batch
		}
		existing := mkBatch(rng.Intn(10))
		incoming := mkBatch(rng.Intn(15))

		got, gotErr := SetBalances(DeepCopyBalances(incoming), DeepCopyBalances(existing))
		want, wantErr := referenceSetBalances(DeepCopyBalances(incoming), DeepCopyBalances(existing))
		require.Equal(t, wantErr == nil, gotErr == nil, "iter=%d", iter)
		if wantErr == nil {
			require.True(t, reflect.DeepEqual(want, got), "iter=%d canonical output mismatch", iter)
		}
	}
}

func TestTypesPrimitives_GasConsumptionUnchanged(t *testing.T) {
	gasMeter := storetypes.NewGasMeter(1_000_000)
	ctx := testutil.DefaultContextWithDB(t, storetypes.NewKVStoreKey("test"), storetypes.NewTransientStoreKey("t")).Ctx.WithGasMeter(gasMeter)

	toRemove := &UniversalPermissionDetails{
		TokenId:       &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)},
		OwnershipTime: &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
	}
	base := &UniversalPermissionDetails{
		TokenId:       &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
		OwnershipTime: &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)},
	}
	_, _ = UniversalRemoveOverlaps(ctx, toRemove, base)
	require.Equal(t, storetypes.Gas(20), gasMeter.GasConsumed())
}

func TestAddDefaultsIfNil_NoSharedSingletonAliasing(t *testing.T) {
	p1 := AddDefaultsIfNil(&UniversalPermissionDetails{})
	p1.ToList.Whitelist = true
	p1.ToList.Addresses = append(p1.ToList.Addresses, "bb1mutated")
	p1.FromList.Whitelist = true
	p1.InitiatedByList.Whitelist = true
	p1.ApprovalIdList.Whitelist = true
	p1.TokenId.End = sdkmath.ZeroUint()
	p1.TimelineTime.Start = sdkmath.ZeroUint()
	p1.TransferTime.End = sdkmath.ZeroUint()
	p1.OwnershipTime.Start = sdkmath.ZeroUint()

	p2 := AddDefaultsIfNil(&UniversalPermissionDetails{})
	require.False(t, p2.ToList.Whitelist)
	require.Empty(t, p2.ToList.Addresses)
	require.False(t, p2.FromList.Whitelist)
	require.False(t, p2.InitiatedByList.Whitelist)
	require.False(t, p2.ApprovalIdList.Whitelist)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64), p2.TokenId.Start)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64), p2.TokenId.End)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64), p2.TimelineTime.Start)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64), p2.TransferTime.End)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64), p2.OwnershipTime.Start)
}
