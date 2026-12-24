package types

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestETHProofLimits(t *testing.T) {
	for _, proofs := range [][]*ETHSignatureProof{
		make([]*ETHSignatureProof, 101),
		{nil},
		{{Nonce: strings.Repeat("x", 257), Signature: "00"}},
		{{Nonce: "ticket", Signature: strings.Repeat("0", MaxETHSignatureLength+1)}},
	} {
		require.Error(t, ValidateETHSignatureProofs(proofs))
	}
	// Cumulative signature byte cap protects against DoS with many large ML-DSA-65 proofs.
	manyLarge := make([]*ETHSignatureProof, 40)
	for i := range manyLarge {
		manyLarge[i] = &ETHSignatureProof{Nonce: "ticket", Signature: "0x" + strings.Repeat("00", 3309)}
	}
	require.Error(t, ValidateETHSignatureProofs(manyLarge))

	// Valid ETH secp256k1 and ML-DSA-65 sized signatures pass structural bounds.
	require.NoError(t, ValidateETHSignatureProofs([]*ETHSignatureProof{{Nonce: "ticket-123", Signature: strings.Repeat("00", 65)}}))
	require.NoError(t, ValidateETHSignatureProofs([]*ETHSignatureProof{{Nonce: "ticket-pq", Signature: "0x" + strings.Repeat("ab", 3309)}}))
}

func TestMerkleProofLimits(t *testing.T) {
	validAunt := strings.Repeat("ab", 32)
	for _, proofs := range [][]*MerkleProof{
		make([]*MerkleProof, MaxMerkleProofs+1),
		{nil},
		{{Leaf: "leaf", Aunts: []*MerklePathItem{nil}}},
		{{Leaf: "leaf", Aunts: []*MerklePathItem{{Aunt: "abcd"}}}},
		{{Leaf: "leaf", Aunts: []*MerklePathItem{{Aunt: strings.Repeat("ab", 33)}}}},
		{{Leaf: "leaf", Aunts: []*MerklePathItem{{Aunt: strings.Repeat("zz", 32)}}}},
		{{Leaf: strings.Repeat("a", MaxMerkleLeafLength+1)}},
		{{Leaf: "leaf", LeafSignature: strings.Repeat("0", MaxMerkleLeafSignatureLength+1)}},
	} {
		require.Error(t, ValidateMerkleProofs(proofs))
	}
	// Cumulative leaf signature byte cap protects against oversized proof lists.
	manyLarge := make([]*MerkleProof, 40)
	for i := range manyLarge {
		manyLarge[i] = &MerkleProof{Leaf: "leaf", LeafSignature: "0x" + strings.Repeat("ab", 3309)}
	}
	require.Error(t, ValidateMerkleProofs(manyLarge))

	// Valid ETH and ML-DSA-65 sized leaf signatures and 32-byte hex aunts pass.
	require.NoError(t, ValidateMerkleProofs([]*MerkleProof{{Leaf: "leaf", Aunts: []*MerklePathItem{{Aunt: validAunt}}, LeafSignature: "0x" + strings.Repeat("ab", 65)}}))
	require.NoError(t, ValidateMerkleProofs([]*MerkleProof{{Leaf: "leaf", Aunts: []*MerklePathItem{{Aunt: validAunt}}, LeafSignature: "0x" + strings.Repeat("ab", 3309)}}))
}
