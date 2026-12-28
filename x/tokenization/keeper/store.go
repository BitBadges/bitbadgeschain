package keeper

import (
	"encoding/binary"
	"math"
	"strconv"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// The following methods are used for the store and everything associated with tokens.
// All preconditions and checks must be handled before these functions are called.
// This file handles storing collections, balances, approvals, used challenges, next collection ID, etc.

// All the following CRUD operations must obey the key prefixes defined in keys.go.

/****************************************COLLECTIONS****************************************/

// validateCollectionBeforeStore validates a collection before storing it
func (k Keeper) validateCollectionBeforeStore(ctx sdk.Context, collection *types.TokenCollection) error {
	// Validate collection approvals with invariants (using keeper method for proper address list checking)
	if collection.Invariants != nil || len(collection.CosmosCoinWrapperPaths) > 0 {
		if err := k.ValidateCollectionApprovalsWithInvariants(ctx, collection.CollectionApprovals, false, collection); err != nil {
			return sdkerrors.Wrap(err, "collection approval validation failed")
		}

		// Validate EVM query challenges in invariants (format + that each contract address has code)
		if collection.Invariants != nil {
			if err := types.ValidateMaxSupplyWithBacking(collection.Invariants.MaxSupplyPerId, collection.Invariants.CosmosCoinBackedPath != nil); err != nil {
				return err
			}
			if err := types.ValidateEVMQueryChallenges(collection.Invariants.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrap(err, "collection invariants validation failed")
			}
			if err := k.ValidateEVMQueryChallengesAreContracts(ctx, collection.Invariants.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrap(err, "collection invariants EVM query challenges")
			}
			if collection.Invariants.NoCustomOwnershipTimes && collection.DefaultBalances != nil {
				for _, incomingApproval := range collection.DefaultBalances.IncomingApprovals {
					if err := types.ValidateNoCustomOwnershipTimesInvariant(incomingApproval.OwnershipTimes, true); err != nil {
						return sdkerrors.Wrap(err, "default balances incoming approval ownership times validation failed")
					}
					if incomingApproval.ApprovalCriteria != nil {
						if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(incomingApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
							return sdkerrors.Wrap(err, "default balances incoming approval predetermined balances validation failed")
						}
					}
				}
				for _, outgoingApproval := range collection.DefaultBalances.OutgoingApprovals {
					if err := types.ValidateNoCustomOwnershipTimesInvariant(outgoingApproval.OwnershipTimes, true); err != nil {
						return sdkerrors.Wrap(err, "default balances outgoing approval ownership times validation failed")
					}
					if outgoingApproval.ApprovalCriteria != nil {
						if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(outgoingApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
							return sdkerrors.Wrap(err, "default balances outgoing approval predetermined balances validation failed")
						}
					}
				}
			}
			if collection.Invariants.NoForcefulPostMintTransfers {
				if err := types.ValidateDefaultBalancesWithNoForcefulPostMintTransfers(collection.DefaultBalances, true); err != nil {
					return err
				}
			}
		}
	}

	if collection.DefaultBalances != nil {
		for _, approval := range collection.DefaultBalances.IncomingApprovals {
			if approval != nil && approval.ApprovalCriteria != nil && len(approval.ApprovalCriteria.EvmQueryChallenges) > 0 {
				if err := k.ValidateEVMQueryChallengesAreContracts(ctx, approval.ApprovalCriteria.EvmQueryChallenges); err != nil {
					return sdkerrors.Wrapf(err, "default balances incoming approval %s", approval.ApprovalId)
				}
			}
		}
		for _, approval := range collection.DefaultBalances.OutgoingApprovals {
			if approval != nil && approval.ApprovalCriteria != nil && len(approval.ApprovalCriteria.EvmQueryChallenges) > 0 {
				if err := k.ValidateEVMQueryChallengesAreContracts(ctx, approval.ApprovalCriteria.EvmQueryChallenges); err != nil {
					return sdkerrors.Wrapf(err, "default balances outgoing approval %s", approval.ApprovalId)
				}
			}
		}
	}

	// If cosmosCoinBackedPath is set, collection approvals cannot include the Mint address
	if collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil {
		for _, approval := range collection.CollectionApprovals {
			// Check if FromListId includes Mint
			fromIncludesMint, err := k.CheckAddresses(ctx, approval.FromListId, types.MintAddress)
			if err != nil {
				return sdkerrors.Wrapf(err, "failed to validate collection approval %s FromListId %q for backed collection", approval.ApprovalId, approval.FromListId)
			}
			if fromIncludesMint {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "collection approval FromListId cannot include Mint address when cosmosCoinBackedPath is set")
			}
		}
	}

	return nil
}

// Sets a token in the store using BadgeKey ([]byte{0x01}) as the prefix. No check if store has key already.
func (k Keeper) SetCollectionInStore(ctx sdk.Context, collection *types.TokenCollection, skipInvariants bool) error {
	if collection == nil || collection.CollectionId.IsNil() || !collection.CollectionId.BigInt().IsUint64() {
		return sdkerrors.Wrap(types.ErrInvalidCollectionID, "collection ID must be a valid uint64")
	}

	// Validate collection before storing
	if !skipInvariants {
		if err := k.validateCollectionBeforeStore(ctx, collection); err != nil {
			return err
		}
	}

	// Recompute chain-owned, read-only verifiedStandards deterministically on every write,
	// overwriting any stale or tampered value before verifiers or marshaling run.
	collection.VerifiedStandards = types.VerifyAllStandards(collection)

	// Run custom collection verifiers
	for _, verifier := range k.customCollectionVerifiers {
		if err := verifier.VerifyCollection(ctx, collection); err != nil {
			return sdkerrors.Wrapf(err, "%s: collection verification failed", verifier.Name())
		}
	}

	marshaled_token, err := k.cdc.Marshal(collection)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.TokenCollection failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(collectionStoreKey(collection.CollectionId), marshaled_token)
	return nil
}

// Gets a token from the store according to the collectionId.
func (k Keeper) GetCollectionFromStore(ctx sdk.Context, collectionId sdkmath.Uint) (*types.TokenCollection, bool) {
	var collection types.TokenCollection
	if collectionId.IsNil() || !collectionId.BigInt().IsUint64() {
		return &collection, false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_collection := store.Get(collectionStoreKey(collectionId))

	if len(marshaled_collection) == 0 {
		return &collection, false
	}
	k.cdc.MustUnmarshal(marshaled_collection, &collection)
	return &collection, true
}

// GetCollectionsFromStore defines a method for returning all tokens information by key.
func (k Keeper) GetCollectionsFromStore(ctx sdk.Context) (collections []*types.TokenCollection) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, CollectionKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close collection iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var collection types.TokenCollection
		k.cdc.MustUnmarshal(iterator.Value(), &collection)
		collections = append(collections, &collection)
	}
	return
}

// StoreHasCollectionID determines whether the specified collectionId exists
func (k Keeper) StoreHasCollectionID(ctx sdk.Context, collectionId sdkmath.Uint) bool {
	if collectionId.IsNil() || !collectionId.BigInt().IsUint64() {
		return false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(collectionStoreKey(collectionId))
}

// DeleteCollectionFromStore deletes a token from the store.
func (k Keeper) DeleteCollectionFromStore(ctx sdk.Context, collectionId sdkmath.Uint) {
	if collectionId.IsNil() || !collectionId.BigInt().IsUint64() {
		return
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(collectionStoreKey(collectionId))
}

/****************************************USER BALANCES****************************************/

// validateUserBalanceBeforeStore validates a user balance before storing it
func (k Keeper) validateUserBalanceBeforeStore(ctx sdk.Context, balanceKey string, userBalance *types.UserBalanceStore, collection *types.TokenCollection) error {
	// Get collection if not provided
	if collection == nil {
		balanceKeyDetails, err := GetDetailsFromBalanceKey(balanceKey)
		if err != nil {
			return sdkerrors.Wrapf(err, "invalid balance key format")
		}
		collectionId := balanceKeyDetails.collectionId
		var found bool
		collection, found = k.GetCollectionFromStore(ctx, collectionId)
		if !found {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "collection not found for balance validation")
		}
	}

	// Check invariants if enabled
	if collection.Invariants != nil {
		// Check noCustomOwnershipTimes invariant
		if collection.Invariants.NoCustomOwnershipTimes {
			// Validate incoming approvals
			for _, incomingApproval := range userBalance.IncomingApprovals {
				if err := types.ValidateNoCustomOwnershipTimesInvariant(incomingApproval.OwnershipTimes, true); err != nil {
					return sdkerrors.Wrap(err, "incoming approval ownership times validation failed")
				}
				if incomingApproval.ApprovalCriteria != nil {
					if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(incomingApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
						return sdkerrors.Wrap(err, "incoming approval predetermined balances validation failed")
					}
				}
			}

			// Validate outgoing approvals
			for _, outgoingApproval := range userBalance.OutgoingApprovals {
				if err := types.ValidateNoCustomOwnershipTimesInvariant(outgoingApproval.OwnershipTimes, true); err != nil {
					return sdkerrors.Wrap(err, "outgoing approval ownership times validation failed")
				}
				if outgoingApproval.ApprovalCriteria != nil {
					if err := types.ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(outgoingApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
						return sdkerrors.Wrap(err, "outgoing approval predetermined balances validation failed")
					}
				}
			}

			// Validate balances ownership times
			for _, balance := range userBalance.Balances {
				if err := types.ValidateNoCustomOwnershipTimesInvariant(balance.OwnershipTimes, true); err != nil {
					return sdkerrors.Wrap(err, "balance ownership times validation failed")
				}
			}
		}

		// Note: maxSupplyPerId check has been moved to post-transfer invariants
		// and is checked in CheckPostTransferInvariants() after all transfers complete
	}
	return nil
}

// Sets a user balance in the store using UserBalanceKey ([]byte{0x02}) as the prefix. No check if store has key already.
func (k Keeper) SetUserBalanceInStore(ctx sdk.Context, balanceKey string, userBalance *types.UserBalanceStore, skipInvariants bool) error {
	// Validate user balance before storing
	if !skipInvariants {
		if err := k.validateUserBalanceBeforeStore(ctx, balanceKey, userBalance, nil); err != nil {
			return err
		}
	}

	// NOTE: We always store a non-nil permissions object to prevent issues where
	// nil permissions would marshal to zero length, causing default balances to be
	// incorrectly populated again during deserialization.
	if userBalance.UserPermissions == nil {
		userBalance.UserPermissions = &types.UserPermissions{
			CanUpdateOutgoingApprovals:                         []*types.UserOutgoingApprovalPermission{},
			CanUpdateIncomingApprovals:                         []*types.UserIncomingApprovalPermission{},
			CanUpdateAutoApproveSelfInitiatedOutgoingTransfers: []*types.ActionPermission{},
			CanUpdateAutoApproveSelfInitiatedIncomingTransfers: []*types.ActionPermission{},
			CanUpdateAutoApproveAllIncomingTransfers:           []*types.ActionPermission{},
		}
	}

	marshaled_token_balance_info, err := k.cdc.Marshal(userBalance)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.UserBalanceStore failed")
	}

	// Prevent accidental non-BitBadges addresses from being stored
	balanceKeyDetails, err := GetDetailsFromBalanceKey(balanceKey)
	if err != nil {
		return sdkerrors.Wrapf(err, "invalid balance key format")
	}

	if types.IsMintAddress(balanceKeyDetails.address) {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "mint address cannot be stored")
	}

	if !types.IsTotalAddress(balanceKeyDetails.address) {
		if err = types.ValidateAddress(balanceKeyDetails.address, false); err != nil {
			return sdkerrors.Wrap(err, "Invalid address")
		}
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(userBalanceStoreKey(balanceKey), marshaled_token_balance_info)
	return nil
}

// Gets a user balance from the store according to the balanceID.
func (k Keeper) GetUserBalanceFromStore(ctx sdk.Context, balanceKey string) (*types.UserBalanceStore, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_token_balance_info := store.Get(userBalanceStoreKey(balanceKey))

	var UserBalance types.UserBalanceStore
	if len(marshaled_token_balance_info) == 0 {
		return &UserBalance, false
	}
	k.cdc.MustUnmarshal(marshaled_token_balance_info, &UserBalance)
	return &UserBalance, true
}

// GetUserBalancesFromStore defines a method for returning all user balances information by key.
// Returns error if any balance key cannot be parsed to prevent slice desynchronization.
func (k Keeper) GetUserBalancesFromStore(ctx sdk.Context) (balances []*types.UserBalanceStore, addresses []string, ids []sdkmath.Uint, err error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, UserBalanceKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close user balance iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var UserBalance types.UserBalanceStore
		k.cdc.MustUnmarshal(iterator.Value(), &UserBalance)

		balanceKeyDetails, err := GetDetailsFromBalanceKey(string(iterator.Key()[1:]))
		if err != nil {
			// Return error immediately on parse failure to prevent slice desynchronization
			// This ensures balances, ids, and addresses arrays remain in sync
			return nil, nil, nil, sdkerrors.Wrapf(err, "failed to parse balance key: %s", string(iterator.Key()))
		}

		// Append to all three slices atomically to maintain synchronization
		balances = append(balances, &UserBalance)
		ids = append(ids, balanceKeyDetails.collectionId)
		addresses = append(addresses, balanceKeyDetails.address)
	}
	return
}

// GetUserBalanceIdsFromStore defines a method for returning all keys of all user balances.
func (k Keeper) GetUserBalanceIdsFromStore(ctx sdk.Context) (ids []string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})

	iterator := storetypes.KVStorePrefixIterator(store, UserBalanceKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close user balance ids iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		ids = append(ids, string(iterator.Key()[1:]))
	}
	return
}

// StoreHasUserBalanceID determines whether the specified user balanceID exists in the store
func (k Keeper) StoreHasUserBalance(ctx sdk.Context, balanceKey string) bool {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(userBalanceStoreKey(balanceKey))
}

// DeleteUserBalanceFromStore deletes a user balance from the store.
func (k Keeper) DeleteUserBalanceFromStore(ctx sdk.Context, balanceKey string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(userBalanceStoreKey(balanceKey))
}

/****************************************NEXT COLLECTION ID****************************************/

// Gets the next collection ID.
func (k Keeper) GetNextCollectionId(ctx sdk.Context) sdkmath.Uint {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	nextCollectionId := store.Get(nextCollectionIdKey())
	nextCollectionIdStr := string((nextCollectionId))
	nextID := types.NewUintFromString(nextCollectionIdStr)
	return nextID
}

// Sets the next asset ID. Should only be used in InitGenesis. Everything else should call IncrementNextAssetID()
func (k Keeper) SetNextCollectionId(ctx sdk.Context, nextID sdkmath.Uint) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(nextCollectionIdKey(), []byte(nextID.String()))
}

// Increments the next collection ID by 1.
func (k Keeper) IncrementNextCollectionId(ctx sdk.Context) error {
	nextID := k.GetNextCollectionId(ctx)

	// Check for overflow before incrementing
	if nextID.Equal(sdkmath.NewUint(math.MaxUint64)) {
		return sdkerrors.Wrapf(types.ErrOverflow, "collection ID overflow: maximum number of collections reached")
	}

	newID := nextID.AddUint64(1)
	k.SetNextCollectionId(ctx, newID)
	return nil
}

/****************************************NEXT LIST ID****************************************/

// Gets the next collection ID.
func (k Keeper) GetNextAddressListCounter(ctx sdk.Context) sdkmath.Uint {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	nextID := types.NewUintFromString(string((store.Get(nextAddressListCounterKey()))))
	return nextID
}

// Sets the next asset ID. Should only be used in InitGenesis. Everything else should call IncrementNextAssetID()
func (k Keeper) SetNextAddressListCounter(ctx sdk.Context, nextID sdkmath.Uint) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(nextAddressListCounterKey(), []byte(nextID.String()))
}

// Increments the next address list counter by 1.
func (k Keeper) IncrementNextAddressListCounter(ctx sdk.Context) error {
	nextID := k.GetNextAddressListCounter(ctx)
	newID := nextID.AddUint64(1)

	// Check for overflow: if the new ID is less than the original, we've overflowed
	if newID.LT(nextID) {
		return sdkerrors.Wrapf(types.ErrOverflow, "address list counter overflow: maximum number of address lists reached")
	}

	k.SetNextAddressListCounter(ctx, newID)
	return nil
}

/********************************************************************************/
// Sets a usedClaimData in the store using UsedClaimDataKey ([]byte{0x07}) as the prefix. No check if store has key already.
func (k Keeper) IncrementChallengeTrackerInStore(ctx sdk.Context, collectionId sdkmath.Uint, addressForChallenge string, approvalLevel string, approvalId, challengeId string, leafIndex sdkmath.Uint) (sdkmath.Uint, error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	key := ConstructUsedClaimChallengeKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, leafIndex)
	currBytes := store.Get(usedClaimChallengeStoreKey(key))
	if len(currBytes) == 0 {
		legacyKey := constructLegacyUsedClaimChallengeKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, leafIndex)
		currBytes = store.Get(usedClaimChallengeStoreKey(legacyKey))
	}
	curr := sdkmath.NewUint(0)
	if currBytes != nil {
		currUint, err := strconv.ParseUint(string((currBytes)), 10, 64)
		if err != nil {
			return sdkmath.NewUint(0), sdkerrors.Wrapf(err, "failed to parse num used")
		}

		curr = sdkmath.NewUint(currUint)
	}

	// Check for overflow before incrementing
	if curr.Equal(sdkmath.NewUint(math.MaxUint64)) {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrOverflow, "challenge tracker overflow: cannot increment beyond MaxUint64")
	}

	incrementedNum := curr.AddUint64(1)
	store.Set(usedClaimChallengeStoreKey(key), []byte(incrementedNum.String()))
	return incrementedNum, nil
}

func (k Keeper) GetChallengeTrackerFromStore(ctx sdk.Context, collectionId sdkmath.Uint, addressForChallenge string, approvalLevel string, approvalId, challengeId string, leafIndex sdkmath.Uint) (sdkmath.Uint, error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	currBytes := store.Get(usedClaimChallengeStoreKey(ConstructUsedClaimChallengeKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, leafIndex)))
	if len(currBytes) == 0 {
		legacyKey := constructLegacyUsedClaimChallengeKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, leafIndex)
		currBytes = store.Get(usedClaimChallengeStoreKey(legacyKey))
	}
	curr := sdkmath.NewUint(0)
	if currBytes != nil {
		currUint, err := strconv.ParseUint(string((currBytes)), 10, 64)
		if err != nil {
			return sdkmath.NewUint(0), sdkerrors.Wrapf(err, "failed to parse num used")
		}

		curr = sdkmath.NewUint(currUint)
	}
	return curr, nil
}

func (k Keeper) GetChallengeTrackersFromStore(ctx sdk.Context) (numUsed []sdkmath.Uint, ids []string, err error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, UsedClaimChallengeKey)
	defer func() {
		if closeErr := iterator.Close(); closeErr != nil {
			k.Logger().Error("failed to close challenge tracker iterator", "error", closeErr)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		curr, parseErr := strconv.ParseUint(string(iterator.Value()), 10, 64)
		if parseErr != nil {
			return nil, nil, sdkerrors.Wrapf(parseErr, "failed to parse challenge tracker value %q for key %q", string(iterator.Value()), string(iterator.Key()[len(UsedClaimChallengeKey):]))
		}
		numUsed = append(numUsed, sdkmath.NewUint(curr))
		ids = append(ids, string(iterator.Key()[len(UsedClaimChallengeKey):]))
	}
	return numUsed, ids, nil
}

func (k Keeper) SetChallengeTrackerInStore(ctx sdk.Context, key string, numUsed sdkmath.Uint) error {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(usedClaimChallengeStoreKey(key), []byte(numUsed.String()))
	return nil
}

/****************************************ADDRESS LISTS****************************************/

func (k Keeper) SetAddressListInStore(ctx sdk.Context, addressList types.AddressList) error {
	marshaled_address_list, err := k.cdc.Marshal(&addressList)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.AddressList failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(addressListStoreKey(addressList.ListId), marshaled_address_list)
	return nil
}

func (k Keeper) GetAddressListFromStore(ctx sdk.Context, addressListId string) (types.AddressList, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_address_list := store.Get(addressListStoreKey(addressListId))

	var addressList types.AddressList
	if len(marshaled_address_list) == 0 {
		return addressList, false
	}
	k.cdc.MustUnmarshal(marshaled_address_list, &addressList)
	return addressList, true
}

func (k Keeper) GetAddressListsFromStore(ctx sdk.Context) (addressLists []*types.AddressList) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, AddressListKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close address list iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var addressList types.AddressList
		k.cdc.MustUnmarshal(iterator.Value(), &addressList)
		addressLists = append(addressLists, &addressList)
	}
	return
}

func (k Keeper) StoreHasAddressList(ctx sdk.Context, addressListId string) bool {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(addressListStoreKey(addressListId))
}

func (k Keeper) DeleteAddressListFromStore(ctx sdk.Context, addressListId string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(addressListStoreKey(addressListId))
}

/****************************************TRANSFER TRACKERS****************************************/

func (k Keeper) SetApprovalTrackerInStore(ctx sdk.Context, collectionId sdkmath.Uint, addressForApproval string, approvalId, amountTrackerId string, approvalTracker types.ApprovalTracker, level string, trackerType string, address string) error {
	marshaled_transfer_tracker, err := k.cdc.Marshal(&approvalTracker)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.ApprovalTracker failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(approvalTrackerStoreKey(ConstructApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)), marshaled_transfer_tracker)
	return nil
}

func (k Keeper) SetApprovalTrackerInStoreViaKey(ctx sdk.Context, key string, approvalTracker types.ApprovalTracker) error {
	marshaled_transfer_tracker, err := k.cdc.Marshal(&approvalTracker)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.ApprovalTracker failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(approvalTrackerStoreKey(key), marshaled_transfer_tracker)
	return nil
}

func (k Keeper) GetApprovalTrackerFromStore(ctx sdk.Context, collectionId sdkmath.Uint, addressForApproval string, approvalId string, amountTrackerId string, level string, trackerType string, address string) (types.ApprovalTracker, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_transfer_tracker := store.Get(approvalTrackerStoreKey(ConstructApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)))
	if len(marshaled_transfer_tracker) == 0 {
		// Preserve consumed limits from before v2. New writes isolate any legacy-colliding tuples.
		marshaled_transfer_tracker = store.Get(approvalTrackerStoreKey(constructLegacyApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)))
	}

	var approvalTracker types.ApprovalTracker
	if len(marshaled_transfer_tracker) == 0 {
		return approvalTracker, false
	}
	k.cdc.MustUnmarshal(marshaled_transfer_tracker, &approvalTracker)
	return approvalTracker, true
}

func (k Keeper) GetApprovalTrackersFromStore(ctx sdk.Context) (approvalTrackers []*types.ApprovalTracker, ids []string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, ApprovalTrackerKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close approval tracker iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var approvalTracker types.ApprovalTracker
		k.cdc.MustUnmarshal(iterator.Value(), &approvalTracker)
		approvalTrackers = append(approvalTrackers, &approvalTracker)

		ids = append(ids, string(iterator.Key()[1:]))
	}
	return
}

func (k Keeper) StoreHasApprovalTracker(ctx sdk.Context, collectionId sdkmath.Uint, addressForApproval string, approvalId, amountTrackerId string, level string, trackerType string, address string) bool {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(approvalTrackerStoreKey(ConstructApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address))) ||
		store.Has(approvalTrackerStoreKey(constructLegacyApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)))
}

func (k Keeper) DeleteApprovalTrackerFromStore(ctx sdk.Context, collectionId sdkmath.Uint, addressForApproval string, approvalId, amountTrackerId string, level string, trackerType string, address string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(approvalTrackerStoreKey(ConstructApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)))
	store.Delete(approvalTrackerStoreKey(constructLegacyApprovalTrackerKey(collectionId, addressForApproval, approvalId, amountTrackerId, level, trackerType, address)))
}

/** -------------------------------------- VERSION TRACKERS FOR APPROVAL IDS -------------------------------------- */

func (k Keeper) IncrementApprovalVersion(ctx sdk.Context, collectionId sdkmath.Uint, approvalLevel string, approverAddress string, approvalId string) (sdkmath.Uint, error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	version := store.Get(approvalVersionStoreKey(ConstructApprovalVersionKey(collectionId, approvalLevel, approverAddress, approvalId)))
	if version == nil {
		store.Set(approvalVersionStoreKey(ConstructApprovalVersionKey(collectionId, approvalLevel, approverAddress, approvalId)), []byte("0"))
		return sdkmath.NewUint(0), nil
	} else {
		versionUint, err := strconv.ParseUint(string(version), 10, 64)
		if err != nil {
			// Return error on parse failure to prevent silent data corruption
			return sdkmath.NewUint(0), sdkerrors.Wrapf(err, "failed to parse approval version for collection %s, level %s, approver %s, approvalId %s", collectionId.String(), approvalLevel, approverAddress, approvalId)
		}

		versionUint++
		newVersion := sdkmath.NewUint(versionUint)
		store.Set(approvalVersionStoreKey(ConstructApprovalVersionKey(collectionId, approvalLevel, approverAddress, approvalId)), []byte(newVersion.String()))
		return newVersion, nil
	}
}

func (k Keeper) ResetApprovalVersion(ctx sdk.Context, collectionId sdkmath.Uint, approvalLevel string, approverAddress string, approvalId string) sdkmath.Uint {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(approvalVersionStoreKey(ConstructApprovalVersionKey(collectionId, approvalLevel, approverAddress, approvalId)), []byte("0"))
	return sdkmath.NewUint(0)
}

func (k Keeper) GetApprovalTrackerVersionsFromStore(ctx sdk.Context) (versions []sdkmath.Uint, ids []string, err error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, ApprovalVersionKey)
	defer func() {
		if closeErr := iterator.Close(); closeErr != nil {
			k.Logger().Error("failed to close approval version iterator", "error", closeErr)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		version, parseErr := strconv.ParseUint(string(iterator.Value()), 10, 64)
		if parseErr != nil {
			return nil, nil, sdkerrors.Wrapf(parseErr, "failed to parse approval version value %q for key %q", string(iterator.Value()), string(iterator.Key()[len(ApprovalVersionKey):]))
		}
		versions = append(versions, sdkmath.NewUint(version))
		ids = append(ids, string(iterator.Key()[len(ApprovalVersionKey):]))
	}
	return versions, ids, nil
}

func (k Keeper) SetApprovalTrackerVersionInStore(ctx sdk.Context, key string, version sdkmath.Uint) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(approvalVersionStoreKey(key), []byte(version.String()))
}

func (k Keeper) GetApprovalTrackerVersionFromStore(ctx sdk.Context, key string) (sdkmath.Uint, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	version := store.Get(approvalVersionStoreKey(key))
	if version == nil {
		return sdkmath.NewUint(0), false
	}
	versionUint, err := strconv.ParseUint(string(version), 10, 64)
	if err != nil {
		// Return false on parse error - this indicates data corruption
		return sdkmath.NewUint(0), false
	}
	return sdkmath.NewUint(versionUint), true
}

/****************************************DYNAMIC STORES****************************************/

func (k Keeper) SetDynamicStoreInStore(ctx sdk.Context, dynamicStore types.DynamicStore) error {
	if dynamicStore.StoreId.IsNil() || !dynamicStore.StoreId.BigInt().IsUint64() {
		return sdkerrors.Wrap(types.ErrInvalidDynamicStoreID, "store ID must be a valid uint64")
	}
	marshaled_dynamic_store, err := k.cdc.Marshal(&dynamicStore)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.DynamicStore failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(dynamicStoreStoreKey(dynamicStore.StoreId), marshaled_dynamic_store)
	return nil
}

func (k Keeper) GetDynamicStoreFromStore(ctx sdk.Context, storeId sdkmath.Uint) (types.DynamicStore, bool) {
	var dynamicStore types.DynamicStore
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return dynamicStore, false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_dynamic_store := store.Get(dynamicStoreStoreKey(storeId))

	if len(marshaled_dynamic_store) == 0 {
		return dynamicStore, false
	}
	k.cdc.MustUnmarshal(marshaled_dynamic_store, &dynamicStore)
	return dynamicStore, true
}

func (k Keeper) GetDynamicStoresFromStore(ctx sdk.Context) (dynamicStores []*types.DynamicStore) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, DynamicStoreKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close dynamic store iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var dynamicStore types.DynamicStore
		k.cdc.MustUnmarshal(iterator.Value(), &dynamicStore)
		dynamicStores = append(dynamicStores, &dynamicStore)
	}
	return
}

func (k Keeper) StoreHasDynamicStore(ctx sdk.Context, storeId sdkmath.Uint) bool {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(dynamicStoreStoreKey(storeId))
}

func (k Keeper) DeleteDynamicStoreFromStore(ctx sdk.Context, storeId sdkmath.Uint) {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(dynamicStoreStoreKey(storeId))
}

/****************************************NEXT DYNAMIC STORE ID****************************************/

func (k Keeper) GetNextDynamicStoreId(ctx sdk.Context) sdkmath.Uint {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	nextID := types.NewUintFromString(string((store.Get(nextDynamicStoreIdKey()))))
	return nextID
}

func (k Keeper) SetNextDynamicStoreId(ctx sdk.Context, nextID sdkmath.Uint) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(nextDynamicStoreIdKey(), []byte(nextID.String()))
}

func (k Keeper) IncrementNextDynamicStoreId(ctx sdk.Context) error {
	nextID := k.GetNextDynamicStoreId(ctx)

	// Check for overflow before incrementing
	if nextID.Equal(sdkmath.NewUint(math.MaxUint64)) {
		return sdkerrors.Wrapf(types.ErrOverflow, "dynamic store ID overflow: cannot increment beyond MaxUint64")
	}

	k.SetNextDynamicStoreId(ctx, nextID.AddUint64(1))
	return nil
}

/****************************************DYNAMIC STORE VALUES****************************************/

// Sets a dynamic store value in the store using DynamicStoreValueKey ([]byte{0x0F}) as the prefix.
func (k Keeper) SetDynamicStoreValueInStore(ctx sdk.Context, storeId sdkmath.Uint, address string, value bool) error {
	// Validate inputs
	if storeId.IsNil() || storeId.IsZero() || !storeId.BigInt().IsUint64() {
		return sdkerrors.Wrapf(types.ErrInvalidDynamicStoreID, "store ID must be a non-zero uint64")
	}
	if address == "" {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "address cannot be empty")
	}

	dynamicStoreValue := types.DynamicStoreValue{
		StoreId: storeId,
		Address: address,
		Value:   value,
	}

	marshaled_value, err := k.cdc.Marshal(&dynamicStoreValue)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.DynamicStoreValue failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(dynamicStoreValueStoreKey(storeId, address), marshaled_value)
	return nil
}

// Gets a dynamic store value from the store according to the storeId and address.
func (k Keeper) GetDynamicStoreValueFromStore(ctx sdk.Context, storeId sdkmath.Uint, address string) (types.DynamicStoreValue, bool) {
	var dynamicStoreValue types.DynamicStoreValue
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return dynamicStoreValue, false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_value := store.Get(dynamicStoreValueStoreKey(storeId, address))

	if len(marshaled_value) == 0 {
		return dynamicStoreValue, false
	}
	k.cdc.MustUnmarshal(marshaled_value, &dynamicStoreValue)
	return dynamicStoreValue, true
}

// GetDynamicStoreValuesFromStore defines a method for returning all dynamic store values for a given store.
func (k Keeper) GetDynamicStoreValuesFromStore(ctx sdk.Context, storeId sdkmath.Uint) (dynamicStoreValues []*types.DynamicStoreValue) {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return nil
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	// Use fixed-width binary encoding to prevent prefix collisions
	// Decimal string "1" would match "10", "11", etc., causing incorrect iteration
	prefix := make([]byte, len(DynamicStoreValueKey)+IDLength)
	copy(prefix, DynamicStoreValueKey)
	binary.BigEndian.PutUint64(prefix[len(DynamicStoreValueKey):], storeId.Uint64())
	iterator := storetypes.KVStorePrefixIterator(store, prefix)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close dynamic store value iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var dynamicStoreValue types.DynamicStoreValue
		k.cdc.MustUnmarshal(iterator.Value(), &dynamicStoreValue)
		dynamicStoreValues = append(dynamicStoreValues, &dynamicStoreValue)
	}
	return
}

// GetAllDynamicStoreValuesFromStore defines a method for returning all dynamic store values across all stores.
func (k Keeper) GetAllDynamicStoreValuesFromStore(ctx sdk.Context) (dynamicStoreValues []*types.DynamicStoreValue) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, DynamicStoreValueKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close dynamic store values iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var dynamicStoreValue types.DynamicStoreValue
		k.cdc.MustUnmarshal(iterator.Value(), &dynamicStoreValue)
		dynamicStoreValues = append(dynamicStoreValues, &dynamicStoreValue)
	}
	return
}

// StoreHasDynamicStoreValue determines whether the specified dynamic store value exists in the store
func (k Keeper) StoreHasDynamicStoreValue(ctx sdk.Context, storeId sdkmath.Uint, address string) bool {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return store.Has(dynamicStoreValueStoreKey(storeId, address))
}

// DeleteDynamicStoreValueFromStore deletes a dynamic store value from the store.
func (k Keeper) DeleteDynamicStoreValueFromStore(ctx sdk.Context, storeId sdkmath.Uint, address string) {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(dynamicStoreValueStoreKey(storeId, address))
}

// DeleteAllDynamicStoreValues removes all values stored under the given dynamic store ID.
func (k Keeper) DeleteAllDynamicStoreValues(ctx sdk.Context, storeId sdkmath.Uint) {
	if storeId.IsNil() || !storeId.BigInt().IsUint64() {
		return
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	valuePrefix := make([]byte, len(DynamicStoreValueKey)+IDLength)
	copy(valuePrefix, DynamicStoreValueKey)
	binary.BigEndian.PutUint64(valuePrefix[len(DynamicStoreValueKey):], storeId.Uint64())

	iterator := storetypes.KVStorePrefixIterator(store, valuePrefix)
	var keysToDelete [][]byte
	for ; iterator.Valid(); iterator.Next() {
		keysToDelete = append(keysToDelete, append([]byte(nil), iterator.Key()...))
	}
	if err := iterator.Close(); err != nil {
		k.Logger().Error("failed to close dynamic store values delete iterator", "error", err)
	}
	for _, key := range keysToDelete {
		store.Delete(key)
	}
}

/****************************************ETH SIGNATURE TRACKERS****************************************/

// SetETHSignatureTrackerInStore sets an ETH signature tracker in the store using ETHSignatureTrackerKey ([]byte{0x10}) as the prefix.
func (k Keeper) SetETHSignatureTrackerInStore(ctx sdk.Context, key string, numUsed sdkmath.Uint) error {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(ethSignatureTrackerStoreKey(key), []byte(numUsed.String()))
	return nil
}

// GetETHSignatureTrackerFromStore gets an ETH signature tracker from the store.
func (k Keeper) GetETHSignatureTrackerFromStore(ctx sdk.Context, key string) (sdkmath.Uint, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_data := store.Get(ethSignatureTrackerStoreKey(key))

	if len(marshaled_data) == 0 {
		return sdkmath.NewUint(0), false
	}

	numUsed, err := sdkmath.ParseUint(string(marshaled_data))
	if err != nil {
		return sdkmath.NewUint(0), false
	}
	return numUsed, true
}

// GetETHSignatureTrackersFromStore gets all ETH signature trackers from the store.
func (k Keeper) GetETHSignatureTrackersFromStore(ctx sdk.Context) (numUsed []sdkmath.Uint, ids []string, err error) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, ETHSignatureTrackerKey)
	defer func() {
		if closeErr := iterator.Close(); closeErr != nil {
			k.Logger().Error("failed to close eth signature tracker iterator", "error", closeErr)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		tracker, parseErr := sdkmath.ParseUint(string(iterator.Value()))
		if parseErr != nil {
			return nil, nil, sdkerrors.Wrapf(parseErr, "failed to parse eth signature tracker value %q for key %q", string(iterator.Value()), string(iterator.Key()[len(ETHSignatureTrackerKey):]))
		}
		numUsed = append(numUsed, tracker)
		ids = append(ids, string(iterator.Key()[len(ETHSignatureTrackerKey):]))
	}
	return numUsed, ids, nil
}

// IncrementETHSignatureTrackerInStore increments the usage count for an ETH signature tracker.
func (k Keeper) IncrementETHSignatureTrackerInStore(ctx sdk.Context, key string) (sdkmath.Uint, error) {
	currentNumUsed, exists := k.GetETHSignatureTrackerFromStore(ctx, key)
	if !exists {
		currentNumUsed = sdkmath.NewUint(0)
	}

	newNumUsed := currentNumUsed.Add(sdkmath.NewUint(1))
	err := k.SetETHSignatureTrackerInStore(ctx, key, newNumUsed)
	if err != nil {
		return sdkmath.NewUint(0), err
	}

	return newNumUsed, nil
}

/****************************************VOTING TRACKERS****************************************/

// SetVoteInStore sets a vote in the store using VotingTrackerKey ([]byte{0x14}) as the prefix.
func (k Keeper) SetVoteInStore(ctx sdk.Context, key string, vote *types.VoteProof) error {
	marshaled_vote, err := k.cdc.Marshal(vote)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.VoteProof failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(votingTrackerStoreKey(key), marshaled_vote)
	return nil
}

// GetVoteFromStore gets a vote from the store.
func (k Keeper) GetVoteFromStore(ctx sdk.Context, key string) (*types.VoteProof, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled_vote := store.Get(votingTrackerStoreKey(key))
	if len(marshaled_vote) == 0 {
		if legacyKey, ok := legacyVotingTrackerKey(key); ok {
			marshaled_vote = store.Get(votingTrackerStoreKey(legacyKey))
		}
	}

	if len(marshaled_vote) == 0 {
		return nil, false
	}

	var vote types.VoteProof
	k.cdc.MustUnmarshal(marshaled_vote, &vote)
	return &vote, true
}

// MaxVotesQueryScan bounds the maximum number of store entries scanned by a single GetVotes query.
const MaxVotesQueryScan = 1000

// GetVotesFromStore gets all votes from the store (used for genesis export).
func (k Keeper) GetVotesFromStore(ctx sdk.Context) (votes []*types.VoteProof, ids []string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, VotingTrackerKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close voting tracker iterator", "error", err)
		}
	}()
	for ; iterator.Valid(); iterator.Next() {
		var vote types.VoteProof
		k.cdc.MustUnmarshal(iterator.Value(), &vote)
		votes = append(votes, &vote)
		ids = append(ids, string(iterator.Key()[len(VotingTrackerKey):]))
	}
	return
}

// GetVotesForProposalPrefix retrieves votes for a specific proposal using prefix-scoped KVStore
// iteration rather than scanning the entire VotingTrackerKey namespace.
//   - When transferDigest != "": iterates strictly over the 6-field v2 digest-scoped prefix.
//   - When transferDigest == "": iterates strictly over the v2 proposal prefix (matching both
//     5-field unbound and 6-field bound entries) and the legacy proposal prefix (deduplicating
//     legacy entries superseded by v2 unbound entries).
func (k Keeper) GetVotesForProposalPrefix(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	proposalId string,
	transferDigest string,
) []*types.VoteProof {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})

	if transferDigest != "" {
		v2DigestPrefix := constructV2TrackerKey(
			collectionId,
			approverAddress,
			approvalLevel,
			approvalId,
			proposalId,
			transferDigest,
		)
		iter := storetypes.KVStorePrefixIterator(store, votingTrackerStoreKey(v2DigestPrefix))
		defer func() {
			if err := iter.Close(); err != nil {
				k.Logger().Error("failed to close scoped voting tracker iterator", "error", err)
			}
		}()

		var matchingVotes []*types.VoteProof
		scanned := 0
		for ; iter.Valid() && scanned < MaxVotesQueryScan; iter.Next() {
			scanned++
			key := string(iter.Key()[len(VotingTrackerKey):])
			_, fields, ok := decodeV2TrackerKey(key, 6)
			if !ok || fields[0] != approverAddress || fields[1] != approvalLevel || fields[2] != approvalId || fields[3] != proposalId || fields[4] != transferDigest {
				continue
			}
			voterAddress := fields[5]
			var vote types.VoteProof
			k.cdc.MustUnmarshal(iter.Value(), &vote)
			if vote.ProposalId == proposalId && vote.Voter == voterAddress {
				if vote.TransferDigest == "" {
					vote.TransferDigest = transferDigest
				}
				matchingVotes = append(matchingVotes, &vote)
			}
		}
		return matchingVotes
	}

	v2ProposalPrefix := constructV2TrackerKey(
		collectionId,
		approverAddress,
		approvalLevel,
		approvalId,
		proposalId,
	)

	var matchingVotes []*types.VoteProof
	v2Voters := map[string]bool{}
	scanned := 0

	v2Iter := storetypes.KVStorePrefixIterator(store, votingTrackerStoreKey(v2ProposalPrefix))
	defer func() {
		if err := v2Iter.Close(); err != nil {
			k.Logger().Error("failed to close v2 voting tracker iterator", "error", err)
		}
	}()
	for ; v2Iter.Valid() && scanned < MaxVotesQueryScan; v2Iter.Next() {
		scanned++
		key := string(v2Iter.Key()[len(VotingTrackerKey):])
		if _, fields, ok := decodeV2TrackerKey(key, 5); ok {
			if fields[0] != approverAddress || fields[1] != approvalLevel || fields[2] != approvalId || fields[3] != proposalId {
				continue
			}
			voterAddress := fields[4]
			var vote types.VoteProof
			k.cdc.MustUnmarshal(v2Iter.Value(), &vote)
			if vote.ProposalId == proposalId && vote.Voter == voterAddress {
				matchingVotes = append(matchingVotes, &vote)
				v2Voters[voterAddress] = true
			}
			continue
		}
		if _, fields, ok := decodeV2TrackerKey(key, 6); ok {
			if fields[0] != approverAddress || fields[1] != approvalLevel || fields[2] != approvalId || fields[3] != proposalId {
				continue
			}
			digest := fields[4]
			voterAddress := fields[5]
			var vote types.VoteProof
			k.cdc.MustUnmarshal(v2Iter.Value(), &vote)
			if vote.ProposalId == proposalId && vote.Voter == voterAddress {
				if vote.TransferDigest == "" {
					vote.TransferDigest = digest
				}
				matchingVotes = append(matchingVotes, &vote)
			}
		}
	}

	// Legacy entries remain readable until a voter next writes this proposal.
	legacyProposalPrefix := strings.Join([]string{
		collectionId.String(),
		approverAddress,
		approvalLevel,
		approvalId,
		proposalId,
	}, BalanceKeyDelimiter) + BalanceKeyDelimiter

	legacyIter := storetypes.KVStorePrefixIterator(store, votingTrackerStoreKey(legacyProposalPrefix))
	defer func() {
		if err := legacyIter.Close(); err != nil {
			k.Logger().Error("failed to close legacy voting tracker iterator", "error", err)
		}
	}()
	for ; legacyIter.Valid() && scanned < MaxVotesQueryScan; legacyIter.Next() {
		scanned++
		key := string(legacyIter.Key()[len(VotingTrackerKey):])
		voterAddress := strings.TrimPrefix(key, legacyProposalPrefix)
		if v2Voters[voterAddress] {
			continue
		}
		var vote types.VoteProof
		k.cdc.MustUnmarshal(legacyIter.Value(), &vote)
		if vote.ProposalId == proposalId && vote.Voter == voterAddress {
			matchingVotes = append(matchingVotes, &vote)
		}
	}

	return matchingVotes
}

// DeleteVoteFromStore deletes a vote from the store.
func (k Keeper) DeleteVoteFromStore(ctx sdk.Context, key string) error {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(votingTrackerStoreKey(key))
	if legacyKey, ok := legacyVotingTrackerKey(key); ok {
		store.Delete(votingTrackerStoreKey(legacyKey))
	}
	return nil
}

/****************************************VOTING CHALLENGE TRACKERS****************************************/

// SetVotingChallengeTrackerInStore sets the voting challenge tracker (quorum state) in the store.
func (k Keeper) SetVotingChallengeTrackerInStore(ctx sdk.Context, key string, tracker *types.VotingChallengeTracker) error {
	marshaled, err := k.cdc.Marshal(tracker)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.VotingChallengeTracker failed")
	}

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(votingChallengeTrackerStoreKey(key), marshaled)
	return nil
}

// GetVotingChallengeTrackerFromStore retrieves the voting challenge tracker from the store.
func (k Keeper) GetVotingChallengeTrackerFromStore(ctx sdk.Context, key string) (*types.VotingChallengeTracker, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled := store.Get(votingChallengeTrackerStoreKey(key))
	if len(marshaled) == 0 {
		if legacyKey, ok := legacyVotingChallengeTrackerKey(key); ok {
			marshaled = store.Get(votingChallengeTrackerStoreKey(legacyKey))
		}
	}

	if len(marshaled) == 0 {
		return nil, false
	}

	var tracker types.VotingChallengeTracker
	k.cdc.MustUnmarshal(marshaled, &tracker)
	return &tracker, true
}

// DeleteVotingChallengeTrackerFromStore deletes the voting challenge tracker from the store.
func (k Keeper) DeleteVotingChallengeTrackerFromStore(ctx sdk.Context, key string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(votingChallengeTrackerStoreKey(key))
	if legacyKey, ok := legacyVotingChallengeTrackerKey(key); ok {
		store.Delete(votingChallengeTrackerStoreKey(legacyKey))
	}
}

// GetAllVotingChallengeTrackersFromStore iterates all voting challenge trackers for genesis export.
func (k Keeper) GetAllVotingChallengeTrackersFromStore(ctx sdk.Context) ([]*types.VotingChallengeTracker, []string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, VotingChallengeTrackerKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close voting challenge tracker iterator", "error", err)
		}
	}()

	var trackers []*types.VotingChallengeTracker
	var keys []string
	for ; iterator.Valid(); iterator.Next() {
		var tracker types.VotingChallengeTracker
		k.cdc.MustUnmarshal(iterator.Value(), &tracker)
		trackers = append(trackers, &tracker)
		keys = append(keys, string(iterator.Key()[len(VotingChallengeTrackerKey):]))
	}
	return trackers, keys
}

// DeleteAllVotesForProposal deletes all votes for a given unbound proposal (used for reset after execution).
func (k Keeper) DeleteAllVotesForProposal(ctx sdk.Context, collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string, voters []*types.Voter) error {
	return k.DeleteAllVotesForProposalWithDigest(ctx, collectionId, approverAddress, approvalLevel, approvalId, proposalId, "", voters)
}

// DeleteAllVotesForProposalWithDigest deletes all votes and the challenge tracker for a given proposal
// scoped to transferDigest (or unbound when transferDigest == "").
// When transferDigest is non-empty, only that digest's 6-field vote keys and 5-field tracker key are deleted,
// preserving concurrent pending votes and delay timers for other transfer digests under the same proposalId.
func (k Keeper) DeleteAllVotesForProposalWithDigest(ctx sdk.Context, collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string, transferDigest string, voters []*types.Voter) error {
	for _, voter := range voters {
		if voter == nil {
			continue
		}
		var voteKey string
		if transferDigest != "" {
			voteKey = ConstructVotingTrackerKeyWithDigest(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, voter.Address)
		} else {
			voteKey = ConstructVotingTrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId, voter.Address)
		}
		if err := k.DeleteVoteFromStore(ctx, voteKey); err != nil {
			return err
		}
	}
	// Also clear the challenge tracker
	var trackerKey string
	if transferDigest != "" {
		trackerKey = ConstructVotingChallengeTrackerKeyWithDigest(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest)
	} else {
		trackerKey = ConstructVotingChallengeTrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId)
	}
	k.DeleteVotingChallengeTrackerFromStore(ctx, trackerKey)
	return nil
}

/****************************************RESERVED PROTOCOL ADDRESSES****************************************/

// SetReservedProtocolAddressInStore sets a reserved protocol address in the store.
func (k Keeper) SetReservedProtocolAddressInStore(ctx sdk.Context, address string, isReservedProtocol bool) error {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})

	if isReservedProtocol {
		store.Set(reservedProtocolAddressStoreKey(address), []byte{1})
	} else {
		store.Delete(reservedProtocolAddressStoreKey(address))
	}
	return nil
}

// IsAddressReservedProtocolInStore checks if an address is a reserved protocol address.
func (k Keeper) IsAddressReservedProtocolInStore(ctx sdk.Context, address string) bool {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	value := store.Get(reservedProtocolAddressStoreKey(address))
	return len(value) > 0 && value[0] == 1
}

/****************************************POOL ADDRESS CACHE****************************************/

// SetPoolAddressInCache stores a mapping of pool address to pool ID in the cache
func (k Keeper) SetPoolAddressInCache(ctx sdk.Context, address string, poolId uint64) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	// Use big endian encoding for consistency with Cosmos SDK
	key := make([]byte, 8)
	binary.BigEndian.PutUint64(key, poolId)
	store.Set(poolAddressCacheStoreKey(address), key)
}

// GetPoolIdFromAddressCache retrieves the pool ID for a given address from the cache
func (k Keeper) GetPoolIdFromAddressCache(ctx sdk.Context, address string) (uint64, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	value := store.Get(poolAddressCacheStoreKey(address))
	if len(value) == 0 || len(value) != 8 {
		return 0, false
	}
	// Decode big endian
	return binary.BigEndian.Uint64(value), true
}

// RemovePoolAddressFromCache removes a pool address from the cache
func (k Keeper) RemovePoolAddressFromCache(ctx sdk.Context, address string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Delete(poolAddressCacheStoreKey(address))
}

// GetAllReservedProtocolAddressesFromStore gets all reserved protocol addresses from the store.
func (k Keeper) GetAllReservedProtocolAddressesFromStore(ctx sdk.Context) []string {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, ReservedProtocolAddressKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close reserved protocol address iterator", "error", err)
		}
	}()

	var addresses []string
	for ; iterator.Valid(); iterator.Next() {
		address := string(iterator.Key()[len(ReservedProtocolAddressKey):])
		addresses = append(addresses, address)
	}
	return addresses
}

/****************************************COLLECTION STATS****************************************/

// SetCollectionStatsInStore stores collection stats by collection ID.
func (k Keeper) SetCollectionStatsInStore(ctx sdk.Context, collectionId sdkmath.Uint, stats *types.CollectionStats) error {
	if collectionId.IsNil() || !collectionId.BigInt().IsUint64() {
		return sdkerrors.Wrap(types.ErrInvalidCollectionID, "collection ID must be a valid uint64")
	}
	marshaled, err := k.cdc.Marshal(stats)
	if err != nil {
		return sdkerrors.Wrap(err, "Marshal types.CollectionStats failed")
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(collectionStatsStoreKey(collectionId), marshaled)
	return nil
}

// GetCollectionStatsFromStore returns collection stats by collection ID.
// When not found, returns default zero stats and false.
func (k Keeper) GetCollectionStatsFromStore(ctx sdk.Context, collectionId sdkmath.Uint) (*types.CollectionStats, bool) {
	if collectionId.IsNil() || !collectionId.BigInt().IsUint64() {
		return &types.CollectionStats{
			HolderCount: sdkmath.ZeroUint(),
			Balances:    []*types.Balance{},
		}, false
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	marshaled := store.Get(collectionStatsStoreKey(collectionId))

	if len(marshaled) == 0 {
		return &types.CollectionStats{
			HolderCount: sdkmath.ZeroUint(),
			Balances:    []*types.Balance{},
		}, false
	}

	var stats types.CollectionStats
	k.cdc.MustUnmarshal(marshaled, &stats)
	return &stats, true
}

// GetAllCollectionStatsFromStore returns all collection stats and their collection IDs.
func (k Keeper) GetAllCollectionStatsFromStore(ctx sdk.Context) (stats []*types.CollectionStats, ids []sdkmath.Uint) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	iterator := storetypes.KVStorePrefixIterator(store, CollectionStatsKey)
	defer func() {
		if err := iterator.Close(); err != nil {
			k.Logger().Error("failed to close collection stats iterator", "error", err)
		}
	}()

	for ; iterator.Valid(); iterator.Next() {
		var stat types.CollectionStats
		k.cdc.MustUnmarshal(iterator.Value(), &stat)
		stats = append(stats, &stat)
		keyBytes := iterator.Key()[len(CollectionStatsKey):]
		collectionId := binary.BigEndian.Uint64(keyBytes)
		ids = append(ids, sdkmath.NewUint(collectionId))
	}
	return stats, ids
}

func (k Keeper) HasCollectionsManagedBy(ctx sdk.Context, address string) (bool, error) {
	store := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	iterator := storetypes.KVStorePrefixIterator(store, CollectionKey)
	defer iterator.Close()
	for ; iterator.Valid(); iterator.Next() {
		var collection types.TokenCollection
		if err := k.cdc.Unmarshal(iterator.Value(), &collection); err != nil {
			return false, err
		}
		if collection.Manager == address {
			return true, nil
		}
	}
	return false, nil
}
