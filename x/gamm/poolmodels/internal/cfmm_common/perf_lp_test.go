package cfmm_common

import (
	"fmt"
	"math/big"
	"testing"

	"cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

type perfMockPool struct {
	types.CFMMPoolI
	liquidity   sdk.Coins
	totalShares osmomath.Int
}

func (p perfMockPool) GetTotalPoolLiquidity(_ sdk.Context) sdk.Coins {
	return p.liquidity
}

func (p perfMockPool) GetTotalShares() osmomath.Int {
	return p.totalShares
}

func legacyMaximalExactRatioJoin(p types.CFMMPoolI, ctx sdk.Context, tokensIn sdk.Coins) (numShares osmomath.Int, remCoins sdk.Coins, err error) {
	coinShareRatios := make([]osmomath.Dec, len(tokensIn))
	minShareRatio := math.LegacyMaxSortableDec
	maxShareRatio := osmomath.ZeroDec()

	poolLiquidity := p.GetTotalPoolLiquidity(ctx)
	totalShares := p.GetTotalShares()

	for i, coin := range tokensIn {
		poolBal := poolLiquidity.AmountOfNoDenomValidation(coin.Denom)
		if poolBal.IsZero() {
			return osmomath.ZeroInt(), sdk.Coins{}, fmt.Errorf("unexpected error in MaximalExactRatioJoin, denom %s has zero balance in pool", coin.Denom)
		}
		shareRatioRaw := new(big.Int).Mul(coin.Amount.BigInt(), legacyDecPrecision)
		shareRatioRaw.Quo(shareRatioRaw, poolBal.BigInt())
		if shareRatioRaw.BitLen() > legacyDecMaxBitLen {
			return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
		}
		shareRatio := osmomath.NewDecFromBigIntWithPrec(shareRatioRaw, osmomath.DecPrecision)
		if i == 0 || shareRatio.LT(minShareRatio) {
			minShareRatio = shareRatio
		}
		if i == 0 || shareRatio.GT(maxShareRatio) {
			maxShareRatio = shareRatio
		}
		coinShareRatios[i] = shareRatio
	}

	if minShareRatio.GTE(math.LegacyMaxSortableDec) {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}
	if minShareRatio.IsZero() {
		return osmomath.ZeroInt(), sdk.NewCoins(tokensIn...), nil
	}

	totalSharesProd := new(big.Int).Mul(minShareRatio.BigInt(), totalShares.BigInt())
	if totalSharesProd.BitLen() > legacyDecMaxBitLen {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}
	numSharesBig := new(big.Int).Quo(totalSharesProd, legacyDecPrecision)
	if numSharesBig.BitLen() > sdkIntMaxBitLen || new(big.Int).Add(totalShares.BigInt(), numSharesBig).BitLen() > sdkIntMaxBitLen {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}
	numShares = osmomath.NewIntFromBigInt(numSharesBig)
	if numShares.IsZero() {
		return osmomath.ZeroInt(), sdk.NewCoins(tokensIn...), nil
	}

	remCoins = sdk.Coins{}
	if !minShareRatio.Equal(maxShareRatio) {
		for i, coin := range tokensIn {
			if coinShareRatios[i].Equal(minShareRatio) {
				continue
			}
			poolBal := poolLiquidity.AmountOfNoDenomValidation(coin.Denom)
			usedProd := new(big.Int).Mul(minShareRatio.BigInt(), poolBal.BigInt())
			if usedProd.BitLen() > legacyDecMaxBitLen {
				return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
			}
			usedBig, usedRem := new(big.Int).QuoRem(usedProd, legacyDecPrecision, new(big.Int))
			if usedRem.Sign() > 0 {
				usedBig.Add(usedBig, bigOne)
			}
			if usedBig.BitLen() > sdkIntMaxBitLen || usedBig.Cmp(coin.Amount.BigInt()) > 0 {
				return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
			}
			usedAmount := osmomath.NewIntFromBigInt(usedBig)
			newAmt := coin.Amount.Sub(usedAmount)
			if !newAmt.IsZero() {
				remCoins = remCoins.Add(sdk.Coin{Denom: coin.Denom, Amount: newAmt})
			}
		}
	}
	return numShares, remCoins, nil
}

func makeLPFixture(n int, exactRatio bool) (perfMockPool, sdk.Coins) {
	liq := make(sdk.Coins, n)
	in := make(sdk.Coins, n)
	for i := 0; i < n; i++ {
		denom := fmt.Sprintf("udenom%04d", i)
		liq[i] = sdk.NewCoin(denom, osmomath.NewInt(1_000_000))
		amt := int64(100_000)
		if !exactRatio && i > 0 {
			amt += int64(i * 1000)
		}
		in[i] = sdk.NewCoin(denom, osmomath.NewInt(amt))
	}
	return perfMockPool{liquidity: liq, totalShares: osmomath.NewInt(1_000_000)}, in
}

func TestMaximalExactRatioJoin_DifferentialAndGasParity(t *testing.T) {
	for _, n := range []int{1, 2, 8, 50, 200} {
		for _, exact := range []bool{true, false} {
			pool, tokensIn := makeLPFixture(n, exact)
			ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

			gotShares, gotRem, gotErr := MaximalExactRatioJoin(pool, ctxOpt, tokensIn)
			wantShares, wantRem, wantErr := legacyMaximalExactRatioJoin(pool, ctxRef, tokensIn)

			require.Equal(t, wantErr, gotErr, "n=%d exact=%v", n, exact)
			require.Equal(t, wantShares, gotShares, "n=%d exact=%v", n, exact)
			require.Equal(t, wantRem == nil, gotRem == nil, "n=%d exact=%v nil mismatch", n, exact)
			require.Equal(t, wantRem, gotRem, "n=%d exact=%v", n, exact)
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "n=%d exact=%v GasConsumed mismatch", n, exact)
		}
	}
}

func BenchmarkMaximalExactRatioJoin_200(b *testing.B) {
	pool, tokensIn := makeLPFixture(200, false)
	ctx := sdk.Context{}

	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, rem, err := legacyMaximalExactRatioJoin(pool, ctx, tokensIn)
			if err != nil || len(rem) != 199 {
				b.Fatalf("unexpected: len=%d err=%v", len(rem), err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, rem, err := MaximalExactRatioJoin(pool, ctx, tokensIn)
			if err != nil || len(rem) != 199 {
				b.Fatalf("unexpected: len=%d err=%v", len(rem), err)
			}
		}
	})
}
