package keeper_test

import (
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *KeeperTestSuite) TestQueryInputValidationNoPanic() {
	poolId := s.PrepareBalancerPool()
	q := keeper.NewQuerier(s.App.GammKeeper)

	// PoolsWithFilter nil request must return InvalidArgument without panic.
	s.Require().NotPanics(func() {
		_, err := q.PoolsWithFilter(s.Ctx, nil)
		s.Require().Equal(codes.InvalidArgument, status.Code(err))
	})

	// CalcExitPoolCoinsFromShares with nil ShareInAmount must return error without panic.
	s.Require().NotPanics(func() {
		_, err := q.CalcExitPoolCoinsFromShares(s.Ctx, &types.QueryCalcExitPoolCoinsFromSharesRequest{
			PoolId: poolId,
		})
		s.Require().Error(err)
	})

	// CalcJoinPoolShares and CalcJoinPoolNoSwapShares invalid TokensIn cases.
	badTokens := []sdk.Coins{
		nil,
		{},
		{{Denom: "foo"}}, // nil Amount
		{{Denom: "foo", Amount: osmomath.NewInt(-1)}},
		{{Denom: "foo", Amount: osmomath.ZeroInt()}},
		{sdk.NewInt64Coin("uosmo", 10), sdk.NewInt64Coin("foo", 10)}, // unsorted
	}
	for _, tokens := range badTokens {
		s.Require().NotPanics(func() {
			_, err := q.CalcJoinPoolShares(s.Ctx, &types.QueryCalcJoinPoolSharesRequest{
				PoolId:   poolId,
				TokensIn: tokens,
			})
			s.Require().Equal(codes.InvalidArgument, status.Code(err))
		})
		s.Require().NotPanics(func() {
			_, err := q.CalcJoinPoolNoSwapShares(s.Ctx, &types.QueryCalcJoinPoolNoSwapSharesRequest{
				PoolId:   poolId,
				TokensIn: tokens,
			})
			s.Require().Equal(codes.InvalidArgument, status.Code(err))
		})
	}

	// Single-asset join amount >= pool balance must return error, not panic in osmomath.Pow.
	pool, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, poolId)
	s.Require().NoError(err)
	poolCoins := pool.GetTotalPoolLiquidity(s.Ctx)
	s.Require().NotEmpty(poolCoins)
	oversized := sdk.NewCoins(sdk.NewCoin(poolCoins[0].Denom, poolCoins[0].Amount.MulRaw(10)))
	s.Require().NotPanics(func() {
		_, err := q.CalcJoinPoolShares(s.Ctx, &types.QueryCalcJoinPoolSharesRequest{
			PoolId:   poolId,
			TokensIn: oversized,
		})
		s.Require().Error(err)
	})
}
