package types

import (
	"math"
	"slices"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
)

func subOneUint(u sdkmath.Uint) sdkmath.Uint {
	if bi := u.BigIntMut(); bi.IsUint64() {
		return newUintFromU64(bi.Uint64() - 1)
	}
	return u.Sub(oneBalanceUint)
}

func addOneUint(u sdkmath.Uint) sdkmath.Uint {
	if bi := u.BigIntMut(); bi.IsUint64() {
		if v := bi.Uint64(); v < math.MaxUint64 {
			return newUintFromU64(v + 1)
		}
	}
	return u.Add(oneBalanceUint)
}

type u64Span struct {
	start uint64
	end   uint64
}

func cmpU64SpanByStart(a, b u64Span) int {
	if a.start < b.start {
		return -1
	}
	if a.start > b.start {
		return 1
	}
	return 0
}

func slabToRangePtrs(slab []UintRange) []*UintRange {
	if len(slab) == 0 {
		return []*UintRange{}
	}
	out := make([]*UintRange, len(slab))
	for i := range slab {
		out[i] = &slab[i]
	}
	return out
}

func materializeUintSpans(spans []uintSpan) []*UintRange {
	if len(spans) == 0 {
		return []*UintRange{}
	}
	slab := make([]UintRange, len(spans))
	out := make([]*UintRange, len(spans))
	for i := range spans {
		slab[i] = UintRange{Start: spans[i].start, End: spans[i].end}
		out[i] = &slab[i]
	}
	return out
}

// Helper function to make code more readable
func CreateUintRange(start sdkmath.Uint, end sdkmath.Uint) *UintRange {
	return &UintRange{
		Start: start,
		End:   end,
	}
}

func DeepCopyRanges(ranges []*UintRange) []*UintRange {
	if len(ranges) == 0 {
		return []*UintRange{}
	}
	slab := make([]UintRange, len(ranges))
	newRanges := make([]*UintRange, len(ranges))
	for i, rangeObject := range ranges {
		slab[i] = UintRange{
			Start: rangeObject.Start,
			End:   rangeObject.End,
		}
		newRanges[i] = &slab[i]
	}
	return newRanges
}

// SearchUintRangesForUint64 is the uint64 specialization of SearchUintRangesForUint,
// avoiding big.Int/sdkmath.Uint allocation on the common uint64 fast path while falling
// back to SearchUintRangesForUint for >MaxUint64 or non-canonical/overlapping ranges.
func SearchUintRangesForUint64(idU64 uint64, uintRanges []*UintRange) (bool, error) {
	n := len(uintRanges)
	if n == 0 {
		return false, nil
	}
	found := false
	checked := false
	var prevEnd uint64
	for i := 0; i < n; i++ {
		r := uintRanges[i]
		if r == nil || r.Start.IsNil() || r.End.IsNil() {
			return searchUintRangesForUintSlow(NewUintFromU64(idU64), uintRanges)
		}
		sBI := r.Start.BigIntMut()
		eBI := r.End.BigIntMut()
		if !sBI.IsUint64() || !eBI.IsUint64() {
			return SearchUintRangesForUint(NewUintFromU64(idU64), uintRanges)
		}
		s := sBI.Uint64()
		e := eBI.Uint64()
		if s > e || (i > 0 && prevEnd >= s) {
			return searchUintRangesForUintSlow(NewUintFromU64(idU64), uintRanges)
		}
		if !checked {
			if s > idU64 {
				checked = true
			} else if e >= idU64 {
				found = true
				checked = true
			}
		}
		prevEnd = e
	}
	return found, nil
}

// Search ID ranges for a specific ID. Returns [found, err].
func SearchUintRangesForUint(id sdkmath.Uint, uintRanges []*UintRange) (bool, error) {
	n := len(uintRanges)
	if n == 0 {
		return false, nil
	}
	if id.IsNil() {
		return searchUintRangesForUintSlow(id, uintRanges)
	}

	// Zero-allocation single-pass uint64 fast path for strictly sorted, non-overlapping,
	// valid uint64 ranges. Falls back to the big-int single-pass path for > MaxUint64
	// and to DeepCopy + SortUintRangesAndMerge if any range is nil, inverted, out of
	// order, or overlapping so ErrRangesOverlap and all edge-case semantics remain 100% identical.
	if idBI := id.BigIntMut(); idBI.IsUint64() {
		idU64 := idBI.Uint64()
		found := false
		checked := false
		var prevEnd uint64
		allU64 := true
		for i := 0; i < n; i++ {
			r := uintRanges[i]
			if r == nil || r.Start.IsNil() || r.End.IsNil() {
				return searchUintRangesForUintSlow(id, uintRanges)
			}
			sBI := r.Start.BigIntMut()
			eBI := r.End.BigIntMut()
			if !sBI.IsUint64() || !eBI.IsUint64() {
				allU64 = false
				break
			}
			s := sBI.Uint64()
			e := eBI.Uint64()
			if s > e || (i > 0 && prevEnd >= s) {
				return searchUintRangesForUintSlow(id, uintRanges)
			}
			if !checked {
				if s > idU64 {
					checked = true
				} else if e >= idU64 {
					found = true
					checked = true
				}
			}
			prevEnd = e
		}
		if allU64 {
			return found, nil
		}
	}

	found := false
	checked := false
	var prevEnd sdkmath.Uint
	for i := 0; i < n; i++ {
		r := uintRanges[i]
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) || (i > 0 && !prevEnd.LT(r.Start)) {
			return searchUintRangesForUintSlow(id, uintRanges)
		}
		if !checked {
			if r.Start.GT(id) {
				checked = true
			} else if r.End.GTE(id) {
				found = true
				checked = true
			}
		}
		prevEnd = r.End
	}

	return found, nil
}

func searchUintRangesForUintSlow(id sdkmath.Uint, uintRanges []*UintRange) (bool, error) {
	ranges := DeepCopyRanges(uintRanges)
	ranges, err := SortUintRangesAndMerge(ranges, false)
	if err != nil {
		return false, err
	}

	// Binary search because ID ranges will be sorted
	low := 0
	high := len(ranges) - 1
	for low <= high {
		// Use safer median calculation to prevent potential overflow
		median := low + (high-low)/2
		currRange := ranges[median]

		if currRange.Start.LTE(id) && currRange.End.GTE(id) {
			return true, nil
		} else if currRange.Start.GT(id) {
			high = median - 1
		} else {
			low = median + 1
		}
	}

	return false, nil
}

type uintSpan struct {
	start sdkmath.Uint
	end   sdkmath.Uint
}

func cmpUintSpanByStart(a, b uintSpan) int {
	return cmpUint(a.start, b.start)
}

func classifyValidSortedU64(ranges []*UintRange) (valid bool, sorted bool, allU64 bool) {
	sorted = true
	allU64 = true
	var prevStartU64 uint64
	for i, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() {
			return false, false, false
		}
		if allU64 {
			sBI := r.Start.BigIntMut()
			eBI := r.End.BigIntMut()
			if sBI.IsUint64() && eBI.IsUint64() {
				s := sBI.Uint64()
				e := eBI.Uint64()
				if s > e {
					return false, false, false
				}
				if i > 0 && sorted && s < prevStartU64 {
					sorted = false
				}
				prevStartU64 = s
				continue
			}
			allU64 = false
		}
		if r.Start.GT(r.End) {
			return false, false, false
		}
		if i > 0 && sorted && r.Start.LT(ranges[i-1].Start) {
			sorted = false
		}
	}
	return true, sorted, allU64
}

func classifyStrictlySortedDisjoint(ranges []*UintRange) (ok bool, allU64 bool) {
	allU64 = true
	var prevEndU64 uint64
	for i, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() {
			return false, false
		}
		if allU64 {
			sBI := r.Start.BigIntMut()
			eBI := r.End.BigIntMut()
			if sBI.IsUint64() && eBI.IsUint64() {
				s := sBI.Uint64()
				e := eBI.Uint64()
				if s > e || (i > 0 && prevEndU64 >= s) {
					return false, false
				}
				prevEndU64 = e
				continue
			}
			allU64 = false
		}
		if r.Start.GT(r.End) {
			return false, false
		}
		if i > 0 && !ranges[i-1].End.LT(r.Start) {
			return false, false
		}
	}
	return true, allU64
}

func InvertUintRanges(uintRanges []*UintRange, minId sdkmath.Uint, maxId sdkmath.Uint) []*UintRange {
	if len(uintRanges) == 0 {
		return []*UintRange{CreateUintRange(minId, maxId)}
	}
	if minId.IsNil() || maxId.IsNil() || minId.GT(maxId) {
		return invertUintRangesSlow(uintRanges, minId, maxId)
	}

	valid, sorted, allU64 := classifyValidSortedU64(uintRanges)
	if !valid {
		return invertUintRangesSlow(uintRanges, minId, maxId)
	}

	if allU64 && minId.BigIntMut().IsUint64() && maxId.BigIntMut().IsUint64() {
		minU64 := minId.BigIntMut().Uint64()
		maxU64 := maxId.BigIntMut().Uint64()

		if sorted {
			slab := make([]UintRange, 0, len(uintRanges)+1)
			cursor := minU64
			cursorUint := minId
			for _, r := range uintRanges {
				rs := r.Start.BigIntMut().Uint64()
				re := r.End.BigIntMut().Uint64()
				if re < minU64 {
					continue
				}
				if rs > maxU64 {
					break
				}
				if rs < minU64 {
					rs = minU64
				}
				if re > maxU64 {
					re = maxU64
				}
				if rs > cursor {
					if cursorUint.IsNil() {
						cursorUint = newUintFromU64(cursor)
					}
					slab = append(slab, UintRange{Start: cursorUint, End: newUintFromU64(rs - 1)})
				}
				if re >= cursor {
					if re == maxU64 {
						return slabToRangePtrs(slab)
					}
					cursor = re + 1
					cursorUint = sdkmath.Uint{}
				}
			}
			if cursorUint.IsNil() {
				cursorUint = newUintFromU64(cursor)
			}
			slab = append(slab, UintRange{Start: cursorUint, End: maxId})
			return slabToRangePtrs(slab)
		}

		var spanArr [32]u64Span
		var spans []u64Span
		if len(uintRanges) <= len(spanArr) {
			spans = spanArr[:0]
		} else {
			spans = make([]u64Span, 0, len(uintRanges))
		}
		for _, r := range uintRanges {
			rs := r.Start.BigIntMut().Uint64()
			re := r.End.BigIntMut().Uint64()
			if re < minU64 || rs > maxU64 {
				continue
			}
			if rs < minU64 {
				rs = minU64
			}
			if re > maxU64 {
				re = maxU64
			}
			spans = append(spans, u64Span{start: rs, end: re})
		}
		if len(spans) == 0 {
			return []*UintRange{CreateUintRange(minId, maxId)}
		}

		slices.SortFunc(spans, cmpU64SpanByStart)

		slab := make([]UintRange, 0, len(spans)+1)
		cursor := minU64
		cursorUint := minId
		for _, sp := range spans {
			if sp.start > cursor {
				if cursorUint.IsNil() {
					cursorUint = newUintFromU64(cursor)
				}
				slab = append(slab, UintRange{Start: cursorUint, End: newUintFromU64(sp.start - 1)})
			}
			if sp.end >= cursor {
				if sp.end == maxU64 {
					return slabToRangePtrs(slab)
				}
				cursor = sp.end + 1
				cursorUint = sdkmath.Uint{}
			}
		}
		if cursorUint.IsNil() {
			cursorUint = newUintFromU64(cursor)
		}
		slab = append(slab, UintRange{Start: cursorUint, End: maxId})
		return slabToRangePtrs(slab)
	}

	if sorted {
		// O(n) linear sweep for big-int inputs already sorted by Start.
		outSpans := make([]uintSpan, 0, len(uintRanges)+1)
		cursor := minId
		for _, r := range uintRanges {
			if r.End.LT(minId) {
				continue
			}
			if r.Start.GT(maxId) {
				break
			}
			s := r.Start
			if s.LT(minId) {
				s = minId
			}
			e := r.End
			if e.GT(maxId) {
				e = maxId
			}
			if s.GT(cursor) {
				// Underflow impossible: s > cursor >= minId >= 0.
				outSpans = append(outSpans, uintSpan{start: cursor, end: subOneUint(s)})
			}
			if e.GTE(cursor) {
				if e.Equal(maxId) {
					// Avoids overflow when maxId == MaxUint256.
					return materializeUintSpans(outSpans)
				}
				cursor = addOneUint(e)
			}
		}
		outSpans = append(outSpans, uintSpan{start: cursor, end: maxId})
		return materializeUintSpans(outSpans)
	}

	// Unsorted valid big-int inputs: collect clamped overlapping spans, sort O(n log n), sweep O(n).
	spans := make([]uintSpan, 0, len(uintRanges))
	for _, r := range uintRanges {
		if r.End.LT(minId) || r.Start.GT(maxId) {
			continue
		}
		s := r.Start
		if s.LT(minId) {
			s = minId
		}
		e := r.End
		if e.GT(maxId) {
			e = maxId
		}
		spans = append(spans, uintSpan{start: s, end: e})
	}
	if len(spans) == 0 {
		return []*UintRange{CreateUintRange(minId, maxId)}
	}

	slices.SortFunc(spans, cmpUintSpanByStart)

	outSpans := make([]uintSpan, 0, len(spans)+1)
	cursor := minId
	for _, sp := range spans {
		if sp.start.GT(cursor) {
			// Underflow impossible: sp.start > cursor >= minId >= 0.
			outSpans = append(outSpans, uintSpan{start: cursor, end: subOneUint(sp.start)})
		}
		if sp.end.GTE(cursor) {
			if sp.end.Equal(maxId) {
				// Avoids overflow when maxId == MaxUint256.
				return materializeUintSpans(outSpans)
			}
			cursor = addOneUint(sp.end)
		}
	}
	outSpans = append(outSpans, uintSpan{start: cursor, end: maxId})
	return materializeUintSpans(outSpans)
}

func invertUintRangesSlow(uintRanges []*UintRange, minId sdkmath.Uint, maxId sdkmath.Uint) []*UintRange {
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

// Removes all ids within an id range from an id range.
// Removing can make this range be split into 0, 1, or 2 new ranges.
// Returns if anything was removed or not
func RemoveUintRangeFromUintRange(idxsToRemove *UintRange, rangeObject *UintRange) ([]*UintRange, []*UintRange) {
	if idxsToRemove.End.LT(rangeObject.Start) || idxsToRemove.Start.GT(rangeObject.End) {
		// idxsToRemove doesn't overlap with rangeObject, so nothing is removed
		return []*UintRange{rangeObject}, []*UintRange{}
	}

	if idxsToRemove.Start.LTE(rangeObject.Start) && idxsToRemove.End.GTE(rangeObject.End) {
		// idxsToRemove fully contains rangeObject, so nothing is left
		return nil, []*UintRange{rangeObject}
	}

	startGT := idxsToRemove.Start.GT(rangeObject.Start)
	endLT := idxsToRemove.End.LT(rangeObject.End)

	if startGT && endLT {
		// idxsToRemove is strictly in the middle of rangeObject: split into 2 ranges in one slab.
		slab := make([]UintRange, 2)
		slab[0] = UintRange{
			Start: rangeObject.Start,
			End:   subOneUint(idxsToRemove.Start),
		}
		slab[1] = UintRange{
			Start: addOneUint(idxsToRemove.End),
			End:   rangeObject.End,
		}
		return []*UintRange{&slab[0], &slab[1]}, []*UintRange{idxsToRemove}
	}

	if startGT {
		// There's a range before idxsToRemove.
		// Underflow is not possible because idxsToRemove.Start.GT(rangeObject.Start).
		minEnd := idxsToRemove.End
		if idxsToRemove.End.GT(rangeObject.End) {
			minEnd = rangeObject.End
		}
		slab := make([]UintRange, 2)
		slab[0] = UintRange{
			Start: rangeObject.Start,
			End:   subOneUint(idxsToRemove.Start),
		}
		slab[1] = UintRange{
			Start: idxsToRemove.Start,
			End:   minEnd,
		}
		return []*UintRange{&slab[0]}, []*UintRange{&slab[1]}
	}

	if endLT {
		// There's a range after idxsToRemove.
		// Overflow is not possible because idxsToRemove.End.LT(rangeObject.End).
		maxStart := idxsToRemove.Start
		if idxsToRemove.Start.LT(rangeObject.Start) {
			maxStart = rangeObject.Start
		}
		slab := make([]UintRange, 2)
		slab[0] = UintRange{
			Start: addOneUint(idxsToRemove.End),
			End:   rangeObject.End,
		}
		slab[1] = UintRange{
			Start: maxStart,
			End:   idxsToRemove.End,
		}
		return []*UintRange{&slab[0]}, []*UintRange{&slab[1]}
	}

	return nil, nil
}

func RemoveUintRangesFromUintRanges(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
	if len(idsToRemove) == 0 {
		return rangeToRemoveFrom, []*UintRange{}
	}
	if len(rangeToRemoveFrom) == 0 {
		return []*UintRange{}, []*UintRange{}
	}

	// Fast O(k + m) two-pointer sweep when both slices are valid, strictly sorted,
	// and non-overlapping (adjacent ranges allowed). Emits both remaining and
	// removedRanges in the exact same order as the reference nested loop, without
	// mutating inputs or aliasing caller pointers.
	remDisjoint, remU64 := classifyStrictlySortedDisjoint(idsToRemove)
	baseDisjoint, baseU64 := classifyStrictlySortedDisjoint(rangeToRemoveFrom)
	if remDisjoint && baseDisjoint {
		if remU64 && baseU64 {
			remSlab := make([]UintRange, 0, len(rangeToRemoveFrom))
			rmSlab := make([]UintRange, 0, len(idsToRemove))

			i := 0
			for _, a := range rangeToRemoveFrom {
				curStart := a.Start.BigIntMut().Uint64()
				curEnd := a.End.BigIntMut().Uint64()
				curStartOrig := a.Start
				curEndOrig := a.End
				hasCur := true

				for i < len(idsToRemove) && idsToRemove[i].End.BigIntMut().Uint64() < curStart {
					i++
				}

				for i < len(idsToRemove) {
					r := idsToRemove[i]
					rs := r.Start.BigIntMut().Uint64()
					if rs > curEnd {
						break
					}
					re := r.End.BigIntMut().Uint64()
					if rs > curStart {
						if curStartOrig.IsNil() {
							curStartOrig = newUintFromU64(curStart)
						}
						remSlab = append(remSlab, UintRange{
							Start: curStartOrig,
							End:   newUintFromU64(rs - 1),
						})
					}

					var remStartOrig sdkmath.Uint
					if rs > curStart {
						remStartOrig = r.Start
					} else {
						if curStartOrig.IsNil() {
							curStartOrig = newUintFromU64(curStart)
						}
						remStartOrig = curStartOrig
					}
					remEndOrig := curEndOrig
					if re < curEnd {
						remEndOrig = r.End
					}
					rmSlab = append(rmSlab, UintRange{
						Start: remStartOrig,
						End:   remEndOrig,
					})

					if re < curEnd {
						curStart = re + 1
						curStartOrig = sdkmath.Uint{}
						i++
					} else {
						hasCur = false
						if re == curEnd {
							i++
						}
						break
					}
				}

				if hasCur {
					if curStartOrig.IsNil() {
						curStartOrig = newUintFromU64(curStart)
					}
					remSlab = append(remSlab, UintRange{
						Start: curStartOrig,
						End:   curEndOrig,
					})
				}
			}

			return slabToRangePtrs(remSlab), slabToRangePtrs(rmSlab)
		}

		remSpans := make([]uintSpan, 0, len(rangeToRemoveFrom))
		rmSpans := make([]uintSpan, 0)
		i := 0
		for _, a := range rangeToRemoveFrom {
			curStart := a.Start
			curEnd := a.End
			hasCur := true

			for i < len(idsToRemove) && idsToRemove[i].End.LT(curStart) {
				i++
			}

			for i < len(idsToRemove) && !idsToRemove[i].Start.GT(curEnd) {
				r := idsToRemove[i]
				if r.Start.GT(curStart) {
					// Underflow impossible: r.Start > curStart >= 0.
					remSpans = append(remSpans, uintSpan{start: curStart, end: subOneUint(r.Start)})
				}

				remStart := curStart
				if r.Start.GT(remStart) {
					remStart = r.Start
				}
				remEnd := curEnd
				if r.End.LT(remEnd) {
					remEnd = r.End
				}
				rmSpans = append(rmSpans, uintSpan{start: remStart, end: remEnd})

				if r.End.LT(curEnd) {
					// Overflow impossible: r.End < curEnd <= MaxUint256.
					curStart = addOneUint(r.End)
					i++
				} else {
					hasCur = false
					if r.End.Equal(curEnd) {
						i++
					}
					break
				}
			}

			if hasCur {
				remSpans = append(remSpans, uintSpan{start: curStart, end: curEnd})
			}
		}

		return materializeUintSpans(remSpans), materializeUintSpans(rmSpans)
	}

	// For tiny or malformed (nil/inverted) inputs, preserve exact legacy behavior directly.
	if len(idsToRemove)*len(rangeToRemoveFrom) <= 64 {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}
	validRemove, _, allU64Remove := classifyValidSortedU64(idsToRemove)
	if !validRemove {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}
	validBase, _, allU64Base := classifyValidSortedU64(rangeToRemoveFrom)
	if !validBase {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}

	// O((k + m + H) log(m + k)) augmented interval AVL tree for arbitrary valid
	// unsorted/overlapping inputs. Every surviving segment carries its original index
	// origIdx so both removedRanges and remaining are emitted in the exact same order
	// as removeUintRangesFromUintRangesSlow.
	if allU64Remove && allU64Base {
		return removeUintRangesIntervalTreeU64(idsToRemove, rangeToRemoveFrom)
	}
	return removeUintRangesIntervalTree(idsToRemove, rangeToRemoveFrom)
}

type intervalAVLNodeU64 struct {
	origIdx   int
	start     uint64
	end       uint64
	origStart sdkmath.Uint
	origEnd   sdkmath.Uint
	maxEnd    uint64
	left      *intervalAVLNodeU64
	right     *intervalAVLNodeU64
	height    int
}

func intervalAVLHeightU64(n *intervalAVLNodeU64) int {
	if n == nil {
		return 0
	}
	return n.height
}

func intervalAVLUpdateU64(n *intervalAVLNodeU64) {
	lh := intervalAVLHeightU64(n.left)
	rh := intervalAVLHeightU64(n.right)
	if lh > rh {
		n.height = lh + 1
	} else {
		n.height = rh + 1
	}
	maxEnd := n.end
	if n.left != nil && n.left.maxEnd > maxEnd {
		maxEnd = n.left.maxEnd
	}
	if n.right != nil && n.right.maxEnd > maxEnd {
		maxEnd = n.right.maxEnd
	}
	n.maxEnd = maxEnd
}

func intervalAVLRotateRightU64(y *intervalAVLNodeU64) *intervalAVLNodeU64 {
	x := y.left
	t2 := x.right
	x.right = y
	y.left = t2
	intervalAVLUpdateU64(y)
	intervalAVLUpdateU64(x)
	return x
}

func intervalAVLRotateLeftU64(x *intervalAVLNodeU64) *intervalAVLNodeU64 {
	y := x.right
	t2 := y.left
	y.left = x
	x.right = t2
	intervalAVLUpdateU64(x)
	intervalAVLUpdateU64(y)
	return y
}

func intervalAVLRebalanceU64(n *intervalAVLNodeU64) *intervalAVLNodeU64 {
	intervalAVLUpdateU64(n)
	bal := intervalAVLHeightU64(n.left) - intervalAVLHeightU64(n.right)
	if bal > 1 {
		if intervalAVLHeightU64(n.left.left) < intervalAVLHeightU64(n.left.right) {
			n.left = intervalAVLRotateLeftU64(n.left)
		}
		return intervalAVLRotateRightU64(n)
	}
	if bal < -1 {
		if intervalAVLHeightU64(n.right.right) < intervalAVLHeightU64(n.right.left) {
			n.right = intervalAVLRotateRightU64(n.right)
		}
		return intervalAVLRotateLeftU64(n)
	}
	return n
}

func cmpIntervalKeyU64(startA uint64, origA int, startB uint64, origB int) int {
	if startA < startB {
		return -1
	}
	if startA > startB {
		return 1
	}
	if origA < origB {
		return -1
	}
	if origA > origB {
		return 1
	}
	return 0
}

func intervalAVLInsertNodeU64(n *intervalAVLNodeU64, node *intervalAVLNodeU64) *intervalAVLNodeU64 {
	if n == nil {
		return node
	}
	if cmpIntervalKeyU64(node.start, node.origIdx, n.start, n.origIdx) < 0 {
		n.left = intervalAVLInsertNodeU64(n.left, node)
	} else {
		n.right = intervalAVLInsertNodeU64(n.right, node)
	}
	return intervalAVLRebalanceU64(n)
}

func intervalAVLPopMinU64(n *intervalAVLNodeU64) (*intervalAVLNodeU64, *intervalAVLNodeU64) {
	if n.left == nil {
		return n.right, n
	}
	var minNode *intervalAVLNodeU64
	n.left, minNode = intervalAVLPopMinU64(n.left)
	return intervalAVLRebalanceU64(n), minNode
}

func intervalAVLDeleteU64(n *intervalAVLNodeU64, start uint64, origIdx int) *intervalAVLNodeU64 {
	if n == nil {
		return nil
	}
	cmp := cmpIntervalKeyU64(start, origIdx, n.start, n.origIdx)
	if cmp < 0 {
		n.left = intervalAVLDeleteU64(n.left, start, origIdx)
		return intervalAVLRebalanceU64(n)
	}
	if cmp > 0 {
		n.right = intervalAVLDeleteU64(n.right, start, origIdx)
		return intervalAVLRebalanceU64(n)
	}
	if n.left == nil {
		return n.right
	}
	if n.right == nil {
		return n.left
	}
	newRight, succ := intervalAVLPopMinU64(n.right)
	succ.left = n.left
	succ.right = newRight
	return intervalAVLRebalanceU64(succ)
}

func intervalAVLQueryOverlapsU64(n *intervalAVLNodeU64, qStart, qEnd uint64, hits *[]*intervalAVLNodeU64) {
	if n == nil || n.maxEnd < qStart {
		return
	}
	if n.left != nil && n.left.maxEnd >= qStart {
		intervalAVLQueryOverlapsU64(n.left, qStart, qEnd, hits)
	}
	if n.start > qEnd {
		return
	}
	if n.end >= qStart {
		*hits = append(*hits, n)
	}
	if n.right != nil && n.right.maxEnd >= qStart {
		intervalAVLQueryOverlapsU64(n.right, qStart, qEnd, hits)
	}
}

func intervalAVLCollectU64(n *intervalAVLNodeU64, out *[]*intervalAVLNodeU64) {
	if n == nil {
		return
	}
	intervalAVLCollectU64(n.left, out)
	*out = append(*out, n)
	intervalAVLCollectU64(n.right, out)
}

func intervalAVLBuildSortedU64(nodes []*intervalAVLNodeU64) *intervalAVLNodeU64 {
	if len(nodes) == 0 {
		return nil
	}
	mid := len(nodes) / 2
	n := nodes[mid]
	n.left = intervalAVLBuildSortedU64(nodes[:mid])
	n.right = intervalAVLBuildSortedU64(nodes[mid+1:])
	intervalAVLUpdateU64(n)
	return n
}

func cmpIntervalOrigOrderU64(a, b *intervalAVLNodeU64) int {
	if a.origIdx < b.origIdx {
		return -1
	}
	if a.origIdx > b.origIdx {
		return 1
	}
	if a.start < b.start {
		return -1
	}
	if a.start > b.start {
		return 1
	}
	return 0
}

func removeUintRangesIntervalTreeU64(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
	m := len(rangeToRemoveFrom)
	initNodes := make([]*intervalAVLNodeU64, m)
	nodePool := make([]intervalAVLNodeU64, m)
	sortedByStart := true
	var prevStart uint64
	for j, r := range rangeToRemoveFrom {
		s := r.Start.BigIntMut().Uint64()
		e := r.End.BigIntMut().Uint64()
		nodePool[j] = intervalAVLNodeU64{origIdx: j, start: s, end: e, origStart: r.Start, origEnd: r.End, maxEnd: e, height: 1}
		initNodes[j] = &nodePool[j]
		if j > 0 && sortedByStart && s < prevStart {
			sortedByStart = false
		}
		prevStart = s
	}
	if !sortedByStart {
		slices.SortFunc(initNodes, func(a, b *intervalAVLNodeU64) int {
			return cmpIntervalKeyU64(a.start, a.origIdx, b.start, b.origIdx)
		})
	}
	root := intervalAVLBuildSortedU64(initNodes)

	removedSlab := make([]UintRange, 0, len(idsToRemove))
	hits := make([]*intervalAVLNodeU64, 0, 8)
	var freeNodes []*intervalAVLNodeU64
	var extraSlab []intervalAVLNodeU64
	extraOff := 0
	allocNode := func(origIdx int, s, e uint64, origS, origE sdkmath.Uint) *intervalAVLNodeU64 {
		var node *intervalAVLNodeU64
		if n := len(freeNodes); n > 0 {
			node = freeNodes[n-1]
			freeNodes = freeNodes[:n-1]
			*node = intervalAVLNodeU64{origIdx: origIdx, start: s, end: e, origStart: origS, origEnd: origE, maxEnd: e, height: 1}
		} else {
			if extraOff == len(extraSlab) {
				extraSlab = make([]intervalAVLNodeU64, 32)
				extraOff = 0
			}
			node = &extraSlab[extraOff]
			extraOff++
			*node = intervalAVLNodeU64{origIdx: origIdx, start: s, end: e, origStart: origS, origEnd: origE, maxEnd: e, height: 1}
		}
		return node
	}

	for _, handledValue := range idsToRemove {
		if root == nil {
			break
		}
		rmS := handledValue.Start.BigIntMut().Uint64()
		rmE := handledValue.End.BigIntMut().Uint64()
		hits = hits[:0]
		intervalAVLQueryOverlapsU64(root, rmS, rmE, &hits)
		if len(hits) == 0 {
			continue
		}
		if len(hits) > 1 {
			hitsOrdered := true
			for k := 1; k < len(hits); k++ {
				if cmpIntervalOrigOrderU64(hits[k-1], hits[k]) > 0 {
					hitsOrdered = false
					break
				}
			}
			if !hitsOrdered {
				slices.SortFunc(hits, cmpIntervalOrigOrderU64)
			}
		}
		for _, h := range hits {
			origIdx := h.origIdx
			oldS, oldE := h.start, h.end
			oldOrigS, oldOrigE := h.origStart, h.origEnd

			var ovOrigS sdkmath.Uint
			if rmS > oldS {
				ovOrigS = handledValue.Start
			} else if !oldOrigS.IsNil() {
				ovOrigS = oldOrigS
			} else {
				ovOrigS = newUintFromU64(oldS)
			}
			var ovOrigE sdkmath.Uint
			if rmE < oldE {
				ovOrigE = handledValue.End
			} else if !oldOrigE.IsNil() {
				ovOrigE = oldOrigE
			} else {
				ovOrigE = newUintFromU64(oldE)
			}
			removedSlab = append(removedSlab, UintRange{Start: ovOrigS, End: ovOrigE})

			root = intervalAVLDeleteU64(root, oldS, origIdx)
			h.left = nil
			h.right = nil
			freeNodes = append(freeNodes, h)

			if rmS > oldS {
				root = intervalAVLInsertNodeU64(root, allocNode(origIdx, oldS, rmS-1, oldOrigS, sdkmath.Uint{}))
			}
			if rmE < oldE {
				root = intervalAVLInsertNodeU64(root, allocNode(origIdx, rmE+1, oldE, sdkmath.Uint{}, oldOrigE))
			}
		}
	}

	removedRanges := slabToRangePtrs(removedSlab)
	if root == nil {
		return []*UintRange{}, removedRanges
	}

	remainingNodes := make([]*intervalAVLNodeU64, 0, m)
	intervalAVLCollectU64(root, &remainingNodes)
	remOrdered := true
	for k := 1; k < len(remainingNodes); k++ {
		if cmpIntervalOrigOrderU64(remainingNodes[k-1], remainingNodes[k]) > 0 {
			remOrdered = false
			break
		}
	}
	if !remOrdered {
		slices.SortFunc(remainingNodes, cmpIntervalOrigOrderU64)
	}

	slab := make([]UintRange, len(remainingNodes))
	remaining := make([]*UintRange, len(remainingNodes))
	for i, n := range remainingNodes {
		s := n.origStart
		if s.IsNil() {
			s = newUintFromU64(n.start)
		}
		e := n.origEnd
		if e.IsNil() {
			e = newUintFromU64(n.end)
		}
		slab[i] = UintRange{Start: s, End: e}
		remaining[i] = &slab[i]
	}
	return remaining, removedRanges
}

type intervalAVLNode struct {
	origIdx int
	r       *UintRange
	maxEnd  sdkmath.Uint
	left    *intervalAVLNode
	right   *intervalAVLNode
	height  int
}

func intervalAVLHeight(n *intervalAVLNode) int {
	if n == nil {
		return 0
	}
	return n.height
}

func intervalAVLUpdate(n *intervalAVLNode) {
	lh := intervalAVLHeight(n.left)
	rh := intervalAVLHeight(n.right)
	if lh > rh {
		n.height = lh + 1
	} else {
		n.height = rh + 1
	}
	maxEnd := n.r.End
	if n.left != nil && n.left.maxEnd.GT(maxEnd) {
		maxEnd = n.left.maxEnd
	}
	if n.right != nil && n.right.maxEnd.GT(maxEnd) {
		maxEnd = n.right.maxEnd
	}
	n.maxEnd = maxEnd
}

func intervalAVLRotateRight(y *intervalAVLNode) *intervalAVLNode {
	x := y.left
	t2 := x.right
	x.right = y
	y.left = t2
	intervalAVLUpdate(y)
	intervalAVLUpdate(x)
	return x
}

func intervalAVLRotateLeft(x *intervalAVLNode) *intervalAVLNode {
	y := x.right
	t2 := y.left
	y.left = x
	x.right = t2
	intervalAVLUpdate(x)
	intervalAVLUpdate(y)
	return y
}

func intervalAVLRebalance(n *intervalAVLNode) *intervalAVLNode {
	intervalAVLUpdate(n)
	bal := intervalAVLHeight(n.left) - intervalAVLHeight(n.right)
	if bal > 1 {
		if intervalAVLHeight(n.left.left) < intervalAVLHeight(n.left.right) {
			n.left = intervalAVLRotateLeft(n.left)
		}
		return intervalAVLRotateRight(n)
	}
	if bal < -1 {
		if intervalAVLHeight(n.right.right) < intervalAVLHeight(n.right.left) {
			n.right = intervalAVLRotateRight(n.right)
		}
		return intervalAVLRotateLeft(n)
	}
	return n
}

func cmpIntervalKey(startA sdkmath.Uint, origA int, startB sdkmath.Uint, origB int) int {
	if startA.LT(startB) {
		return -1
	}
	if startA.GT(startB) {
		return 1
	}
	if origA < origB {
		return -1
	}
	if origA > origB {
		return 1
	}
	return 0
}

func intervalAVLInsertNode(n *intervalAVLNode, node *intervalAVLNode) *intervalAVLNode {
	if n == nil {
		return node
	}
	if cmpIntervalKey(node.r.Start, node.origIdx, n.r.Start, n.origIdx) < 0 {
		n.left = intervalAVLInsertNode(n.left, node)
	} else {
		n.right = intervalAVLInsertNode(n.right, node)
	}
	return intervalAVLRebalance(n)
}

func intervalAVLPopMin(n *intervalAVLNode) (*intervalAVLNode, *intervalAVLNode) {
	if n.left == nil {
		return n.right, n
	}
	var minNode *intervalAVLNode
	n.left, minNode = intervalAVLPopMin(n.left)
	return intervalAVLRebalance(n), minNode
}

func intervalAVLDelete(n *intervalAVLNode, start sdkmath.Uint, origIdx int) *intervalAVLNode {
	if n == nil {
		return nil
	}
	cmp := cmpIntervalKey(start, origIdx, n.r.Start, n.origIdx)
	if cmp < 0 {
		n.left = intervalAVLDelete(n.left, start, origIdx)
		return intervalAVLRebalance(n)
	}
	if cmp > 0 {
		n.right = intervalAVLDelete(n.right, start, origIdx)
		return intervalAVLRebalance(n)
	}
	if n.left == nil {
		return n.right
	}
	if n.right == nil {
		return n.left
	}
	newRight, succ := intervalAVLPopMin(n.right)
	succ.left = n.left
	succ.right = newRight
	return intervalAVLRebalance(succ)
}

func intervalAVLQueryOverlaps(n *intervalAVLNode, qStart, qEnd sdkmath.Uint, hits *[]*intervalAVLNode) {
	if n == nil || n.maxEnd.LT(qStart) {
		return
	}
	if n.left != nil && !n.left.maxEnd.LT(qStart) {
		intervalAVLQueryOverlaps(n.left, qStart, qEnd, hits)
	}
	if n.r.Start.GT(qEnd) {
		// All nodes in n.right have Start >= n.r.Start > qEnd.
		return
	}
	if !n.r.End.LT(qStart) {
		*hits = append(*hits, n)
	}
	if n.right != nil && !n.right.maxEnd.LT(qStart) {
		intervalAVLQueryOverlaps(n.right, qStart, qEnd, hits)
	}
}

func intervalAVLCollect(n *intervalAVLNode, out *[]*intervalAVLNode) {
	if n == nil {
		return
	}
	intervalAVLCollect(n.left, out)
	*out = append(*out, n)
	intervalAVLCollect(n.right, out)
}

func intervalAVLBuildSorted(nodes []*intervalAVLNode) *intervalAVLNode {
	if len(nodes) == 0 {
		return nil
	}
	mid := len(nodes) / 2
	n := nodes[mid]
	n.left = intervalAVLBuildSorted(nodes[:mid])
	n.right = intervalAVLBuildSorted(nodes[mid+1:])
	intervalAVLUpdate(n)
	return n
}

func cmpIntervalOrigOrder(a, b *intervalAVLNode) int {
	if a.origIdx < b.origIdx {
		return -1
	}
	if a.origIdx > b.origIdx {
		return 1
	}
	if a.r.Start.LT(b.r.Start) {
		return -1
	}
	if a.r.Start.GT(b.r.Start) {
		return 1
	}
	return 0
}

func removeUintRangesIntervalTree(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
	m := len(rangeToRemoveFrom)
	initNodes := make([]*intervalAVLNode, m)
	nodePool := make([]intervalAVLNode, m)
	sortedByStart := true
	for j, r := range rangeToRemoveFrom {
		nodePool[j] = intervalAVLNode{origIdx: j, r: r, maxEnd: r.End, height: 1}
		initNodes[j] = &nodePool[j]
		if j > 0 && sortedByStart && r.Start.LT(rangeToRemoveFrom[j-1].Start) {
			sortedByStart = false
		}
	}
	if !sortedByStart {
		slices.SortFunc(initNodes, func(a, b *intervalAVLNode) int {
			return cmpIntervalKey(a.r.Start, a.origIdx, b.r.Start, b.origIdx)
		})
	}
	root := intervalAVLBuildSorted(initNodes)

	removedRanges := []*UintRange{}
	hits := make([]*intervalAVLNode, 0, 8)
	var freeNodes []*intervalAVLNode
	allocNode := func(origIdx int, r *UintRange) *intervalAVLNode {
		var node *intervalAVLNode
		if n := len(freeNodes); n > 0 {
			node = freeNodes[n-1]
			freeNodes = freeNodes[:n-1]
			*node = intervalAVLNode{origIdx: origIdx, r: r, maxEnd: r.End, height: 1}
		} else {
			node = &intervalAVLNode{origIdx: origIdx, r: r, maxEnd: r.End, height: 1}
		}
		return node
	}

	for _, handledValue := range idsToRemove {
		if root == nil {
			break
		}
		hits = hits[:0]
		intervalAVLQueryOverlaps(root, handledValue.Start, handledValue.End, &hits)
		if len(hits) == 0 {
			continue
		}
		if len(hits) > 1 {
			hitsOrdered := true
			for k := 1; k < len(hits); k++ {
				if cmpIntervalOrigOrder(hits[k-1], hits[k]) > 0 {
					hitsOrdered = false
					break
				}
			}
			if !hitsOrdered {
				slices.SortFunc(hits, cmpIntervalOrigOrder)
			}
		}
		for _, h := range hits {
			origIdx := h.origIdx
			oldRange := h.r
			after, removed := RemoveUintRangeFromUintRange(handledValue, oldRange)
			removedRanges = append(removedRanges, removed...)
			root = intervalAVLDelete(root, oldRange.Start, origIdx)
			h.left = nil
			h.right = nil
			freeNodes = append(freeNodes, h)
			for _, piece := range after {
				root = intervalAVLInsertNode(root, allocNode(origIdx, piece))
			}
		}
	}

	if root == nil {
		return []*UintRange{}, removedRanges
	}

	remainingNodes := make([]*intervalAVLNode, 0, m)
	intervalAVLCollect(root, &remainingNodes)
	remOrdered := true
	for k := 1; k < len(remainingNodes); k++ {
		if cmpIntervalOrigOrder(remainingNodes[k-1], remainingNodes[k]) > 0 {
			remOrdered = false
			break
		}
	}
	if !remOrdered {
		slices.SortFunc(remainingNodes, cmpIntervalOrigOrder)
	}

	remaining := make([]*UintRange, len(remainingNodes))
	for i, n := range remainingNodes {
		remaining[i] = n.r
	}
	return remaining, removedRanges
}

func removeUintRangesFromUintRangesSlow(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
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

func AssertRangesDoNotOverlapAtAll(rangeToCheck []*UintRange, overlappingRange []*UintRange) error {
	if len(rangeToCheck) == 0 || len(overlappingRange) == 0 {
		return nil
	}

	validA, sortedA, allU64A := classifyValidSortedU64(rangeToCheck)
	if !validA {
		return assertRangesDoNotOverlapAtAllSlow(rangeToCheck, overlappingRange)
	}
	validB, sortedB, allU64B := classifyValidSortedU64(overlappingRange)
	if !validB {
		return assertRangesDoNotOverlapAtAllSlow(rangeToCheck, overlappingRange)
	}

	if allU64A && allU64B {
		if sortedA && sortedB {
			i, j := 0, 0
			for i < len(rangeToCheck) && j < len(overlappingRange) {
				a := rangeToCheck[i]
				b := overlappingRange[j]
				if a.End.BigIntMut().Uint64() < b.Start.BigIntMut().Uint64() {
					i++
				} else if b.End.BigIntMut().Uint64() < a.Start.BigIntMut().Uint64() {
					j++
				} else {
					return ErrRangesOverlap
				}
			}
			return nil
		}

		var arrA [32]u64Span
		var spansA []u64Span
		if !sortedA {
			if len(rangeToCheck) <= len(arrA) {
				spansA = arrA[:len(rangeToCheck)]
			} else {
				spansA = make([]u64Span, len(rangeToCheck))
			}
			for i, r := range rangeToCheck {
				spansA[i] = u64Span{start: r.Start.BigIntMut().Uint64(), end: r.End.BigIntMut().Uint64()}
			}
			slices.SortFunc(spansA, cmpU64SpanByStart)
		}

		var arrB [32]u64Span
		var spansB []u64Span
		if !sortedB {
			if len(overlappingRange) <= len(arrB) {
				spansB = arrB[:len(overlappingRange)]
			} else {
				spansB = make([]u64Span, len(overlappingRange))
			}
			for i, r := range overlappingRange {
				spansB[i] = u64Span{start: r.Start.BigIntMut().Uint64(), end: r.End.BigIntMut().Uint64()}
			}
			slices.SortFunc(spansB, cmpU64SpanByStart)
		}

		i, j := 0, 0
		lenA, lenB := len(rangeToCheck), len(overlappingRange)
		for i < lenA && j < lenB {
			var aS, aE, bS, bE uint64
			if sortedA {
				aS = rangeToCheck[i].Start.BigIntMut().Uint64()
				aE = rangeToCheck[i].End.BigIntMut().Uint64()
			} else {
				aS, aE = spansA[i].start, spansA[i].end
			}
			if sortedB {
				bS = overlappingRange[j].Start.BigIntMut().Uint64()
				bE = overlappingRange[j].End.BigIntMut().Uint64()
			} else {
				bS, bE = spansB[j].start, spansB[j].end
			}
			if aE < bS {
				i++
			} else if bE < aS {
				j++
			} else {
				return ErrRangesOverlap
			}
		}
		return nil
	}

	if sortedA && sortedB {
		// Zero-allocation O(n + m) two-pointer sweep directly on sorted inputs.
		i, j := 0, 0
		for i < len(rangeToCheck) && j < len(overlappingRange) {
			a := rangeToCheck[i]
			b := overlappingRange[j]
			if a.End.LT(b.Start) {
				i++
			} else if b.End.LT(a.Start) {
				j++
			} else {
				return ErrRangesOverlap
			}
		}
		return nil
	}

	// Copy and sort only unsorted slice(s) into value spans without mutating caller inputs.
	var spansA []uintSpan
	if !sortedA {
		spansA = make([]uintSpan, len(rangeToCheck))
		for i, r := range rangeToCheck {
			spansA[i] = uintSpan{start: r.Start, end: r.End}
		}
		slices.SortFunc(spansA, cmpUintSpanByStart)
	}

	var spansB []uintSpan
	if !sortedB {
		spansB = make([]uintSpan, len(overlappingRange))
		for i, r := range overlappingRange {
			spansB[i] = uintSpan{start: r.Start, end: r.End}
		}
		slices.SortFunc(spansB, cmpUintSpanByStart)
	}

	i, j := 0, 0
	lenA, lenB := len(rangeToCheck), len(overlappingRange)
	for i < lenA && j < lenB {
		var aS, aE, bS, bE sdkmath.Uint
		if sortedA {
			aS, aE = rangeToCheck[i].Start, rangeToCheck[i].End
		} else {
			aS, aE = spansA[i].start, spansA[i].end
		}
		if sortedB {
			bS, bE = overlappingRange[j].Start, overlappingRange[j].End
		} else {
			bS, bE = spansB[j].start, spansB[j].end
		}
		if aE.LT(bS) {
			i++
		} else if bE.LT(aS) {
			j++
		} else {
			return ErrRangesOverlap
		}
	}
	return nil
}

func assertRangesDoNotOverlapAtAllSlow(rangeToCheck []*UintRange, overlappingRange []*UintRange) error {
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

func SortUintRangesAndMergeAdjacentAndIntersecting(ids []*UintRange) []*UintRange {
	sorted, _ := SortUintRangesAndMerge(ids, true)
	return sorted
}

// Will sort the ID ranges in order and merge overlapping IDs if we can
// If mergeIntersecting is true, we will merge intersecting ranges. If false, we will panic if any intersect and only sort and merge adjacent ranges (i.e. [1-5], [6-10])
func SortUintRangesAndMerge(ids []*UintRange, mergeIntersecting bool) ([]*UintRange, error) {
	n := len(ids)
	if n == 0 {
		return ids, nil
	}
	if n == 1 {
		return []*UintRange{CreateUintRange(ids[0].Start, ids[0].End)}, nil
	}

	// Single-pass uint64 check + sortedness detection.
	allU64 := true
	sorted := true
	var prevS, prevE uint64
	for i, r := range ids {
		if r == nil || r.Start.IsNil() || r.End.IsNil() {
			allU64 = false
			break
		}
		sBI := r.Start.BigIntMut()
		eBI := r.End.BigIntMut()
		if !sBI.IsUint64() || !eBI.IsUint64() {
			allU64 = false
			break
		}
		s, e := sBI.Uint64(), eBI.Uint64()
		if i > 0 && sorted && (s < prevS || (s == prevS && e < prevE)) {
			sorted = false
		}
		prevS, prevE = s, e
	}

	if allU64 {
		if !sorted {
			slices.SortStableFunc(ids, func(a, b *UintRange) int {
				as, bs := a.Start.BigIntMut().Uint64(), b.Start.BigIntMut().Uint64()
				if as < bs {
					return -1
				}
				if as > bs {
					return 1
				}
				ae, be := a.End.BigIntMut().Uint64(), b.End.BigIntMut().Uint64()
				if ae < be {
					return -1
				}
				if ae > be {
					return 1
				}
				return 0
			})
		}

		if !mergeIntersecting {
			for i := 1; i < n; i++ {
				if ids[i-1].End.BigIntMut().Uint64() >= ids[i].Start.BigIntMut().Uint64() {
					return nil, sdkerrors.Wrap(ErrRangesOverlap, "ranges overlap but mergeIntersecting is not allowed")
				}
			}
		}

		slab := make([]UintRange, n)
		slab[0] = UintRange{Start: ids[0].Start, End: ids[0].End}
		newUintRanges := make([]*UintRange, 1, n)
		newUintRanges[0] = &slab[0]
		slabUsed := 1
		curStart := ids[0].Start.BigIntMut().Uint64()
		curEnd := ids[0].End.BigIntMut().Uint64()

		for i := 1; i < n; i++ {
			currRange := ids[i]
			cs := currRange.Start.BigIntMut().Uint64()
			ce := currRange.End.BigIntMut().Uint64()

			if cs == curStart {
				slab[slabUsed-1].End = currRange.End
				curEnd = ce
			} else if ce > curEnd {
				if cs > curEnd && cs-1 > curEnd {
					slab[slabUsed] = UintRange{Start: currRange.Start, End: currRange.End}
					newUintRanges = append(newUintRanges, &slab[slabUsed])
					slabUsed++
					curStart = cs
					curEnd = ce
				} else {
					slab[slabUsed-1].End = currRange.End
					curEnd = ce
				}
			}
		}

		return newUintRanges, nil
	}

	sorted = true
	for i := 1; i < n; i++ {
		prev, curr := ids[i-1], ids[i]
		cmpS := cmpUint(curr.Start, prev.Start)
		if cmpS < 0 || (cmpS == 0 && cmpUint(curr.End, prev.End) < 0) {
			sorted = false
			break
		}
	}
	if !sorted {
		sortUintRanges(ids)
	}

	if !mergeIntersecting {
		// We don't want to merge intersecting ranges, so we error if any intersect
		for i := 1; i < n; i++ {
			if ids[i-1].End.GTE(ids[i].Start) {
				return nil, sdkerrors.Wrap(ErrRangesOverlap, "ranges overlap but mergeIntersecting is not allowed")
			}
		}
	}

	// Merge overlapping/adjacent ranges into a contiguous slab.
	slab := make([]UintRange, n)
	slab[0] = UintRange{Start: ids[0].Start, End: ids[0].End}
	newUintRanges := make([]*UintRange, 1, n)
	newUintRanges[0] = &slab[0]
	slabUsed := 1

	// Iterate through and compare with previously inserted range
	for i := 1; i < n; i++ {
		prevInsertedRange := newUintRanges[len(newUintRanges)-1]
		currRange := ids[i]

		if currRange.Start.Equal(prevInsertedRange.Start) {
			// Both have same start, so we set to currRange.End because currRange.End is greater due to our sorting
			// Example: prevRange = [1, 5], currRange = [1, 10] -> newRange = [1, 10]
			prevInsertedRange.End = currRange.End
		} else if currRange.End.GT(prevInsertedRange.End) {
			// We have different starts and curr end is greater than prev end
			if hasGapBetweenRanges(prevInsertedRange.End, currRange.Start) {
				// We have a gap between the prev range end and curr range start, so we just append currRange
				// Example: prevRange = [1, 5], currRange = [7, 10] -> newRange = [1, 5], [7, 10]
				slab[slabUsed] = UintRange{Start: currRange.Start, End: currRange.End}
				newUintRanges = append(newUintRanges, &slab[slabUsed])
				slabUsed++
			} else {
				// They overlap and we can merge them
				// Example: prevRange = [1, 5], currRange = [2, 10] -> newRange = [1, 10]
				prevInsertedRange.End = currRange.End
			}
		} // else: If currRange.End <= prevInsertedRange.End, it is already fully contained within the previous. We can just continue.
	}

	return newUintRanges, nil
}

func sortUintRanges(ids []*UintRange) {
	slices.SortStableFunc(ids, func(a, b *UintRange) int {
		if cmp := cmpUint(a.Start, b.Start); cmp != 0 {
			return cmp
		}
		return cmpUint(a.End, b.End)
	})
}
