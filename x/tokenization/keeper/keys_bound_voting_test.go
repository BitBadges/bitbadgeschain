package keeper

import (
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

func TestBoundVotingKeysNeverMatchLegacyKeys(t *testing.T) {
	colID := sdkmath.NewUint(42)
	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)

	unboundVote := ConstructVotingTrackerKey(colID, "", "collection", "app-1", "prop-1", "bb1voter")
	boundVoteA := ConstructVotingTrackerKeyWithDigest(colID, "", "collection", "app-1", "prop-1", digestA, "bb1voter")
	boundVoteB := ConstructVotingTrackerKeyWithDigest(colID, "", "collection", "app-1", "prop-1", digestB, "bb1voter")

	require.NotEqual(t, unboundVote, boundVoteA)
	require.NotEqual(t, boundVoteA, boundVoteB)

	// Unbound 5-field key maps to legacy fallback; bound 6-field key NEVER matches legacyVotingTrackerKey
	_, okUnbound := legacyVotingTrackerKey(unboundVote)
	require.True(t, okUnbound)
	_, okBound := legacyVotingTrackerKey(boundVoteA)
	require.False(t, okBound, "6-field bound vote key must never match legacy 5-field key")

	unboundTracker := ConstructVotingChallengeTrackerKey(colID, "", "collection", "app-1", "prop-1")
	boundTrackerA := ConstructVotingChallengeTrackerKeyWithDigest(colID, "", "collection", "app-1", "prop-1", digestA)
	boundTrackerB := ConstructVotingChallengeTrackerKeyWithDigest(colID, "", "collection", "app-1", "prop-1", digestB)

	require.NotEqual(t, unboundTracker, boundTrackerA)
	require.NotEqual(t, boundTrackerA, boundTrackerB)

	// Unbound 4-field key maps to legacy fallback; bound 5-field key NEVER matches legacyVotingChallengeTrackerKey
	_, okUnboundTracker := legacyVotingChallengeTrackerKey(unboundTracker)
	require.True(t, okUnboundTracker)
	_, okBoundTracker := legacyVotingChallengeTrackerKey(boundTrackerA)
	require.False(t, okBoundTracker, "5-field bound tracker key must never match legacy 4-field key")
}
