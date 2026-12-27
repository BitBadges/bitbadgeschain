package balancer_test

import (
	"testing"
	"time"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

func TestExitSwapExactAmountOutAsymmetricWeightsRoundTrip(t *testing.T) {
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

	balA := osmomath.NewInt(1_000_000_000_000) // 1e12
	balB := osmomath.NewInt(1_000_000_000_000) // 1e12
	assets := []balancer.PoolAsset{
		{Token: sdk.NewCoin("tokenA", balA), Weight: osmomath.NewInt(1)},
		{Token: sdk.NewCoin("tokenB", balB), Weight: osmomath.NewInt(1_048_575)},
	}
	pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
		SwapFee: osmomath.MustNewDecFromStr("0.003"),
		ExitFee: osmomath.ZeroDec(),
	}, assets, time.Unix(1618700000, 0))
	require.NoError(t, err)
	require.Equal(t, types.InitPoolSharesSupply, pool.GetTotalShares()) // 1e20

	exitAmt := osmomath.NewInt(996_999_003_000)
	sharesBurned, err := pool.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", exitAmt), pool.GetTotalShares())
	require.NoError(t, err)

	// Exact shares burned for weights 1:1,048,575, swapFee=0.3%, exitFee=0, balA=1e12,
	// totalShares=1e20, exitAmt=996,999,003,000 is ~1,317,267,805,438,974
	// (~1,317,267,805,438,629 at 18-decimal normalizedWeight precision).
	expectedAtDecWeight := osmomath.NewInt(1_317_267_805_438_629)
	expectedExactReal := osmomath.NewInt(1_317_267_805_438_974)
	require.True(t, sharesBurned.GTE(expectedAtDecWeight),
		"burned shares %s must not be less than exact %s", sharesBurned, expectedAtDecWeight)
	require.True(t, sharesBurned.Sub(expectedExactReal).Abs().LT(osmomath.NewInt(1_000)),
		"burned shares %s should match exact %s within 1,000 shares", sharesBurned, expectedExactReal)

	// Re-join the exited tokenA in chunks (small initial chunks matching remaining pool
	// balance, scaling up until all exitAmt is deposited) and verify shares minted <= shares burned.
	remaining := exitAmt
	totalSharesMinted := osmomath.ZeroInt()
	for remaining.IsPositive() {
		poolBalA, err := pool.GetTokenBalance("tokenA")
		require.NoError(t, err)
		chunk := poolBalA.QuoRaw(2)
		if chunk.IsZero() {
			chunk = osmomath.OneInt()
		}
		if chunk.GT(remaining) {
			chunk = remaining
		}
		minted, err := pool.JoinPool(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", chunk)), pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		totalSharesMinted = totalSharesMinted.Add(minted)
		remaining = remaining.Sub(chunk)
	}

	require.True(t, totalSharesMinted.LTE(sharesBurned),
		"chunked rejoin shares minted (%s) must not exceed exit shares burned (%s)", totalSharesMinted, sharesBurned)
}

func TestSingleAssetLPGasMetering(t *testing.T) {
	newPool := func() balancer.Pool {
		assets := []balancer.PoolAsset{
			{Token: sdk.NewInt64Coin("foo", 1_000_000), Weight: osmomath.NewInt(1)},
			{Token: sdk.NewInt64Coin("bar", 1_000_000), Weight: osmomath.NewInt(1)},
		}
		pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
			SwapFee: osmomath.MustNewDecFromStr("0.003"),
			ExitFee: osmomath.ZeroDec(),
		}, assets, time.Unix(1618700000, 0))
		require.NoError(t, err)
		return pool
	}

	t.Run("CalcJoinPoolShares single-asset meters gas and enforces limit", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, _, err := pool.CalcJoinPoolShares(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 10_000)), pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))

		lowCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSingleAssetLP - 1))
		require.Panics(t, func() {
			_, _, _ = pool.CalcJoinPoolShares(lowCtx, sdk.NewCoins(sdk.NewInt64Coin("foo", 10_000)), pool.GetSpreadFactor(lowCtx))
		})
	})

	t.Run("CalcJoinPoolShares uneven multi-asset meters gas for remaining single-asset join", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, _, err := pool.CalcJoinPoolShares(ctx, sdk.NewCoins(
			sdk.NewInt64Coin("bar", 10_000),
			sdk.NewInt64Coin("foo", 20_000),
		), pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))
	})

	t.Run("JoinPool single-asset meters gas", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, err := pool.JoinPool(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 10_000)), pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))

		lowCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSingleAssetLP - 1))
		require.Panics(t, func() {
			_, _ = pool.JoinPool(lowCtx, sdk.NewCoins(sdk.NewInt64Coin("foo", 10_000)), pool.GetSpreadFactor(lowCtx))
		})
	})

	t.Run("JoinPoolNoSwap exact ratio does not charge single-asset LP gas", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, err := pool.JoinPoolNoSwap(ctx, sdk.NewCoins(
			sdk.NewInt64Coin("bar", 10_000),
			sdk.NewInt64Coin("foo", 10_000),
		), pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		require.Zero(t, meter.GasConsumed())
	})

	t.Run("CalcTokenInShareAmountOut meters gas and enforces limit", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, err := pool.CalcTokenInShareAmountOut(ctx, "foo", types.OneShare, pool.GetSpreadFactor(ctx))
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))

		lowCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSingleAssetLP - 1))
		require.Panics(t, func() {
			_, _ = pool.CalcTokenInShareAmountOut(lowCtx, "foo", types.OneShare, pool.GetSpreadFactor(lowCtx))
		})
	})

	t.Run("JoinPoolTokenInMaxShareAmountOut meters gas and enforces limit", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, err := pool.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", types.OneShare)
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))

		lowCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSingleAssetLP - 1))
		require.Panics(t, func() {
			_, _ = pool.JoinPoolTokenInMaxShareAmountOut(lowCtx, "foo", types.OneShare)
		})
	})

	t.Run("ExitSwapExactAmountOut meters gas and enforces limit", func(t *testing.T) {
		pool := newPool()
		meter := storetypes.NewGasMeter(100_000)
		ctx := sdk.Context{}.WithGasMeter(meter)
		_, err := pool.ExitSwapExactAmountOut(ctx, sdk.NewInt64Coin("foo", 10_000), pool.GetTotalShares())
		require.NoError(t, err)
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(types.BalancerGasFeeForSingleAssetLP))

		lowCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSingleAssetLP - 1))
		require.Panics(t, func() {
			_, _ = pool.ExitSwapExactAmountOut(lowCtx, sdk.NewInt64Coin("foo", 10_000), pool.GetTotalShares())
		})
	})
}
