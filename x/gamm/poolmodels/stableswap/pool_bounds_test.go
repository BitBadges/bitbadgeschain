package stableswap

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

func TestStableswapLiquidityBoundChecks(t *testing.T) {
	ctx := sdk.Context{}

	t.Run("JoinPoolNoSwap rejects liquidity exceeding max scaled assets", func(t *testing.T) {
		baseAmt := types.StableswapMaxScaledAmtPerAsset.QuoRaw(2).MulRaw(int64(types.ScalingFactorMultiplier))
		pool, err := NewStableswapPool(
			1,
			PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			sdk.NewCoins(
				sdk.NewCoin("uatom", baseAmt),
				sdk.NewCoin("uusdc", baseAmt),
			),
			[]uint64{1, 1},
			"",
			"",
		)
		require.NoError(t, err)
		beforeLiq := sdk.NewCoins(pool.PoolLiquidity...)
		beforeShares := pool.TotalShares.Amount

		// Joining baseAmt*2 exceeds StableswapMaxScaledAmtPerAsset post-join.
		joinAmt := baseAmt.Add(osmomath.NewInt(int64(types.ScalingFactorMultiplier)).MulRaw(10))
		_, err = pool.JoinPoolNoSwap(ctx, sdk.NewCoins(
			sdk.NewCoin("uatom", joinAmt),
			sdk.NewCoin("uusdc", joinAmt),
		), osmomath.ZeroDec())
		require.ErrorIs(t, err, types.ErrHitMaxScaledAssets)
		require.Equal(t, beforeLiq, pool.PoolLiquidity)
		require.Equal(t, beforeShares, pool.TotalShares.Amount)
	})

	t.Run("SwapInAmtGivenOut rejects post-swap liquidity below min scaled assets", func(t *testing.T) {
		const sf uint64 = 1000
		minAmt := osmomath.NewInt(types.StableswapMinScaledAmtPerAsset * int64(sf))
		pool, err := NewStableswapPool(
			2,
			PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			sdk.NewCoins(
				sdk.NewCoin("uatom", minAmt.MulRaw(100)),
				sdk.NewCoin("uusdc", minAmt.AddRaw(500)),
			),
			[]uint64{sf, sf},
			"",
			"",
		)
		require.NoError(t, err)
		beforeLiq := sdk.NewCoins(pool.PoolLiquidity...)

		// Requesting 600 out of 1500 leaves 900 raw (< 1000 = StableswapMinScaledAmtPerAsset * sf).
		_, err = pool.SwapInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("uusdc", osmomath.NewInt(600))), "uatom", osmomath.ZeroDec())
		require.ErrorIs(t, err, types.ErrHitMinScaledAssets)
		require.Equal(t, beforeLiq, pool.PoolLiquidity)
	})

	t.Run("SwapOutAmtGivenIn rejects post-swap liquidity below min scaled assets", func(t *testing.T) {
		const sf uint64 = 1000
		minAmt := osmomath.NewInt(types.StableswapMinScaledAmtPerAsset * int64(sf))
		pool, err := NewStableswapPool(
			3,
			PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			sdk.NewCoins(
				sdk.NewCoin("uatom", minAmt.MulRaw(100)),
				sdk.NewCoin("uusdc", minAmt.AddRaw(500)),
			),
			[]uint64{sf, sf},
			"",
			"",
		)
		require.NoError(t, err)
		beforeLiq := sdk.NewCoins(pool.PoolLiquidity...)

		// Swapping uatom drains uusdc below StableswapMinScaledAmtPerAsset.
		_, err = pool.SwapOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("uatom", minAmt.MulRaw(50))), "uusdc", osmomath.ZeroDec())
		require.ErrorIs(t, err, types.ErrHitMinScaledAssets)
		require.Equal(t, beforeLiq, pool.PoolLiquidity)
	})

	t.Run("PoolParams.Validate handles nil SwapFee and ExitFee without panicking", func(t *testing.T) {
		require.NotPanics(t, func() {
			err := (&PoolParams{}).Validate()
			require.Error(t, err)

			err = (PoolParams{SwapFee: osmomath.ZeroDec()}).Validate()
			require.ErrorIs(t, err, types.ErrNegativeExitFee)

			err = (PoolParams{ExitFee: osmomath.ZeroDec()}).Validate()
			require.ErrorIs(t, err, types.ErrNegativeSpreadFactor)

			msg := MsgCreateStableswapPool{
				Sender:               sdk.AccAddress("addr________________").String(),
				PoolParams:           &PoolParams{},
				InitialPoolLiquidity: sdk.NewCoins(sdk.NewInt64Coin("foo", 100), sdk.NewInt64Coin("bar", 100)),
			}
			require.Error(t, msg.ValidateBasic())
		})
	})
}
