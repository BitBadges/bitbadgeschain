package client_test

import (
	"math/big"
	"sync"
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

var (
	sharedClientHelperOnce sync.Once
	sharedClientHelper     *apptesting.KeeperTestHelper
)

func newIsolatedHelper(t *testing.T) *apptesting.KeeperTestHelper {
	t.Helper()
	sharedClientHelperOnce.Do(func() {
		h := new(apptesting.KeeperTestHelper)
		h.SetT(t)
		h.Reset()
		sharedClientHelper = h
	})
	sharedClientHelper.SetT(t)
	sharedClientHelper.Reset()
	return sharedClientHelper
}

func TestPrimitiveExactOutMatchesStructuredRoutes(t *testing.T) {
	s := newIsolatedHelper(t)
	pool := s.PrepareBalancerPoolWithCoins(sdk.NewInt64Coin("uatom", 1000000), sdk.NewInt64Coin("uosmo", 1000000))
	q := client.NewQuerier(&s.App.PoolManagerKeeper)
	expected, err := q.EstimateSwapExactAmountOut(s.Ctx, types.EstimateSwapExactAmountOutRequest{TokenOut: "10uosmo", Routes: []types.SwapAmountOutRoute{{PoolId: pool, TokenInDenom: "uatom"}}})
	require.NoError(t, err)
	actual, err := q.EstimateSwapExactAmountOutWithPrimitiveTypes(s.Ctx, types.EstimateSwapExactAmountOutWithPrimitiveTypesRequest{TokenOut: "10uosmo", RoutesPoolId: []uint64{pool}, RoutesTokenInDenom: []string{"uatom"}})
	require.NoError(t, err)
	require.Equal(t, expected, actual)
}

func TestTradingPairFeeQueryMatchesAliasExecutionExemption(t *testing.T) {
	s := newIsolatedHelper(t)
	s.App.PoolManagerKeeper.SetDenomPairTakerFee(s.Ctx, "badgeslp:1:alias", "ubadge", sdkmath.LegacyMustNewDecFromStr("0.1"))
	response, err := client.NewQuerier(&s.App.PoolManagerKeeper).TradingPairTakerFee(s.Ctx, types.TradingPairTakerFeeRequest{Denom_0: "badgeslp:1:alias", Denom_1: "ubadge"})
	require.NoError(t, err)
	require.True(t, response.TakerFee.IsZero())
}

func TestEstimateTradeBasedOnPriceImpactValidationAndOverflowSafety(t *testing.T) {
	s := newIsolatedHelper(t)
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

	// Maximum 256-bit sdkmath.Int FromCoin.Amount (2^256 - 1) must not overflow LegacyDec or binary search.
	maxInt256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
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

	// Balancer binary search loop: input exceeds MaxPriceImpact so the loop narrows down to a valid trade.
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 500_000),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.01"),
		})
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsPositive())
		require.True(t, resp.OutputCoin.Amount.IsPositive())
		require.True(t, resp.InputCoin.Amount.LT(osmomath.NewInt(500_000)))
	})

	// Stableswap binary search loop with 2^256 - 1: pre-loop probe panics (recovered), so the
	// binary search loop starts at [1, 2^256 - 1], exercising the overflow-safe midpoint formula.
	stablePool := s.PrepareBasicStableswapPool()
	stableCoins, err := s.App.PoolManagerKeeper.GetTotalPoolLiquidity(s.Ctx, stablePool)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(stableCoins), 2)
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         stablePool,
			FromCoin:       sdk.NewCoin(stableCoins[0].Denom, osmomath.NewIntFromBigInt(maxInt256)),
			ToCoinDenom:    stableCoins[1].Denom,
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.True(t, resp.InputCoin.Amount.IsPositive())
		require.True(t, resp.OutputCoin.Amount.IsPositive())
	})

	// Largest valid LegacyDec (2^256 - 1e-18) with ExternalPrice > spotPrice (negative deviation) would
	// overflow LegacyDec on MaxPriceImpact - priceDeviation; must return InvalidArgument without panicking.
	ten18 := new(big.Int).Exp(big.NewInt(10), big.NewInt(osmomath.DecPrecision), nil)
	maxLegacyDecRaw := new(big.Int).Sub(new(big.Int).Mul(new(big.Int).Lsh(big.NewInt(1), 256), ten18), big.NewInt(1))
	maxValidDec := osmomath.NewDecFromBigIntWithPrec(maxLegacyDecRaw, osmomath.DecPrecision)
	require.True(t, maxValidDec.IsInValidRange())
	require.NotPanics(t, func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			ExternalPrice:  osmomath.NewDec(2),
			MaxPriceImpact: maxValidDec,
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	// Out-of-range MaxPriceImpact must return InvalidArgument without panicking.
	outOfRangeBig := new(big.Int).Lsh(big.NewInt(1), 320)
	outOfRangeDec := osmomath.NewDecFromBigIntWithPrec(outOfRangeBig, osmomath.DecPrecision)
	require.NotPanics(t, func() {
		_, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			MaxPriceImpact: outOfRangeDec,
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	// Tiny ExternalPrice (1e-18) must not panic even with extreme negative MaxPriceImpact.
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			ExternalPrice:  osmomath.SmallestDec(),
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
		})
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsZero())
		require.True(t, resp.OutputCoin.Amount.IsZero())
	})
	require.NotPanics(t, func() {
		resp, err := q.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         pool,
			FromCoin:       sdk.NewInt64Coin("uatom", 1000),
			ToCoinDenom:    "uosmo",
			ExternalPrice:  osmomath.SmallestDec(),
			MaxPriceImpact: maxValidDec.Neg(),
		})
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsZero())
		require.True(t, resp.OutputCoin.Amount.IsZero())
	})
}

type stubSwapModule struct {
	types.PoolModuleI
	pool      types.PoolI
	spotPrice osmomath.BigDec
	calcOutFn func(tokenIn sdk.Coin) (sdk.Coin, error)
}

func (m *stubSwapModule) GetPool(_ sdk.Context, _ uint64) (types.PoolI, error) {
	return m.pool, nil
}

func (m *stubSwapModule) CalculateSpotPrice(_ sdk.Context, _ uint64, _, _ string) (osmomath.BigDec, error) {
	return m.spotPrice, nil
}

func (m *stubSwapModule) CalcOutAmtGivenIn(_ sdk.Context, _ types.PoolI, tokenIn sdk.Coin, _ string, _ osmomath.Dec) (sdk.Coin, error) {
	return m.calcOutFn(tokenIn)
}

func TestEstimateTradeBasedOnPriceImpactStableSwapZeroOut(t *testing.T) {
	s := newIsolatedHelper(t)
	stablePoolId := s.PrepareBasicStableswapPool()
	stablePool, err := s.App.GammKeeper.GetPool(s.Ctx, stablePoolId)
	require.NoError(t, err)

	// Stableswap tokenOut == 0 on initial CalcOutAmtGivenIn must return zero trade without panicking.
	stubZeroOutInitial := &stubSwapModule{
		pool:      stablePool,
		spotPrice: osmomath.OneBigDec(),
		calcOutFn: func(tokenIn sdk.Coin) (sdk.Coin, error) {
			return sdk.NewInt64Coin("uosmo", 0), nil
		},
	}
	require.NotPanics(t, func() {
		resp, err := s.App.PoolManagerKeeper.EstimateTradeBasedOnPriceImpactStableSwapPool(
			s.Ctx,
			types.EstimateTradeBasedOnPriceImpactRequest{
				PoolId:         stablePoolId,
				FromCoin:       sdk.NewInt64Coin("uatom", 100),
				ToCoinDenom:    "uosmo",
				MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
			},
			osmomath.OneDec(),
			osmomath.MustNewDecFromStr("0.05"),
			stubZeroOutInitial,
			stablePool,
		)
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsZero())
		require.True(t, resp.OutputCoin.Amount.IsZero())
	})

	// Stableswap tokenOut == 0 inside the binary search loop (after initial probe panics)
	// must return zero trade without dividing by zero.
	calls := 0
	stubZeroOutInLoop := &stubSwapModule{
		pool:      stablePool,
		spotPrice: osmomath.OneBigDec(),
		calcOutFn: func(tokenIn sdk.Coin) (sdk.Coin, error) {
			calls++
			if calls == 1 {
				panic("input too large")
			}
			return sdk.NewInt64Coin("uosmo", 0), nil
		},
	}
	require.NotPanics(t, func() {
		resp, err := s.App.PoolManagerKeeper.EstimateTradeBasedOnPriceImpactStableSwapPool(
			s.Ctx,
			types.EstimateTradeBasedOnPriceImpactRequest{
				PoolId:         stablePoolId,
				FromCoin:       sdk.NewInt64Coin("uatom", 100),
				ToCoinDenom:    "uosmo",
				MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
			},
			osmomath.OneDec(),
			osmomath.MustNewDecFromStr("0.05"),
			stubZeroOutInLoop,
			stablePool,
		)
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsZero())
		require.True(t, resp.OutputCoin.Amount.IsZero())
		require.GreaterOrEqual(t, calls, 2)
	})

	// Stableswap binary search boundary: CalcOutAmtGivenIn succeeds for amount <= 5 and panics for amount >= 6.
	// With FromCoin.Amount = 10 and MaxPriceImpact = 10, the loop probes 5 (valid), 8 (panic), 6 (panic)
	// and exits with currFromCoin=6; final fee calculation must use lastValidCoin=5 without panicking.
	stubPanicAboveFive := &stubSwapModule{
		pool:      stablePool,
		spotPrice: osmomath.OneBigDec(),
		calcOutFn: func(tokenIn sdk.Coin) (sdk.Coin, error) {
			if tokenIn.Amount.GT(osmomath.NewInt(5)) {
				panic("input exceeds pool liquidity")
			}
			return sdk.NewCoin("uosmo", tokenIn.Amount), nil
		},
	}
	require.NotPanics(t, func() {
		resp, err := s.App.PoolManagerKeeper.EstimateTradeBasedOnPriceImpactStableSwapPool(
			s.Ctx,
			types.EstimateTradeBasedOnPriceImpactRequest{
				PoolId:         stablePoolId,
				FromCoin:       sdk.NewInt64Coin("uatom", 10),
				ToCoinDenom:    "uosmo",
				MaxPriceImpact: osmomath.NewDec(10),
			},
			osmomath.OneDec(),
			osmomath.NewDec(10),
			stubPanicAboveFive,
			stablePool,
		)
		require.NoError(t, err)
		require.Equal(t, osmomath.NewInt(5), resp.InputCoin.Amount)
		require.Equal(t, osmomath.NewInt(5), resp.OutputCoin.Amount)
	})

	// Nil tokenOut.Amount must return zero trade cleanly without panicking.
	stubNilOut := &stubSwapModule{
		pool:      stablePool,
		spotPrice: osmomath.OneBigDec(),
		calcOutFn: func(tokenIn sdk.Coin) (sdk.Coin, error) {
			return sdk.Coin{Denom: "uosmo"}, nil
		},
	}
	require.NotPanics(t, func() {
		resp, err := s.App.PoolManagerKeeper.EstimateTradeBasedOnPriceImpactStableSwapPool(
			s.Ctx,
			types.EstimateTradeBasedOnPriceImpactRequest{
				PoolId:         stablePoolId,
				FromCoin:       sdk.NewInt64Coin("uatom", 100),
				ToCoinDenom:    "uosmo",
				MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
			},
			osmomath.OneDec(),
			osmomath.MustNewDecFromStr("0.05"),
			stubNilOut,
			stablePool,
		)
		require.NoError(t, err)
		require.True(t, resp.InputCoin.Amount.IsZero())
		require.True(t, resp.OutputCoin.Amount.IsZero())
	})
}

func TestTotalPoolLiquidityAndPoolListQueries(t *testing.T) {
	s := newIsolatedHelper(t)
	q := client.NewQuerier(&s.App.PoolManagerKeeper)

	// Empty state returns nil slices without error.
	emptyAll, err := q.AllPools(s.Ctx, types.AllPoolsRequest{})
	require.NoError(t, err)
	require.Nil(t, emptyAll.Pools)

	emptyByDenom, err := q.ListPoolsByDenom(s.Ctx, types.ListPoolsByDenomRequest{Denom: "uatom"})
	require.NoError(t, err)
	require.Nil(t, emptyByDenom.Pools)

	// PoolId 0 returns InvalidArgument; missing pool returns Internal.
	_, err = q.TotalPoolLiquidity(s.Ctx, types.TotalPoolLiquidityRequest{PoolId: 0})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = q.TotalPoolLiquidity(s.Ctx, types.TotalPoolLiquidityRequest{PoolId: 99999})
	require.Equal(t, codes.Internal, status.Code(err))

	// Valid pools return exact liquidity and filtered listings.
	coinA := sdk.NewInt64Coin("uatom", 1_000_000)
	coinB := sdk.NewInt64Coin("uosmo", 2_000_000)
	coinC := sdk.NewInt64Coin("uion", 3_000_000)
	pool1 := s.PrepareBalancerPoolWithCoins(coinA, coinB)
	pool2 := s.PrepareBalancerPoolWithCoins(coinB, coinC)

	liqResp, err := q.TotalPoolLiquidity(s.Ctx, types.TotalPoolLiquidityRequest{PoolId: pool1})
	require.NoError(t, err)
	require.Equal(t, sdk.NewCoins(coinA, coinB), liqResp.Liquidity)

	allResp, err := q.AllPools(s.Ctx, types.AllPoolsRequest{})
	require.NoError(t, err)
	require.Len(t, allResp.Pools, 2)

	byOsmo, err := q.ListPoolsByDenom(s.Ctx, types.ListPoolsByDenomRequest{Denom: "uosmo"})
	require.NoError(t, err)
	require.Len(t, byOsmo.Pools, 2)

	byAtom, err := q.ListPoolsByDenom(s.Ctx, types.ListPoolsByDenomRequest{Denom: "uatom"})
	require.NoError(t, err)
	require.Len(t, byAtom.Pools, 1)
	_ = pool2
}
