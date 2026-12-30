package keeper

import (
	sdkerrors "cosmossdk.io/errors"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// DeductUserOutgoingApprovals will check if the current transfer is approved from the from's outgoing approvals and handle the approval tallying accordingly
func (k Keeper) DeductUserOutgoingApprovals(
	ctx sdk.Context,
	collection *types.TokenCollection,
	originalTransferBalances []*types.Balance,
	transfer *types.Transfer,
	transferMetadata TransferMetadata,
	userBalance *types.UserBalanceStore,
	eventTracking *EventTracking,
	userApprovalSettings *types.UserApprovalSettings,
) error {
	from := transferMetadata.From
	var castedApprovals []*types.CollectionApproval
	if userBalance.AutoApproveSelfInitiatedOutgoingTransfers && len(userBalance.OutgoingApprovals) == 0 {
		// Fast path: synthesize the single CollectionApproval directly on the stack,
		// skipping UserOutgoingApproval slice allocation + CastOutgoingTransfersToCollectionTransfers.
		var rangeSlab [3]types.UintRange
		rangeSlab[0] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		rangeSlab[1] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		rangeSlab[2] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		var ptrs [3]*types.UintRange
		ptrs[0] = &rangeSlab[0]
		ptrs[1] = &rangeSlab[1]
		ptrs[2] = &rangeSlab[2]
		synth := types.CollectionApproval{
			FromListId:        from,
			ToListId:          "AllWithMint",
			InitiatedByListId: from,
			TransferTimes:     ptrs[0:1:1],
			OwnershipTimes:    ptrs[1:2:2],
			TokenIds:          ptrs[2:3:3],
			ApprovalId:        "self-initiated-outgoing",
			Version:           zeroUint,
		}
		var single [1]*types.CollectionApproval
		single[0] = &synth
		castedApprovals = single[:]
	} else {
		currApprovals := userBalance.OutgoingApprovals
		if userBalance.AutoApproveSelfInitiatedOutgoingTransfers {
			currApprovals = AppendSelfInitiatedOutgoingApproval(currApprovals, from)
		}
		// Little hack to reuse the same function for all transfer objects (we cast everything to a collection transfer)
		castedApprovals = types.CastOutgoingTransfersToCollectionTransfers(currApprovals, from)
	}

	// We do not care about the return value here because it is user-level
	_, err := k.deductAndGetUserApprovals(
		ctx,
		collection,
		originalTransferBalances,
		transfer,
		castedApprovals,
		transferMetadata,
		eventTracking,
		"outgoing",
		userApprovalSettings,
		false,
	)
	return err
}

func (k Keeper) DeductUserIncomingApprovals(
	ctx sdk.Context,
	collection *types.TokenCollection,
	originalTransferBalances []*types.Balance,
	transfer *types.Transfer,
	transferMetadata TransferMetadata,
	userBalance *types.UserBalanceStore,
	eventTracking *EventTracking,
	userApprovalSettings *types.UserApprovalSettings,
) error {
	to := transferMetadata.To
	var castedApprovals []*types.CollectionApproval
	if len(userBalance.IncomingApprovals) == 0 && (userBalance.AutoApproveAllIncomingTransfers || userBalance.AutoApproveSelfInitiatedIncomingTransfers) {
		var rangeSlab [3]types.UintRange
		rangeSlab[0] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		rangeSlab[1] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		rangeSlab[2] = types.UintRange{Start: expanderUintOne, End: expanderUintMaxUint64}
		var ptrs [3]*types.UintRange
		ptrs[0] = &rangeSlab[0]
		ptrs[1] = &rangeSlab[1]
		ptrs[2] = &rangeSlab[2]
		initiatedByListId := to
		approvalId := "self-initiated-incoming"
		if userBalance.AutoApproveAllIncomingTransfers {
			initiatedByListId = "AllWithMint"
			approvalId = "all-incoming"
		}
		synth := types.CollectionApproval{
			FromListId:        "AllWithMint",
			ToListId:          to,
			InitiatedByListId: initiatedByListId,
			TransferTimes:     ptrs[0:1:1],
			OwnershipTimes:    ptrs[1:2:2],
			TokenIds:          ptrs[2:3:3],
			ApprovalId:        approvalId,
			Version:           zeroUint,
		}
		var single [1]*types.CollectionApproval
		single[0] = &synth
		castedApprovals = single[:]
	} else {
		currApprovals := userBalance.IncomingApprovals

		// Append synthetic approvals based on auto-approve flags.
		// These are auto-scannable (InitiatedByListId = "AllWithMint" or address),
		// so they don't require prioritization and are naturally skipped by onlyCheckPrioritized.
		if userBalance.AutoApproveAllIncomingTransfers {
			currApprovals = AppendAllIncomingApproval(currApprovals)
		} else if userBalance.AutoApproveSelfInitiatedIncomingTransfers {
			currApprovals = AppendSelfInitiatedIncomingApproval(currApprovals, to)
		}

		// Little hack to reuse the same function for all transfer objects (we cast everything to a collection transfer)
		castedApprovals = types.CastIncomingTransfersToCollectionTransfers(currApprovals, to)
	}

	// We do not care about the return value here because it is user-level
	_, err := k.deductAndGetUserApprovals(
		ctx,
		collection,
		originalTransferBalances,
		transfer,
		castedApprovals,
		transferMetadata,
		eventTracking,
		"incoming",
		userApprovalSettings,
		false,
	)
	return err
}

// DeductCollectionApprovalsAndGetUserApprovalsToCheck will check if the current transfer is allowed via the collection's approved transfers and handle any tallying accordingly
func (k Keeper) DeductCollectionApprovalsAndGetUserApprovalsToCheck(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transfer *types.Transfer,
	transferMetadata TransferMetadata,
	eventTracking *EventTracking,
	approvalLevel string,
) ([]*UserApprovalsToCheck, error) {
	return k.DeductAndGetUserApprovals(
		ctx,
		collection,
		transfer.Balances,
		transfer,
		collection.CollectionApprovals,
		transferMetadata,
		eventTracking,
		approvalLevel,
		nil, // no userApprovalSettings at collection level
	)
}

func onlyCheckPrioritizedApprovals(transfer *types.Transfer, approvalLevel string) bool {
	// prioritized approvals are checked first and if the "only" flag is set, we only check prioritized approvals
	onlyCheckPrioritized := false
	if approvalLevel == "collection" && transfer.OnlyCheckPrioritizedCollectionApprovals {
		onlyCheckPrioritized = true
	} else if approvalLevel == "outgoing" && transfer.OnlyCheckPrioritizedOutgoingApprovals {
		onlyCheckPrioritized = true
	} else if approvalLevel == "incoming" && transfer.OnlyCheckPrioritizedIncomingApprovals {
		onlyCheckPrioritized = true
	}

	return onlyCheckPrioritized
}

// buildPrioritizedApprovalsMap indexes transfer.PrioritizedApprovals entries matching
// (approvalLevel, approverAddress) by ApprovalId, preserving exact first-match
// precedence when duplicate ApprovalIds are present.
func buildPrioritizedApprovalsMap(
	prioritizedApprovals []*types.ApprovalIdentifierDetails,
	approvalLevel string,
	approverAddress string,
) map[string]*types.ApprovalIdentifierDetails {
	if len(prioritizedApprovals) == 0 {
		return nil
	}
	var m map[string]*types.ApprovalIdentifierDetails
	for _, pa := range prioritizedApprovals {
		if pa == nil {
			continue
		}
		if pa.ApprovalLevel != approvalLevel || pa.ApproverAddress != approverAddress {
			continue
		}
		if m == nil {
			m = make(map[string]*types.ApprovalIdentifierDetails, len(prioritizedApprovals))
		}
		if _, exists := m[pa.ApprovalId]; !exists {
			m[pa.ApprovalId] = pa
		}
	}
	return m
}

func FilterApprovalsWithPrioritizedHandling(
	_approvals []*types.CollectionApproval,
	transfer *types.Transfer,
	approvalLevel string,
	approverAddress string,
) ([]*types.CollectionApproval, error) {
	prioritizedByID := buildPrioritizedApprovalsMap(transfer.PrioritizedApprovals, approvalLevel, approverAddress)
	return filterApprovalsWithPrioritizedMap(_approvals, transfer, approvalLevel, approverAddress, prioritizedByID)
}

func filterApprovalsWithPrioritizedMap(
	_approvals []*types.CollectionApproval,
	transfer *types.Transfer,
	approvalLevel string,
	approverAddress string,
	prioritizedByID map[string]*types.ApprovalIdentifierDetails,
) ([]*types.CollectionApproval, error) {
	onlyCheckPrioritized := onlyCheckPrioritizedApprovals(transfer, approvalLevel)

	// Fast path: no prioritized approvals for this (level, approver) pair.
	if len(prioritizedByID) == 0 {
		if onlyCheckPrioritized || len(_approvals) == 0 {
			return []*types.CollectionApproval{}, nil
		}
		allAutoScannable := true
		autoCount := 0
		for _, approval := range _approvals {
			if types.CollectionApprovalIsAutoScannable(approval.ApprovalCriteria) {
				autoCount++
			} else {
				allAutoScannable = false
			}
		}
		if allAutoScannable {
			return _approvals, nil
		}
		if autoCount == 0 {
			return []*types.CollectionApproval{}, nil
		}
		filteredApprovals := make([]*types.CollectionApproval, 0, autoCount)
		for _, approval := range _approvals {
			if types.CollectionApprovalIsAutoScannable(approval.ApprovalCriteria) {
				filteredApprovals = append(filteredApprovals, approval)
			}
		}
		return filteredApprovals, nil
	}

	// Prioritized path: emit prioritized approvals first (validating versions in original
	// relative order), followed by auto-scannable non-prioritized approvals unless
	// onlyCheckPrioritized is set. Single allocation, identical ordering and errors.
	capHint := len(prioritizedByID)
	if !onlyCheckPrioritized && len(_approvals) > capHint {
		capHint = len(_approvals)
	}
	filteredApprovals := make([]*types.CollectionApproval, 0, capHint)
	for _, approval := range _approvals {
		prioritizedApproval, ok := prioritizedByID[approval.ApprovalId]
		if !ok {
			continue
		}
		if prioritizedApproval.Version.IsNil() {
			return nil, sdkerrors.Wrapf(types.ErrUintUnititialized, "version is uninitialized")
		}
		if !prioritizedApproval.Version.Equal(approval.Version) {
			return nil, sdkerrors.Wrapf(types.ErrMismatchedVersions, "versions are mismatched for a prioritized approval %s %s %s", prioritizedApproval.ApprovalId, prioritizedApproval.ApproverAddress, prioritizedApproval.ApprovalLevel)
		}
		filteredApprovals = append(filteredApprovals, approval)
	}

	if !onlyCheckPrioritized {
		for _, approval := range _approvals {
			if _, ok := prioritizedByID[approval.ApprovalId]; ok {
				continue
			}
			if types.CollectionApprovalIsAutoScannable(approval.ApprovalCriteria) {
				filteredApprovals = append(filteredApprovals, approval)
			}
		}
	}

	return filteredApprovals, nil
}
