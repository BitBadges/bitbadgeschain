package keeper

import (
	"fmt"
	"math"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// safeBlockTimeMs returns ctx.BlockTime().UnixMilli() as a uint64, clamping negative timestamps to 0
// to prevent uint64 wraparound to MaxUint64 on malformed or genesis-zero block times.
func safeBlockTimeMs(ctx sdk.Context) sdkmath.Uint {
	ms := ctx.BlockTime().UnixMilli()
	if ms < 0 {
		return sdkmath.ZeroUint()
	}
	return sdkmath.NewUint(uint64(ms))
}

// resolveSurrenderParty returns the address whose tokens are surrendered.
// "" or "initiator" -> initiatedBy (self-authorized); "recipient" -> toAddress.
func resolveSurrenderParty(fromParty string, initiatedBy string, toAddress string) (string, error) {
	switch fromParty {
	case "", "initiator":
		return initiatedBy, nil
	case "recipient":
		return toAddress, nil
	default:
		return "", sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid requiredTokenSurrender fromParty: %s", fromParty)
	}
}

// precalculateBalancesFromSurrender computes [blockTimeMs, T_end] directly from the user's
// remaining future balance of requiredTokenSurrenders[0], enforcing expectedMaxEndTime CAS guard.
func (k Keeper) precalculateBalancesFromSurrender(
	ctx sdk.Context,
	collection *types.TokenCollection,
	approval *types.CollectionApproval,
	transferMetadata TransferMetadata,
	precalculationOptions *types.PrecalculationOptions,
) ([]*types.Balance, error) {
	criteria := approval.ApprovalCriteria
	if criteria == nil || len(criteria.RequiredTokenSurrenders) == 0 {
		return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "allowPrecalcFromSurrender requires at least one requiredTokenSurrender")
	}
	inc := criteria.PredeterminedBalances.IncrementedBalances
	req := criteria.RequiredTokenSurrenders[0]

	targetCol := collection
	if !req.CollectionId.IsZero() && !req.CollectionId.Equal(collection.CollectionId) {
		var found bool
		targetCol, found = k.GetCollectionFromStore(ctx, req.CollectionId)
		if !found {
			return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "surrender target collection %s not found", req.CollectionId.String())
		}
	}

	fromAddr, err := resolveSurrenderParty(req.FromParty, transferMetadata.InitiatedBy, transferMetadata.To)
	if err != nil {
		return nil, err
	}

	fromStore, _, err := k.GetBalanceOrApplyDefaultReadOnly(ctx, targetCol, fromAddr)
	if err != nil {
		return nil, err
	}

	now := safeBlockTimeMs(ctx)
	futureWindow := []*types.UintRange{{Start: now, End: sdkmath.NewUint(math.MaxUint64)}}
	remaining, err := types.GetBalancesForIds(ctx, req.TokenIds, futureWindow, fromStore.Balances)
	if err != nil {
		return nil, err
	}
	remaining = types.FilterZeroBalances(remaining)

	// Minimum required surrender amount (including optional scalingMultiplier if specified)
	minAmt := req.Amount
	if precalculationOptions != nil && !precalculationOptions.ScalingMultiplier.IsNil() && precalculationOptions.ScalingMultiplier.GT(sdkmath.ZeroUint()) {
		prod := new(big.Int).Mul(minAmt.BigInt(), precalculationOptions.ScalingMultiplier.BigInt())
		if prod.BitLen() > sdkmath.MaxBitLen {
			return nil, sdkerrors.Wrap(types.ErrOverflow, "surrender amount overflow")
		}
		minAmt = sdkmath.NewUintFromBigInt(prod)
	}

	var rawRanges []*types.UintRange
	hasPartialRemainder := false
	for _, bal := range remaining {
		if bal == nil {
			continue
		}
		if bal.Amount.GTE(minAmt) {
			rawRanges = append(rawRanges, bal.OwnershipTimes...)
		} else if bal.Amount.GT(sdkmath.ZeroUint()) {
			hasPartialRemainder = true
		}
	}
	mergedRanges := types.MergeUintRanges(rawRanges)
	if len(mergedRanges) == 0 {
		return nil, sdkerrors.Wrapf(ErrDisallowedTransfer, "no active remaining balance available to surrender for approval %s", approval.ApprovalId)
	}
	if req.MustExhaustFutureOwnership && hasPartialRemainder {
		return nil, sdkerrors.Wrapf(types.ErrSurrenderNotExhausted,
			"sender holds heterogeneous future balances below surrender amount %s on approval %s; cannot exhaust future ownership uniformly",
			minAmt.String(), approval.ApprovalId)
	}

	// Enforce optional CAS guard: expectedMaxEndTime
	if precalculationOptions != nil && !precalculationOptions.ExpectedMaxEndTime.IsNil() && !precalculationOptions.ExpectedMaxEndTime.IsZero() {
		maxEnd := mergedRanges[len(mergedRanges)-1].End
		if maxEnd.GT(precalculationOptions.ExpectedMaxEndTime) {
			return nil, sdkerrors.Wrapf(types.ErrExpectedMaxEndTimeExceeded,
				"computed max end time %s exceeds expectedMaxEndTime %s",
				maxEnd.String(), precalculationOptions.ExpectedMaxEndTime.String())
		}
	}

	// Validate against TimeWindowBounds right away
	if _, err := types.ValidateTimeWindowBounds(ctx, inc.TimeWindowBounds, mergedRanges); err != nil {
		return nil, err
	}

	calculated := types.DeepCopyBalances(inc.StartBalances)
	for _, bal := range calculated {
		bal.OwnershipTimes = types.DeepCopyUintRanges(mergedRanges)
	}
	return calculated, nil
}

// executeRequiredTokenSurrenders executes all RequiredTokenSurrender rules on cachedCtx
// inside the same AtomicContext as ExecuteCoinTransfers. Any failure reverts atomically.
func (k Keeper) executeRequiredTokenSurrenders(
	ctx sdk.Context,
	collection *types.TokenCollection,
	approval *types.CollectionApproval,
	originalTransferBalances []*types.Balance,
	transferMetadata TransferMetadata,
	scalingMultiplier sdkmath.Uint,
	eventTracking *EventTracking,
) (string, error) {
	if approval.ApprovalCriteria == nil || len(approval.ApprovalCriteria.RequiredTokenSurrenders) == 0 {
		return "", nil
	}

	now := safeBlockTimeMs(ctx)
	fullRange := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}}
	futureRange := []*types.UintRange{{Start: now, End: sdkmath.NewUint(math.MaxUint64)}}

	for i, req := range approval.ApprovalCriteria.RequiredTokenSurrenders {
		if req == nil {
			return "requiredTokenSurrender is nil", sdkerrors.Wrap(types.ErrInvalidRequest, "requiredTokenSurrender is nil")
		}

		// Resolve target collection & guard against cross-collection re-entrancy
		targetCol := collection
		isCrossCollection := !req.CollectionId.IsZero() && !req.CollectionId.Equal(collection.CollectionId)
		if isCrossCollection {
			if isCollectionActiveInTransferStack(ctx, req.CollectionId) {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d] re-enters active collection %s", i, req.CollectionId.String())
				return detMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detMsg)
			}
			if getTransferRecursionDepth(ctx) >= MaxTransferRecursionDepth {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d] exceeds max recursion depth %d", i, MaxTransferRecursionDepth)
				return detMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detMsg)
			}
			var found bool
			targetCol, found = k.GetCollectionFromStore(ctx, req.CollectionId)
			if !found {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d] target collection %s not found", i, req.CollectionId.String())
				return detMsg, sdkerrors.Wrap(ErrCollectionNotExists, detMsg)
			}
			if types.GetIsArchived(ctx, targetCol) {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d] target collection %s is archived", i, req.CollectionId.String())
				return detMsg, sdkerrors.Wrap(ErrCollectionIsArchived, detMsg)
			}
		}

		fromAddr, err := resolveSurrenderParty(req.FromParty, transferMetadata.InitiatedBy, transferMetadata.To)
		if err != nil {
			return err.Error(), err
		}
		if fromAddr == req.ToAddress {
			detMsg := "requiredTokenSurrender fromAddress and toAddress cannot be identical"
			return detMsg, sdkerrors.Wrap(types.ErrSenderAndReceiverSame, detMsg)
		}

		// Compute surrender amount = req.Amount * scalingMultiplier
		prod := new(big.Int).Mul(req.Amount.BigInt(), scalingMultiplier.BigInt())
		if prod.BitLen() > sdkmath.MaxBitLen {
			return "surrender amount overflow", sdkerrors.Wrap(types.ErrOverflow, "surrender amount exceeds 256-bit maximum")
		}
		surrenderAmt := sdkmath.NewUintFromBigInt(prod)

		var surrenderTimes []*types.UintRange
		if req.MatchTransferOwnershipTimes {
			if len(originalTransferBalances) == 0 || len(originalTransferBalances[0].OwnershipTimes) == 0 {
				return "cannot match empty transfer ownershipTimes", sdkerrors.Wrap(types.ErrInvalidTransfers, "transfer ownershipTimes empty")
			}
			surrenderTimes = types.DeepCopyUintRanges(originalTransferBalances[0].OwnershipTimes)
		} else {
			surrenderTimes = types.DeepCopyUintRanges(fullRange)
		}

		surrenderBalances := []*types.Balance{{
			Amount:         surrenderAmt,
			TokenIds:       types.DeepCopyUintRanges(req.TokenIds),
			OwnershipTimes: surrenderTimes,
		}}
		surrenderBalances, err = types.ValidateBalances(ctx, surrenderBalances, true)
		if err != nil {
			return "invalid surrender balances", err
		}

		fromStore, _, err := k.GetBalanceOrApplyDefault(ctx, targetCol, fromAddr)
		if err != nil {
			return "failed loading surrender sender balance", err
		}

		// Preserve noForcefulPostMintTransfers: if fromAddr != initiatedBy, the surrender MUST
		// pass fromAddr's own outgoing approvals!
		if fromAddr != transferMetadata.InitiatedBy {
			surrenderTransfer := &types.Transfer{
				From:        fromAddr,
				ToAddresses: []string{req.ToAddress},
				Balances:    types.DeepCopyBalances(surrenderBalances),
			}
			surrenderMeta := TransferMetadata{
				From:            fromAddr,
				To:              req.ToAddress,
				InitiatedBy:     transferMetadata.InitiatedBy,
				ApproverAddress: fromAddr,
				ApprovalLevel:   "outgoing",
			}
			if err := k.DeductUserOutgoingApprovals(ctx, targetCol, types.DeepCopyBalances(surrenderBalances), surrenderTransfer, surrenderMeta, fromStore, eventTracking, nil); err != nil {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d] disallowed by %s outgoing approvals (noForcefulPostMintTransfers)", i, fromAddr)
				return detMsg, sdkerrors.Wrap(err, detMsg)
			}
		}

		// Subtract surrendered tokens from fromAddr (fails atomically with ErrUnderflow if unowned!)
		updatedFromBalances, err := types.SubtractBalances(ctx, surrenderBalances, fromStore.Balances)
		if err != nil {
			detMsg := fmt.Sprintf("requiredTokenSurrender[%d]: insufficient token balance to surrender", i)
			return detMsg, sdkerrors.Wrap(types.ErrUnderflow, detMsg)
		}
		fromStore.Balances = updatedFromBalances

		// Enforce BB-146 zero-overlap & zero-leftover-future-tier invariant by consensus!
		if req.MustExhaustFutureOwnership {
			remainingFuture, err := types.GetBalancesForIds(ctx, req.TokenIds, futureRange, fromStore.Balances)
			if err != nil {
				return "failed verifying surrender exhaustion", err
			}
			remainingFuture = types.FilterZeroBalances(remainingFuture)
			if len(remainingFuture) > 0 {
				detMsg := fmt.Sprintf("requiredTokenSurrender[%d]: mustExhaustFutureOwnership violated — sender still holds future balance of surrendered token IDs", i)
				return detMsg, sdkerrors.Wrap(types.ErrSurrenderNotExhausted, detMsg)
			}
		}

		toStore, _, err := k.GetBalanceOrApplyDefault(ctx, targetCol, req.ToAddress)
		if err != nil {
			return "failed loading surrender destination balance", err
		}
		toStore.Balances, err = types.AddBalances(ctx, toStore.Balances, surrenderBalances)
		if err != nil {
			return "failed crediting surrender destination balance", err
		}

		if err := k.SetBalanceForAddress(ctx, targetCol, fromAddr, fromStore); err != nil {
			return "failed saving surrender sender balance", err
		}
		if err := k.SetBalanceForAddress(ctx, targetCol, req.ToAddress, toStore); err != nil {
			return "failed saving surrender destination balance", err
		}

		EmitMessageAndIndexerEvents(ctx,
			sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
			sdk.NewAttribute("event_type", "required_token_surrender"),
			sdk.NewAttribute("collection_id", targetCol.CollectionId.String()),
			sdk.NewAttribute("approval_id", approval.ApprovalId),
			sdk.NewAttribute("from", fromAddr),
			sdk.NewAttribute("to", req.ToAddress),
			sdk.NewAttribute("amount", surrenderAmt.String()),
		)
	}

	return "", nil
}
