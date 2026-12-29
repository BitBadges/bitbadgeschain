package types

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
)

// Canonical on-chain verifiable standard names covering 100% of structurally
// verifiable standards across bitbadgesjs (`verify-standards.ts` + core
// protocol validators), bb-standards (indexer-rs), and ADR-verified-standards.md.
// No standards are consolidated, merged, renamed, or retired.
//
// Note on non-structural tags in bitbadgesjs:
//   - "Quests": JS verifyQuest returns [] (0 structural invariants; escrow can be funded post-create).
//   - "NFTMarketplace": JS verifyTradableNFT checks only untrusted standards tags ("NFTs" + "NFTPricingDenom:*").
//     Because VerifyAllStandards ignores untrusted collection.Standards, NFTs is verified structurally
//     while marketplace display tags remain in collection.Standards.
const (
	StandardAddressList      = "Address List"
	StandardAgentWallet      = "Agent Wallet"
	StandardAuction          = "Auction"
	StandardBounty           = "Bounty"
	StandardCreditToken      = "Credit Token"
	StandardCrowdfund        = "Crowdfund"
	StandardCustom2FA        = "Custom-2FA"
	StandardFungibleTokens   = "Fungible Tokens"
	StandardLiquidityPools   = "Liquidity Pools"
	StandardNFTs             = "NFTs"
	StandardNonTransferable  = "Non-Transferable"
	StandardPaymentLinkV1    = "PaymentLinkV1"
	StandardPaymentRequest   = "PaymentRequest"
	StandardPaymentRequestV2 = "PaymentRequestV2"
	StandardPredictionMarket = "Prediction Market"
	StandardProducts         = "Products"
	StandardSmartToken       = "Smart Token"
	StandardSpendableCredit  = "Spendable Credit"
	StandardSubscriptions    = "Subscriptions"
	StandardVault            = "Vault"
)

// CanonicalVerifiableStandards is the deterministic, alphabetically sorted list
// of all 20 on-chain structurally verifiable standards.
var CanonicalVerifiableStandards = []string{
	StandardAddressList,
	StandardAgentWallet,
	StandardAuction,
	StandardBounty,
	StandardCreditToken,
	StandardCrowdfund,
	StandardCustom2FA,
	StandardFungibleTokens,
	StandardLiquidityPools,
	StandardNFTs,
	StandardNonTransferable,
	StandardPaymentLinkV1,
	StandardPaymentRequest,
	StandardPaymentRequestV2,
	StandardPredictionMarket,
	StandardProducts,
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
	uintTwo       = sdkmath.NewUint(2)
	uintMaxUint64 = sdkmath.NewUint(MaxUint64Value)
)

// VerifyAllStandards evaluates all 20 CanonicalVerifiableStandards deterministically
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
	case StandardAuction:
		return verifyAuction(collection)
	case StandardBounty:
		return verifyBounty(collection)
	case StandardCreditToken:
		return verifyCreditToken(collection)
	case StandardCrowdfund:
		return verifyCrowdfund(collection)
	case StandardCustom2FA:
		return verifyCustom2FA(collection)
	case StandardFungibleTokens:
		return verifyFungibleTokens(collection)
	case StandardLiquidityPools:
		return verifyLiquidityPools(collection)
	case StandardNFTs:
		return verifyNFTs(collection)
	case StandardNonTransferable:
		return verifyNonTransferable(collection)
	case StandardPaymentLinkV1:
		return verifyPaymentLinkV1(collection)
	case StandardPaymentRequest:
		return verifyPaymentRequest(collection)
	case StandardPaymentRequestV2:
		return verifyPaymentRequestV2(collection)
	case StandardPredictionMarket:
		return verifyPredictionMarket(collection)
	case StandardProducts:
		return verifyProducts(collection)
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
// Parity with bitbadgesjs verifyAddressList + buildAddressList:
// Required: validTokenIds == [{1, 1}]; active manager-add approval (FromListId == "Mint",
// ToListId matches All, concrete non-wildcard InitiatedByListId, OverridesFromOutgoingApprovals);
// active manager-remove approval (FromListId != "Mint", ToListId is unspendable burn address,
// concrete non-wildcard InitiatedByListId or FromListId); every active Mint approval sets
// OverridesFromOutgoingApprovals == true.
func verifyAddressList(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
		})
	}

	hasManagerAdd := false
	hasManagerRemove := false
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdIsExactMint(a.FromListId) {
			if a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals {
				hasMintMissingOverride = true
			}
			if a.FromListId == MintAddress && listIdMatchesAll(a.ToListId) && isConcreteAddressListId(a.InitiatedByListId) &&
				a.ApprovalCriteria != nil && a.ApprovalCriteria.OverridesFromOutgoingApprovals {
				hasManagerAdd = true
			}
		} else if isUnspendableBurnAddress(a.ToListId) &&
			(isConcreteAddressListId(a.InitiatedByListId) || isConcreteAddressListId(a.FromListId)) {
			hasManagerRemove = true
		}
	}

	if !hasManagerAdd {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_MISSING_MANAGER_ADD",
			Message: "must have an active manager-add approval (fromListId == \"Mint\", toListId == \"All\", concrete initiatedByListId, overridesFromOutgoingApprovals == true)",
		})
	}
	if !hasManagerRemove {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_MISSING_MANAGER_REMOVE",
			Message: "must have an active manager-remove approval targeting an unspendable burn address scoped to a concrete manager list ID",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "ADDRESS_LIST_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 2. Agent Wallet
// ---------------------------------------------------------------------------
// Required: not archived; has valid CosmosCoinBackedPath or escrow-funded
// CoinTransfers (OverrideFromWithApproverAddress); every spending/backed approval
// has a bounded cap (MaxNumTransfers, ApprovalAmounts, AfterOneUse, or finite
// TransferTimes); frozen canUpdateCollectionApprovals and frozen
// canArchiveCollection.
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

	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_UNPROTECTED_TERMS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_ARCHIVED",
			Message: "agent wallet collections cannot be archived",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "AGENT_WALLET_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 3. Auction
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyAuction + buildAuction + bb-standards eval_auction:
// Required: not archived; validTokenIds == [{1, 1}]; at least one active
// Mint-to-winner approval; every active Mint approval has
// OverridesFromOutgoingApprovals == true, OverridesToIncomingApprovals == false
// (so bidder's incoming bid approval matches), MaxNumTransfers.OverallMaxNumTransfers == 1
// (non-resetting), finite TransferTimes (bid deadline -> accept window, NOT FOREVER),
// non-burn ToListId, no VotingChallenges; single-copy supply enforced via invariants
// (MaxSupplyPerId == 1 and NoCustomOwnershipTimes == true) or a single active Mint
// approval capped to 1 unit of token ID 1; frozen canUpdateCollectionApprovals and
// frozen canArchiveCollection.
func verifyAuction(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
		})
	}

	hasMint := false
	mintApprovalCount := 0
	allMintSingleUnit := true
	hasMissingOverride := false
	hasIncomingOverride := false
	hasInvalidMaxTransfers := false
	hasResettingMaxTransfers := false
	hasForeverWindow := false
	hasBurnTarget := false
	hasVotingChallenges := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || !listIdMayIncludeMint(a.FromListId) {
			continue
		}
		mintApprovalCount++
		if a.FromListId == MintAddress {
			hasMint = true
		}
		if !isSingleUnitMintApproval(c, a) {
			allMintSingleUnit = false
		}

		if isUnspendableBurnAddress(a.ToListId) {
			hasBurnTarget = true
		}

		crit := a.ApprovalCriteria
		if crit == nil || !crit.OverridesFromOutgoingApprovals {
			hasMissingOverride = true
		}
		if crit != nil && crit.OverridesToIncomingApprovals {
			hasIncomingOverride = true
		}
		if crit != nil && len(crit.VotingChallenges) > 0 {
			hasVotingChallenges = true
		}
		if crit == nil || crit.MaxNumTransfers == nil || !uintEquals(crit.MaxNumTransfers.OverallMaxNumTransfers, 1) {
			hasInvalidMaxTransfers = true
		} else if isResetTimeIntervalsActive(crit.MaxNumTransfers.ResetTimeIntervals) {
			hasResettingMaxTransfers = true
		}
		if !hasFiniteTransferTimes(a.TransferTimes) {
			hasForeverWindow = true
		}
	}

	hasCollectionSingleSupply := c.Invariants != nil &&
		uintEquals(c.Invariants.MaxSupplyPerId, 1) &&
		c.Invariants.NoCustomOwnershipTimes
	hasSingleCopySupply := hasCollectionSingleSupply || (hasMint && mintApprovalCount == 1 && allMintSingleUnit)

	if !hasMint {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_MISSING_MINT_APPROVAL",
			Message: "must have at least one active mint-to-winner approval (fromListId == \"Mint\")",
		})
	}
	if !hasSingleCopySupply {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_UNBOUNDED_SUPPLY",
			Message: "auction must enforce single-copy supply via invariants (maxSupplyPerId == 1 and noCustomOwnershipTimes == true) or a single active Mint approval capped to 1 unit of token ID 1",
		})
	}
	if hasMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_MINT_MISSING_OVERRIDE",
			Message: "auction mint-to-winner approval must set overridesFromOutgoingApprovals == true",
		})
	}
	if hasIncomingOverride {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_OVERRIDES_INCOMING",
			Message: "auction mint-to-winner approval must set overridesToIncomingApprovals == false so bidder incoming approvals match",
		})
	}
	if hasInvalidMaxTransfers {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_INVALID_MAX_TRANSFERS",
			Message: "auction mint-to-winner approval must set maxNumTransfers.overallMaxNumTransfers == 1",
		})
	}
	if hasResettingMaxTransfers {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_RESETTING_MAX_TRANSFERS",
			Message: "auction mint-to-winner maxNumTransfers must not set active resetTimeIntervals",
		})
	}
	if hasForeverWindow {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_UNBOUNDED_TRANSFER_WINDOW",
			Message: "auction mint-to-winner transferTimes must be time-bounded (all transferTimes.end < MaxUint64)",
		})
	}
	if hasBurnTarget {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_MINT_TO_BURN",
			Message: "auction mint-to-winner approval must mint to the winning bidder, not an unspendable burn address",
		})
	}
	if hasVotingChallenges {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_HAS_VOTING_CHALLENGES",
			Message: "auction mint-to-winner approval must not use votingChallenges",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_ARCHIVED",
			Message: "auction collections cannot be archived",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "AUCTION_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 4. Bounty
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs validateBountyCollection + ADR-verified-standards.md:
// Required: not archived; validTokenIds == [{1, 1}]; invariants.maxSupplyPerId == 1
// and invariants.noCustomOwnershipTimes == true; at least two active single-use Mint
// outcome approvals (FromListId == "Mint", TokenIds == [{1, 1}],
// MaxNumTransfers.OverallMaxNumTransfers == 1, ResetTimeIntervals unset/zero);
// no other active Mint-capable or escrow-funded approvals outside that outcome group;
// escrow payout via CoinTransfers (OverrideFromWithApproverAddress &&
// !OverrideToWithInitiator && valid payout target); all active Mint approvals have
// OverridesFromOutgoingApprovals == true; frozen canUpdateCollectionApprovals,
// frozen canUpdateValidTokenIds, and frozen canArchiveCollection.
func verifyBounty(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	sawResettingLatch := false
	hasMintMissingOverride := false
	hasInvalidMintTokenIds := false
	hasNonConformingMintApproval := false
	hasNonConformingEscrowApproval := false

	hasMutualExclusionInvariants := isSingleTokenOne(c.ValidTokenIds) &&
		c.Invariants != nil &&
		uintEquals(c.Invariants.MaxSupplyPerId, 1) &&
		c.Invariants.NoCustomOwnershipTimes
	mintSingleUseCount := 0
	mintSingleUseHasEscrow := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		mayIncludeMint := listIdMayIncludeMint(a.FromListId)
		if listIdIsExactMint(a.FromListId) && (a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals) {
			hasMintMissingOverride = true
		}

		isEscrowFunded := hasEscrowFundedCoinTransfer(a.ApprovalCriteria)
		isSingleUseMintOutcome := false
		if mayIncludeMint {
			if a.ApprovalCriteria != nil && a.ApprovalCriteria.MaxNumTransfers != nil &&
				uintEquals(a.ApprovalCriteria.MaxNumTransfers.OverallMaxNumTransfers, 1) {
				if isResetTimeIntervalsActive(a.ApprovalCriteria.MaxNumTransfers.ResetTimeIntervals) {
					sawResettingLatch = true
				} else if a.FromListId == MintAddress {
					if !isSingleTokenOne(a.TokenIds) {
						hasInvalidMintTokenIds = true
					} else {
						isSingleUseMintOutcome = true
						mintSingleUseCount++
						if hasFixedEscrowPayoutCoinTransfer(a.ApprovalCriteria) {
							mintSingleUseHasEscrow = true
						}
					}
				} else {
					hasNonConformingMintApproval = true
				}
			} else {
				hasNonConformingMintApproval = true
			}
		}

		if isEscrowFunded && (!isSingleUseMintOutcome || !allEscrowCoinTransfersAreFixedPayout(a.ApprovalCriteria)) {
			hasNonConformingEscrowApproval = true
		}
	}

	hasMutualExclusion := hasMutualExclusionInvariants && !sawResettingLatch && mintSingleUseCount >= 2
	hasEscrowPayoutInGroup := hasMutualExclusion && mintSingleUseHasEscrow

	if sawResettingLatch && !hasMutualExclusion {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_RESETTING_LATCH",
			Message: "mutual-exclusion latch must not set active resetTimeIntervals",
		})
	}
	if !hasMutualExclusion {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_MISSING_MUTUAL_EXCLUSION",
			Message: "must have at least two active single-use Mint outcome approvals (overallMaxNumTransfers == 1, tokenIds == [{1, 1}], no resetTimeIntervals) with validTokenIds == [{1, 1}], invariants.maxSupplyPerId == 1, and invariants.noCustomOwnershipTimes == true",
		})
	}
	if hasInvalidMintTokenIds {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_OUTCOME_INVALID_TOKEN_IDS",
			Message: "every active Mint outcome approval must scope tokenIds to [{start: 1, end: 1}]",
		})
	}
	if hasNonConformingMintApproval {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_NONCONFORMING_MINT_APPROVAL",
			Message: "every active Mint approval must be a non-resetting single-use outcome approval (fromListId == \"Mint\", overallMaxNumTransfers == 1)",
		})
	}
	if !hasEscrowPayoutInGroup {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_MISSING_ESCROW_PAYOUT",
			Message: "at least one mutually-exclusive outcome approval must disburse escrow funds via coinTransfers (overrideFromWithApproverAddress == true, overrideToWithInitiator == false, valid payout target)",
		})
	}
	if hasNonConformingEscrowApproval {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_NONCONFORMING_ESCROW_APPROVAL",
			Message: "every active escrow-funded approval must be a non-resetting single-use Mint outcome approval with fixed payout targets",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if c.CollectionPermissions == nil || !isTokenIdsPermFrozen(c.CollectionPermissions.CanUpdateValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_UNFROZEN_VALID_TOKEN_IDS",
			Message: "canUpdateValidTokenIds must permanently forbid updating valid token IDs across [1, MaxUint64]",
		})
	}
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_ARCHIVED",
			Message: "bounty collections cannot be archived",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "BOUNTY_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 5. Credit Token
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyCreditToken + buildCreditToken:
// Required: validTokenIds == [{1, 1}]; invariants.noCustomOwnershipTimes == true;
// at least one active credit-mint approval (FromListId == "Mint", non-burn ToListId,
// OverridesFromOutgoingApprovals == true, positive inbound non-escrow CoinTransfers,
// PredeterminedBalances.IncrementedBalances with positive StartBalances); NO active
// peer-to-peer post-mint transfer approvals (only prioritized approvals strictly
// scoped to an actual configured wrapper or backed path address are permitted);
// post-mint approvals permanently frozen.
func verifyCreditToken(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
		})
	}

	if c.Invariants == nil || !c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_CUSTOM_OWNERSHIP_TIMES_ENABLED",
			Message: "invariants.noCustomOwnershipTimes must be true for credit tokens",
		})
	}

	hasCreditMint := false
	hasPeerTransfer := false
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if a.FromListId == MintAddress {
			crit := a.ApprovalCriteria
			if crit == nil || !crit.OverridesFromOutgoingApprovals {
				hasMintMissingOverride = true
			}
			if !isUnspendableBurnAddress(a.ToListId) &&
				crit != nil &&
				crit.OverridesFromOutgoingApprovals &&
				hasInboundNonEscrowCoinTransfer(crit) &&
				hasPositiveIncrementedStartBalances(crit) {
				hasCreditMint = true
			}
		} else {
			if !isScopedSpecialPathApproval(c, a) {
				hasPeerTransfer = true
			}
		}
	}

	if !hasCreditMint {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_MISSING_MINT_APPROVAL",
			Message: "must have at least one active credit mint approval (fromListId == \"Mint\", non-burn toListId, overridesFromOutgoingApprovals, inbound coinTransfers, and positive incremented startBalances)",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}
	if hasPeerTransfer {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_PEER_TRANSFER_APPROVAL",
			Message: "credit tokens must be non-transferable (no peer-to-peer post-mint transfer approvals)",
		})
	}
	if !isPostMintApprovalsFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "CREDIT_TOKEN_UNFROZEN_POST_MINT_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating post-mint approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 6. Crowdfund
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyCrowdfund + buildCrowdfund + ADR-verified-standards.md:
// Required: not archived; validTokenIds == [{1, 2}] (refund + progress tokens);
// at least 4 active approvals (deposit-refund, deposit-progress, success, refund);
// active contribution approval (FromListId == "Mint", CoinTransfers to escrow, finite
// deadline TransferTimes.End < MaxUint64); active escrow release/refund approval
// (OverrideFromWithApproverAddress); every active Mint approval sets
// OverridesFromOutgoingApprovals == true; frozen canUpdateCollectionApprovals and
// frozen canArchiveCollection.
func verifyCrowdfund(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isTwoTokenIds(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 2}] (refund + progress tokens)",
		})
	}

	activeCount := 0
	hasContributionWithCoins := false
	hasFiniteContribution := false
	hasEscrowReleaseOrRefund := false
	hasNonConformingEscrowApproval := false
	hasMintMissingOverride := false
	var maxContributionEnd Uint

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		activeCount++

		if listIdIsExactMint(a.FromListId) {
			if a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals {
				hasMintMissingOverride = true
			}
			if a.FromListId == MintAddress && hasInboundEscrowCoinTransfer(a.ApprovalCriteria, c.MintEscrowAddress) {
				hasContributionWithCoins = true
				if hasFiniteTransferTimes(a.TransferTimes) {
					hasFiniteContribution = true
					for _, r := range a.TransferTimes {
						if rangeIsValid(r) && (maxContributionEnd.IsNil() || r.End.GT(maxContributionEnd)) {
							maxContributionEnd = r.End
						}
					}
				}
			}
		}

		if hasEscrowFundedCoinTransfer(a.ApprovalCriteria) {
			hasEscrowReleaseOrRefund = true
		}
	}

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || !hasEscrowFundedCoinTransfer(a.ApprovalCriteria) {
			continue
		}
		if !isUnspendableBurnAddress(a.ToListId) {
			hasNonConformingEscrowApproval = true
			continue
		}
		if listIdMayIncludeMint(a.FromListId) && (a.FromListId != MintAddress || !isConcreteAddressListId(a.InitiatedByListId)) {
			hasNonConformingEscrowApproval = true
			continue
		}
		if hasFiniteContribution && !maxContributionEnd.IsNil() {
			for _, r := range a.TransferTimes {
				if rangeIsValid(r) && r.Start.LTE(maxContributionEnd) {
					hasNonConformingEscrowApproval = true
					break
				}
			}
		}
	}

	if activeCount < 4 {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_INSUFFICIENT_APPROVALS",
			Message: fmt.Sprintf("crowdfund requires at least 4 active approvals (deposit-refund, deposit-progress, success, refund); found %d", activeCount),
		})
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

	if hasNonConformingEscrowApproval {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_NONCONFORMING_ESCROW_APPROVAL",
			Message: "every active escrow-funded approval must target an unspendable burn address after the contribution deadline (and require a concrete initiator when minting)",
		})
	}

	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}

	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_ARCHIVED",
			Message: "crowdfund collections cannot be archived",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "CROWDFUND_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 7. Custom-2FA
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyCustom2FA + buildCustom2FA:
// Required: validTokenIds non-empty; invariants.disablePoolCreation == true;
// invariants.noCustomOwnershipTimes == false (2FA tokens expire via custom ownership
// times); at least one active approval with autoDeletionOptions.allowPurgeIfExpired == true;
// all active Mint approvals have overridesFromOutgoingApprovals == true.
func verifyCustom2FA(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "CUSTOM_2FA_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants == nil || !c.Invariants.DisablePoolCreation {
		violations = append(violations, StandardViolation{
			Code:    "CUSTOM_2FA_POOL_CREATION_ENABLED",
			Message: "invariants.disablePoolCreation must be true for Custom-2FA tokens",
		})
	}

	if c.Invariants != nil && c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "CUSTOM_2FA_CUSTOM_OWNERSHIP_TIMES_DISABLED",
			Message: "invariants.noCustomOwnershipTimes must be false so 2FA tokens can expire",
		})
	}

	hasPurgeIfExpired := false
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdIsExactMint(a.FromListId) && (a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals) {
			hasMintMissingOverride = true
		}
		if a.ApprovalCriteria != nil &&
			a.ApprovalCriteria.AutoDeletionOptions != nil &&
			a.ApprovalCriteria.AutoDeletionOptions.AllowPurgeIfExpired {
			hasPurgeIfExpired = true
		}
	}

	if !hasPurgeIfExpired {
		violations = append(violations, StandardViolation{
			Code:    "CUSTOM_2FA_MISSING_PURGE_IF_EXPIRED",
			Message: "must have at least one active approval with autoDeletionOptions.allowPurgeIfExpired == true",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "CUSTOM_2FA_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 8. Fungible Tokens
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyFungibleToken + ADR-verified-standards.md:
// Required: validTokenIds == [{1, 1}]; invariants.noCustomOwnershipTimes == true;
// maxSupplyPerId == 0 || maxSupplyPerId > 1; all active Mint approvals have
// overridesFromOutgoingApprovals == true.
func verifyFungibleTokens(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "FUNGIBLE_NOT_SINGLE_TOKEN_ID",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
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

	if hasActiveMintMissingOutgoingOverride(c.CollectionApprovals) {
		violations = append(violations, StandardViolation{
			Code:    "FUNGIBLE_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 9. Liquidity Pools
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyLiquidityPools:
// Required: validTokenIds non-empty; invariants.disablePoolCreation == false (or nil);
// at least one valid alias path configured for DEX trading.
func verifyLiquidityPools(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "LIQUIDITY_POOLS_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants != nil && c.Invariants.DisablePoolCreation {
		violations = append(violations, StandardViolation{
			Code:    "LIQUIDITY_POOLS_DISABLED",
			Message: "invariants.disablePoolCreation must be false for liquidity pool collections",
		})
	}

	if !hasValidAliasPath(c) {
		violations = append(violations, StandardViolation{
			Code:    "LIQUIDITY_POOLS_MISSING_ALIAS_PATH",
			Message: "must have at least one valid alias path configured for DEX trading",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 10. NFTs
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyNFTCollection + ADR-verified-standards.md:
// Required: validTokenIds non-empty; invariants.maxSupplyPerId == 1;
// invariants.noCustomOwnershipTimes == true; all active Mint approvals set
// overridesFromOutgoingApprovals == true.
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

	if hasActiveMintMissingOutgoingOverride(c.CollectionApprovals) {
		violations = append(violations, StandardViolation{
			Code:    "NFTS_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 11. Non-Transferable
// ---------------------------------------------------------------------------
// Required: No post-mint peer-to-peer collection approval (FromListId != "Mint"
// with active ranges), except optional legitimate burn paths (holder-initiated
// transfers exclusively to a designated unspendable burn address without overriding
// outgoing user approvals); canUpdateCollectionApprovals permanently forbids
// updating post-mint approvals across [1, MaxUint64].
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
// 12. PaymentLinkV1
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs validatePaymentRequestV2Collection (kind == "payment-link")
// and bb-standards eval_payment_request_v2:
// Required: not archived; validTokenIds non-empty; invariants lock noCustomOwnershipTimes,
// noForcefulPostMintTransfers, disablePoolCreation, maxSupplyPerId == 0, no backed path;
// no aliasPaths or cosmosCoinWrapperPaths; customData JSON carries paymentRequest v2
// with kind == "payment-link" and >= 1 obligation; frozen canUpdateCollectionApprovals;
// at least one active Mint-to-burn approval and every active approval is a reusable
// fixed-payment link (overridesFrom/To, mustPrioritize, positive inbound non-escrow
// coinTransfers, no overall/per-initiator transfer caps, no approvalAmounts cap,
// no afterOneUse, no allowAmountScaling, no votingChallenges).
func verifyPaymentLinkV1(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_ARCHIVED",
			Message: "payment link collections cannot be archived",
		})
	}

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants == nil ||
		!c.Invariants.NoCustomOwnershipTimes ||
		!c.Invariants.NoForcefulPostMintTransfers ||
		!c.Invariants.DisablePoolCreation ||
		uintIsPositive(c.Invariants.MaxSupplyPerId) ||
		c.Invariants.CosmosCoinBackedPath != nil {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_INVALID_INVARIANTS",
			Message: "invariants must set noCustomOwnershipTimes, noForcefulPostMintTransfers, disablePoolCreation, maxSupplyPerId == 0, and no cosmosCoinBackedPath",
		})
	}

	if len(c.AliasPaths) > 0 || len(c.CosmosCoinWrapperPaths) > 0 {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_HAS_CONVERSION_PATHS",
			Message: "payment link receipts cannot have aliasPaths or cosmosCoinWrapperPaths",
		})
	}

	if !hasPaymentRequestV2CustomDataKind(c.CustomData, "payment-link") {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_INVALID_CUSTOM_DATA",
			Message: "customData must contain paymentRequest v2 terms with kind == \"payment-link\" and at least one obligation",
		})
	}

	hasReusableApproval := false
	hasInvalidApproval := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		crit := a.ApprovalCriteria
		isValidLinkApproval := a.FromListId == MintAddress &&
			isUnspendableBurnAddress(a.ToListId) &&
			crit != nil &&
			crit.OverridesFromOutgoingApprovals &&
			crit.OverridesToIncomingApprovals &&
			crit.MustPrioritize &&
			len(crit.VotingChallenges) == 0 &&
			hasInboundNonEscrowCoinTransfer(crit) &&
			!hasEscrowFundedCoinTransfer(crit) &&
			(crit.AutoDeletionOptions == nil || !crit.AutoDeletionOptions.AfterOneUse) &&
			!hasBoundedMaxNumTransfers(crit) &&
			!hasBoundedApprovalAmounts(crit) &&
			(crit.PredeterminedBalances == nil ||
				crit.PredeterminedBalances.IncrementedBalances == nil ||
				!crit.PredeterminedBalances.IncrementedBalances.AllowAmountScaling)

		if isValidLinkApproval {
			hasReusableApproval = true
		} else {
			hasInvalidApproval = true
		}
	}

	if !hasReusableApproval {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_MISSING_APPROVAL",
			Message: "must have at least one active reusable Mint-to-burn payment-link approval",
		})
	}
	if hasInvalidApproval {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_INVALID_APPROVAL",
			Message: "every active approval must be an unbounded fixed Mint-to-burn payment-link approval with inbound coinTransfers, mustPrioritize, and outgoing/incoming overrides",
		})
	}

	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_LINK_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 13. PaymentRequest (v1)
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs validatePaymentRequestCollection + bb-standards eval_payment_request:
// Required: not archived; validTokenIds == [{1, 1}]; all collection permissions frozen;
// 1 approval (public pay with initiatedByListId == "All") OR 2 approvals (specific-payer
// pay + deny sharing identical concrete initiatedByListId and transferTimes[0].end, with
// mutual exclusion via invariants.maxSupplyPerId == 1 and invariants.noCustomOwnershipTimes == true);
// every approval has FromListId == "Mint", ToListId == unspendable burn address, single
// transferTimes [{1, end >= 1}], overallMaxNumTransfers == 1 (non-resetting),
// overridesFromOutgoingApprovals == true, overridesToIncomingApprovals == true, no
// votingChallenges; exactly 1 approval has exactly 1 inbound non-escrow CoinTransfer
// (overrideFromWithApproverAddress == false, overrideToWithInitiator == false, valid
// payout target To != initiatedByListId, positive coins).
func verifyPaymentRequest(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_ARCHIVED",
			Message: "payment request collections cannot be archived",
		})
	}

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
		})
	}

	if !areAllCollectionPermissionsFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_UNFROZEN_PERMISSIONS",
			Message: "all collection permissions must be permanently frozen across [1, MaxUint64]",
		})
	}

	var active []*CollectionApproval
	for _, a := range c.CollectionApprovals {
		if a != nil {
			active = append(active, a)
		}
	}

	var withCT []*CollectionApproval
	for _, a := range active {
		if a.ApprovalCriteria != nil && len(a.ApprovalCriteria.CoinTransfers) > 0 {
			withCT = append(withCT, a)
		}
	}

	if len(withCT) != 1 {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_INVALID_COIN_TRANSFER_COUNT",
			Message: fmt.Sprintf("expected exactly 1 approval with coinTransfers (pay), found %d", len(withCT)),
		})
		return violations
	}

	pay := withCT[0]
	isPublic := pay.InitiatedByListId == "All"
	expectedCount := 2
	if isPublic {
		expectedCount = 1
	}
	if len(active) != expectedCount {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_INVALID_APPROVAL_COUNT",
			Message: fmt.Sprintf("expected exactly %d approval(s), found %d", expectedCount, len(active)),
		})
		return violations
	}

	for _, a := range active {
		if !isApprovalActive(a) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_INACTIVE_APPROVAL",
				Message: fmt.Sprintf("approval %q must be active", a.ApprovalId),
			})
			continue
		}
		if len(a.TransferTimes) != 1 || !rangeIsValid(a.TransferTimes[0]) ||
			!uintEquals(a.TransferTimes[0].Start, 1) || !uintIsPositive(a.TransferTimes[0].End) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_INVALID_TRANSFER_TIMES",
				Message: fmt.Sprintf("approval %q transferTimes must be a single window starting at 1 with positive end", a.ApprovalId),
			})
		}
		if a.FromListId != MintAddress || !isUnspendableBurnAddress(a.ToListId) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_INVALID_ENDPOINTS",
				Message: fmt.Sprintf("approval %q must have fromListId == \"Mint\" and toListId == burn address", a.ApprovalId),
			})
		}
		crit := a.ApprovalCriteria
		if crit == nil || crit.MaxNumTransfers == nil || !uintEquals(crit.MaxNumTransfers.OverallMaxNumTransfers, 1) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_INVALID_MAX_TRANSFERS",
				Message: fmt.Sprintf("approval %q must set maxNumTransfers.overallMaxNumTransfers == 1", a.ApprovalId),
			})
		} else if isResetTimeIntervalsActive(crit.MaxNumTransfers.ResetTimeIntervals) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_RESETTING_MAX_TRANSFERS",
				Message: fmt.Sprintf("approval %q maxNumTransfers must not reset periodically", a.ApprovalId),
			})
		}
		if crit == nil || !crit.OverridesFromOutgoingApprovals || !crit.OverridesToIncomingApprovals {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_MISSING_OVERRIDES",
				Message: fmt.Sprintf("approval %q must set overridesFromOutgoingApprovals == true and overridesToIncomingApprovals == true", a.ApprovalId),
			})
		}
		if crit != nil && len(crit.VotingChallenges) > 0 {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_HAS_VOTING_CHALLENGES",
				Message: fmt.Sprintf("approval %q must not use votingChallenges", a.ApprovalId),
			})
		}
	}

	// Validate pay coinTransfer invariants
	if len(pay.ApprovalCriteria.CoinTransfers) != 1 {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_V1_INVALID_PAY_COIN_TRANSFERS",
			Message: "pay approval must have exactly 1 coinTransfer",
		})
	} else {
		ct := pay.ApprovalCriteria.CoinTransfers[0]
		if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator ||
			!isValidPayoutTarget(ct.To) || !hasPositiveCoins(ct.Coins) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_INVALID_PAY_COIN_TRANSFER",
				Message: "pay coinTransfer must have overrideFromWithApproverAddress == false, overrideToWithInitiator == false, valid payout target, and positive coins",
			})
		} else if pay.InitiatedByListId != "" && ct.To == pay.InitiatedByListId {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_SELF_PAYMENT",
				Message: "pay approval recipient must not equal payer (initiatedByListId)",
			})
		}
	}

	// Validate specific-payer 2-approval invariants (pay + deny mutual exclusion, shared payer & window)
	if len(active) == 2 {
		hasMutualExclusion := isSingleTokenOne(c.ValidTokenIds) &&
			c.Invariants != nil &&
			uintEquals(c.Invariants.MaxSupplyPerId, 1) &&
			c.Invariants.NoCustomOwnershipTimes
		if !hasMutualExclusion {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_MISSING_MUTUAL_EXCLUSION",
				Message: "pay and deny approvals must enforce mutual exclusion via validTokenIds == [{1, 1}], invariants.maxSupplyPerId == 1, and invariants.noCustomOwnershipTimes == true",
			})
		}
		if active[0].InitiatedByListId != active[1].InitiatedByListId {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_MISMATCHED_PAYER",
				Message: "pay and deny approvals must share the same initiatedByListId",
			})
		}
		if len(active[0].TransferTimes) == 1 && len(active[1].TransferTimes) == 1 &&
			rangeIsValid(active[0].TransferTimes[0]) && rangeIsValid(active[1].TransferTimes[0]) &&
			!active[0].TransferTimes[0].End.Equal(active[1].TransferTimes[0].End) {
			violations = append(violations, StandardViolation{
				Code:    "PAYMENT_REQUEST_V1_MISMATCHED_EXPIRATION",
				Message: "pay and deny approvals must have identical expiration times",
			})
		}
	}

	return violations
}

// ---------------------------------------------------------------------------
// 14. PaymentRequestV2
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs validatePaymentRequestV2Collection + ADR-verified-standards.md:
// Required: not archived; no aliasPaths or cosmosCoinWrapperPaths; at least one active
// approval with non-empty positive inbound non-escrow CoinTransfers (rejects escrow
// OverrideFromWithApproverAddress so Bounty/Crowdfund never spoof PaymentRequestV2);
// every coin-transfer payment approval has either a non-resetting bounded transfer count
// (OverallMaxNumTransfers >= 1, covering both single-use and multi-payment requiredPayments,
// or AutoDeletionOptions.AfterOneUse) OR a non-resetting bounded cumulative partial-payment
// cap (ApprovalAmounts.OverallApprovalAmount > 0); every active Mint approval sets
// OverridesFromOutgoingApprovals == true; frozen canUpdateCollectionApprovals.
func verifyPaymentRequestV2(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_ARCHIVED",
			Message: "payment request collections cannot be archived",
		})
	}

	if len(c.AliasPaths) > 0 || len(c.CosmosCoinWrapperPaths) > 0 {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_HAS_CONVERSION_PATHS",
			Message: "payment request receipts cannot have aliasPaths or cosmosCoinWrapperPaths",
		})
	}

	hasCoinTransferApproval := false
	hasEscrowTransfer := false
	hasResettingCap := false
	hasUnboundedCoinTransfer := false
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdIsExactMint(a.FromListId) && (a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals) {
			hasMintMissingOverride = true
		}
		if !hasAnyPositiveCoinTransfer(a.ApprovalCriteria) {
			continue
		}
		if hasEscrowFundedCoinTransfer(a.ApprovalCriteria) || hasOverrideToInitiatorCoinTransfer(a.ApprovalCriteria) {
			hasEscrowTransfer = true
			continue
		}
		hasCoinTransferApproval = true

		crit := a.ApprovalCriteria
		afterOneUse := crit.AutoDeletionOptions != nil && crit.AutoDeletionOptions.AfterOneUse

		boundedTransfers := false
		if crit.MaxNumTransfers != nil && uintIsPositive(crit.MaxNumTransfers.OverallMaxNumTransfers) {
			if isResetTimeIntervalsActive(crit.MaxNumTransfers.ResetTimeIntervals) {
				hasResettingCap = true
			} else {
				boundedTransfers = true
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

		if !afterOneUse && !boundedTransfers && !cumulativeCap {
			hasUnboundedCoinTransfer = true
		}
	}

	if hasEscrowTransfer {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_ESCROW_COIN_TRANSFER",
			Message: "direct payment requests must not use overrideFromWithApproverAddress or overrideToWithInitiator",
		})
	}
	if !hasCoinTransferApproval {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_MISSING_COIN_TRANSFERS",
			Message: "must have at least one active approval with non-empty positive inbound coinTransfers",
		})
	}
	if hasResettingCap && hasUnboundedCoinTransfer {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_RESETTING_CAP",
			Message: "payment cap or transfer limit must not set active resetTimeIntervals",
		})
	}
	if hasUnboundedCoinTransfer {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_UNBOUNDED_PAYMENT",
			Message: "every coin-transfer payment approval must have a bounded transfer limit (overallMaxNumTransfers >= 1 or afterOneUse) or a non-resetting overallApprovalAmount cap",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "PAYMENT_REQUEST_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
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
// 15. Prediction Market
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyPredictionMarket + buildPredictionMarket +
// bb-standards eval_prediction_market:
// Required: not archived; validTokenIds == [{1, 2}] (YES + NO tokens); at least one
// active paired mint approval (FromListId == "Mint") and EVERY active approval whose
// FromListId may include Mint must be a valid paired mint issuing equal positive
// amounts of token IDs 1 and 2 with OverridesFromOutgoingApprovals == true,
// AllowAmountScaling == true, and inbound escrow deposit CoinTransfers to "Mint" or
// MintEscrowAddress; at least one active settlement approval with valid
// VotingChallenges and escrow payout (OverrideFromWithApproverAddress); at least 2
// valid AliasPaths (YES + NO tokens); frozen canUpdateCollectionApprovals and frozen
// canArchiveCollection.
func verifyPredictionMarket(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if !isTwoTokenIds(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 2}] (YES + NO tokens)",
		})
	}

	hasPairedMint := false
	hasInvalidMintApproval := false
	hasSettlement := false
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		crit := a.ApprovalCriteria
		if listIdMayIncludeMint(a.FromListId) {
			if crit == nil || !crit.OverridesFromOutgoingApprovals {
				hasMintMissingOverride = true
			}
			if isValidPredictionMarketPairedMint(a, c.MintEscrowAddress) {
				if a.FromListId == MintAddress {
					hasPairedMint = true
				}
			} else {
				hasInvalidMintApproval = true
			}
		}
		if crit != nil && hasValidVotingChallenges(crit.VotingChallenges) && hasEscrowFundedCoinTransfer(crit) {
			hasSettlement = true
		}
	}

	if !hasPairedMint {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_MISSING_PAIRED_MINT",
			Message: "must have an active paired mint approval issuing equal positive amounts of token IDs 1 and 2 with allowAmountScaling == true, overridesFromOutgoingApprovals == true, and inbound deposit coinTransfers to Mint or MintEscrowAddress",
		})
	}
	if hasInvalidMintApproval {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_INVALID_MINT_APPROVAL",
			Message: "every active approval that may include Mint must be a valid paired mint issuing equal positive amounts of token IDs 1 and 2 with inbound deposit coinTransfers to Mint or MintEscrowAddress",
		})
	}
	if !hasSettlement {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_MISSING_SETTLEMENT",
			Message: "must have at least one active settlement approval with valid votingChallenges and escrow payout coinTransfers",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}
	if countValidAliasPaths(c) < 2 {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_INSUFFICIENT_ALIAS_PATHS",
			Message: "must have at least 2 valid alias paths (YES + NO tokens)",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_ARCHIVED",
			Message: "prediction market collections cannot be archived",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "PREDICTION_MARKET_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 16. Products
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyProducts + buildProductCatalog + bb-standards eval_products:
// Required: not archived; validTokenIds non-empty; invariants.noCustomOwnershipTimes == true;
// at least one active purchase approval (FromListId == "Mint"); every active Mint approval
// has OverridesFromOutgoingApprovals == true, OverridesToIncomingApprovals == true,
// non-empty inbound non-escrow CoinTransfers to a store recipient, and no VotingChallenges.
func verifyProducts(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_ARCHIVED",
			Message: "product catalog collections cannot be archived",
		})
	}

	if !hasNonEmptyValidRanges(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_NO_VALID_TOKEN_IDS",
			Message: "validTokenIds must be non-empty",
		})
	}

	if c.Invariants == nil || !c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_CUSTOM_OWNERSHIP_TIMES_ENABLED",
			Message: "invariants.noCustomOwnershipTimes must be true for product catalogs",
		})
	}

	hasPurchaseApproval := false
	hasMissingOverrides := false
	hasMissingCoinTransfers := false
	hasVotingChallenges := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || !listIdMayIncludeMint(a.FromListId) {
			continue
		}
		if a.FromListId == MintAddress {
			hasPurchaseApproval = true
		}
		crit := a.ApprovalCriteria
		if crit == nil || !crit.OverridesFromOutgoingApprovals || !crit.OverridesToIncomingApprovals {
			hasMissingOverrides = true
		}
		if crit == nil || !hasInboundNonEscrowCoinTransfer(crit) {
			hasMissingCoinTransfers = true
		}
		if crit != nil && len(crit.VotingChallenges) > 0 {
			hasVotingChallenges = true
		}
	}

	if !hasPurchaseApproval {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_MISSING_PURCHASE_APPROVAL",
			Message: "must have at least one active purchase approval (fromListId == \"Mint\")",
		})
	}
	if hasMissingOverrides {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_MISSING_OVERRIDES",
			Message: "every purchase approval must set overridesFromOutgoingApprovals == true and overridesToIncomingApprovals == true",
		})
	}
	if hasMissingCoinTransfers {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_MISSING_COIN_TRANSFERS",
			Message: "every purchase approval must have positive inbound non-escrow coinTransfers to a store address",
		})
	}
	if hasVotingChallenges {
		violations = append(violations, StandardViolation{
			Code:    "PRODUCTS_HAS_VOTING_CHALLENGES",
			Message: "purchase approvals must not use votingChallenges",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 17. Smart Token
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifySmartToken + ADR-verified-standards.md:
// Required: Valid Invariants.CosmosCoinBackedPath (non-empty address + conversion);
// at least one active backing approval (AllowBackedMinting && MustPrioritize matching
// backing address); EVERY active AllowBackedMinting approval must set MustPrioritize == true;
// no active unbacked FromListId == "Mint" (or Mint-matching) approval; at least one valid AliasPath.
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
	hasUnprioritizedBackedApproval := false
	hasUnbackedMint := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdMayIncludeMint(a.FromListId) {
			hasUnbackedMint = true
		}
		if a.ApprovalCriteria != nil && a.ApprovalCriteria.AllowBackedMinting {
			if !a.ApprovalCriteria.MustPrioritize {
				hasUnprioritizedBackedApproval = true
			} else if a.FromListId == backingAddr || a.ToListId == backingAddr {
				hasBackedApproval = true
			}
		}
	}

	if !hasBackedApproval {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_MISSING_BACKED_APPROVAL",
			Message: "must have at least one active approval with allowBackedMinting && mustPrioritize matching the backing address",
		})
	}
	if hasUnprioritizedBackedApproval {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_UNPRIORITIZED_BACKED_APPROVAL",
			Message: "every approval with allowBackedMinting == true must also set mustPrioritize == true",
		})
	}
	if hasUnbackedMint {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_UNBACKED_MINT_APPROVAL",
			Message: "must not have any active unbacked Mint approval",
		})
	}
	if !hasValidAliasPath(c) {
		violations = append(violations, StandardViolation{
			Code:    "SMART_TOKEN_MISSING_ALIAS_PATH",
			Message: "must have at least one valid alias path configured for the backing denom conversion",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 18. Spendable Credit
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs inspectSpendableCredit + buildSpendableCredit + ADR:
// Required: not archived; validTokenIds == [{1, 1}]; noCustomOwnershipTimes == true;
// noForcefulPostMintTransfers == true; disablePoolCreation == true; no aliasPaths or
// cosmosCoinWrapperPaths; active issue/mint approval (FromListId == "Mint",
// OverridesFromOutgoingApprovals == true, with inbound non-escrow CoinTransfers,
// AllowAmountScaling, or bounded ApprovalAmounts) and active redemption/consume
// approval (FromListId != "Mint" or backed path); frozen canUpdateCollectionApprovals.
func verifySpendableCredit(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_ARCHIVED",
			Message: "spendable credit collections cannot be archived",
		})
	}

	if !isSingleTokenOne(c.ValidTokenIds) {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be exactly [{start: 1, end: 1}]",
		})
	}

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

	if c.Invariants == nil || !c.Invariants.DisablePoolCreation {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_POOL_CREATION_ENABLED",
			Message: "invariants.disablePoolCreation must be true",
		})
	}

	if len(c.AliasPaths) > 0 || len(c.CosmosCoinWrapperPaths) > 0 {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_HAS_CONVERSION_PATHS",
			Message: "wrapped spendable credits with aliasPaths or cosmosCoinWrapperPaths are unsupported",
		})
	}

	hasIssueApproval := false
	hasRedemptionApproval := hasValidBackedPath(c)
	hasMintMissingOverride := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdIsExactMint(a.FromListId) {
			crit := a.ApprovalCriteria
			if crit == nil || !crit.OverridesFromOutgoingApprovals {
				hasMintMissingOverride = true
			}
			if a.FromListId == MintAddress && crit != nil && crit.OverridesFromOutgoingApprovals {
				hasCoins := hasInboundNonEscrowCoinTransfer(crit)
				hasScaling := crit.PredeterminedBalances != nil &&
					crit.PredeterminedBalances.IncrementedBalances != nil &&
					crit.PredeterminedBalances.IncrementedBalances.AllowAmountScaling
				hasAmounts := hasBoundedApprovalAmounts(crit)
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
			Message: "must have an active mint/issue approval (fromListId == \"Mint\", overridesFromOutgoingApprovals, with inbound coinTransfers, allowAmountScaling, or approvalAmounts)",
		})
	}
	if hasMintMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "SPENDABLE_CREDIT_MINT_MISSING_OVERRIDE",
			Message: "all Mint approvals must set overridesFromOutgoingApprovals == true",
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
// 19. Subscriptions (v1 + v2 parity)
// ---------------------------------------------------------------------------
// Supports BOTH Subscriptions v1 (faucet-only + recurring) and Subscriptions v2
// (base tier faucets + atomic RequiredTokenSurrender upgrades + isolated trials +
// add-ons + B2B seat scaling/top-ups) under the canonical "Subscriptions" standard:
// Required:
//   - validTokenIds non-empty valid positive ranges starting at 1 (v1: single [1..N]; v2: supports
//     isolated ranges such as [1..N], [1001..100N] for trials, [2001..200K] for add-ons)
//   - invariants.noCustomOwnershipTimes == false
//   - at least one active base Mint faucet approval (durationFromTimestamp > 0 with
//     allowOverrideTimestamp == true, OR recurringOwnershipTimes.intervalLength > 0)
//   - every active Mint approval must be one of:
//     (a) Base Tier / Recurring Faucet: v1/v2 faucet rules (allowAmountScaling permitted only
//     with maxScalingMultiplier > 0 for v2 B2B seats)
//     (b) v2 Atomic Upgrade Approval (len(requiredTokenSurrenders) > 0):
//     mustPrioritize, requireToEqualsInitiatedBy, timeWindowBounds (minDurationMs > 0),
//     every surrender targets an unspendable burn address on self-collection with
//     matchTransferOwnershipTimes == true and mustExhaustFutureOwnership == true
//     (c) v2 One-Time Trial / Promo Approval (perToAddressMaxNumTransfers == 1 with
//     durationFromTimestamp > 0): isolated token IDs (never overlapping any upgrade surrender source!)
//     (d) v2 Add-on / Seat Top-Up Approval (len(mustOwnTokens) > 0 with timeWindowBounds):
//     valid timeWindowBounds, startBalances amount == 1, optional bounded allowAmountScaling
func verifySubscriptions(c *TokenCollection) []StandardViolation {
	var violations []StandardViolation

	validIdsOk := len(c.ValidTokenIds) > 0 &&
		rangeIsValid(c.ValidTokenIds[0]) &&
		uintEquals(c.ValidTokenIds[0].Start, 1) &&
		uintIsPositive(c.ValidTokenIds[0].End)
	if validIdsOk {
		for _, r := range c.ValidTokenIds {
			if !rangeIsValid(r) || !uintIsPositive(r.Start) || !uintIsPositive(r.End) {
				validIdsOk = false
				break
			}
		}
	}
	if !validIdsOk {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_INVALID_TOKEN_IDS",
			Message: "validTokenIds must be valid positive range(s) starting at 1 (e.g. [{start: 1, end: N}])",
		})
	}

	if c.Invariants != nil && c.Invariants.NoCustomOwnershipTimes {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_CUSTOM_OWNERSHIP_TIMES_DISABLED",
			Message: "invariants.noCustomOwnershipTimes must be false for subscriptions",
		})
	}

	hasMint := false
	hasDurationOrRecurring := false
	hasMintMissingDuration := false
	hasMissingIncrementedBalances := false
	hasMissingOverride := false
	hasInvalidOverridesOrChallenges := false
	hasInvalidStartBalances := false
	hasMissingOverrideTimestamp := false
	hasInvalidIncrements := false
	hasConflictingTimeMethods := false
	hasAmountScaling := false
	hasInvalidCoinTransfers := false
	hasInvalidUpgradeApproval := false

	var upgradeSourceTokenIds []*UintRange
	var trialOrPromoTokenIds []*UintRange

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) || !listIdMayIncludeMint(a.FromListId) {
			continue
		}
		if a.FromListId == MintAddress {
			hasMint = true
		}
		crit := a.ApprovalCriteria
		if crit == nil || !crit.OverridesFromOutgoingApprovals {
			hasMissingOverride = true
		}
		if crit == nil {
			hasMissingIncrementedBalances = true
			continue
		}

		// Validate coinTransfers when present (single denom, no escrow/initiator overrides).
		if len(crit.CoinTransfers) > 0 {
			denoms := make(map[string]struct{})
			for _, ct := range crit.CoinTransfers {
				if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator || !hasPositiveCoins(ct.Coins) {
					hasInvalidCoinTransfers = true
					continue
				}
				for _, coin := range ct.Coins {
					if coin != nil && coin.Denom != "" {
						denoms[coin.Denom] = struct{}{}
					}
				}
			}
			if len(denoms) != 1 {
				hasInvalidCoinTransfers = true
			}
		}

		if crit.PredeterminedBalances == nil || crit.PredeterminedBalances.IncrementedBalances == nil {
			hasMissingIncrementedBalances = true
			continue
		}
		inc := crit.PredeterminedBalances.IncrementedBalances

		if len(inc.StartBalances) != 1 || inc.StartBalances[0] == nil || !uintEquals(inc.StartBalances[0].Amount, 1) {
			hasInvalidStartBalances = true
		}
		if uintIsPositive(inc.IncrementTokenIdsBy) || uintIsPositive(inc.IncrementOwnershipTimesBy) {
			hasInvalidIncrements = true
		}
		// Unbounded allowAmountScaling (maxScalingMultiplier == 0) is always forbidden.
		// Bounded allowAmountScaling (maxScalingMultiplier > 0) is allowed in v2 for B2B seats.
		if inc.AllowAmountScaling && !uintIsPositive(inc.MaxScalingMultiplier) {
			hasAmountScaling = true
		}

		hasDuration := uintIsPositive(inc.DurationFromTimestamp)
		hasIncrement := uintIsPositive(inc.IncrementOwnershipTimesBy)
		hasRecurring := inc.RecurringOwnershipTimes != nil &&
			(uintIsPositive(inc.RecurringOwnershipTimes.StartTime) ||
				uintIsPositive(inc.RecurringOwnershipTimes.IntervalLength) ||
				uintIsPositive(inc.RecurringOwnershipTimes.ChargePeriodLength))
		hasTimeWindow := !IsTimeWindowBoundsBasicallyNil(inc.TimeWindowBounds) &&
			uintIsPositive(inc.TimeWindowBounds.MinDurationMs)

		activeMethods := 0
		if hasDuration {
			activeMethods++
		}
		if hasIncrement {
			activeMethods++
		}
		if hasRecurring {
			activeMethods++
		}
		if hasTimeWindow {
			activeMethods++
		}
		if activeMethods > 1 {
			hasConflictingTimeMethods = true
		}

		isUpgradeApproval := len(crit.RequiredTokenSurrenders) > 0
		isOneTimeTrialOrPromo := !isUpgradeApproval && hasDuration && !inc.AllowOverrideTimestamp &&
			crit.MaxNumTransfers != nil && uintEquals(crit.MaxNumTransfers.PerToAddressMaxNumTransfers, 1)
		isCoTermedAddonOrSeatTopUp := !isUpgradeApproval && hasTimeWindow && len(crit.MustOwnTokens) > 0

		if isUpgradeApproval {
			// v2 Atomic Upgrade Approval checks
			if crit.OverridesToIncomingApprovals || crit.RequireFromEqualsInitiatedBy {
				hasInvalidOverridesOrChallenges = true
			}
			if !crit.MustPrioritize || !crit.RequireToEqualsInitiatedBy || !hasTimeWindow || activeMethods != 1 {
				hasInvalidUpgradeApproval = true
			}
			for _, req := range crit.RequiredTokenSurrenders {
				if req == nil ||
					uintIsPositive(req.CollectionId) ||
					!isUnspendableBurnAddress(req.ToAddress) ||
					!req.MatchTransferOwnershipTimes ||
					!req.MustExhaustFutureOwnership ||
					len(req.TokenIds) == 0 {
					hasInvalidUpgradeApproval = true
					continue
				}
				upgradeSourceTokenIds = append(upgradeSourceTokenIds, req.TokenIds...)
			}
			continue
		}

		if isOneTimeTrialOrPromo {
			// v2 Trial / Promo approval (isolated Token ID; may use merkleChallenges/dynamicStoreChallenges)
			if crit.OverridesToIncomingApprovals || crit.RequireFromEqualsInitiatedBy {
				hasInvalidOverridesOrChallenges = true
			}
			if len(crit.CoinTransfers) == 0 || len(crit.MerkleChallenges) > 0 {
				if len(inc.StartBalances) == 1 && inc.StartBalances[0] != nil {
					trialOrPromoTokenIds = append(trialOrPromoTokenIds, inc.StartBalances[0].TokenIds...)
				}
			}
			continue
		}

		if isCoTermedAddonOrSeatTopUp {
			// v2 Co-termed Add-on or Seat Top-Up approval
			if crit.OverridesToIncomingApprovals || crit.RequireFromEqualsInitiatedBy || len(crit.MerkleChallenges) > 0 {
				hasInvalidOverridesOrChallenges = true
			}
			continue
		}

		// Standard Base Tier / Recurring Faucet (v1 + v2)
		if crit.OverridesToIncomingApprovals ||
			crit.RequireFromEqualsInitiatedBy ||
			crit.RequireToEqualsInitiatedBy ||
			len(crit.MerkleChallenges) > 0 {
			hasInvalidOverridesOrChallenges = true
		}

		approvalHasDurationOrRecurring := false
		if hasDuration {
			if !inc.AllowOverrideTimestamp {
				hasMissingOverrideTimestamp = true
			} else if activeMethods == 1 {
				approvalHasDurationOrRecurring = true
			}
		} else if inc.RecurringOwnershipTimes != nil && uintIsPositive(inc.RecurringOwnershipTimes.IntervalLength) && activeMethods == 1 {
			approvalHasDurationOrRecurring = true
		}

		if approvalHasDurationOrRecurring {
			hasDurationOrRecurring = true
		} else if !hasMissingOverrideTimestamp && !hasConflictingTimeMethods {
			hasMintMissingDuration = true
		}
	}

	// BB-146 Trial / Promo Token ID isolation invariant:
	// No free trial or promo token ID may overlap with any paid upgrade surrender source token ID.
	hasTrialIdOverlap := false
	if len(trialOrPromoTokenIds) > 0 && len(upgradeSourceTokenIds) > 0 {
		for _, tRange := range trialOrPromoTokenIds {
			if !rangeIsValid(tRange) {
				continue
			}
			for _, uRange := range upgradeSourceTokenIds {
				if !rangeIsValid(uRange) {
					continue
				}
				if tRange.Start.LTE(uRange.End) && uRange.Start.LTE(tRange.End) {
					hasTrialIdOverlap = true
					break
				}
			}
			if hasTrialIdOverlap {
				break
			}
		}
	}

	if !hasMint || !hasDurationOrRecurring || hasMintMissingDuration {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_MISSING_DURATION",
			Message: "every active Mint faucet approval must configure durationFromTimestamp > 0 (with allowOverrideTimestamp == true) or recurringOwnershipTimes.intervalLength > 0",
		})
	}
	if hasMissingIncrementedBalances {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_MISSING_INCREMENTED_BALANCES",
			Message: "every active Mint approval must define predeterminedBalances.incrementedBalances",
		})
	}
	if hasMissingOverride {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_MINT_MISSING_OVERRIDE",
			Message: "all subscription Mint approvals must set overridesFromOutgoingApprovals == true",
		})
	}
	if hasInvalidOverridesOrChallenges {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_INVALID_CRITERIA",
			Message: "subscription faucet approvals must not set overridesToIncomingApprovals, requireFromEqualsInitiatedBy, requireToEqualsInitiatedBy, or merkleChallenges",
		})
	}
	if hasInvalidStartBalances {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_INVALID_START_BALANCES",
			Message: "subscription faucet startBalances must have exactly 1 entry with amount == 1",
		})
	}
	if hasMissingOverrideTimestamp {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_MISSING_ALLOW_OVERRIDE_TIMESTAMP",
			Message: "durationFromTimestamp subscription approvals must set allowOverrideTimestamp == true to support renewal",
		})
	}
	if hasInvalidIncrements {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_NONZERO_INCREMENTS",
			Message: "subscription faucet incrementTokenIdsBy and incrementOwnershipTimesBy must be 0",
		})
	}
	if hasConflictingTimeMethods {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_CONFLICTING_TIME_METHODS",
			Message: "subscription approval must use at most one ownership-time method (durationFromTimestamp, incrementOwnershipTimesBy, recurringOwnershipTimes, or timeWindowBounds)",
		})
	}
	if hasAmountScaling {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_AMOUNT_SCALING_FORBIDDEN",
			Message: "subscription approvals with allowAmountScaling must set maxScalingMultiplier > 0",
		})
	}
	if hasInvalidCoinTransfers {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_INVALID_COIN_TRANSFERS",
			Message: "subscription coinTransfers must use a single denom with overrideFromWithApproverAddress == false and overrideToWithInitiator == false",
		})
	}
	if hasInvalidUpgradeApproval {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_INVALID_UPGRADE_APPROVAL",
			Message: "subscription v2 upgrade approvals must set mustPrioritize, requireToEqualsInitiatedBy, valid timeWindowBounds, and burn-targeted requiredTokenSurrenders with matchTransferOwnershipTimes && mustExhaustFutureOwnership",
		})
	}
	if hasTrialIdOverlap {
		violations = append(violations, StandardViolation{
			Code:    "SUBSCRIPTION_TRIAL_ID_NOT_ISOLATED",
			Message: "free trial / promo token IDs must be isolated from paid upgrade surrender source token IDs (BB-146 anti-laundering invariant)",
		})
	}

	return violations
}

// ---------------------------------------------------------------------------
// 20. Vault
// ---------------------------------------------------------------------------
// Parity with bitbadgesjs verifyVault + buildVault + ADR-verified-standards.md:
// Required: not archived; valid CosmosCoinBackedPath; both deposit (FromListId == backingAddr)
// and withdrawal (ToListId == backingAddr) approvals with AllowBackedMinting &&
// MustPrioritize; EVERY active AllowBackedMinting approval must set MustPrioritize == true;
// no active unbacked Mint approval; NoForcefulPostMintTransfers == true;
// frozen canUpdateCollectionApprovals and frozen canArchiveCollection.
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
	hasUnprioritizedBackedApproval := false
	hasUnbackedMint := false

	for _, a := range c.CollectionApprovals {
		if !isApprovalActive(a) {
			continue
		}
		if listIdMayIncludeMint(a.FromListId) {
			hasUnbackedMint = true
		}
		if a.ApprovalCriteria != nil && a.ApprovalCriteria.AllowBackedMinting {
			if !a.ApprovalCriteria.MustPrioritize {
				hasUnprioritizedBackedApproval = true
			} else if backingAddr != "" {
				if a.FromListId == backingAddr {
					hasDeposit = true
				}
				if a.ToListId == backingAddr {
					hasWithdrawal = true
				}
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
	if hasUnprioritizedBackedApproval {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_UNPRIORITIZED_BACKED_APPROVAL",
			Message: "every approval with allowBackedMinting == true must also set mustPrioritize == true",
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
	if c.IsArchived {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_ARCHIVED",
			Message: "vault collections cannot be archived",
		})
	}
	if !isCollectionApprovalsFullyFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_UNFROZEN_APPROVALS",
			Message: "canUpdateCollectionApprovals must permanently forbid updating collection approvals across [1, MaxUint64]",
		})
	}
	if !isArchivePermissionFrozen(c) {
		violations = append(violations, StandardViolation{
			Code:    "VAULT_UNFROZEN_ARCHIVE_PERMISSION",
			Message: "canArchiveCollection must permanently forbid archiving across [1, MaxUint64]",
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

func isSingleTokenOne(ranges []*UintRange) bool {
	return len(ranges) == 1 && rangeIsValid(ranges[0]) &&
		ranges[0].Start.Equal(uintOne) && ranges[0].End.Equal(uintOne)
}

func isTwoTokenIds(ranges []*UintRange) bool {
	return len(ranges) == 1 && rangeIsValid(ranges[0]) &&
		ranges[0].Start.Equal(uintOne) && ranges[0].End.Equal(uintTwo)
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

// parseListIdInversion mirrors keeper.parseInversionPattern(id, true).
func parseListIdInversion(id string) (inverted bool, inner string) {
	if len(id) > 1 && id[0] == '!' && id[len(id)-1] != ')' {
		return true, id[1:]
	}
	if strings.HasPrefix(id, "!(") && strings.HasSuffix(id, ")") {
		return true, id[2 : len(id)-1]
	}
	return false, id
}

// resolveStaticAddressList mirrors keeper.GetAddressListById for list IDs whose
// membership is fully determined syntactically without store lookups.
// Returns known == false for custom stored list IDs or invalid list expressions.
func resolveStaticAddressList(id string) (whitelist bool, addresses []string, known bool) {
	if id == "" {
		return false, nil, false
	}
	inverted, cleanedId := parseListIdInversion(id)
	if cleanedId == "" {
		return false, nil, false
	}

	var wl bool
	var addrs []string

	switch {
	case cleanedId == MintAddress:
		wl = true
		addrs = []string{MintAddress}

	case strings.HasPrefix(cleanedId, "AllWithout"):
		rest := cleanedId[len("AllWithout"):]
		if rest == "" {
			return false, nil, false
		}
		parts := strings.Split(rest, ":")
		for _, part := range parts {
			if err := ValidateAddress(part, true); err != nil {
				return false, nil, false
			}
		}
		wl = false
		addrs = parts

	case cleanedId == "All", cleanedId == "AllWithMint":
		wl = false
		addrs = nil

	case cleanedId == "None":
		wl = true
		addrs = nil

	default:
		parts := strings.Split(cleanedId, ":")
		for _, part := range parts {
			if err := ValidateAddress(part, true); err != nil {
				return false, nil, false
			}
		}
		wl = true
		addrs = parts
	}

	if inverted {
		wl = !wl
	}
	return wl, addrs, true
}

// listIdIsExactMint returns true iff id statically resolves to a whitelist containing only Mint
// (e.g., "Mint", "!AllWithoutMint", "!(AllWithoutMint)").
func listIdIsExactMint(id string) bool {
	wl, addrs, known := resolveStaticAddressList(id)
	return known && wl && len(addrs) == 1 && addrs[0] == MintAddress
}

func isConcreteAddressListId(id string) bool {
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	if strings.HasPrefix(id, "!") || strings.HasPrefix(id, "AllWithout") {
		return false
	}
	if strings.ContainsAny(id, "()") {
		return false
	}
	switch id {
	case "All", "AllWithMint", "None", MintAddress, TotalAddress:
		return false
	}
	for _, part := range strings.Split(id, ":") {
		if part == "" || strings.HasPrefix(part, "!") || strings.HasPrefix(part, "AllWithout") {
			return false
		}
		switch part {
		case "All", "AllWithMint", "None", MintAddress, TotalAddress:
			return false
		}
	}
	return true
}

// listIdMayIncludeMint returns true when id statically matches the "Mint" address
// or refers to an unresolved/custom stored address list whose membership cannot be
// determined without store access.
func listIdMayIncludeMint(id string) bool {
	if id == "" || listIdIsEmptyOrNone(id) {
		return false
	}
	wl, addrs, known := resolveStaticAddressList(id)
	if !known {
		// Custom stored or unresolved list IDs may contain Mint.
		return true
	}
	hasMint := false
	for _, addr := range addrs {
		if addr == MintAddress {
			hasMint = true
			break
		}
	}
	if !wl {
		return !hasMint
	}
	return hasMint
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

func hasActiveMintMissingOutgoingOverride(approvals []*CollectionApproval) bool {
	for _, a := range approvals {
		if !isApprovalActive(a) || !listIdIsExactMint(a.FromListId) {
			continue
		}
		if a.ApprovalCriteria == nil || !a.ApprovalCriteria.OverridesFromOutgoingApprovals {
			return true
		}
	}
	return false
}

// isScopedSpecialPathApproval returns true only when an approval with AllowBackedMinting
// or AllowSpecialWrapping is prioritized and strictly scoped to an actual configured
// backing or wrapper path address on exactly one side (from XOR to), so it cannot match
// arbitrary peer-to-peer transfers.
func isScopedSpecialPathApproval(c *TokenCollection, a *CollectionApproval) bool {
	if c == nil || a == nil || a.ApprovalCriteria == nil || !a.ApprovalCriteria.MustPrioritize {
		return false
	}
	crit := a.ApprovalCriteria
	if crit.AllowBackedMinting && hasValidBackedPath(c) {
		backingAddr := c.Invariants.CosmosCoinBackedPath.Address
		if ValidateAddress(backingAddr, false) == nil && (a.FromListId == backingAddr) != (a.ToListId == backingAddr) {
			return true
		}
	}
	if crit.AllowSpecialWrapping && len(c.CosmosCoinWrapperPaths) > 0 {
		fromIsWrapper := false
		toIsWrapper := false
		for _, p := range c.CosmosCoinWrapperPaths {
			if p == nil || p.Address == "" || ValidateAddress(p.Address, false) != nil {
				continue
			}
			if a.FromListId == p.Address {
				fromIsWrapper = true
			}
			if a.ToListId == p.Address {
				toIsWrapper = true
			}
		}
		if fromIsWrapper != toIsWrapper {
			return true
		}
	}
	return false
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

func hasFixedEscrowPayoutCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && ct.OverrideFromWithApproverAddress && !ct.OverrideToWithInitiator &&
			isValidPayoutTarget(ct.To) && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func allEscrowCoinTransfersAreFixedPayout(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	found := false
	for _, ct := range c.CoinTransfers {
		if ct == nil || !ct.OverrideFromWithApproverAddress || !hasPositiveCoins(ct.Coins) {
			continue
		}
		found = true
		if ct.OverrideToWithInitiator || !isValidPayoutTarget(ct.To) {
			return false
		}
	}
	return found
}

func hasOverrideToInitiatorCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && ct.OverrideToWithInitiator && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func hasInboundEscrowCoinTransfer(c *ApprovalCriteria, mintEscrowAddress string) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator || !hasPositiveCoins(ct.Coins) {
			continue
		}
		if ct.To == MintAddress || (mintEscrowAddress != "" && ct.To == mintEscrowAddress) {
			return true
		}
	}
	return false
}

func hasInboundNonEscrowCoinTransfer(c *ApprovalCriteria) bool {
	if c == nil {
		return false
	}
	for _, ct := range c.CoinTransfers {
		if ct != nil && !ct.OverrideFromWithApproverAddress && !ct.OverrideToWithInitiator &&
			isValidPayoutTarget(ct.To) && hasPositiveCoins(ct.Coins) {
			return true
		}
	}
	return false
}

func isValidPayoutTarget(to string) bool {
	trimmed := strings.TrimSpace(to)
	if trimmed == "" || trimmed != to {
		return false
	}
	if isUnspendableBurnAddress(trimmed) || trimmed == MintAddress || trimmed == "All" || trimmed == "Total" {
		return false
	}
	if strings.HasPrefix(trimmed, "!") || strings.Contains(trimmed, ":") || strings.HasPrefix(trimmed, "bbvaloper") {
		return false
	}
	return true
}

func hasPositiveIncrementedStartBalances(c *ApprovalCriteria) bool {
	if c == nil || c.PredeterminedBalances == nil || c.PredeterminedBalances.IncrementedBalances == nil {
		return false
	}
	for _, b := range c.PredeterminedBalances.IncrementedBalances.StartBalances {
		if b != nil && uintIsPositive(b.Amount) && hasNonEmptyValidRanges(b.TokenIds) && hasNonEmptyValidRanges(b.OwnershipTimes) {
			return true
		}
	}
	return false
}

func rangesCoverTokenId(ranges []*UintRange, tokenId uint64) bool {
	target := sdkmath.NewUint(tokenId)
	for _, r := range ranges {
		if rangeIsValid(r) && r.Start.LTE(target) && r.End.GTE(target) {
			return true
		}
	}
	return false
}

func canonicalizeValidRanges(ranges []*UintRange) ([][2]Uint, bool) {
	if len(ranges) == 0 {
		return nil, false
	}
	valid := make([][2]Uint, 0, len(ranges))
	hasPositiveEnd := false
	for _, r := range ranges {
		if !rangeIsValid(r) {
			return nil, false
		}
		if uintIsPositive(r.End) {
			hasPositiveEnd = true
		}
		valid = append(valid, [2]Uint{r.Start, r.End})
	}
	if !hasPositiveEnd {
		return nil, false
	}
	sort.Slice(valid, func(i, j int) bool {
		if valid[i][0].Equal(valid[j][0]) {
			return valid[i][1].LT(valid[j][1])
		}
		return valid[i][0].LT(valid[j][0])
	})
	merged := make([][2]Uint, 0, len(valid))
	merged = append(merged, valid[0])
	for i := 1; i < len(valid); i++ {
		last := &merged[len(merged)-1]
		if valid[i][0].LTE(last[1]) || (last[1].LT(uintMaxUint64) && valid[i][0].Equal(last[1].AddUint64(1))) {
			if valid[i][1].GT(last[1]) {
				last[1] = valid[i][1]
			}
		} else {
			merged = append(merged, valid[i])
		}
	}
	return merged, true
}

func rangesEqual(a, b []*UintRange) bool {
	ma, okA := canonicalizeValidRanges(a)
	mb, okB := canonicalizeValidRanges(b)
	if !okA || !okB || len(ma) != len(mb) {
		return false
	}
	for i := range ma {
		if !ma[i][0].Equal(mb[i][0]) || !ma[i][1].Equal(mb[i][1]) {
			return false
		}
	}
	return true
}

// hasEqualPairedStartBalances returns true iff startBalances issues equal positive
// amounts of token IDs 1 and 2 (and no other token IDs) with matching valid ownershipTimes.
func hasEqualPairedStartBalances(balances []*Balance) bool {
	if len(balances) == 0 {
		return false
	}

	var amount1, amount2 Uint
	var ot1, ot2 []*UintRange
	seen1 := false
	seen2 := false

	for _, b := range balances {
		if b == nil || !uintIsPositive(b.Amount) || len(b.TokenIds) == 0 {
			return false
		}
		if _, ok := canonicalizeValidRanges(b.OwnershipTimes); !ok {
			return false
		}
		covers1 := false
		covers2 := false
		for _, r := range b.TokenIds {
			if !rangeIsValid(r) || r.Start.LT(uintOne) || r.End.GT(uintTwo) {
				return false
			}
			if r.Start.LTE(uintOne) && r.End.GTE(uintOne) {
				covers1 = true
			}
			if r.Start.LTE(uintTwo) && r.End.GTE(uintTwo) {
				covers2 = true
			}
		}
		if !covers1 && !covers2 {
			return false
		}
		if covers1 {
			if seen1 {
				return false
			}
			seen1 = true
			amount1 = b.Amount
			ot1 = b.OwnershipTimes
		}
		if covers2 {
			if seen2 {
				return false
			}
			seen2 = true
			amount2 = b.Amount
			ot2 = b.OwnershipTimes
		}
	}

	return seen1 && seen2 && uintIsPositive(amount1) && amount1.Equal(amount2) && rangesEqual(ot1, ot2)
}

func isValidPredictionMarketPairedMint(a *CollectionApproval, mintEscrowAddress string) bool {
	if a == nil || !listIdIsExactMint(a.FromListId) {
		return false
	}
	if !rangesCoverTokenId(a.TokenIds, 1) || !rangesCoverTokenId(a.TokenIds, 2) {
		return false
	}
	crit := a.ApprovalCriteria
	if crit == nil || !crit.OverridesFromOutgoingApprovals {
		return false
	}
	if !hasInboundEscrowCoinTransfer(crit, mintEscrowAddress) || hasEscrowFundedCoinTransfer(crit) {
		return false
	}
	pb := crit.PredeterminedBalances
	if pb == nil || len(pb.ManualBalances) > 0 || pb.IncrementedBalances == nil {
		return false
	}
	inc := pb.IncrementedBalances
	if !inc.AllowAmountScaling || inc.AllowOverrideWithAnyValidToken || uintIsPositive(inc.IncrementTokenIdsBy) {
		return false
	}
	return hasEqualPairedStartBalances(inc.StartBalances)
}

func isSingleUnitTokenOneBalances(balances []*Balance) bool {
	if len(balances) != 1 || balances[0] == nil {
		return false
	}
	b := balances[0]
	return uintEquals(b.Amount, 1) &&
		isSingleTokenOne(b.TokenIds) &&
		hasNonEmptyValidRanges(b.OwnershipTimes)
}

func isSingleUnitMintApproval(c *TokenCollection, a *CollectionApproval) bool {
	if a == nil || a.ApprovalCriteria == nil {
		return false
	}
	crit := a.ApprovalCriteria
	if c != nil && c.Invariants != nil && c.Invariants.NoCustomOwnershipTimes &&
		crit.ApprovalAmounts != nil &&
		uintEquals(crit.ApprovalAmounts.OverallApprovalAmount, 1) &&
		!isResetTimeIntervalsActive(crit.ApprovalAmounts.ResetTimeIntervals) {
		return true
	}
	pb := crit.PredeterminedBalances
	if pb == nil {
		return false
	}
	if len(pb.ManualBalances) > 0 && IsSequentialTransferBasicallyNil(pb.IncrementedBalances) {
		for _, mb := range pb.ManualBalances {
			if mb == nil || !isSingleUnitTokenOneBalances(mb.Balances) {
				return false
			}
		}
		return true
	}
	if len(pb.ManualBalances) == 0 && pb.IncrementedBalances != nil {
		inc := pb.IncrementedBalances
		if inc.AllowAmountScaling || inc.AllowOverrideWithAnyValidToken || uintIsPositive(inc.IncrementTokenIdsBy) {
			return false
		}
		return isSingleUnitTokenOneBalances(inc.StartBalances)
	}
	return false
}

func hasValidVotingChallenges(vcs []*VotingChallenge) bool {
	if len(vcs) == 0 {
		return false
	}
	for _, vc := range vcs {
		if vc == nil || vc.ProposalId == "" || !uintIsPositive(vc.QuorumThreshold) || len(vc.Voters) == 0 {
			return false
		}
		hasVoter := false
		for _, voter := range vc.Voters {
			if voter != nil && voter.Address != "" && uintIsPositive(voter.Weight) {
				hasVoter = true
				break
			}
		}
		if !hasVoter {
			return false
		}
	}
	return true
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

func isValidAliasPath(ap *AliasPath) bool {
	if ap == nil || ap.Denom == "" || ap.Conversion == nil {
		return false
	}
	if ap.Conversion.SideA == nil || !uintIsPositive(ap.Conversion.SideA.Amount) {
		return false
	}
	for _, b := range ap.Conversion.SideB {
		if b != nil &&
			uintIsPositive(b.Amount) &&
			hasNonEmptyValidRanges(b.TokenIds) &&
			hasNonEmptyValidRanges(b.OwnershipTimes) {
			return true
		}
	}
	return false
}

func countValidAliasPaths(c *TokenCollection) int {
	if c == nil {
		return 0
	}
	count := 0
	for _, ap := range c.AliasPaths {
		if isValidAliasPath(ap) {
			count++
		}
	}
	return count
}

func hasValidAliasPath(c *TokenCollection) bool {
	return countValidAliasPaths(c) > 0
}

func hasPaymentRequestV2CustomDataKind(customData string, expectedKind string) bool {
	if strings.TrimSpace(customData) == "" {
		return false
	}
	var env struct {
		PaymentRequest *struct {
			Version     int               `json:"version"`
			Kind        string            `json:"kind"`
			Obligations []json.RawMessage `json:"obligations"`
		} `json:"paymentRequest"`
	}
	if err := json.Unmarshal([]byte(customData), &env); err != nil {
		return false
	}
	if env.PaymentRequest == nil {
		return false
	}
	return env.PaymentRequest.Version == 2 &&
		env.PaymentRequest.Kind == expectedKind &&
		len(env.PaymentRequest.Obligations) > 0
}

// isUnspendableBurnAddress checks whether toListId is a single canonical bech32
// address with the chain's configured account prefix encoding a well-known
// unspendable burn address (20-byte zero address 0x0000...0000 or 20-byte dead
// address 0x0000...0000dEaD).
func isUnspendableBurnAddress(toListId string) bool {
	if toListId == "" || strings.ContainsAny(toListId, ":!()") {
		return false
	}
	if toListId != strings.ToLower(toListId) {
		return false
	}
	hrp, bz, err := bech32.DecodeAndConvert(toListId)
	if err != nil || len(bz) != 20 {
		return false
	}
	expectedPrefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	if expectedPrefix == "" || hrp != expectedPrefix {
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

func isActionPermFrozen(perms []*ActionPermission) bool {
	if len(perms) == 0 {
		return false
	}
	for _, p := range perms {
		if p == nil {
			continue
		}
		if hasNonEmptyValidRanges(p.PermanentlyPermittedTimes) || !rangesCoverFullTime(p.PermanentlyForbiddenTimes) {
			return false
		}
		return true
	}
	return false
}

func isArchivePermissionFrozen(c *TokenCollection) bool {
	return c != nil && c.CollectionPermissions != nil && isActionPermFrozen(c.CollectionPermissions.CanArchiveCollection)
}

func isTokenIdsPermFrozen(perms []*TokenIdsActionPermission) bool {
	if len(perms) == 0 {
		return false
	}
	for _, p := range perms {
		if p == nil {
			continue
		}
		if hasNonEmptyValidRanges(p.PermanentlyPermittedTimes) || !rangesCoverFullTime(p.PermanentlyForbiddenTimes) {
			return false
		}
		if rangesCoverFullTime(p.TokenIds) {
			return true
		}
	}
	return false
}

// areAllCollectionPermissionsFrozen mirrors bitbadgesjs areCollectionPermissionsFrozen
// (checking all 8 action permissions, both tokenIds permissions, and canUpdateCollectionApprovals).
func areAllCollectionPermissionsFrozen(c *TokenCollection) bool {
	if c == nil || c.CollectionPermissions == nil {
		return false
	}
	p := c.CollectionPermissions
	return isActionPermFrozen(p.CanDeleteCollection) &&
		isActionPermFrozen(p.CanArchiveCollection) &&
		isActionPermFrozen(p.CanUpdateStandards) &&
		isActionPermFrozen(p.CanUpdateCustomData) &&
		isActionPermFrozen(p.CanUpdateManager) &&
		isActionPermFrozen(p.CanUpdateCollectionMetadata) &&
		isActionPermFrozen(p.CanAddMoreAliasPaths) &&
		isActionPermFrozen(p.CanAddMoreCosmosCoinWrapperPaths) &&
		isTokenIdsPermFrozen(p.CanUpdateValidTokenIds) &&
		isTokenIdsPermFrozen(p.CanUpdateTokenMetadata) &&
		isCollectionApprovalsFullyFrozen(c)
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
		// Entries scoped exclusively to Mint do not match post-mint approvals.
		if listIdIsExactMint(p.FromListId) {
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
			if listIdIsExactMint(p.FromListId) {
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
		} else if listIdIsExactMint(p.FromListId) {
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
