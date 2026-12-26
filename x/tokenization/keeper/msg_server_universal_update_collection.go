package keeper

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"

	errorsmod "cosmossdk.io/errors"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
)

const (
	// DerivationKeyLength represents the length of the derivation key for account generation
	DerivationKeyLength = 8
	// MaxUint64Value represents the maximum value for uint64
	MaxUint64Value = math.MaxUint64
)

// createMintForbiddenPermission creates a collection approval permission that forbids
// updates to approvals with fromList matching Mint when cosmosCoinBackedPath is set.
// This should be prepended to CanUpdateCollectionApprovals for first-match behavior.
func createMintForbiddenPermission() *types.CollectionApprovalPermission {
	fullRanges := []*types.UintRange{
		{
			Start: sdkmath.NewUint(1),
			End:   sdkmath.NewUint(MaxUint64Value),
		},
	}

	return &types.CollectionApprovalPermission{
		FromListId:                types.MintAddress,
		ToListId:                  "All",
		InitiatedByListId:         "All",
		ApprovalId:                "All",
		TransferTimes:             fullRanges,
		TokenIds:                  fullRanges,
		OwnershipTimes:            fullRanges,
		PermanentlyPermittedTimes: []*types.UintRange{},
		PermanentlyForbiddenTimes: fullRanges,
	}
}

// ensureMintForbiddenPermission ensures that the Mint forbidden permission is prepended
// to CanUpdateCollectionApprovals when cosmosCoinBackedPath is set.
func ensureMintForbiddenPermission(permissions *types.CollectionPermissions, hasCosmosCoinBackedPath bool) {
	if !hasCosmosCoinBackedPath {
		return
	}

	mintForbiddenPerm := createMintForbiddenPermission()

	// Check if the exact forbidden permission already exists (list ids and all time/id ranges)
	sameRanges := func(a, b []*types.UintRange) bool {
		return compareUintRanges(types.SortUintRangesAndMergeAdjacentAndIntersecting(types.DeepCopyRanges(a)), types.SortUintRangesAndMergeAdjacentAndIntersecting(types.DeepCopyRanges(b)))
	}
	alreadyExists := false
	for _, perm := range permissions.CanUpdateCollectionApprovals {
		if perm.FromListId == mintForbiddenPerm.FromListId &&
			perm.ToListId == mintForbiddenPerm.ToListId &&
			perm.InitiatedByListId == mintForbiddenPerm.InitiatedByListId &&
			perm.ApprovalId == mintForbiddenPerm.ApprovalId &&
			sameRanges(perm.TransferTimes, mintForbiddenPerm.TransferTimes) &&
			sameRanges(perm.TokenIds, mintForbiddenPerm.TokenIds) &&
			sameRanges(perm.OwnershipTimes, mintForbiddenPerm.OwnershipTimes) &&
			len(perm.PermanentlyPermittedTimes) == 0 &&
			sameRanges(perm.PermanentlyForbiddenTimes, mintForbiddenPerm.PermanentlyForbiddenTimes) {
			alreadyExists = true
			break
		}
	}

	// If it doesn't exist, prepend it
	if !alreadyExists {
		permissions.CanUpdateCollectionApprovals = append([]*types.CollectionApprovalPermission{mintForbiddenPerm}, permissions.CanUpdateCollectionApprovals...)
	}
}

// generatePathAddress generates an address from a path string using the given prefix
// The generated address is a module address and should not conflict with user addresses
// as module addresses use a different derivation method than user addresses.
// Security: Module addresses are derived using NewModuleCredential which uses the module name,
// a unique prefix, and the path bytes. This makes collisions with user addresses extremely unlikely.
// All generated path addresses are automatically marked as reserved protocol addresses to prevent conflicts.
//
// Cross-collection shared-address note:
// For backed paths (prefix=BackedPathGenerationPrefix, pathString=SideA.Denom), this
// derivation is NOT scoped by collection ID. Two collections declaring the same SideA.Denom
// produce the same bech32. That is intentionally tolerated today because the escrow drain
// path (see HandleSpecialAddressBacking in transfer_wrap.go) is gated by the from=Mint
// invariant in ValidateTransferWithInvariants, which prevents an attacker from minting
// tokens in a second collection that targets the same denom. Wrapper paths have the same
// shape but are safe for a different reason -- they operate on WrappedDenomPrefix+collectionId
// denoms, not raw bank coins. If the Mint-block invariant is ever relaxed, this derivation
// should be changed to mix the collection ID into fullPathBytes (or the reservation store
// extended to bind {address -> collectionId}) before that lands, or cross-collection drain
// becomes live for the backed path.
func generatePathAddress(pathString string, prefix []byte) (sdk.AccAddress, error) {
	// Validate path string is not empty
	if pathString == "" {
		return nil, errorsmod.Wrap(ErrPathStringEmpty, "")
	}

	// Validate path string length to prevent DoS attacks
	// Reasonable limit: 1024 bytes (most denoms are much shorter)
	if len(pathString) > 1024 {
		return nil, errorsmod.Wrapf(ErrPathStringExceedsMaxLength, "max: 1024 bytes")
	}

	fullPathBytes := []byte(pathString)
	ac, err := authtypes.NewModuleCredential(types.ModuleName, prefix, fullPathBytes)
	if err != nil {
		return nil, errorsmod.Wrap(err, "failed to generate module credential")
	}
	generatedAddr := sdk.AccAddress(ac.Address())

	// Security check: Verify that the generated address is actually a module address
	// This ensures the address derivation worked correctly and prevents potential issues
	// Module addresses should always start with the module name prefix in their derivation
	if generatedAddr.Empty() {
		return nil, errorsmod.Wrap(ErrGeneratedPathAddressEmpty, "")
	}

	// Additional validation: Ensure the address can be converted to string (valid Bech32)
	// This provides an extra layer of validation
	addrString := generatedAddr.String()
	if addrString == "" {
		return nil, errorsmod.Wrap(ErrGeneratedPathAddressConversionFailed, "")
	}

	return generatedAddr, nil
}

// setReservedProtocolAddressForPath sets a path address as a reserved protocol address
func (k msgServer) setReservedProtocolAddressForPath(ctx sdk.Context, address string, pathType string) error {
	err := k.SetReservedProtocolAddressInStore(ctx, address, true)
	if err != nil {
		return errorsmod.Wrapf(err, "failed to set %s path address as reserved protocol", pathType)
	}
	return nil
}

// validateAddressListIdsForMint checks FromListId in collection approvals only
// to ensure Mint address is not included with other addresses.
// Mint alone (in whitelist) is fine, but Mint with other addresses is not allowed.
// When Mint is used standalone, it must have overridesFromOutgoingApprovals = true
// because the Mint address is uncontrollable, so you must override its outgoing approvals via the collection level.
func (k msgServer) validateAddressListIdsForMint(ctx sdk.Context, collection *types.TokenCollection) error {
	// Validate only FromListId in collection approvals
	for _, approval := range collection.CollectionApprovals {
		hasMint, err := k.CheckAddresses(ctx, approval.FromListId, types.MintAddress)
		if err != nil {
			return err
		}
		if hasMint {
			// Ensure whitelist true and addresses is only Mint
			addressList, err := k.GetAddressListById(ctx, approval.FromListId)
			if err != nil {
				return err
			}
			if !addressList.Whitelist || len(addressList.Addresses) != 1 || addressList.Addresses[0] != types.MintAddress {
				return errorsmod.Wrapf(ErrMintAddressInAddressList, "address list: %s, approval: %s", approval.FromListId, approval.ApprovalId)
			}
			// If Mint is used standalone, it must have overridesFromOutgoingApprovals = true
			// because the Mint address is uncontrollable, so you must override its outgoing approvals via the collection level
			if approval.ApprovalCriteria == nil || !approval.ApprovalCriteria.OverridesFromOutgoingApprovals {
				return errorsmod.Wrapf(types.ErrInvalidRequest, "Mint address is uncontrollable, so when used standalone in fromList (address list: %s, approval: %s), you must set overridesFromOutgoingApprovals = true to override its outgoing approvals via the collection level", approval.FromListId, approval.ApprovalId)
			}
		}
	}

	return nil
}

// setAutoApproveFlagsForPathAddress sets auto-approve flags for a path address
// Path addresses are module addresses that need auto-approve flags set for proper operation.
// System path addresses must never inherit DefaultBalances approvals or permissions.
func (k msgServer) setAutoApproveFlagsForPathAddress(ctx sdk.Context, collection *types.TokenCollection, pathAddress string, pathType string) error {
	if err := k.initCleanSystemBalanceStore(ctx, collection, pathAddress); err != nil {
		return errorsmod.Wrapf(err, "failed to set auto-approve flags for %s path address", pathType)
	}
	return nil
}

// cloneCollectionInvariants returns a deep copy of CollectionInvariants so
// temporary validation structs do not alias or mutate collection.Invariants.
func cloneCollectionInvariants(in *types.CollectionInvariants) *types.CollectionInvariants {
	if in == nil {
		return nil
	}
	invCopy := *in
	if in.CosmosCoinBackedPath != nil {
		pathCopy := *in.CosmosCoinBackedPath
		if in.CosmosCoinBackedPath.Conversion != nil {
			convCopy := *in.CosmosCoinBackedPath.Conversion
			if in.CosmosCoinBackedPath.Conversion.SideA != nil {
				sideACopy := *in.CosmosCoinBackedPath.Conversion.SideA
				convCopy.SideA = &sideACopy
			}
			if len(in.CosmosCoinBackedPath.Conversion.SideB) > 0 {
				convCopy.SideB = types.DeepCopyBalances(in.CosmosCoinBackedPath.Conversion.SideB)
			}
			pathCopy.Conversion = &convCopy
		}
		invCopy.CosmosCoinBackedPath = &pathCopy
	}
	if len(in.EvmQueryChallenges) > 0 {
		invCopy.EvmQueryChallenges = make([]*types.EVMQueryChallenge, len(in.EvmQueryChallenges))
		for i, ch := range in.EvmQueryChallenges {
			if ch != nil {
				chCopy := *ch
				invCopy.EvmQueryChallenges[i] = &chCopy
			}
		}
	}
	return &invCopy
}

// Legacy function that is all-inclusive (creates and updates)
func (k msgServer) UniversalUpdateCollection(goCtx context.Context, msg *types.MsgUniversalUpdateCollection) (*types.MsgUniversalUpdateCollectionResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	err := msg.CheckAndCleanMsg(ctx, true)
	if err != nil {
		return nil, err
	}

	collection := &types.TokenCollection{}
	if msg.CollectionId.Equal(sdkmath.NewUint(NewCollectionId)) {
		// Creation case
		nextCollectionId := k.GetNextCollectionId(ctx)
		if err := k.IncrementNextCollectionId(ctx); err != nil {
			return nil, err
		}

		// From cosmos SDK x/group module
		// Generate account address of collection
		derivationKey := make([]byte, DerivationKeyLength)
		binary.BigEndian.PutUint64(derivationKey, nextCollectionId.Uint64())
		ac, err := authtypes.NewModuleCredential(types.ModuleName, AccountGenerationPrefix, derivationKey)
		if err != nil {
			return nil, err
		}
		accountAddr := sdk.AccAddress(ac.Address())

		var createdBlock uint64
		if ctx.BlockHeight() > 0 {
			createdBlock = uint64(ctx.BlockHeight())
		}
		var createdTimestamp uint64
		if ts := ctx.BlockTime().UnixMilli(); ts > 0 {
			createdTimestamp = uint64(ts)
		}

		collection = &types.TokenCollection{
			CollectionId:          nextCollectionId,
			CollectionPermissions: &types.CollectionPermissions{},
			DefaultBalances:       msg.DefaultBalances,
			CreatedBy:             msg.Creator,
			// Default manager is the creator if not updating manager
			Manager:           msg.Creator,
			MintEscrowAddress: accountAddr.String(),
			CreatedBlock:      createdBlock,
			CreatedTimestamp:  createdTimestamp,
		}

		// Require explicit LeafSignerAlgorithm on any Merkle challenges in new DefaultBalances approvals.
		if msg.DefaultBalances != nil {
			if err := validateExplicitMerkleLeafSignerAlgorithmsOnDiff(
				nil,
				types.CastIncomingTransfersToCollectionTransfers(msg.DefaultBalances.IncomingApprovals, ""),
			); err != nil {
				return nil, err
			}
			if err := validateExplicitMerkleLeafSignerAlgorithmsOnDiff(
				nil,
				types.CastOutgoingTransfersToCollectionTransfers(msg.DefaultBalances.OutgoingApprovals, ""),
			); err != nil {
				return nil, err
			}
		}

		// Convert InvariantsAddObject to CollectionInvariants if present
		if msg.Invariants != nil {
			collection.Invariants = &types.CollectionInvariants{
				NoCustomOwnershipTimes:      msg.Invariants.NoCustomOwnershipTimes,
				MaxSupplyPerId:              msg.Invariants.MaxSupplyPerId,
				NoForcefulPostMintTransfers: msg.Invariants.NoForcefulPostMintTransfers,
				DisablePoolCreation:         msg.Invariants.DisablePoolCreation,
				EvmQueryChallenges:          msg.Invariants.EvmQueryChallenges,
			}

			// Handle cosmos coin backed path - generate address
			if msg.Invariants.CosmosCoinBackedPath != nil {
				pathAddObject := msg.Invariants.CosmosCoinBackedPath
				if pathAddObject.Conversion == nil || pathAddObject.Conversion.SideA == nil {
					return nil, errorsmod.Wrap(ErrCosmosCoinBackedPathConversionNil, "")
				}

				backedAccountAddr, err := generatePathAddress(pathAddObject.Conversion.SideA.Denom, BackedPathGenerationPrefix)
				if err != nil {
					return nil, err
				}

				backedPath := &types.CosmosCoinBackedPath{
					Address:    backedAccountAddr.String(),
					Conversion: pathAddObject.Conversion,
				}

				// Auto-set the cosmoscoinbacked path address as a reserved protocol address
				if err := k.setReservedProtocolAddressForPath(ctx, backedAccountAddr.String(), "cosmoscoinbacked"); err != nil {
					return nil, err
				}

				collection.Invariants.CosmosCoinBackedPath = backedPath
			}
		}
	} else {
		// Update case
		found := false
		collection, found = k.GetCollectionFromStore(ctx, msg.CollectionId)
		if !found {
			return nil, errorsmod.Wrapf(ErrCollectionNotExists, "collection ID %s not found", msg.CollectionId.String())
		}
	}

	// Check must be manager
	err = k.UniversalValidate(ctx, collection, UniversalValidationParams{
		Creator:       msg.Creator,
		MustBeManager: true,
	})
	if err != nil {
		return nil, err
	}

	// Other cases:
	// previouslyArchived && not stillArchived - we have just unarchived the collection
	// not previouslyArchived && stillArchived - we have just archived the collection (all TXs moving forward will fail, but we allow this one)
	// not previouslyArchived && not stillArchived - unarchived before and now so we allow
	previouslyArchived := types.GetIsArchived(ctx, collection)
	if msg.UpdateIsArchived {
		if err := k.ValidateIsArchivedUpdate(ctx, collection.IsArchived, msg.IsArchived, collection.CollectionPermissions.CanArchiveCollection); err != nil {
			return nil, err
		}
		collection.IsArchived = msg.IsArchived
	}
	stillArchived := types.GetIsArchived(ctx, collection)
	if previouslyArchived && stillArchived {
		return nil, errorsmod.Wrapf(ErrCollectionIsArchived, "collection ID %s is currently archived (read-only)", msg.CollectionId.String())
	}

	// Invariants are set once at creation and cannot be modified afterward.
	if !msg.CollectionId.Equal(sdkmath.NewUint(NewCollectionId)) && msg.Invariants != nil {
		return nil, errorsmod.Wrap(ErrInvariantsImmutable, "invariants cannot be modified after collection creation")
	}

	// Capture existing approvals before any changes for change detection
	existingCollectionApprovals := make([]*types.CollectionApproval, len(collection.CollectionApprovals))
	copy(existingCollectionApprovals, collection.CollectionApprovals)

	if msg.UpdateCollectionApprovals {
		// Create a temporary collection with a deep-copied invariants struct for validation
		// so collection.Invariants is never aliased or mutated in place.
		tempCollection := *collection
		tempCollection.Invariants = cloneCollectionInvariants(collection.Invariants)
		if msg.Invariants != nil {
			if tempCollection.Invariants == nil {
				tempCollection.Invariants = &types.CollectionInvariants{}
			}
			tempCollection.Invariants.NoCustomOwnershipTimes = msg.Invariants.NoCustomOwnershipTimes
			tempCollection.Invariants.MaxSupplyPerId = msg.Invariants.MaxSupplyPerId
			tempCollection.Invariants.NoForcefulPostMintTransfers = msg.Invariants.NoForcefulPostMintTransfers
			tempCollection.Invariants.DisablePoolCreation = msg.Invariants.DisablePoolCreation
			tempCollection.Invariants.EvmQueryChallenges = msg.Invariants.EvmQueryChallenges
			// Note: CosmosCoinBackedPath requires address generation, so we skip it here
			// It will be validated separately in validateCollectionBeforeStore
		}

		if err := k.ValidateCollectionApprovalsUpdate(ctx, &tempCollection, collection.CollectionApprovals, msg.CollectionApprovals, collection.CollectionPermissions.CanUpdateCollectionApprovals); err != nil {
			return nil, err
		}

		// Enforce mustPrioritize=true for non-auto-scannable approvals
		for _, approval := range msg.CollectionApprovals {
			types.EnforceMustPrioritizeForNonAutoScannable(approval.ApprovalCriteria)
		}

		// Resolve mustOwnTokens collectionId 0 → actual collection ID (self-reference)
		for _, approval := range msg.CollectionApprovals {
			if approval.ApprovalCriteria != nil {
				for _, mot := range approval.ApprovalCriteria.MustOwnTokens {
					if mot != nil && mot.CollectionId.IsZero() {
						mot.CollectionId = collection.CollectionId
					}
				}
			}
		}

		// Create a map of existing approvals for quick lookup
		existingApprovals := make(map[string]*types.CollectionApproval)
		for _, approval := range collection.CollectionApprovals {
			existingApprovals[approval.ApprovalId] = approval
		}

		// Only increment versions for approvals that have changed
		// Use proper field-by-field comparison instead of string comparison to avoid
		// issues with protobuf serialization differences or semantic equivalence
		newApprovalsWithVersion := []*types.CollectionApproval{}
		for _, newApproval := range msg.CollectionApprovals {
			existingApproval, exists := existingApprovals[newApproval.ApprovalId]
			// Only increment version if approval is new or changed (excluding Version field)
			if !exists || !collectionApprovalEqual(existingApproval, newApproval) {
				newVersion, err := k.IncrementApprovalVersion(ctx, collection.CollectionId, "collection", "", newApproval.ApprovalId)
				if err != nil {
					return nil, err
				}
				newApproval.Version = newVersion
			} else {
				// Keep existing version if approval hasn't changed
				newApproval.Version = existingApproval.Version
			}
			newApprovalsWithVersion = append(newApprovalsWithVersion, newApproval)
		}
		collection.CollectionApprovals = newApprovalsWithVersion
	}

	if msg.UpdateCollectionMetadata {
		if err := k.ValidateCollectionMetadataUpdate(ctx, collection.CollectionMetadata, msg.CollectionMetadata, collection.CollectionPermissions.CanUpdateCollectionMetadata); err != nil {
			return nil, err
		}
		collection.CollectionMetadata = msg.CollectionMetadata
	}

	if msg.UpdateTokenMetadata {
		if err := k.ValidateTokenMetadataUpdate(ctx, collection.TokenMetadata, msg.TokenMetadata, collection.CollectionPermissions.CanUpdateTokenMetadata); err != nil {
			return nil, err
		}
		collection.TokenMetadata = msg.TokenMetadata
	}

	if msg.UpdateManager {
		if err := k.ValidateManagerUpdate(ctx, collection.Manager, msg.Manager, collection.CollectionPermissions.CanUpdateManager); err != nil {
			return nil, err
		}
		collection.Manager = msg.Manager
	}

	if msg.UpdateStandards {
		if err := k.ValidateStandardsUpdate(ctx, collection.Standards, msg.Standards, collection.CollectionPermissions.CanUpdateStandards); err != nil {
			return nil, err
		}
		collection.Standards = msg.Standards
	}

	if msg.UpdateCustomData {
		if err := k.ValidateCustomDataUpdate(ctx, collection.CustomData, msg.CustomData, collection.CollectionPermissions.CanUpdateCustomData); err != nil {
			return nil, err
		}
		collection.CustomData = msg.CustomData
	}

	if msg.UpdateValidTokenIds {
		collection, err = k.CreateTokens(ctx, collection, msg.ValidTokenIds)
		if err != nil {
			return nil, err
		}
	}

	if len(msg.MintEscrowCoinsToTransfer) > 0 {
		from, err := sdk.AccAddressFromBech32(msg.Creator)
		if err != nil {
			return nil, errorsmod.Wrapf(err, "invalid creator address: %s", msg.Creator)
		}
		to, err := sdk.AccAddressFromBech32(collection.MintEscrowAddress)
		if err != nil {
			return nil, errorsmod.Wrapf(err, "invalid mint escrow address: %s", collection.MintEscrowAddress)
		}

		for _, coin := range msg.MintEscrowCoinsToTransfer {
			err = k.bankKeeper.SendCoins(ctx, from, to, sdk.NewCoins(*coin))
			if err != nil {
				return nil, err
			}
		}
	}

	if len(msg.CosmosCoinWrapperPathsToAdd) > 0 {
		if err := k.ValidateCosmosCoinWrapperPathsAdd(ctx, collection.CollectionPermissions.CanAddMoreCosmosCoinWrapperPaths); err != nil {
			return nil, err
		}
		pathsToAdd := make([]*types.CosmosCoinWrapperPath, len(msg.CosmosCoinWrapperPathsToAdd))
		for i, path := range msg.CosmosCoinWrapperPathsToAdd {
			// Generate path address with validation
			accountAddr, err := generatePathAddress(path.Denom, WrapperPathGenerationPrefix)
			if err != nil {
				return nil, errorsmod.Wrapf(err, "failed to generate path address for denom: %s", path.Denom)
			}

			addrString := accountAddr.String()

			// Security: Ensure the generated address is marked as reserved protocol address
			// This prevents conflicts with user addresses and ensures proper access control
			if err := k.setReservedProtocolAddressForPath(ctx, addrString, "cosmoscoinwrapper"); err != nil {
				return nil, errorsmod.Wrapf(err, "failed to set reserved protocol address for path: %s", path.Denom)
			}

			// Verify the address was properly reserved (defense in depth)
			if !k.IsAddressReservedProtocolInStore(ctx, addrString) {
				return nil, errorsmod.Wrapf(ErrPathAddressNotReserved, "address: %s", addrString)
			}

			pathsToAdd[i] = &types.CosmosCoinWrapperPath{
				Address:                        addrString,
				Denom:                          path.Denom,
				Conversion:                     path.Conversion,
				Symbol:                         path.Symbol,
				DenomUnits:                     path.DenomUnits,
				AllowOverrideWithAnyValidToken: path.AllowOverrideWithAnyValidToken,
				Metadata:                       path.Metadata,
			}
		}

		collection.CosmosCoinWrapperPaths = append(collection.CosmosCoinWrapperPaths, pathsToAdd...)
	}

	if len(msg.AliasPathsToAdd) > 0 {
		if err := k.ValidateAliasPathsAdd(ctx, collection.CollectionPermissions.CanAddMoreAliasPaths); err != nil {
			return nil, err
		}
		pathsToAdd := make([]*types.AliasPath, len(msg.AliasPathsToAdd))
		for i, path := range msg.AliasPathsToAdd {
			pathsToAdd[i] = &types.AliasPath{
				Denom:      path.Denom,
				Conversion: path.Conversion,
				Symbol:     path.Symbol,
				DenomUnits: path.DenomUnits,
				Metadata:   path.Metadata,
			}
		}

		collection.AliasPaths = append(collection.AliasPaths, pathsToAdd...)
	}

	// Handle invariants - convert InvariantsAddObject to CollectionInvariants
	if msg.Invariants != nil {
		// Invariants are set once at creation and cannot be modified afterward
		if !msg.CollectionId.Equal(sdkmath.NewUint(NewCollectionId)) {
			return nil, errorsmod.Wrap(ErrInvariantsImmutable, "invariants cannot be modified after collection creation")
		}

		if collection.Invariants == nil {
			collection.Invariants = &types.CollectionInvariants{}
		}

		// Set invariant fields
		collection.Invariants.NoCustomOwnershipTimes = msg.Invariants.NoCustomOwnershipTimes
		collection.Invariants.MaxSupplyPerId = msg.Invariants.MaxSupplyPerId
		collection.Invariants.NoForcefulPostMintTransfers = msg.Invariants.NoForcefulPostMintTransfers
		collection.Invariants.DisablePoolCreation = msg.Invariants.DisablePoolCreation
		collection.Invariants.EvmQueryChallenges = msg.Invariants.EvmQueryChallenges

		// Handle cosmos coin backed path - generate address
		if msg.Invariants.CosmosCoinBackedPath != nil {
			pathAddObject := msg.Invariants.CosmosCoinBackedPath
			if pathAddObject.Conversion == nil || pathAddObject.Conversion.SideA == nil {
				return nil, errorsmod.Wrap(ErrCosmosCoinBackedPathConversionNil, "")
			}

			// Generate path address with validation
			accountAddr, err := generatePathAddress(pathAddObject.Conversion.SideA.Denom, BackedPathGenerationPrefix)
			if err != nil {
				return nil, errorsmod.Wrapf(err, "failed to generate path address for cosmos coin backed path denom: %s", pathAddObject.Conversion.SideA.Denom)
			}

			addrString := accountAddr.String()

			// Security: Ensure the generated address is marked as reserved protocol address
			// This prevents conflicts with user addresses and ensures proper access control
			if err := k.setReservedProtocolAddressForPath(ctx, addrString, "cosmoscoinbacked"); err != nil {
				return nil, errorsmod.Wrap(err, "failed to set reserved protocol address for cosmos coin backed path")
			}

			// Verify the address was properly reserved (defense in depth)
			if !k.IsAddressReservedProtocolInStore(ctx, addrString) {
				return nil, errorsmod.Wrapf(ErrPathAddressNotReserved, "cosmos coin backed path address: %s", addrString)
			}

			backedPath := &types.CosmosCoinBackedPath{
				Address:    addrString,
				Conversion: pathAddObject.Conversion,
			}

			// Set the backed path in invariants
			collection.Invariants.CosmosCoinBackedPath = backedPath
		}
	}

	// Ensure no duplicate denom paths for wrapper paths
	denomPaths := make(map[string]bool)
	for _, path := range collection.CosmosCoinWrapperPaths {
		if _, ok := denomPaths[path.Denom]; ok {
			return nil, errorsmod.Wrapf(ErrDuplicateIBCWrapperPathDenom, "denom: %s", path.Denom)
		}
		denomPaths[path.Denom] = true
	}

	// Ensure no duplicate denom paths for alias paths and no collisions with wrappers
	aliasDenoms := make(map[string]bool)
	for _, path := range collection.AliasPaths {
		if _, ok := aliasDenoms[path.Denom]; ok {
			return nil, errorsmod.Wrapf(ErrDuplicateAliasPathDenom, "denom: %s", path.Denom)
		}
		if _, wrapperConflict := denomPaths[path.Denom]; wrapperConflict {
			return nil, errorsmod.Wrapf(ErrAliasPathDenomConflictsWithWrapper, "denom: %s", path.Denom)
		}
		aliasDenoms[path.Denom] = true
	}

	// No need to check for duplicate ibc denom paths for backed paths since only one is allowed

	// Ensure no duplicate symbols (including base symbol and denom unit symbols)
	symbolPaths := make(map[string]bool)
	for _, path := range collection.CosmosCoinWrapperPaths {
		if err := validatePathSymbols(path.Symbol, path.DenomUnits, symbolPaths, "ibc wrapper"); err != nil {
			return nil, err
		}
	}

	// Also ensure alias path symbols / denom unit symbols are unique across all paths (wrappers + aliases)
	for _, path := range collection.AliasPaths {
		if err := validatePathSymbols(path.Symbol, path.DenomUnits, symbolPaths, "alias"); err != nil {
			return nil, err
		}
	}

	// Update permissions at the end after all changes are applied
	if msg.UpdateCollectionPermissions {
		err = k.ValidatePermissionsUpdate(ctx, collection.CollectionPermissions, msg.CollectionPermissions)
		if err != nil {
			return nil, err
		}
		collection.CollectionPermissions = msg.CollectionPermissions
	}

	// Auto-set collection permission to forbid Mint address approvals if cosmosCoinBackedPath is set
	hasCosmosCoinBackedPath := collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil
	if hasCosmosCoinBackedPath {
		if collection.CollectionPermissions == nil {
			collection.CollectionPermissions = &types.CollectionPermissions{}
		}
		ensureMintForbiddenPermission(collection.CollectionPermissions, true)
	}

	// Validate all address list IDs for Mint address constraints
	// This must be done after all updates are applied but before storing
	if err := k.validateAddressListIdsForMint(ctx, collection); err != nil {
		return nil, err
	}

	// Recompute read-only chain-verified standards from final collection state.
	collection.VerifiedStandards = types.VerifyAllStandards(collection)

	if err := k.SetCollectionInStore(ctx, collection, false); err != nil {
		return nil, err
	}

	// Set auto-approve flags for path addresses (must be after SetCollectionInStore)
	// This needs to happen after the collection is stored because GetBalanceOrApplyDefault requires the collection to exist
	for _, path := range collection.CosmosCoinWrapperPaths {
		if err := k.setAutoApproveFlagsForPathAddress(ctx, collection, path.Address, "cosmoscoinwrapper"); err != nil {
			return nil, err
		}
	}

	if collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil {
		if err := k.setAutoApproveFlagsForPathAddress(ctx, collection, collection.Invariants.CosmosCoinBackedPath.Address, "cosmoscoinbacked"); err != nil {
			return nil, err
		}
	}

	msgStr, err := MarshalMessageForEvent(msg)
	if err != nil {
		return nil, err
	}

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute(sdk.AttributeKeySender, msg.Creator),
		sdk.NewAttribute("msg_type", "universal_update_collection"),
		sdk.NewAttribute("msg", msgStr),
		sdk.NewAttribute("collectionId", fmt.Sprint(collection.CollectionId)),
	)

	// Compute approval changes and emit granular events
	var approvalChanges []*types.ApprovalChange
	if msg.UpdateCollectionApprovals {
		approvalChanges = ComputeCollectionApprovalChanges(existingCollectionApprovals, collection.CollectionApprovals)

		// Build JSON map for event emission: use new approvals for created/edited, existing for deleted
		allApprovalsJSON := BuildCollectionApprovalJSONMap(collection.CollectionApprovals)
		existingJSON := BuildCollectionApprovalJSONMap(existingCollectionApprovals)
		for k, v := range existingJSON {
			if _, ok := allApprovalsJSON[k]; !ok {
				allApprovalsJSON[k] = v
			}
		}

		EmitApprovalChangeEventsWithJSON(ctx, collection.CollectionId, "", approvalChanges, allApprovalsJSON)
	}

	reviewItems := CollectionReviewItems(collection, approvalChanges)

	return &types.MsgUniversalUpdateCollectionResponse{
		CollectionId:    collection.CollectionId,
		ApprovalChanges: approvalChanges,
		ReviewItems:     reviewItems,
	}, nil
}

// validatePathSymbols enforces uniqueness of symbols/denom unit symbols across all paths,
// and per-path constraints (single default display, non-zero decimals, unique decimals per path).
func validatePathSymbols(pathSymbol string, denomUnits []*types.DenomUnit, symbolPaths map[string]bool, pathType string) error {
	if pathSymbol != "" {
		if _, ok := symbolPaths[pathSymbol]; ok {
			return errorsmod.Wrapf(ErrDuplicatePathSymbol, "path type: %s, symbol: %s", pathType, pathSymbol)
		}
		symbolPaths[pathSymbol] = true
	}

	defaultDisplayCount := 0
	decimalsSet := make(map[string]bool)

	for _, denomUnit := range denomUnits {
		if denomUnit.Symbol != "" {
			if _, ok := symbolPaths[denomUnit.Symbol]; ok {
				return errorsmod.Wrapf(ErrDuplicateDenomUnitSymbol, "symbol: %s", denomUnit.Symbol)
			}
			symbolPaths[denomUnit.Symbol] = true
		}

		if denomUnit.IsDefaultDisplay {
			defaultDisplayCount++
		}

		if denomUnit.Decimals.IsZero() {
			return errorsmod.Wrap(ErrDenomUnitDecimalsCannotBeZero, "")
		}

		decimalsStr := denomUnit.Decimals.String()
		if _, ok := decimalsSet[decimalsStr]; ok {
			return errorsmod.Wrapf(ErrDuplicateDenomUnitDecimals, "decimals: %s", decimalsStr)
		}
		decimalsSet[decimalsStr] = true
	}

	if defaultDisplayCount > 1 {
		return errorsmod.Wrapf(ErrMultipleDefaultDisplayDenomUnits, "found: %d", defaultDisplayCount)
	}

	return nil
}
