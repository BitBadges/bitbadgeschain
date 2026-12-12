package ethsecp256k1

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// TestVerifySignatureEnforcesEIP2LowSAndValidV verifies CHAIN-M10:
//   - Canonical low-S signatures (64-byte and 65-byte with V in {0, 1, 27, 28}) pass.
//   - High-S malleated signatures (s' = N - s > N/2) are rejected in both 64-byte and 65-byte form.
//   - Invalid recovery byte V values (anything outside {0, 1, 27, 28}) are rejected.
//   - Malformed signature lengths are rejected.
func TestVerifySignatureEnforcesEIP2LowSAndValidV(t *testing.T) {
	priv, err := GenerateKey()
	require.NoError(t, err)
	pub := priv.PubKey().(*PubKey)

	msg := []byte("bitbadges security audit test message")
	sig65, err := priv.Sign(msg)
	require.NoError(t, err)
	require.Len(t, sig65, crypto.SignatureLength)

	// 1. Canonical 65-byte signature (v in {0, 1}) and Ethereum-style (v in {27, 28}) pass.
	require.True(t, pub.VerifySignature(msg, sig65), "canonical 65-byte signature must verify")

	for _, validV := range []byte{0, 1, 27, 28} {
		sCopy := append([]byte(nil), sig65...)
		sCopy[crypto.RecoveryIDOffset] = validV
		require.True(t, pub.VerifySignature(msg, sCopy), "valid recovery byte V=%d must pass", validV)
	}

	// 2. Canonical 64-byte [R || S] signature passes.
	sig64 := append([]byte(nil), sig65[:crypto.RecoveryIDOffset]...)
	require.True(t, pub.VerifySignature(msg, sig64), "canonical 64-byte signature must verify")

	// 3. Malleated high-S signature (s' = N - s > N/2) MUST be rejected.
	origS := new(big.Int).SetBytes(sig64[32:64])
	require.True(t, origS.Cmp(secp256k1HalfN) <= 0, "precondition: generated signature must be low-S")

	highS := new(big.Int).Sub(secp256k1N, origS)
	require.True(t, highS.Cmp(secp256k1HalfN) > 0, "precondition: high-S must exceed N/2")

	malleated64 := append([]byte(nil), sig64...)
	highSBytes := highS.FillBytes(make([]byte, 32))
	copy(malleated64[32:64], highSBytes)

	// Confirm (r, N-s) is mathematically valid on secp256k1 ECDSA
	ecdsaPriv, err := priv.ToECDSA()
	require.NoError(t, err)
	origR := new(big.Int).SetBytes(sig64[:32])
	require.True(t, ecdsa.Verify(&ecdsaPriv.PublicKey, crypto.Keccak256Hash(msg).Bytes(), origR, highS),
		"precondition: malleated high-S (r, N-s) is mathematically valid on secp256k1")

	require.False(t, pub.VerifySignature(msg, malleated64), "64-byte high-S malleated signature must be rejected")

	malleated65 := append(append([]byte(nil), malleated64...), 27)
	require.False(t, pub.VerifySignature(msg, malleated65), "65-byte high-S malleated signature must be rejected")

	// 4. Invalid 65th recovery byte V values MUST be rejected.
	for _, invalidV := range []byte{2, 3, 26, 29, 35, 128, 255} {
		badV := append([]byte(nil), sig65...)
		badV[crypto.RecoveryIDOffset] = invalidV
		require.False(t, pub.VerifySignature(msg, badV), "invalid recovery byte V=%d must be rejected", invalidV)
	}

	// 5. Invalid lengths MUST be rejected.
	require.False(t, pub.VerifySignature(msg, nil))
	require.False(t, pub.VerifySignature(msg, sig64[:63]))
	require.False(t, pub.VerifySignature(msg, append(append([]byte(nil), sig65...), 0)))
}
