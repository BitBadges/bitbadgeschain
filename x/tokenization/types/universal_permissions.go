package types

import (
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

	// Find all overlaps between old and new permissions
	for _, oldPerm := range firstDetails {
		for _, newPerm := range secondDetails {
			_, overlaps := UniversalRemoveOverlaps(ctx, newPerm, oldPerm)
			for _, overlap := range overlaps {
				allOverlaps = append(allOverlaps, &Overlap{
					Overlap:       overlap,
					FirstDetails:  oldPerm,
					SecondDetails: newPerm,
				})
			}
		}
	}

	// Remove overlapping sections from both sets
	for _, overlap := range allOverlaps {
		inOldButNotNew, _ = UniversalRemoveOverlapFromValues(ctx, overlap.Overlap, inOldButNotNew)
		inNewButNotOld, _ = UniversalRemoveOverlapFromValues(ctx, overlap.Overlap, inNewButNotOld)
	}

	return allOverlaps, inOldButNotNew, inNewButNotOld
}

// Remove overlap from value -> remaining, removed
func UniversalRemoveOverlapFromValues(ctx sdk.Context, overlap *UniversalPermissionDetails, valuesToCheck []*UniversalPermissionDetails) ([]*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	newValuesToCheck := []*UniversalPermissionDetails{}
	removed := []*UniversalPermissionDetails{}
	for _, base := range valuesToCheck {
		remaining, overlaps := UniversalRemoveOverlaps(ctx, overlap, base)
		newValuesToCheck = append(newValuesToCheck, remaining...)
		removed = append(removed, overlaps...)
	}

	return newValuesToCheck, removed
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
		return &UintRange{
				Start: rangeObject.Start,
				End:   idxsToRemove.Start.SubUint64(1),
			}, &UintRange{
				Start: idxsToRemove.End.AddUint64(1),
				End:   rangeObject.End,
			}, 2, idxsToRemove
	}
	if startGT {
		minEnd := idxsToRemove.End
		if idxsToRemove.End.GT(rangeObject.End) {
			minEnd = rangeObject.End
		}
		return &UintRange{
				Start: rangeObject.Start,
				End:   idxsToRemove.Start.SubUint64(1),
			}, nil, 1, &UintRange{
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
				Start: idxsToRemove.End.AddUint64(1),
				End:   rangeObject.End,
			}, nil, 1, &UintRange{
				Start: maxStart,
				End:   idxsToRemove.End,
			}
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

	remaining := make([]*UniversalPermissionDetails, 0, remCap)

	if tlRemLen >= 1 {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    tlRem0,
			TokenId:         base.TokenId,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
		if tlRemLen == 2 {
			remaining = append(remaining, &UniversalPermissionDetails{
				TimelineTime:    tlRem1,
				TokenId:         base.TokenId,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			})
		}
	}

	if tokRemLen >= 1 {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         tokRem0,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
		if tokRemLen == 2 {
			remaining = append(remaining, &UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         tokRem1,
				TransferTime:    base.TransferTime,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			})
		}
	}

	if trRemLen >= 1 {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    trRem0,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
		if trRemLen == 2 {
			remaining = append(remaining, &UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    trRem1,
				OwnershipTime:   base.OwnershipTime,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			})
		}
	}

	if owRemLen >= 1 {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   owRem0,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
		if owRemLen == 2 {
			remaining = append(remaining, &UniversalPermissionDetails{
				TimelineTime:    removedTimelineTime,
				TokenId:         removedToken,
				TransferTime:    removedTransferTime,
				OwnershipTime:   owRem1,
				ToList:          base.ToList,
				FromList:        base.FromList,
				InitiatedByList: base.InitiatedByList,
				ApprovalIdList:  base.ApprovalIdList,
				ArbitraryValue:  base.ArbitraryValue,
			})
		}
	}

	if hasToRem {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          toListAfterRemoval,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if hasFromRem {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        fromListAfterRemoval,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if hasInitRem {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: initiatedByListAfterRemoval,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if hasAppRem {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: removedInitiatedByList,
			ApprovalIdList:  approvalIdListAfterRemoval,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	removedDetails := []*UniversalPermissionDetails{
		{
			TimelineTime:    removedTimelineTime,
			TokenId:         removedToken,
			TransferTime:    removedTransferTime,
			OwnershipTime:   removedOwnershipTime,
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: removedInitiatedByList,
			ApprovalIdList:  removedApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		},
	}

	return remaining, removedDetails
}

func GetFirstMatchOnly(ctx sdk.Context, permissions []*UniversalPermission) []*UniversalPermissionDetails {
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
