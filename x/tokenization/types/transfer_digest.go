package types

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"math/big"
	"math/bits"
	"slices"
	"strconv"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

var digestBigOne = big.NewInt(1)

const (
	// TransferDigestDomainV1 is the domain separation prefix for canonical transfer digests.
	TransferDigestDomainV1 = "BitBadges Transfer Digest v1\n"

	// TransferDigestHexLength is the exact length of a lowercase hex-encoded SHA-256 digest.
	TransferDigestHexLength = 64

	// TransferDigestSlabStepGas is charged per (slab interval, entry) check during 2D slab canonicalization.
	TransferDigestSlabStepGas uint64 = 20

	// TransferDigestRangeCopyGas is charged per range copied while assembling a slab's TokenIds set.
	TransferDigestRangeCopyGas uint64 = 10

	// TransferDigestRangeSortGas is charged per n*ceilLog2(n+1) unit when sorting/merging slab range slices.
	TransferDigestRangeSortGas uint64 = 5

	// TransferDigestKeyFormatPerByteGas is charged per byte of the formatted TokenIds slab grouping key.
	TransferDigestKeyFormatPerByteGas uint64 = 2

	// TransferDigestHashBaseGas is the fixed base gas cost for canonical preimage hashing.
	TransferDigestHashBaseGas uint64 = 100

	// TransferDigestHashPerByteGas is charged per preimage byte hashed by SHA-256.
	TransferDigestHashPerByteGas uint64 = 2

	// MaxDigestSlabRangeWork caps the total range copies/merges processed across all 2D slabs
	// during a single transfer digest canonicalization call.
	MaxDigestSlabRangeWork uint64 = 100_000
)

// ValidateTransferDigest validates that digest is strictly 64 lowercase hexadecimal characters (^[0-9a-f]{64}$).
func ValidateTransferDigest(digest string) error {
	if len(digest) != TransferDigestHexLength {
		return sdkerrors.Wrapf(ErrInvalidRequest, "transferDigest must be %d lowercase hex characters, got length %d", TransferDigestHexLength, len(digest))
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "transferDigest must contain only lowercase hex characters (0-9, a-f)")
		}
	}
	return nil
}

func consumeTransferDigestGas(ctx sdk.Context, amount uint64, descriptor string) {
	if amount == 0 || ctx.GasMeter() == nil {
		return
	}
	ctx.GasMeter().ConsumeGas(amount, descriptor)
}

func ceilLog2Uint64(n uint64) uint64 {
	if n <= 1 {
		return 0
	}
	return uint64(bits.Len64(n - 1))
}

func mulUint64Saturating(a, b uint64) uint64 {
	hi, prod := bits.Mul64(a, b)
	if hi != 0 {
		return math.MaxUint64
	}
	return prod
}

func rangeSortGas(count int) uint64 {
	if count <= 0 {
		return 0
	}
	n := uint64(count)
	logFactor := ceilLog2Uint64(n + 1)
	if logFactor == 0 {
		logFactor = 1
	}
	return mulUint64Saturating(mulUint64Saturating(n, logFactor), TransferDigestRangeSortGas)
}

// CanonicalizeBalancesForDigest algebraically canonicalizes balances for transfer digest computation
// without gas metering (for pure off-chain/CLI callers).
func CanonicalizeBalancesForDigest(balances []*Balance) ([]*Balance, error) {
	return CanonicalizeBalancesForDigestWithCtx(sdk.Context{}, balances)
}

// CanonicalizeBalancesForDigestWithCtx algebraically canonicalizes balances into a mathematically
// unique 2D axis-aligned slab partition, metering per-range gas against ctx when ctx.GasMeter() != nil:
//   - Drops nil, zero-amount, and empty-range entries
//   - Validates and merges overlapping/adjacent UintRanges on each entry
//   - Reduces overlaps via BitBadges balance algebra (AddBalances)
//   - Groups non-zero entries by distinct Amount and partitions OwnershipTimes into elementary
//     disjoint intervals Y_k, computing the merged TokenIds set X(Y_k) for each slab and
//     coalescing all slabs sharing the same X(Y_k)
//   - Applies a total deterministic tie-breaking sort:
//     1. Amount ascending
//     2. len(TokenIds) ascending, then element-wise (Start asc, End asc)
//     3. len(OwnershipTimes) ascending, then element-wise (Start asc, End asc)
//
// Rejects an empty canonical balance slice or excessive slab range expansion with an error.
// Does not mutate the caller's input.
func validateAndNormalizeDigestRanges(ranges []*UintRange, errMsg string) ([]*UintRange, error) {
	sorted := true
	for i, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) {
			return nil, sdkerrors.Wrap(ErrInvalidRequest, errMsg)
		}
		if i > 0 && sorted {
			prev := ranges[i-1]
			cmpS := cmpUint(r.Start, prev.Start)
			if cmpS < 0 || (cmpS == 0 && cmpUint(r.End, prev.End) < 0) {
				sorted = false
			}
		}
	}
	if sorted {
		return SortUintRangesAndMergeAdjacentAndIntersecting(ranges), nil
	}
	cp := make([]*UintRange, len(ranges))
	copy(cp, ranges)
	return SortUintRangesAndMergeAdjacentAndIntersecting(cp), nil
}

func normalizeRangesNonMutating(ranges []*UintRange) []*UintRange {
	if len(ranges) <= 1 {
		return SortUintRangesAndMergeAdjacentAndIntersecting(ranges)
	}
	sorted := true
	for i := 1; i < len(ranges); i++ {
		prev, curr := ranges[i-1], ranges[i]
		cmpS := cmpUint(curr.Start, prev.Start)
		if cmpS < 0 || (cmpS == 0 && cmpUint(curr.End, prev.End) < 0) {
			sorted = false
			break
		}
	}
	if sorted {
		return SortUintRangesAndMergeAdjacentAndIntersecting(ranges)
	}
	cp := make([]*UintRange, len(ranges))
	copy(cp, ranges)
	return SortUintRangesAndMergeAdjacentAndIntersecting(cp)
}

func formattedUintRangesKeyLen(ranges []*UintRange) uint64 {
	if len(ranges) == 0 {
		return 0
	}
	var total uint64
	var numBuf [24]byte
	for i, r := range ranges {
		if i > 0 {
			total++ // ','
		}
		if sBI := r.Start.BigIntMut(); sBI.IsUint64() {
			total += uint64(len(strconv.AppendUint(numBuf[:0], sBI.Uint64(), 10)))
		} else {
			total += uint64(len(r.Start.String()))
		}
		total++ // '-'
		if eBI := r.End.BigIntMut(); eBI.IsUint64() {
			total += uint64(len(strconv.AppendUint(numBuf[:0], eBI.Uint64(), 10)))
		} else {
			total += uint64(len(r.End.String()))
		}
	}
	return total
}

func CanonicalizeBalancesForDigestWithCtx(ctx sdk.Context, balances []*Balance) ([]*Balance, error) {
	cleaned := make([]*Balance, 0, len(balances))
	for _, b := range balances {
		if b == nil || b.Amount.IsNil() || isUintZero(b.Amount) {
			continue
		}
		if len(b.TokenIds) == 0 || len(b.OwnershipTimes) == 0 {
			continue
		}

		tokenIds, err := validateAndNormalizeDigestRanges(b.TokenIds, "invalid tokenIds range in transfer balances")
		if err != nil {
			return nil, err
		}

		ownershipTimes, err := validateAndNormalizeDigestRanges(b.OwnershipTimes, "invalid ownershipTimes range in transfer balances")
		if err != nil {
			return nil, err
		}

		cleaned = append(cleaned, &Balance{
			Amount:         b.Amount,
			TokenIds:       tokenIds,
			OwnershipTimes: ownershipTimes,
		})
	}

	if len(cleaned) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	reduced, err := AddBalances(ctx, cleaned, []*Balance{})
	if err != nil {
		return nil, sdkerrors.Wrap(err, "failed to canonicalize balances for transfer digest")
	}

	return canonicalizeReducedBalancesForDigest(ctx, reduced)
}

type digestAmountGroup struct {
	amount  sdkmath.Uint
	entries []*Balance
}

func canonicalizeReducedBalancesForDigest(ctx sdk.Context, reduced []*Balance) ([]*Balance, error) {
	groups := make([]digestAmountGroup, 0, min(len(reduced), 8))
	var u64Idx map[uint64]int
	var bigIdx map[string]int

	for _, b := range reduced {
		if b == nil || b.Amount.IsNil() || isUintZero(b.Amount) || len(b.TokenIds) == 0 || len(b.OwnershipTimes) == 0 {
			continue
		}
		norm := &Balance{
			Amount:         b.Amount,
			TokenIds:       normalizeRangesNonMutating(b.TokenIds),
			OwnershipTimes: normalizeRangesNonMutating(b.OwnershipTimes),
		}

		if aBI := b.Amount.BigIntMut(); aBI.IsUint64() {
			av := aBI.Uint64()
			if len(groups) == 0 {
				groups = append(groups, digestAmountGroup{amount: b.Amount, entries: []*Balance{norm}})
				continue
			}
			if u64Idx == nil {
				if gBI := groups[0].amount.BigIntMut(); gBI.IsUint64() && gBI.Uint64() == av {
					groups[0].entries = append(groups[0].entries, norm)
					continue
				}
				u64Idx = make(map[uint64]int, 4)
				for idx, g := range groups {
					if gBI := g.amount.BigIntMut(); gBI.IsUint64() {
						u64Idx[gBI.Uint64()] = idx
					}
				}
			}
			if idx, exists := u64Idx[av]; exists {
				groups[idx].entries = append(groups[idx].entries, norm)
			} else {
				u64Idx[av] = len(groups)
				groups = append(groups, digestAmountGroup{amount: b.Amount, entries: []*Balance{norm}})
			}
		} else {
			key := b.Amount.String()
			if bigIdx == nil {
				bigIdx = make(map[string]int, 4)
			}
			if idx, exists := bigIdx[key]; exists {
				groups[idx].entries = append(groups[idx].entries, norm)
			} else {
				bigIdx[key] = len(groups)
				groups = append(groups, digestAmountGroup{amount: b.Amount, entries: []*Balance{norm}})
			}
		}
	}

	if len(groups) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	if len(groups) > 1 {
		slices.SortFunc(groups, func(a, b digestAmountGroup) int {
			return cmpUint(a.amount, b.amount)
		})
	}

	var totalSlabRangeWork uint64
	addSlabRangeWork := func(delta uint64) error {
		if delta > MaxDigestSlabRangeWork || totalSlabRangeWork > MaxDigestSlabRangeWork-delta {
			return sdkerrors.Wrapf(ErrInvalidRequest, "transfer digest slab range work exceeds maximum allowed (%d)", MaxDigestSlabRangeWork)
		}
		totalSlabRangeWork += delta
		return nil
	}

	bigOne := digestBigOne
	canonical := make([]*Balance, 0, len(reduced))

	for gIdx := range groups {
		amount := groups[gIdx].amount
		entries := groups[gIdx].entries

		// Fast path for single normalized entry per distinct amount:
		// OwnershipTimes has R disjoint non-adjacent ranges and TokenIds has T normalized ranges,
		// so the 2D slab partition is already e0 itself. When the exact work & gas budgets fit
		// without hitting MaxDigestSlabRangeWork or OOG/overflow, charge the exact equivalent gas
		// directly without allocating event slices, maps, or formatting keys.
		if len(entries) == 1 {
			e0 := entries[0]
			rCount := uint64(len(e0.OwnershipTimes))
			tCount := uint64(len(e0.TokenIds))
			hiRT, rtProd := bits.Mul64(rCount, tCount)
			workA, cA := bits.Add64(rCount, rtProd, 0)
			workTotal, cB := bits.Add64(workA, rCount, 0)

			if hiRT == 0 && cA == 0 && cB == 0 &&
				workTotal <= MaxDigestSlabRangeWork &&
				totalSlabRangeWork <= MaxDigestSlabRangeWork-workTotal {
				xKeyLen := formattedUintRangesKeyLen(e0.TokenIds)
				hiCopy, copyGas := bits.Mul64(tCount, TransferDigestRangeCopyGas)
				hiKey, keyGas := bits.Mul64(xKeyLen, TransferDigestKeyFormatPerByteGas)
				hi2R, twoR := bits.Mul64(rCount, 2)
				if hiCopy == 0 && hiKey == 0 && hi2R == 0 && twoR <= uint64(math.MaxInt) {
					sortEventsGas := rangeSortGas(int(twoR))
					sortTokGas := rangeSortGas(len(e0.TokenIds))
					sortTimesGas := rangeSortGas(len(e0.OwnershipTimes))

					perActive, c1 := bits.Add64(TransferDigestSlabStepGas, copyGas, 0)
					perActive, c2 := bits.Add64(perActive, sortTokGas, 0)
					perActive, c3 := bits.Add64(perActive, keyGas, 0)
					hiAct, activeGas := bits.Mul64(rCount, perActive)
					hiGap, gapGas := bits.Mul64(rCount-1, TransferDigestSlabStepGas)

					if c1 == 0 && c2 == 0 && c3 == 0 && hiAct == 0 && hiGap == 0 {
						sumG, cg1 := bits.Add64(sortEventsGas, activeGas, 0)
						sumG, cg2 := bits.Add64(sumG, gapGas, 0)
						sumG, cg3 := bits.Add64(sumG, sortTimesGas, 0)
						if cg1 == 0 && cg2 == 0 && cg3 == 0 {
							gm := ctx.GasMeter()
							if gm == nil || canBatchGas(gm, sumG) {
								totalSlabRangeWork += workTotal
								consumeTransferDigestGas(ctx, sumG, "transfer digest slab scan")
								canonical = append(canonical, e0)
								continue
							}
						}
					}
				}
			}
		}

		allUint64 := true
		totalRanges := 0
		for _, e := range entries {
			if err := addSlabRangeWork(uint64(len(e.OwnershipTimes))); err != nil {
				return nil, err
			}
			totalRanges += len(e.OwnershipTimes)
			if allUint64 {
				for _, r := range e.OwnershipTimes {
					if !r.End.BigIntMut().IsUint64() {
						allUint64 = false
						break
					}
				}
			}
		}

		xByKey := make(map[string][]*UintRange)
		timesByKey := make(map[string][]*UintRange)
		keyOrder := make([]string, 0)

		activeIdx := make([]int, 0, len(entries))
		activePos := make([]int, len(entries))
		for i := range activePos {
			activePos[i] = -1
		}
		var activeTokenCount uint64
		var coveringBuf []*UintRange
		singleEntryKeys := make([]string, len(entries))
		hasSingleKey := make([]bool, len(entries))

		addActive := func(eIdx int) {
			if activePos[eIdx] >= 0 {
				return
			}
			activePos[eIdx] = len(activeIdx)
			activeIdx = append(activeIdx, eIdx)
			activeTokenCount += uint64(len(entries[eIdx].TokenIds))
		}
		removeActive := func(eIdx int) {
			pos := activePos[eIdx]
			if pos < 0 {
				return
			}
			lastPos := len(activeIdx) - 1
			lastIdx := activeIdx[lastPos]
			activeIdx[pos] = lastIdx
			activePos[lastIdx] = pos
			activeIdx = activeIdx[:lastPos]
			activePos[eIdx] = -1
			activeTokenCount -= uint64(len(entries[eIdx].TokenIds))
		}

		processSlab := func(getSlabBounds func() (sdkmath.Uint, sdkmath.Uint)) error {
			slabStepGas := mulUint64Saturating(uint64(len(entries)), TransferDigestSlabStepGas)
			rangeCopyGas := mulUint64Saturating(activeTokenCount, TransferDigestRangeCopyGas)
			slabTotalGas, carry := bits.Add64(slabStepGas, rangeCopyGas, 0)

			workFits := activeTokenCount <= MaxDigestSlabRangeWork && totalSlabRangeWork <= MaxDigestSlabRangeWork-activeTokenCount
			canBatchGas := workFits && carry == 0 && slabStepGas != math.MaxUint64 && rangeCopyGas != math.MaxUint64
			if canBatchGas {
				if gm := ctx.GasMeter(); gm != nil {
					canBatchGas = !gm.IsPastLimit() &&
						slabTotalGas <= gm.GasRemaining() &&
						slabTotalGas <= math.MaxUint64-gm.GasConsumed()
				}
			}

			if canBatchGas {
				totalSlabRangeWork += activeTokenCount
				consumeTransferDigestGas(ctx, slabTotalGas, "transfer digest slab scan")
				if len(activeIdx) == 0 {
					return nil
				}

				yStart, yEnd := getSlabBounds()

				if len(activeIdx) == 1 {
					eIdx := activeIdx[0]
					e := entries[eIdx]
					consumeTransferDigestGas(ctx, rangeSortGas(len(e.TokenIds)), "transfer digest range merge")
					if !hasSingleKey[eIdx] {
						singleEntryKeys[eIdx] = formatUintRangesKey(e.TokenIds)
						hasSingleKey[eIdx] = true
					}
					xKey := singleEntryKeys[eIdx]
					consumeTransferDigestGas(
						ctx,
						mulUint64Saturating(uint64(len(xKey)), TransferDigestKeyFormatPerByteGas),
						"transfer digest key format",
					)
					if _, exists := xByKey[xKey]; !exists {
						xByKey[xKey] = e.TokenIds
						keyOrder = append(keyOrder, xKey)
					}
					timesByKey[xKey] = append(timesByKey[xKey], CreateUintRange(yStart, yEnd))
					return nil
				}

				coveringBuf = coveringBuf[:0]
				if cap(coveringBuf) < int(activeTokenCount) {
					coveringBuf = make([]*UintRange, 0, activeTokenCount)
				}
				for _, eIdx := range activeIdx {
					coveringBuf = append(coveringBuf, entries[eIdx].TokenIds...)
				}

				consumeTransferDigestGas(ctx, rangeSortGas(len(coveringBuf)), "transfer digest range merge")
				mergedX := SortUintRangesAndMergeAdjacentAndIntersecting(coveringBuf)
				xKey := formatUintRangesKey(mergedX)
				consumeTransferDigestGas(
					ctx,
					mulUint64Saturating(uint64(len(xKey)), TransferDigestKeyFormatPerByteGas),
					"transfer digest key format",
				)
				if _, exists := xByKey[xKey]; !exists {
					xByKey[xKey] = mergedX
					keyOrder = append(keyOrder, xKey)
				}
				timesByKey[xKey] = append(timesByKey[xKey], CreateUintRange(yStart, yEnd))
				return nil
			}

			// Exact entry-by-entry fallback when this slab would exceed MaxDigestSlabRangeWork
			// or trigger OOG/overflow on a finite GasMeter, preserving exact GasConsumed and
			// panic descriptor parity.
			coveringBuf = coveringBuf[:0]
			for eIdx, e := range entries {
				consumeTransferDigestGas(ctx, TransferDigestSlabStepGas, "transfer digest slab scan")
				if activePos[eIdx] >= 0 {
					tokenCount := uint64(len(e.TokenIds))
					if err := addSlabRangeWork(tokenCount); err != nil {
						return err
					}
					consumeTransferDigestGas(
						ctx,
						mulUint64Saturating(tokenCount, TransferDigestRangeCopyGas),
						"transfer digest range copy",
					)
					coveringBuf = append(coveringBuf, e.TokenIds...)
				}
			}

			if len(coveringBuf) == 0 {
				return nil
			}

			yStart, yEnd := getSlabBounds()
			consumeTransferDigestGas(ctx, rangeSortGas(len(coveringBuf)), "transfer digest range merge")
			mergedX := SortUintRangesAndMergeAdjacentAndIntersecting(coveringBuf)
			xKey := formatUintRangesKey(mergedX)
			consumeTransferDigestGas(
				ctx,
				mulUint64Saturating(uint64(len(xKey)), TransferDigestKeyFormatPerByteGas),
				"transfer digest key format",
			)
			if _, exists := xByKey[xKey]; !exists {
				xByKey[xKey] = mergedX
				keyOrder = append(keyOrder, xKey)
			}
			timesByKey[xKey] = append(timesByKey[xKey], CreateUintRange(yStart, yEnd))
			return nil
		}

		if allUint64 {
			events := make([]slabEventU64, 0, totalRanges*2)
			for eIdx, e := range entries {
				for _, r := range e.OwnershipTimes {
					startU64 := r.Start.BigIntMut().Uint64()
					endU64 := r.End.BigIntMut().Uint64()
					var endBound slabBoundU64
					if endU64 == math.MaxUint64 {
						endBound = slabBoundU64{overflow: true}
					} else {
						endBound = slabBoundU64{val: endU64 + 1}
					}
					events = append(events,
						slabEventU64{bound: slabBoundU64{val: startU64}, entryIdx: eIdx, isEnd: false},
						slabEventU64{bound: endBound, entryIdx: eIdx, isEnd: true},
					)
				}
			}

			consumeTransferDigestGas(ctx, rangeSortGas(len(events)), "transfer digest boundary sort")
			slices.SortFunc(events, cmpSlabEventU64)

			for evPtr := 0; evPtr < len(events); {
				curBound := events[evPtr].bound
				for evPtr < len(events) && events[evPtr].bound == curBound {
					if events[evPtr].isEnd {
						removeActive(events[evPtr].entryIdx)
					} else {
						addActive(events[evPtr].entryIdx)
					}
					evPtr++
				}
				if evPtr >= len(events) {
					break
				}
				nextBound := events[evPtr].bound
				if err := processSlab(func() (sdkmath.Uint, sdkmath.Uint) {
					yStart := sdkmath.NewUint(curBound.val)
					var yEnd sdkmath.Uint
					if nextBound.overflow {
						yEnd = sdkmath.NewUint(math.MaxUint64)
					} else {
						yEnd = sdkmath.NewUint(nextBound.val - 1)
					}
					return yStart, yEnd
				}); err != nil {
					return nil, err
				}
			}
		} else {
			events := make([]slabEventBig, 0, totalRanges*2)
			for eIdx, e := range entries {
				for _, r := range e.OwnershipTimes {
					events = append(events,
						slabEventBig{bound: new(big.Int).Set(r.Start.BigIntMut()), entryIdx: eIdx, isEnd: false},
						slabEventBig{bound: new(big.Int).Add(r.End.BigIntMut(), bigOne), entryIdx: eIdx, isEnd: true},
					)
				}
			}

			consumeTransferDigestGas(ctx, rangeSortGas(len(events)), "transfer digest boundary sort")
			slices.SortFunc(events, cmpSlabEventBig)

			for evPtr := 0; evPtr < len(events); {
				curBound := events[evPtr].bound
				for evPtr < len(events) && events[evPtr].bound.Cmp(curBound) == 0 {
					if events[evPtr].isEnd {
						removeActive(events[evPtr].entryIdx)
					} else {
						addActive(events[evPtr].entryIdx)
					}
					evPtr++
				}
				if evPtr >= len(events) {
					break
				}
				nextBound := events[evPtr].bound
				if err := processSlab(func() (sdkmath.Uint, sdkmath.Uint) {
					yStart := sdkmath.NewUintFromBigInt(curBound)
					yEnd := sdkmath.NewUintFromBigInt(new(big.Int).Sub(nextBound, bigOne))
					return yStart, yEnd
				}); err != nil {
					return nil, err
				}
			}
		}

		for _, xKey := range keyOrder {
			times := timesByKey[xKey]
			if err := addSlabRangeWork(uint64(len(times))); err != nil {
				return nil, err
			}
			consumeTransferDigestGas(ctx, rangeSortGas(len(times)), "transfer digest ownership times merge")
			mergedY := SortUintRangesAndMergeAdjacentAndIntersecting(times)
			canonical = append(canonical, &Balance{
				Amount:         amount,
				TokenIds:       xByKey[xKey],
				OwnershipTimes: mergedY,
			})
		}
	}

	if len(canonical) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	if len(canonical) > 1 {
		slices.SortFunc(canonical, compareCanonicalBalancesForDigest)
	}

	return canonical, nil
}

func appendLPString(buf []byte, s string, numBuf *[24]byte) []byte {
	buf = strconv.AppendInt(buf, int64(len(s)), 10)
	buf = append(buf, ':')
	return append(buf, s...)
}

func appendLPInt(buf []byte, n int, numBuf *[24]byte) []byte {
	val := strconv.AppendInt(numBuf[:0], int64(n), 10)
	buf = strconv.AppendInt(buf, int64(len(val)), 10)
	buf = append(buf, ':')
	return append(buf, val...)
}

func appendLPUint(buf []byte, u sdkmath.Uint, numBuf *[24]byte) []byte {
	if bi := u.BigIntMut(); bi.IsUint64() {
		val := strconv.AppendUint(numBuf[:0], bi.Uint64(), 10)
		buf = strconv.AppendInt(buf, int64(len(val)), 10)
		buf = append(buf, ':')
		return append(buf, val...)
	}
	s := u.String()
	buf = strconv.AppendInt(buf, int64(len(s)), 10)
	buf = append(buf, ':')
	return append(buf, s...)
}

func buildTransferDigestPreimageBytes(ctx sdk.Context, from string, to string, balances []*Balance) ([]byte, error) {
	if from == "" {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "from address cannot be empty for transfer digest")
	}
	if to == "" {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "to address cannot be empty for transfer digest")
	}

	canonical, err := CanonicalizeBalancesForDigestWithCtx(ctx, balances)
	if err != nil {
		return nil, err
	}

	totalRanges := 0
	for _, b := range canonical {
		totalRanges += len(b.TokenIds) + len(b.OwnershipTimes)
	}
	estCap := len(TransferDigestDomainV1) + len(from) + len(to) + 32 + len(canonical)*24 + totalRanges*24
	buf := make([]byte, 0, estCap)
	var numBuf [24]byte

	buf = append(buf, TransferDigestDomainV1...)
	buf = appendLPString(buf, from, &numBuf)
	buf = appendLPString(buf, to, &numBuf)
	buf = appendLPInt(buf, len(canonical), &numBuf)
	for _, b := range canonical {
		buf = appendLPUint(buf, b.Amount, &numBuf)
		buf = appendLPInt(buf, len(b.TokenIds), &numBuf)
		for _, r := range b.TokenIds {
			buf = appendLPUint(buf, r.Start, &numBuf)
			buf = appendLPUint(buf, r.End, &numBuf)
		}
		buf = appendLPInt(buf, len(b.OwnershipTimes), &numBuf)
		for _, t := range b.OwnershipTimes {
			buf = appendLPUint(buf, t.Start, &numBuf)
			buf = appendLPUint(buf, t.End, &numBuf)
		}
	}

	return buf, nil
}

// TransferDigestPreimage returns the exact length-prefixed UTF-8 preimage hashed by ComputeTransferDigest.
func TransferDigestPreimage(from string, to string, balances []*Balance) (string, error) {
	return TransferDigestPreimageWithCtx(sdk.Context{}, from, to, balances)
}

// TransferDigestPreimageWithCtx returns the exact length-prefixed UTF-8 preimage hashed by
// ComputeTransferDigestWithCtx, metering canonicalization gas against ctx when ctx.GasMeter() != nil.
func TransferDigestPreimageWithCtx(ctx sdk.Context, from string, to string, balances []*Balance) (string, error) {
	buf, err := buildTransferDigestPreimageBytes(ctx, from, to, balances)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

// ComputeTransferDigest computes the canonical SHA-256 hex digest (64 lowercase hex chars)
// binding a single transfer leg (from, to, balances) without gas metering.
func ComputeTransferDigest(from string, to string, balances []*Balance) (string, error) {
	return ComputeTransferDigestWithCtx(sdk.Context{}, from, to, balances)
}

// ComputeTransferDigestWithCtx computes the canonical SHA-256 hex digest (64 lowercase hex chars)
// binding a single transfer leg (from, to, balances), metering canonicalization and hashing gas
// against ctx when ctx.GasMeter() != nil.
func ComputeTransferDigestWithCtx(ctx sdk.Context, from string, to string, balances []*Balance) (string, error) {
	preimageBytes, err := buildTransferDigestPreimageBytes(ctx, from, to, balances)
	if err != nil {
		return "", err
	}
	consumeTransferDigestGas(
		ctx,
		TransferDigestHashBaseGas+mulUint64Saturating(uint64(len(preimageBytes)), TransferDigestHashPerByteGas),
		"transfer digest sha256",
	)
	sum := sha256.Sum256(preimageBytes)
	var hexBuf [TransferDigestHexLength]byte
	hex.Encode(hexBuf[:], sum[:])
	return string(hexBuf[:]), nil
}

type slabBoundU64 struct {
	val      uint64
	overflow bool // true represents 2^64 (math.MaxUint64 + 1)
}

type slabEventU64 struct {
	bound    slabBoundU64
	entryIdx int
	isEnd    bool
}

func cmpSlabEventU64(a, b slabEventU64) int {
	if a.bound.overflow != b.bound.overflow {
		if a.bound.overflow {
			return 1
		}
		return -1
	}
	if a.bound.val < b.bound.val {
		return -1
	}
	if a.bound.val > b.bound.val {
		return 1
	}
	if a.isEnd != b.isEnd {
		if a.isEnd {
			return -1
		}
		return 1
	}
	if a.entryIdx < b.entryIdx {
		return -1
	}
	if a.entryIdx > b.entryIdx {
		return 1
	}
	return 0
}

type slabEventBig struct {
	bound    *big.Int
	entryIdx int
	isEnd    bool
}

func cmpSlabEventBig(a, b slabEventBig) int {
	if c := a.bound.Cmp(b.bound); c != 0 {
		return c
	}
	if a.isEnd != b.isEnd {
		if a.isEnd {
			return -1
		}
		return 1
	}
	if a.entryIdx < b.entryIdx {
		return -1
	}
	if a.entryIdx > b.entryIdx {
		return 1
	}
	return 0
}

func formatUintRangesKey(ranges []*UintRange) string {
	if len(ranges) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(ranges) * 16)
	var numBuf [20]byte
	for i, r := range ranges {
		if i > 0 {
			b.WriteByte(',')
		}
		if sBI := r.Start.BigIntMut(); sBI.IsUint64() {
			b.Write(strconv.AppendUint(numBuf[:0], sBI.Uint64(), 10))
		} else {
			b.WriteString(r.Start.String())
		}
		b.WriteByte('-')
		if eBI := r.End.BigIntMut(); eBI.IsUint64() {
			b.Write(strconv.AppendUint(numBuf[:0], eBI.Uint64(), 10))
		} else {
			b.WriteString(r.End.String())
		}
	}
	return b.String()
}

func compareCanonicalBalancesForDigest(a, b *Balance) int {
	if cmp := cmpUint(a.Amount, b.Amount); cmp != 0 {
		return cmp
	}
	if cmp := compareUintRangesLenFirst(a.TokenIds, b.TokenIds); cmp != 0 {
		return cmp
	}
	return compareUintRangesLenFirst(a.OwnershipTimes, b.OwnershipTimes)
}

func compareUintRangesLenFirst(a, b []*UintRange) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	for i := range a {
		if cmp := cmpUint(a[i].Start, b[i].Start); cmp != 0 {
			return cmp
		}
		if cmp := cmpUint(a[i].End, b[i].End); cmp != 0 {
			return cmp
		}
	}
	return 0
}
