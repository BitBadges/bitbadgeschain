package keeper

import (
	"sync/atomic"

	sdkmath "cosmossdk.io/math"
	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// CloneKeeperForTest returns a copy of k with cloned callback/verifier slices so
// tests sharing a cached base App cannot leak custom checkers or verifiers across tests.
func CloneKeeperForTest(k *Keeper) Keeper {
	cp := *k
	cp.customCheckerProviders = append(
		[]func(*types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker{},
		k.customCheckerProviders...,
	)
	cp.customGlobalTransferCheckerProviders = append(
		[]func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []GlobalTransferChecker{},
		k.customGlobalTransferCheckerProviders...,
	)
	cp.customCollectionVerifiers = append([]CollectionVerifier{}, k.customCollectionVerifiers...)
	return cp
}

// WithMLDSA65PubKeyUnpackCounter returns a shallow copy of k configured to
// count invocations of cmtmldsa65.NewPubKeyFromBytes without mutating any
// package-level state or the caller's Keeper instance.
func WithMLDSA65PubKeyUnpackCounter(k Keeper) (Keeper, *atomic.Int64) {
	count := &atomic.Int64{}
	k.mldsa65PubKeyParser = func(bz []byte) (cmtmldsa65.PubKey, error) {
		count.Add(1)
		return cmtmldsa65.NewPubKeyFromBytes(bz)
	}
	return k, count
}

// WithProofVerifyCounter returns a shallow copy of k configured to count
// executed signature or Merkle path verifications across challenge handlers
// without mutating package-level state or the caller's Keeper instance.
func WithProofVerifyCounter(k Keeper) (Keeper, *atomic.Int64) {
	count := &atomic.Int64{}
	k.proofVerifyCounter = count
	return k, count
}

// WithGetBalancesForIdsHook temporarily overrides getBalancesForIdsFn for unit tests
// and returns a restore function.
func WithGetBalancesForIdsHook(
	hook func(ctx sdk.Context, idRanges []*types.UintRange, times []*types.UintRange, balances []*types.Balance) ([]*types.Balance, error),
) func() {
	orig := getBalancesForIdsFn
	getBalancesForIdsFn = hook
	return func() {
		getBalancesForIdsFn = orig
	}
}

// DeleteAllVotesHookFunc matches the signature of deleteAllVotesFn.
type DeleteAllVotesHookFunc func(
	k Keeper,
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	proposalId string,
	transferDigest string,
	voters []*types.Voter,
) error

// WithDeleteAllVotesHook temporarily overrides deleteAllVotesFn for unit tests,
// passing the original implementation to buildHook, and returns a restore function.
func WithDeleteAllVotesHook(buildHook func(orig DeleteAllVotesHookFunc) DeleteAllVotesHookFunc) func() {
	orig := deleteAllVotesFn
	deleteAllVotesFn = buildHook(orig)
	return func() {
		deleteAllVotesFn = orig
	}
}

// CalculateMaxWrappableAmountForTest exposes calculateMaxWrappableAmount for unit and fuzz tests.
func (k Keeper) CalculateMaxWrappableAmountForTest(ctx sdk.Context, userBalances []*types.Balance, path *types.AliasPath) (sdkmath.Uint, error) {
	return k.calculateMaxWrappableAmount(ctx, userBalances, path)
}

// GenerateWrapperPathAddressForTest derives the deterministic module address for a wrapper path denom.
func GenerateWrapperPathAddressForTest(denom string) (string, error) {
	addr, err := generatePathAddress(denom, WrapperPathGenerationPrefix)
	if err != nil {
		return "", err
	}
	return addr.String(), nil
}
