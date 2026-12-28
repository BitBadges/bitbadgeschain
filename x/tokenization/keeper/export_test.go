package keeper

import (
	"sync/atomic"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// CountMLDSA65PubKeyUnpacks executes fn while counting invocations of
// cmtmldsa65.NewPubKeyFromBytes (lattice key unpacking) in the keeper package.
func CountMLDSA65PubKeyUnpacks(fn func()) int64 {
	var count atomic.Int64
	orig := parseMLDSA65PubKey
	parseMLDSA65PubKey = func(bz []byte) (cmtmldsa65.PubKey, error) {
		count.Add(1)
		return orig(bz)
	}
	defer func() {
		parseMLDSA65PubKey = orig
	}()
	fn()
	return count.Load()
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
