package types

import (
	"math"
	"math/big"
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Reference Implementations (for Differential Parity Verification)
// =============================================================================

func refInvertUintRanges(uintRanges []*UintRange, minId sdkmath.Uint, maxId sdkmath.Uint) []*UintRange {
	ranges := []*UintRange{}
	ranges = append(ranges, CreateUintRange(minId, maxId))

	for _, uintRange := range uintRanges {
		newRanges := []*UintRange{}
		for _, rangeObject := range ranges {
			rangesAfterRemoval, _ := RemoveUintRangeFromUintRange(uintRange, rangeObject)
			newRanges = append(newRanges, rangesAfterRemoval...)
		}
		ranges = newRanges
	}

	return ranges
}

func refAssertRangesDoNotOverlapAtAll(rangeToCheck []*UintRange, overlappingRange []*UintRange) error {
	for _, oldAllowedTime := range rangeToCheck {
		for _, newAllowedTime := range overlappingRange {
			_, removed := RemoveUintRangeFromUintRange(newAllowedTime, oldAllowedTime)
			if len(removed) > 0 {
				return ErrRangesOverlap
			}
		}
	}
	return nil
}

func refRemoveUintRangesFromUintRanges(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
	if len(idsToRemove) == 0 {
		return rangeToRemoveFrom, []*UintRange{}
	}

	removedRanges := []*UintRange{}
	for _, handledValue := range idsToRemove {
		newRanges := []*UintRange{}
		for _, oldPermittedTime := range rangeToRemoveFrom {
			rangesAfterRemoval, removed := RemoveUintRangeFromUintRange(handledValue, oldPermittedTime)
			newRanges = append(newRanges, rangesAfterRemoval...)
			removedRanges = append(removedRanges, removed...)
		}
		rangeToRemoveFrom = newRanges
	}

	return rangeToRemoveFrom, removedRanges
}

func maxUint256() sdkmath.Uint {
	v := new(big.Int).Lsh(big.NewInt(1), 256)
	v.Sub(v, big.NewInt(1))
	return sdkmath.NewUintFromBigInt(v)
}

func requireRangesEqual(t *testing.T, expected, actual []*UintRange, msgAndArgs ...interface{}) {
	t.Helper()
	require.Equal(t, len(expected), len(actual), msgAndArgs...)
	for i := range expected {
		require.True(t, expected[i].Start.Equal(actual[i].Start), "idx %d Start mismatch: want %s got %s", i, expected[i].Start, actual[i].Start)
		require.True(t, expected[i].End.Equal(actual[i].End), "idx %d End mismatch: want %s got %s", i, expected[i].End, actual[i].End)
	}
}

// =============================================================================
// Benchmarks
// =============================================================================

func BenchmarkInvertUintRanges(b *testing.B) {
	makeDisjoint := func(n int) []*UintRange {
		rs := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			s := uint64(i*10 + 5)
			rs[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 3)}
		}
		return rs
	}
	makeUnsorted := func(n int) []*UintRange {
		rs := makeDisjoint(n)
		rng := rand.New(rand.NewSource(42))
		rng.Shuffle(len(rs), func(i, j int) { rs[i], rs[j] = rs[j], rs[i] })
		return rs
	}

	minId := sdkmath.NewUint(1)
	maxId := sdkmath.NewUint(math.MaxUint64)

	for _, n := range []int{64, 256, 1024} {
		sorted := makeDisjoint(n)
		unsorted := makeUnsorted(n)

		b.Run("Sorted_"+sdkmath.NewUint(uint64(n)).String(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				res := InvertUintRanges(sorted, minId, maxId)
				if len(res) == 0 {
					b.Fatal("unexpected empty")
				}
			}
		})
		b.Run("Unsorted_"+sdkmath.NewUint(uint64(n)).String(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				res := InvertUintRanges(unsorted, minId, maxId)
				if len(res) == 0 {
					b.Fatal("unexpected empty")
				}
			}
		})
	}
}

func BenchmarkAssertRangesDoNotOverlapAtAll(b *testing.B) {
	makeDisjointPair := func(n int, shuffle bool) ([]*UintRange, []*UintRange) {
		a := make([]*UintRange, n)
		c := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			base := uint64(i*10 + 1)
			a[i] = &UintRange{Start: sdkmath.NewUint(base), End: sdkmath.NewUint(base + 3)}
			c[i] = &UintRange{Start: sdkmath.NewUint(base + 5), End: sdkmath.NewUint(base + 8)}
		}
		if shuffle {
			rng := rand.New(rand.NewSource(99))
			rng.Shuffle(len(a), func(i, j int) { a[i], a[j] = a[j], a[i] })
			rng.Shuffle(len(c), func(i, j int) { c[i], c[j] = c[j], c[i] })
		}
		return a, c
	}

	for _, n := range []int{64, 256, 1024} {
		sa, sb := makeDisjointPair(n, false)
		ua, ub := makeDisjointPair(n, true)

		b.Run("SortedNoOverlap_"+sdkmath.NewUint(uint64(n)).String(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := AssertRangesDoNotOverlapAtAll(sa, sb); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run("UnsortedNoOverlap_"+sdkmath.NewUint(uint64(n)).String(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := AssertRangesDoNotOverlapAtAll(ua, ub); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkRemoveUintRangesFromUintRanges(b *testing.B) {
	for _, n := range []int{64, 256, 1024} {
		toRemove := make([]*UintRange, n)
		from := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			base := uint64(i*20 + 1)
			from[i] = &UintRange{Start: sdkmath.NewUint(base), End: sdkmath.NewUint(base + 15)}
			toRemove[i] = &UintRange{Start: sdkmath.NewUint(base + 4), End: sdkmath.NewUint(base + 10)}
		}

		b.Run("SortedDisjoint_"+sdkmath.NewUint(uint64(n)).String(), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				rem, removed := RemoveUintRangesFromUintRanges(toRemove, from)
				if len(rem) == 0 || len(removed) == 0 {
					b.Fatal("unexpected empty")
				}
			}
		})
	}
}

// =============================================================================
// Differential Parity Tests (Boundaries + 500+ Randomized Cases)
// =============================================================================

func TestInvertUintRanges_Parity(t *testing.T) {
	u0 := sdkmath.NewUint(0)
	u1 := sdkmath.NewUint(1)
	uMax64 := sdkmath.NewUint(math.MaxUint64)
	uMax256 := maxUint256()
	uMax256Minus1 := uMax256.SubUint64(1)
	uMax256Minus10 := uMax256.SubUint64(10)

	edgeCases := []struct {
		name   string
		ranges []*UintRange
		minId  sdkmath.Uint
		maxId  sdkmath.Uint
	}{
		{"empty_0_Max64", []*UintRange{}, u0, uMax64},
		{"empty_0_Max256", []*UintRange{}, u0, uMax256},
		{"single_point_0_covered", []*UintRange{CreateUintRange(u0, u0)}, u0, u0},
		{"single_point_0_uncovered", []*UintRange{CreateUintRange(u1, sdkmath.NewUint(5))}, u0, u0},
		{"single_point_Max256_covered", []*UintRange{CreateUintRange(uMax256, uMax256)}, uMax256, uMax256},
		{"single_point_Max256_uncovered", []*UintRange{CreateUintRange(u0, uMax256Minus1)}, uMax256, uMax256},
		{"full_0_to_Max256_covered", []*UintRange{CreateUintRange(u0, uMax256)}, u0, uMax256},
		{"endpoints_0_and_Max256", []*UintRange{CreateUintRange(u0, u0), CreateUintRange(uMax256, uMax256)}, u0, uMax256},
		{"middle_of_0_to_Max256", []*UintRange{CreateUintRange(u1, uMax256Minus1)}, u0, uMax256},
		{"near_Max256_overlap_unsorted", []*UintRange{
			CreateUintRange(uMax256Minus1, uMax256),
			CreateUintRange(u0, u1),
			CreateUintRange(uMax256Minus10, uMax256Minus1),
			CreateUintRange(uMax64, uMax64),
		}, u0, uMax256},
		{"adjacent_full_cover", []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5)),
			CreateUintRange(sdkmath.NewUint(6), sdkmath.NewUint(10)),
		}, sdkmath.NewUint(1), sdkmath.NewUint(10)},
		{"overlapping_and_duplicates_unsorted", []*UintRange{
			CreateUintRange(sdkmath.NewUint(50), sdkmath.NewUint(80)),
			CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(30)),
			CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(60)),
			CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(30)),
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5)),
		}, sdkmath.NewUint(0), sdkmath.NewUint(100)},
		{"outside_bounds", []*UintRange{
			CreateUintRange(sdkmath.NewUint(0), sdkmath.NewUint(4)),
			CreateUintRange(sdkmath.NewUint(21), sdkmath.NewUint(100)),
		}, sdkmath.NewUint(5), sdkmath.NewUint(20)},
		{"inverted_input_range_fallback", []*UintRange{
			CreateUintRange(sdkmath.NewUint(15), sdkmath.NewUint(10)),
		}, sdkmath.NewUint(1), sdkmath.NewUint(20)},
		{"inverted_bounds_fallback", []*UintRange{
			CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(10)),
		}, sdkmath.NewUint(20), sdkmath.NewUint(10)},
	}

	for _, tc := range edgeCases {
		t.Run(tc.name, func(t *testing.T) {
			inCopy := DeepCopyRanges(tc.ranges)
			want := refInvertUintRanges(tc.ranges, tc.minId, tc.maxId)
			got := InvertUintRanges(tc.ranges, tc.minId, tc.maxId)
			requireRangesEqual(t, want, got)
			// Verify input slice was NOT mutated
			requireRangesEqual(t, inCopy, tc.ranges, "input slice mutated")
		})
	}

	// 600 randomized differential cases (sorted, unsorted, overlapping, duplicates, 0/Max64/Max256)
	rng := rand.New(rand.NewSource(20261229))
	for trial := 0; trial < 600; trial++ {
		minVal := uint64(rng.Intn(20))
		maxVal := minVal + uint64(rng.Intn(200))
		if trial%50 == 0 {
			minVal = 0
		}
		if trial%75 == 0 {
			maxVal = math.MaxUint64
		}
		n := rng.Intn(30)
		rs := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			var s, e uint64
			if maxVal == math.MaxUint64 && rng.Intn(4) == 0 {
				s = math.MaxUint64 - uint64(rng.Intn(50))
				e = math.MaxUint64 - uint64(rng.Intn(50))
			} else {
				s = uint64(rng.Intn(240))
				e = uint64(rng.Intn(240))
			}
			if s > e {
				s, e = e, s
			}
			rs[i] = CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e))
		}
		if trial%3 == 0 {
			sortUintRanges(rs)
		}
		inCopy := DeepCopyRanges(rs)
		want := refInvertUintRanges(rs, sdkmath.NewUint(minVal), sdkmath.NewUint(maxVal))
		got := InvertUintRanges(rs, sdkmath.NewUint(minVal), sdkmath.NewUint(maxVal))
		requireRangesEqual(t, want, got, "trial %d", trial)
		requireRangesEqual(t, inCopy, rs, "trial %d input mutated", trial)
	}
}

func TestAssertRangesDoNotOverlapAtAll_Parity(t *testing.T) {
	u0 := sdkmath.NewUint(0)
	uMax64 := sdkmath.NewUint(math.MaxUint64)
	uMax256 := maxUint256()

	edgeCases := []struct {
		name string
		a    []*UintRange
		b    []*UintRange
	}{
		{"both_empty", nil, nil},
		{"a_empty", []*UintRange{}, []*UintRange{CreateUintRange(u0, uMax256)}},
		{"b_empty", []*UintRange{CreateUintRange(u0, uMax256)}, []*UintRange{}},
		{"touch_at_0", []*UintRange{CreateUintRange(u0, u0)}, []*UintRange{CreateUintRange(u0, sdkmath.NewUint(5))}},
		{"adjacent_at_0", []*UintRange{CreateUintRange(u0, u0)}, []*UintRange{CreateUintRange(sdkmath.NewUint(1), uMax256)}},
		{"touch_at_Max256", []*UintRange{CreateUintRange(u0, uMax256)}, []*UintRange{CreateUintRange(uMax256, uMax256)}},
		{"adjacent_at_Max256", []*UintRange{CreateUintRange(u0, uMax256.SubUint64(1))}, []*UintRange{CreateUintRange(uMax256, uMax256)}},
		{"touch_at_Max64", []*UintRange{CreateUintRange(uMax64, uMax64)}, []*UintRange{CreateUintRange(uMax64, uMax256)}},
		{"internal_overlap_in_a_hits_b", []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(5)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(50), sdkmath.NewUint(60)),
		}},
		{"internal_overlap_in_a_no_hit", []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(5)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(101), sdkmath.NewUint(150)),
		}},
		{"inverted_range_overlap", []*UintRange{
			CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(10)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(8), sdkmath.NewUint(6)),
		}},
		{"inverted_range_no_overlap", []*UintRange{
			CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(5)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(6), sdkmath.NewUint(12)),
		}},
	}

	for _, tc := range edgeCases {
		t.Run(tc.name, func(t *testing.T) {
			aCopy := DeepCopyRanges(tc.a)
			bCopy := DeepCopyRanges(tc.b)
			want := refAssertRangesDoNotOverlapAtAll(tc.a, tc.b)
			got := AssertRangesDoNotOverlapAtAll(tc.a, tc.b)
			require.Equal(t, want, got)
			requireRangesEqual(t, aCopy, tc.a, "a mutated")
			requireRangesEqual(t, bCopy, tc.b, "b mutated")
		})
	}

	// 600 randomized differential cases (both overlapping and non-overlapping, sorted and unsorted, internal overlaps)
	rng := rand.New(rand.NewSource(20261230))
	for trial := 0; trial < 600; trial++ {
		na := rng.Intn(25)
		nb := rng.Intn(25)
		a := make([]*UintRange, na)
		b := make([]*UintRange, nb)
		if trial%2 == 0 {
			// Bias toward disjoint so we stress full sweeps
			for i := 0; i < na; i++ {
				base := uint64(rng.Intn(100) * 6)
				a[i] = CreateUintRange(sdkmath.NewUint(base), sdkmath.NewUint(base+1))
			}
			for i := 0; i < nb; i++ {
				base := uint64(rng.Intn(100)*6 + 3)
				b[i] = CreateUintRange(sdkmath.NewUint(base), sdkmath.NewUint(base+1))
			}
			if trial%10 == 0 && na > 0 && nb > 0 {
				// Inject single overlap at random position
				b[rng.Intn(nb)] = CreateUintRange(a[rng.Intn(na)].End, a[rng.Intn(na)].End.AddUint64(1))
			}
		} else {
			for i := 0; i < na; i++ {
				s := uint64(rng.Intn(300))
				e := s + uint64(rng.Intn(30))
				a[i] = CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e))
			}
			for i := 0; i < nb; i++ {
				s := uint64(rng.Intn(300))
				e := s + uint64(rng.Intn(30))
				b[i] = CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e))
			}
		}
		if trial%3 == 0 {
			sortUintRanges(a)
			sortUintRanges(b)
		}
		aCopy := DeepCopyRanges(a)
		bCopy := DeepCopyRanges(b)
		want := refAssertRangesDoNotOverlapAtAll(a, b)
		got := AssertRangesDoNotOverlapAtAll(a, b)
		require.Equal(t, want, got, "trial %d", trial)
		requireRangesEqual(t, aCopy, a, "trial %d a mutated", trial)
		requireRangesEqual(t, bCopy, b, "trial %d b mutated", trial)
	}
}

func TestRemoveUintRangesFromUintRanges_Parity(t *testing.T) {
	u0 := sdkmath.NewUint(0)
	uMax64 := sdkmath.NewUint(math.MaxUint64)
	uMax256 := maxUint256()

	edgeCases := []struct {
		name     string
		toRemove []*UintRange
		from     []*UintRange
	}{
		{"empty_remove", []*UintRange{}, []*UintRange{CreateUintRange(u0, uMax256)}},
		{"empty_from", []*UintRange{CreateUintRange(u0, uMax256)}, []*UintRange{}},
		{"full_0_Max256_removal", []*UintRange{CreateUintRange(u0, uMax256)}, []*UintRange{CreateUintRange(u0, uMax256)}},
		{"endpoints_0_and_Max256", []*UintRange{CreateUintRange(u0, u0), CreateUintRange(uMax256, uMax256)}, []*UintRange{CreateUintRange(u0, uMax256)}},
		{"spanning_multiple_from", []*UintRange{CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(25))}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)),
			CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20)),
			CreateUintRange(sdkmath.NewUint(21), sdkmath.NewUint(30)),
		}},
		{"adjacent_removals", []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5)),
			CreateUintRange(sdkmath.NewUint(6), sdkmath.NewUint(10)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)),
		}},
		{"max64_and_max256_splits", []*UintRange{
			CreateUintRange(uMax64, uMax64),
			CreateUintRange(uMax256.SubUint64(5), uMax256.SubUint64(2)),
		}, []*UintRange{
			CreateUintRange(u0, uMax256),
		}},
		{"unsorted_toRemove_preserves_removed_order", []*UintRange{
			CreateUintRange(sdkmath.NewUint(70), sdkmath.NewUint(80)),
			CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(30)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
		}},
		{"unsorted_from_preserves_remaining_order", []*UintRange{
			CreateUintRange(sdkmath.NewUint(60), sdkmath.NewUint(70)),
			CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(10)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(50), sdkmath.NewUint(100)),
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20)),
		}},
		{"overlapping_toRemove_preserves_exact_removed", []*UintRange{
			CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(40)),
			CreateUintRange(sdkmath.NewUint(30), sdkmath.NewUint(50)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
		}},
		{"inverted_range_fallback", []*UintRange{
			CreateUintRange(sdkmath.NewUint(15), sdkmath.NewUint(10)),
		}, []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20)),
		}},
	}

	for _, tc := range edgeCases {
		t.Run(tc.name, func(t *testing.T) {
			wantRem, wantRemoved := refRemoveUintRangesFromUintRanges(DeepCopyRanges(tc.toRemove), DeepCopyRanges(tc.from))
			remIn := DeepCopyRanges(tc.toRemove)
			fromIn := DeepCopyRanges(tc.from)
			gotRem, gotRemoved := RemoveUintRangesFromUintRanges(remIn, fromIn)
			requireRangesEqual(t, wantRem, gotRem, "remaining mismatch")
			requireRangesEqual(t, wantRemoved, gotRemoved, "removed mismatch")
			// Verify inputs not mutated
			requireRangesEqual(t, tc.toRemove, remIn, "toRemove mutated")
			requireRangesEqual(t, tc.from, fromIn, "from mutated")
		})
	}

	// 600 randomized differential cases (half strictly sorted/disjoint hitting fast path, half unsorted/overlapping hitting fallback)
	rng := rand.New(rand.NewSource(20261231))
	makeSortedDisjoint := func(n int) []*UintRange {
		res := make([]*UintRange, 0, n)
		cur := uint64(rng.Intn(5))
		for i := 0; i < n; i++ {
			gap := uint64(rng.Intn(5)) // 0 allowed -> adjacent (prev.End < cur.Start)
			if i > 0 {
				cur += 1 + gap
			}
			length := uint64(rng.Intn(10))
			res = append(res, CreateUintRange(sdkmath.NewUint(cur), sdkmath.NewUint(cur+length)))
			cur += length
		}
		return res
	}

	for trial := 0; trial < 600; trial++ {
		var toRemove, from []*UintRange
		if trial < 400 {
			// Strictly sorted & disjoint (fast path!)
			toRemove = makeSortedDisjoint(rng.Intn(25))
			from = makeSortedDisjoint(rng.Intn(25))
		} else {
			// Unsorted / overlapping (slow fallback!)
			nr := rng.Intn(15)
			nf := rng.Intn(15)
			toRemove = make([]*UintRange, nr)
			from = make([]*UintRange, nf)
			for i := 0; i < nr; i++ {
				s := uint64(rng.Intn(100))
				toRemove[i] = CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+uint64(rng.Intn(20))))
			}
			for i := 0; i < nf; i++ {
				s := uint64(rng.Intn(100))
				from[i] = CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+uint64(rng.Intn(20))))
			}
		}

		wantRem, wantRemoved := refRemoveUintRangesFromUintRanges(DeepCopyRanges(toRemove), DeepCopyRanges(from))
		gotRem, gotRemoved := RemoveUintRangesFromUintRanges(DeepCopyRanges(toRemove), DeepCopyRanges(from))
		requireRangesEqual(t, wantRem, gotRem, "trial %d remaining mismatch", trial)
		requireRangesEqual(t, wantRemoved, gotRemoved, "trial %d removed mismatch", trial)
	}

	// Strict nil-vs-empty slice parity when rangeToRemoveFrom == nil and len(idsToRemove) > 0
	t.Run("nil_from_with_nonempty_toRemove", func(t *testing.T) {
		toRemove := []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))}
		wantRem, wantRemoved := refRemoveUintRangesFromUintRanges(toRemove, nil)
		gotRem, gotRemoved := RemoveUintRangesFromUintRanges(toRemove, nil)
		require.NotNil(t, wantRem)
		require.NotNil(t, gotRem)
		require.Empty(t, gotRem)
		require.NotNil(t, gotRemoved)
		require.Empty(t, gotRemoved)
		requireRangesEqual(t, wantRem, gotRem)
		requireRangesEqual(t, wantRemoved, gotRemoved)
	})

	// Fallback parity for nil slice elements and uninitialized sdkmath.Uint{} fields
	t.Run("nil_elements_and_uninitialized_uint_fallback_parity", func(t *testing.T) {
		validOne := []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))}
		withNilElem := []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5)), nil}
		withNilStart := []*UintRange{{Start: sdkmath.Uint{}, End: sdkmath.NewUint(5)}}
		withNilEnd := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.Uint{}}}

		didPanic := func(fn func()) (panicked bool) {
			defer func() {
				if r := recover(); r != nil {
					panicked = true
				}
			}()
			fn()
			return false
		}

		// AssertRangesDoNotOverlapAtAll: nil element after early overlap returns ErrRangesOverlap
		require.Equal(t,
			refAssertRangesDoNotOverlapAtAll(validOne, withNilElem),
			AssertRangesDoNotOverlapAtAll(validOne, withNilElem),
		)
		// AssertRangesDoNotOverlapAtAll: nil element reached without prior overlap matches reference panic parity
		noOverlap := []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20))}
		require.Equal(t,
			didPanic(func() { _ = refAssertRangesDoNotOverlapAtAll(noOverlap, withNilElem) }),
			didPanic(func() { _ = AssertRangesDoNotOverlapAtAll(noOverlap, withNilElem) }),
		)
		require.Equal(t,
			didPanic(func() { _ = refAssertRangesDoNotOverlapAtAll(withNilStart, validOne) }),
			didPanic(func() { _ = AssertRangesDoNotOverlapAtAll(withNilStart, validOne) }),
		)
		require.Equal(t,
			didPanic(func() { _ = refAssertRangesDoNotOverlapAtAll(validOne, withNilEnd) }),
			didPanic(func() { _ = AssertRangesDoNotOverlapAtAll(validOne, withNilEnd) }),
		)

		// InvertUintRanges: nil element / uninitialized Start or End / uninitialized minId or maxId fallback parity
		require.Equal(t,
			didPanic(func() { _ = refInvertUintRanges(withNilElem, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
			didPanic(func() { _ = InvertUintRanges(withNilElem, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
		)
		require.Equal(t,
			didPanic(func() { _ = refInvertUintRanges(withNilStart, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
			didPanic(func() { _ = InvertUintRanges(withNilStart, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
		)
		require.Equal(t,
			didPanic(func() { _ = refInvertUintRanges(withNilEnd, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
			didPanic(func() { _ = InvertUintRanges(withNilEnd, sdkmath.NewUint(1), sdkmath.NewUint(10)) }),
		)
		require.Equal(t,
			didPanic(func() { _ = refInvertUintRanges(validOne, sdkmath.Uint{}, sdkmath.NewUint(10)) }),
			didPanic(func() { _ = InvertUintRanges(validOne, sdkmath.Uint{}, sdkmath.NewUint(10)) }),
		)

		// RemoveUintRangesFromUintRanges: nil element / uninitialized Uint fallback parity
		require.Equal(t,
			didPanic(func() { _, _ = refRemoveUintRangesFromUintRanges(withNilElem, DeepCopyRanges(validOne)) }),
			didPanic(func() { _, _ = RemoveUintRangesFromUintRanges(withNilElem, DeepCopyRanges(validOne)) }),
		)
		require.Equal(t,
			didPanic(func() { _, _ = refRemoveUintRangesFromUintRanges(withNilStart, DeepCopyRanges(validOne)) }),
			didPanic(func() { _, _ = RemoveUintRangesFromUintRanges(withNilStart, DeepCopyRanges(validOne)) }),
		)
		require.Equal(t,
			didPanic(func() { _, _ = refRemoveUintRangesFromUintRanges(validOne, withNilEnd) }),
			didPanic(func() { _, _ = RemoveUintRangesFromUintRanges(validOne, withNilEnd) }),
		)
	})
}
