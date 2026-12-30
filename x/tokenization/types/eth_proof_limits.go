package types

import (
	"fmt"

	sdkerrors "cosmossdk.io/errors"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
)

const (
	MaxETHSignatureProofs = 100

	// Challenge count caps per approval.
	MaxMerkleChallenges       = 20
	MaxETHSignatureChallenges = 20

	// Merkle proof structural bounds.
	MaxMerkleProofLength = 20
	// MerkleAuntHexLength is the exact hex length of a 32-byte SHA-256 digest (64 hex chars).
	MerkleAuntHexLength = 64
	// MaxMerkleLeafLength caps the length of a Merkle proof leaf string.
	MaxMerkleLeafLength = 1024

	ETHSignatureRecoveryGas   uint64 = 3000
	MLDSA65PubKeyUnpackGas    uint64 = 5000
	MLDSA65SignatureDecodeGas uint64 = 1000
	MLDSA65SignatureVerifyGas uint64 = 10000
	MerklePathBaseGas         uint64 = 100
	MerklePathStepGas         uint64 = 100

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

var (
	ethNonceByteTable = [256]bool{
		'-': true, '_': true,
		'0': true, '1': true, '2': true, '3': true, '4': true,
		'5': true, '6': true, '7': true, '8': true, '9': true,
		'A': true, 'B': true, 'C': true, 'D': true, 'E': true,
		'F': true, 'G': true, 'H': true, 'I': true, 'J': true,
		'K': true, 'L': true, 'M': true, 'N': true, 'O': true,
		'P': true, 'Q': true, 'R': true, 'S': true, 'T': true,
		'U': true, 'V': true, 'W': true, 'X': true, 'Y': true, 'Z': true,
		'a': true, 'b': true, 'c': true, 'd': true, 'e': true,
		'f': true, 'g': true, 'h': true, 'i': true, 'j': true,
		'k': true, 'l': true, 'm': true, 'n': true, 'o': true,
		'p': true, 'q': true, 'r': true, 's': true, 't': true,
		'u': true, 'v': true, 'w': true, 'x': true, 'y': true, 'z': true,
	}

	hexByteTable = [256]bool{
		'0': true, '1': true, '2': true, '3': true, '4': true,
		'5': true, '6': true, '7': true, '8': true, '9': true,
		'A': true, 'B': true, 'C': true, 'D': true, 'E': true, 'F': true,
		'a': true, 'b': true, 'c': true, 'd': true, 'e': true, 'f': true,
	}

	// hexInvalidTable[b] == 0 iff b is an ASCII hex digit, 1 otherwise (enables branchless validation).
	hexInvalidTable = func() [256]byte {
		var t [256]byte
		for i := range t {
			if !hexByteTable[i] {
				t[i] = 1
			}
		}
		return t
	}()
)

func isValidETHNonce(s string) bool {
	for i := 0; i < len(s); i++ {
		if !ethNonceByteTable[s[i]] {
			return false
		}
	}
	return true
}

func isValidHexString(s string) bool {
	var bad byte
	i := 0
	for ; i+8 <= len(s); i += 8 {
		bad |= hexInvalidTable[s[i]] | hexInvalidTable[s[i+1]] | hexInvalidTable[s[i+2]] | hexInvalidTable[s[i+3]] |
			hexInvalidTable[s[i+4]] | hexInvalidTable[s[i+5]] | hexInvalidTable[s[i+6]] | hexInvalidTable[s[i+7]]
	}
	for ; i < len(s); i++ {
		bad |= hexInvalidTable[s[i]]
	}
	return bad == 0
}

func isValidHex64(s string) bool {
	if len(s) != MerkleAuntHexLength {
		return false
	}
	_ = s[MerkleAuntHexLength-1]
	var bad byte
	for i := 0; i < MerkleAuntHexLength; i += 8 {
		bad |= hexInvalidTable[s[i]] | hexInvalidTable[s[i+1]] | hexInvalidTable[s[i+2]] | hexInvalidTable[s[i+3]] |
			hexInvalidTable[s[i+4]] | hexInvalidTable[s[i+5]] | hexInvalidTable[s[i+6]] | hexInvalidTable[s[i+7]]
	}
	return bad == 0
}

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
		if !isValidETHNonce(proof.Nonce) {
			return fmt.Errorf("ETH signature nonce must use ASCII letters, digits, hyphens or underscores")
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
// including bounding Leaf length, Aunt depth and 32-byte hex encoding, and LeafSignature
// length while capping total signature payload size safely.
func ValidateMerkleProofs(proofs []*MerkleProof) error {
	if len(proofs) > MaxMerkleProofs {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many merkle proofs: %d exceeds maximum %d", len(proofs), MaxMerkleProofs)
	}
	totalLeafSigBytes := 0
	for i, proof := range proofs {
		if proof == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof at index %d cannot be nil", i)
		}
		if len(proof.Leaf) > MaxMerkleLeafLength {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof at index %d leaf exceeds maximum length of %d bytes", i, MaxMerkleLeafLength)
		}
		if len(proof.Aunts) > MaxMerkleProofLength {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof at index %d aunts length %d exceeds maximum allowed %d", i, len(proof.Aunts), MaxMerkleProofLength)
		}
		for j, aunt := range proof.Aunts {
			if aunt == nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] cannot be nil", i, j)
			}
			if len(aunt.Aunt) != MerkleAuntHexLength {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] must be %d hex characters (32 bytes), got %d", i, j, MerkleAuntHexLength, len(aunt.Aunt))
			}
			if !isValidHex64(aunt.Aunt) {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] contains non-hex character", i, j)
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
