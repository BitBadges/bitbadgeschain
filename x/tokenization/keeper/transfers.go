package keeper

import (
	"encoding/json"
	"fmt"
	"math"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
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
	ApprovalsUsed            *[]ApprovalsUsed
	CoinTransfers            *[]CoinTransfers
	RanCustomApprovalChecker bool
	incomingNettingCredits   *[]incomingNettingCredit
}

// TransferTrackingResult holds accumulated tracking data across all transfers in a message.
type TransferTrackingResult struct {
	AllApprovalsUsed []ApprovalsUsed
	AllCoinTransfers []CoinTransfers
	AllBalances      []*types.Balance
}

// poolWithdrawalAuth grants a single-call, in-memory outgoing authorization for a
// GAMM pool alias-denom withdrawal. It is never persisted to KVStore and never
// allocates an ApprovalVersion key, eliminating both ephemeral store churn and
// unbounded ApprovalVersion state growth.
//
// Security scope:
//   - Only honored when collectionId, from, to, and initiatedBy match exact fields.
//   - Only satisfies the pool's outgoing approval check (never bypasses collection-level
//     approvals, archived/frozen checks, recipient incoming approvals, or invariants).
//   - Deducted monotonically against remainingBalances so authorized tokens can never
//     be withdrawn more than once.
type poolWithdrawalAuth struct {
	collectionId      sdkmath.Uint
	from              string
	to                string
	initiatedBy       string
	remainingBalances []*types.Balance
}

func (p *poolWithdrawalAuth) consume(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	from string,
	to string,
	initiatedBy string,
	balances []*types.Balance,
) error {
	if p == nil {
		return sdkerrors.Wrap(ErrDisallowedTransfer, "missing pool withdrawal authorization")
	}
	if !p.collectionId.Equal(collectionId) || p.from != from || p.to != to || p.initiatedBy != initiatedBy {
		return sdkerrors.Wrap(ErrDisallowedTransfer, "pool withdrawal authorization scope mismatch")
	}
	filtered := types.FilterZeroBalances(balances)
	if len(filtered) == 0 {
		return sdkerrors.Wrap(types.ErrInvalidTransfers, "transfer balances cannot be empty")
	}
	remaining, err := types.SubtractBalances(ctx, filtered, p.remainingBalances)
	if err != nil {
		return sdkerrors.Wrap(ErrDisallowedTransfer, "pool withdrawal exceeds authorized balances")
	}
	p.remainingBalances = remaining
	return nil
}

type transferExecutionOptions struct {
	poolAuth                   *poolWithdrawalAuth
	ensureCleanSystemRecipient bool
	// transfersValidated is set when the caller (MsgTransferTokens / CheckAndCleanMsg)
	// has already run ValidateTransfer(ctx, transfer, true) on every transfer in the slice,
	// avoiding a redundant second ValidateTransfer pass in handleTransfersInternalWithOpts.
	transfersValidated bool
	// Optional post-transfer balance capture for a single-transfer, single-recipient
	// GAMM pool swap leg so CheckPoolLiquidityInvariant can verify the exact balance
	// just written without a redundant KVStore Get + protobuf Unmarshal.
	captureAddress  string
	capturedBalance *types.UserBalanceStore
	capturedClean   bool
}

func coinTransfersHaveAliasDenom(coinTransfers []*types.CoinTransfer) bool {
	for _, ct := range coinTransfers {
		if ct == nil {
			continue
		}
		for _, c := range ct.Coins {
			if c != nil && CheckStartsWithAliasDenom(c.Denom) {
				return true
			}
		}
	}
	return false
}

func collectionApprovalsMayReadBalanceOrAliasTransfer(approvals []*types.CollectionApproval) bool {
	for _, ap := range approvals {
		if ap == nil || ap.ApprovalCriteria == nil {
			continue
		}
		ac := ap.ApprovalCriteria
		if len(ac.MustOwnTokens) > 0 || len(ac.EvmQueryChallenges) > 0 || coinTransfersHaveAliasDenom(ac.CoinTransfers) {
			return true
		}
	}
	return false
}

func outgoingApprovalsMayReadBalanceOrAliasTransfer(approvals []*types.UserOutgoingApproval) bool {
	for _, ap := range approvals {
		if ap == nil || ap.ApprovalCriteria == nil {
			continue
		}
		ac := ap.ApprovalCriteria
		if len(ac.MustOwnTokens) > 0 || len(ac.EvmQueryChallenges) > 0 || coinTransfersHaveAliasDenom(ac.CoinTransfers) {
			return true
		}
	}
	return false
}

func (k Keeper) hasCustomCheckerForApprovals(approvals []*types.CollectionApproval) bool {
	if len(k.customCheckerProviders) == 0 || len(approvals) == 0 {
		return false
	}
	for _, ap := range approvals {
		if ap == nil || ap.ApprovalCriteria == nil {
			continue
		}
		for _, provider := range k.customCheckerProviders {
			if len(provider(ap)) > 0 {
				return true
			}
		}
	}
	return false
}

func (k Keeper) hasCustomCheckerForOutgoingApprovals(approvals []*types.UserOutgoingApproval, from string) bool {
	if len(k.customCheckerProviders) == 0 || len(approvals) == 0 {
		return false
	}
	hasCriteria := false
	for _, ap := range approvals {
		if ap != nil && ap.ApprovalCriteria != nil {
			hasCriteria = true
			break
		}
	}
	if !hasCriteria {
		return false
	}
	return k.hasCustomCheckerForApprovals(types.CastOutgoingTransfersToCollectionTransfers(approvals, from))
}

func (k Keeper) hasCustomCheckerForIncomingApprovals(approvals []*types.UserIncomingApproval, to string) bool {
	if len(k.customCheckerProviders) == 0 || len(approvals) == 0 {
		return false
	}
	hasCriteria := false
	for _, ap := range approvals {
		if ap != nil && ap.ApprovalCriteria != nil {
			hasCriteria = true
			break
		}
	}
	if !hasCriteria {
		return false
	}
	return k.hasCustomCheckerForApprovals(types.CastIncomingTransfersToCollectionTransfers(approvals, to))
}

func incomingApprovalsMayReadBalanceOrAliasTransfer(approvals []*types.UserIncomingApproval) bool {
	for _, ap := range approvals {
		if ap == nil || ap.ApprovalCriteria == nil {
			continue
		}
		ac := ap.ApprovalCriteria
		if len(ac.MustOwnTokens) > 0 || len(ac.EvmQueryChallenges) > 0 || coinTransfersHaveAliasDenom(ac.CoinTransfers) {
			return true
		}
	}
	return false
}

// HandleTransfersEnriched is like HandleTransfers but also returns accumulated tracking data
// for use in enriched Msg responses.
func (k Keeper) HandleTransfersEnriched(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string) (*TransferTrackingResult, error) {
	result := &TransferTrackingResult{}
	err := k.handleTransfersInternalWithOpts(ctx, collection, transfers, initiatedBy, result, nil)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (k Keeper) HandleTransfers(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string) error {
	return k.handleTransfersInternalWithOpts(ctx, collection, transfers, initiatedBy, nil, nil)
}

// MaxTransferRecursionDepth caps nested cross-collection transfer calls (via badgeslp: coinTransfers).
const MaxTransferRecursionDepth = 4

type transferCallStackKey struct{}

type transferCallStack struct {
	ids   [MaxTransferRecursionDepth]sdkmath.Uint
	depth int
}

func (s transferCallStack) contains(collectionId sdkmath.Uint) bool {
	for i := 0; i < s.depth; i++ {
		if s.ids[i].Equal(collectionId) {
			return true
		}
	}
	return false
}

func (s transferCallStack) containsUint64(collectionId uint64) bool {
	for i := 0; i < s.depth; i++ {
		if !s.ids[i].IsNil() && s.ids[i].BigIntMut().IsUint64() && s.ids[i].BigIntMut().Uint64() == collectionId {
			return true
		}
	}
	return false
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
	if prev.contains(collectionId) {
		return ctx, sdkerrors.Wrapf(types.ErrInvalidRequest, "re-entrant transfer into collection %s is not allowed", collectionId.String())
	}
	nextDepth := prev.depth + 1
	if nextDepth > MaxTransferRecursionDepth {
		return ctx, sdkerrors.Wrapf(types.ErrInvalidRequest, "transfer recursion depth %d exceeds maximum allowed depth %d", nextDepth, MaxTransferRecursionDepth)
	}
	prev.ids[prev.depth] = collectionId
	prev.depth = nextDepth
	return ctx.WithValue(transferCallStackKey{}, prev), nil
}

func isCollectionActiveInTransferStack(ctx sdk.Context, collectionId sdkmath.Uint) bool {
	return getTransferCallStack(ctx).contains(collectionId)
}

func getTransferRecursionDepth(ctx sdk.Context) int {
	return getTransferCallStack(ctx).depth
}

func (k Keeper) flushPendingHolderDelta(ctx sdk.Context, collectionId sdkmath.Uint, pendingHolderDelta *int64) error {
	if *pendingHolderDelta == 0 {
		return nil
	}
	if err := k.applyHolderCountDelta(ctx, collectionId, *pendingHolderDelta); err != nil {
		return err
	}
	*pendingHolderDelta = 0
	return nil
}

func (k Keeper) flushDeferredFromBalance(
	ctx sdk.Context,
	collection *types.TokenCollection,
	from string,
	fromUserBalance *types.UserBalanceStore,
	fromOldHadBalance *bool,
	fromDirty *bool,
	canDeferFromWrite bool,
	pendingHolderDelta *int64,
) error {
	if !*fromDirty || types.IsMintAddress(from) {
		return nil
	}
	if canDeferFromWrite && !k.isExcludedFromHolderCount(ctx, collection, from) {
		fromHasBalance := hasNonZeroBalance(fromUserBalance)
		if !*fromOldHadBalance && fromHasBalance {
			*pendingHolderDelta++
		} else if *fromOldHadBalance && !fromHasBalance {
			*pendingHolderDelta--
		}
		if err := k.flushPendingHolderDelta(ctx, collection.CollectionId, pendingHolderDelta); err != nil {
			return err
		}
		if err := k.setUserBalanceInStoreWithCollection(ctx, ConstructBalanceKey(from, collection.CollectionId), fromUserBalance, false, collection); err != nil {
			return err
		}
		*fromOldHadBalance = fromHasBalance
		*fromDirty = false
		return nil
	}
	if err := k.flushPendingHolderDelta(ctx, collection.CollectionId, pendingHolderDelta); err != nil {
		return err
	}
	if err := k.setBalanceForAddressWithKnownHolderState(ctx, collection, from, fromUserBalance, *fromOldHadBalance); err != nil {
		return err
	}
	*fromOldHadBalance = hasNonZeroBalance(fromUserBalance)
	*fromDirty = false
	return nil
}

func (k Keeper) handleTransfersInternal(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string, tracking *TransferTrackingResult) error {
	return k.handleTransfersInternalWithOpts(ctx, collection, transfers, initiatedBy, tracking, nil)
}

func (k Keeper) handleTransfersInternalWithOpts(ctx sdk.Context, collection *types.TokenCollection, transfers []*types.Transfer, initiatedBy string, tracking *TransferTrackingResult, opts *transferExecutionOptions) error {
	ctx, err := pushTransferCallStack(ctx, collection.CollectionId)
	if err != nil {
		return err
	}

	isArchived := types.GetIsArchived(ctx, collection)
	if isArchived {
		return customhookstypes.WrapErr(&ctx, ErrCollectionIsArchived, "collection is currently archived (read-only)")
	}

	// Validate transfers with invariants. When the caller already ran CheckAndCleanMsg(ctx, true),
	// ValidateTransfer has already succeeded on every transfer so only collection invariants remain.
	alreadyValidated := opts != nil && opts.transfersValidated
	for _, transfer := range transfers {
		var valErr error
		if alreadyValidated {
			valErr = types.ValidateTransferInvariantsOnly(transfer, collection)
		} else {
			valErr = types.ValidateTransferWithInvariants(ctx, transfer, true, collection)
		}
		if valErr != nil {
			// Create deterministic error message without using err.Error()
			detErrMsg := fmt.Sprintf("invariants validation failed for collection %s", collection.CollectionId.String())
			return customhookstypes.WrapErrSimple(&ctx, valErr, detErrMsg)
		}
	}

	collectionMayReadOrAlias := collectionApprovalsMayReadBalanceOrAliasTransfer(collection.CollectionApprovals)
	hasCustomCollectionChecker := k.hasCustomCheckerForApprovals(collection.CollectionApprovals)

	for _, transfer := range transfers {
		// New supply (minting or unbacking) may only be created for ids in ValidTokenIds.
		// Existing balances are left movable even if an older id set was wider.
		if types.IsMintAddress(transfer.From) || k.IsBackingPathAddress(ctx, collection, transfer.From) {
			if err := types.ValidateBalancesWithinValidTokenIds(transfer.Balances, collection.ValidTokenIds); err != nil {
				return err
			}
		}

		var (
			fromUserBalance   *types.UserBalanceStore
			fromOldHadBalance bool
		)
		// For scoped GAMM pool withdrawals, load directly from KVStore (mirroring
		// ensureCleanSystemRecipient) so pool senders never inherit collection
		// DefaultBalances or write ApprovalVersion keys even if unreserved.
		if opts != nil && opts.poolAuth != nil && transfer.From == opts.poolAuth.from &&
			!types.IsMintAddress(transfer.From) && !types.IsTotalAddress(transfer.From) && !k.IsSpecialBackedAddress(ctx, collection, transfer.From) {
			balanceKey := ConstructBalanceKey(transfer.From, collection.CollectionId)
			var found bool
			fromUserBalance, found = k.GetUserBalanceFromStore(ctx, balanceKey)
			fromOldHadBalance = found && hasNonZeroBalance(fromUserBalance)
			if !found {
				fromUserBalance = &types.UserBalanceStore{
					Balances:        []*types.Balance{},
					UserPermissions: &types.UserPermissions{},
				}
			} else {
				if fromUserBalance.UserPermissions == nil {
					fromUserBalance.UserPermissions = &types.UserPermissions{}
				}
				fromUserBalance.OutgoingApprovals = nil
			}
			setAutoApprovalFlagsIfNeeded(fromUserBalance)
		} else {
			fromUserBalance, _, fromOldHadBalance, err = k.getBalanceOrApplyDefaultWithHolderState(ctx, collection, transfer.From, true)
			if err != nil {
				return err
			}
		}

		totalMinted := []*types.Balance{}
		isMintTransfer := types.IsMintAddress(transfer.From)
		canCoalesceMintStats := isMintTransfer && !hasCustomCollectionChecker && !collectionMayReadOrAlias
		var mintHolderDelta int64

		fromOutgoingMayReadOrAlias := outgoingApprovalsMayReadBalanceOrAliasTransfer(fromUserBalance.OutgoingApprovals)
		hasCustomOutgoingChecker := k.hasCustomCheckerForOutgoingApprovals(fromUserBalance.OutgoingApprovals, transfer.From)

		// Deferring fromUserBalance KVStore writes across a multi-recipient transfer
		// coalesces N writes into 1 while remaining 100% equivalent when no approval
		// checker or custom provider can observe from's KVStore balance mid-loop.
		canDeferFromWrite := len(transfer.ToAddresses) > 1 &&
			!types.IsMintAddress(transfer.From) &&
			!k.IsBackedOrWrappingPathAddress(ctx, collection, transfer.From) &&
			!hasCustomCollectionChecker &&
			!hasCustomOutgoingChecker &&
			!collectionMayReadOrAlias &&
			!fromOutgoingMayReadOrAlias

		fromDirty := false
		var pendingHolderDelta int64

		for _, to := range transfer.ToAddresses {
			recipientTransferVal := *transfer
			recipientTransfer := &recipientTransferVal

			approvalsUsed := []ApprovalsUsed{}
			coinTransfers := []CoinTransfers{}
			eventTracking := &EventTracking{
				ApprovalsUsed: &approvalsUsed,
				CoinTransfers: &coinTransfers,
			}

			var (
				toUserBalance    *types.UserBalanceStore
				toOldHadBalance  bool
				recipientChanged bool
			)
			if opts != nil && opts.ensureCleanSystemRecipient &&
				!types.IsMintAddress(to) && !types.IsTotalAddress(to) && !k.IsSpecialBackedAddress(ctx, collection, to) {
				balanceKey := ConstructBalanceKey(to, collection.CollectionId)
				var found bool
				toUserBalance, found = k.GetUserBalanceFromStore(ctx, balanceKey)
				toOldHadBalance = found && hasNonZeroBalance(toUserBalance)
				if !found {
					toUserBalance = &types.UserBalanceStore{
						Balances:        []*types.Balance{},
						UserPermissions: &types.UserPermissions{},
					}
					recipientChanged = true
				} else {
					if toUserBalance.UserPermissions == nil {
						toUserBalance.UserPermissions = &types.UserPermissions{}
					}
					if len(toUserBalance.OutgoingApprovals) > 0 {
						toUserBalance.OutgoingApprovals = nil
						recipientChanged = true
					}
					if len(toUserBalance.IncomingApprovals) > 0 {
						toUserBalance.IncomingApprovals = nil
						recipientChanged = true
					}
				}
				if setAutoApprovalFlagsIfNeeded(toUserBalance) {
					recipientChanged = true
				}

				// If we mutated a clean system recipient (e.g., first-time community pool or
				// pool initialization) and any approval checker can read KVStore, persist the
				// clean store before checks run so MustOwnTokens/EvmQueryChallenges never fall
				// back to collection.DefaultBalances.
				if recipientChanged && (collectionMayReadOrAlias || hasCustomCollectionChecker || fromOutgoingMayReadOrAlias || hasCustomOutgoingChecker) {
					if err := k.setBalanceForAddressWithKnownHolderState(ctx, collection, to, toUserBalance, toOldHadBalance); err != nil {
						return err
					}
					toOldHadBalance = hasNonZeroBalance(toUserBalance)
					recipientChanged = false
				}
			} else {
				toUserBalance, _, toOldHadBalance, err = k.getBalanceOrApplyDefaultWithHolderState(ctx, collection, to, true)
				if err != nil {
					return err
				}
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

			// If from has unflushed deductions and this recipient's incoming approvals,
			// custom approval checkers, or special path handling could read from's balance
			// in KVStore or trigger a post-deduction reload, flush first.
			toIsSpecial := k.IsBackedOrWrappingPathAddress(ctx, collection, to)
			if fromDirty && (toIsSpecial ||
				incomingApprovalsMayReadBalanceOrAliasTransfer(toUserBalance.IncomingApprovals) ||
				k.hasCustomCheckerForIncomingApprovals(toUserBalance.IncomingApprovals, to)) {
				if err := k.flushDeferredFromBalance(ctx, collection, transfer.From, fromUserBalance, &fromOldHadBalance, &fromDirty, canDeferFromWrite, &pendingHolderDelta); err != nil {
					return err
				}
			}

			// Run global transfer checkers before HandleTransfer()
			// All must pass for the transfer to be allowed
			// In case of failure, whole transfer fails so it is rolled back
			ranGlobalChecker := false
			for _, provider := range k.customGlobalTransferCheckerProviders {
				checkers := provider(ctx, recipientTransfer.From, to, initiatedBy, collection, recipientTransfer.Balances, recipientTransfer.Memo)
				if len(checkers) > 0 {
					ranGlobalChecker = true
					if fromDirty {
						if err := k.flushDeferredFromBalance(ctx, collection, transfer.From, fromUserBalance, &fromOldHadBalance, &fromDirty, canDeferFromWrite, &pendingHolderDelta); err != nil {
							return err
						}
					}
					if recipientChanged {
						if err := k.setBalanceForAddressWithKnownHolderState(ctx, collection, to, toUserBalance, toOldHadBalance); err != nil {
							return err
						}
						toOldHadBalance = hasNonZeroBalance(toUserBalance)
						recipientChanged = false
					}
				}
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

			var hasAliasCoinTransfer bool
			fromUserBalance, toUserBalance, hasAliasCoinTransfer, err = k.handleTransferWithOpts(
				ctx,
				collection,
				recipientTransfer,
				fromUserBalance,
				toUserBalance,
				recipientTransfer.From,
				to,
				initiatedBy,
				eventTracking,
				opts,
				fromDirty,
				&fromOldHadBalance,
				&toOldHadBalance,
			)
			if err != nil {
				return err
			}

			// Drop coin transfers whose approval attempt was rolled back

			// Persist balances. When canDeferFromWrite is true (and no nested alias transfer
			// or special recipient path occurred), coalesce fromUserBalance writes across
			// recipients in this transfer and flush once after the loop.
			if !types.IsMintAddress(recipientTransfer.From) {
				fromDirty = true
				if !canDeferFromWrite || hasAliasCoinTransfer || toIsSpecial || ranGlobalChecker || eventTracking.RanCustomApprovalChecker {
					if err := k.flushDeferredFromBalance(ctx, collection, transfer.From, fromUserBalance, &fromOldHadBalance, &fromDirty, canDeferFromWrite, &pendingHolderDelta); err != nil {
						return err
					}
				}
			}

			if canCoalesceMintStats && !hasAliasCoinTransfer && !toIsSpecial && !ranGlobalChecker && !eventTracking.RanCustomApprovalChecker {
				if !k.isExcludedFromHolderCount(ctx, collection, to) {
					toHasBalance := hasNonZeroBalance(toUserBalance)
					if !toOldHadBalance && toHasBalance {
						mintHolderDelta++
					} else if toOldHadBalance && !toHasBalance {
						mintHolderDelta--
					}
				}
				if err := k.setUserBalanceInStoreWithCollection(ctx, ConstructBalanceKey(to, collection.CollectionId), toUserBalance, false, collection); err != nil {
					return err
				}
			} else if canDeferFromWrite && !hasAliasCoinTransfer && !toIsSpecial && !ranGlobalChecker && !eventTracking.RanCustomApprovalChecker {
				if !k.isExcludedFromHolderCount(ctx, collection, to) {
					toHasBalance := hasNonZeroBalance(toUserBalance)
					if !toOldHadBalance && toHasBalance {
						pendingHolderDelta++
					} else if toOldHadBalance && !toHasBalance {
						pendingHolderDelta--
					}
				}
				if err := k.setUserBalanceInStoreWithCollection(ctx, ConstructBalanceKey(to, collection.CollectionId), toUserBalance, false, collection); err != nil {
					return err
				}
			} else {
				if err := k.flushPendingHolderDelta(ctx, collection.CollectionId, &pendingHolderDelta); err != nil {
					return err
				}
				if err := k.setBalanceForAddressWithKnownHolderState(ctx, collection, to, toUserBalance, toOldHadBalance); err != nil {
					return err
				}
			}

			if opts != nil && opts.captureAddress != "" {
				if len(transfers) == 1 && len(transfer.ToAddresses) == 1 &&
					!hasAliasCoinTransfer && !toIsSpecial && !ranGlobalChecker &&
					!eventTracking.RanCustomApprovalChecker &&
					!k.IsBackedOrWrappingPathAddress(ctx, collection, recipientTransfer.From) {
					if recipientTransfer.From == opts.captureAddress {
						opts.capturedBalance = fromUserBalance
						opts.capturedClean = true
					} else if to == opts.captureAddress {
						opts.capturedBalance = toUserBalance
						opts.capturedClean = true
					}
				}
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

		// Flush any coalesced fromUserBalance deductions and holder-count deltas before
		// moving to the next transfer or running post-transfer invariants.
		if err := k.flushDeferredFromBalance(ctx, collection, transfer.From, fromUserBalance, &fromOldHadBalance, &fromDirty, canDeferFromWrite, &pendingHolderDelta); err != nil {
			return err
		}
		if err := k.flushPendingHolderDelta(ctx, collection.CollectionId, &pendingHolderDelta); err != nil {
			return err
		}

		// Handle the mint case here (total balances).
		if types.IsMintAddress(transfer.From) {
			// Get current Total and increment it
			totalBalances, _, totalOldHadBalance, err := k.getBalanceOrApplyDefaultWithHolderState(ctx, collection, types.TotalAddress, true)
			if err != nil {
				return err
			}
			totalBalances.Balances, err = types.AddBalances(ctx, totalBalances.Balances, totalMinted)
			if err != nil {
				return err
			}

			if err := k.setBalanceForAddressWithKnownHolderState(ctx, collection, types.TotalAddress, totalBalances, totalOldHadBalance); err != nil {
				return err
			}

			// Update circulating supply and coalesced holder count delta in one CollectionStats KV op
			if err := k.applyMintCollectionStats(ctx, collection.CollectionId, totalMinted, mintHolderDelta); err != nil {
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
	fromBal, toBal, _, err := k.handleTransferWithOpts(
		ctx,
		collection,
		transfer,
		fromUserBalance,
		toUserBalance,
		from,
		to,
		initiatedBy,
		eventTracking,
		nil,
		false,
		nil,
		nil,
	)
	return fromBal, toBal, err
}

func (k Keeper) handleTransferWithOpts(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transfer *types.Transfer,
	fromUserBalance *types.UserBalanceStore,
	toUserBalance *types.UserBalanceStore,
	from string,
	to string,
	initiatedBy string,
	eventTracking *EventTracking,
	opts *transferExecutionOptions,
	fromDirty bool,
	fromOldHadBalance *bool,
	toOldHadBalance *bool,
) (*types.UserBalanceStore, *types.UserBalanceStore, bool, error) {
	if to == from {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(ErrNotImplemented, "cannot send to self")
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
			return fromUserBalance, toUserBalance, false, err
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
			return fromUserBalance, toUserBalance, false, err
		}
		oneTimeApproval.Version = version

		// Add to outgoing approvals
		currBalances.OutgoingApprovals = []*types.UserOutgoingApproval{oneTimeApproval}

		// Save the balance
		err = k.SetBalanceForAddress(ctx, collection, from, currBalances)
		if err != nil {
			return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(err, "failed to set one-time approval for special address")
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

	coinTransfersStart := 0
	approvalsUsedStart := 0
	if eventTracking != nil {
		if eventTracking.CoinTransfers != nil {
			coinTransfersStart = len(*eventTracking.CoinTransfers)
		}
		if eventTracking.ApprovalsUsed != nil {
			approvalsUsedStart = len(*eventTracking.ApprovalsUsed)
		}
	}

	transferBalances := types.DeepCopyBalances(transferForRecipient.Balances)

	// Enable scoped UserIncomingApproval -> CollectionApproval coin-transfer netting
	// only when the recipient has at least one active, matching incoming approval with
	// an approver-funded fixed-destination coinTransfer. Wrap the full collection +
	// user-approval + per-slice deferred-coin-transfer sequence in an AtomicContext so
	// any failure (e.g., unnetted shortfall) rolls back user debits and tracker mutations atomically.
	nettingCtx := k.buildIncomingNettingContext(ctx, collection, transferForRecipient, from, to, initiatedBy, toUserBalance.IncomingApprovals)
	canNetIncoming := nettingCtx != nil
	var (
		nettingAtomic *evmcompat.AtomicContext
		execCtx       sdk.Context
	)
	if canNetIncoming {
		nettingAtomic = evmcompat.NewAtomicContext(ctx)
		execCtx = nettingAtomic.Ctx()
		if eventTracking != nil {
			defer func() {
				eventTracking.incomingNettingCredits = nil
			}()
		}
	} else {
		execCtx = ctx
	}

	rollbackNetting := func() {
		if nettingAtomic != nil {
			nettingAtomic.Rollback()
			if eventTracking != nil {
				if eventTracking.CoinTransfers != nil {
					*eventTracking.CoinTransfers = (*eventTracking.CoinTransfers)[:coinTransfersStart]
				}
				if eventTracking.ApprovalsUsed != nil {
					*eventTracking.ApprovalsUsed = (*eventTracking.ApprovalsUsed)[:approvalsUsedStart]
				}
			}
		}
	}

	var userApprovals []*UserApprovalsToCheck
	if canNetIncoming {
		userApprovals, err = k.deductCollectionApprovalsWithDefer(execCtx, collection, transferForRecipient, transferMetadata, eventTracking, "collection", nettingCtx)
	} else {
		userApprovals, err = k.DeductCollectionApprovalsAndGetUserApprovalsToCheck(execCtx, collection, transferForRecipient, transferMetadata, eventTracking, "collection")
	}
	if err != nil {
		rollbackNetting()
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(err, "collection transferability error")
	}

	collectionTransferMetadata := transferMetadata
	if len(userApprovals) > 0 {
		for _, userApproval := range userApprovals {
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

				if opts != nil && opts.poolAuth != nil {
					if err := opts.poolAuth.consume(execCtx, collection.CollectionId, from, to, initiatedBy, newTransfer.Balances); err != nil {
						rollbackNetting()
						return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(err, "outgoing approvals for %s", from)
					}
					if eventTracking != nil && eventTracking.ApprovalsUsed != nil {
						*eventTracking.ApprovalsUsed = append(*eventTracking.ApprovalsUsed, ApprovalsUsed{
							ApprovalId:      "one-time-outgoing",
							ApprovalLevel:   "outgoing",
							ApproverAddress: from,
							Version:         "0",
						})
					}
				} else {
					err = k.DeductUserOutgoingApprovals(execCtx, collection, transferBalances, newTransfer, transferMetadata, fromUserBalance, eventTracking, userApproval.UserApprovalSettings)
					if err != nil {
						rollbackNetting()
						return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(err, "outgoing approvals for %s", from)
					}
				}
			} else {
				transferMetadata.ApproverAddress = to
				transferMetadata.ApprovalLevel = "incoming"

				// Strictly isolate incoming netting credits per slice so one collection approval's
				// deferred coinTransfers can only net against credits produced while satisfying
				// that exact slice's incoming approvals.
				var sliceCredits []incomingNettingCredit
				if len(userApproval.DeferredCoinTransfers) > 0 && eventTracking != nil {
					eventTracking.incomingNettingCredits = &sliceCredits
				}
				err = k.DeductUserIncomingApprovals(execCtx, collection, transferBalances, newTransfer, transferMetadata, toUserBalance, eventTracking, userApproval.UserApprovalSettings)
				if eventTracking != nil {
					eventTracking.incomingNettingCredits = nil
				}
				if err != nil {
					rollbackNetting()
					return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(err, "incoming approvals for %s", to)
				}

				if len(userApproval.DeferredCoinTransfers) > 0 {
					var coinTransfersOut *[]CoinTransfers
					if eventTracking != nil {
						coinTransfersOut = eventTracking.CoinTransfers
					}
					detErrMsg, netErr := k.executeNettedCollectionCoinTransfers(
						execCtx,
						userApproval.DeferredCoinTransfers,
						sliceCredits,
						collectionTransferMetadata,
						coinTransfersOut,
						collection,
					)
					if netErr != nil {
						rollbackNetting()
						if detErrMsg != "" {
							return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(netErr, "collection transferability error: %s", detErrMsg)
						}
						return &types.UserBalanceStore{}, &types.UserBalanceStore{}, false, sdkerrors.Wrapf(netErr, "collection transferability error")
					}
				}
			}
		}
	}

	if nettingAtomic != nil {
		nettingAtomic.Commit()
	}

	hasAliasCoinTransfer := false
	if eventTracking != nil && eventTracking.CoinTransfers != nil {
		for _, ct := range (*eventTracking.CoinTransfers)[coinTransfersStart:] {
			if CheckStartsWithAliasDenom(ct.Denom) {
				hasAliasCoinTransfer = true
				break
			}
		}
	}

	// Reload fromUserBalance and toUserBalance from KVStore only when a nested alias coin
	// transfer or custom approval criteria checker could have mutated UserBalance state.
	// Structural invariant: never reload into fromUserBalance while fromDirty is true so
	// stale KVStore balances can never clobber unflushed in-memory deductions.
	ranCustomApprovalChecker := eventTracking != nil && eventTracking.RanCustomApprovalChecker
	if hasAliasCoinTransfer || ranCustomApprovalChecker {
		if !fromDirty && !types.IsMintAddress(from) && !k.IsSpecialBackedAddress(ctx, collection, from) {
			if latestFrom, found := k.GetUserBalanceFromStore(ctx, ConstructBalanceKey(from, collection.CollectionId)); found {
				fromUserBalance = latestFrom
				if fromOldHadBalance != nil {
					*fromOldHadBalance = hasNonZeroBalance(latestFrom)
				}
				if opts != nil && opts.poolAuth != nil && from == opts.poolAuth.from {
					fromUserBalance.OutgoingApprovals = nil
					setAutoApprovalFlagsIfNeeded(fromUserBalance)
				}
			}
		}
		if !k.IsSpecialBackedAddress(ctx, collection, to) {
			if latestTo, found := k.GetUserBalanceFromStore(ctx, ConstructBalanceKey(to, collection.CollectionId)); found {
				toUserBalance = latestTo
				if toOldHadBalance != nil {
					*toOldHadBalance = hasNonZeroBalance(latestTo)
				}
				if opts != nil && opts.ensureCleanSystemRecipient {
					if toUserBalance.UserPermissions == nil {
						toUserBalance.UserPermissions = &types.UserPermissions{}
					}
					toUserBalance.OutgoingApprovals = nil
					toUserBalance.IncomingApprovals = nil
					setAutoApprovalFlagsIfNeeded(toUserBalance)
				}
			}
		}
	}

	for _, balance := range transferBalances {
		// Mint has unlimited balances
		// Backed addresses (wrapper and backed paths) have unlimited balances
		if !types.IsMintAddress(from) && !k.IsSpecialBackedAddress(ctx, collection, from) {
			fromUserBalance.Balances, err = types.SubtractBalance(ctx, fromUserBalance.Balances, balance, false)
			if err != nil {
				detErrMsg := fmt.Sprintf("inadequate balances for transfer from %s", from)
				return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, customhookstypes.WrapErrSimple(&ctx, err, detErrMsg)
			}
		}

		if !k.IsSpecialBackedAddress(ctx, collection, to) {
			toUserBalance.Balances, err = types.AddBalance(ctx, toUserBalance.Balances, balance)
			if err != nil {
				return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, err
			}
		}
	}

	// Handle special address wrapping/unwrapping to x/bank denominations
	err = k.HandleSpecialAddressWrapping(ctx, collection, transferBalances, from, to, initiatedBy)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, err
	}

	// Handle special address backing/unbacking to x/bank denominations
	err = k.HandleSpecialAddressBacking(ctx, collection, transferBalances, from, to, initiatedBy)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, err
	}

	// Handle auto-deletions for approvals if necessary
	fromUserBalance, toUserBalance, err = k.HandleAutoDeletions(ctx, collection, fromUserBalance, toUserBalance, *eventTracking.ApprovalsUsed)
	if err != nil {
		return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, err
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
			return &types.UserBalanceStore{}, &types.UserBalanceStore{}, hasAliasCoinTransfer, sdkerrors.Wrapf(err, "failed to clean up one-time approval for special address")
		}
	}

	return fromUserBalance, toUserBalance, hasAliasCoinTransfer, nil
}
