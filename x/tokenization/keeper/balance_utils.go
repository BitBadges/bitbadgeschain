package keeper

import (
	"fmt"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/gogoproto/proto"

	sdkerrors "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func deepCopyActionPermissions(src []*types.ActionPermission) []*types.ActionPermission {
	if len(src) == 0 {
		return nil
	}
	dst := make([]*types.ActionPermission, len(src))
	for i, p := range src {
		if p == nil {
			continue
		}
		dst[i] = &types.ActionPermission{
			PermanentlyPermittedTimes: types.DeepCopyRanges(p.PermanentlyPermittedTimes),
			PermanentlyForbiddenTimes: types.DeepCopyRanges(p.PermanentlyForbiddenTimes),
		}
	}
	return dst
}

func deepCopyUserOutgoingApprovalPermissions(src []*types.UserOutgoingApprovalPermission) []*types.UserOutgoingApprovalPermission {
	if len(src) == 0 {
		return nil
	}
	dst := make([]*types.UserOutgoingApprovalPermission, len(src))
	for i, p := range src {
		if p == nil {
			continue
		}
		dst[i] = &types.UserOutgoingApprovalPermission{
			ToListId:                  p.ToListId,
			InitiatedByListId:         p.InitiatedByListId,
			TransferTimes:             types.DeepCopyRanges(p.TransferTimes),
			TokenIds:                  types.DeepCopyRanges(p.TokenIds),
			OwnershipTimes:            types.DeepCopyRanges(p.OwnershipTimes),
			ApprovalId:                p.ApprovalId,
			PermanentlyPermittedTimes: types.DeepCopyRanges(p.PermanentlyPermittedTimes),
			PermanentlyForbiddenTimes: types.DeepCopyRanges(p.PermanentlyForbiddenTimes),
		}
	}
	return dst
}

func deepCopyUserIncomingApprovalPermissions(src []*types.UserIncomingApprovalPermission) []*types.UserIncomingApprovalPermission {
	if len(src) == 0 {
		return nil
	}
	dst := make([]*types.UserIncomingApprovalPermission, len(src))
	for i, p := range src {
		if p == nil {
			continue
		}
		dst[i] = &types.UserIncomingApprovalPermission{
			FromListId:                p.FromListId,
			InitiatedByListId:         p.InitiatedByListId,
			TransferTimes:             types.DeepCopyRanges(p.TransferTimes),
			TokenIds:                  types.DeepCopyRanges(p.TokenIds),
			OwnershipTimes:            types.DeepCopyRanges(p.OwnershipTimes),
			ApprovalId:                p.ApprovalId,
			PermanentlyPermittedTimes: types.DeepCopyRanges(p.PermanentlyPermittedTimes),
			PermanentlyForbiddenTimes: types.DeepCopyRanges(p.PermanentlyForbiddenTimes),
		}
	}
	return dst
}

func deepCopyUserPermissions(src *types.UserPermissions) *types.UserPermissions {
	if src == nil {
		return nil
	}
	return &types.UserPermissions{
		CanUpdateOutgoingApprovals:                         deepCopyUserOutgoingApprovalPermissions(src.CanUpdateOutgoingApprovals),
		CanUpdateIncomingApprovals:                         deepCopyUserIncomingApprovalPermissions(src.CanUpdateIncomingApprovals),
		CanUpdateAutoApproveSelfInitiatedOutgoingTransfers: deepCopyActionPermissions(src.CanUpdateAutoApproveSelfInitiatedOutgoingTransfers),
		CanUpdateAutoApproveSelfInitiatedIncomingTransfers: deepCopyActionPermissions(src.CanUpdateAutoApproveSelfInitiatedIncomingTransfers),
		CanUpdateAutoApproveAllIncomingTransfers:           deepCopyActionPermissions(src.CanUpdateAutoApproveAllIncomingTransfers),
	}
}

// getDefaultBalanceStoreForCollection creates an isolated deep copy of collection.DefaultBalances.
// Uses direct struct copying for balances, flags, and user permissions so standard collections
// avoid proto Marshal/Unmarshal overhead, falling back to proto serialization only for non-empty
// default user approval slices.
func getDefaultBalanceStoreForCollection(collection *types.TokenCollection) *types.UserBalanceStore {
	src := collection.DefaultBalances
	if src == nil {
		return &types.UserBalanceStore{}
	}

	copied := &types.UserBalanceStore{
		AutoApproveSelfInitiatedOutgoingTransfers: src.AutoApproveSelfInitiatedOutgoingTransfers,
		AutoApproveSelfInitiatedIncomingTransfers: src.AutoApproveSelfInitiatedIncomingTransfers,
		AutoApproveAllIncomingTransfers:           src.AutoApproveAllIncomingTransfers,
		UserPermissions:                           deepCopyUserPermissions(src.UserPermissions),
	}
	if len(src.Balances) > 0 {
		copied.Balances = types.DeepCopyBalances(src.Balances)
	}
	if len(src.OutgoingApprovals) > 0 {
		copied.OutgoingApprovals = make([]*types.UserOutgoingApproval, len(src.OutgoingApprovals))
		for i, ap := range src.OutgoingApprovals {
			if ap == nil {
				continue
			}
			data, err := proto.Marshal(ap)
			if err != nil {
				panic(fmt.Sprintf("failed to marshal UserOutgoingApproval for deep copy: %v", err))
			}
			var cloned types.UserOutgoingApproval
			if err := proto.Unmarshal(data, &cloned); err != nil {
				panic(fmt.Sprintf("failed to unmarshal UserOutgoingApproval for deep copy: %v", err))
			}
			copied.OutgoingApprovals[i] = &cloned
		}
	}
	if len(src.IncomingApprovals) > 0 {
		copied.IncomingApprovals = make([]*types.UserIncomingApproval, len(src.IncomingApprovals))
		for i, ap := range src.IncomingApprovals {
			if ap == nil {
				continue
			}
			data, err := proto.Marshal(ap)
			if err != nil {
				panic(fmt.Sprintf("failed to marshal UserIncomingApproval for deep copy: %v", err))
			}
			var cloned types.UserIncomingApproval
			if err := proto.Unmarshal(data, &cloned); err != nil {
				panic(fmt.Sprintf("failed to unmarshal UserIncomingApproval for deep copy: %v", err))
			}
			copied.IncomingApprovals[i] = &cloned
		}
	}

	return copied
}

// GetBalanceOrApplyDefaultReadOnly retrieves a user balance or constructs the collection default
// balance without writing approval version records to state. Callers that only inspect balances or
// delegate persistence to a subsequent write helper should use this variant.
func (k Keeper) GetBalanceOrApplyDefaultReadOnly(ctx sdk.Context, collection *types.TokenCollection, userAddress string) (*types.UserBalanceStore, bool, error) {
	balance, appliedDefault, _, err := k.getBalanceOrApplyDefaultWithHolderState(ctx, collection, userAddress, false)
	return balance, appliedDefault, err
}

// GetBalanceOrApplyDefault retrieves user balance or applies default balance store.
// When initializing defaults for a state-writing flow, approval versions are recorded in store.
func (k Keeper) GetBalanceOrApplyDefault(ctx sdk.Context, collection *types.TokenCollection, userAddress string) (*types.UserBalanceStore, bool, error) {
	balance, appliedDefault, _, err := k.getBalanceOrApplyDefaultWithHolderState(ctx, collection, userAddress, true)
	return balance, appliedDefault, err
}

// getBalanceOrApplyDefaultWithHolderState behaves like getBalanceOrApplyDefault and also reports
// oldHadBalance: whether userAddress already had a non-zero balance persisted in KVStore prior
// to applying defaults. Callers can pass oldHadBalance into setBalanceForAddressWithKnownHolderState
// to avoid a redundant KVStore read during holder count tracking.
func (k Keeper) getBalanceOrApplyDefaultWithHolderState(ctx sdk.Context, collection *types.TokenCollection, userAddress string, persistDefaultVersions bool) (*types.UserBalanceStore, bool, bool, error) {
	// Mint has unlimited balances
	if types.IsMintAddress(userAddress) {
		return &types.UserBalanceStore{}, false, false, nil
	}

	// Total address tracks minted supply — read from store or return empty.
	// Never inherits DefaultBalances since it's a protocol accumulator, not a user.
	if types.IsTotalAddress(userAddress) {
		balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)
		balance, found := k.GetUserBalanceFromStore(ctx, balanceKey)
		if !found {
			return &types.UserBalanceStore{}, false, false, nil
		}
		return balance, false, hasNonZeroBalance(balance), nil
	}

	// Special backed addresses also have unlimited balances
	if k.IsSpecialBackedAddress(ctx, collection, userAddress) {
		return &types.UserBalanceStore{
			Balances:                        []*types.Balance{},
			AutoApproveAllIncomingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		}, false, false, nil
	}

	// We get current balances or fallback to default balances
	balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)
	balance, found := k.GetUserBalanceFromStore(ctx, balanceKey)
	oldHadBalance := found && hasNonZeroBalance(balance)
	appliedDefault := false
	if !found {
		// Reserved protocol addresses (GAMM pools, wrapper/backed paths, etc.) must NEVER
		// inherit collection DefaultBalances (OutgoingApprovals, IncomingApprovals, UserPermissions).
		if k.IsAddressReservedProtocolInStore(ctx, userAddress) || k.IsBackedOrWrappingPathAddress(ctx, collection, userAddress) {
			return &types.UserBalanceStore{
				Balances:        []*types.Balance{},
				UserPermissions: &types.UserPermissions{},
			}, false, false, nil
		}

		balance = getDefaultBalanceStoreForCollection(collection)
		appliedDefault = true

		if persistDefaultVersions {
			for _, approval := range balance.IncomingApprovals {
				version, err := k.IncrementApprovalVersion(ctx, collection.CollectionId, "incoming", userAddress, approval.ApprovalId)
				if err != nil {
					return nil, false, false, sdkerrors.Wrap(err, "failed to increment approval version")
				}
				approval.Version = version
			}
			for _, approval := range balance.OutgoingApprovals {
				version, err := k.IncrementApprovalVersion(ctx, collection.CollectionId, "outgoing", userAddress, approval.ApprovalId)
				if err != nil {
					return nil, false, false, sdkerrors.Wrap(err, "failed to increment approval version")
				}
				approval.Version = version
			}
		} else {
			for _, approval := range balance.IncomingApprovals {
				vKey := ConstructApprovalVersionKey(collection.CollectionId, "incoming", userAddress, approval.ApprovalId)
				version, _ := k.GetApprovalTrackerVersionFromStore(ctx, vKey)
				approval.Version = version
			}
			for _, approval := range balance.OutgoingApprovals {
				vKey := ConstructApprovalVersionKey(collection.CollectionId, "outgoing", userAddress, approval.ApprovalId)
				version, _ := k.GetApprovalTrackerVersionFromStore(ctx, vKey)
				approval.Version = version
			}
		}
	}

	if balance.UserPermissions == nil {
		balance.UserPermissions = &types.UserPermissions{}
	}

	return balance, appliedDefault, oldHadBalance, nil
}

// SetBalanceForAddress stores a user balance for a specific address.
// Updates holder count for the collection when balance crosses zero.
func (k Keeper) SetBalanceForAddress(ctx sdk.Context, collection *types.TokenCollection, userAddress string, balance *types.UserBalanceStore) error {
	balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)

	// Get old balance for holder count tracking
	oldBalance, _ := k.GetUserBalanceFromStore(ctx, balanceKey)

	return k.setBalanceForAddressWithKnownHolderState(ctx, collection, userAddress, balance, hasNonZeroBalance(oldBalance))
}

// setBalanceForAddressWithKnownHolderState stores a user balance using the caller's already-loaded
// collection and old non-zero balance state, eliminating redundant UserBalance and Collection reads.
func (k Keeper) setBalanceForAddressWithKnownHolderState(ctx sdk.Context, collection *types.TokenCollection, userAddress string, balance *types.UserBalanceStore, oldHadBalance bool) error {
	balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)

	// Update holder count BEFORE setting new balance
	if err := k.updateHolderCountWithKnownOld(ctx, collection, userAddress, oldHadBalance, balance); err != nil {
		return err
	}

	return k.setUserBalanceInStoreWithCollection(ctx, balanceKey, balance, false, collection)
}
