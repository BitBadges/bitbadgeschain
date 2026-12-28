package keeper_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

func (suite *TestSuite) TestETHProofAttemptsConsumeGas() {
	ctx := suite.ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	approval := &types.CollectionApproval{ApprovalId: "proof-meter", ApprovalCriteria: &types.ApprovalCriteria{EthSignatureChallenges: []*types.ETHSignatureChallenge{{Signer: "0x1234567890123456789012345678901234567890", ChallengeTrackerId: "challenge"}}}}
	transfer := &types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "ticket", Signature: strings.Repeat("00", 65)}, {Nonce: "ticket2", Signature: strings.Repeat("00", 65)}}}
	_, err := suite.app.TokenizationKeeper.HandleETHSignatureChallenges(ctx, sdkmath.OneUint(), transfer, approval, keeper.TransferMetadata{InitiatedBy: bob, ApprovalLevel: "collection"}, "", "", nil)
	suite.Require().Error(err)
	suite.Require().GreaterOrEqual(ctx.GasMeter().GasConsumed(), uint64(6000))
}

func (suite *TestSuite) TestETHSignatureRejectsLegacyFormat() {
	secret, signer, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)
	key, err := ethcrypto.HexToECDSA(secret)
	suite.Require().NoError(err)
	message := "nonce-" + bob + "-1--collection-approval-challenge"
	digest := ethcrypto.Keccak256([]byte(fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(message), message)))
	signature, err := ethcrypto.Sign(digest, key)
	suite.Require().NoError(err)
	approval := &types.CollectionApproval{ApprovalId: "approval", ApprovalCriteria: &types.ApprovalCriteria{EthSignatureChallenges: []*types.ETHSignatureChallenge{{Signer: signer, ChallengeTrackerId: "challenge"}}}}
	transfer := &types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce", Signature: hex.EncodeToString(signature)}}}
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(suite.ctx, sdkmath.OneUint(), transfer, approval, keeper.TransferMetadata{InitiatedBy: bob, ApprovalLevel: "collection"}, "", "", nil)
	suite.Require().Error(err, "legacy ambiguous messages must not remain an accepted fallback")
}

func (suite *TestSuite) TestMerkleProofValidationAndGasMetering() {
	validAuntHex := strings.Repeat("ab", 32) // 64 hex chars = 32 bytes

	// 1. ValidateMerkleProofs rejects non-32-byte / non-hex / oversized aunt.Aunt and oversized proof.Leaf.
	invalidProofSets := []struct {
		name   string
		proofs []*types.MerkleProof
	}{
		{
			name:   "empty_aunt",
			proofs: []*types.MerkleProof{{Leaf: "leaf", Aunts: []*types.MerklePathItem{{Aunt: ""}}}},
		},
		{
			name:   "short_aunt_31_bytes",
			proofs: []*types.MerkleProof{{Leaf: "leaf", Aunts: []*types.MerklePathItem{{Aunt: strings.Repeat("ab", 31)}}}},
		},
		{
			name:   "long_aunt_33_bytes",
			proofs: []*types.MerkleProof{{Leaf: "leaf", Aunts: []*types.MerklePathItem{{Aunt: strings.Repeat("ab", 33)}}}},
		},
		{
			name:   "oversized_aunt",
			proofs: []*types.MerkleProof{{Leaf: "leaf", Aunts: []*types.MerklePathItem{{Aunt: strings.Repeat("ab", 512)}}}},
		},
		{
			name:   "non_hex_aunt_64_chars",
			proofs: []*types.MerkleProof{{Leaf: "leaf", Aunts: []*types.MerklePathItem{{Aunt: strings.Repeat("ab", 31) + "zz"}}}},
		},
		{
			name:   "oversized_leaf",
			proofs: []*types.MerkleProof{{Leaf: strings.Repeat("x", types.MaxMerkleLeafLength+1)}},
		},
		{
			name: "too_many_aunts",
			proofs: func() []*types.MerkleProof {
				aunts := make([]*types.MerklePathItem, types.MaxMerkleProofLength+1)
				for i := range aunts {
					aunts[i] = &types.MerklePathItem{Aunt: validAuntHex}
				}
				return []*types.MerkleProof{{Leaf: "leaf", Aunts: aunts}}
			}(),
		},
	}
	for _, tc := range invalidProofSets {
		suite.Require().Error(types.ValidateMerkleProofs(tc.proofs), "expected ValidateMerkleProofs to reject %s", tc.name)
	}

	// Valid boundary inputs pass ValidateMerkleProofs.
	maxDepthAunts := make([]*types.MerklePathItem, types.MaxMerkleProofLength)
	for i := range maxDepthAunts {
		maxDepthAunts[i] = &types.MerklePathItem{Aunt: validAuntHex, OnRight: i%2 == 0}
	}
	suite.Require().NoError(types.ValidateMerkleProofs([]*types.MerkleProof{
		{Leaf: strings.Repeat("x", types.MaxMerkleLeafLength), Aunts: maxDepthAunts},
	}))

	// 2. CheckMerklePath consumes deterministic gas strictly proportional to len(aunts).
	leaf := "deterministic-merkle-leaf"
	computeRoot := func(aunts []*types.MerklePathItem) string {
		h := sha256.Sum256([]byte(leaf))
		curr := h[:]
		for _, a := range aunts {
			dec, decErr := hex.DecodeString(a.Aunt)
			suite.Require().NoError(decErr)
			var combined [64]byte
			if a.OnRight {
				copy(combined[:32], curr)
				copy(combined[32:], dec)
			} else {
				copy(combined[:32], dec)
				copy(combined[32:], curr)
			}
			next := sha256.Sum256(combined[:])
			curr = next[:]
		}
		return hex.EncodeToString(curr)
	}

	for _, depth := range []int{0, 1, 4, 10, types.MaxMerkleProofLength} {
		aunts := make([]*types.MerklePathItem, depth)
		for i := 0; i < depth; i++ {
			aunts[i] = &types.MerklePathItem{
				Aunt:    fmt.Sprintf("%064x", i+1),
				OnRight: i%2 == 0,
			}
		}
		expectedRoot := computeRoot(aunts)
		expectedGas := types.MerklePathBaseGas + uint64(depth)*types.MerklePathStepGas

		ctxValid := suite.ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		err := keeper.CheckMerklePath(ctxValid, leaf, expectedRoot, aunts)
		suite.Require().NoError(err)
		suite.Require().Equal(expectedGas, ctxValid.GasMeter().GasConsumed(), "depth=%d valid path gas mismatch", depth)

		// Mismatched root still bills the exact same deterministic gas.
		ctxWrongRoot := suite.ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		err = keeper.CheckMerklePath(ctxWrongRoot, leaf, strings.Repeat("00", 32), aunts)
		suite.Require().Error(err)
		suite.Require().Equal(expectedGas, ctxWrongRoot.GasMeter().GasConsumed(), "depth=%d invalid root gas mismatch", depth)
	}

	// 3. HandleMerkleChallenges meters every failed Merkle path attempt proportionally.
	depth := 10
	aunts := make([]*types.MerklePathItem, depth)
	for i := 0; i < depth; i++ {
		aunts[i] = &types.MerklePathItem{Aunt: validAuntHex, OnRight: true}
	}
	approval := &types.CollectionApproval{
		ApprovalId: "merkle-meter",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                strings.Repeat("ff", 32),
					ExpectedProofLength: sdkmath.NewUint(uint64(depth)),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "m-meter",
				},
			},
		},
	}
	const numProofs = 5
	proofs := make([]*types.MerkleProof, numProofs)
	for i := range proofs {
		proofs[i] = &types.MerkleProof{Leaf: fmt.Sprintf("leaf-%d", i), Aunts: aunts}
	}
	ctxBatch := suite.ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, _, err := suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctxBatch,
		sdkmath.OneUint(),
		&types.Transfer{MerkleProofs: proofs},
		approval,
		keeper.TransferMetadata{InitiatedBy: bob, ApprovalLevel: "collection"},
		true,
	)
	suite.Require().Error(err)
	expectedBatchGas := uint64(numProofs) * (types.MerklePathBaseGas + uint64(depth)*types.MerklePathStepGas)
	suite.Require().Equal(expectedBatchGas, ctxBatch.GasMeter().GasConsumed())
}
