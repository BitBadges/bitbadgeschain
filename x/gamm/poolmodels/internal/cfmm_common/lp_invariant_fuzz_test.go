package cfmm_common_test

import (
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/internal/cfmm_common"
)

func randBigIntUpToPow10(rng *rand.Rand, maxExp int) osmomath.Int {
	exp := rng.Intn(maxExp + 1)
	if exp == 0 {
		return osmomath.NewInt(rng.Int63n(9) + 1)
	}
	base := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
	mant := big.NewInt(rng.Int63n(9_000) + 1_000)
	v := new(big.Int).Mul(base, mant)
	v.Quo(v, big.NewInt(1_000))
	return osmomath.NewIntFromBigInt(v)
}

// assertMaximalExactRatioJoinInvariants checks all mathematical and safety invariants
// for a successful MaximalExactRatioJoin call:
//  1. remCoins <= tokensIn (no remainder coin exceeds caller balance).
//  2. consumed = tokensIn - remCoins has every coin in [0, tokensIn].
//  3. If numShares == 0 => remCoins == tokensIn (zero coins consumed for zero shares).
//  4. If numShares > 0:
//     a. Exact integer no-dilution check for EVERY asset i:
//        numShares * poolBal[i] <= consumed[i] * totalShares
//     b. Exact ratio preservation within rounding bounds:
//        for every asset i, consumed[i] <= ceil(minShareRatio * poolBal[i])
//        and consumed[i] >= floor(minShareRatio * poolBal[i])
//     c. Maximality: at least one asset has remCoins[denom] == 0 (its full input was used).
//     d. Post-join totalShares fits within 256-bit osmomath.Int.
func assertMaximalExactRatioJoinInvariants(
	t *testing.T,
	ctx sdk.Context,
	pool *balancer.Pool,
	tokensIn sdk.Coins,
	numShares osmomath.Int,
	remCoins sdk.Coins,
) {
	t.Helper()
	require.False(t, numShares.IsNegative(), "numShares must never be negative")
	require.False(t, remCoins.IsAnyGT(tokensIn), "remCoins (%s) must never exceed tokensIn (%s)", remCoins, tokensIn)

	consumed := tokensIn.Sub(remCoins...)
	require.False(t, consumed.IsAnyGT(tokensIn), "consumed (%s) must never exceed tokensIn (%s)", consumed, tokensIn)

	if numShares.IsZero() {
		require.True(t, remCoins.Equal(tokensIn), "zero shares must return all tokensIn as remCoins: rem=%s in=%s", remCoins, tokensIn)
		require.True(t, consumed.IsZero(), "zero shares must consume zero coins")
		return
	}

	poolLiq := pool.GetTotalPoolLiquidity(ctx)
	totalShares := pool.GetTotalShares()
	require.LessOrEqual(t, new(big.Int).Add(totalShares.BigInt(), numShares.BigInt()).BitLen(), 256)

	// Recompute exact minShareRatio = min_i floor(tokensIn[i] * 10^18 / poolBal[i]) / 10^18
	decPrec := new(big.Int).Exp(big.NewInt(10), big.NewInt(osmomath.DecPrecision), nil)
	var minRatioScaled *big.Int
	for _, coin := range tokensIn {
		pBal := poolLiq.AmountOf(coin.Denom).BigInt()
		r := new(big.Int).Mul(coin.Amount.BigInt(), decPrec)
		r.Quo(r, pBal)
		if minRatioScaled == nil || r.Cmp(minRatioScaled) < 0 {
			minRatioScaled = r
		}
	}

	atLeastOneExhausted := false
	for _, coin := range tokensIn {
		pBal := poolLiq.AmountOf(coin.Denom)
		used := consumed.AmountOf(coin.Denom)
		rem := remCoins.AmountOf(coin.Denom)
		require.Equal(t, coin.Amount, used.Add(rem), "used + rem must equal caller input for %s", coin.Denom)
		require.True(t, used.IsPositive(), "positive numShares requires positive consumed amount for %s", coin.Denom)

		if rem.IsZero() {
			atLeastOneExhausted = true
		}

		// No dilution: numShares * poolBal <= used * totalShares
		lhs := new(big.Int).Mul(numShares.BigInt(), pBal.BigInt())
		rhs := new(big.Int).Mul(used.BigInt(), totalShares.BigInt())
		require.LessOrEqual(t, lhs.Cmp(rhs), 0,
			"share dilution for %s: numShares(%s)*poolBal(%s) > used(%s)*totalShares(%s)",
			coin.Denom, numShares, pBal, used, totalShares)

		// Exact ratio rounding bound:
		// floor(minRatio * poolBal) <= used <= ceil(minRatio * poolBal) (or exact full input on limiting denom)
		prod := new(big.Int).Mul(minRatioScaled, pBal.BigInt())
		lo, r := new(big.Int).QuoRem(prod, decPrec, new(big.Int))
		hi := new(big.Int).Set(lo)
		if r.Sign() > 0 {
			hi.Add(hi, big.NewInt(1))
		}
		require.GreaterOrEqual(t, used.BigInt().Cmp(lo), 0,
			"consumed %s below floor(minRatio*poolBal) %s for %s", used, lo, coin.Denom)
		if rem.IsPositive() {
			require.LessOrEqual(t, used.BigInt().Cmp(hi), 0,
				"consumed %s above ceil(minRatio*poolBal) %s for %s", used, hi, coin.Denom)
		}
	}
	require.True(t, atLeastOneExhausted, "at least one limiting input coin must be fully consumed")
}

func TestMaximalExactRatioJoin_Invariants_Randomized(t *testing.T) {
	ctx := sdk.Context{}
	rng := rand.New(rand.NewSource(180404))
	assetCounts := []int{2, 3, 5, 8}

	successPositive := 0
	successZero := 0

	for i := 0; i < 1200; i++ {
		nAssets := assetCounts[i%len(assetCounts)]
		assets := make([]balancer.PoolAsset, nAssets)
		inCoins := make(sdk.Coins, nAssets)

		for j := 0; j < nAssets; j++ {
			denom := fmt.Sprintf("asset%d", j)
			bal := randBigIntUpToPow10(rng, 28)
			assets[j] = balancer.PoolAsset{
				Token:  sdk.NewCoin(denom, bal),
				Weight: osmomath.NewInt(rng.Int63n(100) + 1),
			}

			var amt osmomath.Int
			switch i % 6 {
			case 0:
				// Exact proportional join across assets
				amt = bal.MulRaw(int64(rng.Intn(10) + 1))
			case 1:
				// Dust on one asset to trigger minShareRatio == 0
				if j == 0 && bal.GT(osmomath.NewInt(1_000_000_000_000_000_000)) {
					amt = osmomath.OneInt()
				} else {
					amt = randBigIntUpToPow10(rng, 25)
				}
			default:
				amt = randBigIntUpToPow10(rng, 28)
			}
			inCoins[j] = sdk.NewCoin(denom, amt)
		}
		inCoins = inCoins.Sort()

		pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
			SwapFee: osmomath.ZeroDec(),
			ExitFee: osmomath.ZeroDec(),
		}, assets, time.Unix(1700000000, 0))
		require.NoError(t, err)

		// Also vary TotalShares across small and huge supplies.
		if i%5 == 0 {
			pool.TotalShares.Amount = randBigIntUpToPow10(rng, 28)
		} else if i%5 == 1 {
			pool.TotalShares.Amount = osmomath.NewInt(rng.Int63n(100) + 1)
		}

		var numShares osmomath.Int
		var remCoins sdk.Coins
		require.NotPanics(t, func() {
			numShares, remCoins, err = cfmm_common.MaximalExactRatioJoin(&pool, ctx, inCoins)
		})
		if err != nil {
			continue
		}
		if numShares.IsZero() {
			successZero++
		} else {
			successPositive++
		}
		assertMaximalExactRatioJoinInvariants(t, ctx, &pool, inCoins, numShares, remCoins)
	}

	require.Greater(t, successPositive, 600)
	require.Greater(t, successZero, 20)
}

func TestMaximalExactRatioJoin_EdgeAndOverflowNoPanic(t *testing.T) {
	ctx := sdk.Context{}
	maxUint256 := osmomath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))

	pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
		SwapFee: osmomath.ZeroDec(),
		ExitFee: osmomath.ZeroDec(),
	}, []balancer.PoolAsset{
		{Token: sdk.NewCoin("foo", osmomath.NewInt(1_000)), Weight: osmomath.NewInt(50)},
		{Token: sdk.NewCoin("bar", osmomath.NewInt(1_000)), Weight: osmomath.NewInt(50)},
	}, time.Unix(1700000000, 0))
	require.NoError(t, err)

	// Empty coins -> error, no panic
	_, _, err = cfmm_common.MaximalExactRatioJoin(&pool, ctx, sdk.Coins{})
	require.Error(t, err)

	// Zero / negative / nil amounts -> error, no panic
	for _, badAmt := range []osmomath.Int{{}, osmomath.ZeroInt(), osmomath.NewInt(-1)} {
		require.NotPanics(t, func() {
			_, _, err = cfmm_common.MaximalExactRatioJoin(&pool, ctx, sdk.Coins{
				{Denom: "bar", Amount: badAmt},
				{Denom: "foo", Amount: osmomath.NewInt(10)},
			})
			require.Error(t, err)
		})
	}

	// Unknown denom -> error, no panic
	_, _, err = cfmm_common.MaximalExactRatioJoin(&pool, ctx, sdk.NewCoins(sdk.NewInt64Coin("unknown", 10)))
	require.Error(t, err)

	// Zero / nil totalShares -> error, no panic
	zeroSharePool := pool
	zeroSharePool.TotalShares.Amount = osmomath.ZeroInt()
	_, _, err = cfmm_common.MaximalExactRatioJoin(&zeroSharePool, ctx, sdk.NewCoins(sdk.NewInt64Coin("bar", 10), sdk.NewInt64Coin("foo", 10)))
	require.Error(t, err)

	// Max 256-bit input coins -> overflow guarded, no panic
	require.NotPanics(t, func() {
		_, _, err = cfmm_common.MaximalExactRatioJoin(&pool, ctx, sdk.NewCoins(
			sdk.NewCoin("bar", maxUint256),
			sdk.NewCoin("foo", maxUint256),
		))
		require.Error(t, err)
	})
}

func FuzzMaximalExactRatioJoin(f *testing.F) {
	f.Add(uint64(100), uint64(200), uint64(10), uint64(25), uint64(1000), uint8(0))
	f.Add(uint64(1), uint64(1_000_000), uint64(1), uint64(1), uint64(100), uint8(18))
	f.Add(uint64(999_999), uint64(7), uint64(123_456), uint64(789), uint64(1_000_000_000), uint8(12))

	f.Fuzz(func(t *testing.T, bal1, bal2, in1, in2, shares uint64, scaleExp uint8) {
		ctx := sdk.Context{}
		scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scaleExp%20)), nil)
		pBal1 := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(bal1%1_000_000_000+1), scale))
		pBal2 := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(bal2%1_000_000_000+1), scale))
		cIn1 := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(in1%1_000_000_000+1), scale))
		cIn2 := osmomath.NewIntFromBigInt(new(big.Int).Mul(new(big.Int).SetUint64(in2%1_000_000_000+1), scale))

		pool, err := balancer.NewBalancerPool(1, balancer.PoolParams{
			SwapFee: osmomath.ZeroDec(),
			ExitFee: osmomath.ZeroDec(),
		}, []balancer.PoolAsset{
			{Token: sdk.NewCoin("assetA", pBal1), Weight: osmomath.NewInt(50)},
			{Token: sdk.NewCoin("assetB", pBal2), Weight: osmomath.NewInt(50)},
		}, time.Unix(1700000000, 0))
		require.NoError(t, err)
		pool.TotalShares.Amount = osmomath.NewIntFromUint64(shares%1_000_000_000_000 + 1)

		tokensIn := sdk.NewCoins(sdk.NewCoin("assetA", cIn1), sdk.NewCoin("assetB", cIn2))
		numShares, remCoins, err := cfmm_common.MaximalExactRatioJoin(&pool, ctx, tokensIn)
		if err != nil {
			return
		}
		assertMaximalExactRatioJoinInvariants(t, ctx, &pool, tokensIn, numShares, remCoins)
	})
}
