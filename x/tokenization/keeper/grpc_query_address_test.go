package keeper_test

import (
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/suite"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// BalanceQueryAddressTestSuite covers the address handling of the balance queries.
type BalanceQueryAddressTestSuite struct {
	BaseTestSuite
}

func TestBalanceQueryAddressTestSuite(t *testing.T) {
	suite.Run(t, new(BalanceQueryAddressTestSuite))
}

func (suite *BalanceQueryAddressTestSuite) TestBalanceQueriesResolveHexAndRejectInvalidAddresses() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, GetTransferableCollectionToCreateAllMintedToCreator(bob)))

	bobHex := common.BytesToAddress(sdk.MustAccAddressFromBech32(bob).Bytes()).Hex()

	for _, address := range []string{bob, bobHex, strings.ToLower(bobHex)} {
		forToken, err := suite.app.TokenizationKeeper.GetBalanceForToken(wctx, &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1", Address: address, TokenId: "1",
		})
		suite.Require().NoError(err, address)
		suite.Require().Equal("1", forToken.Balance, address)

		full, err := suite.app.TokenizationKeeper.GetBalance(wctx, &types.QueryGetBalanceRequest{CollectionId: "1", Address: address})
		suite.Require().NoError(err, address)
		suite.Require().NotEmpty(full.Balance.Balances, address)
	}

	for _, address := range []string{"", "xyz", "0x1234", "0xZZZZ4E22BAE6f0e850fBAD680FD218421538AC5d", "cosmos1jmjfq0tplp9tmx4v9uemw72y4d2wa5nrjmmk3q"} {
		_, err := suite.app.TokenizationKeeper.GetBalanceForToken(wctx, &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1", Address: address, TokenId: "1",
		})
		suite.Require().Error(err, address)
		suite.Require().Equal(codes.InvalidArgument, status.Code(err), address)

		_, err = suite.app.TokenizationKeeper.GetBalance(wctx, &types.QueryGetBalanceRequest{CollectionId: "1", Address: address})
		suite.Require().Error(err, address)
		suite.Require().Equal(codes.InvalidArgument, status.Code(err), address)
	}

	for _, address := range []string{types.MintAddress, types.TotalAddress} {
		_, err := suite.app.TokenizationKeeper.GetBalance(wctx, &types.QueryGetBalanceRequest{CollectionId: "1", Address: address})
		suite.Require().NoError(err, address)
	}
}

func (suite *BalanceQueryAddressTestSuite) TestQuerierGetWrappableBalancesResolvesHexAndRejectsInvalidAddresses() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	collections := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collections[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "hexwrap",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					},
				},
			},
			Symbol:     "HEXWRAP",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "hexwrap", IsDefaultDisplay: true}},
		},
	}
	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, collections))

	denom := keeper.WrappedDenomPrefix + "1:hexwrap"
	q := keeper.NewQuerier(suite.app.TokenizationKeeper)
	bobHex := common.BytesToAddress(sdk.MustAccAddressFromBech32(bob).Bytes()).Hex()

	expectedResp, err := q.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   denom,
		Address: bob,
	})
	suite.Require().NoError(err)
	suite.Require().True(expectedResp.Amount.GTE(sdkmath.NewUint(1)), "bech32 query should resolve non-zero wrappable balance")

	for _, address := range []string{bobHex, strings.ToLower(bobHex)} {
		resp, err := q.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: address,
		})
		suite.Require().NoError(err, address)
		suite.Require().Equal(expectedResp.Amount, resp.Amount, "0x address %s should match bech32 wrappable balance", address)
	}

	for _, address := range []string{"", "xyz", "0x1234", "0xZZZZ4E22BAE6f0e850fBAD680FD218421538AC5d", "cosmos1jmjfq0tplp9tmx4v9uemw72y4d2wa5nrjmmk3q"} {
		_, err := q.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: address,
		})
		suite.Require().Error(err, address)
		suite.Require().Equal(codes.InvalidArgument, status.Code(err), address)
	}
}
