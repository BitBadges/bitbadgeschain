package keeper

import (
	"encoding/json"
	"fmt"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// The UserApprovalsToCheck struct is used to keep track of which incoming / outgoing approvals for which addresses we need to check.
type UserApprovalsToCheck struct {
	Address              string
	Balances             []*types.Balance
	Outgoing             bool
	UserApprovalSettings *types.UserApprovalSettings
}

var (
	getBalancesForIdsFn = types.GetBalancesForIds
	deleteAllVotesFn    = func(
		k Keeper,
		ctx sdk.Context,
		collectionId sdkmath.Uint,
		approverAddress string,
		approvalLevel string,
		approvalId string,
		proposalId string,
		transferDigest string,
		voters []*types.Voter,
	) error {
		if transferDigest != "" {
			return k.DeleteAllVotesForProposalWithDigest(ctx, collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, voters)
		}
		return k.DeleteAllVotesForProposal(ctx, collectionId, approverAddress, approvalLevel, approvalId, proposalId, voters)
	}
)

// All in one approval deduction function. We also return the user approvals to check (only used when collection approvals)
func (k Keeper) DeductAndGetUserApprovals(
	ctx sdk.Context,
	collection *types.TokenCollection,
	originalTransferBalances []*types.Balance,
	transfer *types.Transfer,
	_approvals []*types.CollectionApproval,
	transferMetadata TransferMetadata,
	eventTracking *EventTracking,
	approvalLevel string,
	userApprovalSettings *types.UserApprovalSettings,
) ([]*UserApprovalsToCheck, error) {
	fromAddress := transferMetadata.From
	toAddress := transferMetadata.To
	initiatedBy := transferMetadata.InitiatedBy
	// Use the approvalLevel parameter passed in (not from transferMetadata)
	approverAddress := transferMetadata.ApproverAddress

	originalTransferBalances = types.DeepCopyBalances(originalTransferBalances)
	remainingBalances := types.FilterZeroBalances(types.DeepCopyBalances(transfer.Balances)) // Keep a running tally of all the tokens we still have to handle
	if len(remainingBalances) == 0 {
		return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(types.ErrInvalidTransfers, "transfer balances cannot be empty")
	}
	approvals, err := FilterApprovalsWithPrioritizedHandling(_approvals, transfer, approvalLevel, approverAddress)
	if err != nil {
		return []*UserApprovalsToCheck{}, err
	}

	// Lazily compute and cache the canonical transfer digest at most once per
	// (fromAddress, toAddress, originalTransferBalances) leg across all approvals,
	// VotingChallenges, ETHSignatureChallenges, and resetAfterExecution.
	var (
		cachedTransferDigest string
		hasTransferDigest    bool
	)
	getTransferDigest := func(evalCtx sdk.Context) (string, error) {
		if hasTransferDigest {
			return cachedTransferDigest, nil
		}
		digest, digestErr := types.ComputeTransferDigestWithCtx(evalCtx, fromAddress, toAddress, originalTransferBalances)
		if digestErr != nil {
			return "", digestErr
		}
		cachedTransferDigest = digest
		hasTransferDigest = true
		return cachedTransferDigest, nil
	}

	potentialErrors := []string{}
	errorsWithIdx := []ErrorWithIdx{}

	addToPotentialErrors := func(errorMsg string, idx int) {
		exists := false
		for i := range errorsWithIdx {
			if errorsWithIdx[i].Idx == idx {
				errorsWithIdx[i].ErrorMsgs = append(errorsWithIdx[i].ErrorMsgs, errorMsg)
				exists = true
				break
			}
		}
		if !exists {
			errorsWithIdx = append(errorsWithIdx, ErrorWithIdx{ErrorMsgs: []string{errorMsg}, Idx: idx})
		}
	}

	// Helper function to add potential errors for prioritized approvals
	addPotentialError := func(isExplicitlyPrioritized bool, idx int, errorMsg string) {
		addToPotentialErrors(errorMsg, idx)

		if isExplicitlyPrioritized {
			potentialErrors = append(potentialErrors, errorMsg)
		}
	}

	approvalIdxsChecked := []int{} // We keep track of the indexes of the approvals that we have checked

	// For each approved transfer, we check if the transfer is allowed
	// 1: If transfer meets all criteria, we deduct, get user approvals to check, and continue (if there are any remaining balances)
	// 2. If transfer does not meet all criteria, we continue and do not mark anything as handled
	// 3. At the end, if there are any unhandled transfers, we throw (not enough approvals = transfer disallowed)
	userApprovalsToCheck := []*UserApprovalsToCheck{}
	for idx, approval := range approvals {
		remainingBalances = types.FilterZeroBalances(remainingBalances)
		if len(remainingBalances) == 0 {
			break
		}

		var approvalUserSettings *types.UserApprovalSettings
		if approval.ApprovalCriteria != nil && approval.ApprovalCriteria.UserApprovalSettings != nil {
			approvalUserSettings = approval.ApprovalCriteria.UserApprovalSettings
		}

		isExplicitlyPrioritized := false
		for _, prioritizedApproval := range transfer.PrioritizedApprovals {
			if prioritizedApproval.ApprovalId == approval.ApprovalId && prioritizedApproval.ApprovalLevel == approvalLevel && prioritizedApproval.ApproverAddress == approverAddress {
				isExplicitlyPrioritized = true
				break
			}
		}

		// Initial checks: Make sure (from, to, initiatedBy) match the approval's collection list IDs
		doAddressesMatch := k.CheckIfAddressesMatchCollectionListIds(ctx, approval, fromAddress, toAddress, initiatedBy)
		if !doAddressesMatch {
			addPotentialError(isExplicitlyPrioritized, idx, fmt.Sprintf("addresses do not match (from, to, initiatedBy): %s, %s, %s", fromAddress, toAddress, initiatedBy))
			continue
		}

		// For collection-level approvals, check if special transfer flags are required
		// This prevents accidental allowances when toListIds is "All"
		// If approvalCriteria is nil, we assume allowBackedMinting and allowSpecialWrapping are false
		// Note: Wrapping and backing are bidirectional operations, so we check both from and to addresses
		if approvalLevel == "collection" {
			// Check if either from or to address is a backing path address (bidirectional: backing/unbacking)
			isBackingTransfer := k.IsBackingPathAddress(ctx, collection, fromAddress) || k.IsBackingPathAddress(ctx, collection, toAddress)
			// Check if either from or to address is a wrapping path address (bidirectional: wrapping/unwrapping)
			isWrappingTransfer := k.IsWrappingPathAddress(ctx, collection, fromAddress) || k.IsWrappingPathAddress(ctx, collection, toAddress)

			if isBackingTransfer {
				// If approvalCriteria is nil, AllowBackedMinting defaults to false
				if approval.ApprovalCriteria == nil || !approval.ApprovalCriteria.AllowBackedMinting {
					addPotentialError(isExplicitlyPrioritized, idx, "collection approval does not allow backed minting operations")
					continue
				}
			}

			if isWrappingTransfer {
				// If approvalCriteria is nil, AllowSpecialWrapping defaults to false
				if approval.ApprovalCriteria == nil || !approval.ApprovalCriteria.AllowSpecialWrapping {
					addPotentialError(isExplicitlyPrioritized, idx, "collection approval does not allow special wrapping operations")
					continue
				}
			}
		}

		// Check valid transfer times
		currTime := sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))
		currTimeFound, err := types.SearchUintRangesForUint(currTime, approval.TransferTimes)
		if !currTimeFound || err != nil {
			addPotentialError(isExplicitlyPrioritized, idx, "transfer time not in range")
			continue
		}

		if len(approval.TokenIds) == 0 {
			addPotentialError(isExplicitlyPrioritized, idx, "approval has no token ids")
			continue
		}

		// Only after we sanity check the addresses and times
		approvalIdxsChecked = append(approvalIdxsChecked, idx)

		transferStr := "attempting to transfer ID " + approval.TokenIds[0].Start.String()

		markApprovalAsUsed := func(approval *types.CollectionApproval) {
			*eventTracking.ApprovalsUsed = append(*eventTracking.ApprovalsUsed, ApprovalsUsed{
				ApprovalId:      approval.ApprovalId,
				ApprovalLevel:   approvalLevel,
				ApproverAddress: approverAddress,
				Version:         approval.Version.String(),
			})
		}

		addToUserApprovalsToCheck := func(address string, balances []*types.Balance, outgoing bool, settings *types.UserApprovalSettings) {
			userApprovalsToCheck = append(userApprovalsToCheck, &UserApprovalsToCheck{
				Address:              address,
				Balances:             balances,
				Outgoing:             outgoing,
				UserApprovalSettings: settings,
			})
		}

		// If there are no restrictions or criteria, it is a full match and we can deduct all the overlapping (tokenIds, ownershipTimes) from the remaining balances
		approvalCriteria := approval.ApprovalCriteria
		if approvalCriteria == nil {
			allBalancesForIdsAndTimes, err := types.GetBalancesForIds(ctx, approval.TokenIds, approval.OwnershipTimes, remainingBalances)
			if err != nil {
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: err fetching balances for transfer: %s", transferStr)
			}

			remainingBalances, err = types.SubtractBalances(ctx, allBalancesForIdsAndTimes, remainingBalances)
			if err != nil {
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: underflow error subtracting balances for transfer: %s", transferStr)
			}

			// If we do not override the approved outgoing / incoming transfers, we need to check the user approvals
			addToUserApprovalsToCheck(fromAddress, allBalancesForIdsAndTimes, true, nil)
			addToUserApprovalsToCheck(toAddress, allBalancesForIdsAndTimes, false, nil)
			markApprovalAsUsed(approval)
		} else {
			// Use AtomicContext for state management with rollback support.
			// This handles both EVM precompile contexts (using native snapshots) and
			// normal Cosmos contexts (using CacheContext) transparently.
			// See pkg/evmcompat for details on why ctx.CacheContext() cannot be used in EVM context.
			atomic := evmcompat.NewAtomicContext(ctx)
			cachedCtx := atomic.Ctx()
			writeCache := atomic.Commit
			coinTransfersStart := 0
			if eventTracking != nil && eventTracking.CoinTransfers != nil {
				coinTransfersStart = len(*eventTracking.CoinTransfers)
			}
			rollbackOnFailure := func() {
				atomic.Rollback()
				if eventTracking != nil && eventTracking.CoinTransfers != nil {
					*eventTracking.CoinTransfers = (*eventTracking.CoinTransfers)[:coinTransfersStart]
				}
			}

			// Run all applicable checkers dynamically (includes basic validation and approval criteria).
			// VotingChallenges are evaluated separately after predetermined-balance / allowAmountScaling
			// validation so payload-bound challenges receive the validated post-scaling digest.
			checkers := k.GetApprovalCriteriaCheckers(approval)
			checkerFailed := false
			for _, checker := range checkers {
				detErrMsg, err := checker.Check(cachedCtx, approval, collection, toAddress, fromAddress, initiatedBy, approvalLevel, approverAddress, transfer.MerkleProofs, transfer.EthSignatureProofs, transfer.Memo, isExplicitlyPrioritized)
				if err != nil {
					checkerName := checker.Name()
					if detErrMsg != "" {
						addPotentialError(isExplicitlyPrioritized, idx, fmt.Sprintf("%s: %s", checkerName, detErrMsg))
					} else {
						addPotentialError(isExplicitlyPrioritized, idx, fmt.Sprintf("%s: approval criteria check failed", checkerName))
					}
					checkerFailed = true
					break
				}
			}
			if checkerFailed {
				rollbackOnFailure()
				continue
			}

			// Get max balances allowed for this approvalCriteria element
			transferBalancesToCheck, err := getBalancesForIdsFn(cachedCtx, approval.TokenIds, approval.OwnershipTimes, remainingBalances)
			if err != nil {
				rollbackOnFailure()
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: err fetching balances for transfer: %s", transferStr)
			}

			transferBalancesToCheck = types.FilterZeroBalances(transferBalancesToCheck)
			if len(transferBalancesToCheck) == 0 {
				addPotentialError(isExplicitlyPrioritized, idx, "no balances to check")
				rollbackOnFailure()
				continue
			}

			// Predetermined balances cannot split across approvals.
			// Fixes existing bug + required for amount scaling correctness.
			hasPredeterminedBalances := approvalCriteria.PredeterminedBalances != nil &&
				!types.PredeterminedBalancesIsBasicallyNil(approvalCriteria.PredeterminedBalances)
			if hasPredeterminedBalances {
				if !types.AreBalancesEqual(cachedCtx, transferBalancesToCheck, originalTransferBalances, false) {
					addPotentialError(isExplicitlyPrioritized, idx,
						"predetermined balances require the full transfer to match this approval (no splitting)")
					rollbackOnFailure()
					continue
				}
			}

			// Pre-compute time window bounds, scaling multiplier, and prorate/scale coin transfers.
			var precalcOpts *types.PrecalculationOptions
			if transfer.PrecalculateBalancesFromApproval != nil {
				precalcOpts = transfer.PrecalculateBalancesFromApproval.PrecalculationOptions
			}

			scalingMultiplier := sdkmath.NewUint(1)
			var timeWindowTotalMs *big.Int
			var timeWindowRefMs *big.Int
			coinTransfersToExecute := approvalCriteria.CoinTransfers

			if approvalCriteria.PredeterminedBalances != nil &&
				!types.IsSequentialTransferBasicallyNil(approvalCriteria.PredeterminedBalances.IncrementedBalances) {
				inc := approvalCriteria.PredeterminedBalances.IncrementedBalances
				hasTWB := !types.IsTimeWindowBoundsBasicallyNil(inc.TimeWindowBounds)
				if hasTWB {
					if len(originalTransferBalances) == 0 {
						addPotentialError(isExplicitlyPrioritized, idx, "timeWindowBounds: empty transfer balances")
						rollbackOnFailure()
						continue
					}
					// Ensure every balance entry shares the same validated ownershipTimes window
					firstTimes := originalTransferBalances[0].OwnershipTimes
					timesConsistent := true
					for _, bal := range originalTransferBalances[1:] {
						if !types.AreBalancesEqual(cachedCtx,
							[]*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}, OwnershipTimes: firstTimes}},
							[]*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}, OwnershipTimes: bal.OwnershipTimes}},
							false,
						) {
							timesConsistent = false
							break
						}
					}
					if !timesConsistent {
						addPotentialError(isExplicitlyPrioritized, idx, "timeWindowBounds: all transfer balance entries must share identical ownershipTimes")
						rollbackOnFailure()
						continue
					}
					var twbErr error
					timeWindowTotalMs, twbErr = types.ValidateTimeWindowBounds(cachedCtx, inc.TimeWindowBounds, firstTimes)
					if twbErr != nil {
						addPotentialError(isExplicitlyPrioritized, idx, twbErr.Error())
						rollbackOnFailure()
						continue
					}
					if !inc.TimeWindowBounds.ReferenceDurationMs.IsNil() && !inc.TimeWindowBounds.ReferenceDurationMs.IsZero() {
						timeWindowRefMs = inc.TimeWindowBounds.ReferenceDurationMs.BigInt()
					}
				}

				if inc.AllowAmountScaling {
					var baseBalances []*types.Balance
					if hasTWB {
						baseBalances = types.DeepCopyBalances(inc.StartBalances)
						for _, b := range baseBalances {
							b.OwnershipTimes = types.DeepCopyUintRanges(originalTransferBalances[0].OwnershipTimes)
						}
					} else if !inc.DurationFromTimestamp.IsNil() && !inc.DurationFromTimestamp.IsZero() {
						effOpts := precalcOpts
						if inc.AllowOverrideTimestamp && (effOpts == nil || effOpts.OverrideTimestamp.IsNil() || effOpts.OverrideTimestamp.IsZero()) &&
							len(originalTransferBalances) > 0 && len(originalTransferBalances[0].OwnershipTimes) > 0 {
							effOpts = &types.PrecalculationOptions{
								OverrideTimestamp: originalTransferBalances[0].OwnershipTimes[0].Start,
							}
						}
						var incErr error
						baseBalances, incErr = types.IncrementBalances(cachedCtx, inc, sdkmath.ZeroUint(), effOpts, collection)
						if incErr != nil {
							addPotentialError(isExplicitlyPrioritized, idx, incErr.Error())
							rollbackOnFailure()
							continue
						}
					} else {
						baseBalances = inc.StartBalances
					}

					var scalingErr error
					scalingMultiplier, scalingErr = k.calculateConversionMultiplier(
						cachedCtx,
						originalTransferBalances,
						baseBalances,
					)
					if scalingErr != nil {
						addPotentialError(isExplicitlyPrioritized, idx, "amount scaling: transfer is not an evenly divisible multiple of the base balance")
						rollbackOnFailure()
						continue
					}

					// Enforce maxScalingMultiplier cap
					maxMul := inc.MaxScalingMultiplier
					if maxMul.IsNil() || maxMul.IsZero() {
						addPotentialError(isExplicitlyPrioritized, idx, "amount scaling: max scaling multiplier is not set")
						rollbackOnFailure()
						continue
					}

					if scalingMultiplier.GT(maxMul) {
						addPotentialError(isExplicitlyPrioritized, idx, "amount scaling: multiplier exceeds maximum allowed")
						rollbackOnFailure()
						continue
					}
				}
			}

			// Prorate and/or scale coin transfers if needed
			needsCoinTransform := scalingMultiplier.GT(sdkmath.NewUint(1))
			if !needsCoinTransform {
				for _, ct := range approvalCriteria.CoinTransfers {
					if ct != nil && ct.ProrationMode != types.TimeProrationMode_TIME_PRORATION_MODE_UNSPECIFIED {
						needsCoinTransform = true
						break
					}
				}
			}
			if needsCoinTransform && len(approvalCriteria.CoinTransfers) > 0 {
				var scaleErr error
				coinTransfersToExecute, scaleErr = prorateAndScaleCoinTransfers(
					approvalCriteria.CoinTransfers,
					scalingMultiplier,
					timeWindowTotalMs,
					timeWindowRefMs,
				)
				if scaleErr != nil {
					addPotentialError(isExplicitlyPrioritized, idx, scaleErr.Error())
					rollbackOnFailure()
					continue
				}
			}

			// Enforce optional maxCoinPayment slippage guard
			if precalcOpts != nil && len(precalcOpts.MaxCoinPayment) > 0 {
				if slipErr := checkMaxCoinPayment(coinTransfersToExecute, precalcOpts.MaxCoinPayment); slipErr != nil {
					addPotentialError(isExplicitlyPrioritized, idx, slipErr.Error())
					rollbackOnFailure()
					continue
				}
			}

			// Evaluate VotingChallenges after predetermined-balance / allowAmountScaling validation
			// using the cached canonical transfer digest getter.
			if len(approvalCriteria.VotingChallenges) > 0 {
				detErrMsg, err := k.CheckVotingChallenges(
					cachedCtx,
					approval,
					collection,
					toAddress,
					fromAddress,
					initiatedBy,
					approvalLevel,
					approverAddress,
					getTransferDigest,
				)
				if err != nil {
					if detErrMsg != "" {
						addPotentialError(isExplicitlyPrioritized, idx, fmt.Sprintf("VotingChallenges: %s", detErrMsg))
					} else {
						addPotentialError(isExplicitlyPrioritized, idx, "VotingChallenges: approval criteria check failed")
					}
					rollbackOnFailure()
					continue
				}
			}

			// Execute atomic RequiredTokenSurrenders on cachedCtx inside the same AtomicContext
			// as ExecuteCoinTransfers (any failure here or in coin transfers rolls back BOTH!).
			if approvalLevel == "collection" && len(approvalCriteria.RequiredTokenSurrenders) > 0 {
				detErrMsg, surrenderErr := k.executeRequiredTokenSurrenders(
					cachedCtx,
					collection,
					approval,
					originalTransferBalances,
					transferMetadata,
					scalingMultiplier,
					eventTracking,
				)
				if surrenderErr != nil {
					if detErrMsg != "" {
						addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						addPotentialError(isExplicitlyPrioritized, idx, surrenderErr.Error())
					}
					rollbackOnFailure()
					continue
				}
			}

			// Handle coin transfers on cached context (scaled / prorated if applicable)
			detErrMsg, err := k.ExecuteCoinTransfers(cachedCtx, coinTransfersToExecute, transferMetadata, eventTracking.CoinTransfers, collection, userApprovalSettings)
			if err != nil {
				if detErrMsg != "" {
					addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
				} else {
					addPotentialError(isExplicitlyPrioritized, idx, "coin transfer error")
				}
				rollbackOnFailure()
				continue
			}

			// Handle Merkle challenges on cached context
			detErrMsg, challengeNumIncrements, err := k.HandleMerkleChallenges(
				cachedCtx,
				collection.CollectionId,
				transfer,
				approval,
				transferMetadata,
				false,
			)
			if err != nil {
				if detErrMsg != "" {
					addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
				} else {
					addPotentialError(isExplicitlyPrioritized, idx, "merkle challenge error")
				}
				rollbackOnFailure()
				continue
			}

			// Handle ETH signature challenges on cached context
			detErrMsg, err = k.HandleETHSignatureChallenges(
				cachedCtx,
				collection.CollectionId,
				transfer,
				approval,
				transferMetadata,
				getTransferDigest,
			)
			if err != nil {
				if detErrMsg != "" {
					addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
				} else {
					addPotentialError(isExplicitlyPrioritized, idx, "eth signature challenge error")
				}
				rollbackOnFailure()
				continue
			}

			trackerTypes := []string{"overall", "to", "from", "initiatedBy"}
			// Initialize default values if ApprovalAmounts or MaxNumTransfers are nil
			var approvedAmounts []sdkmath.Uint
			if approvalCriteria.ApprovalAmounts != nil {
				approvedAmounts = []sdkmath.Uint{
					approvalCriteria.ApprovalAmounts.OverallApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount,
				}
			} else {
				approvedAmounts = []sdkmath.Uint{
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
				}
			}
			var maxNumTransfers []sdkmath.Uint
			if approvalCriteria.MaxNumTransfers != nil {
				maxNumTransfers = []sdkmath.Uint{
					approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers,
				}
			} else {
				maxNumTransfers = []sdkmath.Uint{
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
					sdkmath.NewUint(0),
				}
			}
			approvedAddresses := []string{"", toAddress, fromAddress, initiatedBy}

			// Get max balances allowed for this approvalCriteria element
			// Use original context for GetMaxPossible since it reads current approval tracker state
			// (which may have been modified by previous transfers in the same transaction)
			failed := false
			for i, trackerType := range trackerTypes {
				// Get max allowed by criteria
				detErrMsg, maxPossible, err := k.GetMaxPossible(
					cachedCtx,
					collection,
					approval,
					transfer,
					originalTransferBalances,
					approvedAmounts[i],
					challengeNumIncrements,
					transferMetadata,
					trackerType,
					approvedAddresses[i],
				)
				if err != nil {
					if detErrMsg != "" {
						addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						addPotentialError(isExplicitlyPrioritized, idx, "get max possible error")
					}
					failed = true
					break
				}

				// Get max allowed by remaining balances to check
				transferBalancesToCheck, err = types.GetOverlappingBalances(cachedCtx, maxPossible, transferBalancesToCheck)
				if err != nil {
					addPotentialError(isExplicitlyPrioritized, idx, "get overlapping balances error")
					failed = true
					break
				}
			}
			if failed {
				rollbackOnFailure()
				continue
			}

			transferBalancesToCheck = types.FilterZeroBalances(transferBalancesToCheck)
			if len(transferBalancesToCheck) == 0 {
				addPotentialError(isExplicitlyPrioritized, idx, "no balances found for approval")
				rollbackOnFailure()
				continue
			}

			// Re-verify predetermined balances cannot split after ApprovalAmounts truncation.
			if hasPredeterminedBalances && !types.AreBalancesEqual(cachedCtx, transferBalancesToCheck, originalTransferBalances, false) {
				addPotentialError(isExplicitlyPrioritized, idx,
					"predetermined balances require the full transfer to match this approval (no splitting)")
				rollbackOnFailure()
				continue
			}

			// Increment approvals and assert within threshold on cached context
			for i, trackerType := range trackerTypes {
				var precalculationOptions *types.PrecalculationOptions
				if transfer.PrecalculateBalancesFromApproval != nil {
					precalculationOptions = transfer.PrecalculateBalancesFromApproval.PrecalculationOptions
				}
				detErrMsg, err := k.IncrementApprovalsAndAssertWithinThreshold(cachedCtx, collection, approval, originalTransferBalances, approvedAmounts[i], maxNumTransfers[i], transferBalancesToCheck, challengeNumIncrements, transferMetadata, trackerType, approvedAddresses[i], precalculationOptions)
				if err != nil {
					if detErrMsg != "" {
						addPotentialError(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						addPotentialError(isExplicitlyPrioritized, idx, "increment approval and assert within threshold error")
					}
					failed = true
					break
				}
			}
			if failed {
				rollbackOnFailure()
				continue
			}

			// Validate that we can subtract balances before committing state changes
			// This is just a local calculation, no state change
			remainingBalances, err = types.SubtractBalances(cachedCtx, transferBalancesToCheck, remainingBalances)
			if err != nil {
				addPotentialError(isExplicitlyPrioritized, idx, "error subtracting balances")
				rollbackOnFailure()
				continue
			}

			// Handle voting challenge reset-after-execution on cachedCtx before committing
			// so all per-approval mutations (trackers, coin transfers, and vote resets)
			// commit or roll back atomically.
			if approvalCriteria != nil && len(approvalCriteria.VotingChallenges) > 0 {
				for _, challenge := range approvalCriteria.VotingChallenges {
					if challenge != nil && challenge.ResetAfterExecution {
						resetDigest := ""
						if challenge.BindTransferPayload {
							resetDigest, err = getTransferDigest(cachedCtx)
							if err != nil {
								rollbackOnFailure()
								return nil, sdkerrors.Wrapf(err, "failed to compute transfer digest for reset after execution on proposal %s", challenge.ProposalId)
							}
						}
						if err := deleteAllVotesFn(k, cachedCtx, collection.CollectionId, approverAddress, approvalLevel, approval.ApprovalId, challenge.ProposalId, resetDigest, challenge.Voters); err != nil {
							rollbackOnFailure()
							return nil, sdkerrors.Wrapf(err, "failed to reset votes after execution for proposal %s", challenge.ProposalId)
						}
					}
				}
			}

			// If we get here, all operations succeeded on the cached context
			// Write the cache back to the main context atomically
			writeCache()

			if !approvalCriteria.OverridesFromOutgoingApprovals {
				addToUserApprovalsToCheck(fromAddress, transferBalancesToCheck, true, approvalUserSettings)
			}

			if !approvalCriteria.OverridesToIncomingApprovals {
				addToUserApprovalsToCheck(toAddress, transferBalancesToCheck, false, approvalUserSettings)
			}

			markApprovalAsUsed(approval)
		}
	}

	// If we didn't find a successful approval, we throw
	if len(remainingBalances) > 0 {
		// If we used approvals and had partial success for some balances, we need to add an error for that
		errorsWithIdx = addPartialSuccessErrors(errorsWithIdx, *eventTracking.ApprovalsUsed, approvals)
		transferStr := buildTransferString(remainingBalances, fromAddress, toAddress, initiatedBy)
		potentialErrorsStr := buildPotentialErrorsString(potentialErrors, approvalIdxsChecked, errorsWithIdx, approvals, _approvals)
		return []*UserApprovalsToCheck{}, buildApprovalFailureError(ctx, approvalLevel, transferStr, potentialErrorsStr)
	}

	// Note: Different collection approvals in a greedy match may have different UserRoyalties
	// and UserApprovalSettings. This is fine — each UserApprovalsToCheck entry carries its own
	// settings for its balance slice, and user-level deduction runs independently per slice.

	return userApprovalsToCheck, nil
}

func isCustomChallengeOrderCalculation(predeterminedBalances *types.PredeterminedBalances, trackerType string) bool {
	if predeterminedBalances == nil || predeterminedBalances.OrderCalculationMethod == nil {
		return false
	}
	return (predeterminedBalances != nil && predeterminedBalances.OrderCalculationMethod.UseOverallNumTransfers && trackerType == "overall") ||
		(predeterminedBalances != nil && predeterminedBalances.OrderCalculationMethod.UsePerToAddressNumTransfers && trackerType == "to") ||
		(predeterminedBalances != nil && predeterminedBalances.OrderCalculationMethod.UsePerFromAddressNumTransfers && trackerType == "from") ||
		(predeterminedBalances != nil && predeterminedBalances.OrderCalculationMethod.UsePerInitiatedByAddressNumTransfers && trackerType == "initiatedBy")
}

func (k Keeper) ResetApprovalTrackerIfNeeded(ctx sdk.Context, approvalTracker *types.ApprovalTracker, resetTimeIntervals *types.ResetTimeIntervals, isNumTransfers bool) types.ApprovalTracker {
	now := sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))
	if resetTimeIntervals != nil && resetTimeIntervals.StartTime.GT(sdkmath.NewUint(0)) && resetTimeIntervals.IntervalLength.GT(sdkmath.NewUint(0)) {
		startTime := resetTimeIntervals.StartTime
		intervalLength := resetTimeIntervals.IntervalLength
		lastResetAt := approvalTracker.LastUpdatedAt

		// If the first reset time is in the future, we don't need to reset
		if startTime.GT(now) {
			return *approvalTracker
		}

		// 1. Calculate what interval we are in
		currInterval := now.Sub(startTime).Quo(intervalLength)
		currIntervalStart := startTime.Add(currInterval.Mul(intervalLength))

		if currIntervalStart.GT(lastResetAt) {
			if !isNumTransfers {
				approvalTracker.Amounts = []*types.Balance{}
			} else {
				approvalTracker.NumTransfers = sdkmath.NewUint(0)
			}
		}
	}

	// We can set the last updated no matter what
	// If it is N/A, it doesn't matter
	// If we need to update it, we update it
	approvalTracker.LastUpdatedAt = now

	return *approvalTracker
}

func (k Keeper) GetApprovalTrackerFromStoreAndResetIfNeeded(ctx sdk.Context, collectionId sdkmath.Uint, addressForApproval string, approvalId string, amountTrackerId string, level string, trackerType string, address string, resetTimeIntervals *types.ResetTimeIntervals, isNumTransfers bool) (types.ApprovalTracker, error) {
	approvalTracker, found := k.GetApprovalTrackerFromStore(ctx, collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)
	if !found {
		return types.ApprovalTracker{
			Amounts:       []*types.Balance{},
			NumTransfers:  sdkmath.NewUint(0),
			LastUpdatedAt: sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli())),
		}, nil
	}

	return k.ResetApprovalTrackerIfNeeded(ctx, &approvalTracker, resetTimeIntervals, isNumTransfers), nil
}

// GetMaxPossible calculates the maximum possible transfer amounts based on approval criteria
// Returns (deterministicErrorMsg, balances, error) where deterministicErrorMsg is a deterministic error string
func (k Keeper) GetMaxPossible(
	ctx sdk.Context,
	collection *types.TokenCollection,
	approval *types.CollectionApproval,
	transfer *types.Transfer,
	originalTransferBalances []*types.Balance,
	approvedAmount sdkmath.Uint,
	challengeNumIncrements sdkmath.Uint,
	transferMetadata TransferMetadata,
	trackerType string,
	address string,
) (string, []*types.Balance, error) {
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	// Initialize with transfer balances
	transferBalances := types.DeepCopyBalances(transfer.Balances)

	// If no amount restrictions, return full transfer balances
	if approvedAmount.IsNil() || approvedAmount.IsZero() {
		return "", transferBalances, nil
	}

	// Get approval tracker details
	// Check if ApprovalAmounts is nil before accessing
	if approval.ApprovalCriteria.ApprovalAmounts == nil {
		return "", nil, types.ErrApprovalAmountsIsNil
	}
	amountsTrackerId := approval.ApprovalCriteria.ApprovalAmounts.AmountTrackerId

	// Fetch current approval tracker state
	amountsTrackerDetails, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
		ctx,
		collection.CollectionId,
		approverAddress,
		approval.ApprovalId,
		amountsTrackerId,
		approvalLevel,
		trackerType,
		address,
		approval.ApprovalCriteria.ApprovalAmounts.ResetTimeIntervals,
		false,
	)
	if err != nil {
		return "", nil, err
	}

	// Calculate current tally for specific IDs and times
	currTallyForCurrentIdsAndTimes, err := types.GetBalancesForIds(
		ctx,
		approval.TokenIds,
		approval.OwnershipTimes,
		amountsTrackerDetails.Amounts,
	)
	if err != nil {
		return "", nil, err
	}

	// Calculate maximum balances that can be added without exceeding threshold
	allApprovals := []*types.Balance{{
		Amount:         approvedAmount,
		OwnershipTimes: approval.OwnershipTimes,
		TokenIds:       approval.TokenIds,
	}}

	maxBalancesWeCanAdd, err := types.SubtractBalances(ctx, currTallyForCurrentIdsAndTimes, allApprovals)
	if err != nil {
		return "", nil, err
	}

	return "", maxBalancesWeCanAdd, nil
}

// handlePredeterminedBalances checks if the transfer matches predetermined balance requirements.
// Keeper method to access calculateConversionMultiplier for amount scaling.
func (k Keeper) handlePredeterminedBalances(
	ctx sdk.Context,
	predeterminedBalances *types.PredeterminedBalances,
	originalTransferBalances []*types.Balance,
	trackerType string,
	trackerNumTransfers sdkmath.Uint,
	challengeNumIncrements sdkmath.Uint,
	precalculationOptions *types.PrecalculationOptions,
	collection *types.TokenCollection,
) ([]*types.Balance, error) {
	if predeterminedBalances == nil {
		return nil, nil
	}

	numIncrements := sdkmath.NewUint(0)
	toBeCalculated := true
	orderCalculationMethod := predeterminedBalances.OrderCalculationMethod
	if orderCalculationMethod == nil {
		return nil, nil
	}

	// Determine how to calculate the number of increments
	switch {
	case orderCalculationMethod.UseMerkleChallengeLeafIndex:
		numIncrements = challengeNumIncrements
	case orderCalculationMethod.UseOverallNumTransfers && trackerType == "overall":
		numIncrements = trackerNumTransfers
	case orderCalculationMethod.UsePerToAddressNumTransfers && trackerType == "to":
		numIncrements = trackerNumTransfers
	case orderCalculationMethod.UsePerFromAddressNumTransfers && trackerType == "from":
		numIncrements = trackerNumTransfers
	case orderCalculationMethod.UsePerInitiatedByAddressNumTransfers && trackerType == "initiatedBy":
		numIncrements = trackerNumTransfers
	default:
		toBeCalculated = false
	}

	if !toBeCalculated {
		return nil, nil
	}

	var calculatedBalances []*types.Balance
	var err error

	if predeterminedBalances.ManualBalances != nil {
		if numIncrements.LT(sdkmath.NewUint(uint64(len(predeterminedBalances.ManualBalances)))) {
			calculatedBalances = types.DeepCopyBalances(predeterminedBalances.ManualBalances[numIncrements.Uint64()].Balances)
		}
	} else if predeterminedBalances.IncrementedBalances != nil {
		i := predeterminedBalances.IncrementedBalances
		if !types.IsTimeWindowBoundsBasicallyNil(i.TimeWindowBounds) {
			if len(originalTransferBalances) == 0 {
				return nil, sdkerrors.Wrap(ErrDisallowedTransfer, "empty transfer balances for timeWindowBounds")
			}
			if _, twbErr := types.ValidateTimeWindowBounds(ctx, i.TimeWindowBounds, originalTransferBalances[0].OwnershipTimes); twbErr != nil {
				return nil, twbErr
			}
			calculatedBalances, err = types.IncrementBalances(
				ctx,
				i,
				numIncrements,
				precalculationOptions,
				collection,
			)
			if err != nil {
				return nil, err
			}
			for _, bal := range calculatedBalances {
				bal.OwnershipTimes = types.DeepCopyUintRanges(originalTransferBalances[0].OwnershipTimes)
			}
		} else {
			effOpts := precalculationOptions
			if i.AllowAmountScaling && i.AllowOverrideTimestamp &&
				(effOpts == nil || effOpts.OverrideTimestamp.IsNil() || effOpts.OverrideTimestamp.IsZero()) &&
				len(originalTransferBalances) > 0 && len(originalTransferBalances[0].OwnershipTimes) > 0 {
				effOpts = &types.PrecalculationOptions{
					OverrideTimestamp: originalTransferBalances[0].OwnershipTimes[0].Start,
				}
			}
			calculatedBalances, err = types.IncrementBalances(
				ctx,
				i,
				numIncrements,
				effOpts,
				collection,
			)
			if err != nil {
				return nil, err
			}
		}
	}

	// Check transfer matches predetermined expectation
	if predeterminedBalances.IncrementedBalances != nil &&
		predeterminedBalances.IncrementedBalances.AllowAmountScaling {
		// Scaling: verify actual transfer is an evenly divisible integer multiple of base
		scalingMul, err := k.calculateConversionMultiplier(ctx, originalTransferBalances, calculatedBalances)
		if err != nil {
			return nil, sdkerrors.Wrapf(ErrDisallowedTransfer,
				"transfer is not an evenly divisible multiple of the base balance: %s", err.Error())
		}

		// Enforce maxScalingMultiplier cap
		maxMul := predeterminedBalances.IncrementedBalances.MaxScalingMultiplier
		if maxMul.IsNil() || maxMul.IsZero() {
			return nil, sdkerrors.Wrapf(ErrDisallowedTransfer, "max scaling multiplier is not set")
		}

		if scalingMul.GT(maxMul) {
			return nil, sdkerrors.Wrapf(ErrDisallowedTransfer,
				"scaling multiplier %s exceeds max allowed %s", scalingMul.String(), maxMul.String())
		}
	} else {
		// Exact match required
		if !types.AreBalancesEqual(ctx, originalTransferBalances, calculatedBalances, false) {
			return nil, sdkerrors.Wrapf(ErrDisallowedTransfer, "transfer disallowed because predetermined balances do not match")
		}
	}

	return calculatedBalances, nil
}

// IncrementApprovalsAndAssertWithinThreshold handles approval tracking and threshold checks
// Returns (deterministicErrorMsg, error) where deterministicErrorMsg is a deterministic error string
func (k Keeper) IncrementApprovalsAndAssertWithinThreshold(
	ctx sdk.Context,
	collection *types.TokenCollection,
	approval *types.CollectionApproval,
	originalTransferBalances []*types.Balance,
	approvedAmount sdkmath.Uint,
	maxNumTransfers sdkmath.Uint,
	transferBalances []*types.Balance,
	challengeNumIncrements sdkmath.Uint,
	transferMetadata TransferMetadata,
	trackerType string,
	address string,
	precalculationOptions *types.PrecalculationOptions,
) (string, error) {
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	approvalCriteria := approval.ApprovalCriteria
	// Initialize default values if ApprovalAmounts or MaxNumTransfers are nil
	var amountsTrackerId string
	if approvalCriteria.ApprovalAmounts != nil {
		amountsTrackerId = approvalCriteria.ApprovalAmounts.AmountTrackerId
	}
	var maxNumTransfersTrackerId string
	if approvalCriteria.MaxNumTransfers != nil {
		maxNumTransfersTrackerId = approvalCriteria.MaxNumTransfers.AmountTrackerId
	}

	// Initialize default values
	if approvedAmount.IsNil() {
		approvedAmount = sdkmath.NewUint(0)
	}
	if maxNumTransfers.IsNil() {
		maxNumTransfers = sdkmath.NewUint(0)
	}

	// Fetch approval tracker details
	amountsTrackerDetails := types.ApprovalTracker{
		Amounts:       []*types.Balance{},
		NumTransfers:  sdkmath.NewUint(0),
		LastUpdatedAt: sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli())),
	}

	maxNumTransfersTrackerDetails := types.ApprovalTracker{
		Amounts:       []*types.Balance{},
		NumTransfers:  sdkmath.NewUint(0),
		LastUpdatedAt: sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli())),
	}

	amountsActive := approvedAmount.GT(sdkmath.NewUint(0))
	maxNumActive := maxNumTransfers.GT(sdkmath.NewUint(0)) ||
		isCustomChallengeOrderCalculation(approvalCriteria.PredeterminedBalances, trackerType)
	needToFetchApprovalTrackerDetails := amountsActive || maxNumActive

	var err error
	if needToFetchApprovalTrackerDetails {
		if amountsActive {
			var resetTimeIntervals *types.ResetTimeIntervals
			if approvalCriteria.ApprovalAmounts != nil {
				resetTimeIntervals = approvalCriteria.ApprovalAmounts.ResetTimeIntervals
			}
			amountsTrackerDetails, err = k.GetApprovalTrackerFromStoreAndResetIfNeeded(
				ctx,
				collection.CollectionId,
				approverAddress,
				approval.ApprovalId,
				amountsTrackerId,
				approvalLevel,
				trackerType,
				address,
				resetTimeIntervals,
				false,
			)
			if err != nil {
				return "", err
			}
		}

		if maxNumActive {
			var maxNumTransfersResetTimeIntervals *types.ResetTimeIntervals
			if approvalCriteria.MaxNumTransfers != nil {
				maxNumTransfersResetTimeIntervals = approvalCriteria.MaxNumTransfers.ResetTimeIntervals
			}
			maxNumTransfersTrackerDetails, err = k.GetApprovalTrackerFromStoreAndResetIfNeeded(
				ctx,
				collection.CollectionId,
				approverAddress,
				approval.ApprovalId,
				maxNumTransfersTrackerId,
				approvalLevel,
				trackerType,
				address,
				maxNumTransfersResetTimeIntervals,
				true,
			)
			if err != nil {
				return "", err
			}
		}
	}

	// Handle predetermined balances check
	_, err = k.handlePredeterminedBalances(
		ctx,
		approvalCriteria.PredeterminedBalances,
		originalTransferBalances,
		trackerType,
		maxNumTransfersTrackerDetails.NumTransfers,
		challengeNumIncrements,
		precalculationOptions,
		collection,
	)
	if err != nil {
		return "", err
	}

	// Handle amount approvals
	if amountsActive {
		currTallyForCurrentIdsAndTimes, err := types.GetBalancesForIds(
			ctx,
			approval.TokenIds,
			approval.OwnershipTimes,
			amountsTrackerDetails.Amounts,
		)
		if err != nil {
			return "", err
		}

		thresholdAmounts := []*types.Balance{{
			Amount:         approvedAmount,
			OwnershipTimes: approval.OwnershipTimes,
			TokenIds:       approval.TokenIds,
		}}

		_, err = types.AddBalancesAndAssertDoesntExceedThreshold(
			ctx,
			currTallyForCurrentIdsAndTimes,
			transferBalances,
			thresholdAmounts,
		)
		if err != nil {
			return "", err
		}

		amountsTrackerDetails.Amounts, err = types.AddBalances(
			ctx,
			amountsTrackerDetails.Amounts,
			transferBalances,
		)
		if err != nil {
			return "", err
		}
	}

	// Handle max transfers tracking
	if maxNumActive {
		maxNumTransfersTrackerDetails.NumTransfers = maxNumTransfersTrackerDetails.NumTransfers.Add(sdkmath.NewUint(1))
		if maxNumTransfers.GT(sdkmath.NewUint(0)) && maxNumTransfersTrackerDetails.NumTransfers.GT(maxNumTransfers) {
			detErrMsg := fmt.Sprintf("exceeded max transfers allowed - %s", maxNumTransfers.String())
			return detErrMsg, sdkerrors.Wrap(ErrDisallowedTransfer, detErrMsg)
		}
	}

	// Handle event emission and store updates only for active trackers
	if needToFetchApprovalTrackerDetails {
		marshalToString := func(v interface{}) (string, error) {
			data, err := json.Marshal(v)
			if err != nil {
				return "", err
			}
			return string(data), nil
		}

		isSameId := amountsActive && maxNumActive && amountsTrackerId == maxNumTransfersTrackerId
		if isSameId {
			mergedTracker := amountsTrackerDetails
			mergedTracker.NumTransfers = maxNumTransfersTrackerDetails.NumTransfers
			if maxNumTransfersTrackerDetails.LastUpdatedAt.GT(mergedTracker.LastUpdatedAt) {
				mergedTracker.LastUpdatedAt = maxNumTransfersTrackerDetails.LastUpdatedAt
			}

			amountsStr, err := marshalToString(mergedTracker.Amounts)
			if err != nil {
				return "", err
			}
			numTransfersStr, err := marshalToString(mergedTracker.NumTransfers)
			if err != nil {
				return "", err
			}

			EmitApprovalEvent(
				ctx,
				collection.CollectionId,
				approverAddress,
				approval.ApprovalId,
				amountsTrackerId,
				approvalLevel,
				trackerType,
				address,
				amountsStr,
				numTransfersStr,
				mergedTracker.LastUpdatedAt,
			)

			err = k.SetApprovalTrackerInStore(
				ctx,
				collection.CollectionId,
				approverAddress,
				approval.ApprovalId,
				amountsTrackerId,
				mergedTracker,
				approvalLevel,
				trackerType,
				address,
			)
			if err != nil {
				return "", err
			}
		} else {
			if amountsActive {
				amountsStr, err := marshalToString(amountsTrackerDetails.Amounts)
				if err != nil {
					return "", err
				}
				amountsNumTransfersStr, err := marshalToString(amountsTrackerDetails.NumTransfers)
				if err != nil {
					return "", err
				}

				EmitApprovalEvent(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					amountsTrackerId,
					approvalLevel,
					trackerType,
					address,
					amountsStr,
					amountsNumTransfersStr,
					amountsTrackerDetails.LastUpdatedAt,
				)

				err = k.SetApprovalTrackerInStore(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					amountsTrackerId,
					amountsTrackerDetails,
					approvalLevel,
					trackerType,
					address,
				)
				if err != nil {
					return "", err
				}
			}

			if maxNumActive {
				maxNumTransfersAmountsStr, err := marshalToString(maxNumTransfersTrackerDetails.Amounts)
				if err != nil {
					return "", err
				}
				numTransfersStr, err := marshalToString(maxNumTransfersTrackerDetails.NumTransfers)
				if err != nil {
					return "", err
				}

				EmitApprovalEvent(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					maxNumTransfersTrackerId,
					approvalLevel,
					trackerType,
					address,
					maxNumTransfersAmountsStr,
					numTransfersStr,
					maxNumTransfersTrackerDetails.LastUpdatedAt,
				)

				err = k.SetApprovalTrackerInStore(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					maxNumTransfersTrackerId,
					maxNumTransfersTrackerDetails,
					approvalLevel,
					trackerType,
					address,
				)
				if err != nil {
					return "", err
				}
			}
		}
	}

	return "", nil
}

func (k Keeper) GetPredeterminedBalancesForPrecalculationId(
	ctx sdk.Context,
	collection *types.TokenCollection,
	approvals []*types.CollectionApproval,
	transfer *types.Transfer,
	transferMetadata TransferMetadata,
) ([]*types.Balance, error) {
	to := transferMetadata.To
	initiatedBy := transferMetadata.InitiatedBy
	approvalId := ""
	precalcDetails := transfer.PrecalculateBalancesFromApproval
	var precalculationOptions *types.PrecalculationOptions
	var approverAddress string
	var approvalLevel string
	var precalculationId string
	if precalcDetails != nil {
		precalculationOptions = precalcDetails.PrecalculationOptions
		approverAddress = precalcDetails.ApproverAddress
		approvalLevel = precalcDetails.ApprovalLevel
		precalculationId = precalcDetails.ApprovalId
	}

	for _, approval := range approvals {
		approvalCriteria := approval.ApprovalCriteria
		approvalId = approval.ApprovalId
		if approvalCriteria == nil || approvalId != precalculationId || approvalId == "" {
			continue
		}

		// Check if MaxNumTransfers is nil before accessing
		if approvalCriteria.MaxNumTransfers == nil {
			return nil, types.ErrMaxNumTransfersIsNil
		}
		maxNumTransfersTrackerId := approvalCriteria.MaxNumTransfers.AmountTrackerId

		if transfer.PrecalculateBalancesFromApproval != nil {
			if !approval.Version.Equal(transfer.PrecalculateBalancesFromApproval.Version) {
				return []*types.Balance{}, sdkerrors.Wrapf(types.ErrMismatchedVersions, "versions are mismatched for a prioritized approval")
			}
		}

		if approvalCriteria.PredeterminedBalances != nil {
			if approvalCriteria.PredeterminedBalances.OrderCalculationMethod == nil {
				return []*types.Balance{}, sdkerrors.Wrapf(types.ErrInvalidRequest, "predetermined balances have no order calculation method")
			}

			var numIncrements sdkmath.Uint
			hasOrderCalculationMethod := false
			if approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UseMerkleChallengeLeafIndex {
				hasOrderCalculationMethod = true

				// If the approval has challenges, we need to check that a valid solutions is provided for every challenge
				// If the challenge specifies to use the leaf index for the number of increments, we use this value for the number of increments later
				// Leaf usage is tracked per (approver, level), so simulate under the approval being precalculated.
				challengeMetadata := transferMetadata
				challengeMetadata.ApproverAddress = approverAddress
				challengeMetadata.ApprovalLevel = approvalLevel
				_, numIncrementsFetched, err := k.HandleMerkleChallenges(
					ctx,
					collection.CollectionId,
					transfer,
					approval,
					challengeMetadata,
					true,
				)
				if err != nil {
					return []*types.Balance{}, sdkerrors.Wrapf(err, "invalid challenges / solutions")
				}

				numIncrements = numIncrementsFetched
			} else {
				trackerType := ""
				approvedAddress := ""

				if approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UseOverallNumTransfers {
					trackerType = "overall"
				} else if approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UsePerFromAddressNumTransfers {
					trackerType = "from"
					approvedAddress = transfer.From
				} else if approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UsePerToAddressNumTransfers {
					trackerType = "to"
					approvedAddress = to
				} else if approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UsePerInitiatedByAddressNumTransfers {
					trackerType = "initiatedBy"
					approvedAddress = initiatedBy
				}

				if trackerType != "" {
					hasOrderCalculationMethod = true
				}

				numTransfersTracker, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					maxNumTransfersTrackerId,
					approvalLevel,
					trackerType,
					approvedAddress,
					approval.ApprovalCriteria.MaxNumTransfers.ResetTimeIntervals,
					true,
				)
				if err != nil {
					return nil, err
				}

				numIncrements = numTransfersTracker.NumTransfers
			}

			if !hasOrderCalculationMethod {
				return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer, "no order calculation method found for approval id: %s", precalculationId)
			}

			// calculate the current approved balances from the numIncrements and predeterminedBalances
			predeterminedBalances := []*types.Balance{}
			if len(approvalCriteria.PredeterminedBalances.ManualBalances) > 0 {
				if !numIncrements.BigInt().IsUint64() || numIncrements.Uint64() >= uint64(len(approvalCriteria.PredeterminedBalances.ManualBalances)) {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer, "manual balances exhausted for approval id: %s", precalculationId)
				}
				manualEntry := approvalCriteria.PredeterminedBalances.ManualBalances[numIncrements.Uint64()]
				if manualEntry == nil {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer, "manual balance entry is nil for approval id: %s", precalculationId)
				}
				predeterminedBalances = types.DeepCopyBalances(manualEntry.Balances)
			} else if approvalCriteria.PredeterminedBalances.IncrementedBalances != nil {
				inc := approvalCriteria.PredeterminedBalances.IncrementedBalances
				if !types.IsTimeWindowBoundsBasicallyNil(inc.TimeWindowBounds) && inc.TimeWindowBounds.AllowPrecalcFromSurrender {
					var err error
					predeterminedBalances, err = k.precalculateBalancesFromSurrender(
						ctx,
						collection,
						approval,
						transferMetadata,
						precalculationOptions,
					)
					if err != nil {
						return []*types.Balance{}, err
					}
				} else {
					var err error
					predeterminedBalances, err = types.IncrementBalances(
						ctx,
						inc,
						numIncrements,
						precalculationOptions,
						collection,
					)
					if err != nil {
						return []*types.Balance{}, err
					}
				}
			}

			// Apply scaling multiplier if provided in precalculation options
			if precalculationOptions != nil &&
				!precalculationOptions.ScalingMultiplier.IsNil() &&
				precalculationOptions.ScalingMultiplier.GT(sdkmath.NewUint(0)) {
				// Verify scaling is enabled on this approval
				if approvalCriteria.PredeterminedBalances.IncrementedBalances == nil ||
					!approvalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer,
						"scalingMultiplier provided but allowAmountScaling is not enabled on approval %s", precalculationId)
				}

				// Enforce maxScalingMultiplier cap
				maxMul := approvalCriteria.PredeterminedBalances.IncrementedBalances.MaxScalingMultiplier
				if maxMul.IsNil() || maxMul.IsZero() {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer,
						"maxScalingMultiplier is not set on approval %s", precalculationId)
				}
				if precalculationOptions.ScalingMultiplier.GT(maxMul) {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer,
						"scalingMultiplier %s exceeds maxScalingMultiplier %s",
						precalculationOptions.ScalingMultiplier.String(), maxMul.String())
				}

				// Scale all balance amounts with uint256 overflow check
				for _, balance := range predeterminedBalances {
					prod := new(big.Int).Mul(balance.Amount.BigInt(), precalculationOptions.ScalingMultiplier.BigInt())
					if prod.BitLen() > sdkmath.MaxBitLen {
						return []*types.Balance{}, sdkerrors.Wrap(types.ErrOverflow, "scaled balance amount exceeds 256-bit maximum")
					}
					balance.Amount = sdkmath.NewUintFromBigInt(prod)
				}
			}

			return predeterminedBalances, nil
		} else {
			return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer, "no predetermined transfers found for approval id: %s", precalculationId)
		}
	}

	return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer, "no predetermined transfers found for approval id: %s", precalculationId)
}
