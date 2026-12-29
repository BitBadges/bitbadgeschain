package balancer_test

import (
	"fmt"
	"math/big"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

// weightedInvariantBigFloat computes ln(balA^wA * balB^wB) = wA*ln(balA) + wB*ln(balB)
// using 256-bit floating point arithmetic to verify weighted invariant conservation
// across arbitrarily large reserves without overflow.
func weightedLogInvariant(t *testing.T, balA, balB osmomath.Int, wA, wB int64) *big.Float {
	t.Helper()
	const prec = 256

	lnBigInt := func(n *big.Int) *big.Float {
		bfZero := new(big.Float).SetPrec(prec).SetInt64(0)
		bfOne := new(big.Float).SetPrec(prec).SetInt64(1)
		bfTwo := new(big.Float).SetPrec(prec).SetInt64(2)
		bfThreeQuarters := new(big.Float).SetPrec(prec).Quo(
			new(big.Float).SetPrec(prec).SetInt64(3),
			new(big.Float).SetPrec(prec).SetInt64(4),
		)
		bfThreeHalves := new(big.Float).SetPrec(prec).Quo(
			new(big.Float).SetPrec(prec).SetInt64(3),
			bfTwo,
		)

		m := new(big.Float).SetPrec(prec).SetInt(n)
		var k int64
		for m.Cmp(bfThreeHalves) > 0 {
			m.Quo(m, bfTwo)
			k++
		}
		for m.Cmp(bfThreeQuarters) < 0 {
			m.Mul(m, bfTwo)
			k--
		}

		lnSeries := func(val *big.Float) *big.Float {
			num := new(big.Float).SetPrec(prec).Sub(val, bfOne)
			den := new(big.Float).SetPrec(prec).Add(val, bfOne)
			u := new(big.Float).SetPrec(prec).Quo(num, den)
			u2 := new(big.Float).SetPrec(prec).Mul(u, u)
			term := new(big.Float).SetPrec(prec).Set(u)
			sum := new(big.Float).SetPrec(prec).Set(bfZero)
			for i := int64(0); i < 200; i++ {
				denom := new(big.Float).SetPrec(prec).SetInt64(2*i + 1)
				sum.Add(sum, new(big.Float).SetPrec(prec).Quo(term, denom))
				term.Mul(term, u2)
			}
			return sum.Mul(sum, bfTwo)
		}

		ln2 := lnSeries(bfTwo)
		res := new(big.Float).SetPrec(prec).Mul(ln2, new(big.Float).SetPrec(prec).SetInt64(k))
		return res.Add(res, lnSeries(m))
	}

	termA := new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt64(wA), lnBigInt(balA.BigInt()))
	termB := new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt64(wB), lnBigInt(balB.BigInt()))
	return termA.Add(termA, termB)
}

func pow10Int(exp int) osmomath.Int {
	return osmomath.NewIntFromBigInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil))
}

func TestBalancerDirectionalBigDecLargeReserveConservation(t *testing.T) {
	ctx := sdk.Context{}

	// Explicit regression checks for 10^25 reserves with 0.3% swap fee.
	t.Run("large reserve 1e25 exact directional swap bounds", func(t *testing.T) {
		reserve := pow10Int(25)
		swapFee := osmomath.MustNewDecFromStr("0.003")
		pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
			SwapFee: swapFee,
			ExitFee: osmomath.ZeroDec(),
		}, []balancer.PoolAsset{
			{Token: sdk.NewCoin("tokenA", reserve), Weight: osmomath.NewInt(50)},
			{Token: sdk.NewCoin("tokenB", reserve), Weight: osmomath.NewInt(50)},
		}, time.Unix(1618700000, 0))
		require.NoError(t, err)

		// Exact out = floor(1e25 * 5_004_940 / (1e25 + 5_004_940)) = 5_004_939 <= 5_004_940.
		outCoin, err := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewInt64Coin("tokenA", 5_020_000)), "tokenB", swapFee)
		require.NoError(t, err)
		require.True(t, outCoin.Amount.LTE(osmomath.NewInt(5_004_940)),
			"CalcOutAmtGivenIn(5_020_000) returned %s > 5_004_940", outCoin.Amount)
		require.Equal(t, osmomath.NewInt(5_004_939), outCoin.Amount)

		// Exact in = ceil(1e25 * 14_900_000 / ((1e25 - 14_900_000) * 0.997)) = 14_944_835.
		inCoin, err := pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("tokenB", 14_900_000)), "tokenA", swapFee)
		require.NoError(t, err)
		require.True(t, inCoin.Amount.GTE(osmomath.NewInt(14_944_835)),
			"CalcInAmtGivenOut(14_900_000) returned %s < 14_944_835", inCoin.Amount)
		require.Equal(t, osmomath.NewInt(14_944_835), inCoin.Amount)
	})

	// Property sweep across reserves [10^6 .. 10^27], weights 50/50 and 80/20, fees 0 and 0.003.
	reserveExps := []int{6, 12, 18, 21, 25, 27}
	weightPairs := [][2]int64{{50, 50}, {80, 20}}
	swapFees := []osmomath.Dec{osmomath.ZeroDec(), osmomath.MustNewDecFromStr("0.003")}

	for _, exp := range reserveExps {
		reserve := pow10Int(exp)
		for _, weights := range weightPairs {
			for _, fee := range swapFees {
				name := fmt.Sprintf("res=1e%d_w=%d-%d_fee=%s", exp, weights[0], weights[1], fee.String())
				t.Run(name, func(t *testing.T) {
					newPool := func() balancer.Pool {
						pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
							SwapFee: fee,
							ExitFee: osmomath.ZeroDec(),
						}, []balancer.PoolAsset{
							{Token: sdk.NewCoin("tokenA", reserve), Weight: osmomath.NewInt(weights[0])},
							{Token: sdk.NewCoin("tokenB", reserve), Weight: osmomath.NewInt(weights[1])},
						}, time.Unix(1618700000, 0))
						require.NoError(t, err)
						return pool
					}

					// Test trade sizes spanning small fixed amounts up to 1% of reserve.
					tradeSizes := []osmomath.Int{
						osmomath.NewInt(5_020_000),
						reserve.QuoRaw(1000),
						reserve.QuoRaw(100),
					}
					if exp == 6 {
						tradeSizes = []osmomath.Int{
							osmomath.NewInt(1_000),
							osmomath.NewInt(10_000),
							osmomath.NewInt(100_000),
						}
					}

					for _, tradeAmt := range tradeSizes {
						// 1. CalcOutAmtGivenIn preserves k_after >= k_before.
						pool := newPool()
						kBefore := weightedLogInvariant(t, reserve, reserve, weights[0], weights[1])
						outCoin, err := pool.SwapOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", tradeAmt)), "tokenB", fee)
						require.NoError(t, err)
						balA, _ := pool.GetTokenBalance("tokenA")
						balB, _ := pool.GetTokenBalance("tokenB")
						kAfter := weightedLogInvariant(t, balA, balB, weights[0], weights[1])
						require.True(t, kAfter.Cmp(kBefore) >= 0,
							"SwapOutAmtGivenIn decreased invariant for %s trade=%s: before=%s after=%s",
							name, tradeAmt, kBefore.Text('f', 24), kAfter.Text('f', 24))

						// Reverse swap of outCoin never returns more than tradeAmt.
						backCoin, err := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(outCoin), "tokenA", fee)
						require.NoError(t, err)
						require.True(t, backCoin.Amount.LTE(tradeAmt),
							"round-trip swap exceeded input for %s: in=%s back=%s", name, tradeAmt, backCoin.Amount)

						// 2. CalcInAmtGivenOut preserves k_after >= k_before.
						pool2 := newPool()
						inCoin, err := pool2.SwapInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", tradeAmt)), "tokenA", fee)
						require.NoError(t, err)
						balA2, _ := pool2.GetTokenBalance("tokenA")
						balB2, _ := pool2.GetTokenBalance("tokenB")
						kAfter2 := weightedLogInvariant(t, balA2, balB2, weights[0], weights[1])
						require.True(t, kAfter2.Cmp(kBefore) >= 0,
							"SwapInAmtGivenOut decreased invariant for %s trade=%s: before=%s after=%s",
							name, tradeAmt, kBefore.Text('f', 24), kAfter2.Text('f', 24))
						require.True(t, inCoin.Amount.IsPositive())
					}

					// 3. Single-asset JoinPool -> ExitSwapExactAmountOut round-trip conserves pool shares.
					pool3 := newPool()
					joinAmt := reserve.QuoRaw(1000)
					if joinAmt.IsZero() {
						joinAmt = osmomath.NewInt(1000)
					}
					sharesMinted, err := pool3.JoinPool(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", joinAmt)), fee)
					require.NoError(t, err)
					sharesBurned, err := pool3.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", joinAmt), pool3.GetTotalShares())
					require.NoError(t, err)
					require.True(t, sharesBurned.GTE(sharesMinted),
						"single-asset join->exit burned fewer shares (%s) than minted (%s) for %s",
						sharesBurned, sharesMinted, name)

					// 4. JoinPoolNoSwap -> ExitSwapExactAmountOut round-trip conserves pool shares.
					pool4 := newPool()
					noSwapAmt := reserve.QuoRaw(100)
					sharesNoSwap, err := pool4.JoinPoolNoSwap(ctx, sdk.NewCoins(
						sdk.NewCoin("tokenA", noSwapAmt),
						sdk.NewCoin("tokenB", noSwapAmt),
					), fee)
					require.NoError(t, err)
					// Exiting noSwapAmt of tokenA requires burning shares; since the user deposited
					// noSwapAmt of BOTH tokenA and tokenB, exiting ONLY tokenA for all sharesNoSwap
					// must require more than noSwapAmt of tokenA (or equivalently exiting noSwapAmt
					// of tokenA + noSwapAmt of tokenB sequentially burns >= sharesNoSwap).
					sharesForA, err := pool4.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", noSwapAmt), pool4.GetTotalShares())
					require.NoError(t, err)
					sharesForB, err := pool4.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenB", noSwapAmt), pool4.GetTotalShares())
					require.NoError(t, err)
					require.True(t, sharesForA.Add(sharesForB).GTE(sharesNoSwap),
						"JoinPoolNoSwap -> ExitSwapExactAmountOut burned fewer shares than minted: minted=%s burned=%s for %s",
						sharesNoSwap, sharesForA.Add(sharesForB), name)
				})
			}
		}
	}
}

func TestBalancerNilValidationGuards(t *testing.T) {
	t.Run("PoolParams.Validate handles nil SwapFee and ExitFee without panicking", func(t *testing.T) {
		require.NotPanics(t, func() {
			err := (&balancer.PoolParams{}).Validate(nil)
			require.Error(t, err)

			err = (balancer.PoolParams{SwapFee: osmomath.ZeroDec()}).Validate(nil)
			require.ErrorIs(t, err, types.ErrNegativeExitFee)

			err = (balancer.PoolParams{ExitFee: osmomath.ZeroDec()}).Validate(nil)
			require.ErrorIs(t, err, types.ErrNegativeSpreadFactor)
		})
	})

	t.Run("ValidateUserSpecifiedWeight handles nil Int without panicking", func(t *testing.T) {
		require.NotPanics(t, func() {
			err := balancer.ValidateUserSpecifiedWeight(osmomath.Int{})
			require.ErrorIs(t, err, types.ErrNotPositiveWeight)
		})
	})

	t.Run("NewBalancerPool and MsgCreateBalancerPool handle nil weight/params without panicking", func(t *testing.T) {
		require.NotPanics(t, func() {
			_, err := balancer.NewBalancerPool(1, balancer.PoolParams{}, []balancer.PoolAsset{
				{Token: sdk.NewInt64Coin("foo", 100), Weight: osmomath.Int{}},
				{Token: sdk.NewInt64Coin("bar", 100), Weight: osmomath.NewInt(1)},
			}, time.Unix(1618700000, 0))
			require.Error(t, err)

			_, err = balancer.NewBalancerPool(1, balancer.PoolParams{}, []balancer.PoolAsset{
				{Token: sdk.NewInt64Coin("foo", 100), Weight: osmomath.NewInt(1)},
				{Token: sdk.NewInt64Coin("bar", 100), Weight: osmomath.NewInt(1)},
			}, time.Unix(1618700000, 0))
			require.Error(t, err)

			msg := balancer.MsgCreateBalancerPool{
				Sender:     sdk.AccAddress("addr________________").String(),
				PoolParams: &balancer.PoolParams{},
				PoolAssets: []balancer.PoolAsset{
					{Token: sdk.NewInt64Coin("foo", 100), Weight: osmomath.Int{}},
					{Token: sdk.NewInt64Coin("bar", 100), Weight: osmomath.NewInt(1)},
				},
			}
			require.ErrorIs(t, msg.ValidateBasic(), types.ErrNotPositiveWeight)
		})
	})
}

func TestBalancerDomainBoundsAndTotalSharesAccounting(t *testing.T) {
	ctx := sdk.Context{}
	newPool := func(wA, wB int64) balancer.Pool {
		pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
			SwapFee: osmomath.MustNewDecFromStr("0.003"),
			ExitFee: osmomath.ZeroDec(),
		}, []balancer.PoolAsset{
			{Token: sdk.NewInt64Coin("foo", 1_000_000), Weight: osmomath.NewInt(wA)},
			{Token: sdk.NewInt64Coin("bar", 1_000_000), Weight: osmomath.NewInt(wB)},
		}, time.Unix(1618700000, 0))
		require.NoError(t, err)
		return pool
	}

	t.Run("CalcInAmtGivenOut guards nil, non-positive, >= balance, and y >= 2 without panicking", func(t *testing.T) {
		pool := newPool(1, 1)
		fee := pool.GetSpreadFactor(ctx)

		require.NotPanics(t, func() {
			// Nil tokenOut amount
			_, err := pool.CalcInAmtGivenOut(ctx, sdk.Coins{{Denom: "foo", Amount: osmomath.Int{}}}, "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Zero tokenOut amount
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.Coins{{Denom: "foo", Amount: osmomath.ZeroInt()}}, "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Negative tokenOut amount
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.Coins{{Denom: "foo", Amount: osmomath.NewInt(-10)}}, "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Nil spread factor
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 100)), "bar", osmomath.Dec{})
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// tokenOut >= pool balance -> ErrTooManyTokensOut
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 1_000_000)), "bar", fee)
			require.ErrorIs(t, err, types.ErrTooManyTokensOut)
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 2_000_000)), "bar", fee)
			require.ErrorIs(t, err, types.ErrTooManyTokensOut)

			// y = bal / (bal - out) >= 2 (i.e. out >= bal/2) -> ErrInvalidMathApprox
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 500_000)), "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
			_, err = pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 600_000)), "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
		})

		// Extreme asymmetric weight ratio where y^w, bal*(y^w - 1), or fee division overflows BigDec returns error cleanly.
		asymPool := newPool(1_048_575, 1)
		require.NotPanics(t, func() {
			_, err := asymPool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 400_000)), "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Boundary where y^w fits in BigDec (~2^1014) but (y^w - 1) * balIn overflows maxDecBitLen.
			_, err = asymPool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 670)), "bar", fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Boundary where (y^w - 1) * balIn fits in BigDec but division by (1 - 0.99) overflows maxDecBitLen.
			highFee := osmomath.MustNewDecFromStr("0.99")
			_, err = asymPool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewInt64Coin("foo", 661)), "bar", highFee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
		})
	})

	t.Run("CalcTokenInShareAmountOut and JoinPoolTokenInMaxShareAmountOut domain bounds", func(t *testing.T) {
		pool := newPool(1, 1)
		fee := pool.GetSpreadFactor(ctx)
		totalShares := pool.GetTotalShares()

		require.NotPanics(t, func() {
			// Nil shareOutAmount
			_, err := pool.CalcTokenInShareAmountOut(ctx, "foo", osmomath.Int{}, fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
			_, err = pool.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", osmomath.Int{})
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Zero / negative shareOutAmount
			_, err = pool.CalcTokenInShareAmountOut(ctx, "foo", osmomath.ZeroInt(), fee)
			require.ErrorIs(t, err, types.ErrNotPositiveRequireAmount)
			_, err = pool.CalcTokenInShareAmountOut(ctx, "foo", osmomath.NewInt(-1), fee)
			require.ErrorIs(t, err, types.ErrNotPositiveRequireAmount)

			// Nil spreadFactor
			_, err = pool.CalcTokenInShareAmountOut(ctx, "foo", types.OneShare, osmomath.Dec{})
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// shareOutAmount >= totalShares (y >= 2)
			_, err = pool.CalcTokenInShareAmountOut(ctx, "foo", totalShares, fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
			_, err = pool.CalcTokenInShareAmountOut(ctx, "foo", totalShares.AddRaw(1), fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
			_, err = pool.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", totalShares)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)

			// Zero totalWeight pool
			zeroWeightPool := newPool(1, 1)
			zeroWeightPool.TotalWeight = osmomath.ZeroInt()
			_, err = zeroWeightPool.CalcTokenInShareAmountOut(ctx, "foo", types.OneShare, fee)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
			_, err = zeroWeightPool.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", types.OneShare)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
		})
	})

	t.Run("JoinPoolTokenInMaxShareAmountOut updates TotalShares and asset balance", func(t *testing.T) {
		pool := newPool(1, 1)
		beforeShares := pool.GetTotalShares()
		beforeBal, err := pool.GetTokenBalance("foo")
		require.NoError(t, err)

		shareOut := types.OneShare.MulRaw(5)
		tokenIn, err := pool.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", shareOut)
		require.NoError(t, err)
		require.True(t, tokenIn.IsPositive())

		require.Equal(t, beforeShares.Add(shareOut), pool.GetTotalShares(),
			"JoinPoolTokenInMaxShareAmountOut must add shareOutAmount to TotalShares")
		afterBal, err := pool.GetTokenBalance("foo")
		require.NoError(t, err)
		require.Equal(t, beforeBal.Add(tokenIn), afterBal)
	})

	t.Run("JoinPoolTokenInMaxShareAmountOut guards 256-bit post-join balance and totalShares overflow", func(t *testing.T) {
		maxUint256 := osmomath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))

		// Post-join asset balance overflow: bal = 2^256 - 10, small shareOut requires tokenIn > 10.
		poolBalOverflow, err := balancer.NewBalancerPool(2, balancer.PoolParams{
			SwapFee: osmomath.ZeroDec(),
			ExitFee: osmomath.ZeroDec(),
		}, []balancer.PoolAsset{
			{Token: sdk.NewCoin("foo", maxUint256.SubRaw(10)), Weight: osmomath.NewInt(1)},
			{Token: sdk.NewInt64Coin("bar", 1_000_000), Weight: osmomath.NewInt(1)},
		}, time.Unix(1618700000, 0))
		require.NoError(t, err)
		beforeBal := maxUint256.SubRaw(10)
		beforeShares := poolBalOverflow.GetTotalShares()

		require.NotPanics(t, func() {
			_, err := poolBalOverflow.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", types.OneShare)
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
		})
		gotBal, err := poolBalOverflow.GetTokenBalance("foo")
		require.NoError(t, err)
		require.Equal(t, beforeBal, gotBal, "pool asset balance must not mutate on overflow")
		require.Equal(t, beforeShares, poolBalOverflow.GetTotalShares(), "total shares must not mutate on overflow")

		// Post-join totalShares overflow: totalShares = 2^256 - 10, shareOut = 20 (< totalShares, y < 2).
		poolShareOverflow := newPool(1, 1)
		poolShareOverflow.TotalShares = sdk.NewCoin("gamm/pool/1", maxUint256.SubRaw(10))
		beforeBal2, err := poolShareOverflow.GetTokenBalance("foo")
		require.NoError(t, err)
		beforeShares2 := poolShareOverflow.GetTotalShares()

		require.NotPanics(t, func() {
			_, err := poolShareOverflow.JoinPoolTokenInMaxShareAmountOut(ctx, "foo", osmomath.NewInt(20))
			require.ErrorIs(t, err, types.ErrInvalidMathApprox)
		})
		gotBal2, err := poolShareOverflow.GetTokenBalance("foo")
		require.NoError(t, err)
		require.Equal(t, beforeBal2, gotBal2, "pool asset balance must not mutate on totalShares overflow")
		require.Equal(t, beforeShares2, poolShareOverflow.GetTotalShares(), "total shares must not mutate on overflow")
	})
}
