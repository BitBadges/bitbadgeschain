package types

import (
	"math/bits"
	"slices"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// TODO: This file should probably be refactored a lot, but it currently works.
//			It is also not user-facing or dev-facing, so I am okay with how it is now

// For permissions, we have many types of permissions that are all very similar to each other
// Here, we abstract all those permissions to a UniversalPermission struct in order to reuse code.
//When casting to a UniversalPermission, we use fake dummy values for the unused values to avoid messing up the logic
//
//This file implements certain logic using UniversalPermissions such as overlaps and getting first match only
//This is used in many places around the codebase

type UniversalPermission struct {
	TokenIds        []*UintRange
	TimelineTimes   []*UintRange
	TransferTimes   []*UintRange
	OwnershipTimes  []*UintRange
	ToList          *AddressList
	FromList        *AddressList
	InitiatedByList *AddressList

	ApprovalIdList *AddressList

	PermanentlyPermittedTimes []*UintRange
	PermanentlyForbiddenTimes []*UintRange

	UsesTokenIds        bool
	UsesTimelineTimes   bool
	UsesTransferTimes   bool
	UsesToList          bool
	UsesFromList        bool
	UsesInitiatedByList bool
	UsesOwnershipTimes  bool

	UsesApprovalId bool

	ArbitraryValue interface{}
}

type UniversalPermissionDetails struct {
	TokenId         *UintRange
	TimelineTime    *UintRange
	TransferTime    *UintRange
	OwnershipTime   *UintRange
	ToList          *AddressList
	FromList        *AddressList
	InitiatedByList *AddressList

	ApprovalIdList *AddressList

	// These fields are not actually used in the overlapping logic.
	// They are just along for the ride and used later for lookups
	PermanentlyPermittedTimes []*UintRange
	PermanentlyForbiddenTimes []*UintRange

	ArbitraryValue interface{}
}

type Overlap struct {
	Overlap       *UniversalPermissionDetails
	FirstDetails  *UniversalPermissionDetails
	SecondDetails *UniversalPermissionDetails
}

// Get (overlaps, inOldButNotNew, inNewButNotOld)
func GetOverlapsAndNonOverlaps(ctx sdk.Context, firstDetails, secondDetails []*UniversalPermissionDetails) ([]*Overlap, []*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	inOldButNotNew := make([]*UniversalPermissionDetails, len(firstDetails))
	inNewButNotOld := make([]*UniversalPermissionDetails, len(secondDetails))
	copy(inOldButNotNew, firstDetails)
	copy(inNewButNotOld, secondDetails)

	allOverlaps := []*Overlap{}

	// Find all overlaps between old and new permissions without allocating
	// discarded remaining fragments or wrapper slices.
	for _, oldPerm := range firstDetails {
		for _, newPerm := range secondDetails {
			if overlap := universalOverlapOnly(ctx, newPerm, oldPerm); overlap != nil {
				allOverlaps = append(allOverlaps, &Overlap{
					Overlap:       overlap,
					FirstDetails:  oldPerm,
					SecondDetails: newPerm,
				})
			}
		}
	}

	if len(allOverlaps) == 0 {
		return allOverlaps, inOldButNotNew, inNewButNotOld
	}

	// Remove overlapping sections from both sets, reusing double-buffered slices
	// and skipping discarded removedDetails allocations while preserving exact
	// per-element gas metering and output order.
	oldNext := make([]*UniversalPermissionDetails, 0, len(inOldButNotNew))
	newNext := make([]*UniversalPermissionDetails, 0, len(inNewButNotOld))
	for _, overlap := range allOverlaps {
		oldNext = oldNext[:0]
		for _, base := range inOldButNotNew {
			oldNext = universalRemoveRemainingInto(ctx, overlap.Overlap, base, oldNext)
		}
		inOldButNotNew, oldNext = oldNext, inOldButNotNew

		newNext = newNext[:0]
		for _, base := range inNewButNotOld {
			newNext = universalRemoveRemainingInto(ctx, overlap.Overlap, base, newNext)
		}
		inNewButNotOld, newNext = newNext, inNewButNotOld
	}

	return allOverlaps, inOldButNotNew, inNewButNotOld
}

// Remove overlap from value -> remaining, removed
func UniversalRemoveOverlapFromValues(ctx sdk.Context, overlap *UniversalPermissionDetails, valuesToCheck []*UniversalPermissionDetails) ([]*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	newValuesToCheck := make([]*UniversalPermissionDetails, 0, len(valuesToCheck))
	removed := []*UniversalPermissionDetails{}
	for _, base := range valuesToCheck {
		remaining, overlaps := UniversalRemoveOverlaps(ctx, overlap, base)
		newValuesToCheck = append(newValuesToCheck, remaining...)
		removed = append(removed, overlaps...)
	}

	return newValuesToCheck, removed
}

func isEmptyBlacklist(list *AddressList) bool {
	return !list.Whitelist && len(list.Addresses) == 0
}

func rangeOverlapOnly(idxsToRemove, rangeObject *UintRange) *UintRange {
	if idxsToRemove.End.LT(rangeObject.Start) || idxsToRemove.Start.GT(rangeObject.End) {
		return nil
	}
	if idxsToRemove.Start.LTE(rangeObject.Start) && idxsToRemove.End.GTE(rangeObject.End) {
		return rangeObject
	}
	startGT := idxsToRemove.Start.GT(rangeObject.Start)
	endLT := idxsToRemove.End.LT(rangeObject.End)
	if startGT && endLT {
		return idxsToRemove
	}
	if startGT {
		minEnd := idxsToRemove.End
		if idxsToRemove.End.GT(rangeObject.End) {
			minEnd = rangeObject.End
		}
		return &UintRange{
			Start: idxsToRemove.Start,
			End:   minEnd,
		}
	}
	if endLT {
		maxStart := idxsToRemove.Start
		if idxsToRemove.Start.LT(rangeObject.Start) {
			maxStart = rangeObject.Start
		}
		return &UintRange{
			Start: maxStart,
			End:   idxsToRemove.End,
		}
	}
	return nil
}

func rangesHaveOverlap(idxsToRemove, rangeObject *UintRange) bool {
	if idxsToRemove.End.LT(rangeObject.Start) || idxsToRemove.Start.GT(rangeObject.End) {
		return false
	}
	if idxsToRemove.Start.LTE(rangeObject.Start) && idxsToRemove.End.GTE(rangeObject.End) {
		return true
	}
	return idxsToRemove.Start.GT(rangeObject.Start) || idxsToRemove.End.LT(rangeObject.End)
}

func addressListsHaveOverlap(toRemove, base *AddressList) bool {
	if toRemove == nil {
		panic("listToRemove cannot be nil")
	}
	if base == nil {
		panic("addressList cannot be nil")
	}
	if !toRemove.Whitelist && !base.Whitelist {
		return true
	}
	if len(toRemove.Addresses) == 0 {
		if base.Whitelist {
			return !toRemove.Whitelist && len(base.Addresses) > 0
		}
		return false
	}
	if len(base.Addresses) == 0 {
		if base.Whitelist {
			return false
		}
		return true
	}

	switch {
	case toRemove.Whitelist && base.Whitelist:
		// Overlap iff intersection(toRemove, base) is non-empty.
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, a := range toRemove.Addresses {
				for _, b := range base.Addresses {
					if a == b {
						return true
					}
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(base.Addresses))
		for _, b := range base.Addresses {
			set[b] = struct{}{}
		}
		for _, a := range toRemove.Addresses {
			if _, ok := set[a]; ok {
				return true
			}
		}
		return false
	case !toRemove.Whitelist && base.Whitelist:
		// Overlap iff base \ toRemove is non-empty.
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, b := range base.Addresses {
				found := false
				for _, a := range toRemove.Addresses {
					if a == b {
						found = true
						break
					}
				}
				if !found {
					return true
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(toRemove.Addresses))
		for _, a := range toRemove.Addresses {
			set[a] = struct{}{}
		}
		for _, b := range base.Addresses {
			if _, ok := set[b]; !ok {
				return true
			}
		}
		return false
	default:
		// toRemove.Whitelist && !base.Whitelist: overlap iff toRemove \ base is non-empty.
		if len(toRemove.Addresses)*len(base.Addresses) <= 64 {
			for _, a := range toRemove.Addresses {
				found := false
				for _, b := range base.Addresses {
					if a == b {
						found = true
						break
					}
				}
				if !found {
					return true
				}
			}
			return false
		}
		set := make(map[string]struct{}, len(base.Addresses))
		for _, b := range base.Addresses {
			set[b] = struct{}{}
		}
		for _, a := range toRemove.Addresses {
			if _, ok := set[a]; !ok {
				return true
			}
		}
		return false
	}
}

const (
	// UniversalAddressListSmallThreshold is the combined address count across a
	// pair of AddressLists below which comparisons run inline with zero heap maps
	// and are covered by the flat 20-gas UniversalRemoveOverlaps charge.
	UniversalAddressListSmallThreshold = 8

	// UniversalAddressListEntryGas is the per-address linear gas charged before
	// allocating maps/slices when comparing multi-address lists exceeding
	// UniversalAddressListSmallThreshold.
	UniversalAddressListEntryGas uint64 = 10
)

func addressListPairExcessCount(a, b *AddressList) uint64 {
	var la, lb uint64
	if a != nil {
		la = uint64(len(a.Addresses))
	}
	if b != nil {
		lb = uint64(len(b.Addresses))
	}
	total, carry := bits.Add64(la, lb, 0)
	if carry != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "UniversalRemoveOverlaps address list"})
	}
	if total <= UniversalAddressListSmallThreshold {
		return 0
	}
	return total
}

func universalAddressListGas(toRemove, base *UniversalPermissionDetails) uint64 {
	if toRemove == nil || base == nil {
		return 0
	}
	c0 := addressListPairExcessCount(toRemove.ToList, base.ToList)
	c1 := addressListPairExcessCount(toRemove.FromList, base.FromList)
	c2 := addressListPairExcessCount(toRemove.InitiatedByList, base.InitiatedByList)
	c3 := addressListPairExcessCount(toRemove.ApprovalIdList, base.ApprovalIdList)

	sum, carry := bits.Add64(c0, c1, 0)
	if carry != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "UniversalRemoveOverlaps address list"})
	}
	sum, carry = bits.Add64(sum, c2, 0)
	if carry != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "UniversalRemoveOverlaps address list"})
	}
	sum, carry = bits.Add64(sum, c3, 0)
	if carry != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "UniversalRemoveOverlaps address list"})
	}
	if sum == 0 {
		return 0
	}
	hi, gas := bits.Mul64(sum, UniversalAddressListEntryGas)
	if hi != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "UniversalRemoveOverlaps address list"})
	}
	return gas
}

func chargeUniversalAddressListGas(ctx sdk.Context, toRemove, base *UniversalPermissionDetails) {
	if ctx.IsZero() || ctx.GasMeter() == nil {
		return
	}
	if gas := universalAddressListGas(toRemove, base); gas > 0 {
		ctx.GasMeter().ConsumeGas(gas, "UniversalRemoveOverlaps address list")
	}
}

// HasUniversalOverlap reports whether UniversalRemoveOverlaps(ctx, toRemove, base)
// would return a non-empty overlap, preserving exact gas metering and nil-defaulting
// without allocating remaining or removed detail structs.
func HasUniversalOverlap(ctx sdk.Context, toRemove, base *UniversalPermissionDetails) bool {
	if !ctx.IsZero() {
		ctx.GasMeter().ConsumeGas(20, "UniversalRemoveOverlaps")
	}

	toRemove = AddDefaultsIfNil(toRemove)
	base = AddDefaultsIfNil(base)

	if !rangesHaveOverlap(toRemove.TimelineTime, base.TimelineTime) ||
		!rangesHaveOverlap(toRemove.TokenId, base.TokenId) ||
		!rangesHaveOverlap(toRemove.TransferTime, base.TransferTime) ||
		!rangesHaveOverlap(toRemove.OwnershipTime, base.OwnershipTime) {
		return false
	}

	chargeUniversalAddressListGas(ctx, toRemove, base)

	return addressListsHaveOverlap(toRemove.ToList, base.ToList) &&
		addressListsHaveOverlap(toRemove.FromList, base.FromList) &&
		addressListsHaveOverlap(toRemove.InitiatedByList, base.InitiatedByList) &&
		addressListsHaveOverlap(toRemove.ApprovalIdList, base.ApprovalIdList)
}

func removeAddressListFast(toRemove, base *AddressList) (afterRemoval, removed *AddressList, hasRem bool, hasRemoved bool) {
	if isEmptyBlacklist(toRemove) && isEmptyBlacklist(base) {
		return nil, &AddressList{Whitelist: false}, false, true
	}
	afterRemoval, removed = RemoveAddressListFromAddressList(toRemove, base)
	if IsAddressListEmpty(removed) {
		return nil, nil, false, false
	}
	return afterRemoval, removed, !IsAddressListEmpty(afterRemoval), true
}

func universalOverlapOnly(ctx sdk.Context, toRemove, base *UniversalPermissionDetails) *UniversalPermissionDetails {
	if !ctx.IsZero() {
		ctx.GasMeter().ConsumeGas(20, "UniversalRemoveOverlaps")
	}

	return universalOverlapOnlyWithAddrGas(ctx, toRemove, base)
}

func universalOverlapOnlyWithAddrGas(ctx sdk.Context, toRemove, base *UniversalPermissionDetails) *UniversalPermissionDetails {
	toRemove = AddDefaultsIfNil(toRemove)
	base = AddDefaultsIfNil(base)

	removedTimelineTime := rangeOverlapOnly(toRemove.TimelineTime, base.TimelineTime)
	if removedTimelineTime == nil {
		return nil
	}
	removedToken := rangeOverlapOnly(toRemove.TokenId, base.TokenId)
	if removedToken == nil {
		return nil
	}
	removedTransferTime := rangeOverlapOnly(toRemove.TransferTime, base.TransferTime)
	if removedTransferTime == nil {
		return nil
	}
	removedOwnershipTime := rangeOverlapOnly(toRemove.OwnershipTime, base.OwnershipTime)
	if removedOwnershipTime == nil {
		return nil
	}

	chargeUniversalAddressListGas(ctx, toRemove, base)

	removedToList, ok := removedAddressListOnly(toRemove.ToList, base.ToList)
	if !ok {
		return nil
	}
	removedFromList, ok := removedAddressListOnly(toRemove.FromList, base.FromList)
	if !ok {
		return nil
	}
	removedInitiatedByList, ok := removedAddressListOnly(toRemove.InitiatedByList, base.InitiatedByList)
	if !ok {
		return nil
	}
	removedApprovalIdList, ok := removedAddressListOnly(toRemove.ApprovalIdList, base.ApprovalIdList)
	if !ok {
		return nil
	}

	return &UniversalPermissionDetails{
		TimelineTime:    removedTimelineTime,
		TokenId:         removedToken,
		TransferTime:    removedTransferTime,
		OwnershipTime:   removedOwnershipTime,
		ToList:          removedToList,
		FromList:        removedFromList,
		InitiatedByList: removedInitiatedByList,
		ApprovalIdList:  removedApprovalIdList,
		ArbitraryValue:  base.ArbitraryValue,
	}
}

func universalRemoveRemainingInto(ctx sdk.Context, toRemove, base *UniversalPermissionDetails, dst []*UniversalPermissionDetails) []*UniversalPermissionDetails {
	if !ctx.IsZero() {
		ctx.GasMeter().ConsumeGas(20, "UniversalRemoveOverlaps")
	}

	return universalRemoveRemainingIntoWithAddrGas(ctx, toRemove, base, dst)
}

func universalRemoveRemainingIntoWithAddrGas(ctx sdk.Context, toRemove, base *UniversalPermissionDetails, dst []*UniversalPermissionDetails) []*UniversalPermissionDetails {
	toRemove = AddDefaultsIfNil(toRemove)
	base = AddDefaultsIfNil(base)

	tlRem0, tlRem1, tlRemLen, removedTimelineTime := removeUintRangeInline(toRemove.TimelineTime, base.TimelineTime)
	if removedTimelineTime == nil {
		return append(dst, base)
	}

	tokRem0, tokRem1, tokRemLen, removedToken := removeUintRangeInline(toRemove.TokenId, base.TokenId)
	if removedToken == nil {
		return append(dst, base)
	}

	trRem0, trRem1, trRemLen, removedTransferTime := removeUintRangeInline(toRemove.TransferTime, base.TransferTime)
	if removedTransferTime == nil {
		return append(dst, base)
	}

	owRem0, owRem1, owRemLen, removedOwnershipTime := removeUintRangeInline(toRemove.OwnershipTime, base.OwnershipTime)
	if removedOwnershipTime == nil {
		return append(dst, base)
	}

	chargeUniversalAddressListGas(ctx, toRemove, base)

	toListAfterRemoval, removedToList, hasToRem, ok := removeAddressListFast(toRemove.ToList, base.ToList)
	if !ok {
		return append(dst, base)
	}

	fromListAfterRemoval, removedFromList, hasFromRem, ok := removeAddressListFast(toRemove.FromList, base.FromList)
	if !ok {
		return append(dst, base)
	}

	initiatedByListAfterRemoval, removedInitiatedByList, hasInitRem, ok := removeAddressListFast(toRemove.InitiatedByList, base.InitiatedByList)
	if !ok {
		return append(dst, base)
	}

	approvalIdListAfterRemoval, _, hasAppRem, ok := removeAddressListFast(toRemove.ApprovalIdList, base.ApprovalIdList)
	if !ok {
		return append(dst, base)
	}

	remCap := tlRemLen + tokRemLen + trRemLen + owRemLen
	if hasToRem {
		remCap++
	}
	if hasFromRem {
		remCap++
	}
	if hasInitRem {
		remCap++
	}
	if hasAppRem {
		remCap++
	}
	if remCap == 0 {
		return dst
	}

	slab := make([]UniversalPermissionDetails, remCap)
	sOff := 0
	dst = slices.Grow(dst, remCap)

	if tlRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    tlRem0,
			TokenId:         base.TokenId,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
		if tlRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    tlRem1,
				TokenId:         base.TokenId,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			dst = append(dst, &slab[sOff])
			sOff++
		}
	}

	if tokRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         tokRem0,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
		if tokRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         tokRem1,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			dst = append(dst, &slab[sOff])
			sOff++
		}
	}

	if trRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    trRem0,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
		if trRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    trRem1,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			dst = append(dst, &slab[sOff])
			sOff++
		}
	}

	if owRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   owRem0,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
		if owRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    removedTransferTime,
				OwnershipTime:   owRem1,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			dst = append(dst, &slab[sOff])
			sOff++
		}
	}

	if hasToRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          toListAfterRemoval,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
	}

	if hasFromRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        fromListAfterRemoval,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
	}

	if hasInitRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: initiatedByListAfterRemoval,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
		sOff++
	}

	if hasAppRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: removedInitiatedByList,
			ApprovalIdList:  approvalIdListAfterRemoval,
			ArbitraryValue:  base.ArbitraryValue,
		}
		dst = append(dst, &slab[sOff])
	}

	return dst
}

// removeUintRangeInline computes the exact same (afterRemoval, removed) as
// RemoveUintRangeFromUintRange without allocating intermediate []*UintRange slices.
// After-removal contains remLen in {0, 1, 2} elements (rem0, rem1).
// removed is nil iff RemoveUintRangeFromUintRange returns an empty removed slice.
func removeUintRangeInline(idxsToRemove, rangeObject *UintRange) (rem0, rem1 *UintRange, remLen int, removed *UintRange) {
	if idxsToRemove.End.LT(rangeObject.Start) || idxsToRemove.Start.GT(rangeObject.End) {
		return rangeObject, nil, 1, nil
	}
	if idxsToRemove.Start.LTE(rangeObject.Start) && idxsToRemove.End.GTE(rangeObject.End) {
		return nil, nil, 0, rangeObject
	}
	startGT := idxsToRemove.Start.GT(rangeObject.Start)
	endLT := idxsToRemove.End.LT(rangeObject.End)
	if startGT && endLT {
		slab := make([]UintRange, 2)
		slab[0] = UintRange{
			Start: rangeObject.Start,
			End:   subOneUint(idxsToRemove.Start),
		}
		slab[1] = UintRange{
			Start: addOneUint(idxsToRemove.End),
			End:   rangeObject.End,
		}
		return &slab[0], &slab[1], 2, idxsToRemove
	}
	if startGT {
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
		return &slab[0], nil, 1, &slab[1]
	}
	if endLT {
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
		return &slab[0], nil, 1, &slab[1]
	}
	return nil, nil, 0, nil
}

func UniversalRemoveOverlaps(ctx sdk.Context, toRemove *UniversalPermissionDetails, base *UniversalPermissionDetails) ([]*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	if !ctx.IsZero() {
		// Pure in-memory bigint/range arithmetic, no state access. Anchored just
		// below the SDK's IterNextCostFlat (30) — a store-iterator step does
		// strictly more work than this. The tx gas limit bounds the O(n*m) call
		// fan-out; no separate input-length cap is needed.
		ctx.GasMeter().ConsumeGas(20, "UniversalRemoveOverlaps")
	}

	toRemove = AddDefaultsIfNil(toRemove)
	base = AddDefaultsIfNil(base)

	tlRem0, tlRem1, tlRemLen, removedTimelineTime := removeUintRangeInline(toRemove.TimelineTime, base.TimelineTime)
	if removedTimelineTime == nil {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	tokRem0, tokRem1, tokRemLen, removedToken := removeUintRangeInline(toRemove.TokenId, base.TokenId)
	if removedToken == nil {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	trRem0, trRem1, trRemLen, removedTransferTime := removeUintRangeInline(toRemove.TransferTime, base.TransferTime)
	if removedTransferTime == nil {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	owRem0, owRem1, owRemLen, removedOwnershipTime := removeUintRangeInline(toRemove.OwnershipTime, base.OwnershipTime)
	if removedOwnershipTime == nil {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	chargeUniversalAddressListGas(ctx, toRemove, base)

	toListAfterRemoval, removedToList := RemoveAddressListFromAddressList(toRemove.ToList, base.ToList)
	if IsAddressListEmpty(removedToList) {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	fromListAfterRemoval, removedFromList := RemoveAddressListFromAddressList(toRemove.FromList, base.FromList)
	if IsAddressListEmpty(removedFromList) {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	initiatedByListAfterRemoval, removedInitiatedByList := RemoveAddressListFromAddressList(toRemove.InitiatedByList, base.InitiatedByList)
	if IsAddressListEmpty(removedInitiatedByList) {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	approvalIdListAfterRemoval, removedApprovalIdList := RemoveAddressListFromAddressList(toRemove.ApprovalIdList, base.ApprovalIdList)
	if IsAddressListEmpty(removedApprovalIdList) {
		return []*UniversalPermissionDetails{base}, []*UniversalPermissionDetails{}
	}

	hasToRem := !IsAddressListEmpty(toListAfterRemoval)
	hasFromRem := !IsAddressListEmpty(fromListAfterRemoval)
	hasInitRem := !IsAddressListEmpty(initiatedByListAfterRemoval)
	hasAppRem := !IsAddressListEmpty(approvalIdListAfterRemoval)

	remCap := tlRemLen + tokRemLen + trRemLen + owRemLen
	if hasToRem {
		remCap++
	}
	if hasFromRem {
		remCap++
	}
	if hasInitRem {
		remCap++
	}
	if hasAppRem {
		remCap++
	}

	slab := make([]UniversalPermissionDetails, remCap+1)
	sOff := 0
	remaining := make([]*UniversalPermissionDetails, 0, remCap)

	if tlRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    tlRem0,
			TokenId:         base.TokenId,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
		if tlRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    tlRem1,
				TokenId:         base.TokenId,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			remaining = append(remaining, &slab[sOff])
			sOff++
		}
	}

	if tokRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         tokRem0,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
		if tokRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         tokRem1,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			remaining = append(remaining, &slab[sOff])
			sOff++
		}
	}

	if trRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    trRem0,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
		if trRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    trRem1,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			remaining = append(remaining, &slab[sOff])
			sOff++
		}
	}

	if owRemLen >= 1 {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   owRem0,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
		if owRemLen == 2 {
			slab[sOff] = UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    removedTransferTime,
				OwnershipTime:   owRem1,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			}
			remaining = append(remaining, &slab[sOff])
			sOff++
		}
	}

	if hasToRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          toListAfterRemoval,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
	}

	if hasFromRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        fromListAfterRemoval,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
	}

	if hasInitRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: initiatedByListAfterRemoval,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
	}

	if hasAppRem {
		slab[sOff] = UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: removedInitiatedByList,
			ApprovalIdList:  approvalIdListAfterRemoval,
			ArbitraryValue:  base.ArbitraryValue,
		}
		remaining = append(remaining, &slab[sOff])
		sOff++
	}

	slab[sOff] = UniversalPermissionDetails{
		TimelineTime:    removedTimelineTime,
		TokenId:         removedToken,
		TransferTime:    removedTransferTime,
		OwnershipTime:   removedOwnershipTime,
		ToList:          removedToList,
		FromList:        removedFromList,
		InitiatedByList: removedInitiatedByList,
		ApprovalIdList:  removedApprovalIdList,
		ArbitraryValue:  base.ArbitraryValue,
	}
	removedDetails := []*UniversalPermissionDetails{&slab[sOff]}

	return remaining, removedDetails
}

func isValidNonInvertedRange(r *UintRange) bool {
	return r != nil && !r.Start.IsNil() && !r.End.IsNil() && !r.Start.GT(r.End)
}

func allValidNonInvertedRanges(ranges []*UintRange) bool {
	for _, r := range ranges {
		if !isValidNonInvertedRange(r) {
			return false
		}
	}
	return true
}

func countRangeRemForOverlap(ov, base *UintRange) int {
	cnt := 0
	if ov.Start.GT(base.Start) {
		cnt++
	}
	if ov.End.LT(base.End) {
		cnt++
	}
	return cnt
}

// countUniversalRemainingForOverlap returns the exact number of remaining fragments
// that universalRemoveRemainingInto(ov, base) produces when ov = B ∩ base (ov ⊆ base,
// non-empty, valid non-inverted ranges), without allocating any structs or slices.
func countUniversalRemainingForOverlap(ov, base *UniversalPermissionDetails) int {
	cnt := countRangeRemForOverlap(ov.TimelineTime, base.TimelineTime) +
		countRangeRemForOverlap(ov.TokenId, base.TokenId) +
		countRangeRemForOverlap(ov.TransferTime, base.TransferTime) +
		countRangeRemForOverlap(ov.OwnershipTime, base.OwnershipTime)
	if hasAddressListRemainder(ov.ToList, base.ToList) {
		cnt++
	}
	if hasAddressListRemainder(ov.FromList, base.FromList) {
		cnt++
	}
	if hasAddressListRemainder(ov.InitiatedByList, base.InitiatedByList) {
		cnt++
	}
	if hasAddressListRemainder(ov.ApprovalIdList, base.ApprovalIdList) {
		cnt++
	}
	return cnt
}

func consumeUniversalGasBatch(gm storetypes.GasMeter, count int) {
	hi, gas := bits.Mul64(uint64(count), 20)
	if hi == 0 && canBatchGas(gm, gas) {
		if gas > 0 {
			gm.ConsumeGas(gas, "UniversalRemoveOverlaps")
		}
		return
	}
	for i := 0; i < count; i++ {
		gm.ConsumeGas(20, "UniversalRemoveOverlaps")
	}
}

type firstMatchOverlap struct {
	ov      *UniversalPermissionDetails
	origIdx int
}

func GetFirstMatchOnly(ctx sdk.Context, permissions []*UniversalPermission) []*UniversalPermissionDetails {
	allValid := true
	for _, permission := range permissions {
		if (permission.UsesTokenIds && !allValidNonInvertedRanges(permission.TokenIds)) ||
			(permission.UsesTimelineTimes && !allValidNonInvertedRanges(permission.TimelineTimes)) ||
			(permission.UsesTransferTimes && !allValidNonInvertedRanges(permission.TransferTimes)) ||
			(permission.UsesOwnershipTimes && !allValidNonInvertedRanges(permission.OwnershipTimes)) {
			allValid = false
			break
		}
	}
	if !allValid {
		return getFirstMatchOnlySlow(ctx, permissions)
	}

	meterGas := !ctx.IsZero()
	var gm storetypes.GasMeter
	if meterGas {
		gm = ctx.GasMeter()
	}

	toRemove := []*UniversalPermissionDetails{}
	overlaps := make([]firstMatchOverlap, 0, 8)
	inOld := make([]*UniversalPermissionDetails, 0, 8)
	oldNext := make([]*UniversalPermissionDetails, 0, 8)

	for _, permission := range permissions {
		tokenIds := GetUintRangesWithOptions(permission.TokenIds, permission.UsesTokenIds)
		timelineTimes := GetUintRangesWithOptions(permission.TimelineTimes, permission.UsesTimelineTimes)
		transferTimes := GetUintRangesWithOptions(permission.TransferTimes, permission.UsesTransferTimes)
		ownershipTimes := GetUintRangesWithOptions(permission.OwnershipTimes, permission.UsesOwnershipTimes)
		permanentlyPermittedTimes := GetUintRangesWithOptions(permission.PermanentlyPermittedTimes, true)
		permanentlyForbiddenTimes := GetUintRangesWithOptions(permission.PermanentlyForbiddenTimes, true)
		arbitraryValue := permission.ArbitraryValue

		toList := GetListWithOptions(permission.ToList, permission.UsesToList)
		fromList := GetListWithOptions(permission.FromList, permission.UsesFromList)
		initiatedByList := GetListWithOptions(permission.InitiatedByList, permission.UsesInitiatedByList)
		approvalIdList := GetListWithOptions(permission.ApprovalIdList, permission.UsesApprovalId)

		for _, tokenId := range tokenIds {
			for _, timelineTime := range timelineTimes {
				for _, transferTime := range transferTimes {
					for _, ownershipTime := range ownershipTimes {
						candidate := &UniversalPermissionDetails{
							TokenId:         tokenId,
							TimelineTime:    timelineTime,
							TransferTime:    transferTime,
							OwnershipTime:   ownershipTime,
							ToList:          toList,
							FromList:        fromList,
							InitiatedByList: initiatedByList,
							ApprovalIdList:  approvalIdList,
						}
						candidate = AddDefaultsIfNil(candidate)

						k := len(toRemove)
						overlaps = overlaps[:0]
						if k > 0 {
							hi, scanGas := bits.Mul64(uint64(k), 20)
							if !meterGas || (hi == 0 && canBatchGas(gm, scanGas)) {
								if meterGas && scanGas > 0 {
									gm.ConsumeGas(scanGas, "UniversalRemoveOverlaps")
								}
								for j := 0; j < k; j++ {
									if ov := universalOverlapOnlyWithAddrGas(ctx, toRemove[j], candidate); ov != nil {
										overlaps = append(overlaps, firstMatchOverlap{ov: ov, origIdx: j})
									}
								}
							} else {
								for j := 0; j < k; j++ {
									gm.ConsumeGas(20, "UniversalRemoveOverlaps")
									if ov := universalOverlapOnlyWithAddrGas(ctx, toRemove[j], candidate); ov != nil {
										overlaps = append(overlaps, firstMatchOverlap{ov: ov, origIdx: j})
									}
								}
							}
						}

						if len(overlaps) == 0 {
							candidate.PermanentlyPermittedTimes = permanentlyPermittedTimes
							candidate.PermanentlyForbiddenTimes = permanentlyForbiddenTimes
							candidate.ArbitraryValue = arbitraryValue
							toRemove = append(toRemove, candidate)
							continue
						}

						// toRemove entries are pairwise disjoint by construction, so each overlap
						// ov_t = candidate ∩ toRemove[origIdx_t] only intersects toRemove[origIdx_t]
						// in the discarded inNewButNotOld set. Tracking inNewLen via exact O(1)
						// fragment counts preserves exact GasConsumed and stride-1 OOG panic points
						// without O(O*K) slice copies or discarded fragment allocations.
						inOld = append(inOld[:0], candidate)
						inNewLen := k
						for _, item := range overlaps {
							oldNext = oldNext[:0]
							hi, oldGas := bits.Mul64(uint64(len(inOld)), 20)
							if !meterGas || (hi == 0 && canBatchGas(gm, oldGas)) {
								if meterGas && oldGas > 0 {
									gm.ConsumeGas(oldGas, "UniversalRemoveOverlaps")
								}
								for _, base := range inOld {
									oldNext = universalRemoveRemainingIntoWithAddrGas(ctx, item.ov, base, oldNext)
								}
							} else {
								for _, base := range inOld {
									gm.ConsumeGas(20, "UniversalRemoveOverlaps")
									oldNext = universalRemoveRemainingIntoWithAddrGas(ctx, item.ov, base, oldNext)
								}
							}
							inOld, oldNext = oldNext, inOld

							if meterGas {
								consumeUniversalGasBatch(gm, inNewLen)
								chargeUniversalAddressListGas(ctx, item.ov, toRemove[item.origIdx])
								remCount := countUniversalRemainingForOverlap(item.ov, toRemove[item.origIdx])
								inNewLen = inNewLen - 1 + remCount
							}
						}

						for _, remaining := range inOld {
							remaining.PermanentlyPermittedTimes = permanentlyPermittedTimes
							remaining.PermanentlyForbiddenTimes = permanentlyForbiddenTimes
							remaining.ArbitraryValue = arbitraryValue
							toRemove = append(toRemove, remaining)
						}
					}
				}
			}
		}
	}

	return toRemove
}

func getFirstMatchOnlySlow(ctx sdk.Context, permissions []*UniversalPermission) []*UniversalPermissionDetails {
	toRemove := []*UniversalPermissionDetails{}
	for _, permission := range permissions {
		tokenIds := GetUintRangesWithOptions(permission.TokenIds, permission.UsesTokenIds)
		timelineTimes := GetUintRangesWithOptions(permission.TimelineTimes, permission.UsesTimelineTimes)
		transferTimes := GetUintRangesWithOptions(permission.TransferTimes, permission.UsesTransferTimes)
		ownershipTimes := GetUintRangesWithOptions(permission.OwnershipTimes, permission.UsesOwnershipTimes)
		permanentlyPermittedTimes := GetUintRangesWithOptions(permission.PermanentlyPermittedTimes, true)
		permanentlyForbiddenTimes := GetUintRangesWithOptions(permission.PermanentlyForbiddenTimes, true)
		arbitraryValue := permission.ArbitraryValue

		toList := GetListWithOptions(permission.ToList, permission.UsesToList)
		fromList := GetListWithOptions(permission.FromList, permission.UsesFromList)
		initiatedByList := GetListWithOptions(permission.InitiatedByList, permission.UsesInitiatedByList)

		approvalIdList := GetListWithOptions(permission.ApprovalIdList, permission.UsesApprovalId)

		for _, tokenId := range tokenIds {
			for _, timelineTime := range timelineTimes {
				for _, transferTime := range transferTimes {
					for _, ownershipTime := range ownershipTimes {
						brokenDown := []*UniversalPermissionDetails{
							{
								TokenId:         tokenId,
								TimelineTime:    timelineTime,
								TransferTime:    transferTime,
								OwnershipTime:   ownershipTime,
								ToList:          toList,
								FromList:        fromList,
								InitiatedByList: initiatedByList,
								ApprovalIdList:  approvalIdList,
							},
						}

						_, inBrokenDownButNottoRemove, _ := GetOverlapsAndNonOverlaps(ctx, brokenDown, toRemove)
						for _, remaining := range inBrokenDownButNottoRemove {
							toRemove = append(toRemove, &UniversalPermissionDetails{
								TimelineTime:    remaining.TimelineTime,
								TokenId:         remaining.TokenId,
								TransferTime:    remaining.TransferTime,
								OwnershipTime:   remaining.OwnershipTime,
								ToList:          remaining.ToList,
								FromList:        remaining.FromList,
								InitiatedByList: remaining.InitiatedByList,
								ApprovalIdList:  remaining.ApprovalIdList,

								// Appended for future lookups (not involved in overlap logic)
								PermanentlyPermittedTimes: permanentlyPermittedTimes,
								PermanentlyForbiddenTimes: permanentlyForbiddenTimes,
								ArbitraryValue:            arbitraryValue,
							})
						}
					}
				}
			}
		}
	}

	return toRemove
}

// IMPORTANT PRECONDITION: Must be first match only
func ValidateUniversalPermissionUpdate(ctx sdk.Context, oldPermissions, newPermissions []*UniversalPermissionDetails) error {
	allOverlaps, inOldButNotNew, _ := GetOverlapsAndNonOverlaps(ctx, oldPermissions, newPermissions)

	// Check none in old but not new
	if err := ValidateNoMissingPermissions(inOldButNotNew); err != nil {
		return err
	}

	// Check no overlapping permissions
	if err := ValidateOverlappingPermissions(allOverlaps); err != nil {
		return err
	}

	return nil
}
