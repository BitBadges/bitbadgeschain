package keeper

import (
	"fmt"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	RoyaltyDivisor = 10000
)

// formatDenomForDisplay formats a denom for display in error messages
// Shows "BADGE" for "ubadge" and prints others as-is
func formatDenomForDisplay(denom string) string {
	if denom == "ubadge" {
		return "BADGE"
	}
	return denom
}

func (k Keeper) ExecuteCoinTransfers(
	ctx sdk.Context,
	coinTransfers []*types.CoinTransfer,
	transferMetadata TransferMetadata,
	coinTransfersUsed *[]CoinTransfers,
	collection *types.TokenCollection,
	userApprovalSettings *types.UserApprovalSettings,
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
	for _, coinTransfer := range coinTransfers {
		if coinTransfer == nil {
			detErrMsg := "coin transfer is nil"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		if len(coinTransfer.Coins) == 0 {
			detErrMsg := "coin transfer cannot have empty coins slice"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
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
		if len(userApprovalSettings.AllowedDenoms) > 0 {
			for _, ct := range coinTransfers {
				for _, coin := range ct.Coins {
					allowed := false
					for _, denom := range userApprovalSettings.AllowedDenoms {
						if coin.Denom == denom {
							allowed = true
							break
						}
					}
					if !allowed {
						detErrMsg := fmt.Sprintf("denom %s is not allowed by collection approval settings (allowed: %v)", coin.Denom, userApprovalSettings.AllowedDenoms)
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
				}
			}
		}
	}

	// Extract royalties from UserApprovalSettings
	royalties := &types.UserRoyalties{
		Percentage:    sdkmath.NewUint(0),
		PayoutAddress: "",
	}
	if userApprovalSettings != nil && userApprovalSettings.UserRoyalties != nil {
		royalties = userApprovalSettings.UserRoyalties
	}

	if collection == nil {
		detErrMsg := "collection is nil"
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	royaltyPercentage := royalties.Percentage
	royaltyPayoutAddress := royalties.PayoutAddress

	if royaltyPercentage.IsNil() {
		detErrMsg := "royalty percentage is uninitialized"
		return detErrMsg, sdkerrors.Wrap(types.ErrUintUnititialized, detErrMsg)
	}

	// Validate royalty percentage doesn't exceed 100% (RoyaltyDivisor = 10000)
	// This prevents panic when royaltyAmount > coin.Amount in the subtraction below
	if royaltyPercentage.GT(sdkmath.NewUint(RoyaltyDivisor)) {
		detErrMsg := fmt.Sprintf("royalty percentage cannot exceed %d (100%%), got %s", RoyaltyDivisor, royaltyPercentage.String())
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	if royaltyPercentage.GT(sdkmath.NewUint(0)) {
		if royaltyPayoutAddress == "" {
			detErrMsg := "payout address is required when royalty percentage is greater than 0"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
		}

		_, err := sdk.AccAddressFromBech32(royaltyPayoutAddress)
		if err != nil {
			return "", sdkerrors.Wrapf(err, "invalid payout address %s", royaltyPayoutAddress)
		}
	}

	// Reject coinTransfers with badgeslp: denoms that reference the same collection or any
	// collection already active in the transfer call stack (preventing 1-hop and multi-hop re-entrancy),
	// and enforce max transfer recursion depth.
	for _, coinTransfer := range coinTransfers {
		for _, coin := range coinTransfer.Coins {
			if coin != nil && CheckStartsWithAliasDenom(coin.Denom) {
				denomCollectionId, err := ParseDenomCollectionId(coin.Denom)
				if err == nil {
					targetColId := sdkmath.NewUint(denomCollectionId)
					if targetColId.Equal(collection.CollectionId) {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s references the same collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if isCollectionActiveInTransferStack(ctx, targetColId) {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s re-enters active collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if getTransferRecursionDepth(ctx) >= MaxTransferRecursionDepth {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s would exceed maximum transfer recursion depth %d", coin.Denom, MaxTransferRecursionDepth)
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
				}
			}
		}
	}

	// Enforce allowed denoms from params. If the allowlist is non-empty, every coin denom
	// must either appear in the list or use the badgeslp: alias prefix (always allowed).
	allowedDenoms := k.GetAllowedDenoms(ctx)
	if len(allowedDenoms) > 0 {
		allowedSet := make(map[string]bool, len(allowedDenoms))
		for _, d := range allowedDenoms {
			allowedSet[d] = true
		}
		for _, coinTransfer := range coinTransfers {
			for _, coin := range coinTransfer.Coins {
				if !allowedSet[coin.Denom] && !CheckStartsWithAliasDenom(coin.Denom) {
					detErrMsg := fmt.Sprintf("denom %s is not in the allowed denoms list for coin transfers", coin.Denom)
					return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
		}
	}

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

		toAddressAcc, err := sdk.AccAddressFromBech32(to)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid to address: %s", to)
			return detErrMsg, sdkerrors.Wrapf(err, "invalid to address: %s", to)
		}
		fromAddressAcc, err := sdk.AccAddressFromBech32(initiatedBy)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid initiatedBy address: %s", initiatedBy)
			return detErrMsg, sdkerrors.Wrapf(err, "invalid initiatedBy address: %s", initiatedBy)
		}
		if coinTransfer.OverrideFromWithApproverAddress {
			// collection-level
			if approverAddress == "" && approvalLevel == "collection" {
				approverAddress = collection.MintEscrowAddress
			}

			if approverAddress == "" {
				detErrMsg := "approver address is required when overrideFromWithApproverAddress is true"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
			}

			fromAddressAcc, err = sdk.AccAddressFromBech32(approverAddress)
			if err != nil {
				detErrMsg := fmt.Sprintf("invalid approver address: %s", approverAddress)
				return detErrMsg, sdkerrors.Wrapf(err, "invalid approver address: %s", approverAddress)
			}
		}

		for _, coin := range coinsToTransfer {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				detErrMsg := fmt.Sprintf("invalid coin denom: %s", coin.Denom)
				return detErrMsg, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
			royaltyAmountBig := new(big.Int).Mul(coin.Amount.BigInt(), royaltyPercentage.BigInt())
			royaltyAmountBig.Quo(royaltyAmountBig, big.NewInt(RoyaltyDivisor))
			royaltyAmountInt := sdkmath.NewIntFromBigInt(royaltyAmountBig)
			remainingAmount := coin.Amount.Sub(royaltyAmountInt)

			err := k.sendCoinWithRoyalty(
				ctx,
				collection.CollectionId,
				coin,
				royaltyAmountInt,
				remainingAmount,
				fromAddressAcc,
				toAddressAcc,
				royaltyPayoutAddress,
				coinTransfersUsed,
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
	// Send royalty to payout address
	if !royaltyAmountInt.IsZero() {
		payoutAddressAcc, err := sdk.AccAddressFromBech32(royaltyPayoutAddress)
		if err != nil {
			return sdkerrors.Wrapf(err, "invalid royalty payout address: %s", royaltyPayoutAddress)
		}
		royaltyCoin := sdk.NewCoin(coin.Denom, royaltyAmountInt)

		err = k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, fromAddressAcc, payoutAddressAcc, &royaltyCoin)
		if err != nil {
			return sdkerrors.Wrapf(err, "error sending royalty to payout address")
		}

		*coinTransfersUsed = append(*coinTransfersUsed, CoinTransfers{
			From:   fromAddressAcc.String(),
			To:     payoutAddressAcc.String(),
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
			From:   fromAddressAcc.String(),
			To:     toAddressAcc.String(),
			Amount: remainingAmount.String(),
			Denom:  coin.Denom,
		})
	}

	return nil
}

// scaleCoinTransfers multiplies all coin amounts by the given integer multiplier.
// Used by allowAmountScaling to scale payments proportionally with transfer quantity.
func scaleCoinTransfers(base []*types.CoinTransfer, multiplier sdkmath.Uint) ([]*types.CoinTransfer, error) {
	return prorateAndScaleCoinTransfers(base, multiplier, nil, nil)
}

// prorateAndScaleCoinTransfers applies integer amount scaling and (when configured)
// exact 256-bit TimeProrationMode math (CEIL_PERIODS or LINEAR_CEIL with minCoinAmount floor).
func prorateAndScaleCoinTransfers(
	base []*types.CoinTransfer,
	multiplier sdkmath.Uint,
	timeWindowTotalMs *big.Int,
	timeWindowRefMs *big.Int,
) ([]*types.CoinTransfer, error) {
	if multiplier.IsNil() || multiplier.IsZero() {
		return []*types.CoinTransfer{}, nil
	}

	multiplierBig := multiplier.BigInt()
	one := big.NewInt(1)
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

			// Start with base * scalingMultiplier
			scaledAmt := new(big.Int).Mul(coin.Amount.BigInt(), multiplierBig)

			switch ct.ProrationMode {
			case types.TimeProrationMode_TIME_PRORATION_MODE_UNSPECIFIED:
				// Static (possibly quantity-scaled) amount
			case types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS:
				if timeWindowTotalMs == nil || timeWindowTotalMs.Sign() <= 0 || timeWindowRefMs == nil || timeWindowRefMs.Sign() <= 0 {
					return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "CEIL_PERIODS proration requires active timeWindowBounds with referenceDurationMs > 0")
				}
				// periods = ceil(totalMs / refMs) = (totalMs + refMs - 1) / refMs
				num := new(big.Int).Add(timeWindowTotalMs, timeWindowRefMs)
				num.Sub(num, one)
				periods := new(big.Int).Quo(num, timeWindowRefMs)
				scaledAmt = new(big.Int).Mul(scaledAmt, periods)
			case types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL:
				if timeWindowTotalMs == nil || timeWindowTotalMs.Sign() <= 0 || timeWindowRefMs == nil || timeWindowRefMs.Sign() <= 0 {
					return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "LINEAR_CEIL proration requires active timeWindowBounds with referenceDurationMs > 0")
				}
				// raw = ceil(base * multiplier * totalMs / refMs)
				num := new(big.Int).Mul(scaledAmt, timeWindowTotalMs)
				num.Add(num, timeWindowRefMs)
				num.Sub(num, one)
				raw := new(big.Int).Quo(num, timeWindowRefMs)
				if !ct.MinCoinAmount.IsNil() && !ct.MinCoinAmount.IsZero() {
					floor := ct.MinCoinAmount.BigInt()
					if raw.Cmp(floor) < 0 {
						raw = new(big.Int).Set(floor)
					}
				}
				scaledAmt = raw
			default:
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "unsupported proration mode: %d", ct.ProrationMode)
			}

			if scaledAmt.Sign() <= 0 {
				return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "prorated coin transfer amount must be positive")
			}
			if scaledAmt.BitLen() > sdkmath.MaxBitLen {
				return nil, sdkerrors.Wrap(types.ErrOverflow, "scaled coin transfer amount exceeds 256-bit maximum")
			}
			scaledCoin := sdk.NewCoin(coin.Denom, sdkmath.NewIntFromBigInt(scaledAmt))
			scaledCoins[j] = &scaledCoin
		}
		scaled[i] = &types.CoinTransfer{
			To:                              ct.To,
			Coins:                           scaledCoins,
			OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
			OverrideToWithInitiator:         ct.OverrideToWithInitiator,
			ProrationMode:                   ct.ProrationMode,
			MinCoinAmount:                   ct.MinCoinAmount,
		}
	}
	return scaled, nil
}

// checkMaxCoinPayment enforces PrecalculationOptions.MaxCoinPayment slippage caps per denom
// against the computed initiator-paid coinTransfers.
// Any initiator-paid denom omitted from maxCoinPayment is treated as a 0-cap and rejected
// with ErrSlippageExceeded (preventing unexpected multi-denom fee/charge bypasses).
func checkMaxCoinPayment(coinTransfers []*types.CoinTransfer, maxCoinPayment []*sdk.Coin) error {
	if len(maxCoinPayment) == 0 || len(coinTransfers) == 0 {
		return nil
	}
	caps := make(map[string]*big.Int, len(maxCoinPayment))
	for _, capCoin := range maxCoinPayment {
		if capCoin == nil || capCoin.Amount.IsNil() || capCoin.Denom == "" {
			return sdkerrors.Wrap(types.ErrInvalidRequest, "maxCoinPayment entry must specify valid denom and non-nil amount")
		}
		if capCoin.Amount.IsNegative() {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "maxCoinPayment amount for %s cannot be negative", capCoin.Denom)
		}
		if _, dup := caps[capCoin.Denom]; dup {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "duplicate denom %s in maxCoinPayment", capCoin.Denom)
		}
		caps[capCoin.Denom] = capCoin.Amount.BigInt()
	}

	totals := make(map[string]*big.Int)
	denomOrder := make([]string, 0, len(coinTransfers))
	for _, ct := range coinTransfers {
		if ct == nil || ct.OverrideFromWithApproverAddress {
			continue
		}
		for _, c := range ct.Coins {
			if c == nil || c.Amount.IsNil() {
				continue
			}
			if totals[c.Denom] == nil {
				totals[c.Denom] = new(big.Int)
				denomOrder = append(denomOrder, c.Denom)
			}
			totals[c.Denom].Add(totals[c.Denom], c.Amount.BigInt())
		}
	}
	for _, denom := range denomOrder {
		spent := totals[denom]
		if spent == nil || spent.Sign() <= 0 {
			continue
		}
		capAmt, allowed := caps[denom]
		if !allowed {
			return sdkerrors.Wrapf(types.ErrSlippageExceeded,
				"computed payment %s%s uses denom %s not authorized in maxCoinPayment",
				spent.String(), denom, denom)
		}
		if spent.Cmp(capAmt) > 0 {
			return sdkerrors.Wrapf(types.ErrSlippageExceeded,
				"computed payment %s%s exceeds maxCoinPayment cap %s%s",
				spent.String(), denom, capAmt.String(), denom)
		}
	}
	return nil
}
