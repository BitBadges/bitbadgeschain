package keeper

import (
	"fmt"
	"math/big"
	"math/bits"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	// ApprovalScanGas is charged per additional approval evaluated beyond the first
	// in DeductAndGetUserApprovals to bound O(recipients * approvals) scan work.
	ApprovalScanGas uint64 = 50

	// TransferTimeRangeScanGas is charged per additional TransferTimes range beyond
	// the first evaluated by SearchUintRangesForUint in DeductAndGetUserApprovals.
	TransferTimeRangeScanGas uint64 = 10
)

// isUintZero checks u == 0 without the big.NewInt(0) allocation performed by sdkmath.Uint.IsZero.
func isUintZero(u sdkmath.Uint) bool {
	return u.Equal(zeroUint)
}

// The UserApprovalsToCheck struct is used to keep track of which incoming / outgoing approvals for which addresses we need to check.
type UserApprovalsToCheck struct {
	Address               string
	Balances              []*types.Balance
	Outgoing              bool
	UserApprovalSettings  *types.UserApprovalSettings
	DeferredCoinTransfers []*types.CoinTransfer
}

var (
	zeroUint         = sdkmath.NewUint(0)
	oneUint          = sdkmath.NewUint(1)
	trackerTypeNames = [4]string{"overall", "to", "from", "initiatedBy"}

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

func hasActiveRecurringOwnershipTimes(pb *types.PredeterminedBalances) bool {
	if pb == nil || pb.IncrementedBalances == nil || pb.IncrementedBalances.RecurringOwnershipTimes == nil {
		return false
	}
	rot := pb.IncrementedBalances.RecurringOwnershipTimes
	return !rot.IntervalLength.IsNil() && !isUintZero(rot.IntervalLength)
}

func isRecurringIntervalTrackerSlot(pb *types.PredeterminedBalances, trackerType string) bool {
	return hasActiveRecurringOwnershipTimes(pb) && trackerType == "to"
}

// approvalCriteriaNeedsAtomicContext reports whether evaluating approvalCriteria
// may perform any KVStore write, event emission, or eventTracking.CoinTransfers mutation
// that must be rolled back if the approval later fails. Pure read-only criteria
// (e.g. Overrides*, MustPrioritize, AllowBackedMinting, AllowSpecialWrapping,
// Require*InitiatedBy, AltTimeChecks, MustOwnTokens, DynamicStoreChallenges, static
// PredeterminedBalances) share the exact same GasMeter on ctx directly without
// allocating a CacheMultiStore/cachekv B-tree.
func approvalCriteriaNeedsAtomicContext(c *types.ApprovalCriteria, hasCustomCheckers bool) bool {
	if c == nil {
		return false
	}
	if hasCustomCheckers ||
		len(c.CoinTransfers) > 0 ||
		len(c.MerkleChallenges) > 0 ||
		len(c.EthSignatureChallenges) > 0 ||
		len(c.VotingChallenges) > 0 ||
		len(c.EvmQueryChallenges) > 0 ||
		c.SenderChecks != nil ||
		c.RecipientChecks != nil ||
		c.InitiatorChecks != nil {
		return true
	}
	if hasActiveRecurringOwnershipTimes(c.PredeterminedBalances) {
		return true
	}
	if c.ApprovalAmounts != nil {
		aa := c.ApprovalAmounts
		if (!aa.OverallApprovalAmount.IsNil() && !isUintZero(aa.OverallApprovalAmount)) ||
			(!aa.PerToAddressApprovalAmount.IsNil() && !isUintZero(aa.PerToAddressApprovalAmount)) ||
			(!aa.PerFromAddressApprovalAmount.IsNil() && !isUintZero(aa.PerFromAddressApprovalAmount)) ||
			(!aa.PerInitiatedByAddressApprovalAmount.IsNil() && !isUintZero(aa.PerInitiatedByAddressApprovalAmount)) {
			return true
		}
	}
	if c.MaxNumTransfers != nil {
		mt := c.MaxNumTransfers
		if (!mt.OverallMaxNumTransfers.IsNil() && !isUintZero(mt.OverallMaxNumTransfers)) ||
			(!mt.PerToAddressMaxNumTransfers.IsNil() && !isUintZero(mt.PerToAddressMaxNumTransfers)) ||
			(!mt.PerFromAddressMaxNumTransfers.IsNil() && !isUintZero(mt.PerFromAddressMaxNumTransfers)) ||
			(!mt.PerInitiatedByAddressMaxNumTransfers.IsNil() && !isUintZero(mt.PerInitiatedByAddressMaxNumTransfers)) {
			return true
		}
	}
	if c.PredeterminedBalances != nil && c.PredeterminedBalances.OrderCalculationMethod != nil {
		ocm := c.PredeterminedBalances.OrderCalculationMethod
		if ocm.UseOverallNumTransfers ||
			ocm.UsePerToAddressNumTransfers ||
			ocm.UsePerFromAddressNumTransfers ||
			ocm.UsePerInitiatedByAddressNumTransfers {
			return true
		}
	}
	return false
}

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
	return k.deductAndGetUserApprovals(
		ctx,
		collection,
		originalTransferBalances,
		transfer,
		_approvals,
		transferMetadata,
		eventTracking,
		approvalLevel,
		userApprovalSettings,
		true,
		nil,
	)
}

type recordedApprovalError struct {
	idx int
	msg string
}

type approvalErrorRecorder struct {
	potentialErrors []string
	recordedErrors  []recordedApprovalError
}

func (r *approvalErrorRecorder) add(isExplicitlyPrioritized bool, idx int, errorMsg string) {
	r.recordedErrors = append(r.recordedErrors, recordedApprovalError{idx: idx, msg: errorMsg})
	if isExplicitlyPrioritized {
		r.potentialErrors = append(r.potentialErrors, errorMsg)
	}
}

type lazyTransferDigest struct {
	fromAddress              string
	toAddress                string
	originalTransferBalances []*types.Balance
	origBalancesCopy         *[]*types.Balance
	cachedDigest             string
	hasDigest                bool
}

func (d *lazyTransferDigest) get(evalCtx sdk.Context) (string, error) {
	if d.hasDigest {
		return d.cachedDigest, nil
	}
	if *d.origBalancesCopy == nil {
		*d.origBalancesCopy = types.DeepCopyBalances(d.originalTransferBalances)
	}
	digest, err := types.ComputeTransferDigestWithCtx(evalCtx, d.fromAddress, d.toAddress, *d.origBalancesCopy)
	if err != nil {
		return "", err
	}
	d.cachedDigest = digest
	d.hasDigest = true
	return d.cachedDigest, nil
}

func rollbackApprovalAtomic(atomic *evmcompat.AtomicContext, eventTracking *EventTracking, coinTransfersStart int, nettingCreditsStart int) {
	if atomic != nil {
		atomic.Rollback()
		if eventTracking != nil && eventTracking.CoinTransfers != nil {
			*eventTracking.CoinTransfers = (*eventTracking.CoinTransfers)[:coinTransfersStart]
		}
		if eventTracking != nil && eventTracking.incomingNettingCredits != nil {
			*eventTracking.incomingNettingCredits = (*eventTracking.incomingNettingCredits)[:nettingCreditsStart]
		}
	}
}

func (k Keeper) deductAndGetUserApprovals(
	ctx sdk.Context,
	collection *types.TokenCollection,
	originalTransferBalances []*types.Balance,
	transfer *types.Transfer,
	_approvals []*types.CollectionApproval,
	transferMetadata TransferMetadata,
	eventTracking *EventTracking,
	approvalLevel string,
	userApprovalSettings *types.UserApprovalSettings,
	collectUserApprovals bool,
	nettingCtx *incomingNettingContext,
) ([]*UserApprovalsToCheck, error) {
	fromAddress := transferMetadata.From
	toAddress := transferMetadata.To
	initiatedBy := transferMetadata.InitiatedBy
	// Use the approvalLevel parameter passed in (not from transferMetadata)
	approverAddress := transferMetadata.ApproverAddress

	// Lazily isolate originalTransferBalances only when an approval with ApprovalCriteria
	// actually references it (digest, predetermined balances, or approval trackers).
	var origBalancesCopy []*types.Balance

	remainingBalances := types.DeepCopyNonZeroBalances(transfer.Balances) // Keep a running tally of all the tokens we still have to handle
	if len(remainingBalances) == 0 {
		return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(types.ErrInvalidTransfers, "transfer balances cannot be empty")
	}
	prioritized := buildPrioritizedApprovalsLookup(transfer.PrioritizedApprovals, approvalLevel, approverAddress)
	approvals, err := filterApprovalsWithPrioritizedLookup(_approvals, transfer, approvalLevel, approverAddress, &prioritized)
	if err != nil {
		return []*UserApprovalsToCheck{}, err
	}

	// Lazily compute and cache the canonical transfer digest at most once per
	// (fromAddress, toAddress, originalTransferBalances) leg across all approvals,
	// VotingChallenges, ETHSignatureChallenges, and resetAfterExecution.
	// Allocated only when an approval actually has VotingChallenges or ETHSignatureChallenges,
	// preventing closure capture from escaping local variables to the heap on the hot path.
	var digestState *lazyTransferDigest

	var errRec approvalErrorRecorder
	var addrMismatchErrMsg string

	var approvalIdxsCheckedArr [8]int
	approvalIdxsChecked := approvalIdxsCheckedArr[:0] // We keep track of the indexes of the approvals that we have checked

	// For each approved transfer, we check if the transfer is allowed
	// 1: If transfer meets all criteria, we deduct, get user approvals to check, and continue (if there are any remaining balances)
	// 2. If transfer does not meet all criteria, we continue and do not mark anything as handled
	// 3. At the end, if there are any unhandled transfers, we throw (not enough approvals = transfer disallowed)
	var (
		checkedSpecialPaths bool
		isBackingTransfer   bool
		isWrappingTransfer  bool
	)

	var userApprovalsToCheck []*UserApprovalsToCheck
	if collectUserApprovals {
		userApprovalsToCheck = []*UserApprovalsToCheck{}
	}
	currTimeU64 := uint64(ctx.BlockTime().UnixMilli())
	hasCustomCheckerProviders := len(k.customCheckerProviders) > 0
	remainingDirty := false

	for idx, approval := range approvals {
		if remainingDirty {
			remainingBalances = types.FilterZeroBalances(remainingBalances)
			remainingDirty = false
		}
		if len(remainingBalances) == 0 {
			break
		}

		if idx > 0 && !ctx.IsZero() && ctx.GasMeter() != nil {
			ctx.GasMeter().ConsumeGas(ApprovalScanGas, "approval scan")
		}

		var approvalUserSettings *types.UserApprovalSettings
		if approval.ApprovalCriteria != nil && approval.ApprovalCriteria.UserApprovalSettings != nil {
			approvalUserSettings = approval.ApprovalCriteria.UserApprovalSettings
		}

		_, isExplicitlyPrioritized := prioritized.get(approval.ApprovalId)

		// Initial checks: Make sure (from, to, initiatedBy) match the approval's collection list IDs
		doAddressesMatch := k.CheckIfAddressesMatchCollectionListIds(ctx, approval, fromAddress, toAddress, initiatedBy)
		if !doAddressesMatch {
			if addrMismatchErrMsg == "" {
				addrMismatchErrMsg = fmt.Sprintf("addresses do not match (from, to, initiatedBy): %s, %s, %s", fromAddress, toAddress, initiatedBy)
			}
			errRec.add(isExplicitlyPrioritized, idx, addrMismatchErrMsg)
			continue
		}

		// For collection-level approvals, check if special transfer flags are required
		// This prevents accidental allowances when toListIds is "All"
		// If approvalCriteria is nil, we assume allowBackedMinting and allowSpecialWrapping are false
		// Note: Wrapping and backing are bidirectional operations, so we check both from and to addresses
		if approvalLevel == "collection" {
			if !checkedSpecialPaths {
				// Pure in-memory checks over loop-invariant collection paths; compute at most once per call.
				isBackingTransfer = k.IsBackingPathAddress(ctx, collection, fromAddress) || k.IsBackingPathAddress(ctx, collection, toAddress)
				isWrappingTransfer = k.IsWrappingPathAddress(ctx, collection, fromAddress) || k.IsWrappingPathAddress(ctx, collection, toAddress)
				checkedSpecialPaths = true
			}

			if isBackingTransfer {
				// If approvalCriteria is nil, AllowBackedMinting defaults to false
				if approval.ApprovalCriteria == nil || !approval.ApprovalCriteria.AllowBackedMinting {
					errRec.add(isExplicitlyPrioritized, idx, "collection approval does not allow backed minting operations")
					continue
				}
			}

			if isWrappingTransfer {
				// If approvalCriteria is nil, AllowSpecialWrapping defaults to false
				if approval.ApprovalCriteria == nil || !approval.ApprovalCriteria.AllowSpecialWrapping {
					errRec.add(isExplicitlyPrioritized, idx, "collection approval does not allow special wrapping operations")
					continue
				}
			}
		}

		// Check valid transfer times
		if n := len(approval.TransferTimes); n > 1 && !ctx.IsZero() && ctx.GasMeter() != nil {
			hi, gas := bits.Mul64(uint64(n-1), TransferTimeRangeScanGas)
			if hi != 0 {
				panic(storetypes.ErrorGasOverflow{Descriptor: "transfer time range scan"})
			}
			ctx.GasMeter().ConsumeGas(gas, "transfer time range scan")
		}
		currTimeFound, err := types.SearchUintRangesForUint64(currTimeU64, approval.TransferTimes)
		if !currTimeFound || err != nil {
			errRec.add(isExplicitlyPrioritized, idx, "transfer time not in range")
			continue
		}

		if len(approval.TokenIds) == 0 {
			errRec.add(isExplicitlyPrioritized, idx, "approval has no token ids")
			continue
		}

		// Only after we sanity check the addresses and times
		approvalIdxsChecked = append(approvalIdxsChecked, idx)

		// If there are no restrictions or criteria, it is a full match and we can deduct all the overlapping (tokenIds, ownershipTimes) from the remaining balances
		approvalCriteria := approval.ApprovalCriteria
		if approvalCriteria == nil {
			allBalancesForIdsAndTimes, err := types.GetBalancesForIds(ctx, approval.TokenIds, approval.OwnershipTimes, remainingBalances)
			if err != nil {
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: err fetching balances for transfer: attempting to transfer ID %s", approval.TokenIds[0].Start.String())
			}

			remainingBalances, err = types.SubtractBalances(ctx, allBalancesForIdsAndTimes, remainingBalances)
			if err != nil {
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: underflow error subtracting balances for transfer: attempting to transfer ID %s", approval.TokenIds[0].Start.String())
			}
			remainingDirty = true

			// If we do not override the approved outgoing / incoming transfers, we need to check the user approvals
			if collectUserApprovals {
				userApprovalsToCheck = append(userApprovalsToCheck,
					&UserApprovalsToCheck{
						Address:              fromAddress,
						Balances:             allBalancesForIdsAndTimes,
						Outgoing:             true,
						UserApprovalSettings: nil,
					},
					&UserApprovalsToCheck{
						Address:              toAddress,
						Balances:             allBalancesForIdsAndTimes,
						Outgoing:             false,
						UserApprovalSettings: nil,
					},
				)
			}
			*eventTracking.ApprovalsUsed = append(*eventTracking.ApprovalsUsed, ApprovalsUsed{
				ApprovalId:      approval.ApprovalId,
				ApprovalLevel:   approvalLevel,
				ApproverAddress: approverAddress,
				Version:         formatUintDecimal(approval.Version),
			})
		} else {
			// Use AtomicContext only when approvalCriteria can mutate KVStore, emit events,
			// or record coin transfers. Read-only criteria run directly on ctx with identical
			// GasMeter accounting and zero CacheMultiStore allocation overhead.
			// Probe customCheckerProviders per-approval (matching transfers.go) so a registered
			// no-op provider that returns nil does not force a CacheMultiStore allocation on
			// every read-only approval.
			hasCustomCheckers := false
			if hasCustomCheckerProviders {
				for _, provider := range k.customCheckerProviders {
					if len(provider(approval)) > 0 {
						hasCustomCheckers = true
						break
					}
				}
			}
			var (
				atomic     *evmcompat.AtomicContext
				cachedCtx  sdk.Context
				writeCache func()
			)
			if approvalCriteriaNeedsAtomicContext(approvalCriteria, hasCustomCheckers) {
				atomic = evmcompat.NewAtomicContext(ctx)
				cachedCtx = atomic.Ctx()
				writeCache = atomic.Commit
			} else {
				cachedCtx = ctx
			}
			coinTransfersStart := 0
			nettingCreditsStart := 0
			if atomic != nil && eventTracking != nil {
				if eventTracking.CoinTransfers != nil {
					coinTransfersStart = len(*eventTracking.CoinTransfers)
				}
				if eventTracking.incomingNettingCredits != nil {
					nettingCreditsStart = len(*eventTracking.incomingNettingCredits)
				}
			}

			// Run all applicable checkers dynamically (includes basic validation and approval criteria).
			// VotingChallenges are evaluated separately after predetermined-balance / allowAmountScaling
			// validation so payload-bound challenges receive the validated post-scaling digest.
			var ranCustomCheckerPtr *bool
			if eventTracking != nil {
				ranCustomCheckerPtr = &eventTracking.RanCustomApprovalChecker
			}
			if checkerName, detErrMsg, checkErr := k.runApprovalCriteriaCheckers(cachedCtx, approval, collection, toAddress, fromAddress, initiatedBy, approvalLevel, approverAddress, transfer.MerkleProofs, transfer.EthSignatureProofs, transfer.Memo, isExplicitlyPrioritized, ranCustomCheckerPtr); checkErr != nil {
				if detErrMsg != "" {
					errRec.add(isExplicitlyPrioritized, idx, fmt.Sprintf("%s: %s", checkerName, detErrMsg))
				} else {
					errRec.add(isExplicitlyPrioritized, idx, fmt.Sprintf("%s: approval criteria check failed", checkerName))
				}
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			// Get max balances allowed for this approvalCriteria element
			transferBalancesToCheck, err := getBalancesForIdsFn(cachedCtx, approval.TokenIds, approval.OwnershipTimes, remainingBalances)
			if err != nil {
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				return []*UserApprovalsToCheck{}, sdkerrors.Wrapf(err, "transfer disallowed: err fetching balances for transfer: attempting to transfer ID %s", approval.TokenIds[0].Start.String())
			}

			transferBalancesToCheck = types.FilterZeroBalances(transferBalancesToCheck)
			if len(transferBalancesToCheck) == 0 {
				errRec.add(isExplicitlyPrioritized, idx, "no balances to check")
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			// Predetermined balances cannot split across approvals.
			// Fixes existing bug + required for amount scaling correctness.
			hasPredeterminedBalances := approvalCriteria.PredeterminedBalances != nil &&
				!types.PredeterminedBalancesIsBasicallyNil(approvalCriteria.PredeterminedBalances)
			if hasPredeterminedBalances {
				if origBalancesCopy == nil {
					origBalancesCopy = types.DeepCopyBalances(originalTransferBalances)
				}
				if !types.AreBalancesEqual(cachedCtx, transferBalancesToCheck, origBalancesCopy, false) {
					errRec.add(isExplicitlyPrioritized, idx,
						"predetermined balances require the full transfer to match this approval (no splitting)")
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}
			}

			// Pre-compute scaling multiplier and scale coin transfers if applicable.
			// When durationFromTimestamp > 0 is combined with allowAmountScaling, compute
			// the 1x base via IncrementBalances first so ownership times match the transfer window.
			coinTransfersToExecute := approvalCriteria.CoinTransfers
			if approvalCriteria.PredeterminedBalances != nil &&
				!types.IsSequentialTransferBasicallyNil(approvalCriteria.PredeterminedBalances.IncrementedBalances) &&
				approvalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling {

				if origBalancesCopy == nil {
					origBalancesCopy = types.DeepCopyBalances(originalTransferBalances)
				}
				inc := approvalCriteria.PredeterminedBalances.IncrementedBalances
				baseBalances := inc.StartBalances
				if !inc.DurationFromTimestamp.IsNil() && !isUintZero(inc.DurationFromTimestamp) {
					var precalcOpts *types.PrecalculationOptions
					if transfer.PrecalculateBalancesFromApproval != nil {
						precalcOpts = transfer.PrecalculateBalancesFromApproval.PrecalculationOptions
					}
					var baseErr error
					baseBalances, baseErr = types.IncrementBalances(cachedCtx, inc, zeroUint, precalcOpts, collection)
					if baseErr != nil {
						errRec.add(isExplicitlyPrioritized, idx, baseErr.Error())
						rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
						continue
					}
				}
				scalingMultiplier, scalingErr := k.calculateConversionMultiplier(
					cachedCtx,
					origBalancesCopy,
					baseBalances,
				)
				if scalingErr != nil {
					errRec.add(isExplicitlyPrioritized, idx, "amount scaling: transfer is not an evenly divisible multiple of the base balance")
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}

				// Enforce maxScalingMultiplier cap
				maxMul := inc.MaxScalingMultiplier
				if maxMul.IsNil() || isUintZero(maxMul) {
					errRec.add(isExplicitlyPrioritized, idx, "amount scaling: max scaling multiplier is not set")
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}

				if scalingMultiplier.GT(maxMul) {
					errRec.add(isExplicitlyPrioritized, idx, "amount scaling: multiplier exceeds maximum allowed")
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}

				if scalingMultiplier.GT(oneUint) && len(approvalCriteria.CoinTransfers) > 0 {
					var scaleErr error
					coinTransfersToExecute, scaleErr = scaleCoinTransfers(approvalCriteria.CoinTransfers, scalingMultiplier)
					if scaleErr != nil {
						errRec.add(isExplicitlyPrioritized, idx, scaleErr.Error())
						rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
						continue
					}
				}
			}

			needDigestGetter := len(approvalCriteria.VotingChallenges) > 0 || len(approvalCriteria.EthSignatureChallenges) > 0
			if needDigestGetter && digestState == nil {
				digestState = &lazyTransferDigest{
					fromAddress:              fromAddress,
					toAddress:                toAddress,
					originalTransferBalances: originalTransferBalances,
					origBalancesCopy:         &origBalancesCopy,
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
					digestState.get,
				)
				if err != nil {
					if detErrMsg != "" {
						errRec.add(isExplicitlyPrioritized, idx, fmt.Sprintf("VotingChallenges: %s", detErrMsg))
					} else {
						errRec.add(isExplicitlyPrioritized, idx, "VotingChallenges: approval criteria check failed")
					}
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}
			}

			// Handle coin transfers on cached context (scaled if applicable).
			// When collection-level deferral is enabled and this approval does not override
			// incoming approvals, defer only initiator-funded fixed-destination legs whose
			// canonical (to, denom) matches an active, overlapping incoming approval credit,
			// and verify affordability up-front so greedy multi-approval fallback advances cleanly.
			var (
				deferredForThisApproval []*types.CoinTransfer
				maxMatchingCredit       map[incomingNettingKey]sdkmath.Int
				maxToInitiator          map[string]sdkmath.Int
			)
			immediateCoinTransfers := coinTransfersToExecute
			if nettingCtx != nil && collectUserApprovals && approvalLevel == "collection" && !approvalCriteria.OverridesToIncomingApprovals && len(coinTransfersToExecute) > 0 {
				maxMatchingCredit, maxToInitiator = k.computeMatchingIncomingCredits(
					cachedCtx,
					nettingCtx,
					transferBalancesToCheck,
					approvalUserSettings,
					initiatedBy,
				)
				immediateCoinTransfers, deferredForThisApproval = partitionDeferredCollectionCoinTransfers(
					coinTransfersToExecute,
					collection,
					maxMatchingCredit,
				)
			}
			var nettingCreditsOut *[]incomingNettingCredit
			if approvalLevel == "incoming" && eventTracking != nil {
				nettingCreditsOut = eventTracking.incomingNettingCredits
			}
			detErrMsg, err := k.executeCoinTransfersInternal(cachedCtx, immediateCoinTransfers, transferMetadata, eventTracking.CoinTransfers, collection, userApprovalSettings, nettingCreditsOut)
			if err != nil {
				if detErrMsg != "" {
					errRec.add(isExplicitlyPrioritized, idx, detErrMsg)
				} else {
					errRec.add(isExplicitlyPrioritized, idx, "coin transfer error")
				}
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			if len(deferredForThisApproval) > 0 {
				if affDetErrMsg, affErr := k.checkDeferredCoinTransfersAffordability(
					cachedCtx,
					deferredForThisApproval,
					collection,
					initiatedBy,
					maxMatchingCredit,
					maxToInitiator,
				); affErr != nil {
					if affDetErrMsg != "" {
						errRec.add(isExplicitlyPrioritized, idx, affDetErrMsg)
					} else {
						errRec.add(isExplicitlyPrioritized, idx, "coin transfer error")
					}
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}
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
					errRec.add(isExplicitlyPrioritized, idx, detErrMsg)
				} else {
					errRec.add(isExplicitlyPrioritized, idx, "merkle challenge error")
				}
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			// Handle ETH signature challenges on cached context
			if len(approvalCriteria.EthSignatureChallenges) > 0 {
				detErrMsg, err = k.HandleETHSignatureChallenges(
					cachedCtx,
					collection.CollectionId,
					transfer,
					approval,
					transferMetadata,
					digestState.get,
				)
				if err != nil {
					if detErrMsg != "" {
						errRec.add(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						errRec.add(isExplicitlyPrioritized, idx, "eth signature challenge error")
					}
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}
			}

			// Initialize default values if ApprovalAmounts or MaxNumTransfers are nil
			approvedAmounts := [4]sdkmath.Uint{zeroUint, zeroUint, zeroUint, zeroUint}
			if approvalCriteria.ApprovalAmounts != nil {
				approvedAmounts = [4]sdkmath.Uint{
					approvalCriteria.ApprovalAmounts.OverallApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount,
					approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount,
				}
			}
			maxNumTransfers := [4]sdkmath.Uint{zeroUint, zeroUint, zeroUint, zeroUint}
			if approvalCriteria.MaxNumTransfers != nil {
				maxNumTransfers = [4]sdkmath.Uint{
					approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers,
					approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers,
				}
			}
			approvedAddresses := [4]string{"", toAddress, fromAddress, initiatedBy}

			// Get max balances allowed for this approvalCriteria element.
			// Cache each slot's raw + reset ApprovalTracker and computed tally so
			// IncrementApprovalsAndAssertWithinThreshold reuses them without redundant KV reads.
			// When approvedAmounts[i] is zero (unrestricted), transferBalancesToCheck is already
			// a non-zero subset of remainingBalances <= transfer.Balances, so intersecting with
			// transfer.Balances is a no-op and can be skipped directly.
			var preloadedTrackers [4]cachedAmountsTracker
			hadApprovedAmount := false
			failed := false
			for i, trackerType := range trackerTypeNames {
				if approvedAmounts[i].IsNil() || isUintZero(approvedAmounts[i]) {
					continue
				}
				hadApprovedAmount = true
				if origBalancesCopy == nil {
					origBalancesCopy = types.DeepCopyBalances(originalTransferBalances)
				}
				var (
					detErrMsg   string
					maxPossible []*types.Balance
				)
				detErrMsg, maxPossible, err = k.getMaxPossibleWithCache(
					cachedCtx,
					collection,
					approval,
					transfer,
					origBalancesCopy,
					approvedAmounts[i],
					challengeNumIncrements,
					transferMetadata,
					trackerType,
					approvedAddresses[i],
					&preloadedTrackers[i],
				)
				if err != nil {
					if detErrMsg != "" {
						errRec.add(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						errRec.add(isExplicitlyPrioritized, idx, "get max possible error")
					}
					failed = true
					break
				}

				// Get max allowed by remaining balances to check
				transferBalancesToCheck, err = types.GetOverlappingBalances(cachedCtx, maxPossible, transferBalancesToCheck)
				if err != nil {
					errRec.add(isExplicitlyPrioritized, idx, "get overlapping balances error")
					failed = true
					break
				}
			}
			if failed {
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			if hadApprovedAmount {
				transferBalancesToCheck = types.FilterZeroBalances(transferBalancesToCheck)
				if len(transferBalancesToCheck) == 0 {
					errRec.add(isExplicitlyPrioritized, idx, "no balances found for approval")
					rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
					continue
				}

				// Re-verify predetermined balances cannot split after ApprovalAmounts truncation.
				if hasPredeterminedBalances {
					if origBalancesCopy == nil {
						origBalancesCopy = types.DeepCopyBalances(originalTransferBalances)
					}
					if !types.AreBalancesEqual(cachedCtx, transferBalancesToCheck, origBalancesCopy, false) {
						errRec.add(isExplicitlyPrioritized, idx,
							"predetermined balances require the full transfer to match this approval (no splitting)")
						rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
						continue
					}
				}
			}

			// Increment approvals and assert within threshold on cached context
			var precalculationOptions *types.PrecalculationOptions
			if transfer.PrecalculateBalancesFromApproval != nil {
				precalculationOptions = transfer.PrecalculateBalancesFromApproval.PrecalculationOptions
			}
			for i, trackerType := range trackerTypeNames {
				var origForTracker []*types.Balance
				if hasPredeterminedBalances {
					if origBalancesCopy == nil {
						origBalancesCopy = types.DeepCopyBalances(originalTransferBalances)
					}
					origForTracker = origBalancesCopy
				}
				detErrMsg, err := k.incrementApprovalsAndAssertWithinThresholdWithCache(cachedCtx, collection, approval, origForTracker, approvedAmounts[i], maxNumTransfers[i], transferBalancesToCheck, challengeNumIncrements, transferMetadata, trackerType, approvedAddresses[i], precalculationOptions, &preloadedTrackers[i])
				if err != nil {
					if detErrMsg != "" {
						errRec.add(isExplicitlyPrioritized, idx, detErrMsg)
					} else {
						errRec.add(isExplicitlyPrioritized, idx, "increment approval and assert within threshold error")
					}
					failed = true
					break
				}
			}
			if failed {
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}

			// Validate that we can subtract balances before committing state changes
			// This is just a local calculation, no state change
			remainingBalances, err = types.SubtractBalances(cachedCtx, transferBalancesToCheck, remainingBalances)
			if err != nil {
				errRec.add(isExplicitlyPrioritized, idx, "error subtracting balances")
				rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
				continue
			}
			remainingDirty = true

			// Handle voting challenge reset-after-execution on cachedCtx before committing
			// so all per-approval mutations (trackers, coin transfers, and vote resets)
			// commit or roll back atomically.
			if approvalCriteria != nil && len(approvalCriteria.VotingChallenges) > 0 {
				for _, challenge := range approvalCriteria.VotingChallenges {
					if challenge != nil && challenge.ResetAfterExecution {
						resetDigest := ""
						if challenge.BindTransferPayload {
							resetDigest, err = digestState.get(cachedCtx)
							if err != nil {
								rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
								return nil, sdkerrors.Wrapf(err, "failed to compute transfer digest for reset after execution on proposal %s", challenge.ProposalId)
							}
						}
						if err := deleteAllVotesFn(k, cachedCtx, collection.CollectionId, approverAddress, approvalLevel, approval.ApprovalId, challenge.ProposalId, resetDigest, challenge.Voters); err != nil {
							rollbackApprovalAtomic(atomic, eventTracking, coinTransfersStart, nettingCreditsStart)
							return nil, sdkerrors.Wrapf(err, "failed to reset votes after execution for proposal %s", challenge.ProposalId)
						}
					}
				}
			}

			// If we get here, all operations succeeded on the cached context
			// Write the cache back to the main context atomically
			if writeCache != nil {
				writeCache()
			}

			if collectUserApprovals {
				if !approvalCriteria.OverridesFromOutgoingApprovals {
					userApprovalsToCheck = append(userApprovalsToCheck, &UserApprovalsToCheck{
						Address:              fromAddress,
						Balances:             transferBalancesToCheck,
						Outgoing:             true,
						UserApprovalSettings: approvalUserSettings,
					})
				}

				if !approvalCriteria.OverridesToIncomingApprovals {
					userApprovalsToCheck = append(userApprovalsToCheck, &UserApprovalsToCheck{
						Address:               toAddress,
						Balances:              transferBalancesToCheck,
						Outgoing:              false,
						UserApprovalSettings:  approvalUserSettings,
						DeferredCoinTransfers: deferredForThisApproval,
					})
				}
			}

			*eventTracking.ApprovalsUsed = append(*eventTracking.ApprovalsUsed, ApprovalsUsed{
				ApprovalId:      approval.ApprovalId,
				ApprovalLevel:   approvalLevel,
				ApproverAddress: approverAddress,
				Version:         formatUintDecimal(approval.Version),
			})
		}
	}

	if remainingDirty {
		remainingBalances = types.FilterZeroBalances(remainingBalances)
	}

	// If we didn't find a successful approval, we throw
	if len(remainingBalances) > 0 {
		errorsWithIdx := make([]ErrorWithIdx, 0, len(errRec.recordedErrors))
		for _, rec := range errRec.recordedErrors {
			if n := len(errorsWithIdx); n > 0 && errorsWithIdx[n-1].Idx == rec.idx {
				errorsWithIdx[n-1].ErrorMsgs = append(errorsWithIdx[n-1].ErrorMsgs, rec.msg)
			} else {
				errorsWithIdx = append(errorsWithIdx, ErrorWithIdx{ErrorMsgs: []string{rec.msg}, Idx: rec.idx})
			}
		}
		// If we used approvals and had partial success for some balances, we need to add an error for that
		errorsWithIdx = addPartialSuccessErrors(errorsWithIdx, *eventTracking.ApprovalsUsed, approvals)
		transferStr := buildTransferString(remainingBalances, fromAddress, toAddress, initiatedBy)
		potentialErrorsStr := buildPotentialErrorsString(errRec.potentialErrors, approvalIdxsChecked, errorsWithIdx, approvals, _approvals)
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
			Amounts:             []*types.Balance{},
			NumTransfers:        sdkmath.NewUint(0),
			LastUpdatedAt:       sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli())),
			LastChargedInterval: zeroUint,
			HasChargedInterval:  false,
		}, nil
	}

	return k.ResetApprovalTrackerIfNeeded(ctx, &approvalTracker, resetTimeIntervals, isNumTransfers), nil
}

// cachedAmountsTracker holds the ApprovalTracker loaded during getMaxPossibleWithCache
// for a single tracker slot (overall/to/from/initiatedBy) so the immediately following
// incrementApprovalsAndAssertWithinThresholdWithCache avoids redundant KVStore reads and
// GetBalancesForIds recomputation. rawTracker preserves the pre-reset state (including
// LastUpdatedAt) so an independent MaxNumTransfers ResetTimeIntervals check on the same
// AmountTrackerId produces identical reset semantics.
type cachedAmountsTracker struct {
	loaded       bool
	found        bool
	rawTracker   types.ApprovalTracker
	amountsReset types.ApprovalTracker
	currTally    []*types.Balance
	amountsTrkID string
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
	return k.getMaxPossibleWithCache(
		ctx,
		collection,
		approval,
		transfer,
		originalTransferBalances,
		approvedAmount,
		challengeNumIncrements,
		transferMetadata,
		trackerType,
		address,
		nil,
	)
}

func (k Keeper) getMaxPossibleWithCache(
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
	cacheOut *cachedAmountsTracker,
) (string, []*types.Balance, error) {
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel

	// If no amount restrictions, return full transfer balances
	if approvedAmount.IsNil() || isUintZero(approvedAmount) {
		return "", types.DeepCopyBalances(transfer.Balances), nil
	}

	// Get approval tracker details
	// Check if ApprovalAmounts is nil before accessing
	if approval.ApprovalCriteria.ApprovalAmounts == nil {
		return "", nil, types.ErrApprovalAmountsIsNil
	}
	amountsTrackerId := approval.ApprovalCriteria.ApprovalAmounts.AmountTrackerId

	// Fetch current approval tracker state (preserving raw pre-reset state for cache reuse)
	rawTracker, found := k.GetApprovalTrackerFromStore(
		ctx,
		collection.CollectionId,
		approverAddress,
		approval.ApprovalId,
		amountsTrackerId,
		approvalLevel,
		trackerType,
		address,
	)
	var amountsTrackerDetails types.ApprovalTracker
	if !found {
		amountsTrackerDetails = types.ApprovalTracker{
			Amounts:             []*types.Balance{},
			NumTransfers:        zeroUint,
			LastUpdatedAt:       types.NewUintFromU64(uint64(ctx.BlockTime().UnixMilli())),
			LastChargedInterval: zeroUint,
			HasChargedInterval:  false,
		}
	} else {
		rawCopy := rawTracker
		amountsTrackerDetails = k.ResetApprovalTrackerIfNeeded(ctx, &rawCopy, approval.ApprovalCriteria.ApprovalAmounts.ResetTimeIntervals, false)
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

	if cacheOut != nil {
		*cacheOut = cachedAmountsTracker{
			loaded:       true,
			found:        found,
			rawTracker:   rawTracker,
			amountsReset: amountsTrackerDetails,
			currTally:    currTallyForCurrentIdsAndTimes,
			amountsTrkID: amountsTrackerId,
		}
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
		if maxMul.IsNil() || isUintZero(maxMul) {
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
	return k.incrementApprovalsAndAssertWithinThresholdWithCache(
		ctx,
		collection,
		approval,
		originalTransferBalances,
		approvedAmount,
		maxNumTransfers,
		transferBalances,
		challengeNumIncrements,
		transferMetadata,
		trackerType,
		address,
		precalculationOptions,
		nil,
	)
}

func (k Keeper) incrementApprovalsAndAssertWithinThresholdWithCache(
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
	preloaded *cachedAmountsTracker,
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
		approvedAmount = zeroUint
	}
	if maxNumTransfers.IsNil() {
		maxNumTransfers = zeroUint
	}

	amountsActive := !isUintZero(approvedAmount)
	recurringGuardActive := isRecurringIntervalTrackerSlot(approvalCriteria.PredeterminedBalances, trackerType)
	maxNumActive := !isUintZero(maxNumTransfers) ||
		isCustomChallengeOrderCalculation(approvalCriteria.PredeterminedBalances, trackerType) ||
		recurringGuardActive
	needToFetchApprovalTrackerDetails := amountsActive || maxNumActive

	if !needToFetchApprovalTrackerDetails && approvalCriteria.PredeterminedBalances == nil {
		return "", nil
	}

	var amountsTrackerDetails types.ApprovalTracker
	var maxNumTransfersTrackerDetails types.ApprovalTracker
	var precomputedCurrTally []*types.Balance
	var rawAmountsTracker types.ApprovalTracker
	var rawAmountsFound bool
	var hasRawAmounts bool
	trackerNumTransfers := zeroUint

	var err error
	if needToFetchApprovalTrackerDetails {
		if amountsActive {
			if preloaded != nil && preloaded.loaded && preloaded.amountsTrkID == amountsTrackerId {
				amountsTrackerDetails = preloaded.amountsReset
				precomputedCurrTally = preloaded.currTally
				rawAmountsTracker = preloaded.rawTracker
				rawAmountsFound = preloaded.found
				hasRawAmounts = true
			} else {
				var resetTimeIntervals *types.ResetTimeIntervals
				if approvalCriteria.ApprovalAmounts != nil {
					resetTimeIntervals = approvalCriteria.ApprovalAmounts.ResetTimeIntervals
				}
				rawAmountsTracker, rawAmountsFound = k.GetApprovalTrackerFromStore(
					ctx,
					collection.CollectionId,
					approverAddress,
					approval.ApprovalId,
					amountsTrackerId,
					approvalLevel,
					trackerType,
					address,
				)
				hasRawAmounts = true
				if !rawAmountsFound {
					amountsTrackerDetails = types.ApprovalTracker{
						Amounts:             []*types.Balance{},
						NumTransfers:        zeroUint,
						LastUpdatedAt:       types.NewUintFromU64(uint64(ctx.BlockTime().UnixMilli())),
						LastChargedInterval: zeroUint,
						HasChargedInterval:  false,
					}
				} else {
					rawCopy := rawAmountsTracker
					amountsTrackerDetails = k.ResetApprovalTrackerIfNeeded(ctx, &rawCopy, resetTimeIntervals, false)
				}
			}
		}

		if maxNumActive {
			var maxNumTransfersResetTimeIntervals *types.ResetTimeIntervals
			if approvalCriteria.MaxNumTransfers != nil {
				maxNumTransfersResetTimeIntervals = approvalCriteria.MaxNumTransfers.ResetTimeIntervals
			}
			if hasRawAmounts && amountsTrackerId == maxNumTransfersTrackerId {
				// Same KV key was already read for amountsActive; apply MaxNumTransfers
				// reset intervals independently against the pre-reset raw snapshot.
				if !rawAmountsFound {
					maxNumTransfersTrackerDetails = types.ApprovalTracker{
						Amounts:             []*types.Balance{},
						NumTransfers:        zeroUint,
						LastUpdatedAt:       types.NewUintFromU64(uint64(ctx.BlockTime().UnixMilli())),
						LastChargedInterval: zeroUint,
						HasChargedInterval:  false,
					}
				} else {
					rawCopy := rawAmountsTracker
					maxNumTransfersTrackerDetails = k.ResetApprovalTrackerIfNeeded(ctx, &rawCopy, maxNumTransfersResetTimeIntervals, true)
				}
			} else {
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
			trackerNumTransfers = maxNumTransfersTrackerDetails.NumTransfers
		}
	}

	// Handle predetermined balances check
	_, err = k.handlePredeterminedBalances(
		ctx,
		approvalCriteria.PredeterminedBalances,
		originalTransferBalances,
		trackerType,
		trackerNumTransfers,
		challengeNumIncrements,
		precalculationOptions,
		collection,
	)
	if err != nil {
		return "", err
	}

	// Enforce native per-interval deduplication when recurringOwnershipTimes is active,
	// even if maxNumTransfers is unconfigured or resets across chargePeriodLength + gracePeriodLength.
	if recurringGuardActive {
		now := types.NewUintFromU64(uint64(ctx.BlockTime().UnixMilli()))
		targetInterval, _, _, intervalErr := types.ComputeRecurringInterval(
			now,
			approvalCriteria.PredeterminedBalances.IncrementedBalances.RecurringOwnershipTimes,
		)
		if intervalErr != nil {
			return "outside charge period", intervalErr
		}
		if maxNumTransfersTrackerDetails.HasChargedInterval &&
			!maxNumTransfersTrackerDetails.LastChargedInterval.IsNil() &&
			targetInterval.LTE(maxNumTransfersTrackerDetails.LastChargedInterval) {
			detErrMsg := fmt.Sprintf("recurring ownership interval %s has already been charged", targetInterval.String())
			return detErrMsg, sdkerrors.Wrap(ErrDisallowedTransfer, detErrMsg)
		}
		maxNumTransfersTrackerDetails.LastChargedInterval = targetInterval
		maxNumTransfersTrackerDetails.HasChargedInterval = true
	}

	// Handle amount approvals
	if amountsActive {
		currTallyForCurrentIdsAndTimes := precomputedCurrTally
		if currTallyForCurrentIdsAndTimes == nil {
			currTallyForCurrentIdsAndTimes, err = types.GetBalancesForIds(
				ctx,
				approval.TokenIds,
				approval.OwnershipTimes,
				amountsTrackerDetails.Amounts,
			)
			if err != nil {
				return "", err
			}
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
		maxNumTransfersTrackerDetails.NumTransfers = maxNumTransfersTrackerDetails.NumTransfers.Add(oneUint)
		if maxNumTransfers.GT(zeroUint) && maxNumTransfersTrackerDetails.NumTransfers.GT(maxNumTransfers) {
			detErrMsg := fmt.Sprintf("exceeded max transfers allowed - %s", maxNumTransfers.String())
			return detErrMsg, sdkerrors.Wrap(ErrDisallowedTransfer, detErrMsg)
		}
	}

	// Handle event emission and store updates only for active trackers
	if needToFetchApprovalTrackerDetails {
		isSameId := amountsActive && maxNumActive && amountsTrackerId == maxNumTransfersTrackerId
		if isSameId {
			mergedTracker := amountsTrackerDetails
			mergedTracker.NumTransfers = maxNumTransfersTrackerDetails.NumTransfers
			if maxNumTransfersTrackerDetails.LastUpdatedAt.GT(mergedTracker.LastUpdatedAt) {
				mergedTracker.LastUpdatedAt = maxNumTransfersTrackerDetails.LastUpdatedAt
			}
			if maxNumTransfersTrackerDetails.HasChargedInterval && !maxNumTransfersTrackerDetails.LastChargedInterval.IsNil() {
				if !mergedTracker.HasChargedInterval ||
					mergedTracker.LastChargedInterval.IsNil() ||
					maxNumTransfersTrackerDetails.LastChargedInterval.GT(mergedTracker.LastChargedInterval) {
					mergedTracker.LastChargedInterval = maxNumTransfersTrackerDetails.LastChargedInterval
					mergedTracker.HasChargedInterval = true
				}
			}

			amountsStr, err := marshalBalancesJSON(mergedTracker.Amounts)
			if err != nil {
				return "", err
			}
			numTransfersStr, err := marshalUintJSON(mergedTracker.NumTransfers)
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
				amountsStr, err := marshalBalancesJSON(amountsTrackerDetails.Amounts)
				if err != nil {
					return "", err
				}
				amountsNumTransfersStr, err := marshalUintJSON(amountsTrackerDetails.NumTransfers)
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
				maxNumTransfersAmountsStr, err := marshalBalancesJSON(maxNumTransfersTrackerDetails.Amounts)
				if err != nil {
					return "", err
				}
				numTransfersStr, err := marshalUintJSON(maxNumTransfersTrackerDetails.NumTransfers)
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
				var err error
				predeterminedBalances, err = types.IncrementBalances(
					ctx,
					approvalCriteria.PredeterminedBalances.IncrementedBalances,
					numIncrements,
					precalculationOptions,
					collection,
				)
				if err != nil {
					return []*types.Balance{}, err
				}
			}

			// Apply scaling multiplier if provided in precalculation options
			if precalculationOptions != nil &&
				!precalculationOptions.ScalingMultiplier.IsNil() &&
				precalculationOptions.ScalingMultiplier.GT(zeroUint) {
				// Verify scaling is enabled on this approval
				if approvalCriteria.PredeterminedBalances.IncrementedBalances == nil ||
					!approvalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling {
					return []*types.Balance{}, sdkerrors.Wrapf(ErrDisallowedTransfer,
						"scalingMultiplier provided but allowAmountScaling is not enabled on approval %s", precalculationId)
				}

				// Enforce maxScalingMultiplier cap
				maxMul := approvalCriteria.PredeterminedBalances.IncrementedBalances.MaxScalingMultiplier
				if maxMul.IsNil() || isUintZero(maxMul) {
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
