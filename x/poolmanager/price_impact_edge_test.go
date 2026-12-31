package poolmanager_test

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/client"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

type stubSpotPriceSwapModule struct {
	types.PoolModuleI
	pool      types.PoolI
	spotPrice osmomath.BigDec
}

func (m *stubSpotPriceSwapModule) GetPool(_ sdk.Context, _ uint64) (types.PoolI, error) {
	return m.pool, nil
}

func (m *stubSpotPriceSwapModule) CalculateSpotPrice(_ sdk.Context, _ uint64, _, _ string) (osmomath.BigDec, error) {
	return m.spotPrice, nil
}

func (m *stubSpotPriceSwapModule) CalcOutAmtGivenIn(_ sdk.Context, _ types.PoolI, _ sdk.Coin, toDenom string, _ osmomath.Dec) (sdk.Coin, error) {
	return sdk.NewInt64Coin(toDenom, 1), nil
}

func (s *KeeperTestSuite) TestEstimateTradeBasedOnPriceImpactSpotPriceBounds() {
	s.SetupTest()
	stablePoolId := s.PrepareBasicStableswapPool()
	stablePool, err := s.App.GammKeeper.GetPool(s.Ctx, stablePoolId)
	s.Require().NoError(err)
	q := client.NewQuerier(&s.App.PoolManagerKeeper)

	// Truncated-to-zero spotPrice (0 < spotPriceBigDec < 1e-18) must return InvalidArgument without panicking.
	s.App.PoolManagerKeeper.SetPoolRoutesUnsafe(map[types.PoolType]types.PoolModuleI{
		types.Stableswap: &stubSpotPriceSwapModule{
			pool:      stablePool,
			spotPrice: osmomath.MustNewBigDecFromStr("0.0000000000000000001"), // 1e-19 -> Dec() == 0
		},
	})
	s.Require().NotPanics(func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         stablePoolId,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		s.Require().Equal(codes.InvalidArgument, status.Code(err))
	})

	// Zero spotPrice must return InvalidArgument without panicking.
	s.App.PoolManagerKeeper.SetPoolRoutesUnsafe(map[types.PoolType]types.PoolModuleI{
		types.Stableswap: &stubSpotPriceSwapModule{
			pool:      stablePool,
			spotPrice: osmomath.ZeroBigDec(),
		},
	})
	s.Require().NotPanics(func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         stablePoolId,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		s.Require().Equal(codes.InvalidArgument, status.Code(err))
	})

	// Huge spotPrice (1e65) + tiny ExternalPrice (1e-18) would overflow LegacyDec.Quo;
	// BigDec arithmetic must handle it cleanly without panicking.
	hugeSpot, err := osmomath.NewBigDecFromStr("100000000000000000000000000000000000000000000000000000000000000000")
	s.Require().NoError(err)
	s.App.PoolManagerKeeper.SetPoolRoutesUnsafe(map[types.PoolType]types.PoolModuleI{
		types.Stableswap: &stubSpotPriceSwapModule{
			pool:      stablePool,
			spotPrice: hugeSpot,
		},
	})
	s.Require().NotPanics(func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         stablePoolId,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			ExternalPrice:  osmomath.SmallestDec(),
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		s.Require().NoError(err)
		s.Require().True(resp.InputCoin.Amount.IsZero())
		s.Require().True(resp.OutputCoin.Amount.IsZero())
	})
}
