package keeper_test

import (
	"bytes"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestUniversalUpdateCollection_InvariantsImmutableWithApprovalsUpdate(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	creator := sdk.AccAddress(bytes.Repeat([]byte{0x31}, 20)).String()
	fullTimes := GetFullUintRanges()
	tokenOne := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	res, err := suite.msgServer.CreateCollection(suite.ctx, &types.MsgCreateCollection{
		Creator:       creator,
		Manager:       creator,
		ValidTokenIds: tokenOne,
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes:      true,
			MaxSupplyPerId:              sdkmath.NewUint(1),
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		CollectionPermissions: &types.CollectionPermissions{},
	})
	require.NoError(t, err)

	// Attempting to supply msg.Invariants alongside UpdateCollectionApprovals on an existing
	// collection must fail fast with ErrInvariantsImmutable without mutating stored invariants.
	_, err = suite.msgServer.UniversalUpdateCollection(suite.ctx, &types.MsgUniversalUpdateCollection{
		Creator:                   creator,
		CollectionId:              res.CollectionId,
		UpdateCollectionApprovals: true,
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes:      false,
			MaxSupplyPerId:              sdkmath.NewUint(0),
			NoForcefulPostMintTransfers: false,
			DisablePoolCreation:         false,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "custom-times-forceful",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
	})
	require.Error(t, err)
	require.ErrorIs(t, err, keeper.ErrInvariantsImmutable)

	stored, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, res.CollectionId)
	require.True(t, found)
	require.NotNil(t, stored.Invariants)
	require.True(t, stored.Invariants.NoCustomOwnershipTimes)
	require.True(t, stored.Invariants.MaxSupplyPerId.Equal(sdkmath.NewUint(1)))
	require.True(t, stored.Invariants.NoForcefulPostMintTransfers)
	require.True(t, stored.Invariants.DisablePoolCreation)
	require.Empty(t, stored.CollectionApprovals)
}
