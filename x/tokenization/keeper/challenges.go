package keeper

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
)

const (
	// MaxMerkleProofLength limits the maximum depth of Merkle proofs.
	// A tree with depth 20 can support up to 2^20 = ~1 million leaves.
	MaxMerkleProofLength = types.MaxMerkleProofLength
)

// parseMLDSA65PubKey unpacks an ML-DSA-65 public key, delegating to an
// optional instance-scoped parser when configured on a test keeper copy.
func (k Keeper) parseMLDSA65PubKey(pubBytes []byte) (cmtmldsa65.PubKey, error) {
	if k.mldsa65PubKeyParser != nil {
		return k.mldsa65PubKeyParser(pubBytes)
	}
	return cmtmldsa65.NewPubKeyFromBytes(pubBytes)
}

// HandleMerkleChallenges processes merkle challenges for approval validation
// Returns (deterministicErrorMsg, numIncrements, error) where deterministicErrorMsg is a deterministic error string
func (k Keeper) HandleMerkleChallenges(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	transfer *types.Transfer,
	approval *types.CollectionApproval,
	transferMetadata TransferMetadata,
	simulation bool,
) (string, sdkmath.Uint, error) {
	creatorAddress := transferMetadata.InitiatedBy
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	numIncrements := sdkmath.NewUint(0)
	challenges := approval.ApprovalCriteria.MerkleChallenges
	merkleProofs := transfer.MerkleProofs

	if err := types.ValidateMerkleProofs(merkleProofs); err != nil {
		return err.Error(), numIncrements, err
	}

	// Sanity check to make sure the challenge tracker id is valid
	if approval.ApprovalCriteria != nil && approval.ApprovalCriteria.PredeterminedBalances != nil && approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod != nil && approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.ChallengeTrackerId != "" && approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.UseMerkleChallengeLeafIndex {
		hasMatchingChallenge := false
		for _, challenge := range challenges {
			if challenge.ChallengeTrackerId == approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.ChallengeTrackerId {
				hasMatchingChallenge = true
				break
			}
		}

		if !hasMatchingChallenge {
			detErrMsg := fmt.Sprintf("expected to calculate balances from challenge but no matching challenge for challenge tracker id %s", approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.ChallengeTrackerId)
			return detErrMsg, numIncrements, sdkerrors.Wrap(ErrNoMatchingChallengeForChallengeTrackerId, detErrMsg)
		}
	}

	collectionIdStr := collectionId.String()
	chainID := ctx.ChainID()
	orderCalcUsesLeafIndex := approval.ApprovalCriteria != nil &&
		approval.ApprovalCriteria.PredeterminedBalances != nil &&
		approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod != nil &&
		approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.UseMerkleChallengeLeafIndex
	orderCalcChallengeId := ""
	if orderCalcUsesLeafIndex {
		orderCalcChallengeId = approval.ApprovalCriteria.PredeterminedBalances.OrderCalculationMethod.ChallengeTrackerId
	}

	proofLengthsValidated := false
	for _, challenge := range challenges {
		if challenge == nil || challenge.Root == "" {
			detErrMsg := "challenge is nil or has empty root"
			return detErrMsg, numIncrements, sdkerrors.Wrap(types.ErrChallengeTrackerIdIsNil, detErrMsg)
		}

		// Early validation of proof length to prevent DoS attacks
		// This check must happen before processing any proofs to prevent gas consumption attacks
		if challenge.ExpectedProofLength.GT(sdkmath.NewUint(MaxMerkleProofLength)) {
			detErrMsg := fmt.Sprintf("expected proof length %s exceeds maximum allowed %d", challenge.ExpectedProofLength.String(), MaxMerkleProofLength)
			return detErrMsg, numIncrements, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}

		// Additional validation: check actual proof lengths before processing to prevent DoS
		if !proofLengthsValidated {
			for _, proof := range merkleProofs {
				if len(proof.Aunts) > MaxMerkleProofLength {
					detErrMsg := fmt.Sprintf("proof length %d exceeds maximum allowed %d", len(proof.Aunts), MaxMerkleProofLength)
					return detErrMsg, numIncrements, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
			proofLengthsValidated = true
		}

		challengeId := challenge.ChallengeTrackerId
		// ExpectedProofLength is already bounded by MaxMerkleProofLength (<= 63), so 2^depth fits in uint64.
		expectedProofLen := challenge.ExpectedProofLength.Uint64()
		expectedProofLenInt := int(expectedProofLen)
		leftmostLeafIndex := sdkmath.NewUint(uint64(1) << expectedProofLen)
		useLeafIndexForTransferOrder := orderCalcUsesLeafIndex && orderCalcChallengeId == challengeId
		hasValidSolution := false

		// Validate algorithm-specific leaf signer configuration once per challenge.
		// ML-DSA-65 public key unpacking is deferred lazily until a candidate proof passes
		// structural checks and is metered and cached once per challenge.
		var ethAddress ethcommon.Address
		switch challenge.LeafSignerAlgorithm {
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED:
			// Legacy behavior: optional ETH leafSigner.
			if challenge.LeafSigner != "" {
				ethAddress = ethcommon.HexToAddress(challenge.LeafSigner)
			}
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			if challenge.LeafSigner == "" {
				detErrMsg := "empty leaf signer for ETH secp256k1 leafSignerAlgorithm"
				return detErrMsg, numIncrements, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
			}
			ethAddress = ethcommon.HexToAddress(challenge.LeafSigner)
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			if challenge.LeafSigner == "" {
				detErrMsg := "empty leaf signer for ML-DSA-65 leafSignerAlgorithm"
				return detErrMsg, numIncrements, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
			}
		default:
			detErrMsg := fmt.Sprintf("unknown leaf signer algorithm: %d", challenge.LeafSignerAlgorithm)
			return detErrMsg, numIncrements, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}

		baseErrorStr := ""
		if challenge.UseCreatorAddressAsLeaf {
			baseErrorStr = "does not satisfy whitelist"
		} else {
			baseErrorStr = "invalid code / password"
		}

		// We check that 1 of N proofs is valid.
		var (
			detailedErrorStr string
			fatalDetErrMsg   string
			fatalErr         error
		)
		if challenge.LeafSigner == "" {
			hasValidSolution, detailedErrorStr, numIncrements, fatalDetErrMsg, fatalErr = k.handleMerkleNoSignerChallenge(
				ctx,
				collectionId,
				collectionIdStr,
				creatorAddress,
				approverAddress,
				approvalLevel,
				approval.ApprovalId,
				challenge,
				expectedProofLenInt,
				leftmostLeafIndex,
				useLeafIndexForTransferOrder,
				merkleProofs,
				simulation,
				numIncrements,
			)
		} else if challenge.LeafSignerAlgorithm == types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65 {
			hasValidSolution, detailedErrorStr, numIncrements, fatalDetErrMsg, fatalErr = k.handleMerkleMLDSA65SignerChallenge(
				ctx,
				collectionId,
				collectionIdStr,
				chainID,
				creatorAddress,
				approverAddress,
				approvalLevel,
				approval.ApprovalId,
				challenge,
				expectedProofLenInt,
				leftmostLeafIndex,
				useLeafIndexForTransferOrder,
				merkleProofs,
				simulation,
				numIncrements,
			)
		} else {
			hasValidSolution, detailedErrorStr, numIncrements, fatalDetErrMsg, fatalErr = k.handleMerkleETHSignerChallenge(
				ctx,
				collectionId,
				collectionIdStr,
				chainID,
				creatorAddress,
				approverAddress,
				approvalLevel,
				approval.ApprovalId,
				challenge,
				ethAddress,
				expectedProofLenInt,
				leftmostLeafIndex,
				useLeafIndexForTransferOrder,
				merkleProofs,
				simulation,
				numIncrements,
			)
		}
		if fatalErr != nil {
			return fatalDetErrMsg, numIncrements, fatalErr
		}

		if !hasValidSolution {
			detErrMsg := fmt.Sprintf("%s - %s", baseErrorStr, detailedErrorStr)
			return detErrMsg, numIncrements, sdkerrors.Wrap(ErrNoValidSolutionForChallenge, detErrMsg)
		}
	}

	return "", numIncrements, nil
}

// checkAndRecordMerkleLeafUse checks and increments the per-leaf usage tracker when
// MaxUsesPerLeaf > 0. Must only be called serially on the main goroutine.
func (k Keeper) checkAndRecordMerkleLeafUse(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	creatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challengeId string,
	maxUsesPerLeaf sdkmath.Uint,
	leafIndex sdkmath.Uint,
	leftmostLeafIndex sdkmath.Uint,
	simulation bool,
) (detailedErrStr string, fatalDetErrMsg string, fatalErr error, ok bool) {
	if maxUsesPerLeaf.IsNil() || !maxUsesPerLeaf.GT(sdkmath.NewUint(0)) {
		return "", "", nil, true
	}

	leafOffset := leafIndex.Sub(leftmostLeafIndex)
	numUsed, err := k.GetChallengeTrackerFromStore(ctx, collectionId, approverAddress, approvalLevel, approvalId, challengeId, leafOffset)
	if err != nil {
		return "error getting num processed", "", nil, false
	}
	numUsed = numUsed.Add(sdkmath.NewUint(1))

	if numUsed.GT(maxUsesPerLeaf) {
		return "exceeded max number of uses", "", nil, false
	}

	// Increment the number of uses in store if we are doing it for real
	if !simulation {
		newNumUsed, err := k.IncrementChallengeTrackerInStore(ctx, collectionId, approverAddress, approvalLevel, approvalId, challengeId, leafOffset)
		if err != nil {
			return "", "failed to increment challenge tracker", sdkerrors.Wrap(err, "failed to increment challenge tracker"), false
		}

		// Currently added for indexer, but note that it is planned to be deprecated
		ctx.EventManager().EmitEvent(
			sdk.NewEvent("challenge"+fmt.Sprint(approvalId)+fmt.Sprint(challengeId)+fmt.Sprint(leafIndex)+fmt.Sprint(approverAddress)+fmt.Sprint(approvalLevel)+fmt.Sprint(newNumUsed),
				sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
				sdk.NewAttribute("creator", creatorAddress),
				sdk.NewAttribute("collectionId", collectionIdStr),
				sdk.NewAttribute("challengeTrackerId", fmt.Sprint(challengeId)),
				sdk.NewAttribute("approvalId", fmt.Sprint(approvalId)),
				sdk.NewAttribute("leafIndex", fmt.Sprint(leafOffset)),
				sdk.NewAttribute("approverAddress", fmt.Sprint(approverAddress)),
				sdk.NewAttribute("approvalLevel", fmt.Sprint(approvalLevel)),
				sdk.NewAttribute("numUsed", fmt.Sprint(newNumUsed)),
			),
		)
	}

	return "", "", nil, true
}

// HandleETHSignatureChallenges processes ETH signature challenges for approval validation
// Returns (deterministicErrorMsg, error) where deterministicErrorMsg is a deterministic error string
func (k Keeper) HandleETHSignatureChallenges(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	transfer *types.Transfer,
	approval *types.CollectionApproval,
	transferMetadata TransferMetadata,
	getTransferDigest func(sdk.Context) (string, error),
) (string, error) {
	initiatorAddress := transferMetadata.InitiatedBy
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	challenges := approval.ApprovalCriteria.EthSignatureChallenges
	ethSignatureProofs := transfer.EthSignatureProofs
	if err := types.ValidateETHSignatureProofs(ethSignatureProofs); err != nil {
		return err.Error(), err
	}

	collectionIdStr := collectionId.String()
	chainID := ctx.ChainID()

	for _, challenge := range challenges {
		if challenge == nil || challenge.Signer == "" {
			detErrMsg := "challenge is nil or has empty signer"
			return detErrMsg, sdkerrors.Wrap(types.ErrChallengeTrackerIdIsNil, detErrMsg)
		}

		signerAddress := challenge.Signer
		hasValidSolution := false

		var transferDigest string
		if challenge.BindTransferPayload {
			if getTransferDigest == nil {
				detErrMsg := "transfer digest provider is nil for payload-bound ETH signature challenge"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			var err error
			transferDigest, err = getTransferDigest(ctx)
			if err != nil {
				detErrMsg := fmt.Sprintf("failed to compute transfer digest: %s", err.Error())
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
		}

		switch challenge.Algorithm {
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			ethAddress := ethcommon.HexToAddress(signerAddress)
			hasValidSolution = k.handleETHSecp256k1Challenge(
				ctx,
				collectionId,
				collectionIdStr,
				chainID,
				initiatorAddress,
				approverAddress,
				approvalLevel,
				approval.ApprovalId,
				challenge,
				ethAddress,
				transferDigest,
				ethSignatureProofs,
			)
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			// ML-DSA-65 public key unpacking is deferred lazily until a candidate proof passes
			// structural checks and is metered and cached once per challenge.
			var (
				detErrMsg string
				err       error
			)
			hasValidSolution, detErrMsg, err = k.handleETHMLDSA65Challenge(
				ctx,
				collectionId,
				collectionIdStr,
				chainID,
				initiatorAddress,
				approverAddress,
				approvalLevel,
				approval.ApprovalId,
				challenge,
				transferDigest,
				ethSignatureProofs,
			)
			if err != nil {
				return detErrMsg, err
			}
		default:
			detErrMsg := fmt.Sprintf("unknown signature algorithm: %d", challenge.Algorithm)
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}

		if !hasValidSolution {
			detErrMsg := "invalid ETH signature - signature not provided or already used"
			return detErrMsg, sdkerrors.Wrap(ErrNoValidSolutionForChallenge, detErrMsg)
		}
	}

	return "", nil
}

// checkAndRecordETHSignatureUse enforces single-use nonce tracking in the KVStore
// and emits the challenge event. Must only be called serially on the main goroutine.
func (k Keeper) checkAndRecordETHSignatureUse(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	initiatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challengeId string,
	bindTransferPayload bool,
	transferDigest string,
	proof *types.ETHSignatureProof,
) bool {
	// Usage is tracked per nonce: the signed message binds the nonce to this exact
	// (initiator, collection, approver, level, approval, challenge[, transferDigest]) context, so a valid
	// signature for a nonce is one use regardless of how the signature bytes are encoded.
	signatureKey := ConstructETHSignatureTrackerKey(collectionId, approverAddress, approvalLevel, approvalId, challengeId, proof.Nonce)
	numUsed, exists := k.GetETHSignatureTrackerFromStore(ctx, signatureKey)
	if !exists {
		numUsed = zeroUint
	}

	// Each signature can only be used once
	if !isUintZero(numUsed) {
		return false
	}

	// Increment the usage count
	newNumUsed, err := k.IncrementETHSignatureTrackerInStore(ctx, signatureKey)
	if err != nil {
		return false
	}

	// Hash oversized signatures (e.g. 6.6KB ML-DSA-65 hex) before embedding in event type/attributes.
	eventSig := proof.Signature
	if len(eventSig) > 200 {
		eventSig = fmt.Sprintf("%x", sha256.Sum256([]byte(proof.Signature)))
	}

	newNumUsedStr := newNumUsed.String()
	eventAttrs := make([]sdk.Attribute, 0, 11)
	eventAttrs = append(eventAttrs,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute("creator", initiatorAddress),
		sdk.NewAttribute("initiator", initiatorAddress),
		sdk.NewAttribute("collectionId", collectionIdStr),
		sdk.NewAttribute("challengeTrackerId", challengeId),
		sdk.NewAttribute("approvalId", approvalId),
		sdk.NewAttribute("signature", eventSig),
		sdk.NewAttribute("approverAddress", approverAddress),
		sdk.NewAttribute("approvalLevel", approvalLevel),
		sdk.NewAttribute("numUsed", newNumUsedStr),
	)
	if bindTransferPayload {
		eventAttrs = append(eventAttrs, sdk.NewAttribute("transferDigest", transferDigest))
	}

	// Currently added for indexer, but note that it is planned to be deprecated
	ctx.EventManager().EmitEvent(
		sdk.NewEvent("ethSignatureChallenge"+approvalId+challengeId+eventSig+approverAddress+approvalLevel+newNumUsedStr,
			eventAttrs...,
		),
	)

	return true
}

// CheckMerklePath verifies a Merkle proof for a given leaf value against an expected root.
//
// SECURITY NOTE - Second-Preimage Attack Mitigation:
// This implementation uses SHA256 for both leaf nodes (sha256(leaf)) and internal nodes
// (sha256(left || right)) without explicit domain separation between node types.
// This is a known pattern that could be vulnerable to second-preimage attacks where an
// attacker constructs a fake proof by interpreting internal nodes as leaves or vice versa.
//
// MITIGATION: The ExpectedProofLength enforcement in HandleMerkleChallenges (line 92)
// ensures that proof length must exactly match the expected depth. This prevents attackers
// from constructing shorter proofs that would be necessary to exploit the lack of domain
// separation. With strict proof length enforcement, an attacker cannot truncate or extend
// a valid proof to create a collision.
//
// The caller MUST enforce ExpectedProofLength before calling this function.
func CheckMerklePath(ctx sdk.Context, leaf string, expectedRoot string, aunts []*types.MerklePathItem) error {
	if ctx.GasMeter() != nil {
		ctx.GasMeter().ConsumeGas(types.MerklePathBaseGas, "merkle path leaf hash")
	}
	currHash := sha256.Sum256([]byte(leaf))

	var (
		combined [64]byte
		auntHex  [types.MerkleAuntHexLength]byte
	)
	for _, aunt := range aunts {
		if aunt == nil {
			return sdkerrors.Wrap(types.ErrInvalidRequest, "merkle path aunt is nil")
		}
		if ctx.GasMeter() != nil {
			ctx.GasMeter().ConsumeGas(types.MerklePathStepGas, "merkle path step")
		}
		if len(aunt.Aunt) != types.MerkleAuntHexLength {
			return sdkerrors.Wrapf(ErrDecodingHexString, "invalid aunt hex length %d (expected %d)", len(aunt.Aunt), types.MerkleAuntHexLength)
		}
		copy(auntHex[:], aunt.Aunt)
		var dst []byte
		if aunt.OnRight {
			copy(combined[:32], currHash[:])
			dst = combined[32:]
		} else {
			dst = combined[:32]
			copy(combined[32:], currHash[:])
		}
		if _, err := hex.Decode(dst, auntHex[:]); err != nil {
			return sdkerrors.Wrapf(ErrDecodingHexString, "error decoding aunt %s", aunt.Aunt)
		}
		currHash = sha256.Sum256(combined[:])
	}

	var hexCurrHash [64]byte
	hex.Encode(hexCurrHash[:], currHash[:])
	matchesRoot := len(expectedRoot) == 64
	if matchesRoot {
		for i := 0; i < 64; i++ {
			if hexCurrHash[i] != expectedRoot[i] {
				matchesRoot = false
				break
			}
		}
	}
	if !matchesRoot {
		return sdkerrors.Wrapf(ErrRootHashInvalid, "expected root %s, got %s", expectedRoot, string(hexCurrHash[:]))
	}

	return nil
}

func GetLeafIndex(aunts []*types.MerklePathItem) sdkmath.Uint {
	// Fast zero-loop-allocation path when the shifted leaf index fits in uint64
	// (starting from 1, at most 62 left shifts keep the result <= 2^63 - 1).
	if len(aunts) <= 62 {
		var leafIdx uint64 = 1
		for i := len(aunts) - 1; i >= 0; i-- {
			aunt := aunts[i]
			if aunt == nil {
				continue
			}
			if aunt.OnRight {
				leafIdx <<= 1
			} else {
				leafIdx = (leafIdx << 1) | 1
			}
		}
		return sdkmath.NewUint(leafIdx)
	}

	leafIndex := sdkmath.NewUint(1)
	// iterate through msg.WhitelistProof.Aunts backwards
	for i := len(aunts) - 1; i >= 0; i-- {
		aunt := aunts[i]
		if aunt == nil {
			continue
		}
		onRight := aunt.OnRight

		if onRight {
			leafIndex = leafIndex.Mul(sdkmath.NewUint(2))
		} else {
			leafIndex = leafIndex.Mul(sdkmath.NewUint(2)).Add(sdkmath.NewUint(1))
		}
	}

	return leafIndex
}
