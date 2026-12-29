package types

import (
	"slices"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
)

// Helper function to make code more readable
func CreateUintRange(start sdkmath.Uint, end sdkmath.Uint) *UintRange {
	return &UintRange{
		Start: start,
		End:   end,
	}
}

func DeepCopyRanges(ranges []*UintRange) []*UintRange {
	newRanges := []*UintRange{}
	for _, rangeObject := range ranges {
		newRanges = append(newRanges, CreateUintRange(rangeObject.Start, rangeObject.End))
	}
	return newRanges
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

	// Zero-allocation single-pass fast path for strictly sorted, non-overlapping,
	// valid ranges. Falls back to DeepCopy + SortUintRangesAndMerge if any range
	// is nil, inverted, out of order, or overlapping so ErrRangesOverlap and all
	// edge-case semantics remain 100% identical.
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
	if a.start.LT(b.start) {
		return -1
	}
	if a.start.GT(b.start) {
		return 1
	}
	return 0
}

func checkValidAndSortedByStart(ranges []*UintRange) (valid bool, sorted bool) {
	sorted = true
	for i, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) {
			return false, false
		}
		if i > 0 && sorted && r.Start.LT(ranges[i-1].Start) {
			sorted = false
		}
	}
	return true, sorted
}

func isStrictlySortedDisjoint(ranges []*UintRange) bool {
	for i, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) {
			return false
		}
		if i > 0 && !ranges[i-1].End.LT(r.Start) {
			return false
		}
	}
	return true
}

func InvertUintRanges(uintRanges []*UintRange, minId sdkmath.Uint, maxId sdkmath.Uint) []*UintRange {
	if len(uintRanges) == 0 {
		return []*UintRange{CreateUintRange(minId, maxId)}
	}
	if minId.IsNil() || maxId.IsNil() || minId.GT(maxId) {
		return invertUintRangesSlow(uintRanges, minId, maxId)
	}

	valid, sorted := checkValidAndSortedByStart(uintRanges)
	if !valid {
		return invertUintRangesSlow(uintRanges, minId, maxId)
	}

	if sorted {
		// O(n) zero-intermediate-buffer linear sweep for inputs already sorted by Start.
		result := make([]*UintRange, 0, len(uintRanges)+1)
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
				result = append(result, CreateUintRange(cursor, s.SubUint64(1)))
			}
			if e.GTE(cursor) {
				if e.Equal(maxId) {
					// Avoids overflow when maxId == MaxUint256.
					return result
				}
				cursor = e.AddUint64(1)
			}
		}
		result = append(result, CreateUintRange(cursor, maxId))
		return result
	}

	// Unsorted valid inputs: collect clamped overlapping spans, sort O(n log n), sweep O(n).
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

	result := make([]*UintRange, 0, len(spans)+1)
	cursor := minId
	for _, sp := range spans {
		if sp.start.GT(cursor) {
			// Underflow impossible: sp.start > cursor >= minId >= 0.
			result = append(result, CreateUintRange(cursor, sp.start.SubUint64(1)))
		}
		if sp.end.GTE(cursor) {
			if sp.end.Equal(maxId) {
				// Avoids overflow when maxId == MaxUint256.
				return result
			}
			cursor = sp.end.AddUint64(1)
		}
	}
	result = append(result, CreateUintRange(cursor, maxId))
	return result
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

	var newRanges []*UintRange
	var removedRanges []*UintRange
	if idxsToRemove.Start.LTE(rangeObject.Start) && idxsToRemove.End.GTE(rangeObject.End) {
		// idxsToRemove fully contains rangeObject, so nothing is left
		return newRanges, []*UintRange{rangeObject}
	}

	if idxsToRemove.Start.GT(rangeObject.Start) {
		// There's a range before idxsToRemove
		// Underflow is not possible because idxsToRemove.Start.GT(rangeObject.Start
		newRanges = append(newRanges, &UintRange{
			Start: rangeObject.Start,
			End:   idxsToRemove.Start.SubUint64(1),
		})

		// get min of idxsToRemove.End and rangeObject.End
		minEnd := idxsToRemove.End
		if idxsToRemove.End.GT(rangeObject.End) {
			minEnd = rangeObject.End
		}

		removedRanges = append(removedRanges, &UintRange{
			Start: idxsToRemove.Start,
			End:   minEnd,
		})
	}

	if idxsToRemove.End.LT(rangeObject.End) {
		// There's a range after idxsToRemove
		// Overflow is not possible because idxsToRemove.End.LT(rangeObject.End)
		newRanges = append(newRanges, &UintRange{
			Start: idxsToRemove.End.AddUint64(1),
			End:   rangeObject.End,
		})

		maxStart := idxsToRemove.Start
		if idxsToRemove.Start.LT(rangeObject.Start) {
			maxStart = rangeObject.Start
		}

		removedRanges = append(removedRanges, &UintRange{
			Start: maxStart,
			End:   idxsToRemove.End,
		})
	}

	if idxsToRemove.End.LT(rangeObject.End) && idxsToRemove.Start.GT(rangeObject.Start) {
		// idxsToRemove is in the middle of rangeObject
		removedRanges = []*UintRange{idxsToRemove}
	}

	return newRanges, removedRanges
}

func RemoveUintRangesFromUintRanges(idsToRemove []*UintRange, rangeToRemoveFrom []*UintRange) ([]*UintRange, []*UintRange) {
	if len(idsToRemove) == 0 {
		return rangeToRemoveFrom, []*UintRange{}
	}
	if len(rangeToRemoveFrom) == 0 {
		return rangeToRemoveFrom, []*UintRange{}
	}

	// Fast O(k + m) two-pointer sweep when both slices are valid, strictly sorted,
	// and non-overlapping (adjacent ranges allowed). Emits both remaining and
	// removedRanges in the exact same order as the reference nested loop, without
	// mutating inputs or aliasing caller pointers. Falls back on unsorted,
	// overlapping, inverted, or nil inputs to preserve 100% edge-case parity.
	if !isStrictlySortedDisjoint(idsToRemove) || !isStrictlySortedDisjoint(rangeToRemoveFrom) {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}

	remaining := make([]*UintRange, 0, len(rangeToRemoveFrom))
	removed := make([]*UintRange, 0)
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
				remaining = append(remaining, CreateUintRange(curStart, r.Start.SubUint64(1)))
			}

			remStart := curStart
			if r.Start.GT(remStart) {
				remStart = r.Start
			}
			remEnd := curEnd
			if r.End.LT(remEnd) {
				remEnd = r.End
			}
			removed = append(removed, CreateUintRange(remStart, remEnd))

			if r.End.LT(curEnd) {
				// Overflow impossible: r.End < curEnd <= MaxUint256.
				curStart = r.End.AddUint64(1)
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
			remaining = append(remaining, CreateUintRange(curStart, curEnd))
		}
	}

	return remaining, removed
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

	validA, sortedA := checkValidAndSortedByStart(rangeToCheck)
	if !validA {
		return assertRangesDoNotOverlapAtAllSlow(rangeToCheck, overlappingRange)
	}
	validB, sortedB := checkValidAndSortedByStart(overlappingRange)
	if !validB {
		return assertRangesDoNotOverlapAtAllSlow(rangeToCheck, overlappingRange)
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
	spansA := make([]uintSpan, len(rangeToCheck))
	for i, r := range rangeToCheck {
		spansA[i] = uintSpan{start: r.Start, end: r.End}
	}
	if !sortedA {
		slices.SortFunc(spansA, cmpUintSpanByStart)
	}

	spansB := make([]uintSpan, len(overlappingRange))
	for i, r := range overlappingRange {
		spansB[i] = uintSpan{start: r.Start, end: r.End}
	}
	if !sortedB {
		slices.SortFunc(spansB, cmpUintSpanByStart)
	}

	i, j := 0, 0
	for i < len(spansA) && j < len(spansB) {
		if spansA[i].end.LT(spansB[j].start) {
			i++
		} else if spansB[j].end.LT(spansA[i].start) {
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
	sortUintRanges(ids)
	n := len(ids)

	if !mergeIntersecting {
		// We don't want to merge intersecting ranges, so we panic if any interesect
		for i := 1; i < n; i++ {
			if ids[i-1].End.GTE(ids[i].Start) {
				return nil, sdkerrors.Wrap(ErrRangesOverlap, "ranges overlap but mergeIntersecting is not allowed")
			}
		}
	}

	// Merge overlapping ranges
	if n > 0 {
		newUintRanges := []*UintRange{CreateUintRange(ids[0].Start, ids[0].End)}
		// Iterate through and compare with previously inserted range
		for i := 1; i < n; i++ {
			prevInsertedRange := newUintRanges[len(newUintRanges)-1]
			currRange := ids[i]

			if currRange.Start.Equal(prevInsertedRange.Start) {
				// Both have same start, so we set to currRange.End because currRange.End is greater due to our sorting
				// Example: prevRange = [1, 5], currRange = [1, 10] -> newRange = [1, 10]
				newUintRanges[len(newUintRanges)-1].End = currRange.End
			} else if currRange.End.GT(prevInsertedRange.End) {
				// We have different starts and curr end is greater than prev end

				if currRange.Start.GT(prevInsertedRange.End.AddUint64(1)) {
					// We have a gap between the prev range end and curr range start, so we just append currRange
					// Example: prevRange = [1, 5], currRange = [7, 10] -> newRange = [1, 5], [7, 10]
					newUintRanges = append(newUintRanges, CreateUintRange(currRange.Start, currRange.End))
				} else {
					// They overlap and we can merge them
					// Example: prevRange = [1, 5], currRange = [2, 10] -> newRange = [1, 10]
					newUintRanges[len(newUintRanges)-1].End = currRange.End
				}
			} // else: If currRange.End <= prevInsertedRange.End, it is already fully contained within the previous. We can just continue.
		}

		return newUintRanges, nil
	} else {
		return ids, nil
	}
}

func sortUintRanges(ids []*UintRange) {
	slices.SortStableFunc(ids, func(a, b *UintRange) int {
		if a.Start.LT(b.Start) {
			return -1
		}
		if a.Start.GT(b.Start) {
			return 1
		}
		if a.End.LT(b.End) {
			return -1
		}
		if a.End.GT(b.End) {
			return 1
		}
		return 0
	})
}
