package balancer

import (
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
)

// lnBigInt512 computes ln(n) at 512-bit precision (~154 decimal digits) so that
// relative reserve deltas as small as 1 / 10^30 (~100 bits) are resolved cleanly.
func lnBigInt512(n *big.Int) *big.Float {
	const prec = 512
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
		for i := int64(0); i < 300; i++ {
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

// weightedLogK512 returns wA*ln(balA) + wB*ln(balB) at 512-bit precision.
func weightedLogK512(balA, balB osmomath.Int, wA, wB int64) *big.Float {
	const prec = 512
	tA := new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt64(wA), lnBigInt512(balA.BigInt()))
	tB := new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt64(wB), lnBigInt512(balB.BigInt()))
	return tA.Add(tA, tB)
}

// logValuePerShare512 returns (wA*ln(balA) + wB*ln(balB)) - (wA+wB)*ln(totalShares)
// which is proportional to ln(V / S) where V = balA^(wA/W) * balB^(wB/W).
// Pool invariant conservation for single-asset LP requires this quantity never decreases.
func logValuePerShare512(balA, balB, totalShares osmomath.Int, wA, wB int64) *big.Float {
	const prec = 512
	k := weightedLogK512(balA, balB, wA, wB)
	sTerm := new(big.Float).SetPrec(prec).Mul(new(big.Float).SetPrec(prec).SetInt64(wA+wB), lnBigInt512(totalShares.BigInt()))
	return k.Sub(k, sTerm)
}

// bigFloatGTEWithTinyEvalSlack checks a >= b allowing at most 1e-120 slack for
// 512-bit big.Float transcendental ln() rounding on exact mathematical equalities
// (90+ orders of magnitude smaller than 1 / 10^30).
func bigFloatGTEWithTinyEvalSlack(a, b *big.Float) bool {
	diff := new(big.Float).SetPrec(512).Sub(a, b)
	if diff.Sign() >= 0 {
		return true
	}
	tol, _, _ := big.ParseFloat("-1e-120", 10, 512, big.ToNearestEven)
	return diff.Cmp(tol) >= 0
}

// assertSwapConservesK verifies k_after >= k_before using exact big.Int product for
// equal weights and 512-bit log-invariant for arbitrary asymmetric weights.
func assertSwapConservesK(t *testing.T, balABefore, balBBefore, balAAfter, balBAfter osmomath.Int, wA, wB int64, msg string) {
	t.Helper()
	if wA == wB {
		before := new(big.Int).Mul(balABefore.BigInt(), balBBefore.BigInt())
		after := new(big.Int).Mul(balAAfter.BigInt(), balBAfter.BigInt())
		require.GreaterOrEqual(t, after.Cmp(before), 0, "%s (exact 50/50 product decreased)", msg)
		return
	}
	kBefore := weightedLogK512(balABefore, balBBefore, wA, wB)
	kAfter := weightedLogK512(balAAfter, balBAfter, wA, wB)
	require.True(t, bigFloatGTEWithTinyEvalSlack(kAfter, kBefore), "%s (before=%s after=%s)", msg, kBefore.Text('f', 36), kAfter.Text('f', 36))
}

// assertSingleAssetLPConservesVPS verifies V_after/S_after >= V_before/S_before using
// exact big.Int arithmetic for 50/50 pools (balA_after * S_before^2 >= balA_before * S_after^2)
// and 512-bit log-invariant for arbitrary asymmetric weights.
func assertSingleAssetLPConservesVPS(t *testing.T, balABefore, balBBefore, sharesBefore, balAAfter, balBAfter, sharesAfter osmomath.Int, wA, wB int64, msg string) {
	t.Helper()
	if wA == wB && balBBefore.Equal(balBAfter) {
		lhs := new(big.Int).Mul(balAAfter.BigInt(), new(big.Int).Mul(sharesBefore.BigInt(), sharesBefore.BigInt()))
		rhs := new(big.Int).Mul(balABefore.BigInt(), new(big.Int).Mul(sharesAfter.BigInt(), sharesAfter.BigInt()))
		require.GreaterOrEqual(t, lhs.Cmp(rhs), 0, "%s (exact 50/50 value/share decreased)", msg)
		return
	}
	vpsBefore := logValuePerShare512(balABefore, balBBefore, sharesBefore, wA, wB)
	vpsAfter := logValuePerShare512(balAAfter, balBAfter, sharesAfter, wA, wB)
	require.True(t, bigFloatGTEWithTinyEvalSlack(vpsAfter, vpsBefore), "%s (before=%s after=%s)", msg, vpsBefore.Text('f', 36), vpsAfter.Text('f', 36))
}

func randomReserve(rng *rand.Rand, maxExp int) osmomath.Int {
	exp := rng.Intn(maxExp + 1) // 0..maxExp => 1..10^maxExp
	if exp == 0 {
		return osmomath.NewInt(rng.Int63n(9) + 1)
	}
	pow10 := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
	mant := big.NewInt(rng.Int63n(9_000) + 1_000)
	v := new(big.Int).Mul(pow10, mant)
	v.Quo(v, big.NewInt(1_000))
	return osmomath.NewIntFromBigInt(v)
}

func randomTradeAmount(rng *rand.Rand, reserve osmomath.Int) osmomath.Int {
	if reserve.LTE(osmomath.OneInt()) {
		return osmomath.OneInt()
	}
	switch rng.Intn(5) {
	case 0:
		// Tiny absolute amount
		return osmomath.NewInt(rng.Int63n(100) + 1)
	case 1:
		// Small fraction (~1e-6 to 1e-3 of reserve)
		denom := rng.Int63n(1_000_000) + 1_000
		amt := reserve.QuoRaw(denom)
		if amt.IsZero() {
			return osmomath.OneInt()
		}
		return amt
	case 2:
		// Medium fraction (0.1% to 20% of reserve)
		bps := rng.Int63n(2000) + 10
		amt := reserve.MulRaw(bps).QuoRaw(10000)
		if amt.IsZero() {
			return osmomath.OneInt()
		}
		return amt
	case 3:
		// Near 49% of reserve (approaching the y < 2 power domain boundary)
		bps := rng.Int63n(1900) + 3000 // 30%..49%
		amt := reserve.MulRaw(bps).QuoRaw(10000)
		if amt.IsZero() {
			return osmomath.OneInt()
		}
		return amt
	default:
		// Large multiple for CalcOutAmtGivenIn (up to 10x reserve)
		mult := rng.Int63n(10) + 1
		return reserve.MulRaw(mult)
	}
}

func mustNewTwoAssetPool(t *testing.T, balA, balB osmomath.Int, wA, wB int64, swapFee, exitFee osmomath.Dec) Pool {
	t.Helper()
	pool, err := NewBalancerPool(1, PoolParams{
		SwapFee: swapFee,
		ExitFee: exitFee,
	}, []PoolAsset{
		{Token: sdk.NewCoin("tokenA", balA), Weight: osmomath.NewInt(wA)},
		{Token: sdk.NewCoin("tokenB", balB), Weight: osmomath.NewInt(wB)},
	}, time.Unix(1700000000, 0))
	require.NoError(t, err)
	return pool
}

// TestBalancerSwapInvariants_Randomized tests CalcOutAmtGivenIn and CalcInAmtGivenOut
// across 1,000 deterministic randomized cases covering reserves from 1 to 10^30,
// asymmetric weights (1:99, 50:50, 1:1000000, etc.), and fees [0, 0.5).
func TestBalancerSwapInvariants_Randomized(t *testing.T) {
	t.Parallel()
	ctx := sdk.Context{}
	rng := rand.New(rand.NewSource(180402))

	weightPairs := [][2]int64{
		{50, 50},
		{1, 99},
		{99, 1},
		{80, 20},
		{20, 80},
		{1, 1_000_000},
		{1_000_000, 1},
		{3, 7},
		{1, 10_000},
	}
	fees := []osmomath.Dec{
		osmomath.ZeroDec(),
		osmomath.MustNewDecFromStr("0.0001"),
		osmomath.MustNewDecFromStr("0.003"),
		osmomath.MustNewDecFromStr("0.01"),
		osmomath.MustNewDecFromStr("0.1"),
		osmomath.MustNewDecFromStr("0.5"),
	}

	outSuccesses := 0
	inSuccesses := 0

	for i := 0; i < 1000; i++ {
		balA := randomReserve(rng, 30)
		balB := randomReserve(rng, 30)
		wp := weightPairs[i%len(weightPairs)]
		fee := fees[rng.Intn(len(fees))]

		pool := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], fee, osmomath.ZeroDec())

		// --- 1. CalcOutAmtGivenIn invariants ---
		amtIn1 := randomTradeAmount(rng, balA)
		out1, err1 := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", amtIn1)), "tokenB", fee)
		if err1 == nil {
			outSuccesses++
			require.True(t, out1.Amount.IsPositive())
			require.True(t, out1.Amount.LT(balB), "iter=%d output must remain strictly below pool balance", i)

			// Pool invariant conservation: k_after >= k_before.
			assertSwapConservesK(t, balA, balB, balA.Add(amtIn1), balB.Sub(out1.Amount), wp[0], wp[1],
				fmt.Sprintf("iter=%d CalcOutAmtGivenIn decreased k: w=%v bal=(%s,%s) in=%s out=%s fee=%s",
					i, wp, balA, balB, amtIn1, out1.Amount, fee))

			// Monotonicity: larger input must yield >= output.
			delta := amtIn1.QuoRaw(10).Add(osmomath.OneInt())
			amtIn2 := amtIn1.Add(delta)
			if new(big.Int).Add(balA.BigInt(), amtIn2.BigInt()).BitLen() <= 256 {
				out2, err2 := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", amtIn2)), "tokenB", fee)
				if err2 == nil {
					require.True(t, out2.Amount.GTE(out1.Amount),
						"iter=%d CalcOutAmtGivenIn not monotone: out(%s)=%s > out(%s)=%s",
						i, amtIn1, out1.Amount, amtIn2, out2.Amount)
				}
			}

			// Round-trip swap-and-reverse on post-swap pool must never profit user (back <= amtIn1).
			poolCopy := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], fee, osmomath.ZeroDec())
			swappedOut, errSwap := poolCopy.SwapOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", amtIn1)), "tokenB", fee)
			require.NoError(t, errSwap)
			require.Equal(t, out1, swappedOut)
			backIn, errBack := poolCopy.CalcOutAmtGivenIn(ctx, sdk.NewCoins(swappedOut), "tokenA", fee)
			if errBack == nil {
				require.True(t, backIn.Amount.LTE(amtIn1),
					"iter=%d round-trip swap gave user profit: in=%s out=%s back=%s w=%v fee=%s",
					i, amtIn1, swappedOut.Amount, backIn.Amount, wp, fee)
			}
		}

		// --- 2. CalcInAmtGivenOut invariants ---
		amtOut1 := randomTradeAmount(rng, balB)
		inReq1, errIn1 := pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", amtOut1)), "tokenA", fee)
		if errIn1 == nil {
			inSuccesses++
			require.True(t, inReq1.Amount.IsPositive())

			// Pool invariant conservation: k_after >= k_before.
			assertSwapConservesK(t, balA, balB, balA.Add(inReq1.Amount), balB.Sub(amtOut1), wp[0], wp[1],
				fmt.Sprintf("iter=%d CalcInAmtGivenOut decreased k: w=%v bal=(%s,%s) out=%s inReq=%s fee=%s",
					i, wp, balA, balB, amtOut1, inReq1.Amount, fee))

			// Monotonicity: larger desired out must require >= input.
			amtOut2 := amtOut1.Add(amtOut1.QuoRaw(10).Add(osmomath.OneInt()))
			if amtOut2.LT(balB) {
				inReq2, errIn2 := pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", amtOut2)), "tokenA", fee)
				if errIn2 == nil {
					require.True(t, inReq2.Amount.GTE(inReq1.Amount),
						"iter=%d CalcInAmtGivenOut not monotone: in(%s)=%s > in(%s)=%s",
						i, amtOut1, inReq1.Amount, amtOut2, inReq2.Amount)
				}
			}

			// Round-trip quote invariant:
			// 1. Swapping `amtOut1` back into the post-swap pool can never return > inReq1.
			if new(big.Int).Add(balA.BigInt(), inReq1.Amount.BigInt()).BitLen() <= 256 {
				poolCopy := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], fee, osmomath.ZeroDec())
				swappedIn, errSwap := poolCopy.SwapInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", amtOut1)), "tokenA", fee)
				require.NoError(t, errSwap)
				require.Equal(t, inReq1, swappedIn)
				backCoin, errBack := poolCopy.CalcOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", amtOut1)), "tokenA", fee)
				if errBack == nil {
					require.True(t, backCoin.Amount.LTE(inReq1.Amount),
						"iter=%d SwapInAmtGivenOut reverse gave user advantage: inReq=%s out=%s back=%s",
						i, inReq1.Amount, amtOut1, backCoin.Amount)
				}
			}

			// 2. Feeding inReq1 into CalcOutAmtGivenIn on the SAME pool must still strictly
			//    conserve pool invariant k_after >= k_before (directional rounding never yields
			//    user advantage even under extreme 1:99 / 1:1000000 weight asymmetry).
			outFromIn, errOut := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(inReq1), "tokenB", fee)
			if errOut == nil {
				assertSwapConservesK(t, balA, balB, balA.Add(inReq1.Amount), balB.Sub(outFromIn.Amount), wp[0], wp[1],
					fmt.Sprintf("iter=%d CalcOutGivenIn(CalcInGivenOut(%s))=%s violated k conservation", i, amtOut1, outFromIn.Amount))
				// For equal-weight exact algebraic path, CalcOutGivenIn(CalcInGivenOut(out)) >= out ALWAYS!
				if wp[0] == wp[1] {
					require.True(t, outFromIn.Amount.GTE(amtOut1),
						"iter=%d equal-weight CalcOutGivenIn(CalcInGivenOut(%s)) = %s < %s",
						i, amtOut1, outFromIn.Amount, amtOut1)
				}
			}
		}
	}

	require.Greater(t, outSuccesses, 400, "expected substantial CalcOutAmtGivenIn coverage")
	require.Greater(t, inSuccesses, 300, "expected substantial CalcInAmtGivenOut coverage")
}

// TestBalancerSingleAssetLPInvariants_Randomized tests single-asset join (CalcJoinPoolShares),
// exact-shares join (CalcTokenInShareAmountOut), and single-asset exit (ExitSwapExactAmountOut)
// across 600 randomized configurations for monotonicity, value-per-share conservation,
// and join->exit round-trip no-profit guarantees.
func TestBalancerSingleAssetLPInvariants_Randomized(t *testing.T) {
	t.Parallel()
	ctx := sdk.Context{}
	rng := rand.New(rand.NewSource(180403))

	weightPairs := [][2]int64{
		{50, 50},
		{1, 99},
		{99, 1},
		{80, 20},
		{1, 1_000_000},
		{1_000_000, 1},
	}
	fees := []osmomath.Dec{
		osmomath.ZeroDec(),
		osmomath.MustNewDecFromStr("0.003"),
		osmomath.MustNewDecFromStr("0.05"),
	}

	joinSuccesses := 0
	exitSuccesses := 0
	exactShareJoinSuccesses := 0

	for i := 0; i < 600; i++ {
		balA := randomReserve(rng, 28)
		balB := randomReserve(rng, 28)
		wp := weightPairs[i%len(weightPairs)]
		swapFee := fees[rng.Intn(len(fees))]
		exitFee := fees[rng.Intn(len(fees))]

		// 1. Single-asset join invariants
		pool := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], swapFee, exitFee)
		totalSharesBefore := pool.GetTotalShares()

		// Deposit in [1, 45% of balA]
		joinAmt1 := balA.MulRaw(rng.Int63n(4500) + 1).QuoRaw(10000)
		if joinAmt1.IsZero() {
			joinAmt1 = osmomath.OneInt()
		}

		shares1, joined1, errJ1 := pool.CalcJoinPoolShares(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", joinAmt1)), swapFee)
		if errJ1 == nil && shares1.IsPositive() {
			joinSuccesses++
			require.Equal(t, sdk.NewCoins(sdk.NewCoin("tokenA", joinAmt1)), joined1)

			// Value per share must not decrease after single-asset join.
			assertSingleAssetLPConservesVPS(t, balA, balB, totalSharesBefore, balA.Add(joinAmt1), balB, totalSharesBefore.Add(shares1), wp[0], wp[1],
				fmt.Sprintf("iter=%d single-asset join diluted value/share: w=%v bal=(%s,%s) in=%s shares=%s fee=%s",
					i, wp, balA, balB, joinAmt1, shares1, swapFee))

			// Monotonicity: larger deposit yields >= shares.
			joinAmt2 := joinAmt1.Add(joinAmt1.QuoRaw(10).Add(osmomath.OneInt()))
			shares2, _, errJ2 := pool.CalcJoinPoolShares(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", joinAmt2)), swapFee)
			if errJ2 == nil {
				require.True(t, shares2.GTE(shares1),
					"iter=%d single-asset join not monotone: shares(%s)=%s > shares(%s)=%s",
					i, joinAmt1, shares1, joinAmt2, shares2)
			}

			// Round-trip: JoinPool(joinAmt1) -> ExitSwapExactAmountOut(joinAmt1) must require >= minted shares!
			poolRT := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], swapFee, exitFee)
			minted, errJoin := poolRT.JoinPool(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", joinAmt1)), swapFee)
			require.NoError(t, errJoin)
			require.Equal(t, shares1, minted)
			sharesReq, errExit := poolRT.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", joinAmt1), poolRT.GetTotalShares())
			if errExit == nil {
				require.True(t, sharesReq.GTE(minted),
					"iter=%d single-asset join->exit arbitrage: minted=%s exitReq=%s w=%v in=%s",
					i, minted, sharesReq, wp, joinAmt1)
			}
		}

		// 2. CalcTokenInShareAmountOut invariants
		pool2 := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], swapFee, exitFee)
		shareTarget1 := pool2.GetTotalShares().MulRaw(rng.Int63n(2000) + 1).QuoRaw(10000)
		if shareTarget1.IsZero() {
			shareTarget1 = osmomath.OneInt()
		}
		tokIn1, errT1 := pool2.CalcTokenInShareAmountOut(ctx, "tokenA", shareTarget1, swapFee)
		if errT1 == nil {
			exactShareJoinSuccesses++
			require.True(t, tokIn1.IsPositive())
			assertSingleAssetLPConservesVPS(t, balA, balB, totalSharesBefore, balA.Add(tokIn1), balB, totalSharesBefore.Add(shareTarget1), wp[0], wp[1],
				fmt.Sprintf("iter=%d CalcTokenInShareAmountOut diluted value/share: w=%v bal=(%s,%s) shares=%s tokIn=%s",
					i, wp, balA, balB, shareTarget1, tokIn1))

			// Monotonicity
			shareTarget2 := shareTarget1.Add(shareTarget1.QuoRaw(10).Add(osmomath.OneInt()))
			if shareTarget2.LT(pool2.GetTotalShares()) {
				tokIn2, errT2 := pool2.CalcTokenInShareAmountOut(ctx, "tokenA", shareTarget2, swapFee)
				if errT2 == nil {
					require.True(t, tokIn2.GTE(tokIn1),
						"iter=%d CalcTokenInShareAmountOut not monotone", i)
				}
			}
		}

		// 3. ExitSwapExactAmountOut invariants
		pool3 := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], swapFee, exitFee)
		exitOut1 := balA.MulRaw(rng.Int63n(3500) + 1).QuoRaw(10000)
		if exitOut1.IsZero() {
			exitOut1 = osmomath.OneInt()
		}
		if exitOut1.LT(balA) {
			sharesBurned1, errE1 := pool3.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", exitOut1), pool3.GetTotalShares())
			if errE1 == nil {
				exitSuccesses++
				require.True(t, sharesBurned1.IsPositive())
				require.True(t, sharesBurned1.LT(totalSharesBefore))
				balAAfter, _ := pool3.GetTokenBalance("tokenA")
				assertSingleAssetLPConservesVPS(t, balA, balB, totalSharesBefore, balAAfter, balB, pool3.GetTotalShares(), wp[0], wp[1],
					fmt.Sprintf("iter=%d ExitSwapExactAmountOut diluted value/share: w=%v bal=(%s,%s) out=%s shares=%s",
						i, wp, balA, balB, exitOut1, sharesBurned1))

				// Monotonicity on fresh pool
				exitOut2 := exitOut1.Add(exitOut1.QuoRaw(10).Add(osmomath.OneInt()))
				if exitOut2.LT(balA) {
					pool3b := mustNewTwoAssetPool(t, balA, balB, wp[0], wp[1], swapFee, exitFee)
					sharesBurned2, errE2 := pool3b.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", exitOut2), pool3b.GetTotalShares())
					if errE2 == nil {
						require.True(t, sharesBurned2.GTE(sharesBurned1),
							"iter=%d ExitSwapExactAmountOut not monotone: shares(%s)=%s > shares(%s)=%s",
							i, exitOut1, sharesBurned1, exitOut2, sharesBurned2)
					}
				}
			}
		}
	}

	require.Greater(t, joinSuccesses, 200)
	require.Greater(t, exactShareJoinSuccesses, 150)
	require.Greater(t, exitSuccesses, 200)
}

// TestBalancerZeroNegativeOverflowNoPanic guarantees that zero, negative, nil,
// out-of-domain, and 256-bit overflow inputs return errors cleanly and never panic.
func TestBalancerZeroNegativeOverflowNoPanic(t *testing.T) {
	ctx := sdk.Context{}
	maxUint256 := osmomath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	halfMax := osmomath.NewIntFromBigInt(new(big.Int).Lsh(big.NewInt(1), 255))

	validPool := mustNewTwoAssetPool(t, osmomath.NewInt(1_000_000), osmomath.NewInt(1_000_000), 50, 50, osmomath.ZeroDec(), osmomath.ZeroDec())
	hugePool := mustNewTwoAssetPool(t, halfMax, halfMax, 1, 1_000_000, osmomath.ZeroDec(), osmomath.ZeroDec())

	edgeAmounts := []osmomath.Int{
		{}, // nil Int
		osmomath.ZeroInt(),
		osmomath.NewInt(-1),
		osmomath.NewInt(-1_000_000),
		halfMax,
		maxUint256,
	}
	edgeFees := []osmomath.Dec{
		{}, // nil Dec
		osmomath.MustNewDecFromStr("-0.01"),
		osmomath.OneDec(),
		osmomath.MustNewDecFromStr("1.5"),
		osmomath.ZeroDec(),
	}

	for _, amt := range edgeAmounts {
		for _, fee := range edgeFees {
			for _, pool := range []Pool{validPool, hugePool} {
				p := pool
				coinA := sdk.Coin{Denom: "tokenA", Amount: amt}
				coinB := sdk.Coin{Denom: "tokenB", Amount: amt}
				coinsA := sdk.Coins{coinA}
				coinsB := sdk.Coins{coinB}

				require.NotPanics(t, func() {
					_, _ = p.CalcOutAmtGivenIn(ctx, coinsA, "tokenB", fee)
				}, "CalcOutAmtGivenIn panicked amt=%v fee=%v", amt, fee)

				require.NotPanics(t, func() {
					_, _ = p.CalcInAmtGivenOut(ctx, coinsB, "tokenA", fee)
				}, "CalcInAmtGivenOut panicked amt=%v fee=%v", amt, fee)

				require.NotPanics(t, func() {
					_, _, _ = p.CalcJoinPoolShares(ctx, coinsA, fee)
				}, "CalcJoinPoolShares panicked amt=%v fee=%v", amt, fee)

				require.NotPanics(t, func() {
					_, _ = p.CalcTokenInShareAmountOut(ctx, "tokenA", amt, fee)
				}, "CalcTokenInShareAmountOut panicked amt=%v fee=%v", amt, fee)

				require.NotPanics(t, func() {
					pCopy := p
					pCopy.PoolParams.SwapFee = fee
					_, _ = pCopy.JoinPoolTokenInMaxShareAmountOut(ctx, "tokenA", amt)
				}, "JoinPoolTokenInMaxShareAmountOut panicked amt=%v fee=%v", amt, fee)

				require.NotPanics(t, func() {
					pCopy := p
					pCopy.PoolParams.SwapFee = fee
					_, _ = pCopy.ExitSwapExactAmountOut(ctx, coinA, amt)
				}, "ExitSwapExactAmountOut panicked amt=%v fee=%v", amt, fee)
			}
		}
	}

	// Verify specific invalid inputs explicitly return errors (not nil).
	_, err := validPool.CalcOutAmtGivenIn(ctx, sdk.Coins{{Denom: "tokenA", Amount: osmomath.ZeroInt()}}, "tokenB", osmomath.ZeroDec())
	require.Error(t, err)
	_, err = validPool.CalcOutAmtGivenIn(ctx, sdk.Coins{{Denom: "tokenA", Amount: osmomath.NewInt(-5)}}, "tokenB", osmomath.ZeroDec())
	require.Error(t, err)
	_, err = validPool.CalcOutAmtGivenIn(ctx, sdk.Coins{{Denom: "tokenA", Amount: osmomath.NewInt(10)}}, "unknown", osmomath.ZeroDec())
	require.Error(t, err)
	_, err = validPool.CalcInAmtGivenOut(ctx, sdk.Coins{{Denom: "tokenB", Amount: osmomath.NewInt(1_000_000)}}, "tokenA", osmomath.ZeroDec())
	require.Error(t, err)
	_, err = hugePool.CalcOutAmtGivenIn(ctx, sdk.Coins{{Denom: "tokenA", Amount: maxUint256}}, "tokenB", osmomath.ZeroDec())
	require.Error(t, err)

	// Direct checked BigDec helpers with invalid / negative / nil inputs must never panic.
	require.NotPanics(t, func() {
		_, err = mulBigDecChecked(osmomath.BigDec{}, oneBigDec, osmomath.RoundUp)
		require.Error(t, err)
		_, err = quoBigDecChecked(oneBigDec, osmomath.ZeroBigDec(), osmomath.RoundUp)
		require.Error(t, err)
		_, err = bigDecToSDKIntChecked(osmomath.BigDec{}, false)
		require.Error(t, err)
		_, err = bigDecToSDKIntChecked(oneBigDec.Neg(), true)
		require.Error(t, err)
		_, err = solveConstantFunctionInvariantDirected(
			osmomath.ZeroBigDec(), oneBigDec, oneBigDec, oneBigDec, oneBigDec, osmomath.RoundDown,
		)
		require.Error(t, err)
	})
}

func FuzzBalancerSwapInvariants(f *testing.F) {
	f.Add(uint64(1_000_000), uint64(1_000_000), uint64(50), uint64(50), uint16(30), uint64(10_000), uint8(0))
	f.Add(uint64(1), uint64(100_000_000), uint64(1), uint64(99), uint16(0), uint64(1), uint8(18))
	f.Add(uint64(5_000), uint64(9_000), uint64(1), uint64(1_000_000), uint16(100), uint64(500), uint8(24))
	f.Add(uint64(100), uint64(100), uint64(1_000_000), uint64(1), uint16(5000), uint64(49), uint8(12))

	f.Fuzz(func(t *testing.T, rawA, rawB, rawWA, rawWB uint64, feeBps uint16, rawAmt uint64, scaleExp uint8) {
		ctx := sdk.Context{}
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scaleExp%22)), nil)
		balA := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawA%1_000_000_000+1), scale))
		balB := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawB%1_000_000_000+1), scale))
		wA := int64(rawWA%1_000_000) + 1
		wB := int64(rawWB%1_000_000) + 1
		fee := osmomath.NewDec(int64(feeBps % 9999)).QuoInt64(10000)
		amt := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawAmt%1_000_000_000+1), scale))

		pool, err := NewBalancerPool(1, PoolParams{SwapFee: fee, ExitFee: osmomath.ZeroDec()}, []PoolAsset{
			{Token: sdk.NewCoin("tokenA", balA), Weight: osmomath.NewInt(wA)},
			{Token: sdk.NewCoin("tokenB", balB), Weight: osmomath.NewInt(wB)},
		}, time.Unix(1700000000, 0))
		require.NoError(t, err)

		outCoin, errOut := pool.CalcOutAmtGivenIn(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", amt)), "tokenB", fee)
		if errOut == nil {
			require.True(t, outCoin.Amount.IsPositive())
			require.True(t, outCoin.Amount.LT(balB))
			assertSwapConservesK(t, balA, balB, balA.Add(amt), balB.Sub(outCoin.Amount), wA, wB,
				fmt.Sprintf("k decreased in CalcOutAmtGivenIn: bal=(%s,%s) w=(%d,%d) amt=%s out=%s fee=%s",
					balA, balB, wA, wB, amt, outCoin.Amount, fee))
		}

		inCoin, errIn := pool.CalcInAmtGivenOut(ctx, sdk.NewCoins(sdk.NewCoin("tokenB", amt)), "tokenA", fee)
		if errIn == nil {
			require.True(t, inCoin.Amount.IsPositive())
			if new(big.Int).Add(balA.BigInt(), inCoin.Amount.BigInt()).BitLen() <= 256 {
				assertSwapConservesK(t, balA, balB, balA.Add(inCoin.Amount), balB.Sub(amt), wA, wB,
					fmt.Sprintf("k decreased in CalcInAmtGivenOut: bal=(%s,%s) w=(%d,%d) out=%s in=%s fee=%s",
						balA, balB, wA, wB, amt, inCoin.Amount, fee))
			}
		}
	})
}

func FuzzBalancerSingleAssetLPInvariants(f *testing.F) {
	f.Add(uint64(1_000_000), uint64(1_000_000), uint64(50), uint64(50), uint16(30), uint16(10), uint64(10_000), uint8(0))
	f.Add(uint64(500), uint64(900), uint64(1), uint64(99), uint16(0), uint16(0), uint64(100), uint8(18))
	f.Add(uint64(10_000), uint64(10_000), uint64(1), uint64(1_000_000), uint16(50), uint16(0), uint64(1_000), uint8(12))

	f.Fuzz(func(t *testing.T, rawA, rawB, rawWA, rawWB uint64, swapFeeBps, exitFeeBps uint16, rawAmt uint64, scaleExp uint8) {
		ctx := sdk.Context{}
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scaleExp%20)), nil)
		balA := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawA%1_000_000_000+2), scale))
		balB := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawB%1_000_000_000+2), scale))
		wA := int64(rawWA%1_000_000) + 1
		wB := int64(rawWB%1_000_000) + 1
		swapFee := osmomath.NewDec(int64(swapFeeBps % 5000)).QuoInt64(10000)
		exitFee := osmomath.NewDec(int64(exitFeeBps % 5000)).QuoInt64(10000)
		amt := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(rawAmt%1_000_000_000+1), scale))

		pool, err := NewBalancerPool(1, PoolParams{SwapFee: swapFee, ExitFee: exitFee}, []PoolAsset{
			{Token: sdk.NewCoin("tokenA", balA), Weight: osmomath.NewInt(wA)},
			{Token: sdk.NewCoin("tokenB", balB), Weight: osmomath.NewInt(wB)},
		}, time.Unix(1700000000, 0))
		require.NoError(t, err)

		sharesBefore := pool.GetTotalShares()

		minted, _, errJoin := pool.CalcJoinPoolShares(ctx, sdk.NewCoins(sdk.NewCoin("tokenA", amt)), swapFee)
		if errJoin == nil && minted.IsPositive() {
			assertSingleAssetLPConservesVPS(t, balA, balB, sharesBefore, balA.Add(amt), balB, sharesBefore.Add(minted), wA, wB, "fuzz single-asset join")
		}

		poolExit := pool
		poolExit.PoolAssets = pool.GetAllPoolAssets()
		if amt.LT(balA) {
			burned, errExit := poolExit.ExitSwapExactAmountOut(ctx, sdk.NewCoin("tokenA", amt), sharesBefore)
			if errExit == nil {
				require.True(t, burned.IsPositive())
				balAAfter, _ := poolExit.GetTokenBalance("tokenA")
				assertSingleAssetLPConservesVPS(t, balA, balB, sharesBefore, balAAfter, balB, poolExit.GetTotalShares(), wA, wB, "fuzz single-asset exit")
			}
		}
	})
}
