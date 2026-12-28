package keeper

import (
	"fmt"
	"math"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// GetBalancesToTransferWithAlias calculates the balances to transfer for a given denom and amount
func GetBalancesToTransferWithAlias(collection *tokenizationtypes.TokenCollection, denom string, amount sdkmath.Uint) ([]*tokenizationtypes.Balance, error) {
	path, err := GetCorrespondingAliasPath(collection, denom)
	if err != nil {
		return nil, err
	}

	if path.Conversion == nil || path.Conversion.SideA == nil {
		return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "conversion or sideA is nil")
	}

	conversionAmount := path.Conversion.SideA.Amount
	if conversionAmount.IsZero() || conversionAmount.IsNil() {
		return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "conversion amount is zero")
	}

	// Throw if not evenly divisible
	if !amount.Mod(conversionAmount).IsZero() {
		return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "amount is not evenly divisible by path amount")
	}

	multiplierToUse := amount.Quo(conversionAmount)
	balancesToTransfer := tokenizationtypes.DeepCopyBalances(path.Conversion.SideB)
	for _, balance := range balancesToTransfer {
		prod := new(big.Int).Mul(balance.Amount.BigInt(), multiplierToUse.BigInt())
		if prod.BitLen() > sdkmath.MaxBitLen {
			return nil, sdkerrors.Wrap(tokenizationtypes.ErrOverflow, "alias conversion balance amount exceeds 256-bit maximum")
		}
		balance.Amount = sdkmath.NewUintFromBigInt(prod)
	}

	return balancesToTransfer, nil
}

// setAutoApprovalFlagsIfNeeded sets auto-approval flags on a balance if they're not already set.
// Returns true if any flags were changed, false otherwise.
// This is a DRY helper to avoid repeating the flagsChanged pattern.
func setAutoApprovalFlagsIfNeeded(balance *tokenizationtypes.UserBalanceStore) bool {
	flagsChanged := false

	// Set AutoApproveAllIncomingTransfers only if not already set
	if !balance.AutoApproveAllIncomingTransfers {
		balance.AutoApproveAllIncomingTransfers = true
		flagsChanged = true
	}

	// Set AutoApproveSelfInitiatedOutgoingTransfers only if not already set
	if !balance.AutoApproveSelfInitiatedOutgoingTransfers {
		balance.AutoApproveSelfInitiatedOutgoingTransfers = true
		flagsChanged = true
	}

	// Set AutoApproveSelfInitiatedIncomingTransfers only if not already set
	if !balance.AutoApproveSelfInitiatedIncomingTransfers {
		balance.AutoApproveSelfInitiatedIncomingTransfers = true
		flagsChanged = true
	}

	return flagsChanged
}

// initCleanSystemBalanceStore ensures a system address (pool, intermediate, wrapper/backed path)
// has auto-approval flags enabled without ever inheriting collection DefaultBalances approvals or permissions.
func (k *Keeper) initCleanSystemBalanceStore(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, address string) error {
	if tokenizationtypes.IsMintAddress(address) || tokenizationtypes.IsTotalAddress(address) || k.IsSpecialBackedAddress(ctx, collection, address) {
		return nil
	}

	balanceKey := ConstructBalanceKey(address, collection.CollectionId)
	currBalances, found := k.GetUserBalanceFromStore(ctx, balanceKey)
	changed := false
	if !found {
		currBalances = &tokenizationtypes.UserBalanceStore{
			Balances:        []*tokenizationtypes.Balance{},
			UserPermissions: &tokenizationtypes.UserPermissions{},
		}
		changed = true
	} else {
		if currBalances.UserPermissions == nil {
			currBalances.UserPermissions = &tokenizationtypes.UserPermissions{}
		}
		if len(currBalances.OutgoingApprovals) > 0 {
			currBalances.OutgoingApprovals = nil
			changed = true
		}
		if len(currBalances.IncomingApprovals) > 0 {
			currBalances.IncomingApprovals = nil
			changed = true
		}
	}

	if setAutoApprovalFlagsIfNeeded(currBalances) {
		changed = true
	}

	if changed {
		return k.SetBalanceForAddress(ctx, collection, address, currBalances)
	}
	return nil
}

// This function follows the same pattern as setAutoApproveFlagsForPathAddress to ensure
// consistent behavior and prevent unintended overrides of user-configured settings.
//
// SECURITY NOTE: This function bypasses CanUpdateAutoApproveAllIncomingTransfers permission checks
// by calling SetBalanceForAddress directly. This is intentional for pool/path addresses which are
// system addresses that require auto-approval to function correctly. This function should only be
// called from properly gated pool integration entry points (e.g., GAMM swap handlers).
func (k *Keeper) SetAllAutoApprovalFlagsForPoolAddress(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, address string) error {
	if err := k.initCleanSystemBalanceStore(ctx, collection, address); err != nil {
		return sdkerrors.Wrapf(err, "failed to set auto-approve flags for pool/path address: %s", address)
	}
	return nil
}

// SetAllAutoApprovalFlagsForIntermediateAddress sets auto-approval flags for an intermediate address.
// This is used for IBC hooks where intermediate addresses (derived from channel and sender) need
// auto-approval to function correctly. Intermediate addresses are deterministic system addresses
// that are not pool addresses but still need auto-approval for IBC hook operations.
//
// Security:
//   - Only sets flags if they're not already set (prevents overriding existing settings)
//   - Never inherits DefaultBalances approvals or permissions
func (k *Keeper) SetAllAutoApprovalFlagsForIntermediateAddress(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, address string) error {
	if err := k.initCleanSystemBalanceStore(ctx, collection, address); err != nil {
		return sdkerrors.Wrapf(err, "failed to set auto-approve flags for intermediate address: %s", address)
	}
	return nil
}

// sendNativeTokensToAddressWithPoolApprovals sends native tokens from fromAddress to a pool address.
// Only the pool (recipient) gets the auto-approval flags; the sender's own settings are never touched.
func (k *Keeper) sendNativeTokensToAddressWithPoolApprovals(ctx sdk.Context, fromAddress string, poolAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return err
	}

	err = k.SetAllAutoApprovalFlagsForPoolAddress(ctx, collection, poolAddress)
	if err != nil {
		return err
	}

	// Create and execute MsgTransferTokens to ensure proper event handling and validation
	tokenizationMsgServer := NewMsgServerImpl(k)

	// Important: We should only allow auto-scanned approvals here
	//            Anything prioritized is potentially unsafe if we are using an IBC hook (where we cannot trust the sender)
	msg := &tokenizationtypes.MsgTransferTokens{
		Creator:      fromAddress,
		CollectionId: collection.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        fromAddress,
				ToAddresses: []string{poolAddress},
				Balances:    balancesToTransfer,
			},
		},
	}

	_, err = tokenizationMsgServer.TransferTokens(ctx, msg)
	return err
}

// SendNativeTokensFromAddressWithPoolApprovals sends native tokenization tokens from an address
// Security: Uses unique approval IDs and ensures cleanup even on failure to prevent approval reuse.
// This function is exported for testing purposes to verify security properties.
func (k *Keeper) SendNativeTokensFromAddressWithPoolApprovals(ctx sdk.Context, fromAddress string, recipientAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return err
	}

	// Generate unique approval ID per pool withdrawal operation.
	// Format: "one-time-outgoing-{blockHeight}-{collectionId}-{recipient}"
	blockHeight := ctx.BlockHeight()
	approvalId := fmt.Sprintf("one-time-outgoing-%d-%s-%s", blockHeight, collection.CollectionId.String(), recipientAddress)

	// Create and execute MsgTransferTokens to ensure proper event handling and validation
	tokenizationMsgServer := NewMsgServerImpl(k)

	// Configure pool auto-approval flags and the scoped one-time outgoing approval
	// directly via SetBalanceForAddress (matching SetAllAutoApprovalFlagsForPoolAddress)
	// so pools can always withdraw tokens even when collection DefaultBalances.UserPermissions
	// restricts outgoing approval updates for regular users.
	poolBalances, appliedDefault, err := k.GetBalanceOrApplyDefault(ctx, collection, fromAddress)
	if err != nil {
		return sdkerrors.Wrapf(err, "failed to load pool balance store: %s", fromAddress)
	}
	if appliedDefault {
		poolBalances.IncomingApprovals = nil
		poolBalances.UserPermissions = &tokenizationtypes.UserPermissions{}
	}
	setAutoApprovalFlagsIfNeeded(poolBalances)

	approvalVersion, err := k.IncrementApprovalVersion(ctx, collection.CollectionId, "outgoing", fromAddress, approvalId)
	if err != nil {
		return sdkerrors.Wrapf(err, "failed to allocate version for one-time approval: %s", approvalId)
	}

	oneTimeApproval := &tokenizationtypes.UserOutgoingApproval{
		ToListId:          recipientAddress,
		InitiatedByListId: recipientAddress,
		TransferTimes:     []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		OwnershipTimes:    []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		ApprovalId:        approvalId,
		Version:           approvalVersion,
	}

	poolBalances.OutgoingApprovals = []*tokenizationtypes.UserOutgoingApproval{oneTimeApproval}
	if err := k.SetBalanceForAddress(ctx, collection, fromAddress, poolBalances); err != nil {
		return sdkerrors.Wrapf(err, "failed to create one-time approval: %s", approvalId)
	}

	// Helper function to remove the one-time approval directly from the pool balance store.
	deleteOneTimeApproval := func() error {
		updatedPoolBalances, _, err := k.GetBalanceOrApplyDefault(ctx, collection, fromAddress)
		if err != nil {
			return err
		}
		updatedPoolBalances.OutgoingApprovals = []*tokenizationtypes.UserOutgoingApproval{}
		return k.SetBalanceForAddress(ctx, collection, fromAddress, updatedPoolBalances)
	}

	// Restrict the outgoing (pool) side to only the one-time prioritized approval we just set
	// up — the pool cannot be drained via any other outgoing approval it happens to have.
	// The incoming (recipient) side is intentionally left unrestricted so normal auto-scannable
	// approvals (including the synthetic "all-incoming" for intermediate swap addresses with
	// AutoApproveAllIncomingTransfers=true) can satisfy the transfer.
	msg := &tokenizationtypes.MsgTransferTokens{
		Creator:      recipientAddress,
		CollectionId: collection.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        fromAddress,
				ToAddresses: []string{recipientAddress},
				Balances:    balancesToTransfer,
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{
						ApprovalId:      approvalId,
						ApprovalLevel:   "outgoing",
						ApproverAddress: fromAddress,
						Version:         approvalVersion,
					},
				},
				OnlyCheckPrioritizedOutgoingApprovals: true,
			},
		},
	}

	_, err = tokenizationMsgServer.TransferTokens(ctx, msg)
	if err != nil {
		// Transfer failed - clean up the approval before returning
		cleanupErr := deleteOneTimeApproval()
		if cleanupErr != nil {
			// Log cleanup error but return the original transfer error
			return sdkerrors.Wrapf(err, "transfer failed for one-time approval: %s (cleanup also failed: %v)", approvalId, cleanupErr)
		}
		return sdkerrors.Wrapf(err, "transfer failed for one-time approval: %s", approvalId)
	}

	// Transfer succeeded - delete the approval. This MUST succeed: the
	// approval is permissive (no amount/use limits), so leaving it in place
	// would let the recipient drain the pool. If cleanup fails, revert the
	// entire transaction so the approval creation is also rolled back.
	err = deleteOneTimeApproval()
	if err != nil {
		return sdkerrors.Wrapf(err, "transfer succeeded but failed to delete one-time approval: %s", approvalId)
	}

	return nil
}

// sendNativeTokensToAddressWithPoolApprovals sends native tokens to an address
func (k *Keeper) SendNativeTokensViaAliasDenom(ctx sdk.Context, recipientAddress string, toAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return err
	}

	// Create and execute MsgTransferTokens to ensure proper event handling and validation
	tokenizationMsgServer := NewMsgServerImpl(k)

	// Important: We should only allow auto-scanned approvals here
	//            Anything prioritized is potentially unsafe if we are using an IBC hook (where we cannot trust the sender)
	msg := &tokenizationtypes.MsgTransferTokens{
		Creator:      recipientAddress,
		CollectionId: collection.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        recipientAddress,
				ToAddresses: []string{toAddress},
				Balances:    balancesToTransfer,
			},
		},
	}

	_, err = tokenizationMsgServer.TransferTokens(ctx, msg)
	return err
}

// FundCommunityPoolViaAliasDenom funds the community pool using alias denom routing
// This handles the alias denom-specific logic (e.g., setting auto-approvals for the module address)
func (k *Keeper) FundCommunityPoolViaAliasDenom(ctx sdk.Context, fromAddress string, toAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	// To accept incoming transfers (if disallowed by default)
	err = k.SetAllAutoApprovalFlagsForPoolAddress(ctx, collection, toAddress)
	if err != nil {
		return err
	}

	// No approvals to be set here
	return k.SendNativeTokensViaAliasDenom(ctx, fromAddress, toAddress, denom, amount)
}

// SpendFromCommunityPoolViaAliasDenom spends from the community pool using alias denom routing
// This handles the alias denom-specific logic (e.g., setting auto-approvals for the recipient address)
func (k *Keeper) SpendFromCommunityPoolViaAliasDenom(ctx sdk.Context, fromAddress string, toAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	// To set outgoing transfers (if disallowed by default)
	err = k.SetAllAutoApprovalFlagsForPoolAddress(ctx, collection, fromAddress)
	if err != nil {
		return err
	}

	// Standard send from community pool to recipient
	return k.SendNativeTokensViaAliasDenom(ctx, fromAddress, toAddress, denom, amount)
}

// SendCoinsToPoolWithAliasRouting sends coins to a pool, wrapping tokenization denoms if needed.
// IMPORTANT: Should ONLY be called when to address is a pool address
// bankKeeper is required for sending non-tokenization coins
func (k *Keeper) SendCoinsToPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	// if denom is a tokenization denom, wrap it
	for _, coin := range coins {
		if coin.Amount.IsNil() || coin.Amount.IsNegative() {
			return sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "invalid coin amount for %s", coin.Denom)
		}
		if CheckStartsWithAliasDenom(coin.Denom) {
			if !k.CheckIsAliasDenom(ctx, coin.Denom) {
				return sdkerrors.Wrapf(ErrAliasPathNotFound, "unregistered alias denom %s cannot be routed to pool", coin.Denom)
			}
			err := k.sendNativeTokensToAddressWithPoolApprovals(ctx, from.String(), to.String(), coin.Denom, sdkmath.NewUintFromBigInt(coin.Amount.BigInt()))
			if err != nil {
				return err
			}
		} else {
			// otherwise, send the coins normally
			err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, from, to, &coin)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// SendCoinsFromPoolWithAliasRouting sends coins from a pool, unwrapping tokenization denoms if needed.
// IMPORTANT: Should ONLY be called when from address is a pool address
// bankKeeper is required for sending non-tokenization coins
func (k *Keeper) SendCoinsFromPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	if k.bankKeeper.BlockedAddr(to) {
		return sdkerrors.Wrapf(tokenizationtypes.ErrInvalidAddress, "recipient %s is a blocked address", to.String())
	}

	// if denom is a tokenization denom, unwrap it
	for _, coin := range coins {
		if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
			return sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "invalid coin amount for %s", coin.Denom)
		}
		if err := k.bankKeeper.IsSendEnabledCoins(ctx, coin); err != nil {
			return err
		}
		if CheckStartsWithAliasDenom(coin.Denom) {
			if !k.CheckIsAliasDenom(ctx, coin.Denom) {
				return sdkerrors.Wrapf(ErrAliasPathNotFound, "unregistered alias denom %s cannot be routed from pool", coin.Denom)
			}
			err := k.SendNativeTokensFromAddressWithPoolApprovals(ctx, from.String(), to.String(), coin.Denom, sdkmath.NewUintFromBigInt(coin.Amount.BigInt()))
			if err != nil {
				return err
			}
		} else {
			// otherwise, send the coins normally
			err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, from, to, &coin)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (k *Keeper) GetSpendableCoinAmountTokenizationLPOnly(ctx sdk.Context, address sdk.AccAddress, denom string) (sdkmath.Int, error) {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return sdkmath.ZeroInt(), err
	}

	// Get the corresponding wrapper path
	path, err := GetCorrespondingAliasPath(collection, denom)
	if err != nil {
		return sdkmath.ZeroInt(), err
	}

	// Get user's token balance (read-only)
	userBalances, _, err := k.GetBalanceOrApplyDefaultReadOnly(ctx, collection, address.String())
	if err != nil {
		return sdkmath.ZeroInt(), err
	}
	maxWrappableAmount, err := k.calculateMaxWrappableAmount(ctx, userBalances.Balances, path)
	if err != nil {
		return sdkmath.ZeroInt(), err
	}
	if maxWrappableAmount.IsNil() || maxWrappableAmount.BigInt().BitLen() > sdkmath.MaxBitLen {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(tokenizationtypes.ErrOverflow, "max wrappable amount exceeds 256-bit maximum")
	}

	return sdkmath.NewIntFromBigInt(maxWrappableAmount.BigInt()), nil
}
