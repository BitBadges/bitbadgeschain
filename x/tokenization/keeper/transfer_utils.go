package keeper

import (
	"math/big"
	"sort"
	"strconv"

	"github.com/bitbadges/bitbadgeschain/pkg/bech32fast"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
)

const (
	// ProtocolFeeDenominator represents the denominator for protocol fee calculation (0.1% = 1/1000)
	ProtocolFeeDenominator = 1000
)

var (
	protocolFeeDivisorBig = big.NewInt(ProtocolFeeDenominator)
	protocolFeeBigOne     = big.NewInt(1)
)

// CalculateProtocolFeeAmount computes the ceiling-rounded protocol fee for a given aggregate
// coin amount using ProtocolFeeDenominator (0.1% = 1/1000).
//
// Rounding and bounds invariants:
//   - If totalAmount == 0, the fee is 0.
//   - If totalAmount > 0, fee = min(ceil(totalAmount / ProtocolFeeDenominator), totalAmount).
//   - Uses arbitrary-precision *big.Int arithmetic and verifies the result fits within
//     sdkmath.MaxBitLen (256 bits) to avoid overflow or panics.
func CalculateProtocolFeeAmount(totalAmount *big.Int) (sdkmath.Int, error) {
	if totalAmount == nil || totalAmount.Sign() < 0 {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrInvalidRequest, "protocol fee base amount must be non-negative")
	}
	if totalAmount.Sign() == 0 {
		return sdkmath.ZeroInt(), nil
	}
	if ProtocolFeeDenominator == 0 {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrInvalidRequest, "protocol fee denominator cannot be zero")
	}

	if totalAmount.IsUint64() {
		u := totalAmount.Uint64()
		q := u / ProtocolFeeDenominator
		if u%ProtocolFeeDenominator != 0 {
			q++
		}
		if q > u {
			q = u
		}
		return sdkmath.NewIntFromUint64(q), nil
	}

	var feeBig, rem big.Int
	feeBig.QuoRem(totalAmount, protocolFeeDivisorBig, &rem)
	if rem.Sign() > 0 {
		feeBig.Add(&feeBig, protocolFeeBigOne)
	}
	if feeBig.Cmp(totalAmount) > 0 {
		feeBig.Set(totalAmount)
	}
	if feeBig.BitLen() > sdkmath.MaxBitLen {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrOverflow, "protocol fee amount exceeds 256-bit maximum")
	}

	return sdkmath.NewIntFromBigInt(&feeBig), nil
}

// CalculateAndDistributeProtocolFees calculates protocol fees from coin transfers and distributes them
// to the community pool
func (k Keeper) CalculateAndDistributeProtocolFees(
	ctx sdk.Context,
	coinTransfers []CoinTransfers,
	initiatedBy string,
) ([]CoinTransfers, error) {
	if len(coinTransfers) == 0 {
		if err := bech32fast.ValidateAccAddress(initiatedBy); err != nil {
			return nil, err
		}
		return nil, nil
	}

	// Fast path for the common single coin transfer: avoids map, sort, and big.Int allocations.
	var protocolFees sdk.Coins
	if len(coinTransfers) == 1 {
		ct := coinTransfers[0]
		if u, err := strconv.ParseUint(ct.Amount, 10, 64); err == nil {
			if u > 0 {
				if err := sdk.ValidateDenom(ct.Denom); err != nil {
					return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom %q: %s", ct.Denom, err)
				}
				q := u / ProtocolFeeDenominator
				if u%ProtocolFeeDenominator != 0 {
					q++
				}
				if q > u {
					q = u
				}
				if q > 0 {
					protocolFees = sdk.Coins{sdk.NewCoin(ct.Denom, sdkmath.NewIntFromUint64(q))}
				}
			}
		} else {
			amount, ok := new(big.Int).SetString(ct.Amount, 10)
			if !ok || amount.Sign() < 0 {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin transfer amount %q for denom %s", ct.Amount, ct.Denom)
			}
			if amount.Sign() > 0 {
				if err := sdk.ValidateDenom(ct.Denom); err != nil {
					return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom %q: %s", ct.Denom, err)
				}
				protocolFee, err := CalculateProtocolFeeAmount(amount)
				if err != nil {
					return nil, err
				}
				if protocolFee.IsPositive() {
					protocolFees = sdk.Coins{sdk.NewCoin(ct.Denom, protocolFee)}
				}
			}
		}
	} else {
		// Calculate protocol fees for all denoms (0.1% of each denom transferred, rounded up)
		denomAmounts := make(map[string]*big.Int, len(coinTransfers))

		for _, coinTransfer := range coinTransfers {
			amount, ok := new(big.Int).SetString(coinTransfer.Amount, 10)
			if !ok || amount.Sign() < 0 {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin transfer amount %q for denom %s", coinTransfer.Amount, coinTransfer.Denom)
			}
			if amount.Sign() == 0 {
				continue
			}

			total, exists := denomAmounts[coinTransfer.Denom]
			if !exists {
				denomAmounts[coinTransfer.Denom] = amount
			} else {
				total.Add(total, amount)
			}
		}

		// Sort map keys for deterministic iteration order
		denoms := make([]string, 0, len(denomAmounts))
		for denom := range denomAmounts {
			denoms = append(denoms, denom)
		}
		sort.Strings(denoms)

		// denoms is strictly ascending and deduplicated and only positive amounts are appended,
		// so direct append produces the exact canonical sdk.Coins in O(D) instead of O(D^2).
		protocolFees = make(sdk.Coins, 0, len(denoms))
		for _, denom := range denoms {
			if err := sdk.ValidateDenom(denom); err != nil {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom %q: %s", denom, err)
			}

			protocolFee, err := CalculateProtocolFeeAmount(denomAmounts[denom])
			if err != nil {
				return nil, err
			}

			if protocolFee.IsPositive() {
				protocolFees = append(protocolFees, sdk.NewCoin(denom, protocolFee))
			}
		}
	}

	if protocolFees.IsZero() {
		if err := bech32fast.ValidateAccAddress(initiatedBy); err != nil {
			return nil, err
		}
		return nil, nil
	}

	fromAddressAcc, err := bech32fast.AccAddressFromBech32(initiatedBy)
	if err != nil {
		return nil, err
	}

	// Send all fees to community pool using FundCommunityPoolWithAliasRouting to support wrapped badge denoms
	err = k.sendManagerKeeper.FundCommunityPoolWithAliasRouting(ctx, fromAddressAcc, protocolFees)
	if err != nil {
		return nil, sdkerrors.Wrapf(err, "error funding community pool with protocol fees: %s", protocolFees)
	}

	communityPoolAddr := authtypes.NewModuleAddress(distrtypes.ModuleName).String()
	protocolFeeTransfers := make([]CoinTransfers, 0, len(protocolFees))
	// Add all protocol fees to coinTransfers for community pool
	for _, protocolFee := range protocolFees {
		protocolFeeTransfers = append(protocolFeeTransfers, CoinTransfers{
			From:          initiatedBy,
			To:            communityPoolAddr,
			Amount:        protocolFee.Amount.String(),
			Denom:         protocolFee.Denom,
			IsProtocolFee: true,
		})
	}

	return protocolFeeTransfers, nil
}

// HandleAutoDeletions processes auto-deletion logic for approvals after transfers
func (k Keeper) HandleAutoDeletions(
	ctx sdk.Context,
	collection *types.TokenCollection,
	fromUserBalance *types.UserBalanceStore,
	toUserBalance *types.UserBalanceStore,
	approvalsUsed []ApprovalsUsed,
) (*types.UserBalanceStore, *types.UserBalanceStore, error) {
	var err error

	// Helper functions for auto-deletion checks
	isDeleteAfterOneUse := func(autoDeletionOptions *types.AutoDeletionOptions) bool {
		if autoDeletionOptions == nil {
			return false
		}
		return autoDeletionOptions.AfterOneUse
	}

	isDeleteAfterOverallMaxNumTransfersForCollection := func(autoDeletionOptions *types.AutoDeletionOptions, approvalCriteria *types.ApprovalCriteria, approvalUsed ApprovalsUsed) bool {
		if autoDeletionOptions == nil || !autoDeletionOptions.AfterOverallMaxNumTransfers {
			return false
		}

		// Check if overall max number of transfers threshold is set
		if approvalCriteria == nil || approvalCriteria.MaxNumTransfers == nil || approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers.IsNil() || isUintZero(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers) {
			return false
		}

		// Get the tracker to check current number of transfers
		maxNumTransfersTrackerId := approvalCriteria.MaxNumTransfers.AmountTrackerId
		if maxNumTransfersTrackerId == "" {
			return false
		}

		// Get the current tracker details
		trackerDetails, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
			ctx,
			collection.CollectionId,
			approvalUsed.ApproverAddress,
			approvalUsed.ApprovalId,
			maxNumTransfersTrackerId,
			approvalUsed.ApprovalLevel,
			"overall",
			"",
			approvalCriteria.MaxNumTransfers.ResetTimeIntervals,
			true,
		)
		if err != nil {
			return false
		}

		// Check if the current number of transfers has reached or exceeded the threshold
		return trackerDetails.NumTransfers.GTE(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers)
	}

	isDeleteAfterOverallMaxNumTransfersForOutgoing := func(autoDeletionOptions *types.AutoDeletionOptions, approvalCriteria *types.OutgoingApprovalCriteria, approvalUsed ApprovalsUsed) bool {
		if autoDeletionOptions == nil || !autoDeletionOptions.AfterOverallMaxNumTransfers {
			return false
		}

		// Check if overall max number of transfers threshold is set
		if approvalCriteria == nil || approvalCriteria.MaxNumTransfers == nil || approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers.IsNil() || isUintZero(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers) {
			return false
		}

		// Get the tracker to check current number of transfers
		maxNumTransfersTrackerId := approvalCriteria.MaxNumTransfers.AmountTrackerId
		if maxNumTransfersTrackerId == "" {
			return false
		}

		// Get the current tracker details
		trackerDetails, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
			ctx,
			collection.CollectionId,
			approvalUsed.ApproverAddress,
			approvalUsed.ApprovalId,
			maxNumTransfersTrackerId,
			approvalUsed.ApprovalLevel,
			"overall",
			"",
			approvalCriteria.MaxNumTransfers.ResetTimeIntervals,
			true,
		)
		if err != nil {
			return false
		}

		// Check if the current number of transfers has reached or exceeded the threshold
		return trackerDetails.NumTransfers.GTE(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers)
	}

	isDeleteAfterOverallMaxNumTransfersForIncoming := func(autoDeletionOptions *types.AutoDeletionOptions, approvalCriteria *types.IncomingApprovalCriteria, approvalUsed ApprovalsUsed) bool {
		if autoDeletionOptions == nil || !autoDeletionOptions.AfterOverallMaxNumTransfers {
			return false
		}

		// Check if overall max number of transfers threshold is set
		if approvalCriteria == nil || approvalCriteria.MaxNumTransfers == nil || approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers.IsNil() || isUintZero(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers) {
			return false
		}

		// Get the tracker to check current number of transfers
		maxNumTransfersTrackerId := approvalCriteria.MaxNumTransfers.AmountTrackerId
		if maxNumTransfersTrackerId == "" {
			return false
		}

		// Get the current tracker details
		trackerDetails, err := k.GetApprovalTrackerFromStoreAndResetIfNeeded(
			ctx,
			collection.CollectionId,
			approvalUsed.ApproverAddress,
			approvalUsed.ApprovalId,
			maxNumTransfersTrackerId,
			approvalUsed.ApprovalLevel,
			"overall",
			"",
			approvalCriteria.MaxNumTransfers.ResetTimeIntervals,
			true,
		)
		if err != nil {
			return false
		}

		// Check if the current number of transfers has reached or exceeded the threshold
		return trackerDetails.NumTransfers.GTE(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers)
	}

	if len(approvalsUsed) == 0 {
		return fromUserBalance, toUserBalance, nil
	}

	// Count used entries per approval level so single-use levels avoid map
	// allocation while multi-use levels index once in O(A) for O(A + K) total work.
	var inUsedCount, outUsedCount, colUsedCount int
	for _, approvalUsed := range approvalsUsed {
		switch approvalUsed.ApprovalLevel {
		case "incoming":
			inUsedCount++
		case "outgoing":
			outUsedCount++
		case "collection":
			colUsedCount++
		}
	}

	var (
		inFirstIdx  map[string]int
		inExtraIdx  map[string][]int
		outFirstIdx map[string]int
		outExtraIdx map[string][]int
		colFirstIdx map[string]int
		colExtraIdx map[string][]int

		inDeleted       []bool
		outDeleted      []bool
		colDeleted      []bool
		inDeletedCount  int
		outDeletedCount int
		colDeletedCount int

		origColApprovals []*types.CollectionApproval
	)

	// Per-transfer, we handle auto-deletions if applicable.
	// Consensus-safety invariant: every GetApprovalTrackerFromStoreAndResetIfNeeded
	// read and every SetCollectionInStore write executes in the exact same count,
	// order, and slice state as the original per-entry loop.
	for _, approvalUsed := range approvalsUsed {
		switch approvalUsed.ApprovalLevel {
		case "incoming":
			if toUserBalance.IncomingApprovals == nil {
				toUserBalance.IncomingApprovals = []*types.UserIncomingApproval{}
			}
			inSlice := toUserBalance.IncomingApprovals
			if len(inSlice) == 0 {
				continue
			}

			checkIncoming := func(idx int) {
				if inDeleted != nil && inDeleted[idx] {
					return
				}
				incomingApproval := inSlice[idx]
				shouldDelete := false
				if incomingApproval.ApprovalCriteria != nil && incomingApproval.ApprovalCriteria.AutoDeletionOptions != nil {
					shouldDelete = isDeleteAfterOneUse(incomingApproval.ApprovalCriteria.AutoDeletionOptions)
				}
				if !shouldDelete && incomingApproval.ApprovalCriteria != nil {
					shouldDelete = isDeleteAfterOverallMaxNumTransfersForIncoming(incomingApproval.ApprovalCriteria.AutoDeletionOptions, incomingApproval.ApprovalCriteria, approvalUsed)
				}
				if shouldDelete {
					if inDeleted == nil {
						inDeleted = make([]bool, len(inSlice))
					}
					inDeleted[idx] = true
					inDeletedCount++
				}
			}

			if inUsedCount == 1 {
				for idx, incomingApproval := range inSlice {
					if incomingApproval.ApprovalId == approvalUsed.ApprovalId {
						checkIncoming(idx)
					}
				}
				continue
			}

			if inFirstIdx == nil {
				inFirstIdx = make(map[string]int, len(inSlice))
				for idx, incomingApproval := range inSlice {
					if _, exists := inFirstIdx[incomingApproval.ApprovalId]; !exists {
						inFirstIdx[incomingApproval.ApprovalId] = idx
					} else {
						if inExtraIdx == nil {
							inExtraIdx = make(map[string][]int)
						}
						inExtraIdx[incomingApproval.ApprovalId] = append(inExtraIdx[incomingApproval.ApprovalId], idx)
					}
				}
			}
			if firstIdx, ok := inFirstIdx[approvalUsed.ApprovalId]; ok {
				checkIncoming(firstIdx)
				if inExtraIdx != nil {
					for _, extraIdx := range inExtraIdx[approvalUsed.ApprovalId] {
						checkIncoming(extraIdx)
					}
				}
			}

		case "outgoing":
			if fromUserBalance.OutgoingApprovals == nil {
				fromUserBalance.OutgoingApprovals = []*types.UserOutgoingApproval{}
			}
			outSlice := fromUserBalance.OutgoingApprovals
			if len(outSlice) == 0 {
				continue
			}

			checkOutgoing := func(idx int) {
				if outDeleted != nil && outDeleted[idx] {
					return
				}
				outgoingApproval := outSlice[idx]
				shouldDelete := false
				if outgoingApproval.ApprovalCriteria != nil && outgoingApproval.ApprovalCriteria.AutoDeletionOptions != nil {
					shouldDelete = isDeleteAfterOneUse(outgoingApproval.ApprovalCriteria.AutoDeletionOptions)
				}
				if !shouldDelete && outgoingApproval.ApprovalCriteria != nil {
					shouldDelete = isDeleteAfterOverallMaxNumTransfersForOutgoing(outgoingApproval.ApprovalCriteria.AutoDeletionOptions, outgoingApproval.ApprovalCriteria, approvalUsed)
				}
				if shouldDelete {
					if outDeleted == nil {
						outDeleted = make([]bool, len(outSlice))
					}
					outDeleted[idx] = true
					outDeletedCount++
				}
			}

			if outUsedCount == 1 {
				for idx, outgoingApproval := range outSlice {
					if outgoingApproval.ApprovalId == approvalUsed.ApprovalId {
						checkOutgoing(idx)
					}
				}
				continue
			}

			if outFirstIdx == nil {
				outFirstIdx = make(map[string]int, len(outSlice))
				for idx, outgoingApproval := range outSlice {
					if _, exists := outFirstIdx[outgoingApproval.ApprovalId]; !exists {
						outFirstIdx[outgoingApproval.ApprovalId] = idx
					} else {
						if outExtraIdx == nil {
							outExtraIdx = make(map[string][]int)
						}
						outExtraIdx[outgoingApproval.ApprovalId] = append(outExtraIdx[outgoingApproval.ApprovalId], idx)
					}
				}
			}
			if firstIdx, ok := outFirstIdx[approvalUsed.ApprovalId]; ok {
				checkOutgoing(firstIdx)
				if outExtraIdx != nil {
					for _, extraIdx := range outExtraIdx[approvalUsed.ApprovalId] {
						checkOutgoing(extraIdx)
					}
				}
			}

		case "collection":
			if collection.CollectionApprovals == nil {
				collection.CollectionApprovals = []*types.CollectionApproval{}
			}
			if origColApprovals == nil {
				origColApprovals = collection.CollectionApprovals
			}
			if len(origColApprovals) == 0 {
				continue
			}

			edited := false
			checkCollection := func(idx int) {
				if colDeleted != nil && colDeleted[idx] {
					return
				}
				collectionApproval := origColApprovals[idx]
				shouldDelete := false
				if collectionApproval.ApprovalCriteria != nil && collectionApproval.ApprovalCriteria.AutoDeletionOptions != nil {
					shouldDelete = isDeleteAfterOneUse(collectionApproval.ApprovalCriteria.AutoDeletionOptions)
				}
				if !shouldDelete && collectionApproval.ApprovalCriteria != nil {
					shouldDelete = isDeleteAfterOverallMaxNumTransfersForCollection(collectionApproval.ApprovalCriteria.AutoDeletionOptions, collectionApproval.ApprovalCriteria, approvalUsed)
				}
				if shouldDelete {
					if colDeleted == nil {
						colDeleted = make([]bool, len(origColApprovals))
					}
					colDeleted[idx] = true
					colDeletedCount++
					edited = true
				}
			}

			if colUsedCount == 1 {
				for idx, collectionApproval := range origColApprovals {
					if collectionApproval.ApprovalId == approvalUsed.ApprovalId {
						checkCollection(idx)
					}
				}
			} else {
				if colFirstIdx == nil {
					colFirstIdx = make(map[string]int, len(origColApprovals))
					for idx, collectionApproval := range origColApprovals {
						if _, exists := colFirstIdx[collectionApproval.ApprovalId]; !exists {
							colFirstIdx[collectionApproval.ApprovalId] = idx
						} else {
							if colExtraIdx == nil {
								colExtraIdx = make(map[string][]int)
							}
							colExtraIdx[collectionApproval.ApprovalId] = append(colExtraIdx[collectionApproval.ApprovalId], idx)
						}
					}
				}
				if firstIdx, ok := colFirstIdx[approvalUsed.ApprovalId]; ok {
					checkCollection(firstIdx)
					if colExtraIdx != nil {
						for _, extraIdx := range colExtraIdx[approvalUsed.ApprovalId] {
							checkCollection(extraIdx)
						}
					}
				}
			}

			if edited {
				newCollectionApprovals := make([]*types.CollectionApproval, 0, len(origColApprovals)-colDeletedCount)
				for idx, collectionApproval := range origColApprovals {
					if !colDeleted[idx] {
						newCollectionApprovals = append(newCollectionApprovals, collectionApproval)
					}
				}
				collection.CollectionApprovals = newCollectionApprovals
				err = k.SetCollectionInStore(ctx, collection, false)
				if err != nil {
					return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
				}
			}
		}
	}

	if inDeletedCount > 0 {
		newIncomingApprovals := make([]*types.UserIncomingApproval, 0, len(toUserBalance.IncomingApprovals)-inDeletedCount)
		for idx, incomingApproval := range toUserBalance.IncomingApprovals {
			if !inDeleted[idx] {
				newIncomingApprovals = append(newIncomingApprovals, incomingApproval)
			}
		}
		toUserBalance.IncomingApprovals = newIncomingApprovals
	}

	if outDeletedCount > 0 {
		newOutgoingApprovals := make([]*types.UserOutgoingApproval, 0, len(fromUserBalance.OutgoingApprovals)-outDeletedCount)
		for idx, outgoingApproval := range fromUserBalance.OutgoingApprovals {
			if !outDeleted[idx] {
				newOutgoingApprovals = append(newOutgoingApprovals, outgoingApproval)
			}
		}
		fromUserBalance.OutgoingApprovals = newOutgoingApprovals
	}

	return fromUserBalance, toUserBalance, nil
}

func formatUintDecimal(u sdkmath.Uint) string {
	var buf [32]byte
	return string(appendUintDecimal(buf[:0], u))
}

// EmitUsedApprovalDetailsEvent emits an event with details about approvals used and coin transfers
func EmitUsedApprovalDetailsEvent(ctx sdk.Context, collectionId sdkmath.Uint, from string, to string, initiatedBy string, coinTransfers []CoinTransfers, approvalsUsed []ApprovalsUsed, balances []*types.Balance) (err error) {
	coinTransfersStr := marshalCoinTransfersJSON(coinTransfers)
	approvalsUsedStr := marshalApprovalsUsedJSON(approvalsUsed)

	balancesStr, err := marshalBalancesJSON(balances)
	if err != nil {
		return err
	}

	ctx.EventManager().EmitEvent(
		sdk.NewEvent("usedApprovalDetails",
			sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
			sdk.NewAttribute("collectionId", formatUintDecimal(collectionId)),
			sdk.NewAttribute("from", from),
			sdk.NewAttribute("to", to),
			sdk.NewAttribute("initiatedBy", initiatedBy),
			sdk.NewAttribute("coinTransfers", coinTransfersStr),
			sdk.NewAttribute("approvalsUsed", approvalsUsedStr),
			sdk.NewAttribute("balances", balancesStr),
		),
	)

	return nil
}

// EmitApprovalEvent emits an event for approval tracking
func EmitApprovalEvent(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	approverAddress string,
	approvalId string,
	amountsTrackerId string,
	approvalLevel string,
	trackerType string,
	address string,
	amountsStr string,
	numTransfersStr string,
	lastUpdatedAt sdkmath.Uint,
) {
	collectionIdStr := formatUintDecimal(collectionId)
	lastUpdatedAtStr := formatUintDecimal(lastUpdatedAt)

	totalLen := len("approval") + len(collectionIdStr) + len(approverAddress) + len(approvalId) + len(amountsTrackerId) + len(approvalLevel) + len(trackerType) + len(address)
	var eventTypeBuf [256]byte
	var buf []byte
	if totalLen <= len(eventTypeBuf) {
		buf = eventTypeBuf[:0]
	} else {
		buf = make([]byte, 0, totalLen)
	}
	buf = append(buf, "approval"...)
	buf = append(buf, collectionIdStr...)
	buf = append(buf, approverAddress...)
	buf = append(buf, approvalId...)
	buf = append(buf, amountsTrackerId...)
	buf = append(buf, approvalLevel...)
	buf = append(buf, trackerType...)
	buf = append(buf, address...)

	ctx.EventManager().EmitEvent(
		sdk.NewEvent(
			string(buf),
			sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
			sdk.NewAttribute("collectionId", collectionIdStr),
			sdk.NewAttribute("approvalId", approvalId),
			sdk.NewAttribute("approverAddress", approverAddress),
			sdk.NewAttribute("amountTrackerId", amountsTrackerId),
			sdk.NewAttribute("approvalLevel", approvalLevel),
			sdk.NewAttribute("trackerType", trackerType),
			sdk.NewAttribute("approvedAddress", address),
			sdk.NewAttribute("amounts", amountsStr),
			sdk.NewAttribute("numTransfers", numTransfersStr),
			sdk.NewAttribute("lastUpdatedAt", lastUpdatedAtStr),
		),
	)
}
