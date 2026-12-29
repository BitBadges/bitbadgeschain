package types

import (
	"fmt"
	"strings"

	types "cosmossdk.io/math"
	host "github.com/lfdt-ibc/ibc-go/v11/modules/core/24-host"
	// this line is used by starport scaffolding # genesis/types/import
)

// DefaultIndex is the default capability global index
const DefaultIndex uint64 = 1

// DefaultGenesis returns the default Capability genesis state
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		PortId: PortID,
		// this line is used by starport scaffolding # genesis/types/default
		Params:                 DefaultParams(),
		NextCollectionId:       types.NewUint(1),
		NextDynamicStoreId:     types.NewUint(1),
		NextAddressListCounter: types.NewUint(0),
	}
}

// Validate performs basic genesis state validation returning an error upon any
// failure.

func (gs GenesisState) Validate() error {
	if err := host.PortIdentifierValidator(gs.PortId); err != nil {
		return err
	}

	// Parallel arrays are indexed together in InitGenesis
	parallel := []struct {
		name string
		a, b int
	}{
		{"balances / balanceStoreKeys", len(gs.Balances), len(gs.BalanceStoreKeys)},
		{"challengeTrackers / challengeTrackerStoreKeys", len(gs.ChallengeTrackers), len(gs.ChallengeTrackerStoreKeys)},
		{"approvalTrackers / approvalTrackerStoreKeys", len(gs.ApprovalTrackers), len(gs.ApprovalTrackerStoreKeys)},
		{"approvalTrackerVersions / approvalTrackerVersionsStoreKeys", len(gs.ApprovalTrackerVersions), len(gs.ApprovalTrackerVersionsStoreKeys)},
		{"ethSignatureTrackers / ethSignatureTrackerStoreKeys", len(gs.EthSignatureTrackers), len(gs.EthSignatureTrackerStoreKeys)},
		{"votingTrackers / votingTrackerStoreKeys", len(gs.VotingTrackers), len(gs.VotingTrackerStoreKeys)},
		{"collectionStats / collectionStatsIds", len(gs.CollectionStats), len(gs.CollectionStatsIds)},
		{"votingChallengeTrackers / votingChallengeTrackerStoreKeys", len(gs.VotingChallengeTrackers), len(gs.VotingChallengeTrackerStoreKeys)},
	}
	for _, p := range parallel {
		if p.a != p.b {
			return fmt.Errorf("genesis %s length mismatch: %d vs %d", p.name, p.a, p.b)
		}
	}

	maxCollectionId := types.ZeroUint()
	seenCollections := map[string]bool{}
	for i, collection := range gs.Collections {
		if collection == nil {
			return fmt.Errorf("genesis collection at index %d is nil", i)
		}
		if collection.CollectionId.IsNil() || collection.CollectionId.IsZero() {
			return fmt.Errorf("genesis collection at index %d has an invalid id", i)
		}
		for _, address := range []string{collection.Manager, collection.CreatedBy, collection.MintEscrowAddress} {
			if address != "" {
				if err := ValidateAddress(address, false); err != nil {
					return err
				}
			}
		}
		for _, path := range collection.CosmosCoinWrapperPaths {
			if path == nil {
				return fmt.Errorf("nil wrapper path")
			}
			if err := ValidateAddress(path.Address, false); err != nil {
				return err
			}
		}
		if inv := collection.Invariants; inv != nil {
			if err := ValidateMaxSupplyWithBacking(inv.MaxSupplyPerId, inv.CosmosCoinBackedPath != nil); err != nil {
				return err
			}
			if inv.CosmosCoinBackedPath != nil {
				if err := ValidateAddress(inv.CosmosCoinBackedPath.Address, false); err != nil {
					return err
				}
			}
		}
		id := collection.CollectionId.String()
		if seenCollections[id] {
			return fmt.Errorf("duplicate genesis collection id %s", id)
		}
		seenCollections[id] = true
		if collection.CollectionId.GT(maxCollectionId) {
			maxCollectionId = collection.CollectionId
		}
	}
	if len(gs.Collections) > 0 && (gs.NextCollectionId.IsNil() || !gs.NextCollectionId.GT(maxCollectionId)) {
		return fmt.Errorf("nextCollectionId must be greater than the largest collection id %s", maxCollectionId.String())
	}

	maxStoreId := types.ZeroUint()
	seenStores := map[string]bool{}
	for i, store := range gs.DynamicStores {
		if store == nil {
			return fmt.Errorf("genesis dynamic store at index %d is nil", i)
		}
		if store.StoreId.IsNil() || store.StoreId.IsZero() {
			return fmt.Errorf("genesis dynamic store at index %d has an invalid id", i)
		}
		if store.CreatedBy != "" {
			if err := ValidateAddress(store.CreatedBy, false); err != nil {
				return err
			}
		}
		id := store.StoreId.String()
		if seenStores[id] {
			return fmt.Errorf("duplicate genesis dynamic store id %s", id)
		}
		seenStores[id] = true
		if store.StoreId.GT(maxStoreId) {
			maxStoreId = store.StoreId
		}
	}
	if len(gs.DynamicStores) > 0 && (gs.NextDynamicStoreId.IsNil() || !gs.NextDynamicStoreId.GT(maxStoreId)) {
		return fmt.Errorf("nextDynamicStoreId must be greater than the largest dynamic store id %s", maxStoreId.String())
	}

	seenLists := map[string]bool{}
	for i, list := range gs.AddressLists {
		if list == nil {
			return fmt.Errorf("genesis address list at index %d is nil", i)
		}
		if seenLists[list.ListId] {
			return fmt.Errorf("duplicate genesis address list id %s", list.ListId)
		}
		if err := ValidateAddressList(list); err != nil {
			return err
		}
		seenLists[list.ListId] = true
	}

	seenBalanceKeys := map[string]bool{}
	for _, key := range gs.BalanceStoreKeys {
		parts := strings.SplitN(key, "-", 2)
		if len(parts) != 2 || !seenCollections[parts[0]] {
			return fmt.Errorf("invalid balance store key %s", key)
		}
		if parts[1] != TotalAddress {
			if err := ValidateAddress(parts[1], true); err != nil {
				return err
			}
		}
		if seenBalanceKeys[key] {
			return fmt.Errorf("duplicate genesis balance store key %s", key)
		}
		seenBalanceKeys[key] = true
	}

	seenAllowances := map[string]bool{}
	for i, allowance := range gs.CoinPullAllowances {
		if allowance == nil {
			return fmt.Errorf("genesis coinPullAllowance at index %d is nil", i)
		}
		if err := ValidateAddress(allowance.Subscriber, false); err != nil {
			return fmt.Errorf("genesis coinPullAllowance at index %d has invalid subscriber: %w", i, err)
		}
		if allowance.Beneficiary != "" {
			if err := ValidateAddress(allowance.Beneficiary, false); err != nil {
				return fmt.Errorf("genesis coinPullAllowance at index %d has invalid beneficiary: %w", i, err)
			}
		}
		if err := ValidateUintId(allowance.CollectionId, false); err != nil {
			return fmt.Errorf("genesis coinPullAllowance at index %d has invalid collectionId: %w", i, err)
		}
		if err := validateAllowanceId(allowance.AllowanceId); err != nil {
			return fmt.Errorf("genesis coinPullAllowance at index %d has invalid allowanceId: %w", i, err)
		}
		key := allowance.Subscriber + "/" + allowance.CollectionId.String() + "/" + allowance.AllowanceId
		if seenAllowances[key] {
			return fmt.Errorf("duplicate genesis coinPullAllowance %s", key)
		}
		seenAllowances[key] = true
	}
	// this line is used by starport scaffolding # genesis/types/validate

	return gs.Params.Validate()
}
