package balancer

import (
	"fmt"
	"testing"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func legacyCalcJoinSingleAssetTokensIn(p *Pool, ctx sdk.Context, tokensIn sdk.Coins, totalShares osmomath.Int, poolAssetsByDenom map[string]PoolAsset, spreadFactor osmomath.Dec) (osmomath.Int, sdk.Coins, error) {
	totalNewShares := osmomath.ZeroInt()
	totalNewLiquidity := sdk.NewCoins()
	for _, coin := range tokensIn {
		newShares, err := p.calcSingleAssetJoin(ctx, coin, spreadFactor, poolAssetsByDenom[coin.Denom], totalShares.Add(totalNewShares))
		if err != nil {
			return osmomath.ZeroInt(), sdk.Coins{}, err
		}

		totalNewLiquidity = totalNewLiquidity.Add(coin)
		totalNewShares = totalNewShares.Add(newShares)
	}
	return totalNewShares, totalNewLiquidity, nil
}

func makeBalancerJoinFixture(n int) (*Pool, sdk.Coins, map[string]PoolAsset) {
	assets := make([]PoolAsset, n)
	tokensIn := make(sdk.Coins, n)
	byDenom := make(map[string]PoolAsset, n)
	for i := 0; i < n; i++ {
		denom := fmt.Sprintf("udenom%04d", i)
		asset := PoolAsset{
			Token:  sdk.NewCoin(denom, osmomath.NewInt(10_000_000)),
			Weight: osmomath.NewInt(100),
		}
		assets[i] = asset
		byDenom[denom] = asset
		tokensIn[i] = sdk.NewCoin(denom, osmomath.NewInt(100_000+int64(i*10)))
	}
	p := &Pool{
		Id:          1,
		PoolAssets:  assets,
		TotalWeight: osmomath.NewInt(int64(n) * 100),
		TotalShares: sdk.NewCoin("gamm/pool/1", osmomath.NewInt(1_000_000)),
	}
	return p, tokensIn, byDenom
}

func TestCalcJoinSingleAssetTokensIn_DifferentialAndGasParity(t *testing.T) {
	for _, n := range []int{0, 1, 2, 8, 50} {
		pool, tokensIn, byDenom := makeBalancerJoinFixture(n)
		spreadFactor := osmomath.MustNewDecFromStr("0.003")
		ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

		gotShares, gotLiq, gotErr := pool.calcJoinSingleAssetTokensIn(ctxOpt, tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)
		wantShares, wantLiq, wantErr := legacyCalcJoinSingleAssetTokensIn(pool, ctxRef, tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)

		require.Equal(t, wantErr, gotErr, "n=%d", n)
		require.Equal(t, wantShares, gotShares, "n=%d", n)
		require.Equal(t, wantLiq == nil, gotLiq == nil, "n=%d nil mismatch", n)
		require.Equal(t, wantLiq, gotLiq, "n=%d", n)
		require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "n=%d GasConsumed mismatch", n)
	}

	// Adversarial fallback cases: unsorted denoms, duplicate denoms, and zero-amount coins.
	pool, _, byDenom := makeBalancerJoinFixture(4)
	spreadFactor := osmomath.MustNewDecFromStr("0.003")
	fallbackCases := []struct {
		name     string
		tokensIn sdk.Coins
	}{
		{
			name: "unsorted_denoms",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0003", osmomath.NewInt(50_000)),
				sdk.NewCoin("udenom0001", osmomath.NewInt(25_000)),
				sdk.NewCoin("udenom0002", osmomath.NewInt(75_000)),
				sdk.NewCoin("udenom0000", osmomath.NewInt(10_000)),
			},
		},
		{
			name: "duplicate_denoms",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0001", osmomath.NewInt(20_000)),
				sdk.NewCoin("udenom0001", osmomath.NewInt(30_000)),
				sdk.NewCoin("udenom0000", osmomath.NewInt(15_000)),
			},
		},
		{
			name: "zero_amount_coins",
			tokensIn: sdk.Coins{
				sdk.NewCoin("udenom0000", osmomath.ZeroInt()),
				sdk.NewCoin("udenom0001", osmomath.NewInt(10_000)),
				sdk.NewCoin("udenom0002", osmomath.ZeroInt()),
			},
		},
	}
	for _, tc := range fallbackCases {
		t.Run(tc.name, func(t *testing.T) {
			ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

			gotShares, gotLiq, gotErr := pool.calcJoinSingleAssetTokensIn(ctxOpt, tc.tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)
			wantShares, wantLiq, wantErr := legacyCalcJoinSingleAssetTokensIn(pool, ctxRef, tc.tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)

			if wantErr != nil {
				require.Error(t, gotErr)
				require.Equal(t, wantErr.Error(), gotErr.Error())
			} else {
				require.NoError(t, gotErr)
			}
			require.Equal(t, wantShares, gotShares)
			require.Equal(t, wantLiq == nil, gotLiq == nil)
			require.Equal(t, wantLiq, gotLiq)
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
		})
	}
}

func BenchmarkCalcJoinSingleAssetTokensIn_50(b *testing.B) {
	pool, tokensIn, byDenom := makeBalancerJoinFixture(50)
	spreadFactor := osmomath.MustNewDecFromStr("0.003")
	ctx := sdk.Context{}

	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, liq, err := legacyCalcJoinSingleAssetTokensIn(pool, ctx, tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)
			if err != nil || len(liq) != 50 {
				b.Fatalf("unexpected: len=%d err=%v", len(liq), err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, liq, err := pool.calcJoinSingleAssetTokensIn(ctx, tokensIn, pool.TotalShares.Amount, byDenom, spreadFactor)
			if err != nil || len(liq) != 50 {
				b.Fatalf("unexpected: len=%d err=%v", len(liq), err)
			}
		}
	})
}
