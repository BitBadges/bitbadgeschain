package keeper

import (
	"bytes"
	"math"
	"slices"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	proto "github.com/gogo/protobuf/proto"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// This file is responsible for verifying that if we go from Value A to Value B for a timeline, that the update is valid
// So here, we check the following:
//-Assert the collection has the correct balances type, if we are updating a balance type-specific field
//-For all updates, check that we are able to update according to the permissions.
// This means we have to verify that the current permissions do not forbid the update.
//
//To do this, we have to do the following:
//-1) Get the combination of values which are "updated". Note this depends on the field, so this is kept generic through a function (GetUpdateCombinationsToCheck)
//		We are also dealing with timelines, so "updated" depends on the respective times, as well as the field value.
//		We do this in a multi step-process:
//		-First, we cast the timeline to UniversalPermission using only the TimelineTimes. We store the timeline VALUE in the ArbitraryValue field.
//		-Second, we get the overlaps and non-overlaps between the (old, new) timeline times.
//		 Note we also have to handle edge cases (in one but not the other). We add empty values where needed.
//		 This then leaves us with a list of all the (timeA-timeB, valueX) - (timeA-timeB, valueY) pairs we need to check.
//		-Third, we compare all valueX and valueY values to see if the actual value was updated.
//		 If the value was not updated, then for timeA-timeB, we do not need to check the permissions.
//		 If it was updated, we need to check the permissions for timeA-timeB.
//		-Lastly, if it was updated, in addition to just simply checking timeA-timeB, we may also have to be more specific with what that we need to check.
//		 Ex: If we go from [tokenIDs 1 to 10 -> www.example.com] to [tokenIDs 1 to 2 -> www.example2.com, tokenIDs 3 to 10 -> www.example.com],
//				 we only need to check tokenIDs 1 to 2 from timeA-timeB
//		 We eventually end with a (timeA-timeB, tokenIds, transferTimes, toList, fromList, initiatedByList) tuples array[] that we need to check, adding dummy values where needed.
//		 This step and the third step is field-specific, so that is why we do it via a generic custom function (GetUpdatedStringCombinations, GetUpdatedBoolCombinations, etc...)
//-2) For all the values that are considered "updated", we check if we are allowed to update them, according to the permissions.
//		This is done by fetching wherever the returned tuples from above overlaps any of the permission's (timelineTime, tokenIds, transferTimes, toList, fromList, initiatedByList) tuples, again adding dummy values where needed.
//		For all overlaps, we then assert that the current block time is NOT forbidden (permitted or undefined both correspond to allowed)
//		If all are not forbidden, it is a valid update.

// To make it easier, we first
func GetPotentialUpdatesForTimelineValues(ctx sdk.Context,
	times [][]*types.UintRange, values []interface{},
) []*types.UniversalPermissionDetails {
	castedPermissions := []*types.UniversalPermission{}
	for idx, time := range times {
		castedPermissions = append(castedPermissions, &types.UniversalPermission{
			TimelineTimes:     time,
			ArbitraryValue:    values[idx],
			UsesTimelineTimes: true,
		})
	}

	// I think this is unnecessary because we already disallow duplicate timeline times in ValidateBasic but I will keep it here for now
	return types.GetFirstMatchOnly(ctx, castedPermissions)
}

// Make a struct with a bool flag isApproved and an approval details arr
type ApprovalCriteriaWithIsApproved struct {
	ApprovalCriteria *types.ApprovalCriteria
	Uri              string
	CustomData       string
}

// applyApprovalCriteriaDetail merges one expanded permission detail into handled,
// preserving exact types.GetOverlapsAndNonOverlaps gas metering and output ordering
// while preallocating the next handled slice to exact capacity.
func applyApprovalCriteriaDetail(
	ctx sdk.Context,
	handled []*types.UniversalPermissionDetails,
	detail *types.UniversalPermissionDetails,
	permanentlyPermittedTimes []*types.UintRange,
	permanentlyForbiddenTimes []*types.UintRange,
) ([]*types.UniversalPermissionDetails, error) {
	brokenDown := [1]*types.UniversalPermissionDetails{detail}
	overlaps, inBrokenDownButNotHandled, inHandledButNotBrokenDown := types.GetOverlapsAndNonOverlaps(ctx, brokenDown[:], handled)

	nextHandled := make([]*types.UniversalPermissionDetails, 0, len(inHandledButNotBrokenDown)+len(inBrokenDownButNotHandled)+len(overlaps))
	nextHandled = append(nextHandled, inHandledButNotBrokenDown...)
	nextHandled = append(nextHandled, inBrokenDownButNotHandled...)

	for _, overlap := range overlaps {
		secondCriteria, ok := overlap.SecondDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)
		if !ok {
			return nil, sdkerrors.Wrapf(types.ErrInvalidArbitraryValueType, "expected []*ApprovalCriteriaWithIsApproved for SecondDetails, got %T", overlap.SecondDetails.ArbitraryValue)
		}
		firstCriteria, ok := overlap.FirstDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)
		if !ok {
			return nil, sdkerrors.Wrapf(types.ErrInvalidArbitraryValueType, "expected []*ApprovalCriteriaWithIsApproved for FirstDetails, got %T", overlap.FirstDetails.ArbitraryValue)
		}
		mergedApprovalCriteria := secondCriteria
		mergedApprovalCriteria = append(mergedApprovalCriteria, firstCriteria...)

		nextHandled = append(nextHandled, &types.UniversalPermissionDetails{
			TimelineTime:    overlap.Overlap.TimelineTime,
			TokenId:         overlap.Overlap.TokenId,
			TransferTime:    overlap.Overlap.TransferTime,
			OwnershipTime:   overlap.Overlap.OwnershipTime,
			ToList:          overlap.Overlap.ToList,
			FromList:        overlap.Overlap.FromList,
			InitiatedByList: overlap.Overlap.InitiatedByList,
			ApprovalIdList:  overlap.Overlap.ApprovalIdList,

			// Appended for future lookups (not involved in overlap logic)
			PermanentlyPermittedTimes: permanentlyPermittedTimes,
			PermanentlyForbiddenTimes: permanentlyForbiddenTimes,
			ArbitraryValue:            mergedApprovalCriteria,
		})
	}
	return nextHandled, nil
}

func expandAndMergeApprovalPermission(
	ctx sdk.Context,
	handled []*types.UniversalPermissionDetails,
	permission *types.UniversalPermission,
) ([]*types.UniversalPermissionDetails, error) {
	tokenIds := types.GetUintRangesWithOptions(permission.TokenIds, permission.UsesTokenIds)
	timelineTimes := types.GetUintRangesWithOptions(permission.TimelineTimes, permission.UsesTimelineTimes)
	transferTimes := types.GetUintRangesWithOptions(permission.TransferTimes, permission.UsesTransferTimes)
	ownershipTimes := types.GetUintRangesWithOptions(permission.OwnershipTimes, permission.UsesOwnershipTimes)
	if len(tokenIds) == 0 || len(timelineTimes) == 0 || len(transferTimes) == 0 || len(ownershipTimes) == 0 {
		return handled, nil
	}

	permanentlyPermittedTimes := types.GetUintRangesWithOptions(permission.PermanentlyPermittedTimes, true)
	permanentlyForbiddenTimes := types.GetUintRangesWithOptions(permission.PermanentlyForbiddenTimes, true)

	toList := types.GetListWithOptions(permission.ToList, permission.UsesToList)
	fromList := types.GetListWithOptions(permission.FromList, permission.UsesFromList)
	initiatedByList := types.GetListWithOptions(permission.InitiatedByList, permission.UsesInitiatedByList)
	approvalIdList := types.GetListWithOptions(permission.ApprovalIdList, permission.UsesApprovalId)

	approval := permission.ArbitraryValue.(*types.CollectionApproval)
	criteriaEntry := &ApprovalCriteriaWithIsApproved{
		ApprovalCriteria: approval.ApprovalCriteria,
		Uri:              approval.Uri,
		CustomData:       approval.CustomData,
	}

	// Each Cartesian step invokes types.GetOverlapsAndNonOverlaps, which meters
	// 20 gas per UniversalRemoveOverlaps call (consensus-gas-locked).
	var err error
	for _, tokenId := range tokenIds {
		for _, timelineTime := range timelineTimes {
			for _, transferTime := range transferTimes {
				for _, ownershipTime := range ownershipTimes {
					detail := &types.UniversalPermissionDetails{
						TokenId:         tokenId,
						TimelineTime:    timelineTime,
						TransferTime:    transferTime,
						OwnershipTime:   ownershipTime,
						ToList:          toList,
						FromList:        fromList,
						InitiatedByList: initiatedByList,
						ApprovalIdList:  approvalIdList,
						ArbitraryValue:  []*ApprovalCriteriaWithIsApproved{criteriaEntry},
					}
					handled, err = applyApprovalCriteriaDetail(ctx, handled, detail, permanentlyPermittedTimes, permanentlyForbiddenTimes)
					if err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return handled, nil
}

func GetFirstMatchOnlyWithApprovalCriteria(ctx sdk.Context, permissions []*types.UniversalPermission) ([]*types.UniversalPermissionDetails, error) {
	handled := []*types.UniversalPermissionDetails{}
	var err error
	for _, permission := range permissions {
		handled, err = expandAndMergeApprovalPermission(ctx, handled, permission)
		if err != nil {
			return nil, err
		}
	}

	// It is first match only, so we can do this
	// To help with determinism in comparing later, we sort by token ID
	return sortPermissionDetailsByTokenIDStart(handled), nil
}

// sortPermissionDetailsByTokenIDStart sorts handled ascending by TokenId.Start in O(n log n)
// while reversing ties on equal TokenId.Start to match the exact output order of the
// original strict-GT insertion sort (including non-nil empty slice semantics).
func sortPermissionDetailsByTokenIDStart(handled []*types.UniversalPermissionDetails) []*types.UniversalPermissionDetails {
	n := len(handled)
	returnArr := make([]*types.UniversalPermissionDetails, n)
	for i, item := range handled {
		returnArr[n-1-i] = item
	}
	slices.SortStableFunc(returnArr, func(a, b *types.UniversalPermissionDetails) int {
		if a.TokenId.Start.LT(b.TokenId.Start) {
			return -1
		}
		if a.TokenId.Start.GT(b.TokenId.Start) {
			return 1
		}
		return 0
	})
	return returnArr
}

func (k Keeper) GetDetailsToCheck(ctx sdk.Context, collection *types.TokenCollection, oldApprovals []*types.CollectionApproval, newApprovals []*types.CollectionApproval) ([]*types.UniversalPermissionDetails, error) {
	x := [][]*types.UintRange{}
	x = append(x, []*types.UintRange{
		// Dummmy range since collection approvals dont use timeline times
		{
			Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64),
		},
	})

	y := [][]*types.UintRange{}
	y = append(y, []*types.UintRange{
		// Dummmy range since collection approvals dont use timeline times
		{
			Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64),
		},
	})

	// This is just to maintain consistency with the legacy features when we used to have timeline times
	oldTimelineFirstMatches := GetPotentialUpdatesForTimelineValues(ctx, x, []interface{}{oldApprovals})
	newTimelineFirstMatches := GetPotentialUpdatesForTimelineValues(ctx, y, []interface{}{newApprovals})

	detailsToCheck, err := GetUpdateCombinationsToCheck(ctx, oldTimelineFirstMatches, newTimelineFirstMatches, []*types.CollectionApproval{}, func(ctx sdk.Context, oldValue interface{}, newValue interface{}) ([]*types.UniversalPermissionDetails, error) {
		// This is a little different from the other functions because it is not first match only

		// Expand all collection approved transfers so that they are manipulated according to options and approvalCriteria / allowedCombinations are len 1
		oldApprovals := oldValue.([]*types.CollectionApproval)
		newApprovals := newValue.([]*types.CollectionApproval)

		// Step 1: Merge so we get approvalCriteria arrays of proper length such that it is first match and each (to, from, init, time, ids, ownershipTimes) is only seen once
		// Step 2: Compare as we had previously

		// Step 1:
		oldApprovalsCasted, err := k.CastCollectionApprovalToUniversalPermission(ctx, oldApprovals)
		if err != nil {
			return nil, err
		}
		firstMatchesForOld, err := GetFirstMatchOnlyWithApprovalCriteria(ctx, oldApprovalsCasted)
		if err != nil {
			return nil, err
		}

		newApprovalsCasted, err := k.CastCollectionApprovalToUniversalPermission(ctx, newApprovals)
		if err != nil {
			return nil, err
		}
		firstMatchesForNew, err := GetFirstMatchOnlyWithApprovalCriteria(ctx, newApprovalsCasted)
		if err != nil {
			return nil, err
		}

		// Step 2:
		// For every token, we need to check if the new provided value is different in any way from the old value for each token ID
		// The overlapObjects from GetOverlapsAndNonOverlaps will return which token IDs overlap
		// Note this okay since we already converted everything to first match only in the previous step
		detailsToReturn := []*types.UniversalPermissionDetails{}
		overlapObjects, inOldButNotNew, inNewButNotOld := types.GetOverlapsAndNonOverlaps(ctx, firstMatchesForOld, firstMatchesForNew)
		// Memoize canonical proto comparisons across identical (old, new) ApprovalCriteria
		// pointer pairs to avoid redundant O(R * |ApprovalCriteria|) marshaling when an
		// approval spans many disjoint ranges. Map is lookup-only (never iterated).
		var criteriaEqCache map[[2]*types.ApprovalCriteria]bool
		for _, overlapObject := range overlapObjects {
			overlap := overlapObject.Overlap
			oldDetails := overlapObject.FirstDetails
			newDetails := overlapObject.SecondDetails
			different := false
			if (oldDetails.ArbitraryValue == nil && newDetails.ArbitraryValue != nil) || (oldDetails.ArbitraryValue != nil && newDetails.ArbitraryValue == nil) {
				different = true
			} else {
				oldArbVal := oldDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)
				newArbVal := newDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)

				oldVal := oldArbVal
				newVal := newArbVal

				// Go one by one comparing old to new as flat array (if 2d array is empty we still treat it as an empty element
				if len(oldVal) != len(newVal) {
					different = true
				} else {
					for i := 0; i < len(oldVal); i++ {
						if oldVal[i].Uri != newVal[i].Uri ||
							oldVal[i].CustomData != newVal[i].CustomData {
							different = true
							break
						}
						aCrit, bCrit := oldVal[i].ApprovalCriteria, newVal[i].ApprovalCriteria
						if aCrit != bCrit {
							key := [2]*types.ApprovalCriteria{aCrit, bCrit}
							eq, cached := criteriaEqCache[key]
							if !cached {
								eq = approvalCriteriaEqual(aCrit, bCrit)
								if criteriaEqCache == nil {
									criteriaEqCache = make(map[[2]*types.ApprovalCriteria]bool, 8)
								}
								criteriaEqCache[key] = eq
							}
							if !eq {
								different = true
								break
							}
						}
					}
				}
			}

			if different {
				detailsToReturn = append(detailsToReturn, overlap)
			}
		}

		// If there are combinations in old but not new, then it is considered updated. If it is in new but not old, then it is considered updated.
		detailsToReturn = append(detailsToReturn, inOldButNotNew...)
		detailsToReturn = append(detailsToReturn, inNewButNotOld...)

		return detailsToReturn, nil
	})
	if err != nil {
		return nil, err
	}

	return detailsToCheck, nil
}

// ValidateCollectionApprovalsWithInvariants validates collection approvals with invariants using keeper context
// This allows proper checking of address lists (e.g., whether FromListId includes "Mint")
// and that EVM query challenge contract addresses are actual contracts.
func (k Keeper) ValidateCollectionApprovalsWithInvariants(ctx sdk.Context, collectionApprovals []*types.CollectionApproval, canChangeValues bool, collection *types.TokenCollection) error {
	// First validate the basic collection approvals
	if err := types.ValidateCollectionApprovals(ctx, collectionApprovals, canChangeValues); err != nil {
		return err
	}

	// Validate that EVM query challenge contract addresses are contracts (has code)
	for _, approval := range collectionApprovals {
		if approval.ApprovalCriteria != nil && len(approval.ApprovalCriteria.EvmQueryChallenges) > 0 {
			if err := k.ValidateEVMQueryChallengesAreContracts(ctx, approval.ApprovalCriteria.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrapf(err, "approval %s: %s", approval.ApprovalId, err.Error())
			}
		}
	}

	// Validate allowBackedMinting guardrails
	for _, collectionApproval := range collectionApprovals {
		if collectionApproval.ApprovalCriteria == nil || !collectionApproval.ApprovalCriteria.AllowBackedMinting {
			continue
		}

		// Rule 4: Reject if collection has no cosmosCoinBackedPath
		if collection == nil || collection.Invariants == nil || collection.Invariants.CosmosCoinBackedPath == nil {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowBackedMinting=true but collection has no cosmosCoinBackedPath in invariants", collectionApproval.ApprovalId)
		}

		backingAddr := collection.Invariants.CosmosCoinBackedPath.Address

		// Rule 1-2: Exactly one of fromListId/toListId must be exactly the backing address
		fromIsBackingAddr := k.isExactlyAddress(ctx, collectionApproval.FromListId, backingAddr)
		toIsBackingAddr := k.isExactlyAddress(ctx, collectionApproval.ToListId, backingAddr)

		if fromIsBackingAddr && toIsBackingAddr {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowBackedMinting=true but both fromListId and toListId match the backing address (%s); exactly one must match", collectionApproval.ApprovalId, backingAddr)
		}
		if !fromIsBackingAddr && !toIsBackingAddr {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowBackedMinting=true but neither fromListId nor toListId is exactly the backing address (%s); set one side to this address", collectionApproval.ApprovalId, backingAddr)
		}

		// Rule 3: mustPrioritize must be true
		if !collectionApproval.ApprovalCriteria.MustPrioritize {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowBackedMinting=true but mustPrioritize is not set to true (backing address: %s)", collectionApproval.ApprovalId, backingAddr)
		}
	}

	// Validate allowSpecialWrapping guardrails (parity with allowBackedMinting above)
	// Note: We do NOT reject if CosmosCoinWrapperPaths is empty — the user may add paths
	// in the same or a subsequent transaction. We only enforce structural requirements.
	for _, collectionApproval := range collectionApprovals {
		if collectionApproval.ApprovalCriteria == nil || !collectionApproval.ApprovalCriteria.AllowSpecialWrapping {
			continue
		}

		// Rule 1: If wrapper paths exist, exactly one of fromListId/toListId must be exactly a wrapper path address
		if collection != nil && len(collection.CosmosCoinWrapperPaths) > 0 {
			fromIsWrapperAddr := false
			toIsWrapperAddr := false
			for _, path := range collection.CosmosCoinWrapperPaths {
				if k.isExactlyAddress(ctx, collectionApproval.FromListId, path.Address) {
					fromIsWrapperAddr = true
				}
				if k.isExactlyAddress(ctx, collectionApproval.ToListId, path.Address) {
					toIsWrapperAddr = true
				}
			}

			if fromIsWrapperAddr && toIsWrapperAddr {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowSpecialWrapping=true but both fromListId and toListId match a wrapper path address; exactly one must match", collectionApproval.ApprovalId)
			}
			if !fromIsWrapperAddr && !toIsWrapperAddr {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowSpecialWrapping=true but neither fromListId nor toListId is exactly a wrapper path address; set one side to the wrapper address", collectionApproval.ApprovalId)
			}
		}

		// Rule 2: mustPrioritize must be true
		if !collectionApproval.ApprovalCriteria.MustPrioritize {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "approval %s has allowSpecialWrapping=true but mustPrioritize is not set to true", collectionApproval.ApprovalId)
		}
	}

	// Check invariants if collection is provided
	if collection != nil && collection.Invariants != nil {
		if collection.Invariants.NoCustomOwnershipTimes {
			for _, collectionApproval := range collectionApprovals {
				if err := types.ValidateNoCustomOwnershipTimesInvariant(collectionApproval.OwnershipTimes, true); err != nil {
					return err
				}
				if collectionApproval.ApprovalCriteria != nil {
					if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(collectionApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
						return err
					}
				}
			}
		}

		// If cosmosCoinBackedPath is set, collection approvals cannot have a FromListId that includes Mint.
		if collection.Invariants.CosmosCoinBackedPath != nil {
			for _, collectionApproval := range collectionApprovals {
				fromIncludesMint, err := k.CheckAddresses(ctx, collectionApproval.FromListId, types.MintAddress)
				if err != nil {
					return sdkerrors.Wrapf(err, "failed to validate collection approval %s FromListId %q for backed collection", collectionApproval.ApprovalId, collectionApproval.FromListId)
				}
				if fromIncludesMint {
					return sdkerrors.Wrapf(types.ErrInvalidRequest, "collection approval %s FromListId %q cannot include Mint address when cosmosCoinBackedPath is set", collectionApproval.ApprovalId, collectionApproval.FromListId)
				}
			}
		}

		// Check noForcefulPostMintTransfers invariant
		// This only applies to approvals where FromListId is not only "Mint"
		if collection.Invariants.NoForcefulPostMintTransfers {
			for _, collectionApproval := range collectionApprovals {
				if collectionApproval.ApprovalCriteria != nil {
					// Get the address list object and check if it's only Mint
					fromList, err := k.GetAddressListById(ctx, collectionApproval.FromListId)
					if err == nil && isOnlyMint(fromList) {
						// FromListId is only Mint, so skip the check (allow forceful transfers from Mint)
						continue
					}

					// FromListId is not only Mint, so disallow forceful transfers
					if collectionApproval.ApprovalCriteria.OverridesFromOutgoingApprovals {
						return sdkerrors.Wrapf(types.ErrInvalidRequest, "collection approval %s has overridesFromOutgoingApprovals set to true, which is disallowed when noForcefulPostMintTransfers invariant is enabled (unless FromListId is only Mint)", collectionApproval.ApprovalId)
					}
					if collectionApproval.ApprovalCriteria.OverridesToIncomingApprovals {
						return sdkerrors.Wrapf(types.ErrInvalidRequest, "collection approval %s has overridesToIncomingApprovals set to true, which is disallowed when noForcefulPostMintTransfers invariant is enabled (unless FromListId is only Mint)", collectionApproval.ApprovalId)
					}
				}
			}
		}
	}

	return nil
}

// isOnlyMint checks if an address list contains only Mint
// It must be: whitelist = true, len(addresses) == 1, and addresses[0] == "Mint"
func isOnlyMint(addressList *types.AddressList) bool {
	return addressList != nil &&
		addressList.Whitelist &&
		len(addressList.Addresses) == 1 &&
		addressList.Addresses[0] == types.MintAddress
}

// isExactlyAddress checks if a list ID resolves to an address list that contains
// exactly the given address and nothing else (whitelist with a single entry).
// This prevents broader lists like "All" or multi-address lists from matching.
func (k Keeper) isExactlyAddress(ctx sdk.Context, listId string, address string) bool {
	addressList, err := k.GetAddressListById(ctx, listId)
	if err != nil {
		return false
	}
	return addressList.Whitelist &&
		len(addressList.Addresses) == 1 &&
		addressList.Addresses[0] == address
}

// validateExplicitLeafSignerAlgorithms requires every Merkle challenge with a
// non-empty LeafSigner to specify an explicit LeafSignerAlgorithm.
func validateExplicitLeafSignerAlgorithms(challenges []*types.MerkleChallenge) error {
	for i, challenge := range challenges {
		if challenge == nil {
			continue
		}
		if challenge.LeafSigner != "" && challenge.LeafSignerAlgorithm == types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED {
			return sdkerrors.Wrapf(
				types.ErrInvalidRequest,
				"merkle challenge at index %d specifies leafSigner without an explicit leafSignerAlgorithm",
				i,
			)
		}
	}
	return nil
}

// validateExplicitMerkleLeafSignerAlgorithmsOnDiff enforces explicit
// LeafSignerAlgorithm on any newly added approval or any existing approval
// whose MerkleChallenges changed relative to oldApprovals, while allowing
// previously stored legacy approvals whose MerkleChallenges are unchanged.
func validateExplicitMerkleLeafSignerAlgorithmsOnDiff(
	oldApprovals []*types.CollectionApproval,
	newApprovals []*types.CollectionApproval,
) error {
	existingByID := make(map[string][]*types.MerkleChallenge, len(oldApprovals))
	for _, approval := range oldApprovals {
		if approval == nil {
			continue
		}
		if approval.ApprovalCriteria != nil {
			existingByID[approval.ApprovalId] = approval.ApprovalCriteria.MerkleChallenges
		} else {
			existingByID[approval.ApprovalId] = nil
		}
	}

	for _, approval := range newApprovals {
		if approval == nil || approval.ApprovalCriteria == nil || len(approval.ApprovalCriteria.MerkleChallenges) == 0 {
			continue
		}
		existingChallenges, exists := existingByID[approval.ApprovalId]
		if exists && compareMerkleChallenges(existingChallenges, approval.ApprovalCriteria.MerkleChallenges) {
			continue
		}
		if err := validateExplicitLeafSignerAlgorithms(approval.ApprovalCriteria.MerkleChallenges); err != nil {
			return sdkerrors.Wrapf(err, "approval %s", approval.ApprovalId)
		}
	}
	return nil
}

func (k Keeper) ValidateCollectionApprovalsUpdate(ctx sdk.Context, collection *types.TokenCollection, oldApprovals []*types.CollectionApproval, newApprovals []*types.CollectionApproval, CanUpdateCollectionApprovals []*types.CollectionApprovalPermission) error {
	// Validate new approvals with invariants (with keeper context for proper address list checking)
	if err := k.ValidateCollectionApprovalsWithInvariants(ctx, newApprovals, true, collection); err != nil {
		return err
	}

	if err := validateExplicitMerkleLeafSignerAlgorithmsOnDiff(oldApprovals, newApprovals); err != nil {
		return err
	}

	detailsToCheck, err := k.GetDetailsToCheck(ctx, collection, oldApprovals, newApprovals)
	if err != nil {
		return err
	}

	err = k.CheckIfCollectionApprovalPermissionPermits(ctx, detailsToCheck, CanUpdateCollectionApprovals, "update collection approved transfers")
	if err != nil {
		return err
	}

	return nil
}

func approvalCriteriaEqual(a, b *types.ApprovalCriteria) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	bzA, errA := proto.Marshal(a)
	bzB, errB := proto.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(bzA, bzB)
}

func (k Keeper) ValidateUserOutgoingApprovalsUpdate(ctx sdk.Context, collection *types.TokenCollection, oldApprovals []*types.UserOutgoingApproval, newApprovals []*types.UserOutgoingApproval, CanUpdateCollectionApprovals []*types.UserOutgoingApprovalPermission, fromAddress string) error {
	for _, approval := range newApprovals {
		if approval != nil && approval.ApprovalCriteria != nil && len(approval.ApprovalCriteria.EvmQueryChallenges) > 0 {
			if err := k.ValidateEVMQueryChallengesAreContracts(ctx, approval.ApprovalCriteria.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrapf(err, "approval %s: %s", approval.ApprovalId, err.Error())
			}
		}
		if collection != nil && collection.Invariants != nil && collection.Invariants.NoCustomOwnershipTimes && approval != nil {
			if err := types.ValidateNoCustomOwnershipTimesInvariant(approval.OwnershipTimes, true); err != nil {
				return err
			}
			if approval.ApprovalCriteria != nil {
				if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(approval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
					return err
				}
			}
		}
	}

	old := types.CastOutgoingTransfersToCollectionTransfers(oldApprovals, fromAddress)
	new := types.CastOutgoingTransfersToCollectionTransfers(newApprovals, fromAddress)

	if err := validateExplicitMerkleLeafSignerAlgorithmsOnDiff(old, new); err != nil {
		return err
	}

	detailsToCheck, err := k.GetDetailsToCheck(ctx, collection, old, new)
	if err != nil {
		return err
	}

	err = k.CheckIfUserOutgoingApprovalPermissionPermits(ctx, detailsToCheck, CanUpdateCollectionApprovals, "update collection approved transfers")
	if err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateUserIncomingApprovalsUpdate(ctx sdk.Context, collection *types.TokenCollection, oldApprovals []*types.UserIncomingApproval, newApprovals []*types.UserIncomingApproval, CanUpdateCollectionApprovals []*types.UserIncomingApprovalPermission, toAddress string) error {
	for _, approval := range newApprovals {
		if approval != nil && approval.ApprovalCriteria != nil && len(approval.ApprovalCriteria.EvmQueryChallenges) > 0 {
			if err := k.ValidateEVMQueryChallengesAreContracts(ctx, approval.ApprovalCriteria.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrapf(err, "approval %s: %s", approval.ApprovalId, err.Error())
			}
		}
		if collection != nil && collection.Invariants != nil && collection.Invariants.NoCustomOwnershipTimes && approval != nil {
			if err := types.ValidateNoCustomOwnershipTimesInvariant(approval.OwnershipTimes, true); err != nil {
				return err
			}
			if approval.ApprovalCriteria != nil {
				if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(approval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
					return err
				}
			}
		}
	}

	old := types.CastIncomingTransfersToCollectionTransfers(oldApprovals, toAddress)
	new := types.CastIncomingTransfersToCollectionTransfers(newApprovals, toAddress)

	if err := validateExplicitMerkleLeafSignerAlgorithmsOnDiff(old, new); err != nil {
		return err
	}

	detailsToCheck, err := k.GetDetailsToCheck(ctx, collection, old, new)
	if err != nil {
		return err
	}

	err = k.CheckIfUserIncomingApprovalPermissionPermits(ctx, detailsToCheck, CanUpdateCollectionApprovals, "update collection approved transfers")
	if err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateTokenMetadataUpdate(ctx sdk.Context, oldTokenMetadata []*types.TokenMetadata, newTokenMetadata []*types.TokenMetadata, canUpdateTokenMetadata []*types.TokenIdsActionPermission) error {
	// Cast to UniversalPermissionDetails for compatibility with overlap functions and get first matches only (i.e. first match for each token ID)
	oldCasted := k.CastTokenMetadataToUniversalPermission(oldTokenMetadata)
	firstMatchesForOld := types.GetFirstMatchOnly(ctx, oldCasted)

	newCasted := k.CastTokenMetadataToUniversalPermission(newTokenMetadata)
	firstMatchesForNew := types.GetFirstMatchOnly(ctx, newCasted)

	// For every token, we need to check if the new provided value is different in any way from the old value for each specific token ID
	// The overlapObjects from GetOverlapsAndNonOverlaps will return which token IDs overlap
	detailsToCheck := []*types.UniversalPermissionDetails{}
	overlapObjects, inOldButNotNew, inNewButNotOld := types.GetOverlapsAndNonOverlaps(ctx, firstMatchesForOld, firstMatchesForNew)

	for _, overlapObject := range overlapObjects {
		overlap := overlapObject.Overlap
		oldDetails := overlapObject.FirstDetails
		newDetails := overlapObject.SecondDetails

		// ArbitraryValue contains the JSON-marshaled metadata string
		if (oldDetails.ArbitraryValue == nil && newDetails.ArbitraryValue != nil) || (oldDetails.ArbitraryValue != nil && newDetails.ArbitraryValue == nil) {
			detailsToCheck = append(detailsToCheck, overlap)
		} else if oldDetails.ArbitraryValue != nil && newDetails.ArbitraryValue != nil {
			oldVal, ok1 := oldDetails.ArbitraryValue.(string)
			newVal, ok2 := newDetails.ArbitraryValue.(string)

			if !ok1 || !ok2 {
				// Type assertion failed - treat as changed to be safe
				detailsToCheck = append(detailsToCheck, overlap)
			} else if newVal != oldVal {
				detailsToCheck = append(detailsToCheck, overlap)
			}
		}
		// If both are nil, no change, so we don't add to detailsToCheck
	}

	// If metadata is in old but not new, then it is considered updated. If it is in new but not old, then it is considered updated.
	detailsToCheck = append(detailsToCheck, inOldButNotNew...)
	detailsToCheck = append(detailsToCheck, inNewButNotOld...)

	// Only check permissions if there are actually changes
	if len(detailsToCheck) > 0 {
		if err := k.CheckIfTokenIdsActionPermissionPermits(ctx, detailsToCheck, canUpdateTokenMetadata, "update token metadata"); err != nil {
			return err
		}
	}

	return nil
}

func (k Keeper) ValidateCollectionMetadataUpdate(ctx sdk.Context, oldCollectionMetadata *types.CollectionMetadata, newCollectionMetadata *types.CollectionMetadata, canUpdateCollectionMetadata []*types.ActionPermission) error {
	// Check if value changed
	if oldCollectionMetadata == nil && newCollectionMetadata == nil {
		return nil
	}
	if (oldCollectionMetadata == nil && newCollectionMetadata != nil) || (oldCollectionMetadata != nil && newCollectionMetadata == nil) {
		// Value changed, need to check permissions
	} else if oldCollectionMetadata.Uri == newCollectionMetadata.Uri && oldCollectionMetadata.CustomData == newCollectionMetadata.CustomData {
		return nil
	}

	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canUpdateCollectionMetadata, "update collection metadata"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateManagerUpdate(ctx sdk.Context, oldManager string, newManager string, canUpdateManager []*types.ActionPermission) error {
	// Check if value changed
	if oldManager == newManager {
		return nil
	}

	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canUpdateManager, "update manager"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateCustomDataUpdate(ctx sdk.Context, oldCustomData string, newCustomData string, canUpdateCustomData []*types.ActionPermission) error {
	// Check if value changed
	if oldCustomData == newCustomData {
		return nil
	}

	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canUpdateCustomData, "update custom data"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateStandardsUpdate(ctx sdk.Context, oldStandards []string, newStandards []string, canUpdateStandards []*types.ActionPermission) error {
	// Check if value changed
	if len(oldStandards) != len(newStandards) {
		// Values changed, need to check permissions
	} else {
		allSame := true
		for i := 0; i < len(oldStandards); i++ {
			if oldStandards[i] != newStandards[i] {
				allSame = false
				break
			}
		}
		if allSame {
			return nil
		}
	}

	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canUpdateStandards, "update standards"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateIsArchivedUpdate(ctx sdk.Context, oldIsArchived bool, newIsArchived bool, canUpdateIsArchived []*types.ActionPermission) error {
	// Check if value changed
	if oldIsArchived == newIsArchived {
		return nil
	}

	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canUpdateIsArchived, "update is archived"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateAliasPathsAdd(ctx sdk.Context, canAddMoreAliasPaths []*types.ActionPermission) error {
	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canAddMoreAliasPaths, "add alias paths"); err != nil {
		return err
	}

	return nil
}

func (k Keeper) ValidateCosmosCoinWrapperPathsAdd(ctx sdk.Context, canAddMoreCosmosCoinWrapperPaths []*types.ActionPermission) error {
	// Check permissions
	if err := k.CheckIfActionPermissionPermits(ctx, canAddMoreCosmosCoinWrapperPaths, "add cosmos coin wrapper paths"); err != nil {
		return err
	}

	return nil
}
