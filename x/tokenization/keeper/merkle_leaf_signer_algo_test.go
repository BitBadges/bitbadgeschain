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

func setupLegacyCollectionWithInvariants(
	t *testing.T,
	app *bitbadgesapp.App,
	ctx sdk.Context,
	msgServer types.MsgServer,
	ethAddr string,
	rootHex string,
	extraApprovals ...*types.CollectionApproval,
) sdkmath.Uint {
	t.Helper()

	approvals := []*types.CollectionApproval{
		{
			ApprovalId:        "legacy-leaf-signer",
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
						ChallengeTrackerId:  "legacy-ch",
						LeafSigner:          ethAddr,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					},
				},
			},
		},
	}
	approvals = append(approvals, extraApprovals...)

	createRes, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
		Creator:                   alice,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             GetFullUintRanges(),
		CollectionPermissions:     &types.CollectionPermissions{},
		UpdateCollectionApprovals: true,
		CollectionApprovals:       approvals,
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes: true,
		},
	})
	require.NoError(t, err)

	// Rewrite the stored approval to simulate a pre-existing legacy UNSPECIFIED leafSigner approval.
	col, found := app.TokenizationKeeper.GetCollectionFromStore(ctx, createRes.CollectionId)
	require.True(t, found)
	col.CollectionApprovals[0].ApprovalCriteria.MerkleChallenges[0].LeafSignerAlgorithm = types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED
	require.NoError(t, app.TokenizationKeeper.SetCollectionInStore(ctx, col, true))

	return createRes.CollectionId
}

func TestMerkleChallengeLeafSignerAlgorithm_EnforcedOnNewAndModifiedApprovals(t *testing.T) {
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
	_, mldsaPubHex := deterministicMLDSA65Key(77)

	aliceLeaf := "leaf-" + alice
	bobLeaf := "leaf-" + bob
	charlieLeaf := "leaf-" + charlie
	rootHex, leafHashes, levelTwoHashes := buildTestMerkleTree([]string{aliceLeaf, bobLeaf, charlieLeaf, charlieLeaf})
	aliceAunts := []*types.MerklePathItem{
		{Aunt: hex.EncodeToString(leafHashes[1]), OnRight: true},
		{Aunt: hex.EncodeToString(levelTwoHashes[1]), OnRight: true},
	}

	t.Run("rejects_new_collection_with_unspecified_leaf_signer", func(t *testing.T) {
		_, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetFullUintRanges(),
			CollectionPermissions:     &types.CollectionPermissions{},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "new-unspecified",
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
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")

		// MsgCreateCollection routes through UniversalUpdateCollection and also rejects UNSPECIFIED leafSigner.
		_, err = msgServer.CreateCollection(ctx, &types.MsgCreateCollection{
			Creator:               alice,
			ValidTokenIds:         GetFullUintRanges(),
			CollectionPermissions: &types.CollectionPermissions{},
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "create-unspecified",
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
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")

		// Explicit ETH_SECP256K1 and ML_DSA_65 algorithms pass on new collection creation.
		_, err = msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetFullUintRanges(),
			CollectionPermissions:     &types.CollectionPermissions{},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "new-explicit",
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
								ChallengeTrackerId:  "eth-ch",
								LeafSigner:          ethAddr,
								LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
							},
							{
								Root:                rootHex,
								ExpectedProofLength: sdkmath.NewUint(2),
								MaxUsesPerLeaf:      sdkmath.NewUint(1),
								ChallengeTrackerId:  "mldsa-ch",
								LeafSigner:          mldsaPubHex,
								LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
							},
						},
					},
				},
			},
		})
		require.NoError(t, err)
	})

	t.Run("unrelated_collection_update_succeeds_with_invariants_and_legacy_approval", func(t *testing.T) {
		colId := setupLegacyCollectionWithInvariants(t, app, ctx, msgServer, ethAddr, rootHex)

		_, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                  alice,
			CollectionId:             colId,
			UpdateCollectionMetadata: true,
			CollectionMetadata: &types.CollectionMetadata{
				Uri: "ipfs://updated-metadata",
			},
		})
		require.NoError(t, err, "unrelated metadata update on legacy collection with invariants must succeed")
	})

	t.Run("transfer_triggering_auto_deletion_succeeds_alongside_legacy_approval", func(t *testing.T) {
		autoDeleteApproval := &types.CollectionApproval{
			ApprovalId:        "one-use-open",
			FromListId:        "Mint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				AutoDeletionOptions: &types.AutoDeletionOptions{
					AfterOneUse: true,
				},
			},
		}
		colId := setupLegacyCollectionWithInvariants(t, app, ctx, msgServer, ethAddr, rootHex, autoDeleteApproval)

		_, err := msgServer.TransferTokens(ctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: colId,
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances: []*types.Balance{
						{
							Amount:         sdkmath.OneUint(),
							TokenIds:       GetOneUintRange(),
							OwnershipTimes: GetFullUintRanges(),
						},
					},
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{
							ApprovalId:      "one-use-open",
							ApprovalLevel:   "collection",
							ApproverAddress: "",
							Version:         sdkmath.ZeroUint(),
						},
					},
				},
			},
		})
		require.NoError(t, err, "auto-deletion transfer on legacy collection with invariants must succeed")

		col, found := app.TokenizationKeeper.GetCollectionFromStore(ctx, colId)
		require.True(t, found)
		require.Len(t, col.CollectionApprovals, 1)
		require.Equal(t, "legacy-leaf-signer", col.CollectionApprovals[0].ApprovalId)
	})

	t.Run("preserving_unchanged_legacy_approval_succeeds_while_modifying_merkle_challenges_fails", func(t *testing.T) {
		colId := setupLegacyCollectionWithInvariants(t, app, ctx, msgServer, ethAddr, rootHex)

		col, found := app.TokenizationKeeper.GetCollectionFromStore(ctx, colId)
		require.True(t, found)
		unchangedLegacy := col.CollectionApprovals[0]

		// Adding a second approval alongside the unchanged legacy approval succeeds.
		secondApproval := &types.CollectionApproval{
			ApprovalId:        "second-open",
			FromListId:        "Mint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		}
		_, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              colId,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*types.CollectionApproval{unchangedLegacy, secondApproval},
		})
		require.NoError(t, err, "adding another approval while keeping unchanged legacy approval must succeed")

		// Deleting the second approval while keeping the unchanged legacy approval succeeds.
		_, err = msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              colId,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*types.CollectionApproval{unchangedLegacy},
		})
		require.NoError(t, err, "deleting another approval while keeping unchanged legacy approval must succeed")

		// Modifying the legacy approval's MerkleChallenges while keeping UNSPECIFIED is rejected.
		modifiedLegacy := *unchangedLegacy
		modifiedCriteria := *unchangedLegacy.ApprovalCriteria
		modifiedChallenge := *unchangedLegacy.ApprovalCriteria.MerkleChallenges[0]
		modifiedChallenge.Root = "deadbeef"
		modifiedCriteria.MerkleChallenges = []*types.MerkleChallenge{&modifiedChallenge}
		modifiedLegacy.ApprovalCriteria = &modifiedCriteria

		_, err = msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              colId,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*types.CollectionApproval{&modifiedLegacy},
		})
		require.Error(t, err, "modifying MerkleChallenges on legacy approval while keeping UNSPECIFIED must be rejected")
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")

		// Adding a brand-new collection approval with UNSPECIFIED leafSigner is rejected.
		newUnspecified := &types.CollectionApproval{
			ApprovalId:        "brand-new-unspecified",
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
		}
		_, err = msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              colId,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*types.CollectionApproval{unchangedLegacy, newUnspecified},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")
	})

	t.Run("user_approvals_enforce_explicit_algorithm_on_new_or_modified_and_preserve_legacy", func(t *testing.T) {
		colId := setupLegacyCollectionWithInvariants(t, app, ctx, msgServer, ethAddr, rootHex)

		// Creating a new outgoing user approval with UNSPECIFIED leafSigner is rejected.
		_, err := msgServer.UpdateUserApprovals(ctx, &types.MsgUpdateUserApprovals{
			Creator:                 bob,
			CollectionId:            colId,
			UpdateOutgoingApprovals: true,
			OutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ApprovalId:        "user-new-unspecified",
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
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")

		// Seed a legacy UNSPECIFIED outgoing approval plus a second deletable outgoing approval.
		col, found := app.TokenizationKeeper.GetCollectionFromStore(ctx, colId)
		require.True(t, found)
		legacyUserBal := &types.UserBalanceStore{
			OutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ApprovalId:        "user-legacy-leaf",
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					ApprovalCriteria: &types.OutgoingApprovalCriteria{
						MustPrioritize: true,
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
				{
					ApprovalId:        "user-other",
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
				},
			},
		}
		require.NoError(t, app.TokenizationKeeper.SetBalanceForAddress(ctx, col, bob, legacyUserBal))

		// Deleting the unrelated outgoing approval while preserving the unchanged legacy approval succeeds.
		_, err = msgServer.DeleteOutgoingApproval(ctx, &types.MsgDeleteOutgoingApproval{
			Creator:      bob,
			CollectionId: colId,
			ApprovalId:   "user-other",
		})
		require.NoError(t, err, "deleting another user approval while keeping unchanged legacy approval must succeed")

		// Modifying the legacy user approval's MerkleChallenges while keeping UNSPECIFIED is rejected.
		_, err = msgServer.SetOutgoingApproval(ctx, &types.MsgSetOutgoingApproval{
			Creator:      bob,
			CollectionId: colId,
			Approval: &types.UserOutgoingApproval{
				ApprovalId:        "user-legacy-leaf",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					MustPrioritize: true,
					MerkleChallenges: []*types.MerkleChallenge{
						{
							Root:                "cafebabe",
							ExpectedProofLength: sdkmath.NewUint(2),
							MaxUsesPerLeaf:      sdkmath.NewUint(1),
							LeafSigner:          ethAddr,
							LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
						},
					},
				},
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")

		// Incoming user approvals follow the same rule: new UNSPECIFIED rejected, unchanged legacy preserved.
		_, err = msgServer.SetIncomingApproval(ctx, &types.MsgSetIncomingApproval{
			Creator:      bob,
			CollectionId: colId,
			Approval: &types.UserIncomingApproval{
				ApprovalId:        "user-in-unspecified",
				FromListId:        "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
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
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "explicit leafSignerAlgorithm")
	})

	t.Run("legacy_stored_approval_survives_genesis_roundtrip_and_verifies_at_runtime", func(t *testing.T) {
		colId := setupLegacyCollectionWithInvariants(t, app, ctx, msgServer, ethAddr, rootHex)

		exported := tokenizationmodule.ExportGenesis(ctx, *app.TokenizationKeeper)
		require.NoError(t, exported.Validate())

		app2 := bitbadgesapp.Setup(false)
		ctx2 := app2.BaseApp.NewContext(false).WithChainID("bitbadges-1").WithGasMeter(storetypes.NewInfiniteGasMeter())
		tokenizationmodule.InitGenesis(ctx2, *app2.TokenizationKeeper, *exported)

		reloadedCol, found := app2.TokenizationKeeper.GetCollectionFromStore(ctx2, colId)
		require.True(t, found)
		require.Equal(t, types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, reloadedCol.CollectionApprovals[0].ApprovalCriteria.MerkleChallenges[0].LeafSignerAlgorithm)

		legacySig, err := signEIP191Hex(privHex, aliceLeaf+"-"+alice)
		require.NoError(t, err)

		_, _, err = app2.TokenizationKeeper.HandleMerkleChallenges(
			ctx2,
			colId,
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
	})
}
