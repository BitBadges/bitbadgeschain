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
	"github.com/storyicon/sigverify"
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
		root := challenge.Root
		// ExpectedProofLength is already bounded by MaxMerkleProofLength (<= 63), so 2^depth fits in uint64.
		expectedProofLen := challenge.ExpectedProofLength.Uint64()
		expectedProofLenInt := int(expectedProofLen)
		leftmostLeafIndex := sdkmath.NewUint(uint64(1) << expectedProofLen)
		useLeafIndexForTransferOrder := orderCalcUsesLeafIndex && orderCalcChallengeId == challengeId
		hasValidSolution := false

		// Validate algorithm-specific leaf signer configuration once per challenge.
		// ML-DSA-65 public key unpacking is deferred lazily until a candidate proof passes
		// structural checks and is metered and cached once per challenge.
		var (
			ethAddress            ethcommon.Address
			mldsaLeafPubKey       cmtmldsa65.PubKey
			mldsaLeafPubKeyParsed bool
		)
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

		// We check that 1 of N proofs is valid
		detailedErrorStr := ""
		for _, proof := range merkleProofs {
			detailedErrorStr = ""
			if root != "" {
				// Must be proper length to avoid preimage attacks
				if len(proof.Aunts) != expectedProofLenInt {
					detailedErrorStr = "invalid proof length"
					continue
				}

				// Use local variable to avoid mutating the original transfer object
				leafValue := proof.Leaf
				if challenge.UseCreatorAddressAsLeaf {
					leafValue = creatorAddress
				}

				if leafValue == "" {
					detailedErrorStr = "empty leaf"
					continue
				}

				if challenge.LeafSigner != "" {
					leafSignature := proof.LeafSignature

					switch challenge.LeafSignerAlgorithm {
					case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED:
						if len(leafSignature) > types.MaxETHSecp256k1SignatureHexLength {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
						leafSignatureString := leafValue + "-" + creatorAddress
						ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
						isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(
							ethAddress,
							[]byte(leafSignatureString),
							leafSignature,
						)
						if !isValid || err != nil {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
					case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
						if len(leafSignature) > types.MaxETHSecp256k1SignatureHexLength {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
						leafSignatureString := types.MerkleLeafSignatureMessage(
							chainID,
							leafValue,
							creatorAddress,
							collectionIdStr,
							approverAddress,
							approvalLevel,
							approval.ApprovalId,
							challengeId,
						)
						ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
						isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(
							ethAddress,
							[]byte(leafSignatureString),
							leafSignature,
						)
						if !isValid || err != nil {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
					case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
						if !types.HasMLDSA65SignatureHexLength(leafSignature) {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
						ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 leaf signature hex decode")
						sigBytes, err := types.DecodeMLDSA65SignatureHex(leafSignature)
						if err != nil {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
						if !mldsaLeafPubKeyParsed {
							ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
							pubBytes, err := types.ValidateMLDSA65PublicKeyHex(challenge.LeafSigner)
							if err != nil {
								detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
								return detErrMsg, numIncrements, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
							}
							parsed, err := k.parseMLDSA65PubKey(pubBytes)
							if err != nil {
								detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
								return detErrMsg, numIncrements, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
							}
							mldsaLeafPubKey = parsed
							mldsaLeafPubKeyParsed = true
						}
						leafSignatureString := types.MerkleLeafSignatureMessage(
							chainID,
							leafValue,
							creatorAddress,
							collectionIdStr,
							approverAddress,
							approvalLevel,
							approval.ApprovalId,
							challengeId,
						)
						ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 leaf signature verify")
						if !mldsaLeafPubKey.VerifySignature([]byte(leafSignatureString), sigBytes) {
							detailedErrorStr = "invalid leaf signature"
							continue
						}
					}
				}

				// Get leftmost leaf index for layer === challenge.ExpectedProofLength
				leafIndex := GetLeafIndex(proof.Aunts)

				if useLeafIndexForTransferOrder {
					// Prevent underflow: ensure leafIndex >= leftmostLeafIndex
					// If leafIndex < leftmostLeafIndex, the proof is invalid for predetermined balance calculation
					if leafIndex.LT(leftmostLeafIndex) {
						detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
						return detErrMsg, numIncrements, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					numIncrements = leafIndex.Sub(leftmostLeafIndex)
				}

				err := CheckMerklePath(ctx, leafValue, root, proof.Aunts)
				if err != nil {
					detailedErrorStr = ""
					continue
				}

				// If there is a max uses per leaf, we need to check it has not exceeded the treshold uses
				if !challenge.MaxUsesPerLeaf.IsNil() && challenge.MaxUsesPerLeaf.GT(sdkmath.NewUint(0)) {
					leafOffset := leafIndex.Sub(leftmostLeafIndex)
					numUsed, err := k.GetChallengeTrackerFromStore(ctx, collectionId, approverAddress, approvalLevel, approval.ApprovalId, challengeId, leafOffset)
					if err != nil {
						detailedErrorStr = "error getting num processed"
						continue
					}
					numUsed = numUsed.Add(sdkmath.NewUint(1))

					maxUses := challenge.MaxUsesPerLeaf
					if numUsed.GT(maxUses) {
						detailedErrorStr = "exceeded max number of uses"
						continue
					}

					// Increment the number of uses in store if we are doing it for real
					if !simulation {
						newNumUsed, err := k.IncrementChallengeTrackerInStore(ctx, collectionId, approverAddress, approvalLevel, approval.ApprovalId, challengeId, leafOffset)
						if err != nil {
							detErrMsg := "failed to increment challenge tracker"
							return detErrMsg, numIncrements, sdkerrors.Wrap(err, detErrMsg)
						}

						// Currently added for indexer, but note that it is planned to be deprecated
						ctx.EventManager().EmitEvent(
							sdk.NewEvent("challenge"+fmt.Sprint(approval.ApprovalId)+fmt.Sprint(challengeId)+fmt.Sprint(leafIndex)+fmt.Sprint(approverAddress)+fmt.Sprint(approvalLevel)+fmt.Sprint(newNumUsed),
								sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
								sdk.NewAttribute("creator", creatorAddress),
								sdk.NewAttribute("collectionId", collectionIdStr),
								sdk.NewAttribute("challengeTrackerId", fmt.Sprint(challengeId)),
								sdk.NewAttribute("approvalId", fmt.Sprint(approval.ApprovalId)),
								sdk.NewAttribute("leafIndex", fmt.Sprint(leafOffset)),
								sdk.NewAttribute("approverAddress", fmt.Sprint(approverAddress)),
								sdk.NewAttribute("approvalLevel", fmt.Sprint(approvalLevel)),
								sdk.NewAttribute("numUsed", fmt.Sprint(newNumUsed)),
							),
						)
					}
				}

				hasValidSolution = true
				break
			}
		}

		if !hasValidSolution {
			detErrMsg := fmt.Sprintf("%s - %s", baseErrorStr, detailedErrorStr)
			return detErrMsg, numIncrements, sdkerrors.Wrap(ErrNoValidSolutionForChallenge, detErrMsg)
		}
	}

	return "", numIncrements, nil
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

		challengeId := challenge.ChallengeTrackerId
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

		var (
			ethAddress        ethcommon.Address
			mldsaPubKey       cmtmldsa65.PubKey
			mldsaPubKeyParsed bool
		)
		switch challenge.Algorithm {
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			ethAddress = ethcommon.HexToAddress(signerAddress)
		case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			// ML-DSA-65 public key unpacking is deferred lazily until a candidate proof passes
			// structural checks and is metered and cached once per challenge.
		default:
			detErrMsg := fmt.Sprintf("unknown signature algorithm: %d", challenge.Algorithm)
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}

		// We check that 1 of N proofs is valid
		for _, proof := range ethSignatureProofs {
			if proof.Nonce == "" || proof.Signature == "" {
				continue
			}

			switch challenge.Algorithm {
			case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
				if len(proof.Signature) > types.MaxETHSecp256k1SignatureHexLength {
					continue
				}
				var signatureString string
				if challenge.BindTransferPayload {
					signatureString = types.ETHSignatureChallengeMessageBound(chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approval.ApprovalId, challengeId, transferDigest)
				} else {
					signatureString = types.ETHSignatureChallengeMessage(chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approval.ApprovalId, challengeId)
				}
				ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
				isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(
					ethAddress,
					[]byte(signatureString),
					proof.Signature,
				)
				if !isValid || err != nil {
					continue
				}
			case types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
				if !types.HasMLDSA65SignatureHexLength(proof.Signature) {
					continue
				}
				ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
				sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
				if err != nil {
					continue
				}
				if !mldsaPubKeyParsed {
					ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
					pubBytes, err := types.ValidateMLDSA65PublicKeyHex(signerAddress)
					if err != nil {
						detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
					}
					parsed, err := k.parseMLDSA65PubKey(pubBytes)
					if err != nil {
						detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
					}
					mldsaPubKey = parsed
					mldsaPubKeyParsed = true
				}
				var signatureString string
				if challenge.BindTransferPayload {
					signatureString = types.ETHSignatureChallengeMessageBound(chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approval.ApprovalId, challengeId, transferDigest)
				} else {
					signatureString = types.ETHSignatureChallengeMessage(chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approval.ApprovalId, challengeId)
				}
				ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
				if !mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes) {
					continue
				}
			}

			// Usage is tracked per nonce: the signed message binds the nonce to this exact
			// (initiator, collection, approver, level, approval, challenge[, transferDigest]) context, so a valid
			// signature for a nonce is one use regardless of how the signature bytes are encoded.
			signatureKey := ConstructETHSignatureTrackerKey(collectionId, approverAddress, approvalLevel, approval.ApprovalId, challengeId, proof.Nonce)
			numUsed, exists := k.GetETHSignatureTrackerFromStore(ctx, signatureKey)
			if !exists {
				numUsed = zeroUint
			}

			// Each signature can only be used once
			if !isUintZero(numUsed) {
				continue
			}

			// Increment the usage count
			newNumUsed, err := k.IncrementETHSignatureTrackerInStore(ctx, signatureKey)
			if err != nil {
				continue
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
				sdk.NewAttribute("approvalId", approval.ApprovalId),
				sdk.NewAttribute("signature", eventSig),
				sdk.NewAttribute("approverAddress", approverAddress),
				sdk.NewAttribute("approvalLevel", approvalLevel),
				sdk.NewAttribute("numUsed", newNumUsedStr),
			)
			if challenge.BindTransferPayload {
				eventAttrs = append(eventAttrs, sdk.NewAttribute("transferDigest", transferDigest))
			}

			// Currently added for indexer, but note that it is planned to be deprecated
			ctx.EventManager().EmitEvent(
				sdk.NewEvent("ethSignatureChallenge"+approval.ApprovalId+challengeId+eventSig+approverAddress+approvalLevel+newNumUsedStr,
					eventAttrs...,
				),
			)

			hasValidSolution = true
			break
		}

		if !hasValidSolution {
			detErrMsg := "invalid ETH signature - signature not provided or already used"
			return detErrMsg, sdkerrors.Wrap(ErrNoValidSolutionForChallenge, detErrMsg)
		}
	}

	return "", nil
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
