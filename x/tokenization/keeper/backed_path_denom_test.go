package keeper_test

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func (suite *TestSuite) TestBackedPathCreationRejectsMalformedDenom() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	badDenoms := []string{"", "x", "1bad", "bad denom", "badgeslp:1:foo", appparams.ExtendedCoinUnit}

	for _, denom := range badDenoms {
		collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
		collectionsToCreate[0].Transfers = []*types.Transfer{}
		filtered := []*types.CollectionApproval{}
		for _, approval := range collectionsToCreate[0].CollectionApprovals {
			if approval.FromListId != "Mint" {
				filtered = append(filtered, approval)
			}
		}
		collectionsToCreate[0].CollectionApprovals = filtered
		collectionsToCreate[0].Invariants = &types.InvariantsAddObject{
			CosmosCoinBackedPath: &types.CosmosCoinBackedPathAddObject{
				Conversion: &types.Conversion{
					SideA: &types.ConversionSideAWithDenom{
						Amount: sdkmath.NewUint(1),
						Denom:  denom,
					},
					SideB: []*types.Balance{{
						Amount:         sdkmath.NewUint(1),
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					}},
				},
			},
		}

		err := CreateCollections(suite, wctx, collectionsToCreate)
		suite.Require().Error(err, "expected creation to reject denom %q", denom)
		suite.Require().ErrorIs(err, types.ErrInvalidRequest, "expected ErrInvalidRequest for denom %q", denom)
	}
}

func (suite *TestSuite) TestHandleSpecialAddressBackingRejectsMalformedDenomWithoutPanic() {
	// Construct a synthetic collection with malformed SideA.Denom to exercise the defensive
	// keeper-level check before sdk.NewCoin is called.
	specialAddr := alice
	transferBalances := []*types.Balance{{
		Amount:         sdkmath.NewUint(1),
		TokenIds:       GetOneUintRange(),
		OwnershipTimes: GetFullUintRanges(),
	}}

	for _, badDenom := range []string{"x", "1bad", "bad denom"} {
		col := &types.TokenCollection{
			CollectionId: sdkmath.NewUint(1),
			Invariants: &types.CollectionInvariants{
				CosmosCoinBackedPath: &types.CosmosCoinBackedPath{
					Address: specialAddr,
					Conversion: &types.Conversion{
						SideA: &types.ConversionSideAWithDenom{
							Amount: sdkmath.NewUint(1),
							Denom:  badDenom,
						},
						SideB: types.DeepCopyBalances(transferBalances),
					},
				},
			},
		}

		// Backing direction: tokens sent TO special address.
		suite.Require().NotPanics(func() {
			err := suite.app.TokenizationKeeper.HandleSpecialAddressBacking(
				suite.ctx,
				col,
				transferBalances,
				bob,
				specialAddr,
				bob,
			)
			suite.Require().Error(err, "expected backing error for denom %q", badDenom)
			suite.Require().ErrorIs(err, keeper.ErrInvalidConversion, "expected ErrInvalidConversion for denom %q", badDenom)
		})

		// Unbacking direction: tokens sent FROM special address.
		suite.Require().NotPanics(func() {
			err := suite.app.TokenizationKeeper.HandleSpecialAddressBacking(
				suite.ctx,
				col,
				transferBalances,
				specialAddr,
				bob,
				bob,
			)
			suite.Require().Error(err, "expected unbacking error for denom %q", badDenom)
			suite.Require().ErrorIs(err, keeper.ErrInvalidConversion, "expected ErrInvalidConversion for denom %q", badDenom)
		})
	}
}
