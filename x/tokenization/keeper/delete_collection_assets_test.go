package keeper_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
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

func TestParseDenomCollectionIdCanonical(t *testing.T) {
	validCases := []struct {
		denom string
		want  uint64
	}{
		{denom: "badgeslp:1:foo", want: 1},
		{denom: "badges:1:foo", want: 1},
		{denom: "badges:0:foo", want: 0},
		{denom: "badgeslp:0:foo", want: 0},
		{denom: "badgeslp:42:a:b", want: 42},
		{denom: "badges:18446744073709551615:max", want: 18446744073709551615},
	}
	for _, tc := range validCases {
		got, err := keeper.ParseDenomCollectionId(tc.denom)
		require.NoError(t, err, "expected canonical denom %q to parse", tc.denom)
		require.Equal(t, tc.want, got, "denom %q", tc.denom)

		gotLenient, ok := keeper.ParseDenomCollectionIdLenient(tc.denom)
		require.True(t, ok, "lenient parser should accept %q", tc.denom)
		require.Equal(t, tc.want, gotLenient, "lenient denom %q", tc.denom)
	}

	nonCanonicalCases := []struct {
		denom       string
		lenientWant uint64
		lenientOK   bool
	}{
		{denom: "", lenientOK: false},
		{denom: "badges:01", lenientOK: false},
		{denom: "badges::foo", lenientOK: false},
		{denom: "badgeslp:01:foo", lenientWant: 1, lenientOK: true},
		{denom: "badgeslp:001:foo", lenientWant: 1, lenientOK: true},
		{denom: "badges:01:foo", lenientWant: 1, lenientOK: true},
		{denom: "badges:001:foo", lenientWant: 1, lenientOK: true},
		{denom: "badges:00:foo", lenientWant: 0, lenientOK: true},
		{denom: "badgeslp:00:foo", lenientWant: 0, lenientOK: true},
		{denom: "badgeslp:+1:foo", lenientOK: false},
		{denom: "badgeslp: 1:foo", lenientOK: false},
		{denom: "badges:1 :foo", lenientOK: false},
		{denom: "badgeslp:-1:foo", lenientOK: false},
		{denom: "badgeslp:18446744073709551616:foo", lenientOK: false},
	}
	for _, tc := range nonCanonicalCases {
		_, err := keeper.ParseDenomCollectionId(tc.denom)
		require.Error(t, err, "expected non-canonical denom %q to be rejected", tc.denom)

		gotLenient, ok := keeper.ParseDenomCollectionIdLenient(tc.denom)
		require.Equal(t, tc.lenientOK, ok, "lenient ok mismatch for %q", tc.denom)
		if tc.lenientOK {
			require.Equal(t, tc.lenientWant, gotLenient, "lenient id mismatch for %q", tc.denom)
		}
	}
}

func (suite *PoolIntegrationTestSuite) TestQueriesRejectNonCanonicalCollectionDenoms() {
	collection, _, err := suite.createCollectionWithAliasPath(bob, "foo")
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewUint(1), collection.CollectionId)

	wctx := sdk.WrapSDKContext(suite.ctx)
	querier := keeper.NewQuerier(suite.app.TokenizationKeeper)

	for _, badDenom := range []string{"badgeslp:01:foo", "badgeslp:001:foo", "badges:01:foo"} {
		_, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
			Denom:   badDenom,
			Address: bob,
		})
		suite.Require().Error(err, "Keeper.GetWrappableBalances must reject %q", badDenom)

		_, err = querier.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
			Denom:   badDenom,
			Address: bob,
		})
		suite.Require().Error(err, "Querier.GetWrappableBalances must reject %q", badDenom)

		_, err = suite.app.TokenizationKeeper.ResolveDenom(wctx, &types.QueryResolveDenomRequest{
			Denom: badDenom,
		})
		suite.Require().Error(err, "ResolveDenom must reject %q", badDenom)
	}
}

func (suite *PoolIntegrationTestSuite) TestDeleteCollectionRefusesPoolWithNonCanonicalCollectionDenom() {
	tests := []struct {
		name      string
		poolDenom string
	}{
		{name: "canonical_alias_denom", poolDenom: "badgeslp:1:foo"},
		{name: "leading_zero_alias_denom", poolDenom: "badgeslp:01:foo"},
		{name: "double_leading_zero_alias_denom", poolDenom: "badgeslp:001:foo"},
		{name: "leading_zero_wrapped_denom", poolDenom: "badges:01:foo"},
	}

	for _, tc := range tests {
		suite.Run(tc.name, func() {
			suite.SetupTest()
			wctx := sdk.WrapSDKContext(suite.ctx)

			col1, _, err := suite.createCollectionWithAliasPath(bob, "foo")
			suite.Require().NoError(err)
			suite.Require().Equal(sdkmath.NewUint(1), col1.CollectionId)

			suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, GetTransferableCollectionToCreateAllMintedToCreator(bob)))
			col2, err := GetCollection(&suite.BaseTestSuite, wctx, sdkmath.NewUint(2))
			suite.Require().NoError(err)
			suite.Require().Equal(sdkmath.NewUint(2), col2.CollectionId)

			pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
				SwapFee: sdkmath.LegacyZeroDec(),
				ExitFee: sdkmath.LegacyZeroDec(),
			}, []balancer.PoolAsset{
				{Token: sdk.NewInt64Coin(tc.poolDenom, 100), Weight: sdkmath.OneInt()},
				{Token: sdk.NewInt64Coin("ubadge", 100), Weight: sdkmath.OneInt()},
			}, suite.ctx.BlockTime())
			suite.Require().NoError(err)
			suite.Require().NoError(suite.app.GammKeeper.OverwritePoolV15MigrationUnsafe(suite.ctx, &pool))

			err = DeleteCollection(&suite.BaseTestSuite, wctx, &types.MsgDeleteCollection{
				Creator:      bob,
				CollectionId: col1.CollectionId,
			})
			suite.Require().ErrorContains(err, "pool", "pool holding %q must block deletion of collection 1", tc.poolDenom)
			_, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, col1.CollectionId)
			suite.Require().True(found, "collection 1 must remain in store")

			// Collection 2 is unrelated to collection 1 and can still be deleted.
			suite.Require().NoError(DeleteCollection(&suite.BaseTestSuite, wctx, &types.MsgDeleteCollection{
				Creator:      bob,
				CollectionId: col2.CollectionId,
			}))
		})
	}
}
