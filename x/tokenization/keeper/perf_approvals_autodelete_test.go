package keeper

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Reference Implementations (for Differential Parity Verification)
// =============================================================================

func refFilterApprovalsWithPrioritizedHandling(
	_approvals []*types.CollectionApproval,
	transfer *types.Transfer,
	approvalLevel string,
	approverAddress string,
) ([]*types.CollectionApproval, error) {
	prioritizedApprovals := transfer.PrioritizedApprovals
	onlyCheckPrioritized := onlyCheckPrioritizedApprovals(transfer, approvalLevel)

	approvals := []*types.CollectionApproval{}
	prioritizedTransfers := []*types.CollectionApproval{}
	for _, approval := range _approvals {
		prioritized := false
		for _, prioritizedApproval := range prioritizedApprovals {
			if prioritizedApproval == nil {
				continue
			}
			if approval.ApprovalId == prioritizedApproval.ApprovalId && prioritizedApproval.ApprovalLevel == approvalLevel && approverAddress == prioritizedApproval.ApproverAddress {
				prioritized = true
				break
			}
		}
		if prioritized {
			prioritizedTransfers = append(prioritizedTransfers, approval)
		} else {
			approvals = append(approvals, approval)
		}
	}

	if onlyCheckPrioritized {
		approvals = prioritizedTransfers
	} else {
		approvals = append(prioritizedTransfers, approvals...)
	}

	filteredApprovals := []*types.CollectionApproval{}
	for _, approval := range approvals {
		prioritizedAndVersionCorrect := false
		for _, prioritizedApproval := range prioritizedApprovals {
			if prioritizedApproval == nil {
				continue
			}
			if approval.ApprovalId == prioritizedApproval.ApprovalId && prioritizedApproval.ApprovalLevel == approvalLevel && approverAddress == prioritizedApproval.ApproverAddress {
				if prioritizedApproval.Version.IsNil() {
					return nil, sdkerrors.Wrapf(types.ErrUintUnititialized, "version is uninitialized")
				}
				if !prioritizedApproval.Version.Equal(approval.Version) {
					return nil, sdkerrors.Wrapf(types.ErrMismatchedVersions, "versions are mismatched for a prioritized approval %s %s %s", prioritizedApproval.ApprovalId, prioritizedApproval.ApproverAddress, prioritizedApproval.ApprovalLevel)
				}
				prioritizedAndVersionCorrect = true
				break
			}
		}

		if types.CollectionApprovalIsAutoScannable(approval.ApprovalCriteria) {
			filteredApprovals = append(filteredApprovals, approval)
			continue
		}
		if approval.ApprovalCriteria.MustPrioritize && !prioritizedAndVersionCorrect {
			continue
		}
		if prioritizedAndVersionCorrect {
			filteredApprovals = append(filteredApprovals, approval)
		}
	}

	return filteredApprovals, nil
}

func refAddPartialSuccessErrors(
	errorsWithIdx []ErrorWithIdx,
	approvalsUsed []ApprovalsUsed,
	approvals []*types.CollectionApproval,
) []ErrorWithIdx {
	out := make([]ErrorWithIdx, len(errorsWithIdx))
	for i, e := range errorsWithIdx {
		msgs := make([]string, len(e.ErrorMsgs))
		copy(msgs, e.ErrorMsgs)
		out[i] = ErrorWithIdx{Idx: e.Idx, ErrorMsgs: msgs}
	}
	for _, approvalUsed := range approvalsUsed {
		matchingIdx := -1
		for i, approval := range approvals {
			if approvalUsed.ApprovalId == approval.ApprovalId {
				matchingIdx = i
				break
			}
		}
		if matchingIdx == -1 {
			continue
		}
		matchingErrorElementIdx := -1
		for i, errorWithIdx := range out {
			if errorWithIdx.Idx == matchingIdx {
				matchingErrorElementIdx = i
				break
			}
		}
		if matchingErrorElementIdx == -1 {
			out = append(out, ErrorWithIdx{ErrorMsgs: []string{}, Idx: matchingIdx})
			matchingErrorElementIdx = len(out) - 1
		}
		if len(out[matchingErrorElementIdx].ErrorMsgs) == 0 {
			out[matchingErrorElementIdx].ErrorMsgs = append(out[matchingErrorElementIdx].ErrorMsgs, "approval had partial success but not full success for all balances")
		}
	}
	return out
}

func refBuildPotentialErrorsString(
	potentialErrors []string,
	approvalIdxsChecked []int,
	errorsWithIdx []ErrorWithIdx,
	approvals []*types.CollectionApproval,
	unfilteredApprovals []*types.CollectionApproval,
) string {
	if len(potentialErrors) > 0 {
		prioritizedErrorsWithIdx := []string{}
		for _, errorWithIdx := range errorsWithIdx {
			hasPrioritizedError := false
			for _, potentialError := range potentialErrors {
				for _, errorMsg := range errorWithIdx.ErrorMsgs {
					if errorMsg == potentialError {
						hasPrioritizedError = true
						break
					}
				}
				if hasPrioritizedError {
					break
				}
			}
			if hasPrioritizedError {
				approvalId := getApprovalIdByIndex(approvals, errorWithIdx.Idx)
				for _, errorMsg := range errorWithIdx.ErrorMsgs {
					for _, potentialError := range potentialErrors {
						if errorMsg == potentialError {
							prioritizedErrorsWithIdx = append(prioritizedErrorsWithIdx, fmt.Sprintf("idx %d (%s): %s", errorWithIdx.Idx, approvalId, errorMsg))
							break
						}
					}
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
		allErrorsWithIdx := []string{}
		for _, errorWithIdx := range errorsWithIdx {
			for _, checkedIdx := range approvalIdxsChecked {
				if errorWithIdx.Idx == checkedIdx {
					approvalId := getApprovalIdByIndex(approvals, errorWithIdx.Idx)
					for _, errorMsg := range errorWithIdx.ErrorMsgs {
						allErrorsWithIdx = append(allErrorsWithIdx, fmt.Sprintf("idx %d (%s): %s", errorWithIdx.Idx, approvalId, errorMsg))
					}
					break
				}
			}
		}
		if len(allErrorsWithIdx) > 0 {
			potentialErrorsStr += ": " + strings.Join(allErrorsWithIdx, ", ")
		}
	}

	return potentialErrorsStr
}

// =============================================================================
// Benchmarks
// =============================================================================

func BenchmarkFilterApprovalsWithPrioritizedHandling(b *testing.B) {
	fullRanges := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	for _, n := range []int{64, 256, 512} {
		approvals := make([]*types.CollectionApproval, n)
		prioritized := make([]*types.ApprovalIdentifierDetails, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("approval-%04d", i)
			approvals[i] = &types.CollectionApproval{
				ApprovalId:       id,
				Version:          sdkmath.NewUint(1),
				TokenIds:         fullRanges,
				OwnershipTimes:   fullRanges,
				TransferTimes:    fullRanges,
				ApprovalCriteria: &types.ApprovalCriteria{MustPrioritize: i%2 == 0},
			}
			// Reverse order so linear scans hit near the tail on average
			pid := fmt.Sprintf("approval-%04d", n-1-i)
			prioritized[i] = &types.ApprovalIdentifierDetails{
				ApprovalId:      pid,
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(1),
			}
		}
		transfer := &types.Transfer{PrioritizedApprovals: prioritized}

		b.Run(fmt.Sprintf("A%d_P%d", n, n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				res, err := FilterApprovalsWithPrioritizedHandling(approvals, transfer, "collection", "")
				if err != nil || len(res) != n {
					b.Fatalf("unexpected err=%v len=%d", err, len(res))
				}
			}
		})
	}
}

func BenchmarkApprovalErrorHelpers(b *testing.B) {
	for _, n := range []int{64, 256, 512} {
		approvals := make([]*types.CollectionApproval, n)
		approvalsUsed := make([]ApprovalsUsed, n/2)
		errorsWithIdx := make([]ErrorWithIdx, n)
		potentialErrors := make([]string, n)
		checkedIdxs := make([]int, n)
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("approval-long-id-%04d", i)
			approvals[i] = &types.CollectionApproval{ApprovalId: id}
			msg := fmt.Sprintf("error-reason-%04d", i)
			errorsWithIdx[i] = ErrorWithIdx{Idx: i, ErrorMsgs: []string{msg, "secondary-" + msg}}
			potentialErrors[i] = msg
			checkedIdxs[i] = i
			if i < n/2 {
				approvalsUsed[i] = ApprovalsUsed{ApprovalId: fmt.Sprintf("approval-long-id-%04d", n-1-i)}
			}
		}

		b.Run(fmt.Sprintf("BuildPotentialErrors_Prioritized_%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s := buildPotentialErrorsString(potentialErrors, checkedIdxs, errorsWithIdx, approvals, approvals)
				if len(s) == 0 {
					b.Fatal("empty")
				}
			}
		})

		b.Run(fmt.Sprintf("BuildPotentialErrors_AutoScan_%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				s := buildPotentialErrorsString(nil, checkedIdxs, errorsWithIdx, approvals, approvals)
				if len(s) == 0 {
					b.Fatal("empty")
				}
			}
		})

		b.Run(fmt.Sprintf("AddPartialSuccessErrors_%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				// Pass fresh copy of half-populated errorsWithIdx
				in := make([]ErrorWithIdx, n/2)
				copy(in, errorsWithIdx[:n/2])
				res := addPartialSuccessErrors(in, approvalsUsed, approvals)
				if len(res) == 0 {
					b.Fatal("empty")
				}
			}
		})
	}
}

func BenchmarkHandleAutoDeletions_InMemory(b *testing.B) {
	var k Keeper
	ctx := sdk.Context{}

	for _, cfg := range []struct {
		name         string
		numApprovals int
		numUsed      int
		deleteEvery  int
	}{
		{"A256_K64_NoDelete", 256, 64, 0},
		{"A256_K64_DeleteHalf", 256, 64, 2},
		{"A512_K128_NoDelete", 512, 128, 0},
		{"A512_K128_DeleteHalf", 512, 128, 2},
	} {
		b.Run(cfg.name, func(b *testing.B) {
			baseOut := make([]*types.UserOutgoingApproval, cfg.numApprovals)
			baseIn := make([]*types.UserIncomingApproval, cfg.numApprovals)
			for i := 0; i < cfg.numApprovals; i++ {
				del := cfg.deleteEvery > 0 && i%cfg.deleteEvery == 0
				baseOut[i] = &types.UserOutgoingApproval{
					ApprovalId: fmt.Sprintf("out-%04d", i),
					ApprovalCriteria: &types.OutgoingApprovalCriteria{
						AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: del},
					},
				}
				baseIn[i] = &types.UserIncomingApproval{
					ApprovalId: fmt.Sprintf("in-%04d", i),
					ApprovalCriteria: &types.IncomingApprovalCriteria{
						AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: del},
					},
				}
			}
			used := make([]ApprovalsUsed, 0, cfg.numUsed*2)
			for i := 0; i < cfg.numUsed; i++ {
				used = append(used,
					ApprovalsUsed{ApprovalId: fmt.Sprintf("out-%04d", i), ApprovalLevel: "outgoing"},
					ApprovalsUsed{ApprovalId: fmt.Sprintf("in-%04d", i), ApprovalLevel: "incoming"},
				)
			}
			col := &types.TokenCollection{CollectionId: sdkmath.NewUint(1)}

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				fromBal := &types.UserBalanceStore{OutgoingApprovals: append([]*types.UserOutgoingApproval(nil), baseOut...)}
				toBal := &types.UserBalanceStore{IncomingApprovals: append([]*types.UserIncomingApproval(nil), baseIn...)}
				_, _, err := k.HandleAutoDeletions(ctx, col, fromBal, toBal, used)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// =============================================================================
// Differential Parity Tests (500+ Randomized + Adversarial Cases)
// =============================================================================

func TestFilterApprovalsWithPrioritizedHandling_Parity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	levels := []string{"collection", "outgoing", "incoming"}
	addrs := []string{"", "bb1alice", "bb1bob"}

	// Explicit duplicate PrioritizedApprovals precedence cases:
	// First matching entry determines version validation (nil/mismatch/match).
	t.Run("duplicate_prioritized_first_match_wins", func(t *testing.T) {
		approvals := []*types.CollectionApproval{
			{ApprovalId: "dup", Version: sdkmath.NewUint(2), ApprovalCriteria: &types.ApprovalCriteria{MustPrioritize: true}},
			{ApprovalId: "auto", Version: sdkmath.NewUint(1)},
		}

		// Case 1: first duplicate has mismatched version, second has matching version -> must error!
		tr1 := &types.Transfer{
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				nil,
				{ApprovalId: "dup", ApprovalLevel: "outgoing", ApproverAddress: "bb1alice", Version: sdkmath.NewUint(99)}, // wrong level
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(1)},        // first match: mismatch!
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(2)},        // second match: valid
			},
		}
		want1, wantErr1 := refFilterApprovalsWithPrioritizedHandling(approvals, tr1, "collection", "")
		got1, gotErr1 := FilterApprovalsWithPrioritizedHandling(approvals, tr1, "collection", "")
		require.Equal(t, wantErr1.Error(), gotErr1.Error())
		require.Equal(t, want1, got1)

		// Case 2: first duplicate has matching version, second has nil version -> must succeed!
		tr2 := &types.Transfer{
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(2)},
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.Uint{}},
			},
		}
		want2, wantErr2 := refFilterApprovalsWithPrioritizedHandling(approvals, tr2, "collection", "")
		got2, gotErr2 := FilterApprovalsWithPrioritizedHandling(approvals, tr2, "collection", "")
		require.NoError(t, wantErr2)
		require.NoError(t, gotErr2)
		require.Equal(t, want2, got2)

		// Case 3: first duplicate has nil version -> must return ErrUintUnititialized!
		tr3 := &types.Transfer{
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.Uint{}},
				{ApprovalId: "dup", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(2)},
			},
		}
		want3, wantErr3 := refFilterApprovalsWithPrioritizedHandling(approvals, tr3, "collection", "")
		got3, gotErr3 := FilterApprovalsWithPrioritizedHandling(approvals, tr3, "collection", "")
		require.Equal(t, wantErr3.Error(), gotErr3.Error())
		require.Equal(t, want3, got3)
	})

	// 500 randomized cases
	for trial := 0; trial < 500; trial++ {
		level := levels[rng.Intn(len(levels))]
		approver := addrs[rng.Intn(len(addrs))]
		na := rng.Intn(25)
		np := rng.Intn(25)

		approvals := make([]*types.CollectionApproval, na)
		for i := 0; i < na; i++ {
			var criteria *types.ApprovalCriteria
			switch rng.Intn(4) {
			case 0:
				criteria = nil
			case 1:
				criteria = &types.ApprovalCriteria{MustPrioritize: false}
			case 2:
				criteria = &types.ApprovalCriteria{MustPrioritize: true}
			case 3:
				criteria = &types.ApprovalCriteria{
					MustPrioritize: false,
					CoinTransfers:  []*types.CoinTransfer{{To: "bb1bob"}},
				}
			}
			approvals[i] = &types.CollectionApproval{
				ApprovalId:       fmt.Sprintf("id-%d", rng.Intn(12)),
				Version:          sdkmath.NewUint(uint64(rng.Intn(3))),
				ApprovalCriteria: criteria,
			}
		}

		prioritized := make([]*types.ApprovalIdentifierDetails, np)
		for i := 0; i < np; i++ {
			if rng.Intn(10) == 0 {
				prioritized[i] = nil
				continue
			}
			ver := sdkmath.NewUint(uint64(rng.Intn(3)))
			if rng.Intn(15) == 0 {
				ver = sdkmath.Uint{} // nil Uint
			}
			prioritized[i] = &types.ApprovalIdentifierDetails{
				ApprovalId:      fmt.Sprintf("id-%d", rng.Intn(12)),
				ApprovalLevel:   levels[rng.Intn(len(levels))],
				ApproverAddress: addrs[rng.Intn(len(addrs))],
				Version:         ver,
			}
		}

		transfer := &types.Transfer{
			PrioritizedApprovals:                    prioritized,
			OnlyCheckPrioritizedCollectionApprovals: rng.Intn(2) == 0,
			OnlyCheckPrioritizedOutgoingApprovals:   rng.Intn(2) == 0,
			OnlyCheckPrioritizedIncomingApprovals:   rng.Intn(2) == 0,
		}

		want, wantErr := refFilterApprovalsWithPrioritizedHandling(approvals, transfer, level, approver)
		got, gotErr := FilterApprovalsWithPrioritizedHandling(approvals, transfer, level, approver)
		if wantErr != nil {
			require.Error(t, gotErr, "trial %d", trial)
			require.Equal(t, wantErr.Error(), gotErr.Error(), "trial %d", trial)
			require.Nil(t, got, "trial %d", trial)
		} else {
			require.NoError(t, gotErr, "trial %d", trial)
			require.Equal(t, want, got, "trial %d", trial)
		}
	}
}

func TestApprovalErrorHelpers_Parity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261230))
	msgPool := []string{
		"transfer time not in range",
		"addresses do not match",
		"approval has no token ids",
		"coin transfer error",
		"no balances to check",
		"merkle challenge error",
	}

	for trial := 0; trial < 500; trial++ {
		na := rng.Intn(20)
		approvals := make([]*types.CollectionApproval, na)
		for i := 0; i < na; i++ {
			id := fmt.Sprintf("appr-%d", rng.Intn(10))
			if i%3 == 0 {
				id = fmt.Sprintf("very-long-approval-id-%d", rng.Intn(10))
			}
			approvals[i] = &types.CollectionApproval{ApprovalId: id}
		}

		unfiltered := append([]*types.CollectionApproval(nil), approvals...)
		if rng.Intn(2) == 0 {
			unfiltered = append(unfiltered, &types.CollectionApproval{ApprovalId: "filtered-out-extra"})
		}

		// Build errorsWithIdx with possible duplicate msgs and arbitrary idx order
		ne := rng.Intn(15)
		errorsWithIdx := make([]ErrorWithIdx, ne)
		for i := 0; i < ne; i++ {
			nm := rng.Intn(5)
			msgs := make([]string, nm)
			for j := 0; j < nm; j++ {
				msgs[j] = msgPool[rng.Intn(len(msgPool))]
			}
			errorsWithIdx[i] = ErrorWithIdx{
				Idx:       rng.Intn(na + 2),
				ErrorMsgs: msgs,
			}
		}

		// ApprovalsUsed with possible duplicates and missing IDs
		nu := rng.Intn(10)
		used := make([]ApprovalsUsed, nu)
		for i := 0; i < nu; i++ {
			if na > 0 && rng.Intn(3) != 0 {
				used[i] = ApprovalsUsed{ApprovalId: approvals[rng.Intn(na)].ApprovalId}
			} else {
				used[i] = ApprovalsUsed{ApprovalId: "missing-id"}
			}
		}

		// Test addPartialSuccessErrors parity
		inCopy := make([]ErrorWithIdx, len(errorsWithIdx))
		for i, e := range errorsWithIdx {
			msgs := make([]string, len(e.ErrorMsgs))
			copy(msgs, e.ErrorMsgs)
			inCopy[i] = ErrorWithIdx{Idx: e.Idx, ErrorMsgs: msgs}
		}
		wantPartial := refAddPartialSuccessErrors(errorsWithIdx, used, approvals)
		gotPartial := addPartialSuccessErrors(inCopy, used, approvals)
		require.Equal(t, wantPartial, gotPartial, "trial %d addPartialSuccessErrors", trial)

		// Build potentialErrors and approvalIdxsChecked (with duplicates!)
		var potentialErrors []string
		if rng.Intn(2) == 0 {
			np := rng.Intn(8)
			potentialErrors = make([]string, np)
			for i := 0; i < np; i++ {
				potentialErrors[i] = msgPool[rng.Intn(len(msgPool))]
			}
		}
		nc := rng.Intn(10)
		checkedIdxs := make([]int, nc)
		for i := 0; i < nc; i++ {
			checkedIdxs[i] = rng.Intn(na + 2)
		}

		wantStr := refBuildPotentialErrorsString(potentialErrors, checkedIdxs, wantPartial, approvals, unfiltered)
		gotStr := buildPotentialErrorsString(potentialErrors, checkedIdxs, gotPartial, approvals, unfiltered)
		require.Equal(t, wantStr, gotStr, "trial %d buildPotentialErrorsString", trial)
	}
}
