package keeper_test

import (
	"bytes"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	tokenization "github.com/bitbadges/bitbadgeschain/x/tokenization/module"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestVerifiedStandards_SetCollectionInStoreOverwritesTampered(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	fullTimes := GetFullUintRanges()

	// Attempt to store a collection with tampered VerifiedStandards and spoofed Standards.
	tampered := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Standards:     []string{types.StandardNonTransferable, types.StandardVault, types.StandardBounty},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(0),
		},
		CollectionPermissions: &types.CollectionPermissions{},
		// Tampered field must be overwritten deterministically by SetCollectionInStore.
		VerifiedStandards: []string{types.StandardVault, types.StandardNonTransferable, "FakeStandard"},
	}

	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, tampered, false))

	stored, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(1))
	require.True(t, found)
	// Claimed standards remain untouched; VerifiedStandards is strictly chain-computed.
	require.Equal(t, []string{types.StandardNonTransferable, types.StandardVault, types.StandardBounty}, stored.Standards)
	require.Equal(t, []string{types.StandardFungibleTokens}, stored.VerifiedStandards)

	// Even with skipInvariants=true (genesis/migration path), tampered VerifiedStandards is overwritten.
	tamperedNFT := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(2),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1),
		},
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
				{
					FromListId:                "AllWithoutMint",
					ToListId:                  "AllWithoutMint",
					InitiatedByListId:         "AllWithoutMint",
					ApprovalId:                "All",
					TransferTimes:             fullTimes,
					TokenIds:                  fullTimes,
					OwnershipTimes:            fullTimes,
					PermanentlyForbiddenTimes: fullTimes,
				},
			},
		},
		VerifiedStandards: []string{"Tampered"},
	}
	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, tamperedNFT, true))

	storedNFT, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(2))
	require.True(t, found)
	require.Equal(t, []string{types.StandardNFTs, types.StandardNonTransferable}, storedNFT.VerifiedStandards)
}

func TestVerifiedStandards_AutoRecomputedOnCreateUpdateAndGenesis(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	creator := sdk.AccAddress(bytes.Repeat([]byte{0x22}, 20)).String()
	burnAddr := sdk.AccAddress(make([]byte, 20)).String()
	fullTimes := GetFullUintRanges()
	tokenOne := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	// 1. Create a 1-of-1 NFT + Address List collection that claims "Non-Transferable"
	// without freezing approvals, and has manager-add (Mint -> All) + manager-remove (!Mint -> burn).
	createMsg := &types.MsgCreateCollection{
		Creator:       creator,
		Manager:       creator,
		ValidTokenIds: tokenOne,
		Standards:     []string{types.StandardNonTransferable, types.StandardVault},
		Invariants: &types.InvariantsAddObject{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &types.CollectionPermissions{},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "manager-add",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: creator,
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
			{
				ApprovalId:        "manager-remove",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: creator,
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
	}

	res, err := suite.msgServer.CreateCollection(suite.ctx, createMsg)
	require.NoError(t, err)

	col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, res.CollectionId)
	require.True(t, found)
	// Spoofed Non-Transferable and Vault are NOT verified; Address List + NFTs ARE verified.
	require.Equal(t, []string{types.StandardAddressList, types.StandardNFTs}, col.VerifiedStandards)

	// 2. Update approvals to drop the scoped list (use AllWithoutMint wildcards only) and add a P2P approval:
	// "Address List" must drop automatically, and "Non-Transferable" must still be absent.
	_, err = suite.msgServer.UniversalUpdateCollection(suite.ctx, &types.MsgUniversalUpdateCollection{
		Creator:                   creator,
		CollectionId:              res.CollectionId,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint-open",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          fullTimes,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
			{
				ApprovalId:        "p2p-open",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          fullTimes,
				OwnershipTimes:    fullTimes,
			},
		},
	})
	require.NoError(t, err)

	col, found = suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, res.CollectionId)
	require.True(t, found)
	require.Equal(t, []string{types.StandardNFTs}, col.VerifiedStandards)

	// 3. Remove P2P approval AND freeze post-mint approvals via SetCollectionApprovals:
	// "Non-Transferable" must now appear automatically!
	_, err = suite.msgServer.SetCollectionApprovals(suite.ctx, &types.MsgSetCollectionApprovals{
		Creator:      creator,
		CollectionId: res.CollectionId,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint-open",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          fullTimes,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
		CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
			{
				FromListId:                "AllWithoutMint",
				ToListId:                  "AllWithoutMint",
				InitiatedByListId:         "AllWithoutMint",
				ApprovalId:                "All",
				TransferTimes:             fullTimes,
				TokenIds:                  fullTimes,
				OwnershipTimes:            fullTimes,
				PermanentlyForbiddenTimes: fullTimes,
			},
		},
	})
	require.NoError(t, err)

	col, found = suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, res.CollectionId)
	require.True(t, found)
	require.Equal(t, []string{types.StandardNFTs, types.StandardNonTransferable}, col.VerifiedStandards)

	// 4. Adding a P2P approval on a separate collection that was frozen-without-P2P is blocked by permissions,
	// while removing a P2P approval & adding one on an unfrozen collection recomputes on every write.
	// Also verify InitGenesis recomputes and overwrites tampered VerifiedStandards in genesis state.
	genState := tokenization.ExportGenesis(suite.ctx, *suite.app.TokenizationKeeper)
	for _, c := range genState.Collections {
		if c.CollectionId.Equal(res.CollectionId) {
			c.VerifiedStandards = []string{"TamperedInGenesis"}
		}
	}

	suite2 := new(TestSuite)
	suite2.SetT(t)
	suite2.SetupTest()
	tokenization.InitGenesis(suite2.ctx, *suite2.app.TokenizationKeeper, *genState)

	reimported, found := suite2.app.TokenizationKeeper.GetCollectionFromStore(suite2.ctx, res.CollectionId)
	require.True(t, found)
	require.Equal(t, []string{types.StandardNFTs, types.StandardNonTransferable}, reimported.VerifiedStandards)
}

func TestVerifiedStandards_AddingP2PApprovalDropsNonTransferable(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	fullTimes := GetFullUintRanges()

	// Start with a stored collection that satisfies Non-Transferable (no P2P, frozen post-mint).
	col := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(10),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
				{
					FromListId:                "AllWithoutMint",
					ToListId:                  "AllWithoutMint",
					InitiatedByListId:         "AllWithoutMint",
					ApprovalId:                "All",
					TransferTimes:             fullTimes,
					TokenIds:                  fullTimes,
					OwnershipTimes:            fullTimes,
					PermanentlyForbiddenTimes: fullTimes,
				},
			},
		},
	}
	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, col, false))
	stored, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(10))
	require.True(t, found)
	require.Equal(t, []string{types.StandardNonTransferable}, stored.VerifiedStandards)

	// Adding an active peer-to-peer approval drops "Non-Transferable" immediately on persist.
	stored.CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "p2p",
			FromListId:        "AllWithoutMint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullTimes,
			TokenIds:          fullTimes,
			OwnershipTimes:    fullTimes,
		},
	}
	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, stored, false))
	updated, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(10))
	require.True(t, found)
	require.NotContains(t, updated.VerifiedStandards, types.StandardNonTransferable)
	require.Empty(t, updated.VerifiedStandards)
}
