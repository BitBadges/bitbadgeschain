package client_test

import (
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/third_party/apptesting"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/client"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPrimitiveRouteLengths(t *testing.T) {
	q := client.NewQuerier(nil)
	for _, denoms := range [][]string{nil, {"uatom", "uosmo"}} {
		require.NotPanics(t, func() {
			_, err := q.EstimateSwapExactAmountInWithPrimitiveTypes(sdk.Context{}, types.EstimateSwapExactAmountInWithPrimitiveTypesRequest{TokenIn: "10uatom", RoutesPoolId: []uint64{1}, RoutesTokenOutDenom: denoms})
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})
		require.NotPanics(t, func() {
			_, err := q.EstimateSwapExactAmountOutWithPrimitiveTypes(sdk.Context{}, types.EstimateSwapExactAmountOutWithPrimitiveTypesRequest{TokenOut: "10uatom", RoutesPoolId: []uint64{1}, RoutesTokenInDenom: denoms})
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

func TestPrimitiveExactOutMatchesStructuredRoutes(t *testing.T) {
	s := new(apptesting.KeeperTestHelper)
	s.SetT(t)
	s.Setup()
	pool := s.PrepareBalancerPoolWithCoins(sdk.NewInt64Coin("uatom", 1000000), sdk.NewInt64Coin("uosmo", 1000000))
	q := client.NewQuerier(&s.App.PoolManagerKeeper)
	expected, err := q.EstimateSwapExactAmountOut(s.Ctx, types.EstimateSwapExactAmountOutRequest{TokenOut: "10uosmo", Routes: []types.SwapAmountOutRoute{{PoolId: pool, TokenInDenom: "uatom"}}})
	require.NoError(t, err)
	actual, err := q.EstimateSwapExactAmountOutWithPrimitiveTypes(s.Ctx, types.EstimateSwapExactAmountOutWithPrimitiveTypesRequest{TokenOut: "10uosmo", RoutesPoolId: []uint64{pool}, RoutesTokenInDenom: []string{"uatom"}})
	require.NoError(t, err)
	require.Equal(t, expected, actual)
}

func TestTradingPairFeeQueryMatchesAliasExecutionExemption(t *testing.T) {
	s := new(apptesting.KeeperTestHelper)
	s.SetT(t)
	s.Setup()
	s.App.PoolManagerKeeper.SetDenomPairTakerFee(s.Ctx, "badgeslp:1:alias", "ubadge", sdkmath.LegacyMustNewDecFromStr("0.1"))
	response, err := client.NewQuerier(&s.App.PoolManagerKeeper).TradingPairTakerFee(s.Ctx, types.TradingPairTakerFeeRequest{Denom_0: "badgeslp:1:alias", Denom_1: "ubadge"})
	require.NoError(t, err)
	require.True(t, response.TakerFee.IsZero())
}

func TestEstimateTradeBasedOnPriceImpactValidationAndOverflowSafety(t *testing.T) {
	s := new(apptesting.KeeperTestHelper)
	s.SetT(t)
	s.Setup()
	pool := s.PrepareBalancerPoolWithCoins(sdk.NewInt64Coin("uatom", 1_000_000), sdk.NewInt64Coin("uosmo", 1_000_000))
	q := client.NewQuerier(&s.App.PoolManagerKeeper)

	// Nil FromCoin.Amount must return InvalidArgument without panicking.
	require.NotPanics(t, func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.Coin{Denom: "uatom"},
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	// Nil MaxPriceImpact must return InvalidArgument without panicking.
	require.NotPanics(t, func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:      pool,
			FromCoin:    sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom: "uosmo",
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	// Nil ExternalPrice is treated as unspecified and must not panic.
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	// Negative ExternalPrice must return InvalidArgument.
	require.NotPanics(t, func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			ExternalPrice:  osmomath.MustNewDecFromStr("-1"),
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	// Large 256-bit FromCoin.Amount must not overflow binary search midpoint calculation.
	maxInt256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(1))
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewCoin("uatom", osmomath.NewIntFromBigInt(maxInt256)),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})
}
