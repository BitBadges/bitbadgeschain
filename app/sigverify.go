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

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

const (
	// MinSigVerifyCostMlDsa65 is the calibrated minimum gas cost for ML-DSA-65
	// signature verification during ante handling.
	MinSigVerifyCostMlDsa65 = appparams.MinSigVerifyCostMlDsa65

	// maxMultisigDepth bounds nested multisignature recursion depth during ante
	// gas metering (depth 1 is a top-level multisig, up to 4 nested frames).
	maxMultisigDepth = 4

	// multisigFrameGas is consumed once per multisignature container frame
	// entered during recursive ante gas metering.
	multisigFrameGas uint64 = 100
)

var _ authante.SignatureVerificationGasConsumer = BitBadgesSigVerificationGasConsumer

// sigVerifyCostMlDsa65 returns the effective x/auth ML-DSA-65 signature
// verification gas cost, enforcing the calibrated MinSigVerifyCostMlDsa65 floor
// when stored params are unset (0) or below the BitBadges calibration floor.
func sigVerifyCostMlDsa65(params authtypes.Params) uint64 {
	if params.SigVerifyCostMlDsa65 >= MinSigVerifyCostMlDsa65 {
		return params.SigVerifyCostMlDsa65
	}
	return MinSigVerifyCostMlDsa65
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
	return bitBadgesSigVerificationGasConsumer(meter, sig, params, 0)
}

func bitBadgesSigVerificationGasConsumer(
	meter storetypes.GasMeter, sig signing.SignatureV2, params authtypes.Params, depth int,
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
		return consumeBitBadgesMultisigVerificationGas(meter, multisignature, pubkey, params, sig.Sequence, depth)

	default:
		return evmante.SigVerificationGasConsumer(meter, sig, params)
	}
}

// consumeBitBadgesMultisigVerificationGas mirrors Cosmos SDK's
// ConsumeMultisignatureVerificationGas bounds checks while recursively
// dispatching each sub-signature through bitBadgesSigVerificationGasConsumer,
// metering each multisig container frame, bounding recursion depth, and
// rejecting trailing unconsumed signatures.
func consumeBitBadgesMultisigVerificationGas(
	meter storetypes.GasMeter, sig *signing.MultiSignatureData, pubkey multisig.PubKey,
	params authtypes.Params, accSeq uint64, depth int,
) error {
	nextDepth := depth + 1
	meter.ConsumeGas(multisigFrameGas, "ante verify: multisig frame")
	if nextDepth > maxMultisigDepth {
		return errorsmod.Wrapf(
			errortypes.ErrInvalidRequest,
			"multisignature nesting depth %d exceeds maximum of %d",
			nextDepth,
			maxMultisigDepth,
		)
	}

	if sig == nil || sig.BitArray == nil {
		return errorsmod.Wrap(errortypes.ErrInvalidRequest, "multisignature bit array is required")
	}

	size := sig.BitArray.Count()
	pubKeys := pubkey.GetPubKeys()
	// Bound the bit array against the key set before VerifyMultisignature runs.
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
		if err := bitBadgesSigVerificationGasConsumer(meter, sigV2, params, nextDepth); err != nil {
			return err
		}
		sigIndex++
	}

	if sigIndex != len(sig.Signatures) {
		return errorsmod.Wrapf(
			errortypes.ErrInvalidRequest,
			"signature size is incorrect: expected %d, got %d",
			sigIndex,
			len(sig.Signatures),
		)
	}

	return nil
}
