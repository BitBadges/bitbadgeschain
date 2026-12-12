package balancer

import (
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
)

// TestSecurity_H1_BalancerCeilRoundingFavorsPool directly tests CHAIN-H1:
// ExitSwapExactAmountOut and JoinPoolTokenInMaxShareAmountOut MUST round UP (Ceil)
// so fractional shares/tokens always favor the pool.
func TestSecurity_H1_BalancerCeilRoundingFavorsPool(t *testing.T) {
	ctx := sdk.Context{}
	assets := []PoolAsset{
		{Token: sdk.NewInt64Coin("foo", 1000), Weight: osmomath.NewInt(1)},
		{Token: sdk.NewInt64Coin("bar", 1000), Weight: osmomath.NewInt(1)},
	}
	pool, err := NewBalancerPool(1, PoolParams{
		SwapFee: osmomath.ZeroDec(),
		ExitFee: osmomath.ZeroDec(),
	}, assets, time.Unix(1618700000, 0))
	require.NoError(t, err)

	// Set total shares to a small integer (1000) so exiting 1 token requires ~0.500125 shares.
	// With TruncateInt() this truncated to 0; with Ceil().TruncateInt() it rounds UP to 1!
	pool.TotalShares = sdk.NewInt64Coin("gamm/pool/1", 1000)

	rawSharesIn := calcPoolSharesInGivenSingleAssetOut(
		osmomath.NewDec(1000),
		osmomath.MustNewDecFromStr("0.5"),
		osmomath.NewDec(1000),
		osmomath.NewDec(1),
		osmomath.ZeroDec(),
		osmomath.ZeroDec(),
	)
	require.True(t, rawSharesIn.GT(osmomath.ZeroDec()) && rawSharesIn.LT(osmomath.OneDec()), "raw shares should be fractional in (0, 1), got %s", rawSharesIn)

	sharesIn, err := pool.ExitSwapExactAmountOut(ctx, sdk.NewInt64Coin("foo", 1), osmomath.NewInt(100))
	require.NoError(t, err)
	require.Equal(t, rawSharesIn.Ceil().TruncateInt(), sharesIn, "ExitSwapExactAmountOut must round sharesIn UP (Ceil)")
	require.Equal(t, osmomath.OneInt(), sharesIn)

	// Verify JoinPoolTokenInMaxShareAmountOut also rounds tokenInAmount UP (Ceil).
	pool2, err := NewBalancerPool(2, PoolParams{
		SwapFee: osmomath.ZeroDec(),
		ExitFee: osmomath.ZeroDec(),
	}, assets, time.Unix(1618700000, 0))
	require.NoError(t, err)
	pool2.TotalShares = sdk.NewInt64Coin("gamm/pool/2", 1000)

	rawTokenIn := calcSingleAssetInGivenPoolSharesOut(
		osmomath.NewDec(1000),
		osmomath.MustNewDecFromStr("0.5"),
		osmomath.NewDec(1000),
		osmomath.NewDec(1),
		osmomath.ZeroDec(),
	)
	// For 1 share out of 1000 with weight 0.5: (1001/1000)^2 - 1 = 0.002001 -> 2.001 tokens -> Ceil = 3 (TruncateInt was 2).
	require.True(t, rawTokenIn.GT(osmomath.NewDec(2)) && rawTokenIn.LT(osmomath.NewDec(3)), "raw tokenIn should be in (2, 3), got %s", rawTokenIn)

	tokenIn, err := pool2.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", osmomath.OneInt())
	require.NoError(t, err)
	require.Equal(t, rawTokenIn.Ceil().TruncateInt(), tokenIn, "JoinPoolTokenInMaxShareAmountOut must round tokenIn UP (Ceil)")
	require.Equal(t, osmomath.NewInt(3), tokenIn)

	// Verify ExitSwapExactAmountOut rejects sharesIn >= TotalShares cleanly.
	pool3, err := NewBalancerPool(3, PoolParams{
		SwapFee: osmomath.ZeroDec(),
		ExitFee: osmomath.MustNewDecFromStr("0.5"),
	}, assets, time.Unix(1618700000, 0))
	require.NoError(t, err)
	pool3.TotalShares = sdk.NewInt64Coin("gamm/pool/3", 1000)
	// With 50% exit fee and exiting 800/1000 of foo, sharesIn exceeds totalShares (1000).
	_, err = pool3.ExitSwapExactAmountOut(ctx, sdk.NewInt64Coin("foo", 800), osmomath.NewInt(10000))
	require.Error(t, err, "ExitSwapExactAmountOut must reject sharesIn >= TotalShares")
}
