package keeper

import (
	"fmt"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// collectionServiceAdapter adapts the Keeper to the CollectionService interface
type collectionServiceAdapter struct {
	keeper *Keeper
}

func (a *collectionServiceAdapter) GetCollection(ctx sdk.Context, collectionId sdkmath.Uint) (*types.TokenCollection, bool) {
	return a.keeper.GetCollectionFromStore(ctx, collectionId)
}

func (a *collectionServiceAdapter) GetBalanceOrApplyDefault(ctx sdk.Context, collection *types.TokenCollection, userAddress string) (*types.UserBalanceStore, bool, error) {
	return a.keeper.GetBalanceOrApplyDefaultReadOnly(ctx, collection, userAddress)
}

// addressCheckServiceAdapter adapts the Keeper to the AddressCheckService interface
type addressCheckServiceAdapter struct {
	keeper *Keeper
}

func (a *addressCheckServiceAdapter) IsEVMContract(ctx sdk.Context, address string) (bool, error) {
	return a.keeper.IsEVMContract(ctx, address)
}

func (a *addressCheckServiceAdapter) IsLiquidityPool(ctx sdk.Context, address string) (bool, error) {
	return a.keeper.IsLiquidityPool(ctx, address)
}

func (a *addressCheckServiceAdapter) IsAddressReservedProtocol(ctx sdk.Context, address string) bool {
	return a.keeper.IsAddressReservedProtocolInStore(ctx, address)
}

// dynamicStoreServiceAdapter adapts the Keeper to the DynamicStoreService interface
type dynamicStoreServiceAdapter struct {
	keeper *Keeper
}

func (a *dynamicStoreServiceAdapter) GetDynamicStore(ctx sdk.Context, storeId sdkmath.Uint) (*types.DynamicStore, bool) {
	store, found := a.keeper.GetDynamicStoreFromStore(ctx, storeId)
	if !found {
		return nil, false
	}
	return &store, true
}

func (a *dynamicStoreServiceAdapter) GetDynamicStoreValue(ctx sdk.Context, storeId sdkmath.Uint, address string) (*types.DynamicStoreValue, bool) {
	value, found := a.keeper.GetDynamicStoreValueFromStore(ctx, storeId, address)
	if !found {
		return nil, false
	}
	return &value, true
}

// votingServiceAdapter adapts the Keeper to the VotingService interface
type votingServiceAdapter struct {
	keeper *Keeper
}

func (a *votingServiceAdapter) GetVoteFromStore(ctx sdk.Context, key string) (*types.VoteProof, bool) {
	vote, found := a.keeper.GetVoteFromStore(ctx, key)
	if !found {
		return nil, false
	}
	return vote, true
}

func (a *votingServiceAdapter) GetVotingChallengeTrackerFromStore(ctx sdk.Context, key string) (*types.VotingChallengeTracker, bool) {
	return a.keeper.GetVotingChallengeTrackerFromStore(ctx, key)
}

func (a *votingServiceAdapter) ConstructVoteKey(collectionId sdkmath.Uint, approverAddress, approvalLevel, approvalId, proposalId, voterAddress string) string {
	return ConstructVotingTrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId, voterAddress)
}

func (a *votingServiceAdapter) ConstructChallengeTrackerKey(collectionId sdkmath.Uint, approverAddress, approvalLevel, approvalId, proposalId string) string {
	return ConstructVotingChallengeTrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId)
}

func (a *votingServiceAdapter) ConstructVoteKeyWithDigest(collectionId sdkmath.Uint, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, voterAddress string) string {
	return ConstructVotingTrackerKeyWithDigest(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, voterAddress)
}

func (a *votingServiceAdapter) ConstructChallengeTrackerKeyWithDigest(collectionId sdkmath.Uint, approverAddress, approvalLevel, approvalId, proposalId, transferDigest string) string {
	return ConstructVotingChallengeTrackerKeyWithDigest(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest)
}

// evmQueryServiceAdapter adapts the Keeper to the EVMQueryService interface
type evmQueryServiceAdapter struct {
	keeper *Keeper
}

func (a *evmQueryServiceAdapter) ExecuteEVMQuery(ctx sdk.Context, callerAddress string, contractAddress string, calldata []byte, gasLimit uint64) ([]byte, error) {
	return a.keeper.ExecuteEVMQueryWithCaller(ctx, callerAddress, contractAddress, calldata, gasLimit)
}

// CheckVotingChallenges evaluates all VotingChallenges on approval using the provided
// lazy transfer digest getter (may be nil for unbound challenges).
func (k *Keeper) CheckVotingChallenges(
	ctx sdk.Context,
	approval *types.CollectionApproval,
	collection *types.TokenCollection,
	to string,
	from string,
	initiator string,
	approvalLevel string,
	approverAddress string,
	getTransferDigest func(sdk.Context) (string, error),
) (string, error) {
	checker := approvalcriteria.NewVotingChallengesChecker(&votingServiceAdapter{keeper: k})
	return checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, getTransferDigest)
}

// GetApprovalCriteriaCheckers returns all applicable checkers for the given approval
// This includes basic validation checkers (address matching, transfer times) and approval criteria checkers
// NOTE: This method uses a pointer receiver to ensure adapters reference the actual keeper
// (with evmKeeper, gammKeeper set) rather than a copy.
func (k *Keeper) GetApprovalCriteriaCheckers(approval *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
	checkers := []approvalcriteria.ApprovalCriteriaChecker{}

	if approval.ApprovalCriteria == nil {
		return checkers
	}

	approvalCriteria := approval.ApprovalCriteria

	// MustOwnTokens checker
	if len(approvalCriteria.MustOwnTokens) > 0 {
		collectionService := &collectionServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewMustOwnTokensChecker(collectionService))
	}

	// Address checks for sender
	if approvalCriteria.SenderChecks != nil {
		addressCheckService := &addressCheckServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewAddressChecksChecker(addressCheckService, approvalCriteria.SenderChecks, "sender"))
	}

	// Address checks for recipient
	if approvalCriteria.RecipientChecks != nil {
		addressCheckService := &addressCheckServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewAddressChecksChecker(addressCheckService, approvalCriteria.RecipientChecks, "recipient"))
	}

	// Address checks for initiator
	if approvalCriteria.InitiatorChecks != nil {
		addressCheckService := &addressCheckServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewAddressChecksChecker(addressCheckService, approvalCriteria.InitiatorChecks, "initiator"))
	}

	// AltTimeChecks checker
	if approvalCriteria.AltTimeChecks != nil {
		checkers = append(checkers, approvalcriteria.NewAltTimeChecksChecker(approvalCriteria.AltTimeChecks))
	}

	// Address equality checkers
	if approvalCriteria.RequireFromDoesNotEqualInitiatedBy {
		checkers = append(checkers, approvalcriteria.NewRequireFromDoesNotEqualInitiatedByChecker())
	}

	if approvalCriteria.RequireFromEqualsInitiatedBy {
		checkers = append(checkers, approvalcriteria.NewRequireFromEqualsInitiatedByChecker())
	}

	if approvalCriteria.RequireToDoesNotEqualInitiatedBy {
		checkers = append(checkers, approvalcriteria.NewRequireToDoesNotEqualInitiatedByChecker())
	}

	if approvalCriteria.RequireToEqualsInitiatedBy {
		checkers = append(checkers, approvalcriteria.NewRequireToEqualsInitiatedByChecker())
	}

	// DynamicStoreChallenges checker
	if len(approvalCriteria.DynamicStoreChallenges) > 0 {
		dynamicStoreService := &dynamicStoreServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewDynamicStoreChallengesChecker(dynamicStoreService))
	}

	// Note: VotingChallenges are evaluated directly via CheckVotingChallenges after
	// predetermined-balance / allowAmountScaling validation with the cached transfer digest getter.

	// EVMQueryChallenges checker
	if len(approvalCriteria.EvmQueryChallenges) > 0 {
		evmQueryService := &evmQueryServiceAdapter{keeper: k}
		checkers = append(checkers, approvalcriteria.NewEVMQueryChallengesChecker(evmQueryService))
	}

	// NoForcefulPostMintTransfers checker (always added, will check if invariant is enabled in Check method)
	checkers = append(checkers, approvalcriteria.NewNoForcefulPostMintTransfersChecker())

	// ReservedProtocolAddress checker (always added, will check conditions in Check method)
	addressCheckService := &addressCheckServiceAdapter{keeper: k}
	checkers = append(checkers, approvalcriteria.NewReservedProtocolAddressChecker(addressCheckService))

	// Append custom checkers registered by developers
	for _, provider := range k.customCheckerProviders {
		customCheckers := provider(approval)
		if customCheckers != nil {
			checkers = append(checkers, customCheckers...)
		}
	}

	return checkers
}

// runApprovalCriteriaCheckers executes all approval criteria checkers in the exact same order,
// error-message format, and KVStore/gas-metering sequence as GetApprovalCriteriaCheckers while
// avoiding slice, adapter, and checker heap allocations on standard approvals.
func (k *Keeper) runApprovalCriteriaCheckers(
	ctx sdk.Context,
	approval *types.CollectionApproval,
	collection *types.TokenCollection,
	to string,
	from string,
	initiator string,
	approvalLevel string,
	approverAddress string,
	merkleProofs []*types.MerkleProof,
	ethSignatureProofs []*types.ETHSignatureProof,
	memo string,
	isPrioritized bool,
	ranCustomChecker *bool,
) (checkerName string, detErrMsg string, err error) {
	approvalCriteria := approval.ApprovalCriteria
	if approvalCriteria == nil {
		return "", "", nil
	}

	if len(approvalCriteria.MustOwnTokens) > 0 {
		checker := approvalcriteria.NewMustOwnTokensChecker(&collectionServiceAdapter{keeper: k})
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	var addrSvc *addressCheckServiceAdapter
	if approvalCriteria.SenderChecks != nil {
		addrSvc = &addressCheckServiceAdapter{keeper: k}
		checker := approvalcriteria.NewAddressChecksChecker(addrSvc, approvalCriteria.SenderChecks, "sender")
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	if approvalCriteria.RecipientChecks != nil {
		if addrSvc == nil {
			addrSvc = &addressCheckServiceAdapter{keeper: k}
		}
		checker := approvalcriteria.NewAddressChecksChecker(addrSvc, approvalCriteria.RecipientChecks, "recipient")
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	if approvalCriteria.InitiatorChecks != nil {
		if addrSvc == nil {
			addrSvc = &addressCheckServiceAdapter{keeper: k}
		}
		checker := approvalcriteria.NewAddressChecksChecker(addrSvc, approvalCriteria.InitiatorChecks, "initiator")
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	if approvalCriteria.AltTimeChecks != nil {
		checker := approvalcriteria.NewAltTimeChecksChecker(approvalCriteria.AltTimeChecks)
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	if approvalCriteria.RequireFromDoesNotEqualInitiatedBy && from == initiator {
		const msg = "from address equals initiated by"
		return "RequireFromDoesNotEqualInitiatedBy", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
	}

	if approvalCriteria.RequireFromEqualsInitiatedBy && from != initiator {
		const msg = "from address does not equal initiated by"
		return "RequireFromEqualsInitiatedBy", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
	}

	if approvalCriteria.RequireToDoesNotEqualInitiatedBy && to == initiator {
		const msg = "to address equals initiated by"
		return "RequireToDoesNotEqualInitiatedBy", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
	}

	if approvalCriteria.RequireToEqualsInitiatedBy && to != initiator {
		const msg = "to address does not equal initiated by"
		return "RequireToEqualsInitiatedBy", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
	}

	if len(approvalCriteria.DynamicStoreChallenges) > 0 {
		checker := approvalcriteria.NewDynamicStoreChallengesChecker(&dynamicStoreServiceAdapter{keeper: k})
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	if len(approvalCriteria.EvmQueryChallenges) > 0 {
		checker := approvalcriteria.NewEVMQueryChallengesChecker(&evmQueryServiceAdapter{keeper: k})
		if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
			return checker.Name(), msg, checkErr
		}
	}

	// NoForcefulPostMintTransfers checker (inline, zero allocations)
	if collection != nil && collection.Invariants != nil && collection.Invariants.NoForcefulPostMintTransfers && from != types.MintAddress {
		if approvalCriteria.OverridesFromOutgoingApprovals {
			const msg = "forceful transfers that bypass user outgoing approvals are disallowed when noForcefulPostMintTransfers invariant is enabled (unless from address is Mint)"
			return "NoForcefulPostMintTransfers", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
		}
		if approvalCriteria.OverridesToIncomingApprovals {
			const msg = "forceful transfers that bypass user incoming approvals are disallowed when noForcefulPostMintTransfers invariant is enabled (unless from address is Mint)"
			return "NoForcefulPostMintTransfers", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
		}
	}

	// ReservedProtocolAddress checker (inline, zero allocations, exact KVStore read semantics)
	if approvalCriteria.OverridesFromOutgoingApprovals && from != initiator {
		if k.IsAddressReservedProtocolInStore(ctx, from) {
			msg := fmt.Sprintf("forceful transfers that bypass user approvals from reserved protocol addresses are globally disallowed (please use an approval that checks user-level approvals): %s", from)
			return "ReservedProtocolAddress", msg, sdkerrors.Wrap(types.ErrInvalidRequest, msg)
		}
	}

	for _, provider := range k.customCheckerProviders {
		customCheckers := provider(approval)
		if len(customCheckers) > 0 && ranCustomChecker != nil {
			*ranCustomChecker = true
		}
		for _, checker := range customCheckers {
			if msg, checkErr := checker.Check(ctx, approval, collection, to, from, initiator, approvalLevel, approverAddress, merkleProofs, ethSignatureProofs, memo, isPrioritized); checkErr != nil {
				return checker.Name(), msg, checkErr
			}
		}
	}

	return "", "", nil
}
