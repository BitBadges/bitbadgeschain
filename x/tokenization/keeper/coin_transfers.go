package keeper

import (
	"fmt"
	"math/big"
	"math/bits"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/bech32fast"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	RoyaltyDivisor = 10000
)

var (
	royaltyDivisorUint = sdkmath.NewUint(RoyaltyDivisor)
	royaltyZeroUint    = sdkmath.NewUint(0)
	royaltyDivisorBig  = big.NewInt(RoyaltyDivisor)
	royaltyBigOne      = big.NewInt(1)
)

// CalculateRoyaltySplit computes the ceiling-rounded royalty amount and the net remaining
// amount for a coin transfer given a basis-points rate (out of RoyaltyDivisor = 10000).
//
// Rounding and conservation invariants:
//   - If amount == 0 or royaltyBasisPoints == 0, royalty is 0 and remaining == amount.
//   - If amount > 0 and 0 < royaltyBasisPoints <= RoyaltyDivisor,
//     royalty = min(ceil(amount * royaltyBasisPoints / RoyaltyDivisor), amount)
//     and remaining = amount - royalty.
//   - Exact conservation always holds: royalty + remaining == amount, with
//     0 <= royalty <= amount and 0 <= remaining <= amount.
//   - All intermediate products use arbitrary-precision *big.Int arithmetic to prevent 256-bit overflow.
func CalculateRoyaltySplit(amount sdkmath.Int, royaltyBasisPoints sdkmath.Uint) (sdkmath.Int, sdkmath.Int, error) {
	if amount.IsNil() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer amount is uninitialized")
	}
	if amount.IsNegative() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer amount cannot be negative")
	}
	if royaltyBasisPoints.IsNil() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrUintUnititialized, "royalty percentage is uninitialized")
	}
	if royaltyBasisPoints.GT(royaltyDivisorUint) {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrapf(
			types.ErrInvalidRequest,
			"royalty percentage cannot exceed %d (100%%), got %s",
			RoyaltyDivisor,
			royaltyBasisPoints.String(),
		)
	}

	if amount.IsZero() || isUintZero(royaltyBasisPoints) {
		return sdkmath.ZeroInt(), amount, nil
	}

	amountBI := amount.BigIntMut()
	bpsBI := royaltyBasisPoints.BigIntMut()
	if amountBI.IsUint64() {
		amtU64 := amountBI.Uint64()
		bpsU64 := bpsBI.Uint64()
		// bpsU64 <= RoyaltyDivisor (10000), so hi <= 9999 < RoyaltyDivisor; Div64 cannot overflow.
		hi, lo := bits.Mul64(amtU64, bpsU64)
		quo, rem := bits.Div64(hi, lo, RoyaltyDivisor)
		if rem > 0 {
			quo++
		}
		if quo > amtU64 {
			quo = amtU64
		}
		return sdkmath.NewIntFromUint64(quo), sdkmath.NewIntFromUint64(amtU64 - quo), nil
	}

	var numerator, royaltyBig, rem big.Int
	numerator.Mul(amountBI, bpsBI)
	royaltyBig.QuoRem(&numerator, royaltyDivisorBig, &rem)
	if rem.Sign() > 0 {
		royaltyBig.Add(&royaltyBig, royaltyBigOne)
	}
	if royaltyBig.Cmp(amountBI) > 0 {
		royaltyBig.Set(amountBI)
	}

	royaltyInt := sdkmath.NewIntFromBigInt(&royaltyBig)
	remainingInt := amount.Sub(royaltyInt)
	return royaltyInt, remainingInt, nil
}

// formatDenomForDisplay formats a denom for display in error messages
// Shows "BADGE" for "ubadge" and prints others as-is
func formatDenomForDisplay(denom string) string {
	if denom == "ubadge" {
		return "BADGE"
	}
	return denom
}

func containsDenom(denoms []string, target string) bool {
	for _, d := range denoms {
		if d == target {
			return true
		}
	}
	return false
}

func validateUserAllowedDenoms(coinTransfers []*types.CoinTransfer, allowedDenoms []string) (string, error) {
	if len(allowedDenoms) == 0 {
		return "", nil
	}
	if len(allowedDenoms) == 1 {
		only := allowedDenoms[0]
		for _, ct := range coinTransfers {
			for _, coin := range ct.Coins {
				if coin.Denom != only {
					detErrMsg := fmt.Sprintf("denom %s is not allowed by collection approval settings (allowed: %v)", coin.Denom, allowedDenoms)
					return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
		}
		return "", nil
	}
	var allowedSet map[string]struct{}
	if len(allowedDenoms) > 8 {
		allowedSet = make(map[string]struct{}, len(allowedDenoms))
		for _, denom := range allowedDenoms {
			allowedSet[denom] = struct{}{}
		}
	}
	for _, ct := range coinTransfers {
		for _, coin := range ct.Coins {
			var allowed bool
			if allowedSet != nil {
				_, allowed = allowedSet[coin.Denom]
			} else {
				allowed = containsDenom(allowedDenoms, coin.Denom)
			}
			if !allowed {
				detErrMsg := fmt.Sprintf("denom %s is not allowed by collection approval settings (allowed: %v)", coin.Denom, allowedDenoms)
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
		}
	}
	return "", nil
}

func validateParamsAllowedDenoms(coinTransfers []*types.CoinTransfer, allowedDenoms []string) (string, error) {
	if len(allowedDenoms) == 0 {
		return "", nil
	}
	if len(allowedDenoms) == 1 {
		only := allowedDenoms[0]
		for _, ct := range coinTransfers {
			for _, coin := range ct.Coins {
				if coin.Denom != only && !CheckStartsWithAliasDenom(coin.Denom) {
					detErrMsg := fmt.Sprintf("denom %s is not in the allowed denoms list for coin transfers", coin.Denom)
					return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
		}
		return "", nil
	}
	var allowedSet map[string]struct{}
	if len(allowedDenoms) > 8 {
		allowedSet = make(map[string]struct{}, len(allowedDenoms))
		for _, d := range allowedDenoms {
			allowedSet[d] = struct{}{}
		}
	}
	for _, ct := range coinTransfers {
		for _, coin := range ct.Coins {
			var allowed bool
			if allowedSet != nil {
				_, allowed = allowedSet[coin.Denom]
			} else {
				allowed = containsDenom(allowedDenoms, coin.Denom)
			}
			if !allowed && !CheckStartsWithAliasDenom(coin.Denom) {
				detErrMsg := fmt.Sprintf("denom %s is not in the allowed denoms list for coin transfers", coin.Denom)
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
		}
	}
	return "", nil
}

// incomingNettingCredit records a post-royalty net coin transfer funded by transfer.To
// via UserIncomingApproval (overrideFromWithApproverAddress == true) that may be netted
// against matching deferred CollectionApproval.coinTransfers with identical (to, denom).
type incomingNettingCredit struct {
	to     string
	denom  string
	amount sdkmath.Int
}

type incomingNettingKey struct {
	to    string
	denom string
}

type resolvedIncomingCoinLeg struct {
	key    incomingNettingKey
	amount sdkmath.Int
}

type incomingNettingCandidate struct {
	approval        *types.UserIncomingApproval
	nettableLegs    []resolvedIncomingCoinLeg
	toInitiatorLegs []sdk.Coin
}

// incomingNettingContext holds the active, matching incoming approvals for a single
// recipient transfer leg that contain approver-funded fixed-destination coinTransfers
// eligible for scoped netting against deferred collection coinTransfers.
type incomingNettingContext struct {
	candidates []incomingNettingCandidate
}

// buildIncomingNettingContext inspects toUserBalance.IncomingApprovals and returns a
// non-nil context only when at least one prioritized, active incoming approval matches
// (TransferTimes, FromListId, InitiatedByListId, overlapping TokenIds/OwnershipTimes)
// and contains an approver-funded fixed-destination coinTransfer
// (overrideFromWithApproverAddress == true && !overrideToWithInitiator).
func (k Keeper) buildIncomingNettingContext(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transfer *types.Transfer,
	from string,
	to string,
	initiatedBy string,
	incomingApprovals []*types.UserIncomingApproval,
) *incomingNettingContext {
	if len(incomingApprovals) == 0 || collection == nil || transfer == nil {
		return nil
	}

	// Fast O(N) pre-scan with zero allocations when no approver-funded fixed-destination leg exists.
	hasCandidateCT := false
	for _, ap := range incomingApprovals {
		if ap == nil || ap.ApprovalCriteria == nil {
			continue
		}
		for _, ct := range ap.ApprovalCriteria.CoinTransfers {
			if ct != nil && ct.OverrideFromWithApproverAddress && !ct.OverrideToWithInitiator && len(ct.Coins) > 0 {
				hasCandidateCT = true
				break
			}
		}
		if hasCandidateCT {
			break
		}
	}
	if !hasCandidateCT {
		return nil
	}

	// Approvals with CoinTransfers are never auto-scannable (CollectionApprovalIsAutoScannable == false),
	// so only explicitly prioritized incoming approvals with matching versions can execute.
	prioritized := buildPrioritizedApprovalsLookup(transfer.PrioritizedApprovals, "incoming", to)
	if prioritized.count == 0 {
		return nil
	}

	_, initiatedByCanonical, err := bech32fast.AccAddressFromBech32WithCanonical(initiatedBy)
	if err != nil {
		return nil
	}

	currTimeU64 := uint64(ctx.BlockTime().UnixMilli())
	var candidates []incomingNettingCandidate

	for _, ap := range incomingApprovals {
		if ap == nil || ap.ApprovalCriteria == nil || len(ap.ApprovalCriteria.CoinTransfers) == 0 || len(ap.TokenIds) == 0 {
			continue
		}
		pa, ok := prioritized.get(ap.ApprovalId)
		if !ok || pa.Version.IsNil() || !pa.Version.Equal(ap.Version) {
			continue
		}
		if ap.ApprovalCriteria.RequireFromEqualsInitiatedBy && from != initiatedBy {
			continue
		}
		if ap.ApprovalCriteria.RequireFromDoesNotEqualInitiatedBy && from == initiatedBy {
			continue
		}
		currTimeFound, timeErr := types.SearchUintRangesForUint64(currTimeU64, ap.TransferTimes)
		if !currTimeFound || timeErr != nil {
			continue
		}
		fromMatch, fromErr := k.CheckAddresses(ctx, ap.FromListId, from)
		if fromErr != nil || !fromMatch {
			continue
		}
		initMatch, initErr := k.CheckAddresses(ctx, ap.InitiatedByListId, initiatedBy)
		if initErr != nil || !initMatch {
			continue
		}
		overlapping, ovErr := types.GetBalancesForIds(ctx, ap.TokenIds, ap.OwnershipTimes, transfer.Balances)
		if ovErr != nil || len(types.FilterZeroBalances(overlapping)) == 0 {
			continue
		}

		cts := ap.ApprovalCriteria.CoinTransfers
		if pb := ap.ApprovalCriteria.PredeterminedBalances; pb != nil &&
			!types.IsSequentialTransferBasicallyNil(pb.IncrementedBalances) &&
			pb.IncrementedBalances.AllowAmountScaling {
			inc := pb.IncrementedBalances
			baseBalances := inc.StartBalances
			if !inc.DurationFromTimestamp.IsNil() && !isUintZero(inc.DurationFromTimestamp) {
				var precalcOpts *types.PrecalculationOptions
				if transfer.PrecalculateBalancesFromApproval != nil {
					precalcOpts = transfer.PrecalculateBalancesFromApproval.PrecalculationOptions
				}
				computed, baseErr := types.IncrementBalances(ctx, inc, zeroUint, precalcOpts, collection)
				if baseErr != nil {
					continue
				}
				baseBalances = computed
			}
			mul, mulErr := k.calculateConversionMultiplier(ctx, transfer.Balances, baseBalances)
			if mulErr != nil || inc.MaxScalingMultiplier.IsNil() || isUintZero(inc.MaxScalingMultiplier) || mul.GT(inc.MaxScalingMultiplier) {
				continue
			}
			if mul.GT(oneUint) {
				scaled, scaleErr := scaleCoinTransfers(cts, mul)
				if scaleErr != nil {
					continue
				}
				cts = scaled
			}
		}

		var nettableLegs []resolvedIncomingCoinLeg
		var toInitiatorLegs []sdk.Coin
		for _, ct := range cts {
			if ct == nil || !ct.OverrideFromWithApproverAddress || len(ct.Coins) == 0 {
				continue
			}
			ctTo := ct.To
			if ct.OverrideToWithInitiator {
				ctTo = initiatedBy
			} else if types.IsMintAddress(ctTo) {
				ctTo = collection.MintEscrowAddress
			}
			_, toCanonical, toErr := bech32fast.AccAddressFromBech32WithCanonical(ctTo)
			if toErr != nil {
				continue
			}
			for _, coin := range ct.Coins {
				if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
					continue
				}
				if !ct.OverrideToWithInitiator {
					nettableLegs = append(nettableLegs, resolvedIncomingCoinLeg{
						key:    incomingNettingKey{to: toCanonical, denom: coin.Denom},
						amount: coin.Amount,
					})
				}
				if toCanonical == initiatedByCanonical {
					toInitiatorLegs = append(toInitiatorLegs, sdk.NewCoin(coin.Denom, coin.Amount))
				}
			}
		}

		if len(nettableLegs) > 0 {
			candidates = append(candidates, incomingNettingCandidate{
				approval:        ap,
				nettableLegs:    nettableLegs,
				toInitiatorLegs: toInitiatorLegs,
			})
		}
	}

	if len(candidates) == 0 {
		return nil
	}
	return &incomingNettingContext{candidates: candidates}
}

// computeMatchingIncomingCredits computes the per-(to, denom) post-royalty net credit
// upper bound and per-denom transfers to initiatedBy from active incoming candidates
// overlapping this specific collection approval's balance slice and UserApprovalSettings.
func (k Keeper) computeMatchingIncomingCredits(
	ctx sdk.Context,
	nettingCtx *incomingNettingContext,
	transferBalancesToCheck []*types.Balance,
	userApprovalSettings *types.UserApprovalSettings,
	initiatedBy string,
) (map[incomingNettingKey]sdkmath.Int, map[string]sdkmath.Int) {
	if nettingCtx == nil || len(nettingCtx.candidates) == 0 {
		return nil, nil
	}
	if userApprovalSettings != nil && userApprovalSettings.DisableUserCoinTransfers {
		return nil, nil
	}

	royaltyPercentage := royaltyZeroUint
	royaltyPayoutCanonical := ""
	if userApprovalSettings != nil && userApprovalSettings.UserRoyalties != nil {
		if userApprovalSettings.UserRoyalties.Percentage.IsNil() || userApprovalSettings.UserRoyalties.Percentage.GT(royaltyDivisorUint) {
			return nil, nil
		}
		royaltyPercentage = userApprovalSettings.UserRoyalties.Percentage
		if royaltyPercentage.GT(royaltyZeroUint) && userApprovalSettings.UserRoyalties.PayoutAddress != "" {
			if _, canonical, err := bech32fast.AccAddressFromBech32WithCanonical(userApprovalSettings.UserRoyalties.PayoutAddress); err == nil {
				royaltyPayoutCanonical = canonical
			}
		}
	}

	_, initiatedByCanonical, _ := bech32fast.AccAddressFromBech32WithCanonical(initiatedBy)

	var maxCredit map[incomingNettingKey]sdkmath.Int
	var maxToInitiator map[string]sdkmath.Int

	for _, cand := range nettingCtx.candidates {
		if userApprovalSettings != nil && len(userApprovalSettings.AllowedDenoms) > 0 {
			if _, err := validateUserAllowedDenoms(cand.approval.ApprovalCriteria.CoinTransfers, userApprovalSettings.AllowedDenoms); err != nil {
				continue
			}
		}
		ov, err := types.GetBalancesForIds(ctx, cand.approval.TokenIds, cand.approval.OwnershipTimes, transferBalancesToCheck)
		if err != nil || len(types.FilterZeroBalances(ov)) == 0 {
			continue
		}

		for _, leg := range cand.nettableLegs {
			royaltyAmt := sdkmath.ZeroInt()
			netAmt := leg.amount
			if royaltyPercentage.GT(royaltyZeroUint) {
				rAmt, remAmt, splitErr := CalculateRoyaltySplit(leg.amount, royaltyPercentage)
				if splitErr != nil {
					continue
				}
				royaltyAmt = rAmt
				netAmt = remAmt
			}
			if netAmt.IsPositive() {
				if maxCredit == nil {
					maxCredit = make(map[incomingNettingKey]sdkmath.Int)
				}
				if prev, ok := maxCredit[leg.key]; ok {
					maxCredit[leg.key] = prev.Add(netAmt)
				} else {
					maxCredit[leg.key] = netAmt
				}
			}
			if royaltyAmt.IsPositive() && royaltyPayoutCanonical != "" && royaltyPayoutCanonical == initiatedByCanonical {
				if maxToInitiator == nil {
					maxToInitiator = make(map[string]sdkmath.Int)
				}
				if prev, ok := maxToInitiator[leg.key.denom]; ok {
					maxToInitiator[leg.key.denom] = prev.Add(royaltyAmt)
				} else {
					maxToInitiator[leg.key.denom] = royaltyAmt
				}
			}
		}

		for _, coin := range cand.toInitiatorLegs {
			netAmt := coin.Amount
			if royaltyPercentage.GT(royaltyZeroUint) {
				_, remAmt, splitErr := CalculateRoyaltySplit(coin.Amount, royaltyPercentage)
				if splitErr != nil {
					continue
				}
				netAmt = remAmt
			}
			if netAmt.IsPositive() {
				if maxToInitiator == nil {
					maxToInitiator = make(map[string]sdkmath.Int)
				}
				if prev, ok := maxToInitiator[coin.Denom]; ok {
					maxToInitiator[coin.Denom] = prev.Add(netAmt)
				} else {
					maxToInitiator[coin.Denom] = netAmt
				}
			}
		}
	}

	return maxCredit, maxToInitiator
}

// partitionDeferredCollectionCoinTransfers splits collection coinTransfers into those
// that must execute immediately and those whose canonical (to, denom) matches an active
// incoming netting credit (strictly fixed-destination, initiator-funded legs).
func partitionDeferredCollectionCoinTransfers(
	coinTransfers []*types.CoinTransfer,
	collection *types.TokenCollection,
	maxMatchingCredit map[incomingNettingKey]sdkmath.Int,
) (immediate []*types.CoinTransfer, deferred []*types.CoinTransfer) {
	if len(coinTransfers) == 0 || len(maxMatchingCredit) == 0 {
		return coinTransfers, nil
	}

	hasAnyDeferred := false
	for _, ct := range coinTransfers {
		if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator || len(ct.Coins) == 0 {
			continue
		}
		to := ct.To
		if types.IsMintAddress(to) {
			to = collection.MintEscrowAddress
		}
		_, toCanonical, err := bech32fast.AccAddressFromBech32WithCanonical(to)
		if err != nil {
			continue
		}
		for _, coin := range ct.Coins {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				continue
			}
			if avail, ok := maxMatchingCredit[incomingNettingKey{to: toCanonical, denom: coin.Denom}]; ok && avail.IsPositive() {
				hasAnyDeferred = true
				break
			}
		}
		if hasAnyDeferred {
			break
		}
	}
	if !hasAnyDeferred {
		return coinTransfers, nil
	}

	for _, ct := range coinTransfers {
		if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator || len(ct.Coins) == 0 {
			immediate = append(immediate, ct)
			continue
		}
		to := ct.To
		if types.IsMintAddress(to) {
			to = collection.MintEscrowAddress
		}
		_, toCanonical, err := bech32fast.AccAddressFromBech32WithCanonical(to)
		if err != nil {
			immediate = append(immediate, ct)
			continue
		}

		var immCoins []*sdk.Coin
		var defCoins []*sdk.Coin
		for _, coin := range ct.Coins {
			if coin != nil && !coin.Amount.IsNil() && coin.Amount.IsPositive() {
				if avail, ok := maxMatchingCredit[incomingNettingKey{to: toCanonical, denom: coin.Denom}]; ok && avail.IsPositive() {
					defCoins = append(defCoins, coin)
					continue
				}
			}
			immCoins = append(immCoins, coin)
		}

		if len(defCoins) == 0 {
			immediate = append(immediate, ct)
		} else if len(immCoins) == 0 {
			deferred = append(deferred, ct)
		} else {
			immediate = append(immediate, &types.CoinTransfer{
				To:                              ct.To,
				Coins:                           immCoins,
				OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
				OverrideToWithInitiator:         ct.OverrideToWithInitiator,
			})
			deferred = append(deferred, &types.CoinTransfer{
				To:                              ct.To,
				Coins:                           defCoins,
				OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
				OverrideToWithInitiator:         ct.OverrideToWithInitiator,
			})
		}
	}

	return immediate, deferred
}

// checkDeferredCoinTransfersAffordability verifies that initiatedBy's current spendable
// balance plus matching incoming netting credits can cover the deferred coinTransfers.
// Returning an insufficient-balance error here lets greedy multi-approval fallback
// advance cleanly from an unaffordable approval to a subsequent affordable approval.
func (k Keeper) checkDeferredCoinTransfersAffordability(
	ctx sdk.Context,
	deferred []*types.CoinTransfer,
	collection *types.TokenCollection,
	initiatedBy string,
	maxMatchingCredit map[incomingNettingKey]sdkmath.Int,
	maxToInitiator map[string]sdkmath.Int,
) (string, error) {
	if len(deferred) == 0 || k.bankKeeper == nil {
		return "", nil
	}
	initiatedByAcc, _, err := bech32fast.AccAddressFromBech32WithCanonical(initiatedBy)
	if err != nil {
		return "", nil
	}

	remCredit := make(map[incomingNettingKey]sdkmath.Int, len(maxMatchingCredit))
	for key, val := range maxMatchingCredit {
		remCredit[key] = val
	}

	neededByDenom := make(map[string]sdkmath.Int)
	for _, ct := range deferred {
		if ct == nil {
			continue
		}
		to := ct.To
		if types.IsMintAddress(to) {
			to = collection.MintEscrowAddress
		}
		_, toCanonical, toErr := bech32fast.AccAddressFromBech32WithCanonical(to)
		if toErr != nil {
			continue
		}
		for _, coin := range ct.Coins {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				continue
			}
			if CheckStartsWithAliasDenom(coin.Denom) {
				continue
			}
			shortfall := coin.Amount
			key := incomingNettingKey{to: toCanonical, denom: coin.Denom}
			if avail, ok := remCredit[key]; ok && avail.IsPositive() {
				if avail.GTE(shortfall) {
					remCredit[key] = avail.Sub(shortfall)
					shortfall = sdkmath.ZeroInt()
				} else {
					shortfall = shortfall.Sub(avail)
					remCredit[key] = sdkmath.ZeroInt()
				}
			}
			if shortfall.IsPositive() {
				if prev, ok := neededByDenom[coin.Denom]; ok {
					neededByDenom[coin.Denom] = prev.Add(shortfall)
				} else {
					neededByDenom[coin.Denom] = shortfall
				}
			}
		}
	}

	if len(neededByDenom) == 0 {
		return "", nil
	}

	spendable := k.bankKeeper.SpendableCoins(ctx, initiatedByAcc)
	// Iterate deterministically over deferred slice order.
	for _, ct := range deferred {
		if ct == nil {
			continue
		}
		for _, coin := range ct.Coins {
			if coin == nil {
				continue
			}
			needed, ok := neededByDenom[coin.Denom]
			if !ok || !needed.IsPositive() {
				continue
			}
			avail := spendable.AmountOf(coin.Denom)
			if extra, hasExtra := maxToInitiator[coin.Denom]; hasExtra && extra.IsPositive() {
				avail = avail.Add(extra)
			}
			if avail.LT(needed) {
				detErrMsg := fmt.Sprintf("insufficient %s balance to complete transfer", formatDenomForDisplay(coin.Denom))
				return detErrMsg, sdkerrors.Wrap(types.ErrUnderflow, detErrMsg)
			}
		}
	}

	return "", nil
}

// validateCoinTransfersAliasCyclesAndDepth rejects coinTransfers with badgeslp: denoms
// that reference the same collection or any collection active in the transfer call stack,
// and enforces MaxTransferRecursionDepth.
func validateCoinTransfersAliasCyclesAndDepth(
	ctx sdk.Context,
	coinTransfers []*types.CoinTransfer,
	collection *types.TokenCollection,
) (string, error) {
	var (
		loadedStack bool
		callStack   transferCallStack
	)
	colIDIsU64 := !collection.CollectionId.IsNil() && collection.CollectionId.BigIntMut().IsUint64()
	var colIDU64 uint64
	if colIDIsU64 {
		colIDU64 = collection.CollectionId.BigIntMut().Uint64()
	}
	for _, coinTransfer := range coinTransfers {
		if coinTransfer == nil {
			continue
		}
		for _, coin := range coinTransfer.Coins {
			if coin != nil && CheckStartsWithAliasDenom(coin.Denom) {
				denomCollectionId, err := ParseDenomCollectionId(coin.Denom)
				if err == nil {
					if colIDIsU64 && denomCollectionId == colIDU64 {
						targetColId := sdkmath.NewUint(denomCollectionId)
						detErrMsg := fmt.Sprintf("coinTransfer denom %s references the same collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if !colIDIsU64 {
						targetColId := sdkmath.NewUint(denomCollectionId)
						if targetColId.Equal(collection.CollectionId) {
							detErrMsg := fmt.Sprintf("coinTransfer denom %s references the same collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
							return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
						}
					}
					if !loadedStack {
						callStack = getTransferCallStack(ctx)
						loadedStack = true
					}
					if callStack.containsUint64(denomCollectionId) {
						targetColId := sdkmath.NewUint(denomCollectionId)
						detErrMsg := fmt.Sprintf("coinTransfer denom %s re-enters active collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if callStack.depth >= MaxTransferRecursionDepth {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s would exceed maximum transfer recursion depth %d", coin.Denom, MaxTransferRecursionDepth)
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
				}
			}
		}
	}
	return "", nil
}

func (k Keeper) ExecuteCoinTransfers(
	ctx sdk.Context,
	coinTransfers []*types.CoinTransfer,
	transferMetadata TransferMetadata,
	coinTransfersUsed *[]CoinTransfers,
	collection *types.TokenCollection,
	userApprovalSettings *types.UserApprovalSettings,
) (string, error) {
	return k.executeCoinTransfersInternal(
		ctx,
		coinTransfers,
		transferMetadata,
		coinTransfersUsed,
		collection,
		userApprovalSettings,
		nil,
	)
}

func (k Keeper) executeCoinTransfersInternal(
	ctx sdk.Context,
	coinTransfers []*types.CoinTransfer,
	transferMetadata TransferMetadata,
	coinTransfersUsed *[]CoinTransfers,
	collection *types.TokenCollection,
	userApprovalSettings *types.UserApprovalSettings,
	incomingNettingCredits *[]incomingNettingCredit,
) (string, error) {
	initiatedBy := transferMetadata.InitiatedBy
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	if len(coinTransfers) == 0 {
		return "", nil
	}

	// Enforce UserApprovalSettings disable flag before inspecting coin entries
	if userApprovalSettings != nil && (approvalLevel == "incoming" || approvalLevel == "outgoing") {
		if userApprovalSettings.DisableUserCoinTransfers {
			detErrMsg := "user-level coin transfers are disabled by collection approval settings"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
	}

	// Validate coin transfer entries and nested coins before any dereference
	totalCoins := 0
	for _, coinTransfer := range coinTransfers {
		if coinTransfer == nil {
			detErrMsg := "coin transfer is nil"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		if len(coinTransfer.Coins) == 0 {
			detErrMsg := "coin transfer cannot have empty coins slice"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		totalCoins += len(coinTransfer.Coins)
		for _, coin := range coinTransfer.Coins {
			if coin == nil {
				detErrMsg := "coin in coin transfer is nil"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				detErrMsg := fmt.Sprintf("invalid coin denom: %s", coin.Denom)
				return detErrMsg, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
		}
	}

	// Enforce UserApprovalSettings allowed denoms from collection-level for user-level coin transfers
	if userApprovalSettings != nil && (approvalLevel == "incoming" || approvalLevel == "outgoing") {
		if detErrMsg, err := validateUserAllowedDenoms(coinTransfers, userApprovalSettings.AllowedDenoms); err != nil {
			return detErrMsg, err
		}
	}

	// Extract royalties from UserApprovalSettings
	royaltyPercentage := royaltyZeroUint
	royaltyPayoutAddress := ""
	if userApprovalSettings != nil && userApprovalSettings.UserRoyalties != nil {
		royaltyPercentage = userApprovalSettings.UserRoyalties.Percentage
		royaltyPayoutAddress = userApprovalSettings.UserRoyalties.PayoutAddress
	}

	if collection == nil {
		detErrMsg := "collection is nil"
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	if royaltyPercentage.IsNil() {
		detErrMsg := "royalty percentage is uninitialized"
		return detErrMsg, sdkerrors.Wrap(types.ErrUintUnititialized, detErrMsg)
	}

	// Validate royalty percentage doesn't exceed 100% (RoyaltyDivisor = 10000)
	// This prevents panic when royaltyAmount > coin.Amount in the subtraction below
	if royaltyPercentage.GT(royaltyDivisorUint) {
		detErrMsg := fmt.Sprintf("royalty percentage cannot exceed %d (100%%), got %s", RoyaltyDivisor, royaltyPercentage.String())
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	var (
		hasRoyalty       bool
		payoutAddressAcc sdk.AccAddress
		payoutAddressStr string
	)
	if royaltyPercentage.GT(royaltyZeroUint) {
		hasRoyalty = true
		if royaltyPayoutAddress == "" {
			detErrMsg := "payout address is required when royalty percentage is greater than 0"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
		}

		var err error
		payoutAddressAcc, payoutAddressStr, err = bech32fast.AccAddressFromBech32WithCanonical(royaltyPayoutAddress)
		if err != nil {
			return "", sdkerrors.Wrapf(err, "invalid payout address %s", royaltyPayoutAddress)
		}
	}

	// Reject coinTransfers with badgeslp: denoms that reference the same collection or any
	// collection already active in the transfer call stack (preventing 1-hop and multi-hop re-entrancy),
	// and enforce max transfer recursion depth.
	if detErrMsg, err := validateCoinTransfersAliasCyclesAndDepth(ctx, coinTransfers, collection); err != nil {
		return detErrMsg, err
	}

	// Enforce allowed denoms from params. If the allowlist is non-empty, every coin denom
	// must either appear in the list or use the badgeslp: alias prefix (always allowed).
	allowedDenoms := k.GetAllowedDenoms(ctx)
	if detErrMsg, err := validateParamsAllowedDenoms(coinTransfers, allowedDenoms); err != nil {
		return detErrMsg, err
	}

	// Pre-grow coinTransfersUsed slice capacity to avoid repeated reallocations on multi-coin transfers.
	if coinTransfersUsed != nil {
		needed := totalCoins
		if hasRoyalty {
			needed = totalCoins * 2
		}
		if cap(*coinTransfersUsed)-len(*coinTransfersUsed) < needed {
			grown := make([]CoinTransfers, len(*coinTransfersUsed), len(*coinTransfersUsed)+needed)
			copy(grown, *coinTransfersUsed)
			*coinTransfersUsed = grown
		}
	}

	// Lazily cache decoded invariant addresses while preserving exact error check order
	// (to -> initiatedBy -> approverAddress) on the first failing coinTransfer.
	var (
		hasInitiatedByAcc bool
		initiatedByAcc    sdk.AccAddress
		initiatedByStr    string

		hasApproverAcc bool
		approverAcc    sdk.AccAddress
		approverStr    string
	)

	// Execute coin transfers directly - if they fail, the cached context will rollback
	for _, coinTransfer := range coinTransfers {
		coinsToTransfer := coinTransfer.Coins

		to := coinTransfer.To
		if coinTransfer.OverrideToWithInitiator {
			to = initiatedBy
		} else if types.IsMintAddress(to) {
			// "Mint" in the to field auto-resolves to the collection's mint escrow address.
			// ValidateBasic allows Mint for coin transfer targets; the same resolution applies
			// for collection, incoming, and outgoing approval execution paths.
			to = collection.MintEscrowAddress
		}

		var (
			toAddressAcc sdk.AccAddress
			toAddressStr string
			err          error
		)
		if hasInitiatedByAcc && to == initiatedBy {
			toAddressAcc = initiatedByAcc
			toAddressStr = initiatedByStr
		} else {
			toAddressAcc, toAddressStr, err = bech32fast.AccAddressFromBech32WithCanonical(to)
			if err != nil {
				detErrMsg := fmt.Sprintf("invalid to address: %s", to)
				return detErrMsg, sdkerrors.Wrapf(err, "invalid to address: %s", to)
			}
		}

		if !hasInitiatedByAcc {
			if to == initiatedBy {
				initiatedByAcc = toAddressAcc
				initiatedByStr = toAddressStr
			} else {
				initiatedByAcc, initiatedByStr, err = bech32fast.AccAddressFromBech32WithCanonical(initiatedBy)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid initiatedBy address: %s", initiatedBy)
					return detErrMsg, sdkerrors.Wrapf(err, "invalid initiatedBy address: %s", initiatedBy)
				}
			}
			hasInitiatedByAcc = true
		}

		fromAddressAcc := initiatedByAcc
		fromAddressStr := initiatedByStr
		if coinTransfer.OverrideFromWithApproverAddress {
			// collection-level
			if approverAddress == "" && approvalLevel == "collection" {
				approverAddress = collection.MintEscrowAddress
			}

			if approverAddress == "" {
				detErrMsg := "approver address is required when overrideFromWithApproverAddress is true"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
			}

			if !hasApproverAcc {
				approverAcc, approverStr, err = bech32fast.AccAddressFromBech32WithCanonical(approverAddress)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid approver address: %s", approverAddress)
					return detErrMsg, sdkerrors.Wrapf(err, "invalid approver address: %s", approverAddress)
				}
				hasApproverAcc = true
			}
			fromAddressAcc = approverAcc
			fromAddressStr = approverStr
		}

		for _, coin := range coinsToTransfer {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}

			var royaltyAmountInt, remainingAmount sdkmath.Int
			if !hasRoyalty {
				royaltyAmountInt = sdkmath.ZeroInt()
				remainingAmount = coin.Amount
			} else {
				royaltyAmountInt, remainingAmount, err = CalculateRoyaltySplit(coin.Amount, royaltyPercentage)
				if err != nil {
					detErrMsg := err.Error()
					return detErrMsg, err
				}
			}

			var creditSink *[]incomingNettingCredit
			if incomingNettingCredits != nil &&
				approvalLevel == "incoming" &&
				coinTransfer.OverrideFromWithApproverAddress &&
				!coinTransfer.OverrideToWithInitiator &&
				fromAddressStr == transferMetadata.To {
				creditSink = incomingNettingCredits
			}

			err = k.sendCoinWithRoyaltyPredecoded(
				ctx,
				coin,
				royaltyAmountInt,
				remainingAmount,
				fromAddressAcc,
				fromAddressStr,
				toAddressAcc,
				toAddressStr,
				payoutAddressAcc,
				payoutAddressStr,
				coinTransfersUsed,
				creditSink,
			)
			if err != nil {
				// Extract a more descriptive error message if possible
				detErrMsg := fmt.Sprintf("insufficient %s balance to complete transfer", formatDenomForDisplay(coin.Denom))
				if err.Error() != "" {
					// If the error already has a descriptive message, use it
					return detErrMsg, sdkerrors.Wrap(types.ErrUnderflow, err.Error())
				}
				return detErrMsg, sdkerrors.Wrap(types.ErrUnderflow, detErrMsg)
			}
		}
	}

	return "", nil
}

// sendCoinWithRoyaltyPredecoded sends a coin with optional royalty deduction using
// pre-decoded Bech32 addresses and pre-formatted address strings.
func (k Keeper) sendCoinWithRoyaltyPredecoded(
	ctx sdk.Context,
	coin *sdk.Coin,
	royaltyAmountInt sdkmath.Int,
	remainingAmount sdkmath.Int,
	fromAddressAcc sdk.AccAddress,
	fromAddressStr string,
	toAddressAcc sdk.AccAddress,
	toAddressStr string,
	payoutAddressAcc sdk.AccAddress,
	payoutAddressStr string,
	coinTransfersUsed *[]CoinTransfers,
	incomingNettingCredits *[]incomingNettingCredit,
) error {
	// Send royalty to payout address
	if !royaltyAmountInt.IsZero() {
		royaltyCoin := sdk.NewCoin(coin.Denom, royaltyAmountInt)

		err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, fromAddressAcc, payoutAddressAcc, &royaltyCoin)
		if err != nil {
			return sdkerrors.Wrapf(err, "error sending royalty to payout address")
		}

		*coinTransfersUsed = append(*coinTransfersUsed, CoinTransfers{
			From:   fromAddressStr,
			To:     payoutAddressStr,
			Amount: royaltyAmountInt.String(),
			Denom:  coin.Denom,
		})
	}

	// Send remaining amount to recipient
	if !remainingAmount.IsZero() {
		remainingCoin := sdk.NewCoin(coin.Denom, remainingAmount)

		err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, fromAddressAcc, toAddressAcc, &remainingCoin)
		if err != nil {
			return sdkerrors.Wrapf(err, "error sending remaining amount to recipient")
		}

		*coinTransfersUsed = append(*coinTransfersUsed, CoinTransfers{
			From:   fromAddressStr,
			To:     toAddressStr,
			Amount: remainingAmount.String(),
			Denom:  coin.Denom,
		})

		// Credit ONLY the actual post-royalty net amount received by ct.To.
		if incomingNettingCredits != nil {
			*incomingNettingCredits = append(*incomingNettingCredits, incomingNettingCredit{
				to:     toAddressStr,
				denom:  coin.Denom,
				amount: remainingAmount,
			})
		}
	}

	return nil
}

// sendCoinWithRoyalty handles sending a coin with royalty deduction
// It sends the royalty to the payout address and the remaining amount to the recipient
func (k Keeper) sendCoinWithRoyalty(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	coin *sdk.Coin,
	royaltyAmountInt sdkmath.Int,
	remainingAmount sdkmath.Int,
	fromAddressAcc sdk.AccAddress,
	toAddressAcc sdk.AccAddress,
	royaltyPayoutAddress string,
	coinTransfersUsed *[]CoinTransfers,
) error {
	var (
		payoutAddressAcc sdk.AccAddress
		payoutAddressStr string
		err              error
	)
	if !royaltyAmountInt.IsZero() {
		payoutAddressAcc, payoutAddressStr, err = bech32fast.AccAddressFromBech32WithCanonical(royaltyPayoutAddress)
		if err != nil {
			return sdkerrors.Wrapf(err, "invalid royalty payout address: %s", royaltyPayoutAddress)
		}
	}
	return k.sendCoinWithRoyaltyPredecoded(
		ctx,
		coin,
		royaltyAmountInt,
		remainingAmount,
		fromAddressAcc,
		fromAddressAcc.String(),
		toAddressAcc,
		toAddressAcc.String(),
		payoutAddressAcc,
		payoutAddressStr,
		coinTransfersUsed,
		nil,
	)
}

// executeNettedCollectionCoinTransfers applies strictly scoped post-royalty credits from
// UserIncomingApproval (overrideFromWithApproverAddress == true) against deferred
// CollectionApproval.coinTransfers with matching (to, denom), then executes any remaining
// unnetted shortfall from initiatedBy via ExecuteCoinTransfers.
func (k Keeper) executeNettedCollectionCoinTransfers(
	ctx sdk.Context,
	deferredCoinTransfers []*types.CoinTransfer,
	credits []incomingNettingCredit,
	transferMetadata TransferMetadata,
	coinTransfersUsed *[]CoinTransfers,
	collection *types.TokenCollection,
) (string, error) {
	if len(deferredCoinTransfers) == 0 {
		return "", nil
	}
	if collection == nil {
		detErrMsg := "collection is nil"
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	// Defensively reject nil entries and approver-funded (mint escrow) coinTransfers
	// regardless of whether credits are present, as only initiator-funded legs may be deferred.
	for _, ct := range deferredCoinTransfers {
		if ct == nil {
			detErrMsg := "coin transfer is nil"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		if ct.OverrideFromWithApproverAddress {
			detErrMsg := "deferred collection coin transfer cannot set overrideFromWithApproverAddress"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
	}

	// Fast path: no eligible incoming credits -> execute all deferred coin transfers directly.
	if len(credits) == 0 {
		return k.ExecuteCoinTransfers(ctx, deferredCoinTransfers, transferMetadata, coinTransfersUsed, collection, nil)
	}

	// Pre-validate structure, denoms, cyclic alias checks, params allowlist, and addresses
	// across ALL deferred coinTransfers so netting can never bypass validation.
	for _, ct := range deferredCoinTransfers {
		if len(ct.Coins) == 0 {
			detErrMsg := "coin transfer cannot have empty coins slice"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		for _, coin := range ct.Coins {
			if coin == nil {
				detErrMsg := "coin in coin transfer is nil"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				detErrMsg := fmt.Sprintf("invalid coin denom: %s", coin.Denom)
				return detErrMsg, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
		}
	}
	if detErrMsg, err := validateCoinTransfersAliasCyclesAndDepth(ctx, deferredCoinTransfers, collection); err != nil {
		return detErrMsg, err
	}
	if detErrMsg, err := validateParamsAllowedDenoms(deferredCoinTransfers, k.GetAllowedDenoms(ctx)); err != nil {
		return detErrMsg, err
	}

	available := make(map[incomingNettingKey]sdkmath.Int, len(credits))
	for _, c := range credits {
		if c.amount.IsNil() || !c.amount.IsPositive() {
			continue
		}
		key := incomingNettingKey{to: c.to, denom: c.denom}
		if prev, ok := available[key]; ok {
			available[key] = prev.Add(c.amount)
		} else {
			available[key] = c.amount
		}
	}

	initiatedBy := transferMetadata.InitiatedBy
	unnetted := make([]*types.CoinTransfer, 0, len(deferredCoinTransfers))

	for _, ct := range deferredCoinTransfers {
		to := ct.To
		if ct.OverrideToWithInitiator {
			to = initiatedBy
		} else if types.IsMintAddress(to) {
			to = collection.MintEscrowAddress
		}
		_, toCanonical, err := bech32fast.AccAddressFromBech32WithCanonical(to)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid to address: %s", to)
			return detErrMsg, sdkerrors.Wrapf(err, "invalid to address: %s", to)
		}

		// Fixed-destination incoming credits never net against overrideToWithInitiator legs.
		if ct.OverrideToWithInitiator {
			unnetted = append(unnetted, ct)
			continue
		}

		var remainingCoins []*sdk.Coin
		for _, coin := range ct.Coins {
			key := incomingNettingKey{to: toCanonical, denom: coin.Denom}
			if avail, ok := available[key]; ok && avail.IsPositive() {
				if avail.GTE(coin.Amount) {
					available[key] = avail.Sub(coin.Amount)
					continue
				}
				shortfall := coin.Amount.Sub(avail)
				available[key] = sdkmath.ZeroInt()
				remainingCoin := sdk.NewCoin(coin.Denom, shortfall)
				remainingCoins = append(remainingCoins, &remainingCoin)
				continue
			}
			remainingCoins = append(remainingCoins, coin)
		}

		if len(remainingCoins) > 0 {
			unnetted = append(unnetted, &types.CoinTransfer{
				To:                              ct.To,
				Coins:                           remainingCoins,
				OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
				OverrideToWithInitiator:         ct.OverrideToWithInitiator,
			})
		}
	}

	if len(unnetted) == 0 {
		return "", nil
	}

	return k.ExecuteCoinTransfers(ctx, unnetted, transferMetadata, coinTransfersUsed, collection, nil)
}

// scaleCoinTransfers multiplies all coin amounts by the given integer multiplier.
// Used by allowAmountScaling to scale payments proportionally with transfer quantity.
func scaleCoinTransfers(base []*types.CoinTransfer, multiplier sdkmath.Uint) ([]*types.CoinTransfer, error) {
	if multiplier.IsNil() || isUintZero(multiplier) {
		return []*types.CoinTransfer{}, nil
	}

	multiplierBI := multiplier.BigIntMut()
	mulIsU64 := multiplierBI.IsUint64()
	var mulU64 uint64
	if mulIsU64 {
		mulU64 = multiplierBI.Uint64()
	}

	scaled := make([]*types.CoinTransfer, len(base))
	for i, ct := range base {
		if ct == nil {
			return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer is nil")
		}
		scaledCoins := make([]*sdk.Coin, len(ct.Coins))
		for j, coin := range ct.Coins {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "coin amount must be positive")
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
			amtBI := coin.Amount.BigIntMut()
			var scaledInt sdkmath.Int
			if mulIsU64 && amtBI.IsUint64() {
				hi, lo := bits.Mul64(amtBI.Uint64(), mulU64)
				if hi == 0 {
					scaledInt = sdkmath.NewIntFromUint64(lo)
				} else {
					var prod big.Int
					prod.Mul(amtBI, multiplierBI)
					scaledInt = sdkmath.NewIntFromBigInt(&prod)
				}
			} else {
				var scaledAmt big.Int
				scaledAmt.Mul(amtBI, multiplierBI)
				if scaledAmt.BitLen() > sdkmath.MaxBitLen {
					return nil, sdkerrors.Wrap(types.ErrOverflow, "scaled coin transfer amount exceeds 256-bit maximum")
				}
				scaledInt = sdkmath.NewIntFromBigInt(&scaledAmt)
			}
			scaledCoin := sdk.NewCoin(coin.Denom, scaledInt)
			scaledCoins[j] = &scaledCoin
		}
		scaled[i] = &types.CoinTransfer{
			To:                              ct.To,
			Coins:                           scaledCoins,
			OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
			OverrideToWithInitiator:         ct.OverrideToWithInitiator,
		}
	}
	return scaled, nil
}
