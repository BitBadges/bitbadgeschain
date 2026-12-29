package keeper

import (
	"fmt"
	"strconv"
	"strings"

	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// ErrorWithIdx tracks error messages by approval index
type ErrorWithIdx struct {
	ErrorMsgs []string
	Idx       int
}

// addPartialSuccessErrors adds error messages for approvals that had partial success
// (i.e., approvals that were used but didn't fully satisfy all balance requirements)
func addPartialSuccessErrors(
	errorsWithIdx []ErrorWithIdx,
	approvalsUsed []ApprovalsUsed,
	approvals []*types.CollectionApproval,
) []ErrorWithIdx {
	if len(approvalsUsed) == 0 || len(approvals) == 0 {
		return errorsWithIdx
	}

	// Preserve exact first-match index for duplicate ApprovalIds / Idx entries.
	approvalFirstIdx := make(map[string]int, len(approvals))
	for i, approval := range approvals {
		if _, exists := approvalFirstIdx[approval.ApprovalId]; !exists {
			approvalFirstIdx[approval.ApprovalId] = i
		}
	}

	errorPosByIdx := make(map[int]int, len(errorsWithIdx))
	for i, errorWithIdx := range errorsWithIdx {
		if _, exists := errorPosByIdx[errorWithIdx.Idx]; !exists {
			errorPosByIdx[errorWithIdx.Idx] = i
		}
	}

	for _, approvalUsed := range approvalsUsed {
		matchingIdx, found := approvalFirstIdx[approvalUsed.ApprovalId]
		if !found {
			continue
		}

		matchingErrorElementIdx, hasErr := errorPosByIdx[matchingIdx]
		if !hasErr {
			matchingErrorElementIdx = len(errorsWithIdx)
			errorPosByIdx[matchingIdx] = matchingErrorElementIdx
			errorsWithIdx = append(errorsWithIdx, ErrorWithIdx{ErrorMsgs: []string{}, Idx: matchingIdx})
		}

		if len(errorsWithIdx[matchingErrorElementIdx].ErrorMsgs) == 0 {
			errorsWithIdx[matchingErrorElementIdx].ErrorMsgs = append(errorsWithIdx[matchingErrorElementIdx].ErrorMsgs, "approval had partial success but not full success for all balances")
		}
	}

	return errorsWithIdx
}

// formatApprovalId formats an approval ID to show first 10 characters with ellipsis if longer
func formatApprovalId(approvalId string) string {
	if len(approvalId) <= 10 {
		return approvalId
	}
	return approvalId[:10] + "..."
}

// getApprovalIdByIndex safely gets the approval ID for a given index, or returns "unknown"
func getApprovalIdByIndex(approvals []*types.CollectionApproval, idx int) string {
	if idx < 0 || idx >= len(approvals) || approvals[idx] == nil {
		return "unknown"
	}
	return formatApprovalId(approvals[idx].ApprovalId)
}

// buildPotentialErrorsString builds the potential errors string based on whether there are prioritized errors
// or auto-scan errors. unfilteredApprovals is the full list before priority/auto-scan filtering.
func buildPotentialErrorsString(
	potentialErrors []string,
	approvalIdxsChecked []int,
	errorsWithIdx []ErrorWithIdx,
	approvals []*types.CollectionApproval,
	unfilteredApprovals []*types.CollectionApproval,
) string {
	if len(potentialErrors) > 0 {
		// Build error string with index prefixes for prioritized approvals.
		// Using a set preserves exact emission order and per-errorMsg multiplicity
		// while deduplicating membership checks against potentialErrors in O(1).
		potentialErrorSet := make(map[string]struct{}, len(potentialErrors))
		for _, potentialError := range potentialErrors {
			potentialErrorSet[potentialError] = struct{}{}
		}

		prioritizedErrorsWithIdx := make([]string, 0, len(potentialErrors))
		for _, errorWithIdx := range errorsWithIdx {
			var approvalId string
			hasApprovalId := false
			for _, errorMsg := range errorWithIdx.ErrorMsgs {
				if _, ok := potentialErrorSet[errorMsg]; ok {
					if !hasApprovalId {
						approvalId = getApprovalIdByIndex(approvals, errorWithIdx.Idx)
						hasApprovalId = true
					}
					prioritizedErrorsWithIdx = append(prioritizedErrorsWithIdx, fmt.Sprintf("idx %d (%s): %s", errorWithIdx.Idx, approvalId, errorMsg))
				}
			}
		}
		return " - errors w/ prioritized approvals: " + strings.Join(prioritizedErrorsWithIdx, ", ")
	}

	approvalsWithPluralConditional := "approval"
	if len(approvalIdxsChecked) > 1 {
		approvalsWithPluralConditional = "approvals"
	}
	approvalIdxsCheckedStr := []string{}
	for _, idx := range approvalIdxsChecked {
		approvalIdxsCheckedStr = append(approvalIdxsCheckedStr, strconv.Itoa(idx))
	}
	potentialErrorsStr := " - auto-scan failed (checked " + strconv.Itoa(len(approvalIdxsChecked)) + " potentially matching " + approvalsWithPluralConditional
	if len(approvalIdxsChecked) > 0 {
		potentialErrorsStr += ", idxs: " + strings.Join(approvalIdxsCheckedStr, ", ")
	}
	potentialErrorsStr += ")"

	if len(approvalIdxsChecked) == 0 && len(unfilteredApprovals) > 0 {
		// Distinguish approvals that were dropped by the priority filter (genuinely "require
		// prioritization") from those that survived the filter but failed address/time checks.
		// The old code lumped both under "require prioritization", which was misleading when
		// e.g. a Transfer set OnlyCheckPrioritized*Approvals=true and filtered out an otherwise-
		// matching auto-scannable approval.
		postFilterIds := make(map[string]struct{}, len(approvals))
		for _, a := range approvals {
			if a != nil {
				postFilterIds[a.ApprovalId] = struct{}{}
			}
		}
		filteredOut := []string{}
		survivedButFailed := []string{}
		for _, a := range unfilteredApprovals {
			if a == nil {
				continue
			}
			if _, kept := postFilterIds[a.ApprovalId]; kept {
				survivedButFailed = append(survivedButFailed, fmt.Sprintf("%q", a.ApprovalId))
			} else {
				filteredOut = append(filteredOut, fmt.Sprintf("%q", a.ApprovalId))
			}
		}
		if len(filteredOut) > 0 {
			potentialErrorsStr += fmt.Sprintf(". Approvals dropped by prioritization filter (set OnlyCheckPrioritized*Approvals or missing from PrioritizedApprovals): [%s]", strings.Join(filteredOut, ", "))
		}
		if len(survivedButFailed) > 0 {
			potentialErrorsStr += fmt.Sprintf(". Approvals checked but failed address/time match: [%s]", strings.Join(survivedButFailed, ", "))
		}
	}

	// Try to be smart about error logs. If we only checked one approval via auto-scan, we can just log the errors for that approval
	if len(approvalIdxsChecked) == 1 {
		idxChecked := approvalIdxsChecked[0]
		approvalId := getApprovalIdByIndex(approvals, idxChecked)
		errorsForIdx := []string{}
		for _, errorWithIdx := range errorsWithIdx {
			if errorWithIdx.Idx == idxChecked {
				errorsForIdx = errorWithIdx.ErrorMsgs
				break
			}
		}

		potentialErrorsStr = fmt.Sprintf(": errors for only matching approval idx %d (%s): %s", idxChecked, approvalId, strings.Join(errorsForIdx, ", "))
	} else if len(approvalIdxsChecked) > 1 {
		// Multiple approvals checked - prefix each error with its index and approval ID
		checkedIdxSet := make(map[int]struct{}, len(approvalIdxsChecked))
		for _, checkedIdx := range approvalIdxsChecked {
			checkedIdxSet[checkedIdx] = struct{}{}
		}

		allErrorsWithIdx := make([]string, 0, len(errorsWithIdx))
		for _, errorWithIdx := range errorsWithIdx {
			if _, ok := checkedIdxSet[errorWithIdx.Idx]; ok {
				approvalId := getApprovalIdByIndex(approvals, errorWithIdx.Idx)
				for _, errorMsg := range errorWithIdx.ErrorMsgs {
					allErrorsWithIdx = append(allErrorsWithIdx, fmt.Sprintf("idx %d (%s): %s", errorWithIdx.Idx, approvalId, errorMsg))
				}
			}
		}
		if len(allErrorsWithIdx) > 0 {
			potentialErrorsStr += ": " + strings.Join(allErrorsWithIdx, ", ")
		}
	}

	return potentialErrorsStr
}

// buildTransferString builds a descriptive string for the transfer attempt
func buildTransferString(
	remainingBalances []*types.Balance,
	fromAddress string,
	toAddress string,
	initiatedBy string,
) string {
	return fmt.Sprintf("attempting to transfer ID %s from %s to %s initiated by %s",
		remainingBalances[0].TokenIds[0].Start.String(), fromAddress, toAddress, initiatedBy)
}

// buildApprovalFailureError builds the final error message for failed approval checks
func buildApprovalFailureError(
	ctx sdk.Context,
	approvalLevel string,
	transferStr string,
	potentialErrorsStr string,
) error {
	detErrMsg := fmt.Sprintf("%s approvals not satisfied: %s%s", approvalLevel, transferStr, potentialErrorsStr)
	return customhookstypes.WrapErrSimple(&ctx, ErrInadequateApprovals, detErrMsg)
}
