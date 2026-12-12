package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestETHSignatureMessageSeparatesFieldsAndChain(t *testing.T) {
	first := ETHSignatureChallengeMessage("bitbadges-1", "nonce", "initiator", "1", "", "collection", "a-b", "c")
	second := ETHSignatureChallengeMessage("bitbadges-1", "nonce", "initiator", "1", "", "collection", "a", "b-c")
	require.NotEqual(t, first, second)
	require.NotEqual(t, first, ETHSignatureChallengeMessage("bitbadges-2", "nonce", "initiator", "1", "", "collection", "a-b", "c"))
	require.Equal(t, "BitBadges ETH Signature Challenge v2\n11:bitbadges-15:nonce9:initiator1:10:10:collection3:a-b1:c", first)
	require.Error(t, ValidateETHSignatureProofs([]*ETHSignatureProof{{Nonce: "ambiguous:nonce", Signature: "00"}}))
}

func TestMerkleLeafSignatureMessageSeparatesAllContextFields(t *testing.T) {
	base := MerkleLeafSignatureMessage("bitbadges-1", "leaf-a", "bb1init", "1", "", "collection", "a-b", "c")
	// Ambiguous concatenation boundary across approvalId / challengeTrackerId
	require.NotEqual(t, base, MerkleLeafSignatureMessage("bitbadges-1", "leaf-a", "bb1init", "1", "", "collection", "a", "b-c"))
	// Chain ID separation
	require.NotEqual(t, base, MerkleLeafSignatureMessage("bitbadges-2", "leaf-a", "bb1init", "1", "", "collection", "a-b", "c"))
	// Collection ID separation
	require.NotEqual(t, base, MerkleLeafSignatureMessage("bitbadges-1", "leaf-a", "bb1init", "2", "", "collection", "a-b", "c"))
	// Domain tag distinct from ETHSignatureChallengeMessage even with identical fields
	require.NotEqual(t, base, ETHSignatureChallengeMessage("bitbadges-1", "leaf-a", "bb1init", "1", "", "collection", "a-b", "c"))
	require.Equal(t, "bitbadges-merkle-leaf-v1\n11:bitbadges-16:leaf-a7:bb1init1:10:10:collection3:a-b1:c", base)
}
