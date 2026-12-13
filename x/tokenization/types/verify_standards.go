package types

import (
	"fmt"
	"sort"
	"strings"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
)

// Canonical on-chain verifiable standard names (ADR-verified-standards.md).
// No standards are consolidated, merged, renamed, or retired.
const (
	StandardAddressList      = "Address List"
	StandardAgentWallet      = "Agent Wallet"
	StandardBounty           = "Bounty"
	StandardCrowdfund        = "Crowdfund"
	StandardFungibleTokens   = "Fungible Tokens"
	StandardNFTs             = "NFTs"
	StandardNonTransferable  = "Non-Transferable"
	StandardPaymentRequestV2 = "PaymentRequestV2"
	StandardSmartToken       = "Smart Token"
	StandardSpendableCredit  = "Spendable Credit"
	StandardSubscriptions    = "Subscriptions"
	StandardVault            = "Vault"
)

// CanonicalVerifiableStandards is the deterministic, alphabetically sorted list
// of all 12 on-chain verifiable standards defined in ADR-verified-standards.md.
var CanonicalVerifiableStandards = []string{
	StandardAddressList,
	StandardAgentWallet,
	StandardBounty,
	StandardCrowdfund,
	StandardFungibleTokens,
	StandardNFTs,
	StandardNonTransferable,
	StandardPaymentRequestV2,
	StandardSmartToken,
	StandardSpendableCredit,
	StandardSubscriptions,
	StandardVault,
}

// StandardViolation describes a single structural invariant failure for a standard.
type StandardViolation struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

var (
	uintOne       = sdkmath.NewUint(1)
	uintMaxUint64 = sdkmath.NewUint(MaxUint64Value)
)

// VerifyAllStandards evaluates all 12 CanonicalVerifiableStandards deterministically
// against the on-chain structural fields of collection, completely ignoring untrusted
// user-supplied collection.Standards. Returns every standard whose predicate passes
// with zero violations, in deterministic sorted order (or nil if none pass).
func VerifyAllStandards(collection *TokenCollection) []string {
	if collection == nil {
		return nil
	}

	var verified []string
	for _, std := range CanonicalVerifiableStandards {
		if len(VerifyStandard(collection, std)) == 0 {
			verified = append(verified, std)
		}
	}
	return verified
}

// VerifyStandard checks whether collection satisfies all on-chain structural invariants
// for a single canonical standard. Returns nil/empty slice when verified with zero
// violations, or a deterministic slice of StandardViolation entries otherwise.
//
// This function is pure, consensus-deterministic, nil-safe, and performs zero store reads.
func VerifyStandard(collection *TokenCollection, standard string) []StandardViolation {
	if collection == nil {
		return []StandardViolation{{
			Code:    "COLLECTION_NIL",
			Message: "collection cannot be nil",
		}}
	}

	switch standard {
	case StandardAddressList:
		return verifyAddressList(collection)
	case StandardAgentWallet:
		return verifyAgentWallet(collection)
	case StandardBounty:
		return verifyBounty(collection)
	case StandardCrowdfund:
		return verifyCrowdfund(collection)
	case StandardFungibleTokens:
		return verifyFungibleTokens(collection)
	case StandardNFTs:
		return verifyNFTs(collection)
	case StandardNonTransferable:
		return verifyNonTransferable(collection)
	case StandardPaymentRequestV2:
		return verifyPaymentRequestV2(collection)
	case StandardSmartToken:
		return verifySmartToken(collection)
	case StandardSpendableCredit:
		return verifySpendableCredit(collection)
	case StandardSubscriptions:
		return verifySubscriptions(collection)
	case StandardVault:
		return verifyVault(collection)
	default:
		return []StandardViolation{{
			Code:    "UNKNOWN_STANDARD",
			Message: fmt.Sprintf("standard %q is not a recognized canonical verifiable standard", standard),
		}}
	}
}

// ---------------------------------------------------------------------------
// 1. Address List
// ---------------------------------------------------------------------------
// Required: ValidTokenIds non-empty; at least one active approval scoped to a
// concrete non-wildcard address list ID (FromListId, ToListId, or InitiatedByListId
// not in All, AllWithMint, AllWithoutMint, None, Mint, or their negated wildcards).
func verifyAddressList(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	hasScopedApproval := false
	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if isConcreteAddressListId(a.FromListId) ||
			isConcreteAddressListId(a.ToListId) ||
			isConcreteAddressListId(a.InitiatedByListId) {
			hasScopedApproval = true
			break
		}
	}
	if !hasScopedApproval {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_NO_SCOPED_APPROVAL",
			Message: "at least one active collection approval must be scoped to a concrete non-wildcard address list ID",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 2. Agent Wallet
// ---------------------------------------------------------------------------
// Required: Has valid CosmosCoinBackedPath or escrow-funded CoinTransfers
// (OverrideFromWithApproverAddress); every spending/backed approval has a bounded
// cap (MaxNumTransfers, ApprovalAmounts, or finite TransferTimes);
// NoForcefulPostMintTransfers or frozen canUpdateCollectionApprovals.
func verifyAgentWallet(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	backedPathValid := hasValidBackedPath(c)
	backingAddr := ""
	if backedPathValid {
		backingAddr = c.Invariants.CosmosCoinBackedPath.Address
	}

	hasEscrowFunding := false
	hasSpendingOrBackedApproval := false
	hasUnboundedSpending := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}

		isEscrowSpend := hasEscrowFundedCoinTransfer(a.ApprovalCriteria)
		if isEscrowSpend {
			hasEscrowFunding = true
		}

		isBackedApproval := (a.ApprovalCriteria != nil && a.ApprovalCriteria.AllowBackedMinting) ||
			(backingAddr != "" && (a.FromListId == backingAddr || a.ToListId == backingAddr))

		if isEscrowSpend || isBackedApproval {
			hasSpendingOrBackedApproval = true
			if !isApprovalBounded(a) {
				hasUnboundedSpending = true
			}
		}
	}

	if !backedPathValid && !hasEscrowFunding {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_MISSING_FUNDING_SOURCE",
			Message: "must define a valid cosmosCoinBackedPath or an escrow-funded coinTransfer (overrideFromWithApproverAddress)",
		})
	}

	if !hasSpendingOrBackedApproval {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_MISSING_SPENDING_APPROVAL",
			Message: "must define at least one active spending or backed approval",
		})
	} else if hasUnboundedSpending {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_UNBOUNDED_SPENDING",
			Message: "every spending or backed approval must have a bounded cap (maxNumTransfers, approvalAmounts, or finite transferTimes)",
		})
	}

	noForceful := c.Invariants != nil && c.Invariants.NoForcefulPostMintTransfers
	if !noForceful && !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_UNPROTECTED_TERMS",
			Message: "must set invariants.noForcefulPostMintTransfers or permanently freeze canUpdateCollectionApprovals",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 3. Bounty
// ---------------------------------------------------------------------------
// Required: At least two active outcome approvals sharing a terminal mutual-exclusion
// latch (MaxNumTransfers.OverallMaxNumTransfers == 1, identical non-empty
// AmountTrackerId, and ResetTimeIntervals unset/zero); escrow payout via
// CoinTransfers (OverrideFromWithApproverAddress); frozen canUpdateCollectionApprovals.
func verifyBounty(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	type trackerGroup struct {
		count          int
		hasEscrowPay   bool
		hasResettingOp bool
	}

	// Track groups deterministically using slice + index map.
	groupIndex := make(map[string]int)
	var groups []trackerGroup
	sawResettingLatch := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || a.ApprovalCriteria == nil || a.ApprovalCriteria.MaxNumTransfers == nil {
			continue
		}
		mnt := a.ApprovalCriteria.MaxNumTransfers
		if !uintEquals(mnt.OverallMaxNumTransfers, 1) || mnt.AmountTrackerId == "" {
			continue
		}
		if isResetTimeIntervalsActive(mnt.ResetTimeIntervals) {
			sawResettingLatch = true
			idx, ok := groupIndex[mnt.AmountTrackerId]
			if ok {
				groups[idx].hasResettingOp = true
			} else {
				groupIndex[mnt.AmountTrackerId] = len(groups)
				groups = append(groups, trackerGroup{hasResettingOp: true})
			}
			continue
		}

		idx, ok := groupIndex[mnt.AmountTrackerId]
		if !ok {
			idx = len(groups)
			groupIndex[mnt.AmountTrackerId] = idx
			groups = append(groups, trackerGroup{})
		}
		groups[idx].count++
		if hasEscrowFundedCoinTransfer(a.ApprovalCriteria) {
			groups[idx].hasEscrowPay = true
		}
	}

	hasMutualExclusion := false
	hasEscrowPayoutInGroup := false
	for _, g := range groups {
		if g.count >= 2 && !g.hasResettingOp {
			hasMutualExclusion = true
			if g.hasEscrowPay {
				hasEscrowPayoutInGroup = true
			}
		}
	}

	if sawResettingLatch && !hasMutualExclusion {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_RESETTING_LATCH",
			Message: "mutual-exclusion latch must not set active resetTimeIntervals",
		})
	}
	if !hasMutualExclusion {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_MISSING_MUTUAL_EXCLUSION",
			Message: "must have at least two active outcome approvals sharing a terminal single-use latch (overallMaxNumTransfers == 1, same non-empty amountTrackerId, no resetTimeIntervals)",
		})
	}
	if !hasEscrowPayoutInGroup {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_MISSING_ESCROW_PAYOUT",
			Message: "at least one mutually-exclusive outcome approval must disburse escrow funds via coinTransfers (overrideFromWithApproverAddress)",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 4. Crowdfund
// ---------------------------------------------------------------------------
// Required: Contribution approval (FromListId == "Mint", CoinTransfers to escrow,
// finite deadline TransferTimes.End < MaxUint64); escrow release/refund approval
// (OverrideFromWithApproverAddress); frozen canUpdateCollectionApprovals.
func verifyCrowdfund(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	hasContributionWithCoins := false
	hasFiniteContribution := false
	hasEscrowReleaseOrRefund := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}

		if a.FromListId == MintAddress && hasInboundEscrowCoinTransfer(a.ApprovalCriteria) {
			hasContributionWithCoins = true
			if hasFiniteTransferTimes(a.TransferTimes) {
				hasFiniteContribution = true
			}
		}

		if hasEscrowFundedCoinTransfer(a.ApprovalCriteria) {
			hasEscrowReleaseOrRefund = true
		}
	}

	if !hasContributionWithCoins {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_MISSING_CONTRIBUTION_APPROVAL",
			Message: "must have an active contribution approval (fromListId == \"Mint\" with coinTransfers funding escrow)",
		})
	} else if !hasFiniteContribution {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_INFINITE_WINDOW",
			Message: "contribution approval must have a finite deadline (all transferTimes.end < MaxUint64)",
		})
	}

	if !hasEscrowReleaseOrRefund {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_MISSING_RELEASE_OR_REFUND",
			Message: "must have an active escrow release or refund approval using coinTransfers with overrideFromWithApproverAddress",
		})
	}

	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 5. Fungible Tokens
// ---------------------------------------------------------------------------
// Required: Single fungible token ID (len(ValidTokenIds) == 1 && Start == End);
// Invariants.NoCustomOwnershipTimes == true; MaxSupplyPerId == 0 || MaxSupplyPerId > 1.
func verifyFungibleTokens(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if len(c.ValidTokenIds) != 1 ||
		!rangeIsValid(c.ValidTokenIds[0]) ||
		!uintIsPositive(c.ValidTokenIds[0].Start) ||
		!c.ValidTokenIds[0].Start.Equal(c.ValidTokenIds[0].End) {
		violations = append(violations, StandardViolation{
			Code:    "FUNGIBLE_NOT_SINGLE_TOKEN_ID",
			Message: "validTokenIds must contain exactly one single-ID range (start == end >= 1)",
		})
	}

	if c.Invariants == nil || !c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "FUNGIBLE_CUSTOM_OWNERSHIP_TIMES_ENABLED",
			Message: "invariants.noCustomOwnershipTimes must be true",
		})
	}

	if c.Invariants != nil && uintEquals(c.Invariants.MaxSupplyPerId, 1) {
		violations = append(violations, StandardViolation{
			Code:    "FUNGIBLE_MAX_SUPPLY_IS_ONE",
			Message: "invariants.maxSupplyPerId must be 0 (unlimited) or > 1 for fungible tokens",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 6. NFTs
// ---------------------------------------------------------------------------
// Required: ValidTokenIds non-empty; Invariants.MaxSupplyPerId == 1;
// Invariants.NoCustomOwnershipTimes == true.
func verifyNFTs(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "NFTS_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants == nil || !uintEquals(c.Invariants.MaxSupplyPerId, 1) {
		violations = append(violations, StandardViolation{
			Code:    "NFTS_INVALID_MAX_SUPPLY",
			Message: "invariants.maxSupplyPerId must equal 1 for NFTs",
		})
	}

	if c.Invariants == nil || !c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "NFTS_CUSTOM_OWNERSHIP_TIMES_ENABLED",
			Message: "invariants.noCustomOwnershipTimes must be true for NFTs",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 7. Non-Transferable
// ---------------------------------------------------------------------------
// Required: No post-mint peer-to-peer collection approval (FromListId != "Mint"
// with active ranges), except optional legitimate burn paths (holder-initiated
// transfers exclusively to a designated unspendable burn address);
// canUpdateCollectionApprovals permanently forbids updating post-mint approvals
// across [1, MaxUint64].
func verifyNonTransferable(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if a.FromListId == MintAddress {
			continue
		}
		if isLegitimateBurnApproval(a) {
			continue
		}
		violations = append(violations, StandardViolation{
			Code:    "NON_TRANSFERABLE_POST_MINT_APPROVAL",
			Message: fmt.Sprintf("approval %q allows post-mint transfers (fromListId=%q, toListId=%q)", a.ApprovalId, a.FromListId, a.ToListId),
		})
		break
	}

	if !isPostMintApprovalsFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "NON_TRANSFERABLE_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating post-mint approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 8. PaymentRequestV2
// ---------------------------------------------------------------------------
// Required: At least one approval with non-empty CoinTransfers; either a single-use
// bound (MaxNumTransfers.OverallMaxNumTransfers == 1 with ResetTimeIntervals
// unset/zero, or AutoDeletionOptions.AfterOneUse) OR a bounded cumulative
// partial-payment cap (ApprovalAmounts.OverallApprovalAmount > 0 with
// ResetTimeIntervals unset/zero, matching ADR-approval-ergonomics.md);
// frozen canUpdateCollectionApprovals.
func verifyPaymentRequestV2(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	hasCoinTransferApproval := false
	hasResettingCap := false
	hasUnboundedCoinTransfer := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || !hasAnyPositiveCoinTransfer(a.ApprovalCriteria) {
			continue
		}
		hasCoinTransferApproval = true

		crit := a.ApprovalCriteria
		afterOneUse := crit.AutoDeletionOptions != nil && crit.AutoDeletionOptions.AfterOneUse

		singleUseLatch := false
		if crit.MaxNumTransfers != nil && uintEquals(crit.MaxNumTransfers.OverallMaxNumTransfers, 1) {
			if isResetTimeIntervalsActive(crit.MaxNumTransfers.ResetTimeIntervals) {
				hasResettingCap = true
			} else {
				singleUseLatch = true
			}
		}

		cumulativeCap := false
		if crit.ApprovalAmounts != nil && uintIsPositive(crit.ApprovalAmounts.OverallApprovalAmount) {
			if isResetTimeIntervalsActive(crit.ApprovalAmounts.ResetTimeIntervals) {
				hasResettingCap = true
			} else {
				cumulativeCap = true
			}
		}

		if !afterOneUse && !singleUseLatch && !cumulativeCap {
			hasUnboundedCoinTransfer = true
		}
	}

	if !hasCoinTransferApproval {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_MISSING_COIN_TRANSFERS",
			Message: "must have at least one active approval with non-empty positive coinTransfers",
		})
	}
	if hasResettingCap && hasUnboundedCoinTransfer {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_RESETTING_CAP",
			Message: "payment cap or single-use latch must not set active resetTimeIntervals",
		})
	}
	if hasUnboundedCoinTransfer {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_UNBOUNDED_PAYMENT",
			Message: "every coin-transfer payment approval must have a single-use bound (overallMaxNumTransfers == 1 or afterOneUse) or a non-resetting overallApprovalAmount cap",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 9. Smart Token
// ---------------------------------------------------------------------------
// Required: Valid Invariants.CosmosCoinBackedPath (non-empty address + conversion);
// at least one active approval with AllowBackedMinting && MustPrioritize matching
// backing address; no unbacked FromListId == "Mint" (or Mint-matching) approval.
func verifySmartToken(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasValidBackedPath(c) {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_MISSING_BACKED_PATH",
			Message: "invariants.cosmosCoinBackedPath must specify a non-empty address and valid conversion",
		})
		return violations
	}

	backingAddr := c.Invariants.CosmosCoinBackedPath.Address
	hasBackedApproval := false
	hasUnbackedMint := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdMayIncludeMint(a.FromListId) {
			hasUnbackedMint = true
		}
		if a.ApprovalCriteria != nil &&
			a.ApprovalCriteria.AllowBackedMinting &&
			a.ApprovalCriteria.MustPrioritize &&
			(a.FromListId == backingAddr || a.ToListId == backingAddr) {
			hasBackedApproval = true
		}
	}

	if !hasBackedApproval {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_MISSING_BACKED_APPROVAL",
			Message: "must have at least one active approval with allowBackedMinting && mustPrioritize matching the backing address",
		})
	}
	if hasUnbackedMint {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_UNBACKED_MINT_APPROVAL",
			Message: "must not have any active unbacked Mint approval",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 10. Spendable Credit
// ---------------------------------------------------------------------------
// Required: NoCustomOwnershipTimes == true; issue/mint approval (FromListId == "Mint"
// with CoinTransfers, AllowAmountScaling, or ApprovalAmounts) and redemption/spend
// approval (FromListId != "Mint" or backed path); NoForcefulPostMintTransfers == true;
// frozen canUpdateCollectionApprovals.
func verifySpendableCredit(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.Invariants == nil || !c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_CUSTOM_OWNERSHIP_TIMES_ENABLED",
			Message: "invariants.noCustomOwnershipTimes must be true",
		})
	}

	if c.Invariants == nil || !c.Invariants.NoForcefulPostMintTransfers {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_FORCEFUL_TRANSFERS_ALLOWED",
			Message: "invariants.noForcefulPostMintTransfers must be true",
		})
	}

	hasIssueApproval := false
	hasRedemptionApproval := hasValidBackedPath(c)

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if a.FromListId == MintAddress {
			if a.ApprovalCriteria != nil {
				hasCoins := hasAnyPositiveCoinTransfer(a.ApprovalCriteria)
				hasScaling := a.ApprovalCriteria.PredeterminedBalances != nil &&
					a.ApprovalCriteria.PredeterminedBalances.IncrementedBalances != nil &&
					a.ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling
				hasAmounts := hasBoundedApprovalAmounts(a.ApprovalCriteria)
				if hasCoins || hasScaling || hasAmounts {
					hasIssueApproval = true
				}
			}
		} else {
			hasRedemptionApproval = true
		}
	}

	if !hasIssueApproval {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_MISSING_ISSUE_APPROVAL",
			Message: "must have an active mint/issue approval (fromListId == \"Mint\" with coinTransfers, allowAmountScaling, or approvalAmounts)",
		})
	}
	if !hasRedemptionApproval {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_MISSING_REDEMPTION_APPROVAL",
			Message: "must have an active redemption/spend approval (fromListId != \"Mint\") or valid cosmosCoinBackedPath",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 11. Subscriptions
// ---------------------------------------------------------------------------
// Required: ValidTokenIds non-empty; NoCustomOwnershipTimes == false; at least
// one active approval with PredeterminedBalances.IncrementedBalances setting
// DurationFromTimestamp > 0 or active RecurringOwnershipTimes (IntervalLength > 0).
func verifySubscriptions(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants != nil && c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_CUSTOM_OWNERSHIP_TIMES_DISABLED",
			Message: "invariants.noCustomOwnershipTimes must be false for subscriptions",
		})
	}

	hasDurationOrRecurring := false
	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) ||
			a.ApprovalCriteria == nil ||
			a.ApprovalCriteria.PredeterminedBalances == nil ||
			a.ApprovalCriteria.PredeterminedBalances.IncrementedBalances == nil {
			continue
		}
		inc := a.ApprovalCriteria.PredeterminedBalances.IncrementedBalances
		if uintIsPositive(inc.DurationFromTimestamp) ||
			(inc.RecurringOwnershipTimes != nil && uintIsPositive(inc.RecurringOwnershipTimes.IntervalLength)) {
			hasDurationOrRecurring = true
			break
		}
	}
	if !hasDurationOrRecurring {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_MISSING_DURATION",
			Message: "must have at least one active approval with durationFromTimestamp > 0 or recurringOwnershipTimes.intervalLength > 0",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 12. Vault
// ---------------------------------------------------------------------------
// Required: Valid CosmosCoinBackedPath; both deposit (FromListId == backingAddr)
// and withdrawal (ToListId == backingAddr) approvals with AllowBackedMinting &&
// MustPrioritize; no unbacked Mint approval; NoForcefulPostMintTransfers == true;
// frozen canUpdateCollectionApprovals.
func verifyVault(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	backingAddr := ""
	if !hasValidBackedPath(c) {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_MISSING_BACKED_PATH",
			Message: "invariants.cosmosCoinBackedPath must specify a non-empty address and valid conversion",
		})
	} else {
		backingAddr = c.Invariants.CosmosCoinBackedPath.Address
	}

	hasDeposit := false
	hasWithdrawal := false
	hasUnbackedMint := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdMayIncludeMint(a.FromListId) {
			hasUnbackedMint = true
		}
		if backingAddr != "" &&
			a.ApprovalCriteria != nil &&
			a.ApprovalCriteria.AllowBackedMinting &&
			a.ApprovalCriteria.MustPrioritize {
			if a.FromListId == backingAddr {
				hasDeposit = true
			}
			if a.ToListId == backingAddr {
				hasWithdrawal = true
			}
		}
	}

	if backingAddr != "" && !hasDeposit {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_MISSING_DEPOSIT_APPROVAL",
			Message: "must have an active deposit approval (fromListId == backing address, allowBackedMinting && mustPrioritize)",
		})
	}
	if backingAddr != "" && !hasWithdrawal {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_MISSING_WITHDRAWAL_APPROVAL",
			Message: "must have an active withdrawal approval (toListId == backing address, allowBackedMinting && mustPrioritize)",
		})
	}
	if hasUnbackedMint {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_UNBACKED_MINT_APPROVAL",
			Message: "vault must not have any active unbacked Mint approval",
		})
	}
	if c.Invariants == nil || !c.Invariants.NoForcefulPostMintTransfers {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_FORCEFUL_TRANSFERS_ALLOWED",
			Message: "invariants.noForcefulPostMintTransfers must be true",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// Nil-Safe Structural Helper Primitives
// ---------------------------------------------------------------------------

func uintIsPositive(u Uint) bool {
	return !u.IsNil() && !u.IsZero()
}

func uintEquals(u Uint, v uint64) bool {
	return !u.IsNil() && u.Equal(sdkmath.NewUint(v))
}

func rangeIsValid(r *UintRange) bool {
	return r != nil && !r.Start.IsNil() && !r.End.IsNil() && r.Start.LTE(r.End)
}

func hasNonEmptyValidRanges(ranges []*UintRange) bool {
	for _, r := range ranges {
		if rangeIsValid(r) && uintIsPositive(r.End) {
			return true
		}
	}
	return false
}

func hasFiniteTransferTimes(ranges []*UintRange) bool {
	if !hasNonEmptyValidRanges(ranges) {
		return false
	}
	for _, r := range ranges {
		if !rangeIsValid(r) {
			return false
		}
		if r.End.GTE(uintMaxUint64) {
			return false
		}
	}
	return true
}

// rangesCoverFullTime returns true iff the union of valid ranges covers [1, MaxUint64].
func rangesCoverFullTime(ranges []*UintRange) bool {
	if len(ranges) == 0 {
		return false
	}

	// Fast path for the common single full-range case.
	for _, r := range ranges {
		if rangeIsValid(r) && r.Start.LTE(uintOne) && r.End.GTE(uintMaxUint64) {
			return true
		}
	}

	type interval struct {
		start Uint
		end   Uint
	}
	valid := make([]interval, 0, len(ranges))
	for _, r := range ranges {
		if !rangeIsValid(r) || r.End.LT(uintOne) {
			continue
		}
		start := r.Start
		if start.LT(uintOne) {
			start = uintOne
		}
		end := r.End
		if end.GT(uintMaxUint64) {
			end = uintMaxUint64
		}
		valid = append(valid, interval{start: start, end: end})
	}
	if len(valid) == 0 {
		return false
	}

	sort.Slice(valid, func(i, j int) bool {
		if valid[i].start.Equal(valid[j].start) {
			return valid[i].end.LT(valid[j].end)
		}
		return valid[i].start.LT(valid[j].start)
	})

	if valid[0].start.GT(uintOne) {
		return false
	}
	covered := valid[0].end
	if covered.GTE(uintMaxUint64) {
		return true
	}

	for i := 1; i < len(valid); i++ {
		// Safe adjacency check: covered < MaxUint64 here, so covered+1 cannot overflow uint64.
		if valid[i].start.GT(covered.AddUint64(1)) {
			return false
		}
		if valid[i].end.GT(covered) {
			covered = valid[i].end
			if covered.GTE(uintMaxUint64) {
				return true
			}
		}
	}
	return covered.GTE(uintMaxUint64)
}

func listIdIsEmptyOrNone(id string) bool {
	switch id {
	case "", "None", "!All", "!(All)", "!AllWithMint", "!(AllWithMint)":
		return true
	default:
		return false
	}
}

func listIdMatchesAll(id string) bool {
	switch id {
	case "All", "AllWithMint", "!None", "!(None)":
		return true
	default:
		return false
	}
}

func listIdMatchesAllPostMint(id string) bool {
	if listIdMatchesAll(id) {
		return true
	}
	switch id {
	case "AllWithoutMint", "!Mint", "!(Mint)":
		return true
	default:
		return false
	}
}

func isConcreteAddressListId(id string) bool {
	if id == "" {
		return false
	}
	switch id {
	case "All", "AllWithMint", "AllWithoutMint", "None", "Mint",
		"!Mint", "!(Mint)", "!All", "!(All)", "!AllWithMint", "!(AllWithMint)",
		"!None", "!(None)":
		return false
	default:
		return true
	}
}

// listIdMayIncludeMint returns true when id syntactically matches the "Mint" address.
func listIdMayIncludeMint(id string) bool {
	if id == "" || listIdIsEmptyOrNone(id) {
		return false
	}
	if id == MintAddress || listIdMatchesAll(id) {
		return true
	}
	if id == "AllWithoutMint" || id == "!Mint" || id == "!(Mint)" {
		return false
	}

	// AllWithout<addr1>:<addr2>... excludes listed addresses; includes Mint unless Mint is excluded.
	if strings.HasPrefix(id, "AllWithout") {
		excluded := strings.Split(id[len("AllWithout"):], ":")
		for _, ex := range excluded {
			if ex == MintAddress {
				return false
			}
		}
		return true
	}

	// Negated list !X or !(X): includes Mint unless X is Mint or includes Mint.
	if strings.HasPrefix(id, "!") {
		inner := id[1:]
		if strings.HasPrefix(inner, "(") && strings.HasSuffix(inner, ")") {
			inner = inner[1 : len(inner)-1]
		}
		if inner == MintAddress || listIdMatchesAll(inner) {
			return false
		}
		for _, part := range strings.Split(inner, ":") {
			if part == MintAddress {
				return false
			}
		}
		return true
	}

	// Inline colon-separated address list: check whether Mint appears.
	for _, part := range strings.Split(id, ":") {
		if part == MintAddress {
			return true
		}
	}
	return false
}

func isApprovalActive(a *CollectionApproval) bool {
	if a == nil {
		return false
	}
	if listIdIsEmptyOrNone(a.FromListId) ||
		listIdIsEmptyOrNone(a.ToListId) ||
		listIdIsEmptyOrNone(a.InitiatedByListId) {
		return false
	}
	return hasNonEmptyValidRanges(a.TransferTimes) &&
		hasNonEmptyValidRanges(a.TokenIds) &&
		hasNonEmptyValidRanges(a.OwnershipTimes)
}

func hasPositiveCoins(coins []*sdk.Coin) bool {
	for _, coin := range coins {
		if coin != nil && coin.Denom != "" && !coin.Amount.IsNil() && coin.Amount.IsPositive() {
			return true
		}
	}
	return false
}

func hasAnyPositiveCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func hasEscrowFundedCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && ct.OverrideFromWithApproverAddress && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func hasInboundEscrowCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && !ct.OverrideFromWithApproverAddress && ct.To != "" && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func isResetTimeIntervalsActive(r *ResetTimeIntervals) bool {
	return r != nil && uintIsPositive(r.IntervalLength)
}

func hasBoundedMaxNumTransfers(c *ApprovalCriteria) bool {
	if c == nil || c.MaxNumTransfers == nil {
		return false
	}
	m := c.MaxNumTransfers
	return uintIsPositive(m.OverallMaxNumTransfers) ||
		uintIsPositive(m.PerToAddressMaxNumTransfers) ||
		uintIsPositive(m.PerFromAddressMaxNumTransfers) ||
		uintIsPositive(m.PerInitiatedByAddressMaxNumTransfers)
}

func hasBoundedApprovalAmounts(c *ApprovalCriteria) bool {
	if c == nil || c.ApprovalAmounts == nil {
		return false
	}
	aa := c.ApprovalAmounts
	return uintIsPositive(aa.OverallApprovalAmount) ||
		uintIsPositive(aa.PerToAddressApprovalAmount) ||
		uintIsPositive(aa.PerFromAddressApprovalAmount) ||
		uintIsPositive(aa.PerInitiatedByAddressApprovalAmount)
}

func isApprovalBounded(a *CollectionApproval) bool {
	if a == nil {
		return false
	}
	if hasFiniteTransferTimes(a.TransferTimes) {
		return true
	}
	if a.ApprovalCriteria == nil {
		return false
	}
	if a.ApprovalCriteria.AutoDeletionOptions != nil && a.ApprovalCriteria.AutoDeletionOptions.AfterOneUse {
		return true
	}
	return hasBoundedMaxNumTransfers(a.ApprovalCriteria) || hasBoundedApprovalAmounts(a.ApprovalCriteria)
}

func hasValidBackedPath(c *TokenCollection) bool {
	if c == nil || c.Invariants == nil {
		return false
	}
	return isValidBackedPath(c.Invariants.CosmosCoinBackedPath)
}

func isValidBackedPath(p *CosmosCoinBackedPath) bool {
	if p == nil || p.Address == "" || p.Conversion == nil {
		return false
	}
	if p.Conversion.SideA == nil || p.Conversion.SideA.Denom == "" || !uintIsPositive(p.Conversion.SideA.Amount) {
		return false
	}
	for _, b := range p.Conversion.SideB {
		if b != nil &&
			uintIsPositive(b.Amount) &&
			hasNonEmptyValidRanges(b.TokenIds) &&
			hasNonEmptyValidRanges(b.OwnershipTimes) {
			return true
		}
	}
	return false
}

// isUnspendableBurnAddress checks whether toListId is a single canonical bech32
// address encoding a well-known unspendable burn address (20-byte zero address
// 0x0000...0000 or 20-byte dead address 0x0000...0000dEaD).
func isUnspendableBurnAddress(toListId string) bool {
	if toListId == "" || strings.ContainsAny(toListId, ":!()") {
		return false
	}
	if toListId != strings.ToLower(toListId) {
		return false
	}
	_, bz, err := bech32.DecodeAndConvert(toListId)
	if err != nil || len(bz) != 20 {
		return false
	}

	allZero := true
	for _, b := range bz {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return true
	}

	// 0x000000000000000000000000000000000000dEaD
	for i := 0; i < 18; i++ {
		if bz[i] != 0 {
			return false
		}
	}
	return bz[18] == 0xde && bz[19] == 0xad
}

// isLegitimateBurnApproval returns true when a post-mint approval is strictly a
// holder-initiated transfer exclusively to an unspendable burn address without
// overriding outgoing user approvals.
func isLegitimateBurnApproval(a *CollectionApproval) bool {
	if a == nil || a.ApprovalCriteria == nil {
		return false
	}
	if !a.ApprovalCriteria.RequireFromEqualsInitiatedBy {
		return false
	}
	if a.ApprovalCriteria.OverridesFromOutgoingApprovals {
		return false
	}
	return isUnspendableBurnAddress(a.ToListId)
}

func isPermissionFullBlanketRanges(p *CollectionApprovalPermission) bool {
	if p == nil {
		return false
	}
	if p.ApprovalId != "All" {
		return false
	}
	if hasNonEmptyValidRanges(p.PermanentlyPermittedTimes) {
		return false
	}
	return rangesCoverFullTime(p.TransferTimes) &&
		rangesCoverFullTime(p.TokenIds) &&
		rangesCoverFullTime(p.OwnershipTimes) &&
		rangesCoverFullTime(p.PermanentlyForbiddenTimes)
}

// isPostMintApprovalsFrozen returns true iff CanUpdateCollectionApprovals
// permanently forbids updating all post-mint collection approvals across [1, MaxUint64],
// respecting first-match semantics.
func isPostMintApprovalsFrozen(c *TokenCollection) bool {
	if c == nil || c.CollectionPermissions == nil {
		return false
	}
	perms := c.CollectionPermissions.CanUpdateCollectionApprovals
	if len(perms) == 0 {
		return false
	}

	for _, p := range perms {
		if p == nil {
			continue
		}
		// Entries scoped exclusively to FromListId == "Mint" do not match post-mint approvals.
		if p.FromListId == MintAddress {
			continue
		}
		// Under first-match semantics, any earlier post-mint-matching rule that
		// permits updates or leaves any time gap prevents a full freeze.
		if hasNonEmptyValidRanges(p.PermanentlyPermittedTimes) || !rangesCoverFullTime(p.PermanentlyForbiddenTimes) {
			return false
		}
		if isPermissionFullBlanketRanges(p) &&
			listIdMatchesAllPostMint(p.FromListId) &&
			listIdMatchesAllPostMint(p.ToListId) &&
			listIdMatchesAllPostMint(p.InitiatedByListId) {
			return true
		}
	}
	return false
}

// isCollectionApprovalsFullyFrozen returns true iff CanUpdateCollectionApprovals
// permanently forbids updating ALL collection approvals (both Mint and post-mint)
// across [1, MaxUint64], respecting first-match semantics.
func isCollectionApprovalsFullyFrozen(c *TokenCollection) bool {
	if c == nil || c.CollectionPermissions == nil {
		return false
	}
	perms := c.CollectionPermissions.CanUpdateCollectionApprovals
	if len(perms) == 0 {
		return false
	}

	mintCovered := false
	postMintCovered := false

	for _, p := range perms {
		if p == nil {
			continue
		}
		// Under first-match semantics, any rule encountered before full coverage
		// that permits updates or does not forbid [1, MaxUint64] punches a hole.
		if hasNonEmptyValidRanges(p.PermanentlyPermittedTimes) || !rangesCoverFullTime(p.PermanentlyForbiddenTimes) {
			if p.FromListId == MintAddress {
				if !mintCovered {
					return false
				}
				continue
			}
			if !listIdMayIncludeMint(p.FromListId) {
				if !postMintCovered {
					return false
				}
				continue
			}
			return false
		}

		if !isPermissionFullBlanketRanges(p) {
			continue
		}
		if !listIdMatchesAllPostMint(p.ToListId) || !listIdMatchesAllPostMint(p.InitiatedByListId) {
			continue
		}

		if listIdMatchesAll(p.FromListId) {
			mintCovered = true
			postMintCovered = true
		} else if p.FromListId == MintAddress {
			mintCovered = true
		} else if listIdMatchesAllPostMint(p.FromListId) {
			postMintCovered = true
		}

		if mintCovered && postMintCovered {
			return true
		}
	}
	return mintCovered && postMintCovered
}
