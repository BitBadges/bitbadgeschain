package tokenization

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

type bigIntRange = struct {
	Start *big.Int `json:"start"`
	End   *big.Int `json:"end"`
}

func makeBigIntRanges(n int, reverse bool) []bigIntRange {
	out := make([]bigIntRange, n)
	for i := 0; i < n; i++ {
		idx := i
		if reverse {
			idx = n - 1 - i
		}
		s := int64(idx*10 + 1)
		out[i] = bigIntRange{Start: big.NewInt(s), End: big.NewInt(s + 5)}
	}
	return out
}

func BenchmarkValidateNonOverlappingRanges_Sorted2000(b *testing.B) {
	ranges := makeBigIntRanges(2000, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateNonOverlappingRanges(ranges, "badgeIds"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateNonOverlappingRanges_Unsorted2000(b *testing.B) {
	ranges := makeBigIntRanges(2000, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateNonOverlappingRanges(ranges, "badgeIds"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateNonOverlappingRanges_TailOverlap2000(b *testing.B) {
	ranges := makeBigIntRanges(2000, false)
	ranges[1999] = bigIntRange{Start: new(big.Int).Set(ranges[1998].End), End: new(big.Int).Add(ranges[1998].End, big.NewInt(5))}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateNonOverlappingRanges(ranges, "badgeIds"); err == nil {
			b.Fatal("expected overlap error")
		}
	}
}

func legacyValidateNonOverlappingRanges(ranges []bigIntRange, fieldName string) error {
	if len(ranges) <= 1 {
		return nil
	}
	for i := 0; i < len(ranges); i++ {
		for j := i + 1; j < len(ranges); j++ {
			if ranges[i].Start.Cmp(ranges[j].End) <= 0 && ranges[j].Start.Cmp(ranges[i].End) <= 0 {
				return ErrInvalidInput(fmt.Sprintf("%s contains overlapping ranges: [%s, %s] and [%s, %s]",
					fieldName,
					ranges[i].Start.String(), ranges[i].End.String(),
					ranges[j].Start.String(), ranges[j].End.String()))
			}
		}
	}
	return nil
}

func TestValidateNonOverlappingRanges_DifferentialParity_500TrialsAndBoundaries(t *testing.T) {
	maxU64 := new(big.Int).SetUint64(math.MaxUint64)
	overU64 := new(big.Int).Add(maxU64, big.NewInt(1))
	overU64Plus10 := new(big.Int).Add(maxU64, big.NewInt(10))

	boundaries := [][]bigIntRange{
		nil,
		{},
		{{Start: big.NewInt(0), End: big.NewInt(0)}},
		{{Start: big.NewInt(0), End: big.NewInt(0)}, {Start: big.NewInt(1), End: big.NewInt(1)}},
		{{Start: big.NewInt(0), End: big.NewInt(1)}, {Start: big.NewInt(1), End: big.NewInt(2)}},
		{{Start: maxU64, End: maxU64}, {Start: overU64, End: overU64Plus10}},
		{{Start: maxU64, End: overU64}, {Start: overU64, End: overU64Plus10}},
		// Inverted ranges must stay identical to legacy
		{{Start: big.NewInt(10), End: big.NewInt(5)}, {Start: big.NewInt(10), End: big.NewInt(12)}},
		{{Start: big.NewInt(10), End: big.NewInt(5)}, {Start: big.NewInt(6), End: big.NewInt(9)}},
		// Multiple overlapping pairs in unsorted order
		{
			{Start: big.NewInt(50), End: big.NewInt(60)},
			{Start: big.NewInt(10), End: big.NewInt(20)},
			{Start: big.NewInt(15), End: big.NewInt(25)},
			{Start: big.NewInt(55), End: big.NewInt(58)},
			{Start: big.NewInt(52), End: big.NewInt(54)},
		},
	}

	for idx, rs := range boundaries {
		got := ValidateNonOverlappingRanges(rs, "f")
		want := legacyValidateNonOverlappingRanges(rs, "f")
		if want == nil {
			require.NoError(t, got, "boundary %d", idx)
		} else {
			require.Error(t, got, "boundary %d", idx)
			require.Equal(t, want.Error(), got.Error(), "boundary %d", idx)
		}
	}

	rng := rand.New(rand.NewSource(20260417))
	for trial := 0; trial < 600; trial++ {
		n := rng.Intn(40)
		rs := make([]bigIntRange, n)
		if trial%3 == 0 {
			cur := int64(0)
			for i := 0; i < n; i++ {
				span := int64(rng.Intn(5))
				rs[i] = bigIntRange{Start: big.NewInt(cur), End: big.NewInt(cur + span)}
				cur += span + 1 + int64(rng.Intn(3))
			}
			if trial%6 == 0 {
				rng.Shuffle(n, func(a, b int) { rs[a], rs[b] = rs[b], rs[a] })
			}
		} else {
			for i := 0; i < n; i++ {
				s := int64(rng.Intn(150))
				e := s + int64(rng.Intn(10))
				if trial%11 == 0 && rng.Intn(10) == 0 {
					s, e = e+1, s
				}
				rs[i] = bigIntRange{Start: big.NewInt(s), End: big.NewInt(e)}
			}
		}

		got := ValidateNonOverlappingRanges(rs, "field")
		want := legacyValidateNonOverlappingRanges(rs, "field")
		if want == nil {
			require.NoError(t, got, "trial %d", trial)
		} else {
			require.Error(t, got, "trial %d", trial)
			require.Equal(t, want.Error(), got.Error(), "trial %d", trial)
		}
	}
}
