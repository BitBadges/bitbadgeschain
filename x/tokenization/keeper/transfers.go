package keeper

import (
	"encoding/json"
	"fmt"
	"math"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

type TransferMetadata struct {
	To              string
	From            string
	InitiatedBy     string
	ApproverAddress string
	ApprovalLevel   string
}

type ApprovalsUsed struct {
	ApprovalId      string
	ApprovalLevel   string
	ApproverAddress string
	Version         string
}

type CoinTransfers struct {
	From          string
	To            string
	Amount        string
	Denom         string
	IsProtocolFee bool
}

// EventTracking combines approvalsUsed and coinTransfersUsed for cleaner function signatures
type EventTracking struct {
	ApprovalsUsed *[]ApprovalsUsed
	CoinTransfers *[]CoinTransfers
}

// TransferTrackingResult holds accumulated tracking data across all transfers in a message.
type TransferTrackingResult struct {
	AllApprovalsUsed []ApprovalsUsed
	AllCoinTransfers []CoinTransfers
	AllBalances      []*types.Balance
}

// HandleTransfersEnriched is like HandleTransfers but also returns accumulated tracking data
// for use in enriched Msg responses.
func (k Keeper) HandleTransfersEnriched(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string) (*TransferTrackingResult, error) {
	result := &TransferTrackingResult{}
	err := k.handleTransfersInternal(ctx, collection, transfers, initiatedBy, result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (k Keeper) HandleTransfers(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string) error {
	return k.handleTransfersInternal(ctx, collection, transfers, initiatedBy, nil)
}

// MaxTransferRecursionDepth caps nested cross-collection transfer calls (via badgeslp: coinTransfers).
const MaxTransferRecursionDepth = 4

type transferCallStackKey struct{}

type transferCallStack struct {
	activeCollections map[string]bool
	depth             int
}

func getTransferCallStack(ctx sdk.Context) transferCallStack {
	if v := ctx.Value(transferCallStackKey{}); v != nil {
		if stack, ok := v.(transferCallStack); ok {
			return stack
		}
	}
	return transferCallStack{}
}

func pushTransferCallStack(ctx sdk.Context, collectionId sdkmath.Uint) (sdk.Context, error) {
	prev := getTransferCallStack(ctx)
	colKey := collectionId.String()
	if prev.activeCollections[colKey] {
		return ctx, sdkerrors.Wrapf(types.ErrInvalidRequest, "re-entrant transfer into collection %s is not allowed", colKey)
	}
	nextDepth := prev.depth + 1
	if nextDepth > MaxTransferRecursionDepth {
		return ctx, sdkerrors.Wrapf(types.ErrInvalidRequest, "transfer recursion depth %d exceeds maximum allowed depth %d", nextDepth, MaxTransferRecursionDepth)
	}
	nextActive := make(map[string]bool, len(prev.activeCollections)+1)
	for k, v := range prev.activeCollections {
		nextActive[k] = v
	}
	nextActive[colKey] = true
	nextCtx := ctx.WithValue(transferCallStackKey{}, transferCallStack{
		activeCollections: nextActive,
		depth:             nextDepth,
	})
	return nextCtx, nil
}

func isCollectionActiveInTransferStack(ctx sdk.Context, collectionId sdkmath.Uint) bool {
	return getTransferCallStack(ctx).activeCollections[collectionId.String()]
}

func getTransferRecursionDepth(ctx sdk.Context) int {
	return getTransferCallStack(ctx).depth
}

func (k Keeper) handleTransfersInternal(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string, tracking *TransferTrackingResult) error {
	ctx, err := pushTransferCallStack(ctx, collection.CollectionId)
	if err != nil {
		return err
	}

	isArchived := types.GetIsArchived(ctx, collection)
	if isArchived {
		return customhookstypes.WrapErr(&ctx, ErrCollectionIsArchived, "collection is currently archived (read-only)")
	}

	// Validate transfers with invariants
	for _, transfer := range transfers {
		if err := types.ValidateTransferWithInvariants(ctx, transfer, true, collection); err != nil {
			// Create deterministic error message without using err.Error()
			detErrMsg := fmt.Sprintf("invariants validation failed for collection %s", collection.CollectionId.String())
			return customhookstypes.WrapErrSimple(&ctx, err, detErrMsg)
		}
	}

	for _, transfer := range transfers {
		// New supply (minting or unbacking) may only be created for ids in ValidTokenIds.
		// Existing balances are left movable even if an older id set was wider.
		if types.IsMintAddress(transfer.From) || k.IsBackingPathAddress(ctx, collection, transfer.From) {
			if err := types.ValidateBalancesWithinValidTokenIds(transfer.Balances, collection.ValidTokenIds); err != nil {
				return err
			}
		}

		fromUserBalance, _, err := k.GetBalanceOrApplyDefault(ctx, collection, transfer.From)
		if err != nil {
			return err
		}
		totalMinted := []*types.Balance{}

		for _, to := range transfer.ToAddresses {
			recipientTransferVal := *transfer
			recipientTransfer := &recipientTransferVal

			approvalsUsed := []ApprovalsUsed{}
			coinTransfers := []CoinTransfers{}
			eventTracking := &EventTracking{
				ApprovalsUsed: &approvalsUsed,
				CoinTransfers: &coinTransfers,
			}

			toUserBalance, _, err := k.GetBalanceOrApplyDefault(ctx, collection, to)
			if err != nil {
				return err
			}

			if recipientTransfer.PrecalculateBalancesFromApproval != nil && recipientTransfer.PrecalculateBalancesFromApproval.ApprovalId != "" {
				// Here, we precalculate balances from a specified approval
				precalcDetails := recipientTransfer.PrecalculateBalancesFromApproval
				transferMetadata := TransferMetadata{
					From:            recipientTransfer.From,
					To:              to,
					InitiatedBy:     initiatedBy,
					ApproverAddress: "",
					ApprovalLevel:   "collection",
				}
				approvals := collection.CollectionApprovals
				if precalcDetails.ApprovalLevel == "collection" {
					if precalcDetails.ApproverAddress != "" {
						return sdkerrors.Wrapf(ErrNotImplemented, "approver address must be blank for collection level approvals")
					}
				} else {
					if precalcDetails.ApproverAddress != to && precalcDetails.ApproverAddress != recipientTransfer.From {
						return sdkerrors.Wrapf(ErrNotImplemented, "approver address %s must match to or from address for user level precalculations", precalcDetails.ApproverAddress)
					}

					handled := false
					if precalcDetails.ApproverAddress == to && precalcDetails.ApprovalLevel == "incoming" {
						userApprovals := toUserBalance.IncomingApprovals
						approvals = types.CastIncomingTransfersToCollectionTransfers(userApprovals, to)
						handled = true
					}

					if precalcDetails.ApprovalLevel == "outgoing" && !handled && precalcDetails.ApproverAddress == recipientTransfer.From {
						userApprovals := fromUserBalance.OutgoingApprovals
						approvals = types.CastOutgoingTransfersToCollectionTransfers(userApprovals, recipientTransfer.From)
						handled = true
					}

					if !handled {
						return sdkerrors.Wrapf(ErrNotImplemented, "could not determine approval to precalculate from %s", precalcDetails.ApproverAddress)
					}
				}

				// Precalculate the balances that will be transferred without mutating the shared transfer struct
				recipientTransfer.Balances, err = k.GetPredeterminedBalancesForPrecalculationId(
					ctx,
					collection,
					approvals,
					recipientTransfer,
					transferMetadata,
				)
				if err != nil {
					return err
				}

				recipientTransfer.Balances, err = types.ValidateBalances(ctx, recipientTransfer.Balances, true)
				if err != nil {
					return err
				}
				if len(recipientTransfer.Balances) == 0 {
					return sdkerrors.Wrapf(types.ErrInvalidTransfers, "precalculated transfer balances cannot be empty")
				}

				if err := types.ValidateTransferWithInvariants(ctx, recipientTransfer, true, collection); err != nil {
					detErrMsg := fmt.Sprintf("invariants validation failed for collection %s", collection.CollectionId.String())
					return customhookstypes.WrapErrSimple(&ctx, err, detErrMsg)
				}

				if types.IsMintAddress(recipientTransfer.From) || k.IsBackingPathAddress(ctx, collection, recipientTransfer.From) {
					if err := types.ValidateBalancesWithinValidTokenIds(recipientTransfer.Balances, collection.ValidTokenIds); err != nil {
						return err
					}
				}

				amountsJsonData, err := json.Marshal(recipientTransfer)
				if err != nil {
					return err
				}
				amountsStr := string(amountsJsonData)

				EmitMessageAndIndexerEvents(ctx,
					sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
					sdk.NewAttribute("creator", initiatedBy),
					sdk.NewAttribute("collectionId", fmt.Sprint(collection.CollectionId)),
					sdk.NewAttribute("transfer", amountsStr),
				)
			}

			if types.IsMintAddress(recipientTransfer.From) {
				copiedBalances := types.DeepCopyBalances(recipientTransfer.Balances)
				totalMinted, err = types.AddBalances(ctx, totalMinted, copiedBalances)
				if err != nil {
					return err
				}
			}

			// Run global transfer checkers before HandleTransfer()
			// All must pass for the transfer to be allowed
			// In case of failure, whole transfer fails so it is rolled back
			for _, provider := range k.customGlobalTransferCheckerProviders {
				checkers := provider(ctx, recipientTransfer.From, to, initiatedBy, collection, recipientTransfer.Balances, recipientTransfer.Memo)
				for _, checker := range checkers {
					balances := types.DeepCopyBalances(recipientTransfer.Balances)
					detErrMsg, err := checker.Check(ctx, recipientTransfer.From, to, initiatedBy, collection, balances, recipientTransfer.Memo)
					if err != nil {
						if detErrMsg != "" {
							return sdkerrors.Wrapf(err, "%s: %s", checker.Name(), detErrMsg)
						}
						return sdkerrors.Wrapf(err, "%s: global transfer check failed", checker.Name())
					}
				}
			}

			fromUserBalance, toUserBalance, err = k.HandleTransfer(
				ctx,
				collection,
				recipientTransfer,
				fromUserBalance,
				toUserBalance,
				recipientTransfer.From,
				to,
				initiatedBy,
				eventTracking,
			)
			if err != nil {
				return err
			}

			// Drop coin transfers whose approval attempt was rolled back

			// Save balances after each recipient to ensure consistency.
			// This ensures that if the transaction fails partway through,
			// the state is consistent (though the cache context will roll back all changes).
			// More importantly, this ensures that fromUserBalance reflects the cumulative
			// deductions across all recipients in the loop, preventing balance calculation errors.
			if !types.IsMintAddress(recipientTransfer.From) {
				if err := k.SetBalanceForAddress(ctx, collection, recipientTransfer.From, fromUserBalance); err != nil {
					return err
				}
			}

			if err := k.SetBalanceForAddress(ctx, collection, to, toUserBalance); err != nil {
				return err
			}

			// Calculate and distribute protocol fees
			protocolFeeTransfers, err := k.CalculateAndDistributeProtocolFees(ctx, coinTransfers, initiatedBy)
			if err != nil {
				return err
			}

			// Add protocol fee transfers to the main coinTransfers slice
			coinTransfers = append(coinTransfers, protocolFeeTransfers...)

			err = EmitUsedApprovalDetailsEvent(ctx, collection.CollectionId, recipientTransfer.From, to, initiatedBy, coinTransfers, approvalsUsed, recipientTransfer.Balances)
			if err != nil {
				return err
			}

			// Accumulate tracking data if requested
			if tracking != nil {
				tracking.AllApprovalsUsed = append(tracking.AllApprovalsUsed, approvalsUsed...)
				tracking.AllCoinTransfers = append(tracking.AllCoinTransfers, coinTransfers...)
				tracking.AllBalances = append(tracking.AllBalances, recipientTransfer.Balances...)
			}
		}

		// Note: fromUserBalance is already saved after each recipient in the loop above.
		// We only need to handle the mint case here (total balances).
		if types.IsMintAddress(transfer.From) {
			// Get current Total and increment it
			totalBalances, _, err := k.GetBalanceOrApplyDefault(ctx, collection, types.TotalAddress)
			if err != nil {
				return err
			}
			totalBalances.Balances, err = types.AddBalances(ctx, totalBalances.Balances, totalMinted)
			if err != nil {
				return err
			}

			if err := k.SetBalanceForAddress(ctx, collection, types.TotalAddress, totalBalances); err != nil {
				return err
			}

			// Increment circulating supply for minted tokens
			if err := k.IncrementCirculatingSupplyOnMint(ctx, collection.CollectionId, totalMinted); err != nil {
				return err
			}
		}
	}

	// Check post-transfer invariants ONCE after ALL transfers and balance updates complete
	// This runs once per message, not per transfer or per recipient
	for _, transfer := range transfers {
		if err := k.CheckPostTransferInvariants(ctx, collection, transfer.From, transfer.ToAddresses, initiatedBy); err != nil {
			return err
		}
	}

	return nil
}

// Step 1: Check if transfer is allowed on collection level (deducting collection approvals if needed). Will return what userApprovals we need to check.
// Step 2: Check necessary approvals on user level (deducting corresponding approvals if needed)
// Step 3: If all good, we can transfer the balances
func (k Keeper) HandleTransfer(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transfer *types.Transfer,
	fromUserBalance *types.UserBalanceStore,
	toUserBalance *types.UserBalanceStore,
	from string,
	to string,
	initiatedBy string,
	eventTracking *EventTracking,
) (*types.UserBalanceStore, *types.UserBalanceStore, error) {
	if to == from {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(ErrNotImplemented, "cannot send to self")
	}

	var err error

	// Check if sending from a special address (cosmos coin wrapper path) and set up one-time approval
	isSendingFromSpecialAddress := k.IsBackedOrWrappingPathAddress(ctx, collection, from)
	isSendingToSpecialAddress := k.IsBackedOrWrappingPathAddress(ctx, collection, to)

	// Transfers involving special addresses require explicit collection approval prioritization.
	// Use a per-recipient shallow copy so this flag never leaks to subsequent recipients.
	transferForRecipient := transfer
	if isSendingFromSpecialAddress || isSendingToSpecialAddress {
		copied := *transfer
		copied.OnlyCheckPrioritizedCollectionApprovals = true
		transferForRecipient = &copied
	}

	if isSendingFromSpecialAddress {
		// Set up one-time outgoing approval for the special address to send tokens to the recipient
		// Similar to gamm pools
		currBalances, _, err := k.GetBalanceOrApplyDefault(ctx, collection, from)
		if err != nil {
			return fromUserBalance, toUserBalance, err
		}

		// Add one-time outgoing approval
		oneTimeApproval := &types.UserOutgoingApproval{
			ToListId:          to,
			InitiatedByListId: initiatedBy,
			TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
			OwnershipTimes:    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
			Version:           sdkmath.NewUint(0),
			ApprovalId:        "one-time-outgoing",
		}

		// Set version for the approval
		version, err := k.IncrementApprovalVersion(ctx, collection.CollectionId, "outgoing", from, oneTimeApproval.ApprovalId)
		if err != nil {
			return fromUserBalance, toUserBalance, err
		}
		oneTimeApproval.Version = version

		// Add to outgoing approvals
		currBalances.OutgoingApprovals = []*types.UserOutgoingApproval{oneTimeApproval}

		// Save the balance
		err = k.SetBalanceForAddress(ctx, collection, from, currBalances)
		if err != nil {
			return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(err, "failed to set one-time approval for special address")
		}

		// Update fromUserBalance to include the new approval
		fromUserBalance = currBalances
	}

	transferMetadata := TransferMetadata{
		From:            from,
		To:              to,
		InitiatedBy:     initiatedBy,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}

	transferBalances := types.DeepCopyBalances(transferForRecipient.Balances)
	userApprovals, err := k.DeductCollectionApprovalsAndGetUserApprovalsToCheck(ctx, collection, transferForRecipient, transferMetadata, eventTracking, "collection")
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(err, "collection transferability error")
	}

	if len(userApprovals) > 0 {
		for _, userApproval := range userApprovals {
			transferBalancesCopy := types.DeepCopyBalances(transferBalances)
			newTransfer := &types.Transfer{
				From:                                    from,
				ToAddresses:                             []string{to},
				Balances:                                userApproval.Balances,
				MerkleProofs:                            transferForRecipient.MerkleProofs,
				EthSignatureProofs:                      transferForRecipient.EthSignatureProofs,
				Memo:                                    transferForRecipient.Memo,
				PrioritizedApprovals:                    transferForRecipient.PrioritizedApprovals,
				OnlyCheckPrioritizedCollectionApprovals: transferForRecipient.OnlyCheckPrioritizedCollectionApprovals,
				OnlyCheckPrioritizedIncomingApprovals:   transferForRecipient.OnlyCheckPrioritizedIncomingApprovals,
				OnlyCheckPrioritizedOutgoingApprovals:   transferForRecipient.OnlyCheckPrioritizedOutgoingApprovals,
				PrecalculateBalancesFromApproval:        transferForRecipient.PrecalculateBalancesFromApproval,
			}

			if userApproval.Outgoing {
				transferMetadata.ApproverAddress = from
				transferMetadata.ApprovalLevel = "outgoing"

				err = k.DeductUserOutgoingApprovals(ctx, collection, transferBalancesCopy, newTransfer, transferMetadata, fromUserBalance, eventTracking, userApproval.UserApprovalSettings)
				if err != nil {
					return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(err, "outgoing approvals for %s", from)
				}
			} else {
				transferMetadata.ApproverAddress = to
				transferMetadata.ApprovalLevel = "incoming"

				err = k.DeductUserIncomingApprovals(ctx, collection, transferBalancesCopy, newTransfer, transferMetadata, toUserBalance, eventTracking, userApproval.UserApprovalSettings)
				if err != nil {
					return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(err, "incoming approvals for %s", to)
				}
			}
		}
	}

	// Reload fromUserBalance and toUserBalance from KVStore after approval deduction and
	// coin transfers so stale in-memory copies can never overwrite nested state mutations.
	if !types.IsMintAddress(from) && !k.IsSpecialBackedAddress(ctx, collection, from) {
		if latestFrom, found := k.GetUserBalanceFromStore(ctx, ConstructBalanceKey(from, collection.CollectionId)); found {
			fromUserBalance = latestFrom
		}
	}
	if !k.IsSpecialBackedAddress(ctx, collection, to) {
		if latestTo, found := k.GetUserBalanceFromStore(ctx, ConstructBalanceKey(to, collection.CollectionId)); found {
			toUserBalance = latestTo
		}
	}

	for _, balance := range transferBalances {
		// Mint has unlimited balances
		// Backed addresses (wrapper and backed paths) have unlimited balances
		if !types.IsMintAddress(from) && !k.IsSpecialBackedAddress(ctx, collection, from) {
			fromUserBalance.Balances, err = types.SubtractBalance(ctx, fromUserBalance.Balances, balance, false)
			if err != nil {
				detErrMsg := fmt.Sprintf("inadequate balances for transfer from %s", from)
				return &types.UserBalanceStore{}, &types.UserBalanceStore{}, customhookstypes.WrapErrSimple(&ctx, err, detErrMsg)
			}
		}

		if !k.IsSpecialBackedAddress(ctx, collection, to) {
			toUserBalance.Balances, err = types.AddBalance(ctx, toUserBalance.Balances, balance)
			if err != nil {
				return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
			}
		}
	}

	// Handle special address wrapping/unwrapping to x/bank denominations
	err = k.HandleSpecialAddressWrapping(ctx, collection, transferBalances, from, to, initiatedBy)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
	}

	// Handle special address backing/unbacking to x/bank denominations
	err = k.HandleSpecialAddressBacking(ctx, collection, transferBalances, from, to, initiatedBy)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
	}

	// Handle auto-deletions for approvals if necessary
	fromUserBalance, toUserBalance, err = k.HandleAutoDeletions(ctx, collection, fromUserBalance, toUserBalance, *eventTracking.ApprovalsUsed)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, err
	}

	// Clean up one-time approval if sending from special address
	if isSendingFromSpecialAddress {
		// Remove the one-time outgoing approval
		// This is needed as opposed to auto-deletion because technically the approval might not
		// be used if there is some forceful override (thus never deletes and we have a dangling approval)
		fromUserBalance.OutgoingApprovals = []*types.UserOutgoingApproval{}

		// Save the updated balance
		err = k.SetBalanceForAddress(ctx, collection, from, fromUserBalance)
		if err != nil {
			return &types.UserBalanceStore{}, &types.UserBalanceStore{}, sdkerrors.Wrapf(err, "failed to clean up one-time approval for special address")
		}
	}

	return fromUserBalance, toUserBalance, nil
}
