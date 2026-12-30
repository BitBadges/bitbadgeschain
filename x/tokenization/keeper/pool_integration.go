package keeper

import (
	"math/big"
	"math/bits"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func nonNegIntToUintFast(v sdkmath.Int) sdkmath.Uint {
	bi := v.BigIntMut()
	if bi.IsUint64() {
		return tokenizationtypes.NewUintFromU64(bi.Uint64())
	}
	return sdkmath.NewUintFromBigInt(bi)
}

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
	if conversionAmount.IsNil() || isUintZero(conversionAmount) {
		return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "conversion amount is zero")
	}

	amtBI := amount.BigIntMut()
	convBI := conversionAmount.BigIntMut()
	var (
		mulIsU64        bool
		mulU64          uint64
		multiplierToUse sdkmath.Uint
	)
	if amtBI.IsUint64() && convBI.IsUint64() {
		a := amtBI.Uint64()
		c := convBI.Uint64()
		if a%c != 0 {
			return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "amount is not evenly divisible by path amount")
		}
		mulU64 = a / c
		mulIsU64 = true
	} else {
		// Throw if not evenly divisible
		if !amount.Mod(conversionAmount).IsZero() {
			return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "amount is not evenly divisible by path amount")
		}
		multiplierToUse = amount.Quo(conversionAmount)
		if mBI := multiplierToUse.BigIntMut(); mBI.IsUint64() {
			mulU64 = mBI.Uint64()
			mulIsU64 = true
		}
	}

	balancesToTransfer := tokenizationtypes.DeepCopyBalances(path.Conversion.SideB)
	for _, balance := range balancesToTransfer {
		balBI := balance.Amount.BigIntMut()
		if mulIsU64 && balBI.IsUint64() {
			hi, lo := bits.Mul64(balBI.Uint64(), mulU64)
			if hi == 0 {
				balance.Amount = tokenizationtypes.NewUintFromU64(lo)
				continue
			}
			var prod big.Int
			var mBI big.Int
			mBI.SetUint64(mulU64)
			prod.Mul(balBI, &mBI)
			balance.Amount = sdkmath.NewUintFromBigInt(&prod)
			continue
		}
		var prod big.Int
		if mulIsU64 {
			var mBI big.Int
			mBI.SetUint64(mulU64)
			prod.Mul(balBI, &mBI)
		} else {
			prod.Mul(balBI, multiplierToUse.BigIntMut())
		}
		if prod.BitLen() > sdkmath.MaxBitLen {
			return nil, sdkerrors.Wrap(tokenizationtypes.ErrOverflow, "alias conversion balance amount exceeds 256-bit maximum")
		}
		balance.Amount = sdkmath.NewUintFromBigInt(&prod)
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
	oldHadBalance := found && hasNonZeroBalance(currBalances)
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
		return k.setBalanceForAddressWithKnownHolderState(ctx, collection, address, currBalances, oldHadBalance)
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
	_, _, err = k.sendNativeTokensToAddressWithPoolApprovalsForCollection(ctx, collection, fromAddress, poolAddress, denom, amount)
	return err
}

// AliasPoolTransferHint carries the already-resolved TokenCollection and exact
// post-transfer pool UserBalanceStore from a GAMM swap's alias-routing leg so
// CheckPoolLiquidityInvariant can verify the invariant without redundant KVStore reads.
type AliasPoolTransferHint struct {
	Denom       string
	Collection  *tokenizationtypes.TokenCollection
	PoolBalance *tokenizationtypes.UserBalanceStore // non-nil only when captured cleanly
}

func (k *Keeper) sendNativeTokensToAddressWithPoolApprovalsForCollection(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, fromAddress string, poolAddress string, denom string, amount sdkmath.Uint) (*tokenizationtypes.UserBalanceStore, bool, error) {
	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return nil, false, err
	}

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

	opts := &transferExecutionOptions{
		ensureCleanSystemRecipient: true,
		captureAddress:             poolAddress,
	}
	_, err = k.executeTransferTokensForCollection(ctx, collection, msg, opts)
	return opts.capturedBalance, opts.capturedClean, err
}

// SendNativeTokensFromAddressWithPoolApprovals sends native tokenization tokens from a pool address
// using a strictly scoped, in-memory pool withdrawal authorization.
// Security:
//   - Never writes ephemeral outgoing approvals or ApprovalVersion keys to KVStore.
//   - Authorization is scoped to exact (collectionId, fromAddress, recipientAddress, balances)
//     for this single call and cannot be reused or leak into nested transfers.
//   - Never bypasses collection-level approvals, archived/frozen checks, recipient incoming
//     approvals, or post-transfer invariants.
//
// This function is exported for testing purposes to verify security properties.
func (k *Keeper) SendNativeTokensFromAddressWithPoolApprovals(ctx sdk.Context, fromAddress string, recipientAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}
	_, _, err = k.sendNativeTokensFromAddressWithPoolApprovalsForCollection(ctx, collection, fromAddress, recipientAddress, denom, amount)
	return err
}

func (k *Keeper) sendNativeTokensFromAddressWithPoolApprovalsForCollection(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, fromAddress string, recipientAddress string, denom string, amount sdkmath.Uint) (*tokenizationtypes.UserBalanceStore, bool, error) {
	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return nil, false, err
	}

	poolAuth := &poolWithdrawalAuth{
		collectionId:      collection.CollectionId,
		from:              fromAddress,
		to:                recipientAddress,
		initiatedBy:       recipientAddress,
		remainingBalances: tokenizationtypes.DeepCopyBalances(balancesToTransfer),
	}

	// Restrict the outgoing (pool) side to only the scoped in-memory pool withdrawal
	// authorization — the pool cannot be drained via any other outgoing approval it happens
	// to have. The incoming (recipient) side is intentionally left unrestricted so normal
	// auto-scannable approvals (including the synthetic "all-incoming" for intermediate swap
	// addresses with AutoApproveAllIncomingTransfers=true) can satisfy the transfer.
	msg := &tokenizationtypes.MsgTransferTokens{
		Creator:      recipientAddress,
		CollectionId: collection.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:                                  fromAddress,
				ToAddresses:                           []string{recipientAddress},
				Balances:                              balancesToTransfer,
				OnlyCheckPrioritizedOutgoingApprovals: true,
			},
		},
	}

	opts := &transferExecutionOptions{
		poolAuth:       poolAuth,
		captureAddress: fromAddress,
	}
	_, err = k.executeTransferTokensForCollection(ctx, collection, msg, opts)
	if err != nil {
		return nil, false, sdkerrors.Wrapf(err, "transfer failed for pool withdrawal on collection %s", collection.CollectionId.String())
	}

	return opts.capturedBalance, opts.capturedClean, nil
}

// SendNativeTokensViaAliasDenom sends native tokens via alias denom routing
func (k *Keeper) SendNativeTokensViaAliasDenom(ctx sdk.Context, recipientAddress string, toAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}
	return k.sendNativeTokensViaAliasDenomForCollection(ctx, collection, recipientAddress, toAddress, denom, amount, nil)
}

func (k *Keeper) sendNativeTokensViaAliasDenomForCollection(ctx sdk.Context, collection *tokenizationtypes.TokenCollection, recipientAddress string, toAddress string, denom string, amount sdkmath.Uint, opts *transferExecutionOptions) error {
	balancesToTransfer, err := GetBalancesToTransferWithAlias(collection, denom, amount)
	if err != nil {
		return err
	}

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

	_, err = k.executeTransferTokensForCollection(ctx, collection, msg, opts)
	return err
}

// FundCommunityPoolViaAliasDenom funds the community pool using alias denom routing
// This handles the alias denom-specific logic (e.g., setting auto-approvals for the module address)
func (k *Keeper) FundCommunityPoolViaAliasDenom(ctx sdk.Context, fromAddress string, toAddress string, denom string, amount sdkmath.Uint) error {
	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return err
	}

	// To accept incoming transfers (if disallowed by default), ensure clean system recipient flags in-place.
	return k.sendNativeTokensViaAliasDenomForCollection(ctx, collection, fromAddress, toAddress, denom, amount, &transferExecutionOptions{
		ensureCleanSystemRecipient: true,
	})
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
	return k.sendNativeTokensViaAliasDenomForCollection(ctx, collection, fromAddress, toAddress, denom, amount, nil)
}

// SendCoinsToPoolWithAliasRouting sends coins to a pool, wrapping tokenization denoms if needed.
// IMPORTANT: Should ONLY be called when to address is a pool address
// bankKeeper is required for sending non-tokenization coins
func (k *Keeper) SendCoinsToPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	_, err := k.SendCoinsToPoolWithAliasRoutingWithHints(ctx, from, to, coins)
	return err
}

// SendCoinsToPoolWithAliasRoutingWithHints sends coins to a pool and returns any
// resolved alias collection + clean post-transfer pool balance hints for callers
// that immediately validate CheckPoolLiquidityInvariant.
func (k *Keeper) SendCoinsToPoolWithAliasRoutingWithHints(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) ([]AliasPoolTransferHint, error) {
	var hints []AliasPoolTransferHint
	// if denom is a tokenization denom, wrap it
	for _, coin := range coins {
		if coin.Amount.IsNil() || coin.Amount.IsNegative() {
			return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "invalid coin amount for %s", coin.Denom)
		}
		if CheckStartsWithAliasDenom(coin.Denom) {
			collection, _, ok := k.ResolveAliasCollection(ctx, coin.Denom)
			if !ok {
				return nil, sdkerrors.Wrapf(ErrAliasPathNotFound, "unregistered alias denom %s cannot be routed to pool", coin.Denom)
			}
			poolBal, clean, err := k.sendNativeTokensToAddressWithPoolApprovalsForCollection(ctx, collection, from.String(), to.String(), coin.Denom, nonNegIntToUintFast(coin.Amount))
			if err != nil {
				return nil, err
			}
			hint := AliasPoolTransferHint{
				Denom:      coin.Denom,
				Collection: collection,
			}
			if clean {
				hint.PoolBalance = poolBal
			}
			hints = append(hints, hint)
		} else {
			// otherwise, send the coins normally
			err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, from, to, &coin)
			if err != nil {
				return nil, err
			}
		}
	}
	return hints, nil
}

// SendCoinsFromPoolWithAliasRouting sends coins from a pool, unwrapping tokenization denoms if needed.
// IMPORTANT: Should ONLY be called when from address is a pool address
// bankKeeper is required for sending non-tokenization coins
func (k *Keeper) SendCoinsFromPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	_, err := k.SendCoinsFromPoolWithAliasRoutingWithHints(ctx, from, to, coins)
	return err
}

// SendCoinsFromPoolWithAliasRoutingWithHints sends coins from a pool and returns
// resolved alias collection + clean post-transfer pool balance hints.
func (k *Keeper) SendCoinsFromPoolWithAliasRoutingWithHints(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) ([]AliasPoolTransferHint, error) {
	if k.bankKeeper.BlockedAddr(to) {
		return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidAddress, "recipient %s is a blocked address", to.String())
	}

	var hints []AliasPoolTransferHint
	// if denom is a tokenization denom, unwrap it
	for _, coin := range coins {
		if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
			return nil, sdkerrors.Wrapf(tokenizationtypes.ErrInvalidRequest, "invalid coin amount for %s", coin.Denom)
		}
		if CheckStartsWithAliasDenom(coin.Denom) {
			if err := k.bankKeeper.IsSendEnabledCoins(ctx, coin); err != nil {
				return nil, err
			}
			collection, _, ok := k.ResolveAliasCollection(ctx, coin.Denom)
			if !ok {
				return nil, sdkerrors.Wrapf(ErrAliasPathNotFound, "unregistered alias denom %s cannot be routed from pool", coin.Denom)
			}
			poolBal, clean, err := k.sendNativeTokensFromAddressWithPoolApprovalsForCollection(ctx, collection, from.String(), to.String(), coin.Denom, nonNegIntToUintFast(coin.Amount))
			if err != nil {
				return nil, err
			}
			hint := AliasPoolTransferHint{
				Denom:      coin.Denom,
				Collection: collection,
			}
			if clean {
				hint.PoolBalance = poolBal
			}
			hints = append(hints, hint)
		} else {
			// SendCoinWithAliasRouting enforces BlockedAddr + IsSendEnabledCoins for non-alias denoms,
			// avoiding a duplicate IsSendEnabledCoins KVStore lookup on bank-routed swap outputs.
			err := k.sendManagerKeeper.SendCoinWithAliasRouting(ctx, from, to, &coin)
			if err != nil {
				return nil, err
			}
		}
	}

	return hints, nil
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
