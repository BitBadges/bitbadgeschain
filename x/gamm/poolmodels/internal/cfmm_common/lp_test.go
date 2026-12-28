package cfmm_common_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/internal/cfmm_common"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// a helper function used to multiply coins
func mulCoins(coins sdk.Coins, multiplier osmomath.Dec) sdk.Coins {
	outCoins := sdk.Coins{}
	for _, coin := range coins {
		outCoin := sdk.NewCoin(coin.Denom, multiplier.MulInt(coin.Amount).TruncateInt())
		if !outCoin.Amount.IsZero() {
			outCoins = append(outCoins, outCoin)
		}
	}
	return outCoins
}

func TestCalcExitPool(t *testing.T) {
	emptyContext := sdk.Context{}

	twoStablePoolAssets := sdk.NewCoins(
		sdk.NewInt64Coin("foo", 1000000000),
		sdk.NewInt64Coin("bar", 1000000000),
	)

	threeBalancerPoolAssets := []balancer.PoolAsset{
		{Token: sdk.NewInt64Coin("foo", 2000000000), Weight: osmomath.NewIntFromUint64(5)},
		{Token: sdk.NewInt64Coin("bar", 3000000000), Weight: osmomath.NewIntFromUint64(5)},
		{Token: sdk.NewInt64Coin("baz", 4000000000), Weight: osmomath.NewIntFromUint64(5)},
	}

	// create these pools used for testing
	twoAssetPool, err := stableswap.NewStableswapPool(
		1,
		stableswap.PoolParams{ExitFee: osmomath.ZeroDec()},
		twoStablePoolAssets,
		[]uint64{1, 1},
		"",
		"",
	)
	require.NoError(t, err)

	threeAssetPool, err := balancer.NewBalancerPool(
		1,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		threeBalancerPoolAssets,
		time.Now(),
	)
	require.NoError(t, err)

	twoAssetPoolWithExitFee, err := stableswap.NewStableswapPool(
		1,
		stableswap.PoolParams{ExitFee: osmomath.MustNewDecFromStr("0.0001")},
		twoStablePoolAssets,
		[]uint64{1, 1},
		"",
		"",
	)
	require.NoError(t, err)

	threeAssetPoolWithExitFee, err := balancer.NewBalancerPool(
		1,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.MustNewDecFromStr("0.0002")},
		threeBalancerPoolAssets,
		time.Now(),
	)
	require.NoError(t, err)

	tests := []struct {
		name          string
		pool          gammtypes.CFMMPoolI
		exitingShares osmomath.Int
		expError      bool
	}{
		{
			name:          "two-asset pool, exiting shares grater than total shares",
			pool:          &twoAssetPool,
			exitingShares: twoAssetPool.GetTotalShares().AddRaw(1),
			expError:      true,
		},
		{
			name:          "three-asset pool, exiting shares grater than total shares",
			pool:          &threeAssetPool,
			exitingShares: threeAssetPool.GetTotalShares().AddRaw(1),
			expError:      true,
		},
		{
			name:          "two-asset pool, valid exiting shares",
			pool:          &twoAssetPool,
			exitingShares: twoAssetPool.GetTotalShares().QuoRaw(2),
			expError:      false,
		},
		{
			name:          "three-asset pool, valid exiting shares",
			pool:          &threeAssetPool,
			exitingShares: osmomath.NewIntFromUint64(3000000000000),
			expError:      false,
		},
		{
			name:          "two-asset pool with exit fee, valid exiting shares",
			pool:          &twoAssetPoolWithExitFee,
			exitingShares: twoAssetPoolWithExitFee.GetTotalShares().QuoRaw(2),
			expError:      false,
		},
		{
			name:          "three-asset pool with exit fee, valid exiting shares",
			pool:          &threeAssetPoolWithExitFee,
			exitingShares: osmomath.NewIntFromUint64(7000000000000),
			expError:      false,
		},
	}

	for _, test := range tests {
		// using empty context since, currently, the context is not used anyway. This might be changed in the future
		exitFee := test.pool.GetExitFee(emptyContext)
		exitCoins, err := cfmm_common.CalcExitPool(emptyContext, test.pool, test.exitingShares, exitFee)
		if test.expError {
			require.Error(t, err, "test: %v", test.name)
		} else {
			require.NoError(t, err, "test: %v", test.name)

			// exitCoins = ( (1 - exitFee) * exitingShares / poolTotalShares ) * poolTotalLiquidity
			expExitCoins := mulCoins(test.pool.GetTotalPoolLiquidity(emptyContext), (osmomath.OneDec().Sub(exitFee)).MulInt(test.exitingShares).QuoInt(test.pool.GetTotalShares()))
			require.Equal(t, expExitCoins.Sort().String(), exitCoins.Sort().String(), "test: %v", test.name)
		}
	}
}

func TestMaximalExactRatioJoin(t *testing.T) {
	emptyContext := sdk.Context{}

	balancerPoolAsset := []balancer.PoolAsset{
		{Token: sdk.NewInt64Coin("foo", 100), Weight: osmomath.NewIntFromUint64(5)},
		{Token: sdk.NewInt64Coin("bar", 100), Weight: osmomath.NewIntFromUint64(5)},
	}

	tests := []struct {
		name        string
		pool        func() poolmanagertypes.PoolI
		tokensIn    sdk.Coins
		expNumShare osmomath.Int
		expRemCoin  sdk.Coins
	}{
		{
			name: "two asset pool, same tokenIn ratio",
			pool: func() poolmanagertypes.PoolI {
				balancerPool, err := balancer.NewBalancerPool(
					1,
					balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
					balancerPoolAsset,
					time.Now(),
				)
				require.NoError(t, err)
				return &balancerPool
			},
			tokensIn:    sdk.NewCoins(sdk.NewCoin("foo", osmomath.NewInt(10)), sdk.NewCoin("bar", osmomath.NewInt(10))),
			expNumShare: osmomath.NewIntFromUint64(10000000000000000000),
			expRemCoin:  sdk.Coins{},
		},
		{
			name: "two asset pool, different tokenIn ratio with pool",
			pool: func() poolmanagertypes.PoolI {
				balancerPool, err := balancer.NewBalancerPool(
					1,
					balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
					balancerPoolAsset,
					time.Now(),
				)
				require.NoError(t, err)
				return &balancerPool
			},
			tokensIn:    sdk.NewCoins(sdk.NewCoin("foo", osmomath.NewInt(10)), sdk.NewCoin("bar", osmomath.NewInt(11))),
			expNumShare: osmomath.NewIntFromUint64(10000000000000000000),
			expRemCoin:  sdk.NewCoins(sdk.NewCoin("bar", osmomath.NewIntFromUint64(1))),
		},
	}

	for _, test := range tests {
		balancerPool, err := balancer.NewBalancerPool(
			1,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			balancerPoolAsset,
			time.Now(),
		)
		require.NoError(t, err)

		numShare, remCoins, err := cfmm_common.MaximalExactRatioJoin(&balancerPool, emptyContext, test.tokensIn)

		require.NoError(t, err)
		require.Equal(t, test.expNumShare, numShare)
		require.Equal(t, test.expRemCoin, remCoins)
	}
}

func TestMaximalExactRatioJoinZeroRatioAndOverflow(t *testing.T) {
	ctx := sdk.Context{}

	t.Run("zero minShareRatio returns all tokensIn as remCoins without dropping any coin", func(t *testing.T) {
		hugeBal, ok := osmomath.NewIntFromString("100000000000000000000") // 1e20
		require.True(t, ok)

		// Mixed case: bar has shareRatio = 1 / 1e20 = 0 in LegacyDec, foo has shareRatio = 1.
		pool, err := balancer.NewBalancerPool(
			1,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Token: sdk.NewCoin("bar", hugeBal), Weight: osmomath.NewInt(5)},
				{Token: sdk.NewCoin("foo", osmomath.NewInt(100)), Weight: osmomath.NewInt(5)},
			},
			time.Now(),
		)
		require.NoError(t, err)

		tokensIn := sdk.NewCoins(
			sdk.NewCoin("bar", osmomath.OneInt()),
			sdk.NewCoin("foo", osmomath.NewInt(100)),
		)
		numShares, remCoins, err := cfmm_common.MaximalExactRatioJoin(&pool, ctx, tokensIn)
		require.NoError(t, err)
		require.Equal(t, osmomath.ZeroInt(), numShares)
		require.Equal(t, tokensIn, remCoins, "all input coins must remain in remCoins when minShareRatio is zero")

		noSwapShares, joined, err := pool.CalcJoinPoolNoSwapShares(ctx, tokensIn, osmomath.ZeroDec())
		require.NoError(t, err)
		require.Equal(t, osmomath.ZeroInt(), noSwapShares)
		require.True(t, joined.IsZero(), "no coin may be consumed for zero shares")

		// Both coins truncate to zero shareRatio.
		poolBothHuge, err := balancer.NewBalancerPool(
			2,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Token: sdk.NewCoin("bar", hugeBal), Weight: osmomath.NewInt(5)},
				{Token: sdk.NewCoin("foo", hugeBal), Weight: osmomath.NewInt(5)},
			},
			time.Now(),
		)
		require.NoError(t, err)

		smallIn := sdk.NewCoins(sdk.NewCoin("bar", osmomath.OneInt()), sdk.NewCoin("foo", osmomath.OneInt()))
		numShares, remCoins, err = cfmm_common.MaximalExactRatioJoin(&poolBothHuge, ctx, smallIn)
		require.NoError(t, err)
		require.Equal(t, osmomath.ZeroInt(), numShares)
		require.Equal(t, smallIn, remCoins)

		// CalcJoinPoolShares still succeeds cleanly when falling back to single-asset joins.
		poolMix, err := balancer.NewBalancerPool(
			3,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Token: sdk.NewCoin("bar", hugeBal), Weight: osmomath.NewInt(5)},
				{Token: sdk.NewCoin("foo", osmomath.NewInt(1_000_000)), Weight: osmomath.NewInt(5)},
			},
			time.Now(),
		)
		require.NoError(t, err)
		mixIn := sdk.NewCoins(sdk.NewCoin("bar", osmomath.OneInt()), sdk.NewCoin("foo", osmomath.NewInt(1_000)))
		_, joinedMix, err := poolMix.CalcJoinPoolShares(ctx, mixIn, osmomath.ZeroDec())
		require.NoError(t, err)
		require.Equal(t, mixIn, joinedMix)
	})

	t.Run("overflow in minShareRatio * totalShares returns ErrInvalidMathApprox without panicking", func(t *testing.T) {
		// Case 1: shareRatio < LegacyMaxSortableDec (1e15) while minShareRatio * totalShares overflows 315-bit LegacyDec.
		hugeShares, ok := osmomath.NewIntFromString("1000000000000000000000000000000000000000000000000000000000000000000") // 1e66
		require.True(t, ok)
		pool, err := balancer.NewBalancerPool(
			10,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Token: sdk.NewInt64Coin("bar", 10), Weight: osmomath.NewInt(5)},
				{Token: sdk.NewInt64Coin("foo", 10), Weight: osmomath.NewInt(5)},
			},
			time.Now(),
		)
		require.NoError(t, err)
		pool.TotalShares = sdk.NewCoin("gamm/pool/10", hugeShares)

		// ratio = 1e15 < LegacyMaxSortableDec; 1e15 * 1e66 = 1e81 >> 2^256 (overflows 315-bit LegacyDec & 256-bit Int).
		inAmt := osmomath.NewInt(10_000_000_000_000_000) // 1e16
		tokensIn := sdk.NewCoins(sdk.NewCoin("bar", inAmt), sdk.NewCoin("foo", inAmt))

		require.NotPanics(t, func() {
			_, _, err := cfmm_common.MaximalExactRatioJoin(&pool, ctx, tokensIn)
			require.ErrorIs(t, err, gammtypes.ErrInvalidMathApprox)

			_, _, err = pool.CalcJoinPoolNoSwapShares(ctx, tokensIn, osmomath.ZeroDec())
			require.ErrorIs(t, err, gammtypes.ErrInvalidMathApprox)

			_, _, err = pool.CalcJoinPoolShares(ctx, tokensIn, osmomath.ZeroDec())
			require.ErrorIs(t, err, gammtypes.ErrInvalidMathApprox)
		})

		// Case 2: shareRatio >= LegacyMaxSortableDec also returns ErrInvalidMathApprox without panicking.
		hugeIn, ok := osmomath.NewIntFromString("100000000000000000000000000000000000000000000000000000000000000000")
		require.True(t, ok)
		hugeTokensIn := sdk.NewCoins(sdk.NewCoin("bar", hugeIn), sdk.NewCoin("foo", hugeIn))
		require.NotPanics(t, func() {
			_, _, err := cfmm_common.MaximalExactRatioJoin(&pool, ctx, hugeTokensIn)
			require.ErrorIs(t, err, gammtypes.ErrInvalidMathApprox)
		})
	})

	t.Run("overflow in minShareRatio * poolBal returns ErrInvalidMathApprox without panicking", func(t *testing.T) {
		// barBal = 1, barIn = 1e10 => minShareRatio = 1e10 (< LegacyMaxSortableDec).
		// totalShares = 100 => minShareRatio * totalShares = 1e12 (fits easily).
		// fooBal = 1e67, fooIn = 1.1e77 (< 2^256) => foo shareRatio = 1.1e10 > minShareRatio,
		// so remCoins computes minShareRatio * fooBal = 1e10 * 1e67 = 1e77 (* 1e18 = 1e95 > 2^315!).
		fooBal, ok := osmomath.NewIntFromString("10000000000000000000000000000000000000000000000000000000000000000000") // 1e67
		require.True(t, ok)
		barBal := osmomath.OneInt()
		barIn := osmomath.NewInt(10_000_000_000)                                                                                 // 1e10
		fooIn, ok := osmomath.NewIntFromString("110000000000000000000000000000000000000000000000000000000000000000000000000000") // 1.1e77 < 2^256
		require.True(t, ok)

		pool, err := balancer.NewBalancerPool(
			11,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Token: sdk.NewCoin("bar", barBal), Weight: osmomath.NewInt(5)},
				{Token: sdk.NewCoin("foo", fooBal), Weight: osmomath.NewInt(5)},
			},
			time.Now(),
		)
		require.NoError(t, err)
		pool.TotalShares = sdk.NewInt64Coin("gamm/pool/11", 100)

		tokensIn := sdk.NewCoins(sdk.NewCoin("bar", barIn), sdk.NewCoin("foo", fooIn))
		require.NotPanics(t, func() {
			_, _, err := cfmm_common.MaximalExactRatioJoin(&pool, ctx, tokensIn)
			require.ErrorIs(t, err, gammtypes.ErrInvalidMathApprox)
		})
	})
}
