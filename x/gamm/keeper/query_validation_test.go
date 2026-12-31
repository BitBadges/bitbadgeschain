package keeper_test

import (
	"math"
	"math/big"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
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

	// Single-asset join amount >= pool balance (including 2^256 - 1) must return error without panicking.
	pool, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, poolId)
	s.Require().NoError(err)
	poolCoins := pool.GetTotalPoolLiquidity(s.Ctx)
	s.Require().NotEmpty(poolCoins)
	maxInt256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	for _, amount := range []osmomath.Int{
		poolCoins[0].Amount.MulRaw(10),
		osmomath.NewIntFromBigInt(maxInt256),
	} {
		oversized := sdk.NewCoins(sdk.NewCoin(poolCoins[0].Denom, amount))
		s.Require().NotPanics(func() {
			_, err := q.CalcJoinPoolShares(s.Ctx, &types.QueryCalcJoinPoolSharesRequest{
				PoolId:   poolId,
				TokensIn: oversized,
			})
			s.Require().Error(err)
		})
	}
}

func (s *KeeperTestSuite) TestPoolsPaginationLimitCapped() {
	basePoolId := s.PrepareBalancerPool()
	basePool, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, basePoolId)
	s.Require().NoError(err)
	bp, ok := basePool.(*balancer.Pool)
	s.Require().True(ok)

	// Seed 105 total pools.
	for id := uint64(2); id <= 105; id++ {
		cloned := *bp
		cloned.Id = id
		cloned.Address = poolmanagertypes.NewPoolAddress(id).String()
		s.Require().NoError(s.App.GammKeeper.SetPool(s.Ctx, &cloned))
	}

	q := keeper.NewQuerier(s.App.GammKeeper)

	// Pools: nil pagination caps at 100 and does not default CountTotal=true.
	resNil, err := q.Pools(s.Ctx, &types.QueryPoolsRequest{})
	s.Require().NoError(err)
	s.Require().Len(resNil.Pools, 100)
	s.Require().Equal(uint64(0), resNil.Pagination.Total)
	s.Require().NotEmpty(resNil.Pagination.NextKey)

	// Pools: Limit=0 and Limit>100 are capped to 100 without mutating caller PageRequest.
	for _, limit := range []uint64{0, 500, math.MaxUint64} {
		pageReq := &query.PageRequest{Limit: limit}
		res, err := q.Pools(s.Ctx, &types.QueryPoolsRequest{Pagination: pageReq})
		s.Require().NoError(err)
		s.Require().Len(res.Pools, 100)
		s.Require().NotEmpty(res.Pagination.NextKey)
		s.Require().Equal(limit, pageReq.Limit, "caller PageRequest must not be mutated")
	}

	// Follow NextKey to fetch remaining 5 pools.
	resPage2, err := q.Pools(s.Ctx, &types.QueryPoolsRequest{
		Pagination: &query.PageRequest{Key: resNil.Pagination.NextKey, Limit: 500},
	})
	s.Require().NoError(err)
	s.Require().Len(resPage2.Pools, 5)
	s.Require().Empty(resPage2.Pagination.NextKey)

	// PoolsWithFilter: nil pagination caps at 100 and does not default CountTotal=true.
	filterNil, err := q.PoolsWithFilter(s.Ctx, &types.QueryPoolsWithFilterRequest{PoolType: "Balancer"})
	s.Require().NoError(err)
	s.Require().Len(filterNil.Pools, 100)
	s.Require().Equal(uint64(0), filterNil.Pagination.Total)
	s.Require().NotEmpty(filterNil.Pagination.NextKey)

	// PoolsWithFilter: Limit=0 and Limit>100 are capped to 100 without mutating caller PageRequest.
	for _, limit := range []uint64{0, 500, math.MaxUint64} {
		pageReq := &query.PageRequest{Limit: limit}
		res, err := q.PoolsWithFilter(s.Ctx, &types.QueryPoolsWithFilterRequest{
			PoolType:   "Balancer",
			Pagination: pageReq,
		})
		s.Require().NoError(err)
		s.Require().Len(res.Pools, 100)
		s.Require().NotEmpty(res.Pagination.NextKey)
		s.Require().Equal(limit, pageReq.Limit, "caller PageRequest must not be mutated")
	}

	// Offset > 1000 rejected with InvalidArgument on both Pools and PoolsWithFilter; small offset succeeds.
	for _, offset := range []uint64{1001, math.MaxUint64} {
		_, err := q.Pools(s.Ctx, &types.QueryPoolsRequest{
			Pagination: &query.PageRequest{Offset: offset, Limit: 10},
		})
		s.Require().Equal(codes.InvalidArgument, status.Code(err))

		_, err = q.PoolsWithFilter(s.Ctx, &types.QueryPoolsWithFilterRequest{
			PoolType:   "Balancer",
			Pagination: &query.PageRequest{Offset: offset, Limit: 10},
		})
		s.Require().Equal(codes.InvalidArgument, status.Code(err))
	}

	smallOffsetPools, err := q.Pools(s.Ctx, &types.QueryPoolsRequest{
		Pagination: &query.PageRequest{Offset: 2, Limit: 5},
	})
	s.Require().NoError(err)
	s.Require().Len(smallOffsetPools.Pools, 5)
}
