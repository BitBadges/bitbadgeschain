package keeper

import (
	"bytes"
	"context"
	"fmt"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func uintOrZero(u sdkmath.Uint) sdkmath.Uint {
	if u.IsNil() {
		return sdkmath.ZeroUint()
	}
	return u
}

func (k msgServer) GrantCoinPullAllowance(goCtx context.Context, msg *types.MsgGrantCoinPullAllowance) (*types.MsgGrantCoinPullAllowanceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}

	collection, found := k.GetCollectionFromStore(ctx, msg.CollectionId)
	if !found {
		return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "collection %s not found", msg.CollectionId.String())
	}
	if types.GetIsArchived(ctx, collection) {
		return nil, sdkerrors.Wrap(ErrCollectionIsArchived, "collection is archived")
	}

	// Reject duplicate allowanceId for (subscriber, collectionId) to prevent silent clobbering.
	if _, exists := k.GetCoinPullAllowanceFromStore(ctx, msg.Subscriber, msg.CollectionId, msg.AllowanceId); exists {
		return nil, sdkerrors.Wrapf(types.ErrPullAllowanceExists, "allowance %s already exists for subscriber %s on collection %s",
			msg.AllowanceId, msg.Subscriber, msg.CollectionId.String())
	}

	var approval *types.CollectionApproval
	for _, a := range collection.CollectionApprovals {
		if a != nil && a.ApprovalId == msg.ApprovalId {
			approval = a
			break
		}
	}
	if approval == nil {
		return nil, sdkerrors.Wrapf(types.ErrNotFound, "approval %s not found on collection %s", msg.ApprovalId, msg.CollectionId.String())
	}

	terms, termsHash, inc, err := k.ComputePullAllowanceTerms(collection, approval)
	if err != nil {
		return nil, err
	}

	beneficiary := msg.Beneficiary
	if beneficiary == "" {
		beneficiary = msg.Subscriber
	}

	quantity := uintOrZero(msg.Quantity)
	if quantity.IsZero() {
		quantity = sdkmath.OneUint()
	}
	if quantity.GT(sdkmath.OneUint()) {
		if !inc.AllowAmountScaling || inc.MaxScalingMultiplier.IsNil() || inc.MaxScalingMultiplier.IsZero() {
			return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "quantity > 1 requires target approval to enable allowAmountScaling with maxScalingMultiplier > 0")
		}
		if quantity.GT(inc.MaxScalingMultiplier) {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "quantity %s exceeds approval maxScalingMultiplier %s",
				quantity.String(), inc.MaxScalingMultiplier.String())
		}
	}

	chargeWindowBefore := uintOrZero(msg.ChargeWindowBeforeMs)
	if chargeWindowBefore.GT(terms.PeriodLengthMs) {
		return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "chargeWindowBeforeMs cannot exceed periodLengthMs")
	}

	graceWindowAfter := uintOrZero(msg.GraceWindowAfterMs)
	validUntil := uintOrZero(msg.ValidUntilMs)
	maxExecutorFee := uintOrZero(msg.MaxExecutorFee)

	// Fast-fail if maxAmountPerPeriod cannot even cover unitPrice * quantity + 1x protocol fee (0.1%)
	unitTotalBig := new(big.Int).Mul(terms.TotalPricePerUnit.BigInt(), quantity.BigInt())
	if unitTotalBig.BitLen() > sdkmath.MaxBitLen {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "pull allowance unitTotal exceeds 256-bit max")
	}
	minProtocolFeeBig := new(big.Int).Quo(unitTotalBig, big.NewInt(ProtocolFeeDenominator))
	minRequiredCapBig := new(big.Int).Add(unitTotalBig, minProtocolFeeBig)
	if minRequiredCapBig.BitLen() > sdkmath.MaxBitLen {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "pull allowance minimum cap exceeds 256-bit max")
	}
	if msg.MaxAmountPerPeriod.BigInt().Cmp(minRequiredCapBig) < 0 {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest,
			"maxAmountPerPeriod %s is below required base pull + 0.1%% protocol fee (%s + %s = %s)",
			msg.MaxAmountPerPeriod.String(), unitTotalBig.String(), minProtocolFeeBig.String(), minRequiredCapBig.String())
	}

	allowance := &types.CoinPullAllowance{
		AllowanceId:          msg.AllowanceId,
		Subscriber:           msg.Subscriber,
		Beneficiary:          beneficiary,
		CollectionId:         msg.CollectionId,
		ApprovalId:           msg.ApprovalId,
		ApprovalVersion:      approval.Version,
		TermsHash:            termsHash,
		Denom:                terms.Denom,
		MaxAmountPerPeriod:   msg.MaxAmountPerPeriod,
		Quantity:             quantity,
		StartTimeMs:          msg.StartTimeMs,
		PeriodLengthMs:       terms.PeriodLengthMs,
		ChargeWindowBeforeMs: chargeWindowBefore,
		GraceWindowAfterMs:   graceWindowAfter,
		ValidUntilMs:         validUntil,
		MaxExecutorFee:       maxExecutorFee,
		Revoked:              false,
		LastPulledPeriodIdx:  sdkmath.ZeroUint(),
		HasPulledOnce:        false,
		SpentInLastPeriod:    sdkmath.ZeroUint(),
	}

	if err := k.SetCoinPullAllowanceInStore(ctx, allowance); err != nil {
		return nil, err
	}

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute(sdk.AttributeKeySender, msg.Subscriber),
		sdk.NewAttribute("msg_type", "grant_coin_pull_allowance"),
		sdk.NewAttribute("allowance_id", allowance.AllowanceId),
		sdk.NewAttribute("subscriber", allowance.Subscriber),
		sdk.NewAttribute("beneficiary", allowance.Beneficiary),
		sdk.NewAttribute("collection_id", allowance.CollectionId.String()),
		sdk.NewAttribute("approval_id", allowance.ApprovalId),
		sdk.NewAttribute("approval_version", allowance.ApprovalVersion.String()),
		sdk.NewAttribute("denom", allowance.Denom),
		sdk.NewAttribute("quantity", allowance.Quantity.String()),
	)

	return &types.MsgGrantCoinPullAllowanceResponse{Allowance: allowance}, nil
}

func (k msgServer) RevokeCoinPullAllowance(goCtx context.Context, msg *types.MsgRevokeCoinPullAllowance) (*types.MsgRevokeCoinPullAllowanceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}

	allowance, found := k.GetCoinPullAllowanceFromStore(ctx, msg.Subscriber, msg.CollectionId, msg.AllowanceId)
	if !found {
		return nil, sdkerrors.Wrapf(types.ErrPullAllowanceNotFound, "allowance %s not found", msg.AllowanceId)
	}
	if allowance.Subscriber != msg.Subscriber {
		return nil, sdkerrors.Wrap(types.ErrUnauthorized, "only subscriber may revoke coin pull allowance")
	}

	allowance.Revoked = true
	if err := k.SetCoinPullAllowanceInStore(ctx, allowance); err != nil {
		return nil, err
	}

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute(sdk.AttributeKeySender, msg.Subscriber),
		sdk.NewAttribute("msg_type", "revoke_coin_pull_allowance"),
		sdk.NewAttribute("allowance_id", allowance.AllowanceId),
		sdk.NewAttribute("subscriber", allowance.Subscriber),
		sdk.NewAttribute("beneficiary", allowance.Beneficiary),
		sdk.NewAttribute("collection_id", allowance.CollectionId.String()),
	)

	return &types.MsgRevokeCoinPullAllowanceResponse{}, nil
}

func (k msgServer) ExecuteCoinPullAllowance(goCtx context.Context, msg *types.MsgExecuteCoinPullAllowance) (*types.MsgExecuteCoinPullAllowanceResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}

	allowance, found := k.GetCoinPullAllowanceFromStore(ctx, msg.Subscriber, msg.CollectionId, msg.AllowanceId)
	if !found {
		return nil, sdkerrors.Wrapf(types.ErrPullAllowanceNotFound, "allowance %s not found", msg.AllowanceId)
	}
	if allowance.Revoked {
		return nil, sdkerrors.Wrap(types.ErrPullAllowanceRevoked, "allowance has been revoked")
	}

	now := safeBlockTimeMs(ctx)
	if !allowance.ValidUntilMs.IsNil() && !allowance.ValidUntilMs.IsZero() && now.GT(allowance.ValidUntilMs) {
		return nil, sdkerrors.Wrapf(types.ErrPullAllowanceExpired, "current time %s exceeds validUntilMs %s", now.String(), allowance.ValidUntilMs.String())
	}

	collection, found := k.GetCollectionFromStore(ctx, allowance.CollectionId)
	if !found {
		return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "collection %s not found", allowance.CollectionId.String())
	}
	if types.GetIsArchived(ctx, collection) {
		return nil, sdkerrors.Wrap(ErrCollectionIsArchived, "collection is archived")
	}

	var approval *types.CollectionApproval
	for _, a := range collection.CollectionApprovals {
		if a != nil && a.ApprovalId == allowance.ApprovalId {
			approval = a
			break
		}
	}
	if approval == nil {
		return nil, sdkerrors.Wrapf(types.ErrTermsMutated, "target approval %s no longer exists", allowance.ApprovalId)
	}

	// Strict mutation immunity: both approvalVersion and canonical SHA-256 termsHash MUST match!
	if !approval.Version.Equal(allowance.ApprovalVersion) {
		return nil, sdkerrors.Wrapf(types.ErrTermsMutated,
			"approval %s version mutated: expected %s, got %s",
			approval.ApprovalId, allowance.ApprovalVersion.String(), approval.Version.String())
	}
	terms, liveHash, inc, err := k.ComputePullAllowanceTerms(collection, approval)
	if err != nil {
		return nil, sdkerrors.Wrapf(types.ErrTermsMutated, "approval terms no longer valid: %s", err.Error())
	}
	if !bytes.Equal(liveHash, allowance.TermsHash) {
		return nil, sdkerrors.Wrap(types.ErrTermsMutated, "live approval termsHash does not match pinned allowance termsHash")
	}

	// Verify approval transfer time and beneficiary eligibility
	if foundTime, err := types.SearchUintRangesForUint(now, approval.TransferTimes); !foundTime || err != nil {
		return nil, sdkerrors.Wrap(ErrDisallowedTransfer, "current block time is outside approval transferTimes")
	}
	if !k.CheckIfAddressesMatchCollectionListIds(ctx, approval, types.MintAddress, allowance.Beneficiary, msg.Executor) {
		return nil, sdkerrors.Wrap(ErrDisallowedTransfer, "addresses do not match collection approval list IDs")
	}

	// Validate executor fee
	reqFee := uintOrZero(msg.RequestedExecutorFee)
	maxExecFee := uintOrZero(allowance.MaxExecutorFee)
	if reqFee.GT(maxExecFee) {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "requestedExecutorFee %s exceeds maxExecutorFee %s", reqFee.String(), maxExecFee.String())
	}
	feeRecipient := msg.ExecutorFeeAddress
	if feeRecipient == "" {
		feeRecipient = msg.Executor
	}
	var feeRecipientAcc sdk.AccAddress
	if reqFee.GT(sdkmath.ZeroUint()) {
		feeRecipientAcc, err = sdk.AccAddressFromBech32(feeRecipient)
		if err != nil {
			return nil, sdkerrors.Wrapf(types.ErrInvalidAddress, "invalid executor fee recipient: %s", feeRecipient)
		}
	}

	// Compute next period index and check pre-expiry charge window OR post-expiry grace window
	nextPeriodIdx := sdkmath.ZeroUint()
	if allowance.HasPulledOnce {
		nextPeriodIdx = allowance.LastPulledPeriodIdx.Add(sdkmath.OneUint())
	}

	periodOffsetBig := new(big.Int).Mul(nextPeriodIdx.BigInt(), allowance.PeriodLengthMs.BigInt())
	periodStartBig := new(big.Int).Add(allowance.StartTimeMs.BigInt(), periodOffsetBig)
	if !periodStartBig.IsUint64() {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "period start timestamp overflow")
	}
	periodStart := sdkmath.NewUintFromBigInt(periodStartBig)

	chargeBefore := uintOrZero(allowance.ChargeWindowBeforeMs)
	var preWindowStart sdkmath.Uint
	if chargeBefore.GTE(periodStart) {
		preWindowStart = sdkmath.ZeroUint()
	} else {
		preWindowStart = periodStart.Sub(chargeBefore)
	}

	graceAfter := uintOrZero(allowance.GraceWindowAfterMs)
	graceEndBig := new(big.Int).Add(periodStart.BigInt(), graceAfter.BigInt())
	if !graceEndBig.IsUint64() {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "grace window end overflow")
	}
	graceWindowEnd := sdkmath.NewUintFromBigInt(graceEndBig)

	var mintStart sdkmath.Uint
	inGraceReanchor := false
	if now.GTE(preWindowStart) && now.LT(periodStart) {
		// Pre-expiry seamless renewal window: exact [periodStart, periodStart + L - 1]
		mintStart = periodStart
	} else if now.GTE(periodStart) && now.LTE(graceWindowEnd) {
		// Post-expiry dunning/grace window: re-anchor at payment time [now, now + L - 1]
		mintStart = now
		inGraceReanchor = now.GT(periodStart)
	} else {
		return nil, sdkerrors.Wrapf(types.ErrOutsideChargePeriod,
			"block time %s outside pre-expiry [%s, %s) and grace [%s, %s] windows",
			now.String(), preWindowStart.String(), periodStart.String(), periodStart.String(), graceWindowEnd.String())
	}

	mintEndBig := new(big.Int).Add(mintStart.BigInt(), allowance.PeriodLengthMs.BigInt())
	mintEndBig.Sub(mintEndBig, big.NewInt(1))
	if !mintEndBig.IsUint64() {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "mint end timestamp overflow")
	}
	mintEnd := sdkmath.NewUintFromBigInt(mintEndBig)

	// Double-charge protection: reject if beneficiary already owns ANY active balance of target
	// token(s) overlapping the minted period [mintStart, mintEnd] (not just mintStart alone).
	targetTokenIds := inc.StartBalances[0].TokenIds
	beneficiaryStore, _, err := k.GetBalanceOrApplyDefault(ctx, collection, allowance.Beneficiary)
	if err != nil {
		return nil, err
	}
	existingOverlap, err := types.GetBalancesForIds(ctx, targetTokenIds, []*types.UintRange{{Start: mintStart, End: mintEnd}}, beneficiaryStore.Balances)
	if err != nil {
		return nil, err
	}
	if len(types.FilterZeroBalances(existingOverlap)) > 0 {
		return nil, sdkerrors.Wrapf(ErrDisallowedTransfer, "beneficiary %s already owns active balance overlapping period [%s, %s]", allowance.Beneficiary, mintStart.String(), mintEnd.String())
	}

	// Enforce allowed denoms from params
	allowedDenoms := k.GetAllowedDenoms(ctx)
	if len(allowedDenoms) > 0 && !CheckStartsWithAliasDenom(allowance.Denom) {
		allowed := false
		for _, d := range allowedDenoms {
			if d == allowance.Denom {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "denom %s is not in allowed denoms", allowance.Denom)
		}
	}

	// Compute exact 256-bit direct-pull amounts with SINGLE 0.1% protocol fee (halving v1's 2x fee!)
	quantity := uintOrZero(allowance.Quantity)
	if quantity.IsZero() {
		quantity = sdkmath.OneUint()
	}
	pullTotalBig := new(big.Int).Mul(terms.TotalPricePerUnit.BigInt(), quantity.BigInt())
	if pullTotalBig.BitLen() > sdkmath.MaxBitLen {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "pull total exceeds 256-bit max")
	}
	pullTotal := sdkmath.NewUintFromBigInt(pullTotalBig)

	protocolFee := pullTotal.Quo(sdkmath.NewUint(ProtocolFeeDenominator))
	totalDebitBig := new(big.Int).Add(pullTotal.BigInt(), protocolFee.BigInt())
	totalDebitBig.Add(totalDebitBig, reqFee.BigInt())
	if totalDebitBig.BitLen() > sdkmath.MaxBitLen {
		return nil, sdkerrors.Wrap(types.ErrOverflow, "total debit exceeds 256-bit max")
	}
	totalDebit := sdkmath.NewUintFromBigInt(totalDebitBig)

	if totalDebit.GT(allowance.MaxAmountPerPeriod) {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest,
			"total debit %s (pull %s + protocolFee %s + executorFee %s) exceeds maxAmountPerPeriod %s",
			totalDebit.String(), pullTotal.String(), protocolFee.String(), reqFee.String(), allowance.MaxAmountPerPeriod.String())
	}

	subscriberAcc, err := sdk.AccAddressFromBech32(allowance.Subscriber)
	if err != nil {
		return nil, err
	}

	// Check subscriber spendable balance BEFORE mutating state:
	// If insufficient, return structured PULL_OUTCOME_INSUFFICIENT_BALANCE without bricking
	// the allowance or consuming period quota!
	var spendable sdkmath.Int
	if CheckStartsWithAliasDenom(allowance.Denom) {
		balCoin, balErr := k.sendManagerKeeper.GetBalanceWithAliasRouting(ctx, subscriberAcc, allowance.Denom)
		if balErr != nil {
			spendable = sdkmath.ZeroInt()
		} else {
			spendable = balCoin.Amount
		}
	} else {
		spendable = k.bankKeeper.SpendableCoins(ctx, subscriberAcc).AmountOf(allowance.Denom)
	}
	if spendable.BigInt().Cmp(totalDebit.BigInt()) < 0 {
		EmitMessageAndIndexerEvents(ctx,
			sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
			sdk.NewAttribute("event_type", "pull_renewal_insufficient_balance"),
			sdk.NewAttribute("allowance_id", allowance.AllowanceId),
			sdk.NewAttribute("subscriber", allowance.Subscriber),
			sdk.NewAttribute("beneficiary", allowance.Beneficiary),
			sdk.NewAttribute("collection_id", allowance.CollectionId.String()),
			sdk.NewAttribute("denom", allowance.Denom),
			sdk.NewAttribute("required_amount", totalDebit.String()),
			sdk.NewAttribute("available_amount", spendable.String()),
			sdk.NewAttribute("period_idx", nextPeriodIdx.String()),
		)
		return &types.MsgExecuteCoinPullAllowanceResponse{
			Outcome:       types.PullOutcome_PULL_OUTCOME_INSUFFICIENT_BALANCE,
			ChargedAmount: sdkmath.ZeroUint(),
			ProtocolFee:   sdkmath.ZeroUint(),
			ExecutorFee:   sdkmath.ZeroUint(),
			PeriodIdx:     nextPeriodIdx,
		}, nil
	}

	// Execute direct subscriber -> merchant debits + 1x protocol fee + token mint atomically!
	atomic := evmcompat.NewAtomicContext(ctx)
	cachedCtx := atomic.Ctx()

	for _, payout := range terms.Payouts {
		toStr := payout.To
		if types.IsMintAddress(toStr) {
			toStr = collection.MintEscrowAddress
		}
		toAcc, err := sdk.AccAddressFromBech32(toStr)
		if err != nil {
			atomic.Rollback()
			return nil, sdkerrors.Wrapf(types.ErrInvalidAddress, "invalid payout address %s", toStr)
		}
		for _, c := range payout.Coins {
			scaledAmt := new(big.Int).Mul(c.Amount.BigInt(), quantity.BigInt())
			payoutCoin := sdk.NewCoin(c.Denom, sdkmath.NewIntFromBigInt(scaledAmt))
			if err := k.sendManagerKeeper.SendCoinWithAliasRouting(cachedCtx, subscriberAcc, toAcc, &payoutCoin); err != nil {
				atomic.Rollback()
				return nil, sdkerrors.Wrapf(types.ErrUnderflow, "direct pull payout failed: %s", err.Error())
			}
		}
	}

	if reqFee.GT(sdkmath.ZeroUint()) {
		feeCoin := sdk.NewCoin(allowance.Denom, sdkmath.NewIntFromBigInt(reqFee.BigInt()))
		if err := k.sendManagerKeeper.SendCoinWithAliasRouting(cachedCtx, subscriberAcc, feeRecipientAcc, &feeCoin); err != nil {
			atomic.Rollback()
			return nil, sdkerrors.Wrapf(types.ErrUnderflow, "executor fee transfer failed: %s", err.Error())
		}
	}

	if protocolFee.GT(sdkmath.ZeroUint()) {
		protoCoins := sdk.NewCoins(sdk.NewCoin(allowance.Denom, sdkmath.NewIntFromBigInt(protocolFee.BigInt())))
		if err := k.sendManagerKeeper.FundCommunityPoolWithAliasRouting(cachedCtx, subscriberAcc, protoCoins); err != nil {
			atomic.Rollback()
			return nil, sdkerrors.Wrapf(err, "protocol fee funding failed")
		}
	}

	// Mint `quantity` tokens of targetTokenIds for [mintStart, mintEnd] to beneficiary
	mintedRange := &types.UintRange{Start: mintStart, End: mintEnd}
	mintedBalances := []*types.Balance{{
		Amount:         quantity,
		TokenIds:       types.DeepCopyUintRanges(targetTokenIds),
		OwnershipTimes: []*types.UintRange{mintedRange},
	}}
	if err := types.ValidateBalancesWithinValidTokenIds(mintedBalances, collection.ValidTokenIds); err != nil {
		atomic.Rollback()
		return nil, err
	}

	beneficiaryStore, _, err = k.GetBalanceOrApplyDefault(cachedCtx, collection, allowance.Beneficiary)
	if err != nil {
		atomic.Rollback()
		return nil, err
	}
	beneficiaryStore.Balances, err = types.AddBalances(cachedCtx, beneficiaryStore.Balances, mintedBalances)
	if err != nil {
		atomic.Rollback()
		return nil, err
	}
	if err := k.SetBalanceForAddress(cachedCtx, collection, allowance.Beneficiary, beneficiaryStore); err != nil {
		atomic.Rollback()
		return nil, err
	}

	totalStore, _, err := k.GetBalanceOrApplyDefault(cachedCtx, collection, types.TotalAddress)
	if err != nil {
		atomic.Rollback()
		return nil, err
	}
	totalStore.Balances, err = types.AddBalances(cachedCtx, totalStore.Balances, mintedBalances)
	if err != nil {
		atomic.Rollback()
		return nil, err
	}
	if err := k.SetBalanceForAddress(cachedCtx, collection, types.TotalAddress, totalStore); err != nil {
		atomic.Rollback()
		return nil, err
	}
	if err := k.IncrementCirculatingSupplyOnMint(cachedCtx, collection.CollectionId, mintedBalances); err != nil {
		atomic.Rollback()
		return nil, err
	}

	if err := k.CheckPostTransferInvariants(cachedCtx, collection, types.MintAddress, []string{allowance.Beneficiary}, msg.Executor); err != nil {
		atomic.Rollback()
		return nil, err
	}

	// Update allowance tracking state
	allowance.HasPulledOnce = true
	allowance.LastPulledPeriodIdx = nextPeriodIdx
	allowance.SpentInLastPeriod = totalDebit
	if inGraceReanchor {
		// Re-anchor future period boundaries to payment time so subsequent periods have zero gap/overlap.
		shift := mintStart.Sub(periodStart)
		newStartBig := new(big.Int).Add(allowance.StartTimeMs.BigInt(), shift.BigInt())
		if !newStartBig.IsUint64() {
			atomic.Rollback()
			return nil, sdkerrors.Wrap(types.ErrOverflow, "re-anchored startTimeMs overflow")
		}
		allowance.StartTimeMs = sdkmath.NewUintFromBigInt(newStartBig)
	}
	if err := k.SetCoinPullAllowanceInStore(cachedCtx, allowance); err != nil {
		atomic.Rollback()
		return nil, err
	}

	atomic.Commit()

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute("event_type", "pull_renewal_executed"),
		sdk.NewAttribute("allowance_id", allowance.AllowanceId),
		sdk.NewAttribute("subscriber", allowance.Subscriber),
		sdk.NewAttribute("beneficiary", allowance.Beneficiary),
		sdk.NewAttribute("executor", msg.Executor),
		sdk.NewAttribute("collection_id", allowance.CollectionId.String()),
		sdk.NewAttribute("approval_id", allowance.ApprovalId),
		sdk.NewAttribute("denom", allowance.Denom),
		sdk.NewAttribute("charged_amount", pullTotal.String()),
		sdk.NewAttribute("protocol_fee", protocolFee.String()),
		sdk.NewAttribute("executor_fee", reqFee.String()),
		sdk.NewAttribute("period_idx", nextPeriodIdx.String()),
		sdk.NewAttribute("ownership_start", mintStart.String()),
		sdk.NewAttribute("ownership_end", mintEnd.String()),
		sdk.NewAttribute("quantity", quantity.String()),
	)

	return &types.MsgExecuteCoinPullAllowanceResponse{
		Outcome:             types.PullOutcome_PULL_OUTCOME_EXECUTED,
		ChargedAmount:       pullTotal,
		ProtocolFee:         protocolFee,
		ExecutorFee:         reqFee,
		MintedOwnershipTime: mintedRange,
		PeriodIdx:           nextPeriodIdx,
	}, nil
}

// Keep fmt imported if needed for future diagnostics.
var _ = fmt.Sprintf
