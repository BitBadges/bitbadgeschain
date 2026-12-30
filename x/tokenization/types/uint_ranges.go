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
		return []*UintRange{}, []*UintRange{}
	}

	// Fast O(k + m) two-pointer sweep when both slices are valid, strictly sorted,
	// and non-overlapping (adjacent ranges allowed). Emits both remaining and
	// removedRanges in the exact same order as the reference nested loop, without
	// mutating inputs or aliasing caller pointers.
	if isStrictlySortedDisjoint(idsToRemove) && isStrictlySortedDisjoint(rangeToRemoveFrom) {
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

	// For tiny or malformed (nil/inverted) inputs, preserve exact legacy behavior directly.
	if len(idsToRemove)*len(rangeToRemoveFrom) <= 64 {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}
	validRemove, _ := checkValidAndSortedByStart(idsToRemove)
	if !validRemove {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}
	validBase, _ := checkValidAndSortedByStart(rangeToRemoveFrom)
	if !validBase {
		return removeUintRangesFromUintRangesSlow(idsToRemove, rangeToRemoveFrom)
	}

	// O((k + m + H) log(m + k)) augmented interval AVL tree for arbitrary valid
	// unsorted/overlapping inputs. Every surviving segment carries its original index
	// origIdx so both removedRanges and remaining are emitted in the exact same order
	// as removeUintRangesFromUintRangesSlow.
	return removeUintRangesIntervalTree(idsToRemove, rangeToRemoveFrom)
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
	n := len(ids)
	if n == 0 {
		return ids, nil
	}
	if n == 1 {
		return []*UintRange{CreateUintRange(ids[0].Start, ids[0].End)}, nil
	}

	sorted := true
	for i := 1; i < n; i++ {
		prev, curr := ids[i-1], ids[i]
		if curr.Start.LT(prev.Start) || (curr.Start.Equal(prev.Start) && curr.End.LT(prev.End)) {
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
