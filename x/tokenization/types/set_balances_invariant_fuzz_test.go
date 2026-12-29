package types

import (
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

type gridPoint struct {
	tokenId uint64
	time    uint64
}

// materializeBalances expands []*Balance into a pointwise reference map
// (tokenId, time) -> amount over a finite grid. Assumes positive amounts and
// disjoint balance entries (matching SetBalances's precondition) or accumulates
// when accumulate == true.
func materializeBalances(t *testing.T, balances []*Balance, accumulate bool) map[gridPoint]uint64 {
	t.Helper()
	grid := make(map[gridPoint]uint64)
	for _, b := range balances {
		if b == nil || b.Amount.IsNil() || b.Amount.IsZero() {
			continue
		}
		amt := b.Amount.Uint64()
		for _, tidR := range b.TokenIds {
			for tid := tidR.Start.Uint64(); tid <= tidR.End.Uint64(); tid++ {
				for _, tR := range b.OwnershipTimes {
					for tm := tR.Start.Uint64(); tm <= tR.End.Uint64(); tm++ {
						pt := gridPoint{tokenId: tid, time: tm}
						if accumulate {
							grid[pt] += amt
						} else {
							grid[pt] = amt
						}
					}
				}
			}
		}
	}
	return grid
}

// assertNormalizedBalanceRanges checks that every returned Balance has positive amount
// and strictly sorted, non-overlapping, non-adjacent TokenIds and OwnershipTimes.
func assertNormalizedBalanceRanges(t *testing.T, balances []*Balance) {
	t.Helper()
	for idx, b := range balances {
		require.NotNil(t, b, "balance[%d] nil", idx)
		require.True(t, b.Amount.GT(sdkmath.ZeroUint()), "balance[%d] must have positive amount", idx)
		checkRanges := func(name string, rs []*UintRange) {
			for i := 0; i < len(rs); i++ {
				require.NotNil(t, rs[i], "%s[%d] nil", name, i)
				require.True(t, rs[i].Start.LTE(rs[i].End), "%s[%d] inverted", name, i)
				if i > 0 {
					// Non-overlapping and non-adjacent: prev.End + 1 < curr.Start
					require.True(t, rs[i-1].End.Add(sdkmath.OneUint()).LT(rs[i].Start),
						"%s[%d-1..%d] not normalized/merged: [%s,%s] vs [%s,%s]",
						name, i, i, rs[i-1].Start, rs[i-1].End, rs[i].Start, rs[i].End)
				}
			}
		}
		checkRanges("TokenIds", b.TokenIds)
		checkRanges("OwnershipTimes", b.OwnershipTimes)
	}
}

func randomDisjointRanges(rng *rand.Rand, maxCoord uint64, maxCount int) []*UintRange {
	// Generate random subsets of [1..maxCoord] and compress into ranges, then optionally
	// split into adjacent chunks and shuffle to test SetBalances's intra-balance merge.
	count := rng.Intn(maxCount) + 1
	mask := make([]bool, maxCoord+1)
	for i := 0; i < count; i++ {
		a := uint64(rng.Intn(int(maxCoord))) + 1
		b := a + uint64(rng.Intn(int(maxCoord-a+1)))
		if b-a > 5 {
			b = a + uint64(rng.Intn(5))
		}
		for x := a; x <= b; x++ {
			mask[x] = true
		}
	}
	var rs []*UintRange
	for x := uint64(1); x <= maxCoord; {
		if !mask[x] {
			x++
			continue
		}
		start := x
		for x <= maxCoord && mask[x] {
			x++
		}
		end := x - 1
		// Randomly split into adjacent non-overlapping ranges to exercise adjacent merging.
		if end > start && rng.Intn(2) == 0 {
			mid := start + uint64(rng.Intn(int(end-start)))
			rs = append(rs,
				&UintRange{Start: sdkmath.NewUint(start), End: sdkmath.NewUint(mid)},
				&UintRange{Start: sdkmath.NewUint(mid + 1), End: sdkmath.NewUint(end)},
			)
		} else {
			rs = append(rs, &UintRange{Start: sdkmath.NewUint(start), End: sdkmath.NewUint(end)})
		}
	}
	rng.Shuffle(len(rs), func(i, j int) { rs[i], rs[j] = rs[j], rs[i] })
	return rs
}

// TestSetBalancesMerge_EquivalentToNaiveReference_Randomized tests SetBalances across 800
// randomized configurations of disjoint existing & new balances with random adjacent/disjoint
// ranges, duplicate amounts, zero-amount entries, and shuffled input permutations, checking
// exact pointwise equivalence against a naive reference map.
func TestSetBalancesMerge_EquivalentToNaiveReference_Randomized(t *testing.T) {
	rng := rand.New(rand.NewSource(180407))
	const gridMax = 16

	for iter := 0; iter < 800; iter++ {
		occupied := make(map[gridPoint]bool)
		ref := make(map[gridPoint]uint64)

		makeDisjointBatch := func(n int, allowZero bool) []*Balance {
			batch := make([]*Balance, 0, n)
			for k := 0; k < n; k++ {
				tids := randomDisjointRanges(rng, gridMax, 3)
				times := randomDisjointRanges(rng, gridMax, 3)
				// Ensure batch entry doesn't overlap already occupied points (SetBalances precondition)
				conflict := false
				for _, tr := range tids {
					for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
						for _, tmr := range times {
							for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
								if occupied[gridPoint{tid, tm}] {
									conflict = true
								}
							}
						}
					}
				}
				if conflict {
					continue
				}
				var amt uint64
				if allowZero && rng.Intn(5) == 0 {
					amt = 0
				} else {
					amt = uint64(rng.Intn(4) + 1) // small amount space encourages cross-balance merges!
				}
				if amt > 0 {
					for _, tr := range tids {
						for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
							for _, tmr := range times {
								for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
									pt := gridPoint{tid, tm}
									occupied[pt] = true
									ref[pt] = amt
								}
							}
						}
					}
				}
				batch = append(batch, &Balance{
					Amount:         sdkmath.NewUint(amt),
					TokenIds:       tids,
					OwnershipTimes: times,
				})
			}
			return batch
		}

		existing := makeDisjointBatch(rng.Intn(8)+1, false)
		newToSet := makeDisjointBatch(rng.Intn(8)+1, true)

		// Snapshot copies for permutation determinism test.
		existingCopy := DeepCopyBalances(existing)
		newCopy := DeepCopyBalances(newToSet)
		rng.Shuffle(len(existingCopy), func(i, j int) { existingCopy[i], existingCopy[j] = existingCopy[j], existingCopy[i] })
		rng.Shuffle(len(newCopy), func(i, j int) { newCopy[i], newCopy[j] = newCopy[j], newCopy[i] })

		hasPositiveNew := false
		for _, b := range newToSet {
			if b != nil && b.Amount.GT(sdkmath.ZeroUint()) {
				hasPositiveNew = true
				break
			}
		}

		got, err := SetBalances(newToSet, existing)
		require.NoError(t, err, "iter=%d SetBalances failed", iter)
		if hasPositiveNew {
			assertNormalizedBalanceRanges(t, got)
		}
		require.Equal(t, ref, materializeBalances(t, got, false),
			"iter=%d SetBalances pointwise mismatch against naive reference", iter)

		gotPerm, err := SetBalances(newCopy, existingCopy)
		require.NoError(t, err)
		if hasPositiveNew {
			assertNormalizedBalanceRanges(t, gotPerm)
		}
		require.Equal(t, ref, materializeBalances(t, gotPerm, false),
			"iter=%d SetBalances shuffled permutation pointwise mismatch", iter)
	}
}

// TestBalanceOperations_EquivalentToNaiveReference_Randomized exercises overlapping,
// adjacent, and disjoint ranges through AddBalance, SubtractBalance, UpdateBalance,
// and DeleteBalances (all of which funnel through SetBalances) against a naive pointwise
// reference map across 400 random multi-step operation sequences.
func TestBalanceOperations_EquivalentToNaiveReference_Randomized(t *testing.T) {
	ctx := sdk.Context{}
	rng := rand.New(rand.NewSource(180408))
	const gridMax = 12

	for seq := 0; seq < 400; seq++ {
		var balances []*Balance
		ref := make(map[gridPoint]uint64)

		steps := rng.Intn(10) + 3
		for step := 0; step < steps; step++ {
			tids := randomDisjointRanges(rng, gridMax, 2)
			times := randomDisjointRanges(rng, gridMax, 2)
			amt := uint64(rng.Intn(5) + 1)

			// Normalize ranges before feeding to Add/Sub/Update/Delete (canonical caller contract).
			var err error
			tids, err = SortUintRangesAndMerge(tids, false)
			require.NoError(t, err)
			times, err = SortUintRangesAndMerge(times, false)
			require.NoError(t, err)

			b := &Balance{
				Amount:         sdkmath.NewUint(amt),
				TokenIds:       tids,
				OwnershipTimes: times,
			}

			switch rng.Intn(4) {
			case 0:
				// AddBalance (handles arbitrary overlaps!)
				balances, err = AddBalance(ctx, balances, b)
				require.NoError(t, err)
				for _, tr := range tids {
					for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
						for _, tmr := range times {
							for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
								ref[gridPoint{tid, tm}] += amt
							}
						}
					}
				}
			case 1:
				// SubtractBalance with setToZeroOnUnderflow=true
				balances, err = SubtractBalance(ctx, balances, b, true)
				require.NoError(t, err)
				for _, tr := range tids {
					for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
						for _, tmr := range times {
							for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
								pt := gridPoint{tid, tm}
								if ref[pt] <= amt {
									delete(ref, pt)
								} else {
									ref[pt] -= amt
								}
							}
						}
					}
				}
			case 2:
				// UpdateBalance (overwrite arbitrary overlapping region)
				newAmt := uint64(rng.Intn(4)) // includes 0 to test zero-clearing
				b.Amount = sdkmath.NewUint(newAmt)
				balances, err = UpdateBalance(ctx, b, balances)
				require.NoError(t, err)
				for _, tr := range tids {
					for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
						for _, tmr := range times {
							for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
								pt := gridPoint{tid, tm}
								if newAmt == 0 {
									delete(ref, pt)
								} else {
									ref[pt] = newAmt
								}
							}
						}
					}
				}
			default:
				// DeleteBalances
				balances, err = DeleteBalances(ctx, tids, times, balances)
				require.NoError(t, err)
				for _, tr := range tids {
					for tid := tr.Start.Uint64(); tid <= tr.End.Uint64(); tid++ {
						for _, tmr := range times {
							for tm := tmr.Start.Uint64(); tm <= tmr.End.Uint64(); tm++ {
								delete(ref, gridPoint{tid, tm})
							}
						}
					}
				}
			}

			gotGrid := materializeBalances(t, balances, false)
			require.Equal(t, ref, gotGrid, "seq=%d step=%d balance state diverged from naive reference", seq, step)
		}
	}
}

// TestCompareSlices_NilParity verifies the nil-vs-empty slice parity contract preserved
// in zero-alloc compareSlices (matching reflect.DeepEqual behavior).
func TestCompareSlices_NilParity(t *testing.T) {
	r1 := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}
	r1Clone := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}
	r2 := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(6)}}

	require.True(t, compareSlices(nil, nil))
	require.True(t, compareSlices([]*UintRange{}, []*UintRange{}))
	require.False(t, compareSlices(nil, []*UintRange{}))
	require.False(t, compareSlices([]*UintRange{}, nil))
	require.True(t, compareSlices(r1, r1Clone))
	require.False(t, compareSlices(r1, r2))
	require.False(t, compareSlices(r1, nil))
	require.False(t, compareSlices([]*UintRange{nil}, []*UintRange{r1[0]}))
	require.True(t, compareSlices([]*UintRange{nil}, []*UintRange{nil}))
}

func FuzzSetBalancesMerge(f *testing.F) {
	f.Add(uint8(1), uint8(3), uint8(1), uint8(5), uint8(4), uint8(6), uint8(1), uint8(5), uint64(2), uint64(2))
	f.Add(uint8(1), uint8(2), uint8(1), uint8(2), uint8(1), uint8(2), uint8(3), uint8(5), uint64(7), uint64(7))
	f.Add(uint8(1), uint8(4), uint8(1), uint8(4), uint8(2), uint8(6), uint8(2), uint8(6), uint64(3), uint64(5))

	f.Fuzz(func(t *testing.T, id1a, id1b, t1a, t1b, id2a, id2b, t2a, t2b uint8, amt1, amt2 uint64) {
		ctx := sdk.Context{}
		normPair := func(a, b uint8) (uint64, uint64) {
			lo := uint64(a%16) + 1
			hi := uint64(b%16) + 1
			if lo > hi {
				lo, hi = hi, lo
			}
			return lo, hi
		}
		i1s, i1e := normPair(id1a, id1b)
		tm1s, tm1e := normPair(t1a, t1b)
		i2s, i2e := normPair(id2a, id2b)
		tm2s, tm2e := normPair(t2a, t2b)
		a1 := amt1%100 + 1
		a2 := amt2 % 100

		b1 := &Balance{
			Amount:         sdkmath.NewUint(a1),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(i1s), End: sdkmath.NewUint(i1e)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(tm1s), End: sdkmath.NewUint(tm1e)}},
		}
		b2 := &Balance{
			Amount:         sdkmath.NewUint(a2),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(i2s), End: sdkmath.NewUint(i2e)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(tm2s), End: sdkmath.NewUint(tm2e)}},
		}

		// AddBalance exercises DeleteBalances + SetBalances on arbitrary overlapping/adjacent/disjoint ranges.
		res, err := AddBalances(ctx, []*Balance{b1, b2}, nil)
		require.NoError(t, err)
		assertNormalizedBalanceRanges(t, res)

		expected := make(map[gridPoint]uint64)
		for tid := i1s; tid <= i1e; tid++ {
			for tm := tm1s; tm <= tm1e; tm++ {
				expected[gridPoint{tid, tm}] += a1
			}
		}
		if a2 > 0 {
			for tid := i2s; tid <= i2e; tid++ {
				for tm := tm2s; tm <= tm2e; tm++ {
					expected[gridPoint{tid, tm}] += a2
				}
			}
		}
		require.Equal(t, expected, materializeBalances(t, res, false))
	})
}
