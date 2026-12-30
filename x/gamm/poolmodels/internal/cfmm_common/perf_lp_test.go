package cfmm_common

import (
	"errors"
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
	if len(tokensIn) == 0 {
		return osmomath.ZeroInt(), sdk.Coins{}, errors.New("unexpected error in MaximalExactRatioJoin")
	}

	poolLiquidity := p.GetTotalPoolLiquidity(ctx)
	totalShares := p.GetTotalShares()
	if totalShares.IsNil() || !totalShares.IsPositive() {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}

	coinShareRatios := make([]osmomath.Dec, len(tokensIn))
	var minShareRatio osmomath.Dec
	maxShareRatio := osmomath.ZeroDec()

	for i, coin := range tokensIn {
		poolBal := poolLiquidity.AmountOfNoDenomValidation(coin.Denom)
		if coin.Amount.IsNil() || !coin.Amount.IsPositive() || poolBal.IsNil() || !poolBal.IsPositive() {
			return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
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

	// Adversarial fallback cases: unsorted denoms, duplicate denoms, and zero-coin input.
	pool, _ := makeLPFixture(4, false)
	fallbackCases := []struct {
		name     string
		tokensIn sdk.Coins
	}{
		{
			name: "unsorted_denoms",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0003", osmomath.NewInt(130_000)),
				sdk.NewCoin("udenom0001", osmomath.NewInt(110_000)),
				sdk.NewCoin("udenom0002", osmomath.NewInt(120_000)),
				sdk.NewCoin("udenom0000", osmomath.NewInt(100_000)),
			},
		},
		{
			name: "duplicate_denoms",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0000", osmomath.NewInt(100_000)),
				sdk.NewCoin("udenom0001", osmomath.NewInt(150_000)),
				sdk.NewCoin("udenom0001", osmomath.NewInt(120_000)),
			},
		},
		{
			name: "zero_coin_triggers_min_ratio_zero",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0000", osmomath.ZeroInt()),
				sdk.NewCoin("udenom0001", osmomath.NewInt(100_000)),
			},
		},
	}
	for _, tc := range fallbackCases {
		t.Run(tc.name, func(t *testing.T) {
			ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

			gotShares, gotRem, gotErr := MaximalExactRatioJoin(pool, ctxOpt, tc.tokensIn)
			wantShares, wantRem, wantErr := legacyMaximalExactRatioJoin(pool, ctxRef, tc.tokensIn)

			if wantErr != nil {
				require.Error(t, gotErr)
				require.Equal(t, wantErr.Error(), gotErr.Error())
			} else {
				require.NoError(t, gotErr)
			}
			require.Equal(t, wantShares, gotShares)
			require.Equal(t, wantRem == nil, gotRem == nil)
			require.Equal(t, wantRem, gotRem)
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
		})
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
