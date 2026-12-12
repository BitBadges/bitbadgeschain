package app

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	errortypes "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authante "github.com/cosmos/cosmos-sdk/x/auth/ante"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	evmante "github.com/cosmos/evm/ante"
)

var _ authante.SignatureVerificationGasConsumer = BitBadgesSigVerificationGasConsumer

// sigVerifyCostMlDsa65 returns the configured x/auth ML-DSA-65 signature
// verification gas cost, falling back to authtypes.DefaultSigVerifyCostMlDsa65
// when stored params have SigVerifyCostMlDsa65 == 0 (for example on chains
// upgraded from a Cosmos SDK release prior to ML-DSA-65 support).
func sigVerifyCostMlDsa65(params authtypes.Params) uint64 {
	if params.SigVerifyCostMlDsa65 != 0 {
		return params.SigVerifyCostMlDsa65
	}
	return authtypes.DefaultSigVerifyCostMlDsa65
}

// BitBadgesSigVerificationGasConsumer consumes signature verification gas for
// all account key types supported by BitBadgesChain:
//
//   - *mldsa65.PubKey (FIPS 204 post-quantum account keys)
//   - multisig.PubKey (recursively consuming gas across all sub-keys, including
//     hybrid multisigs that combine ML-DSA-65 with eth_secp256k1 or secp256k1)
//   - all other key types (*ethsecp256k1.PubKey, *secp256k1.PubKey,
//     *ed25519.PubKey, etc.), delegated directly to bb-cosmos-evm's
//     evmante.SigVerificationGasConsumer so existing EVM and Cosmos key
//     handling remains unchanged.
func BitBadgesSigVerificationGasConsumer(
	meter storetypes.GasMeter, sig signing.SignatureV2, params authtypes.Params,
) error {
	switch pubkey := sig.PubKey.(type) {
	case *mldsa65.PubKey:
		meter.ConsumeGas(sigVerifyCostMlDsa65(params), "ante verify: ml_dsa_65")
		return nil

	case multisig.PubKey:
		multisignature, ok := sig.Data.(*signing.MultiSignatureData)
		if !ok {
			return fmt.Errorf("expected %T, got, %T", &signing.MultiSignatureData{}, sig.Data)
		}
		return consumeBitBadgesMultisigVerificationGas(meter, multisignature, pubkey, params, sig.Sequence)

	default:
		return evmante.SigVerificationGasConsumer(meter, sig, params)
	}
}

// consumeBitBadgesMultisigVerificationGas mirrors Cosmos SDK's
// ConsumeMultisignatureVerificationGas bounds checks while recursively
// dispatching each sub-signature through BitBadgesSigVerificationGasConsumer.
func consumeBitBadgesMultisigVerificationGas(
	meter storetypes.GasMeter, sig *signing.MultiSignatureData, pubkey multisig.PubKey,
	params authtypes.Params, accSeq uint64,
) error {
	if sig == nil || sig.BitArray == nil {
		return errorsmod.Wrap(errortypes.ErrInvalidRequest, "multisignature bit array is required")
	}

	size := sig.BitArray.Count()
	pubKeys := pubkey.GetPubKeys()
	// The bit array is attacker-controlled and reaches this gas consumer before
	// VerifyMultisignature runs its own checks, so bound it against the key set here.
	if len(pubKeys) != size {
		return fmt.Errorf("bit array size is incorrect, expecting: %d", len(pubKeys))
	}

	sigIndex := 0
	for i := 0; i < size; i++ {
		if !sig.BitArray.GetIndex(i) {
			continue
		}
		if sigIndex >= len(sig.Signatures) {
			return fmt.Errorf("signature size is incorrect %d", len(sig.Signatures))
		}
		sigV2 := signing.SignatureV2{
			PubKey:   pubKeys[i],
			Data:     sig.Signatures[sigIndex],
			Sequence: accSeq,
		}
		if err := BitBadgesSigVerificationGasConsumer(meter, sigV2, params); err != nil {
			return err
		}
		sigIndex++
	}

	return nil
}
