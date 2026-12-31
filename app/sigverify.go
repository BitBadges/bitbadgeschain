package app

import (
	"fmt"
	"slices"

	errorsmod "cosmossdk.io/errors"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	"github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	errortypes "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authante "github.com/cosmos/cosmos-sdk/x/auth/ante"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	sdkvesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	evmante "github.com/cosmos/evm/ante"
	cosmosante "github.com/cosmos/evm/ante/cosmos"
	evmantefee "github.com/cosmos/evm/ante/evm"
	anteinterfaces "github.com/cosmos/evm/ante/interfaces"
	antetypes "github.com/cosmos/evm/ante/types"
	evmethsecp256k1 "github.com/cosmos/evm/crypto/ethsecp256k1"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ibcante "github.com/lfdt-ibc/ibc-go/v11/modules/core/ante"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	bbcodec "github.com/bitbadges/bitbadgeschain/encoding/codec"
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

	// simSecp256k1SigSize is the 64-byte placeholder signature size assumed by
	// Cosmos SDK's ConsumeGasForTxSizeDecorator during simulation.
	simSecp256k1SigSize = 64
)

var _ authante.SignatureVerificationGasConsumer = BitBadgesSigVerificationGasConsumer

// NewBitBadgesAnteHandler constructs the chain AnteHandler, routing Ethereum
// transactions through cosmos/evm's mono EVM ante handler while adding
// BitBadges-specific pubkey validation and ML-DSA-65 simulation gas accuracy
// decorators to the Cosmos SDK transaction ante chain.
func NewBitBadgesAnteHandler(options evmante.HandlerOptions) sdk.AnteHandler {
	bbcodec.RegisterMultisigEthSecp256k1()

	evmFallback := evmante.NewAnteHandler(options)
	extensionOptionsEthereumTx := "/" + proto.MessageName(&evmtypes.ExtensionOptionsEthereumTx{})
	extensionOptionsDynamicFeeTx := "/" + proto.MessageName(&antetypes.ExtensionOptionDynamicFeeTx{})

	return func(ctx sdk.Context, tx sdk.Tx, sim bool) (sdk.Context, error) {
		if err := validateEthTxPayloads(tx); err != nil {
			return ctx, err
		}

		if txWithExtensions, ok := tx.(authante.HasExtensionOptionsTx); ok {
			if opts := txWithExtensions.GetExtensionOptions(); len(opts) > 0 {
				switch opts[0].GetTypeUrl() {
				case extensionOptionsEthereumTx:
					return evmFallback(ctx, tx, sim)
				case extensionOptionsDynamicFeeTx:
					return newBitBadgesCosmosAnteHandler(ctx, options)(ctx, tx, sim)
				default:
					return evmFallback(ctx, tx, sim)
				}
			}
		}

		return newBitBadgesCosmosAnteHandler(ctx, options)(ctx, tx, sim)
	}
}

// newBitBadgesCosmosAnteHandler builds the Cosmos SDK ante decorator chain
// matching cosmos/evm's default Cosmos chain, inserting ML-DSA-65 simulation
// tx-size gas adjustment after ConsumeGasForTxSizeDecorator and structural
// pubkey validation prior to SetPubKeyDecorator.
func newBitBadgesCosmosAnteHandler(ctx sdk.Context, options evmante.HandlerOptions) sdk.AnteHandler {
	feemarketParams := options.FeeMarketKeeper.GetParams(ctx)
	var txFeeChecker authante.TxFeeChecker
	if options.DynamicFeeChecker {
		txFeeChecker = evmantefee.NewDynamicFeeChecker(&feemarketParams)
	}

	return sdk.ChainAnteDecorators(
		cosmosante.NewRejectMessagesDecorator(),
		cosmosante.NewAuthzLimiterDecorator(
			sdk.MsgTypeURL(&evmtypes.MsgEthereumTx{}),
			sdk.MsgTypeURL(&sdkvesting.MsgCreateVestingAccount{}),
		),
		authante.NewSetUpContextDecorator(),
		authante.NewExtensionOptionsDecorator(options.ExtensionOptionChecker),
		authante.NewValidateBasicDecorator(),
		authante.NewTxTimeoutHeightDecorator(),
		authante.NewValidateMemoDecorator(options.AccountKeeper),
		cosmosante.NewMinGasPriceDecorator(&feemarketParams),
		authante.NewConsumeGasForTxSizeDecorator(options.AccountKeeper),
		NewMLDSA65SimulateTxSizeGasDecorator(options.AccountKeeper),
		authante.NewDeductFeeDecorator(options.AccountKeeper, options.BankKeeper, options.FeegrantKeeper, txFeeChecker),
		NewValidatePubKeyDecorator(),
		authante.NewSetPubKeyDecorator(options.AccountKeeper),
		authante.NewValidateSigCountDecorator(options.AccountKeeper),
		authante.NewSigGasConsumeDecorator(options.AccountKeeper, options.SigGasConsumer),
		authante.NewSigVerificationDecorator(options.AccountKeeper, options.SignModeHandler),
		authante.NewIncrementSequenceDecorator(options.AccountKeeper),
		ibcante.NewRedundantRelayDecorator(options.IBCKeeper),
	)
}

// ValidatePubKeyDecorator enforces the chain's supported account public key
// allowlist (ml_dsa_65, eth_secp256k1, secp256k1, and multisigs composed
// recursively of those types) and performs lightweight structural validation
// on all non-nil public keys attached to a transaction prior to
// SetPubKeyDecorator so unsupported or malformed keys return ErrInvalidPubKey
// cleanly instead of panicking in Address().
type ValidatePubKeyDecorator struct{}

func NewValidatePubKeyDecorator() ValidatePubKeyDecorator {
	return ValidatePubKeyDecorator{}
}

func (ValidatePubKeyDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if _, ok := tx.(authsigning.SigVerifiableTx); !ok {
		return ctx, errorsmod.Wrap(errortypes.ErrTxDecode, "invalid tx type")
	}

	if err := validateTxPubKeys(tx); err != nil {
		return ctx, err
	}

	return next(ctx, tx, simulate)
}

// validateTxPubKeys validates all non-nil public keys attached to a
// SigVerifiableTx against the chain's supported account pubkey allowlist and
// length invariants. Non-SigVerifiableTx transactions and nil pubkeys (such as
// EVM transactions or repeat Cosmos transactions without inline pubkeys) are
// skipped.
func validateTxPubKeys(tx sdk.Tx) error {
	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return nil
	}

	pubkeys, err := sigTx.GetPubKeys()
	if err != nil {
		return err
	}

	for i, pk := range pubkeys {
		if pk == nil {
			continue
		}
		if err := validateAntePubKey(pk, 0); err != nil {
			return errorsmod.Wrapf(errortypes.ErrInvalidPubKey, "signer %d: %s", i, err.Error())
		}
	}

	return nil
}

func validateAntePubKey(pk cryptotypes.PubKey, depth int) error {
	if pk == nil {
		return fmt.Errorf("pubkey is nil")
	}

	switch k := pk.(type) {
	case *mldsa65.PubKey:
		if len(k.Key) != cmtmldsa65.PubKeySize {
			return fmt.Errorf("invalid ml_dsa_65 pubkey length: got %d, expected %d", len(k.Key), cmtmldsa65.PubKeySize)
		}
		return nil

	case *evmethsecp256k1.PubKey:
		if len(k.Key) != evmethsecp256k1.PubKeySize {
			return fmt.Errorf("invalid eth_secp256k1 pubkey length: got %d, expected %d", len(k.Key), evmethsecp256k1.PubKeySize)
		}
		return nil

	case *secp256k1.PubKey:
		if len(k.Key) != secp256k1.PubKeySize {
			return fmt.Errorf("invalid secp256k1 pubkey length: got %d, expected %d", len(k.Key), secp256k1.PubKeySize)
		}
		return nil

	case multisig.PubKey:
		nextDepth := depth + 1
		if nextDepth > maxMultisigDepth {
			return fmt.Errorf("multisig pubkey nesting depth %d exceeds maximum of %d", nextDepth, maxMultisigDepth)
		}
		if legacy, ok := pk.(*kmultisig.LegacyAminoPubKey); ok {
			if len(legacy.PubKeys) == 0 {
				return fmt.Errorf("multisig pubkey must contain at least one subkey")
			}
			if legacy.Threshold == 0 || int(legacy.Threshold) > len(legacy.PubKeys) {
				return fmt.Errorf("invalid multisig threshold %d for %d pubkeys", legacy.Threshold, len(legacy.PubKeys))
			}
			for idx, anyPK := range legacy.PubKeys {
				if anyPK == nil {
					return fmt.Errorf("multisig subkey %d: pubkey is nil", idx)
				}
				sub, ok := anyPK.GetCachedValue().(cryptotypes.PubKey)
				if !ok || sub == nil {
					return fmt.Errorf("multisig subkey %d: pubkey is nil or not unpacked", idx)
				}
				if err := validateAntePubKey(sub, nextDepth); err != nil {
					return fmt.Errorf("multisig subkey %d: %w", idx, err)
				}
			}
			return nil
		}
		subkeys := k.GetPubKeys()
		if len(subkeys) == 0 {
			return fmt.Errorf("multisig pubkey must contain at least one subkey")
		}
		for idx, sub := range subkeys {
			if err := validateAntePubKey(sub, nextDepth); err != nil {
				return fmt.Errorf("multisig subkey %d: %w", idx, err)
			}
		}
		return nil

	default:
		return fmt.Errorf("unsupported pubkey type: %T", pk)
	}
}

// MLDSA65SimulateTxSizeGasDecorator runs exclusively in simulate mode right
// after ConsumeGasForTxSizeDecorator. Because ConsumeGasForTxSizeDecorator
// estimates missing signatures using a 64-byte secp256k1 placeholder, ML-DSA-65
// signatures (3,309 bytes) would otherwise be underestimated by 32,450+ gas per
// signer under --gas auto.
type MLDSA65SimulateTxSizeGasDecorator struct {
	ak anteinterfaces.AccountKeeper
}

func NewMLDSA65SimulateTxSizeGasDecorator(ak anteinterfaces.AccountKeeper) MLDSA65SimulateTxSizeGasDecorator {
	return MLDSA65SimulateTxSizeGasDecorator{ak: ak}
}

func (d MLDSA65SimulateTxSizeGasDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if !simulate {
		return next(ctx, tx, simulate)
	}

	sigTx, ok := tx.(authsigning.SigVerifiableTx)
	if !ok {
		return ctx, errorsmod.Wrap(errortypes.ErrTxDecode, "invalid tx type")
	}

	sigs, err := sigTx.GetSignaturesV2()
	if err != nil {
		return ctx, err
	}
	signers, err := sigTx.GetSigners()
	if err != nil {
		return ctx, err
	}

	params := d.ak.GetParams(ctx)
	extraBytesPerSig := uint64(cmtmldsa65.SignatureSize - simSecp256k1SigSize)

	for i, signer := range signers {
		var sigData signing.SignatureData
		var txPubKey cryptotypes.PubKey
		if i < len(sigs) {
			sigData = sigs[i].Data
			txPubKey = sigs[i].PubKey
			if !isIncompleteSignatureData(sigData) {
				continue
			}
		}

		var pubKey cryptotypes.PubKey
		if acc := d.ak.GetAccount(ctx, signer); acc != nil && acc.GetPubKey() != nil {
			pubKey = acc.GetPubKey()
		} else {
			pubKey = txPubKey
		}
		if pubKey == nil {
			continue
		}

		mlDsaCount := countIncompleteMLDSA65Signers(pubKey, sigData, 0)
		if mlDsaCount > 0 {
			extraGas := uint64(mlDsaCount) * extraBytesPerSig * params.TxSizeCostPerByte
			ctx.GasMeter().ConsumeGas(extraGas, "txSize: ml_dsa_65 simulate")
		}
	}

	return next(ctx, tx, simulate)
}

func isIncompleteSignatureData(data signing.SignatureData) bool {
	if data == nil {
		return true
	}
	switch d := data.(type) {
	case *signing.SingleSignatureData:
		return len(d.Signature) == 0
	case *signing.MultiSignatureData:
		if len(d.Signatures) == 0 {
			return true
		}
		return slices.ContainsFunc(d.Signatures, isIncompleteSignatureData)
	default:
		return false
	}
}

func countIncompleteMLDSA65Signers(pk cryptotypes.PubKey, sigData signing.SignatureData, depth int) int {
	if pk == nil || depth > maxMultisigDepth {
		return 0
	}

	switch k := pk.(type) {
	case *mldsa65.PubKey:
		if isIncompleteSignatureData(sigData) {
			return 1
		}
		return 0

	case multisig.PubKey:
		if depth >= maxMultisigDepth {
			return 0
		}
		var subkeys []cryptotypes.PubKey
		if legacy, ok := pk.(*kmultisig.LegacyAminoPubKey); ok {
			subkeys = make([]cryptotypes.PubKey, 0, len(legacy.PubKeys))
			for _, anyPK := range legacy.PubKeys {
				if anyPK == nil {
					return 0
				}
				sub, ok := anyPK.GetCachedValue().(cryptotypes.PubKey)
				if !ok || sub == nil {
					return 0
				}
				subkeys = append(subkeys, sub)
			}
		} else {
			subkeys = k.GetPubKeys()
		}
		if multiSig, ok := sigData.(*signing.MultiSignatureData); ok && multiSig != nil &&
			multiSig.BitArray != nil && multiSig.BitArray.Count() == len(subkeys) {
			hasSetBits := false
			for idx := 0; idx < len(subkeys); idx++ {
				if multiSig.BitArray.GetIndex(idx) {
					hasSetBits = true
					break
				}
			}
			if hasSetBits {
				total := 0
				sigIdx := 0
				for idx, sub := range subkeys {
					if !multiSig.BitArray.GetIndex(idx) {
						continue
					}
					var subSig signing.SignatureData
					if sigIdx < len(multiSig.Signatures) {
						subSig = multiSig.Signatures[sigIdx]
					}
					sigIdx++
					total += countIncompleteMLDSA65Signers(sub, subSig, depth+1)
				}
				return total
			}
		}

		total := 0
		for _, sub := range subkeys {
			total += countIncompleteMLDSA65Signers(sub, nil, depth+1)
		}
		if legacy, ok := pk.(*kmultisig.LegacyAminoPubKey); ok && legacy.Threshold > 0 && total > int(legacy.Threshold) {
			total = int(legacy.Threshold)
		}
		return total

	default:
		return 0
	}
}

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
