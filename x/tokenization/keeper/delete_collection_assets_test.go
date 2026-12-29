package keeper_test

import (
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (suite *TestSuite) TestDeleteCollectionRefusesMintEscrowCoins() {
	ctx := sdk.WrapSDKContext(suite.ctx)
	suite.Require().NoError(CreateCollections(suite, ctx, GetTransferableCollectionToCreateAllMintedToCreator(bob)))
	collection, err := GetCollection(suite, ctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	escrow := sdk.MustAccAddressFromBech32(collection.MintEscrowAddress)
	coins := sdk.NewCoins(sdk.NewInt64Coin("ubadge", 1))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", coins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", escrow, coins))
	msg := &types.MsgDeleteCollection{Creator: bob, CollectionId: collection.CollectionId}
	suite.Require().ErrorContains(DeleteCollection(suite, ctx, msg), "mint escrow")
	_, err = GetCollection(suite, ctx, collection.CollectionId)
	suite.Require().NoError(err)
	suite.Require().Equal(coins, suite.app.BankKeeper.GetAllBalances(suite.ctx, escrow))
	suite.Require().NoError(suite.app.BankKeeper.SendCoins(suite.ctx, escrow, sdk.MustAccAddressFromBech32(bob), coins))
	suite.Require().NoError(DeleteCollection(suite, ctx, msg))
}

func (suite *PoolIntegrationTestSuite) TestDeleteCollectionRefusesAliasSupply() {
	collection, denom, err := suite.createCollectionWithAliasPath(bob, "delete-test")
	suite.Require().NoError(err)
	coins := sdk.NewCoins(sdk.NewInt64Coin(denom, 1))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "tokenization", coins))
	msg := &types.MsgDeleteCollection{Creator: bob, CollectionId: collection.CollectionId}
	suite.Require().ErrorContains(DeleteCollection(&suite.BaseTestSuite, suite.ctx, msg), "alias")
	suite.Require().NoError(suite.app.BankKeeper.BurnCoins(suite.ctx, "tokenization", coins))
	suite.Require().NoError(DeleteCollection(&suite.BaseTestSuite, suite.ctx, msg))
}

func (suite *PoolIntegrationTestSuite) TestDeleteCollectionRefusesRegisteredAliasPoolWithNoBankSupply() {
	collection, denom, err := suite.createCollectionWithAliasPath(bob, "pooled-alias")
	suite.Require().NoError(err)
	pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{SwapFee: sdkmath.LegacyZeroDec(), ExitFee: sdkmath.LegacyZeroDec()}, []balancer.PoolAsset{
		{Token: sdk.NewInt64Coin(denom, 100), Weight: sdkmath.OneInt()},
		{Token: sdk.NewInt64Coin("ubadge", 100), Weight: sdkmath.OneInt()},
	}, suite.ctx.BlockTime())
	suite.Require().NoError(err)
	suite.Require().NoError(suite.app.GammKeeper.OverwritePoolV15MigrationUnsafe(suite.ctx, &pool))
	suite.Require().True(suite.app.BankKeeper.GetSupply(suite.ctx, denom).IsZero())
	suite.Require().ErrorContains(DeleteCollection(&suite.BaseTestSuite, suite.ctx, &types.MsgDeleteCollection{Creator: bob, CollectionId: collection.CollectionId}), "pool")
	_, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, collection.CollectionId)
	suite.Require().True(found)
}

func (suite *PoolIntegrationTestSuite) TestDeleteCollectionRefusesDynamicWrapperPoolPrefix() {
	tests := []struct {
		name           string
		templateDenom  string
		concreteSuffix string
	}{
		{
			name:           "trailing_id_placeholder",
			templateDenom:  "dyn-{id}",
			concreteSuffix: "dyn-1",
		},
		{
			name:           "leading_id_placeholder",
			templateDenom:  "{id}-suf",
			concreteSuffix: "7-suf",
		},
	}

	for _, tc := range tests {
		suite.Run(tc.name, func() {
			suite.SetupTest()
			wctx := sdk.WrapSDKContext(suite.ctx)

			// Create collection 1 with dynamic wrapper path and collection 2 with the same template.
			col1, _ := placeholderTestCollection(tc.templateDenom, true)
			suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, col1))
			col2, _ := placeholderTestCollection(tc.templateDenom, true)
			suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, col2))

			// Register a GAMM pool referencing collection 1's concrete dynamic wrapped denom.
			concreteDenom := "badges:1:" + tc.concreteSuffix
			pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
				SwapFee: sdkmath.LegacyZeroDec(),
				ExitFee: sdkmath.LegacyZeroDec(),
			}, []balancer.PoolAsset{
				{Token: sdk.NewInt64Coin(concreteDenom, 100), Weight: sdkmath.OneInt()},
				{Token: sdk.NewInt64Coin("ubadge", 100), Weight: sdkmath.OneInt()},
			}, suite.ctx.BlockTime())
			suite.Require().NoError(err)
			suite.Require().NoError(suite.app.GammKeeper.OverwritePoolV15MigrationUnsafe(suite.ctx, &pool))

			// Deleting collection 1 must fail because a pool exists for its dynamic wrapper prefix.
			err = DeleteCollection(&suite.BaseTestSuite, wctx, &types.MsgDeleteCollection{
				Creator:      bob,
				CollectionId: sdkmath.NewUint(1),
			})
			suite.Require().ErrorContains(err, "pool")
			_, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(1))
			suite.Require().True(found, "collection 1 must not be deleted while dynamic wrapper pool exists")

			// Deleting collection 2 must succeed because the pool belongs to collection 1, not collection 2.
			suite.Require().NoError(DeleteCollection(&suite.BaseTestSuite, wctx, &types.MsgDeleteCollection{
				Creator:      bob,
				CollectionId: sdkmath.NewUint(2),
			}))
		})
	}
}
