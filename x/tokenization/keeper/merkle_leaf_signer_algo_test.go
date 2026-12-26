package keeper_test

import (
	"encoding/hex"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationmodule "github.com/bitbadges/bitbadgeschain/x/tokenization/module"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestValidateMerkleChallenges_RequiresExplicitLeafSignerAlgorithm(t *testing.T) {
	_, ethAddr, err := generateTestETHPrivateKey()
	require.NoError(t, err)
	_, mldsaPubHex := deterministicMLDSA65Key(77)

	t.Run("rejects_leaf_signer_with_unspecified_algorithm", func(t *testing.T) {
		err := types.ValidateMerkleChallenges([]*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				LeafSigner:          ethAddr,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
			},
		}, false, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")
	})

	t.Run("allows_empty_leaf_signer_with_unspecified_algorithm", func(t *testing.T) {
		err := types.ValidateMerkleChallenges([]*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				LeafSigner:          "",
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
			},
		}, false, "")
		require.NoError(t, err)
	})

	t.Run("allows_explicit_eth_and_mldsa_algorithms", func(t *testing.T) {
		err := types.ValidateMerkleChallenges([]*types.MerkleChallenge{
			{
				Root:                "abcd",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  "eth-leaf",
				LeafSigner:          ethAddr,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
			},
			{
				Root:                "ef01",
				ExpectedProofLength: sdkmath.NewUint(2),
				MaxUsesPerLeaf:      sdkmath.NewUint(1),
				ChallengeTrackerId:  "mldsa-leaf",
				LeafSigner:          mldsaPubHex,
				LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
			},
		}, false, "")
		require.NoError(t, err)
	})
}

func TestMerkleChallengeLeafSignerAlgorithm_MessagesAndLegacyRuntime(t *testing.T) {
	app := bitbadgesapp.Setup(false)
	ctx := app.BaseApp.NewContext(false).WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
	msgServer := keeper.NewMsgServerImpl(app.TokenizationKeeper)

	for _, addrStr := range []string{alice, bob} {
		addr := sdk.MustAccAddressFromBech32(addrStr)
		if app.AccountKeeper.GetAccount(ctx, addr) == nil {
			app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, addr))
		}
	}

	privHex, ethAddr, err := generateTestETHPrivateKey()
	require.NoError(t, err)

	aliceLeaf := "leaf-" + alice
	bobLeaf := "leaf-" + bob
	charlieLeaf := "leaf-" + charlie
	rootHex, leafHashes, levelTwoHashes := buildTestMerkleTree([]string{aliceLeaf, bobLeaf, charlieLeaf, charlieLeaf})
	aliceAunts := []*types.MerklePathItem{
		{Aunt: hex.EncodeToString(leafHashes[1]), OnRight: true},
		{Aunt: hex.EncodeToString(levelTwoHashes[1]), OnRight: true},
	}

	// New collection approval with LeafSigner != "" and UNSPECIFIED algorithm is rejected.
	unspecifiedMsg := &types.MsgUniversalUpdateCollection{
		Creator:                   alice,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             GetFullUintRanges(),
		CollectionPermissions:     &types.CollectionPermissions{},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "unspecified-leaf-signer",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MerkleChallenges: []*types.MerkleChallenge{
						{
							Root:                rootHex,
							ExpectedProofLength: sdkmath.NewUint(2),
							MaxUsesPerLeaf:      sdkmath.NewUint(1),
							LeafSigner:          ethAddr,
							LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
						},
					},
				},
			},
		},
	}
	require.Error(t, unspecifiedMsg.ValidateBasic())
	_, err = msgServer.UniversalUpdateCollection(ctx, unspecifiedMsg)
	require.Error(t, err)

	// New collection approval with explicit ETH_SECP256K1 algorithm succeeds.
	explicitMsg := *unspecifiedMsg
	explicitApproval := *unspecifiedMsg.CollectionApprovals[0]
	explicitCriteria := *unspecifiedMsg.CollectionApprovals[0].ApprovalCriteria
	explicitCriteria.MerkleChallenges = []*types.MerkleChallenge{
		{
			Root:                rootHex,
			ExpectedProofLength: sdkmath.NewUint(2),
			MaxUsesPerLeaf:      sdkmath.NewUint(1),
			ChallengeTrackerId:  "explicit-ch",
			LeafSigner:          ethAddr,
			LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
		},
	}
	explicitApproval.ApprovalCriteria = &explicitCriteria
	explicitMsg.CollectionApprovals = []*types.CollectionApproval{&explicitApproval}
	require.NoError(t, explicitMsg.ValidateBasic())
	createRes, err := msgServer.UniversalUpdateCollection(ctx, &explicitMsg)
	require.NoError(t, err)

	// Updating user approvals with LeafSigner != "" and UNSPECIFIED algorithm is rejected.
	userUpdateMsg := &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            createRes.CollectionId,
		UpdateOutgoingApprovals: true,
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ApprovalId:        "user-unspecified-leaf",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					MerkleChallenges: []*types.MerkleChallenge{
						{
							Root:                rootHex,
							ExpectedProofLength: sdkmath.NewUint(2),
							MaxUsesPerLeaf:      sdkmath.NewUint(1),
							LeafSigner:          ethAddr,
							LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
						},
					},
				},
			},
		},
	}
	require.Error(t, userUpdateMsg.ValidateBasic())

	// Legacy stored approval imported via InitGenesis with UNSPECIFIED algorithm still loads
	// and verifies legacy leaf signatures at runtime.
	legacyCol, found := app.TokenizationKeeper.GetCollectionFromStore(ctx, createRes.CollectionId)
	require.True(t, found)
	legacyCol.CollectionApprovals[0].ApprovalCriteria.MerkleChallenges[0].LeafSignerAlgorithm = types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED
	require.NoError(t, app.TokenizationKeeper.SetCollectionInStore(ctx, legacyCol, true))

	exported := tokenizationmodule.ExportGenesis(ctx, *app.TokenizationKeeper)
	require.NoError(t, exported.Validate())

	app2 := bitbadgesapp.Setup(false)
	ctx2 := app2.BaseApp.NewContext(false).WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
	tokenizationmodule.InitGenesis(ctx2, *app2.TokenizationKeeper, *exported)

	reloadedCol, found := app2.TokenizationKeeper.GetCollectionFromStore(ctx2, createRes.CollectionId)
	require.True(t, found)
	require.Equal(t, types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, reloadedCol.CollectionApprovals[0].ApprovalCriteria.MerkleChallenges[0].LeafSignerAlgorithm)

	legacySig, err := signEIP191Hex(privHex, aliceLeaf+"-"+alice)
	require.NoError(t, err)

	_, _, err = app2.TokenizationKeeper.HandleMerkleChallenges(
		ctx2,
		createRes.CollectionId,
		&types.Transfer{
			MerkleProofs: []*types.MerkleProof{
				{
					Leaf:          aliceLeaf,
					Aunts:         aliceAunts,
					LeafSignature: legacySig,
				},
			},
		},
		reloadedCol.CollectionApprovals[0],
		keeper.TransferMetadata{
			InitiatedBy:     alice,
			ApproverAddress: "",
			ApprovalLevel:   "collection",
		},
		true,
	)
	require.NoError(t, err, "legacy stored UNSPECIFIED leafSigner approval must continue verifying at runtime")
}
