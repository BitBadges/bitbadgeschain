package keeper_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

func deterministicMLDSA65Key(seedByte byte) (mldsa65.PrivKey, string) {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = seedByte + byte(i)
	}
	priv, err := mldsa65.GenPrivKeyFromSeed(seed)
	if err != nil {
		panic(err)
	}
	pubHex := "0x" + hex.EncodeToString(priv.PubKey().Bytes())
	return priv, pubHex
}

func signMLDSA65Hex(priv mldsa65.PrivKey, msg string, withPrefix bool) string {
	sig, err := priv.Sign([]byte(msg))
	if err != nil {
		panic(err)
	}
	encoded := hex.EncodeToString(sig)
	if withPrefix {
		return "0x" + encoded
	}
	return encoded
}

func signEIP191Hex(privateKeyHex string, message string) (string, error) {
	privateKey, err := ethcrypto.HexToECDSA(privateKeyHex)
	if err != nil {
		return "", err
	}
	messageBytes := []byte(message)
	prefix := fmt.Sprintf("\x19Ethereum Signed Message:\n%d", len(messageBytes))
	prefixedMessage := append([]byte(prefix), messageBytes...)
	hash := ethcrypto.Keccak256Hash(prefixedMessage)
	sig, err := ethcrypto.Sign(hash.Bytes(), privateKey)
	if err != nil {
		return "", err
	}
	return "0x" + hex.EncodeToString(sig), nil
}

func buildTestMerkleTree(leaves []string) (rootHex string, leafHashes [][]byte, levelTwoHashes [][]byte) {
	leafHashes = make([][]byte, len(leaves))
	for i, leaf := range leaves {
		h := sha256.Sum256([]byte(leaf))
		leafHashes[i] = h[:]
	}
	levelTwoHashes = make([][]byte, 2)
	for i := 0; i < 4; i += 2 {
		h := sha256.Sum256(append(append([]byte{}, leafHashes[i]...), leafHashes[i+1]...))
		levelTwoHashes[i/2] = h[:]
	}
	root := sha256.Sum256(append(append([]byte{}, levelTwoHashes[0]...), levelTwoHashes[1]...))
	return hex.EncodeToString(root[:]), leafHashes, levelTwoHashes
}

func (suite *TestSuite) TestMLDSA65_ETHSignatureChallenge_ValidAndReplayRejected() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	privKey, pubKeyHex := deterministicMLDSA65Key(1)

	collectionsToCreate := GetCollectionsToCreate()
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.EthSignatureChallenges = []*types.ETHSignatureChallenge{
		{
			Signer:             pubKeyHex,
			ChallengeTrackerId: "pq-challenge-1",
			Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
		},
	}
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.OverridesToIncomingApprovals = true
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.OverridesFromOutgoingApprovals = true
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.MaxNumTransfers = &types.MaxNumTransfers{
		OverallMaxNumTransfers: sdkmath.NewUint(10),
		AmountTrackerId:        "pq-max-transfers",
	}
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.ApprovalAmounts = &types.ApprovalAmounts{
		OverallApprovalAmount: sdkmath.NewUint(10),
		AmountTrackerId:       "pq-approval-amounts",
	}

	// Add mint approval so we can mint tokens to bob.
	collectionsToCreate[0].CollectionApprovals = append([]*types.CollectionApproval{{
		ToListId:          "AllWithoutMint",
		FromListId:        "Mint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		ApprovalId:        "mint-test",
		ApprovalCriteria: &types.ApprovalCriteria{
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(1000),
				AmountTrackerId:        "mint-test-tracker",
			},
			ApprovalAmounts: &types.ApprovalAmounts{
				PerFromAddressApprovalAmount: sdkmath.NewUint(1000),
				AmountTrackerId:              "mint-test-tracker",
			},
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
		},
	}}, collectionsToCreate[0].CollectionApprovals...)

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	// Mint 2 tokens to bob.
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{bob},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(2),
						TokenIds:       GetTopHalfUintRanges(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{
						ApprovalId:      "mint-test",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.NewUint(0),
					},
				},
			},
		},
	}))

	nonce1 := "pq-nonce-1"
	msg1Str := types.ETHSignatureChallengeMessage(suite.ctx.ChainID(), nonce1, alice, "1", "", "collection", "test", "pq-challenge-1")
	sig1Hex := signMLDSA65Hex(privKey, msg1Str, true)

	transferMsg := &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        bob,
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetTopHalfUintRanges(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, sdkmath.NewUint(1)),
				EthSignatureProofs: []*types.ETHSignatureProof{
					{
						Nonce:     nonce1,
						Signature: sig1Hex,
					},
				},
			},
		},
	}
	suite.Require().NoError(transferMsg.ValidateBasic(), "ML-DSA-65 proof must pass ValidateBasic")
	suite.Require().NoError(TransferTokens(suite, wctx, transferMsg), "valid ML-DSA-65 challenge signature must succeed")

	// Verify replay tracker was incremented.
	sigKey := keeper.ConstructETHSignatureTrackerKey(sdkmath.NewUint(1), "", "collection", "test", "pq-challenge-1", nonce1)
	numUsed, exists := suite.app.TokenizationKeeper.GetETHSignatureTrackerFromStore(suite.ctx, sigKey)
	suite.Require().True(exists)
	suite.Require().Equal(sdkmath.NewUint(1), numUsed)

	// Verify event hygiene: long ML-DSA-65 signature must be sha256-hashed in the event type key.
	expectedSigHash := fmt.Sprintf("%x", sha256.Sum256([]byte(sig1Hex)))
	foundChallengeEvent := false
	for _, ev := range suite.ctx.EventManager().Events() {
		if strings.HasPrefix(ev.Type, "ethSignatureChallenge") {
			foundChallengeEvent = true
			suite.Require().Less(len(ev.Type), 300, "event type key must not embed raw 6.6KB ML-DSA-65 signature")
			suite.Require().Contains(ev.Type, expectedSigHash, "event type key must embed sha256 digest of ML-DSA-65 signature")
		}
	}
	suite.Require().True(foundChallengeEvent, "expected ethSignatureChallenge event to be emitted")

	// Replay with the exact same nonce must be rejected.
	suite.Require().Error(TransferTokens(suite, wctx, transferMsg), "replaying used ML-DSA-65 nonce must be rejected")

	// Fresh nonce with no-0x-prefix ML-DSA-65 signature must succeed.
	nonce2 := "pq-nonce-2"
	msg2Str := types.ETHSignatureChallengeMessage(suite.ctx.ChainID(), nonce2, alice, "1", "", "collection", "test", "pq-challenge-1")
	sig2Hex := signMLDSA65Hex(privKey, msg2Str, false)
	transferMsg.Transfers[0].EthSignatureProofs = []*types.ETHSignatureProof{{Nonce: nonce2, Signature: sig2Hex}}
	suite.Require().NoError(TransferTokens(suite, wctx, transferMsg), "valid ML-DSA-65 signature without 0x prefix must succeed")
}

func (suite *TestSuite) TestMLDSA65_ETHSignatureChallenge_RejectsInvalidAndCrossContext() {
	privA, pubAHex := deterministicMLDSA65Key(10)
	privB, _ := deterministicMLDSA65Key(20)

	ctxChain1 := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
	approval := &types.CollectionApproval{
		ApprovalId: "pq-approval",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{
					Signer:             pubAHex,
					ChallengeTrackerId: "pq-ch",
					Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
				},
			},
		},
	}
	meta := keeper.TransferMetadata{
		InitiatedBy:     alice,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}

	validMsg := types.ETHSignatureChallengeMessage("bitbadges-1", "nonce-ok", alice, "1", "", "collection", "pq-approval", "pq-ch")
	validSig := signMLDSA65Hex(privA, validMsg, true)

	// 1. Wrong key must be rejected (and must consume ML-DSA-65 verify gas).
	wrongKeySig := signMLDSA65Hex(privB, validMsg, true)
	gasBefore := ctxChain1.GasMeter().GasConsumed()
	_, err := suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: wrongKeySig}}},
		approval,
		meta,
		nil,
	)
	suite.Require().Error(err, "signature from wrong ML-DSA-65 key must be rejected")
	suite.Require().GreaterOrEqual(ctxChain1.GasMeter().GasConsumed()-gasBefore, types.MLDSA65SignatureVerifyGas)

	// 2. Tampered signature byte must be rejected.
	tampered := []byte(validSig)
	if tampered[len(tampered)-1] == '0' {
		tampered[len(tampered)-1] = '1'
	} else {
		tampered[len(tampered)-1] = '0'
	}
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: string(tampered)}}},
		approval,
		meta,
		nil,
	)
	suite.Require().Error(err, "tampered ML-DSA-65 signature must be rejected")

	// 3. Tampered nonce must be rejected.
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-other", Signature: validSig}}},
		approval,
		meta,
		nil,
	)
	suite.Require().Error(err, "signature with mismatched nonce must be rejected")

	// 4. Cross-collection replay (signed for collection 1, verified on collection 2) must be rejected.
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(2),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: validSig}}},
		approval,
		meta,
		nil,
	)
	suite.Require().Error(err, "cross-collection replay must be rejected")

	// 5. Cross-chainID replay (signed for bitbadges-1, verified on bitbadges-2) must be rejected.
	ctxChain2 := suite.ctx.WithChainID("bitbadges-2").WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain2,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: validSig}}},
		approval,
		meta,
		nil,
	)
	suite.Require().Error(err, "cross-chainID replay must be rejected")

	// 6. Oversized (ML-DSA-65-sized) proof against an ETH secp256k1 challenge must be rejected cleanly.
	_, ethAddr, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)
	ethApproval := &types.CollectionApproval{
		ApprovalId: "eth-approval",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{
					Signer:             ethAddr,
					ChallengeTrackerId: "eth-ch",
					Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
				},
			},
		},
	}
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: validSig}}},
		ethApproval,
		meta,
		nil,
	)
	suite.Require().Error(err, "ML-DSA-65 signature must be rejected against ETH secp256k1 challenge")

	// 7. Valid proof still succeeds on matching chainID and collectionID.
	_, err = suite.app.TokenizationKeeper.HandleETHSignatureChallenges(
		ctxChain1,
		sdkmath.NewUint(1),
		&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "nonce-ok", Signature: validSig}}},
		approval,
		meta,
		nil,
	)
	suite.Require().NoError(err, "valid ML-DSA-65 proof on matching context must succeed")
}

func (suite *TestSuite) TestMLDSA65_ChallengeValidateBasic() {
	_, pubHexWith0x := deterministicMLDSA65Key(30)
	pubHexNo0x := strings.TrimPrefix(pubHexWith0x, "0x")
	_, ethAddr, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)

	// Valid ML-DSA-65 public keys (with and without 0x prefix).
	_, err = types.ValidateMLDSA65PublicKeyHex(pubHexWith0x)
	suite.Require().NoError(err)
	_, err = types.ValidateMLDSA65PublicKeyHex(pubHexNo0x)
	suite.Require().NoError(err)

	// Invalid ML-DSA-65 public keys.
	badPubKeys := []string{
		"",
		"0x1234",
		ethAddr,                                 // 20 bytes, not 1952 bytes
		"0x" + strings.Repeat("00", 1952),       // all zeros
		"0x" + strings.Repeat("ab", 1951),       // too short
		"0x" + strings.Repeat("ab", 1953),       // too long
		"0x" + strings.Repeat("zz", 1952),       // non-hex
		"0x" + strings.Repeat("ab", 1951) + "a", // odd hex
	}
	for _, bad := range badPubKeys {
		_, err = types.ValidateMLDSA65PublicKeyHex(bad)
		suite.Require().Error(err, "expected invalid ML-DSA-65 pubkey: len=%d", len(bad))
		suite.Require().Error(types.ValidateETHSignatureChallenges([]*types.ETHSignatureChallenge{
			{Signer: bad, Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
		}))
	}

	// Unknown SignatureAlgorithm enum rejected for both ETHSignatureChallenge and MerkleChallenge.
	suite.Require().Error(types.ValidateETHSignatureChallenges([]*types.ETHSignatureChallenge{
		{Signer: ethAddr, Algorithm: types.SignatureAlgorithm(99)},
	}))
	suite.Require().Error(types.ValidateMerkleChallenges([]*types.MerkleChallenge{
		{
			Root:                "abcd",
			ExpectedProofLength: sdkmath.NewUint(1),
			MaxUsesPerLeaf:      sdkmath.NewUint(1),
			LeafSigner:          ethAddr,
			LeafSignerAlgorithm: types.SignatureAlgorithm(99),
		},
	}, false, ""))

	// Non-unspecified leafSignerAlgorithm with empty leafSigner must be rejected.
	for _, alg := range []types.SignatureAlgorithm{
		types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
		types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
	} {
		suite.Require().Error(types.ValidateMerkleChallenges([]*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(1),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				LeafSigner:          "",
				LeafSignerAlgorithm: alg,
			},
		}, false, ""), "empty leafSigner with algorithm %s must fail validation", alg.String())
	}

	// Valid ETHSignatureChallenges & MerkleChallenges with ML-DSA-65 pass validation.
	suite.Require().NoError(types.ValidateETHSignatureChallenges([]*types.ETHSignatureChallenge{
		{Signer: pubHexWith0x, ChallengeTrackerId: "pq-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
		{Signer: pubHexNo0x, ChallengeTrackerId: "pq-2", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
	}))
	suite.Require().NoError(types.ValidateMerkleChallenges([]*types.MerkleChallenge{
		{
			Root:                "abcd",
			ExpectedProofLength: sdkmath.NewUint(2),
			MaxUsesPerLeaf:      sdkmath.NewUint(1),
			ChallengeTrackerId:  "pq-m-1",
			LeafSigner:          pubHexWith0x,
			LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
		},
	}, false, ""))
}

func (suite *TestSuite) TestMLDSA65_MerkleChallenge_LeafSigner() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	privKey, pubKeyHex := deterministicMLDSA65Key(40)

	aliceLeaf := "secret-leaf-" + alice
	bobLeaf := "secret-leaf-" + bob
	charlieLeaf := "secret-leaf-" + charlie
	rootHex, leafHashes, levelTwoHashes := buildTestMerkleTree([]string{aliceLeaf, bobLeaf, charlieLeaf, charlieLeaf})

	collectionsToCreate := GetCollectionsToCreate()
	collectionsToCreate[0].CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId: "pq-merkle-approval",
			ApprovalCriteria: &types.ApprovalCriteria{
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(10),
					AmountTrackerId:        "pq-merkle-tracker",
				},
				ApprovalAmounts: &types.ApprovalAmounts{
					OverallApprovalAmount: sdkmath.NewUint(10),
					AmountTrackerId:       "pq-merkle-tracker",
				},
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(2),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "pq-merkle-ch",
						LeafSigner:          pubKeyHex,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
					},
				},
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			FromListId:        "Mint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	aliceAunts := []*types.MerklePathItem{
		{Aunt: hex.EncodeToString(leafHashes[1]), OnRight: true},
		{Aunt: hex.EncodeToString(levelTwoHashes[1]), OnRight: true},
	}

	// Build valid ML-DSA-65 domain-separated leaf signature.
	leafMsg := types.MerkleLeafSignatureMessage(
		suite.ctx.ChainID(),
		aliceLeaf,
		alice,
		"1",
		"",
		"collection",
		"pq-merkle-approval",
		"pq-merkle-ch",
	)
	validLeafSig := signMLDSA65Hex(privKey, leafMsg, true)

	prioritizedPQ := []*types.ApprovalIdentifierDetails{
		{
			ApprovalId:      "pq-merkle-approval",
			ApprovalLevel:   "collection",
			ApproverAddress: "",
			Version:         sdkmath.NewUint(0),
		},
	}

	// 1. Tampered leaf signature must fail.
	tampered := []byte(validLeafSig)
	tampered[len(tampered)-1] ^= 0x01
	badMsg := &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()},
				},
				PrioritizedApprovals: prioritizedPQ,
				MerkleProofs: []*types.MerkleProof{
					{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: string(tampered)},
				},
			},
		},
	}
	suite.Require().Error(TransferTokens(suite, wctx, badMsg), "tampered ML-DSA-65 leaf signature must fail")

	// 2. Wrong creator address (bob trying to use alice's leaf signature) must fail.
	wrongCreatorMsg := &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{bob},
				Balances: []*types.Balance{
					{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()},
				},
				PrioritizedApprovals: prioritizedPQ,
				MerkleProofs: []*types.MerkleProof{
					{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: validLeafSig},
				},
			},
		},
	}
	suite.Require().Error(TransferTokens(suite, wctx, wrongCreatorMsg), "wrong creator address must fail ML-DSA-65 leaf signature check")

	// 3. Cross-collection, cross-approval, and cross-chainID replay must all be rejected.
	approval := collectionsToCreate[0].CollectionApprovals[0]
	proofTransfer := &types.Transfer{
		MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: validLeafSig}},
	}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApproverAddress: "", ApprovalLevel: "collection"}

	// Cross-collection (collection 2 instead of 1)
	_, _, err := suite.app.TokenizationKeeper.HandleMerkleChallenges(suite.ctx, sdkmath.NewUint(2), proofTransfer, approval, meta, true)
	suite.Require().Error(err, "cross-collection replay of ML-DSA-65 leaf signature must fail")

	// Cross-approval (different ApprovalId)
	otherApproval := *approval
	otherApproval.ApprovalId = "other-approval"
	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(suite.ctx, sdkmath.NewUint(1), proofTransfer, &otherApproval, meta, true)
	suite.Require().Error(err, "cross-approval replay of ML-DSA-65 leaf signature must fail")

	// Cross-chainID
	ctxOtherChain := suite.ctx.WithChainID("other-chain").WithGasMeter(storetypes.NewInfiniteGasMeter())
	gasBefore := ctxOtherChain.GasMeter().GasConsumed()
	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(ctxOtherChain, sdkmath.NewUint(1), proofTransfer, approval, meta, true)
	suite.Require().Error(err, "cross-chainID replay of ML-DSA-65 leaf signature must fail")
	suite.Require().GreaterOrEqual(ctxOtherChain.GasMeter().GasConsumed()-gasBefore, types.MLDSA65SignatureVerifyGas)

	// 4. Valid transfer with ML-DSA-65 domain-separated leaf signature succeeds!
	validTransferMsg := &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()},
				},
				PrioritizedApprovals: prioritizedPQ,
				MerkleProofs: []*types.MerkleProof{
					{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: validLeafSig},
				},
			},
		},
	}
	suite.Require().NoError(validTransferMsg.ValidateBasic())
	suite.Require().NoError(TransferTokens(suite, wctx, validTransferMsg), "valid ML-DSA-65 leaf signature + Merkle proof must succeed")
}

func (suite *TestSuite) TestETHSecp256k1_MerkleChallenge_DomainSeparatedAndLegacy() {
	privHex, ethAddr, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)

	aliceLeaf := "eth-leaf-" + alice
	bobLeaf := "eth-leaf-" + bob
	charlieLeaf := "eth-leaf-" + charlie
	rootHex, leafHashes, levelTwoHashes := buildTestMerkleTree([]string{aliceLeaf, bobLeaf, charlieLeaf, charlieLeaf})

	aliceAunts := []*types.MerklePathItem{
		{Aunt: hex.EncodeToString(leafHashes[1]), OnRight: true},
		{Aunt: hex.EncodeToString(levelTwoHashes[1]), OnRight: true},
	}

	ctx := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApproverAddress: "", ApprovalLevel: "collection"}

	legacyMsg := aliceLeaf + "-" + alice
	legacySig, err := signEIP191Hex(privHex, legacyMsg)
	suite.Require().NoError(err)

	domainMsg := types.MerkleLeafSignatureMessage("bitbadges-1", aliceLeaf, alice, "1", "", "collection", "eth-merkle", "ch-eth")
	domainSig, err := signEIP191Hex(privHex, domainMsg)
	suite.Require().NoError(err)

	// Case A: SIGNATURE_ALGORITHM_ETH_SECP256K1 requires domain-separated MerkleLeafSignatureMessage.
	domainApproval := &types.CollectionApproval{
		ApprovalId: "eth-merkle",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                rootHex,
					ExpectedProofLength: sdkmath.NewUint(2),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "ch-eth",
					LeafSigner:          ethAddr,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
				},
			},
		},
	}

	// Legacy signature rejected when algorithm is explicitly ETH_SECP256K1.
	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctx,
		sdkmath.NewUint(1),
		&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: legacySig}}},
		domainApproval,
		meta,
		true,
	)
	suite.Require().Error(err, "legacy leaf signature must be rejected for explicit ETH_SECP256K1 leafSignerAlgorithm")

	// Domain-separated signature succeeds.
	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctx,
		sdkmath.NewUint(1),
		&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: domainSig}}},
		domainApproval,
		meta,
		true,
	)
	suite.Require().NoError(err, "domain-separated ETH secp256k1 leaf signature must succeed")

	// Cross-collection replay rejected for explicit ETH_SECP256K1.
	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctx,
		sdkmath.NewUint(2),
		&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: domainSig}}},
		domainApproval,
		meta,
		true,
	)
	suite.Require().Error(err, "cross-collection replay must fail for explicit ETH_SECP256K1 leafSignerAlgorithm")

	// Case B: SIGNATURE_ALGORITHM_UNSPECIFIED preserves 100% legacy behavior.
	legacyApproval := &types.CollectionApproval{
		ApprovalId: "eth-merkle",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                rootHex,
					ExpectedProofLength: sdkmath.NewUint(2),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "ch-eth",
					LeafSigner:          ethAddr,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
				},
			},
		},
	}

	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctx,
		sdkmath.NewUint(1),
		&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: legacySig}}},
		legacyApproval,
		meta,
		true,
	)
	suite.Require().NoError(err, "legacy UNSPECIFIED leaf signature must continue working")

	_, _, err = suite.app.TokenizationKeeper.HandleMerkleChallenges(
		ctx,
		sdkmath.NewUint(1),
		&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: domainSig}}},
		legacyApproval,
		meta,
		true,
	)
	suite.Require().Error(err, "domain-separated signature must not match legacy UNSPECIFIED leafSigner mode")
}

func (suite *TestSuite) TestCompareApprovalCriteria_DetectsAlgorithmChangesAndBumpsVersion() {
	_, ethAddr, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)
	_, mldsaPubHex := deterministicMLDSA65Key(50)

	// 1. Direct CompareApprovalCriteria checks for ETHSignatureChallenge.Algorithm.
	ethUnspecified := &types.ApprovalCriteria{
		EthSignatureChallenges: []*types.ETHSignatureChallenge{
			{Signer: ethAddr, ChallengeTrackerId: "ch-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED},
		},
	}
	ethExplicit := &types.ApprovalCriteria{
		EthSignatureChallenges: []*types.ETHSignatureChallenge{
			{Signer: ethAddr, ChallengeTrackerId: "ch-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
		},
	}
	ethMLDSA := &types.ApprovalCriteria{
		EthSignatureChallenges: []*types.ETHSignatureChallenge{
			{Signer: mldsaPubHex, ChallengeTrackerId: "ch-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
		},
	}
	suite.Require().True(keeper.CompareApprovalCriteria(ethUnspecified, ethUnspecified))
	suite.Require().False(keeper.CompareApprovalCriteria(ethUnspecified, ethExplicit), "changing ETHSignatureChallenge.Algorithm UNSPECIFIED->ETH_SECP256K1 must be detected")
	suite.Require().False(keeper.CompareApprovalCriteria(ethExplicit, ethMLDSA), "changing ETHSignatureChallenge.Algorithm ETH_SECP256K1->ML_DSA_65 must be detected")

	// 2. Direct CompareApprovalCriteria checks for MerkleChallenge.LeafSignerAlgorithm.
	merkleUnspecified := &types.ApprovalCriteria{
		MerkleChallenges: []*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  "m-1",
				LeafSigner:          ethAddr,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
			},
		},
	}
	merkleExplicit := &types.ApprovalCriteria{
		MerkleChallenges: []*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  "m-1",
				LeafSigner:          ethAddr,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
			},
		},
	}
	merkleMLDSA := &types.ApprovalCriteria{
		MerkleChallenges: []*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  "m-1",
				LeafSigner:          mldsaPubHex,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
			},
		},
	}
	suite.Require().True(keeper.CompareApprovalCriteria(merkleUnspecified, merkleUnspecified))
	suite.Require().False(keeper.CompareApprovalCriteria(merkleUnspecified, merkleExplicit), "changing MerkleChallenge.LeafSignerAlgorithm UNSPECIFIED->ETH_SECP256K1 must be detected")
	suite.Require().False(keeper.CompareApprovalCriteria(merkleExplicit, merkleMLDSA), "changing MerkleChallenge.LeafSignerAlgorithm ETH_SECP256K1->ML_DSA_65 must be detected")

	// 3. End-to-end approval version bump via MsgUniversalUpdateCollection.
	wctx := sdk.WrapSDKContext(suite.ctx)
	collectionsToCreate := GetCollectionsToCreate()
	collectionsToCreate[0].CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "versioned-eth",
			FromListId:        "Mint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{
						Signer:             ethAddr,
						ChallengeTrackerId: "ch-1",
						Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
					},
				},
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                "abcd",
						ExpectedProofLength: sdkmath.NewUint(2),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "m-1",
						LeafSigner:          ethAddr,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					},
				},
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	col, err := GetCollection(suite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewUint(0), col.CollectionApprovals[0].Version)

	// Flip only ETHSignatureChallenge.Algorithm from UNSPECIFIED -> ETH_SECP256K1 -> version must bump to 1.
	updatedApproval1 := *col.CollectionApprovals[0]
	updatedCriteria1 := *col.CollectionApprovals[0].ApprovalCriteria
	updatedCriteria1.EthSignatureChallenges = []*types.ETHSignatureChallenge{
		{
			Signer:             ethAddr,
			ChallengeTrackerId: "ch-1",
			Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
		},
	}
	updatedApproval1.ApprovalCriteria = &updatedCriteria1
	suite.Require().NoError(UpdateCollection(suite, wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.NewUint(1),
		UpdateCollectionApprovals: true,
		CollectionApprovals:       []*types.CollectionApproval{&updatedApproval1},
	}))
	col, err = GetCollection(suite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewUint(1), col.CollectionApprovals[0].Version, "ETHSignatureChallenge.Algorithm change must bump approval version")

	// Flip MerkleChallenge.LeafSignerAlgorithm from ETH_SECP256K1 -> ML_DSA_65 -> version must bump to 2.
	updatedApproval2 := *col.CollectionApprovals[0]
	updatedCriteria2 := *col.CollectionApprovals[0].ApprovalCriteria
	updatedCriteria2.MerkleChallenges = []*types.MerkleChallenge{
		{
			Root:                "abcd",
			ExpectedProofLength: sdkmath.NewUint(2),
			MaxUsesPerLeaf:      sdkmath.NewUint(1),
			ChallengeTrackerId:  "m-1",
			LeafSigner:          mldsaPubHex,
			LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
		},
	}
	updatedApproval2.ApprovalCriteria = &updatedCriteria2
	suite.Require().NoError(UpdateCollection(suite, wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.NewUint(1),
		UpdateCollectionApprovals: true,
		CollectionApprovals:       []*types.CollectionApproval{&updatedApproval2},
	}))
	col, err = GetCollection(suite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewUint(2), col.CollectionApprovals[0].Version, "MerkleChallenge.LeafSignerAlgorithm change must bump approval version")
}

func (suite *TestSuite) TestMLDSA65ChallengeGasMetering() {
	privValid, pubValidHex := deterministicMLDSA65Key(60)
	privWrong, _ := deterministicMLDSA65Key(61)

	meta := keeper.TransferMetadata{
		InitiatedBy:     alice,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}

	// Build a valid Merkle tree for MerkleChallenge subtests.
	aliceLeaf := "gas-leaf-" + alice
	bobLeaf := "gas-leaf-" + bob
	charlieLeaf := "gas-leaf-" + charlie
	rootHex, leafHashes, levelTwoHashes := buildTestMerkleTree([]string{aliceLeaf, bobLeaf, charlieLeaf, charlieLeaf})
	aliceAunts := []*types.MerklePathItem{
		{Aunt: hex.EncodeToString(leafHashes[1]), OnRight: true},
		{Aunt: hex.EncodeToString(levelTwoHashes[1]), OnRight: true},
	}

	ethApproval := &types.CollectionApproval{
		ApprovalId: "pq-gas-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{
					Signer:             pubValidHex,
					ChallengeTrackerId: "pq-gas-ch",
					Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
				},
			},
		},
	}
	merkleApproval := &types.CollectionApproval{
		ApprovalId: "pq-gas-merkle",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                rootHex,
					ExpectedProofLength: sdkmath.NewUint(2),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "pq-gas-m",
					LeafSigner:          pubValidHex,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
				},
			},
		},
	}

	// (a) 0 proofs on ML-DSA-65 challenges must perform 0 pubkey unpacks and consume 0 gas.
	suite.Run("ZeroProofsNoUnpack", func() {
		ctx := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		instrumented, unpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, err := instrumented.HandleETHSignatureChallenges(ctx, sdkmath.NewUint(1), &types.Transfer{}, ethApproval, meta, nil)
		suite.Require().Error(err)
		_, _, err = instrumented.HandleMerkleChallenges(ctx, sdkmath.NewUint(1), &types.Transfer{}, merkleApproval, meta, true)
		suite.Require().Error(err)
		suite.Require().Equal(int64(0), unpacks.Load(), "0 proofs must not unpack ML-DSA-65 public keys")
		suite.Require().Equal(uint64(0), ctx.GasMeter().GasConsumed(), "0 proofs must not consume pubkey unpack or verify gas")

		// Non-ML-DSA-65-length proofs (e.g. ETH-sized signatures) must also skip unpacking.
		ctx2 := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		ethSizedSig := "0x" + strings.Repeat("ab", 65)
		instrumented2, unpacks2 := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, err = instrumented2.HandleETHSignatureChallenges(
			ctx2,
			sdkmath.NewUint(1),
			&types.Transfer{EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "n1", Signature: ethSizedSig}}},
			ethApproval,
			meta,
			nil,
		)
		suite.Require().Error(err)
		_, _, err = instrumented2.HandleMerkleChallenges(
			ctx2,
			sdkmath.NewUint(1),
			&types.Transfer{MerkleProofs: []*types.MerkleProof{{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: ethSizedSig}}},
			merkleApproval,
			meta,
			true,
		)
		suite.Require().Error(err)
		suite.Require().Equal(int64(0), unpacks2.Load(), "non-ML-DSA-65-length proofs must not unpack ML-DSA-65 public keys")
		suite.Require().Equal(uint64(0), ctx2.GasMeter().GasConsumed())
	})

	// (b) Valid-length proofs with invalid trailing hex must consume gas strictly proportional to proof count.
	suite.Run("InvalidTrailingHexBilledProportionally", func() {
		// Exact ML-DSA-65 hex length (0x + 6618 chars) with invalid hex at the very end.
		malformedTailSig := "0x" + strings.Repeat("ab", 3308) + "zz"

		runETHMalformed := func(n int) (uint64, int64) {
			proofs := make([]*types.ETHSignatureProof, n)
			for i := 0; i < n; i++ {
				proofs[i] = &types.ETHSignatureProof{Nonce: fmt.Sprintf("n-%d", i), Signature: malformedTailSig}
			}
			ctx := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
			instrumented, unpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
			_, err := instrumented.HandleETHSignatureChallenges(ctx, sdkmath.NewUint(1), &types.Transfer{EthSignatureProofs: proofs}, ethApproval, meta, nil)
			suite.Require().Error(err)
			return ctx.GasMeter().GasConsumed(), unpacks.Load()
		}

		gas1, unpacks1 := runETHMalformed(1)
		gas5, unpacks5 := runETHMalformed(5)
		suite.Require().Equal(int64(0), unpacks1)
		suite.Require().Equal(int64(0), unpacks5)
		suite.Require().Equal(types.MLDSA65SignatureDecodeGas, gas1)
		suite.Require().Equal(5*types.MLDSA65SignatureDecodeGas, gas5)

		runMerkleMalformed := func(n int) (uint64, int64) {
			proofs := make([]*types.MerkleProof, n)
			for i := 0; i < n; i++ {
				proofs[i] = &types.MerkleProof{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: malformedTailSig}
			}
			ctx := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
			instrumented, unpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
			_, _, err := instrumented.HandleMerkleChallenges(ctx, sdkmath.NewUint(1), &types.Transfer{MerkleProofs: proofs}, merkleApproval, meta, true)
			suite.Require().Error(err)
			return ctx.GasMeter().GasConsumed(), unpacks.Load()
		}

		mGas1, mUnpacks1 := runMerkleMalformed(1)
		mGas5, mUnpacks5 := runMerkleMalformed(5)
		suite.Require().Equal(int64(0), mUnpacks1)
		suite.Require().Equal(int64(0), mUnpacks5)
		suite.Require().Equal(types.MLDSA65SignatureDecodeGas, mGas1)
		suite.Require().Equal(5*types.MLDSA65SignatureDecodeGas, mGas5)
	})

	// (c) Multi-proof verification must unpack the public key only once per challenge.
	suite.Run("MultiProofUnpacksOncePerChallenge", func() {
		const numWrong = 4
		ethProofs := make([]*types.ETHSignatureProof, 0, numWrong+1)
		for i := 0; i < numWrong; i++ {
			nonce := fmt.Sprintf("wrong-%d", i)
			msg := types.ETHSignatureChallengeMessage("bitbadges-1", nonce, alice, "1", "", "collection", "pq-gas-eth", "pq-gas-ch")
			ethProofs = append(ethProofs, &types.ETHSignatureProof{
				Nonce:     nonce,
				Signature: signMLDSA65Hex(privWrong, msg, true),
			})
		}
		validNonce := "valid-final"
		validEthMsg := types.ETHSignatureChallengeMessage("bitbadges-1", validNonce, alice, "1", "", "collection", "pq-gas-eth", "pq-gas-ch")
		ethProofs = append(ethProofs, &types.ETHSignatureProof{
			Nonce:     validNonce,
			Signature: signMLDSA65Hex(privValid, validEthMsg, true),
		})

		ctxETH := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		instrumentedETH, ethUnpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, err := instrumentedETH.HandleETHSignatureChallenges(ctxETH, sdkmath.NewUint(1), &types.Transfer{EthSignatureProofs: ethProofs}, ethApproval, meta, nil)
		suite.Require().NoError(err)
		suite.Require().Equal(int64(1), ethUnpacks.Load(), "5-proof ETHSignatureChallenge must unpack ML-DSA-65 pubkey exactly once")
		expectedMinETHGas := types.MLDSA65PubKeyUnpackGas + uint64(len(ethProofs))*(types.MLDSA65SignatureDecodeGas+types.MLDSA65SignatureVerifyGas)
		suite.Require().GreaterOrEqual(ctxETH.GasMeter().GasConsumed(), expectedMinETHGas)

		// Compare 5 failing proofs vs 1 failing proof to confirm unpack gas is charged once (not per proof).
		ctxFail1 := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		instrumentedFail1, uFail1 := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, err = instrumentedFail1.HandleETHSignatureChallenges(ctxFail1, sdkmath.NewUint(1), &types.Transfer{EthSignatureProofs: ethProofs[:1]}, ethApproval, meta, nil)
		suite.Require().Error(err)

		ctxFail4 := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		instrumentedFail4, uFail4 := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, err = instrumentedFail4.HandleETHSignatureChallenges(ctxFail4, sdkmath.NewUint(1), &types.Transfer{EthSignatureProofs: ethProofs[:numWrong]}, ethApproval, meta, nil)
		suite.Require().Error(err)

		suite.Require().Equal(int64(1), uFail1.Load())
		suite.Require().Equal(int64(1), uFail4.Load())
		suite.Require().Equal(types.MLDSA65PubKeyUnpackGas+types.MLDSA65SignatureDecodeGas+types.MLDSA65SignatureVerifyGas, ctxFail1.GasMeter().GasConsumed())
		suite.Require().Equal(types.MLDSA65PubKeyUnpackGas+numWrong*(types.MLDSA65SignatureDecodeGas+types.MLDSA65SignatureVerifyGas), ctxFail4.GasMeter().GasConsumed())

		// Same single-unpack guarantee for MerkleChallenge with ML-DSA-65 leaf signer.
		leafMsg := types.MerkleLeafSignatureMessage("bitbadges-1", aliceLeaf, alice, "1", "", "collection", "pq-gas-merkle", "pq-gas-m")
		wrongLeafSig := signMLDSA65Hex(privWrong, leafMsg, true)
		validLeafSig := signMLDSA65Hex(privValid, leafMsg, true)

		merkleProofs := make([]*types.MerkleProof, 0, numWrong+1)
		for i := 0; i < numWrong; i++ {
			merkleProofs = append(merkleProofs, &types.MerkleProof{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: wrongLeafSig})
		}
		merkleProofs = append(merkleProofs, &types.MerkleProof{Leaf: aliceLeaf, Aunts: aliceAunts, LeafSignature: validLeafSig})

		ctxMerkle := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		instrumentedMerkle, merkleUnpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
		_, _, err = instrumentedMerkle.HandleMerkleChallenges(ctxMerkle, sdkmath.NewUint(1), &types.Transfer{MerkleProofs: merkleProofs}, merkleApproval, meta, true)
		suite.Require().NoError(err)
		suite.Require().Equal(int64(1), merkleUnpacks.Load(), "5-proof MerkleChallenge must unpack ML-DSA-65 leaf signer pubkey exactly once")
		expectedMinMerkleGas := types.MLDSA65PubKeyUnpackGas +
			uint64(len(merkleProofs))*(types.MLDSA65SignatureDecodeGas+types.MLDSA65SignatureVerifyGas) +
			types.MerklePathBaseGas + uint64(len(aliceAunts))*types.MerklePathStepGas
		suite.Require().GreaterOrEqual(ctxMerkle.GasMeter().GasConsumed(), expectedMinMerkleGas)

		// Concurrent instance-scoped instrumentation has no shared mutable package state.
		var wg sync.WaitGroup
		const workers = 4
		counts := make([]int64, workers)
		errs := make([]error, workers)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				c := suite.ctx.WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
				kCopy, cnt := keeper.WithMLDSA65PubKeyUnpackCounter(*suite.app.TokenizationKeeper)
				_, _, errs[idx] = kCopy.HandleMerkleChallenges(c, sdkmath.NewUint(1), &types.Transfer{MerkleProofs: merkleProofs}, merkleApproval, meta, true)
				counts[idx] = cnt.Load()
			}(w)
		}
		wg.Wait()
		for w := 0; w < workers; w++ {
			suite.Require().NoError(errs[w])
			suite.Require().Equal(int64(1), counts[w])
		}
	})

	// (d) Native validators enforce challenge count caps and reject duplicate ChallengeTrackerIds.
	suite.Run("ChallengeCountCapsAndDuplicateTrackerIds", func() {
		tooManyETH := make([]*types.ETHSignatureChallenge, types.MaxETHSignatureChallenges+1)
		for i := range tooManyETH {
			tooManyETH[i] = &types.ETHSignatureChallenge{
				Signer:             pubValidHex,
				ChallengeTrackerId: fmt.Sprintf("ch-%d", i),
				Algorithm:          types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
			}
		}
		suite.Require().Error(types.ValidateETHSignatureChallenges(tooManyETH))
		suite.Require().NoError(types.ValidateETHSignatureChallenges(tooManyETH[:types.MaxETHSignatureChallenges]))

		// Duplicate ChallengeTrackerId rejected in ValidateETHSignatureChallenges.
		suite.Require().Error(types.ValidateETHSignatureChallenges([]*types.ETHSignatureChallenge{
			{Signer: pubValidHex, ChallengeTrackerId: "dup-id", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
			{Signer: pubValidHex, ChallengeTrackerId: "dup-id", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
		}))
		suite.Require().Error(types.ValidateETHSignatureChallenges([]*types.ETHSignatureChallenge{
			{Signer: pubValidHex, ChallengeTrackerId: "", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
			{Signer: pubValidHex, ChallengeTrackerId: "", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
		}))

		// Challenge count cap in ValidateMerkleChallenges.
		tooManyMerkle := make([]*types.MerkleChallenge, types.MaxMerkleChallenges+1)
		for i := range tooManyMerkle {
			tooManyMerkle[i] = &types.MerkleChallenge{
				Root:                rootHex,
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  fmt.Sprintf("m-%d", i),
				LeafSigner:          pubValidHex,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
			}
		}
		suite.Require().Error(types.ValidateMerkleChallenges(tooManyMerkle, false, ""))
		suite.Require().NoError(types.ValidateMerkleChallenges(tooManyMerkle[:types.MaxMerkleChallenges], false, ""))
	})
}
