package types

import (
	"fmt"

	sdkerrors "cosmossdk.io/errors"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
)

const (
	MaxETHSignatureProofs = 100

	ETHSignatureRecoveryGas   uint64 = 3000
	MLDSA65SignatureVerifyGas uint64 = 10000

	// MaxETHSecp256k1SignatureHexLength is "0x" + 65 hex-encoded bytes = 132 characters.
	MaxETHSecp256k1SignatureHexLength = 132
	// MaxMLDSA65SignatureHexLength is "0x" + 3309 hex-encoded bytes = 6620 characters.
	MaxMLDSA65SignatureHexLength = cmtmldsa65.SignatureSize*2 + 2
	// MaxETHSignatureLength permits both ETH secp256k1 and ML-DSA-65 hex signatures;
	// strict per-algorithm exact lengths are enforced during verification.
	MaxETHSignatureLength = MaxMLDSA65SignatureHexLength
	// MaxMerkleLeafSignatureLength permits both ETH secp256k1 and ML-DSA-65 leaf signatures.
	MaxMerkleLeafSignatureLength = MaxMLDSA65SignatureHexLength
	// MaxTotalSignatureProofBytes bounds cumulative signature payload size across all proofs
	// in a single transfer to prevent DoS via oversized proof lists.
	MaxTotalSignatureProofBytes = 256 * 1024
)

func ValidateETHSignatureProofs(proofs []*ETHSignatureProof) error {
	if len(proofs) > MaxETHSignatureProofs {
		return fmt.Errorf("too many ETH signature proofs: maximum %d", MaxETHSignatureProofs)
	}
	totalSigBytes := 0
	for _, proof := range proofs {
		if proof == nil {
			return fmt.Errorf("ETH signature proof cannot be nil")
		}
		if len(proof.Nonce) > 256 {
			return fmt.Errorf("ETH signature nonce exceeds 256 bytes")
		}
		for _, c := range proof.Nonce {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return fmt.Errorf("ETH signature nonce must use ASCII letters, digits, hyphens or underscores")
			}
		}
		if len(proof.Signature) > MaxETHSignatureLength {
			return fmt.Errorf("signature exceeds maximum length of %d hex characters", MaxETHSignatureLength)
		}
		totalSigBytes += len(proof.Signature)
		if totalSigBytes > MaxTotalSignatureProofBytes {
			return fmt.Errorf("total signature proof bytes exceed maximum %d", MaxTotalSignatureProofBytes)
		}
	}
	return nil
}

// ValidateMerkleProofs validates basic bounds and non-nil invariants for Merkle proofs,
// including bounding LeafSignature length to accommodate both ETH secp256k1 and ML-DSA-65
// signatures while capping total signature payload size safely.
func ValidateMerkleProofs(proofs []*MerkleProof) error {
	if len(proofs) > MaxMerkleProofs {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many merkle proofs: %d exceeds maximum %d", len(proofs), MaxMerkleProofs)
	}
	totalLeafSigBytes := 0
	for i, proof := range proofs {
		if proof == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof at index %d cannot be nil", i)
		}
		for j, aunt := range proof.Aunts {
			if aunt == nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] cannot be nil", i, j)
			}
		}
		if len(proof.LeafSignature) > MaxMerkleLeafSignatureLength {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof at index %d leafSignature exceeds maximum length of %d hex characters", i, MaxMerkleLeafSignatureLength)
		}
		totalLeafSigBytes += len(proof.LeafSignature)
		if totalLeafSigBytes > MaxTotalSignatureProofBytes {
			return sdkerrors.Wrapf(ErrInvalidRequest, "total merkle leaf signature bytes exceed maximum %d", MaxTotalSignatureProofBytes)
		}
	}
	return nil
}
