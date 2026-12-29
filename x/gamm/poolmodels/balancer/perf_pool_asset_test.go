package balancer

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func makeSortedPoolAssets(n int) []PoolAsset {
	assets := make([]PoolAsset, n)
	for i := 0; i < n; i++ {
		assets[i] = PoolAsset{
			Token:  sdk.NewCoin(fmt.Sprintf("udenom%04d", i), osmomath.NewInt(1000000+int64(i))),
			Weight: osmomath.NewInt(100),
		}
	}
	return assets
}

func BenchmarkPoolAssetsCoins_Sorted8(b *testing.B) {
	assets := makeSortedPoolAssets(8)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		coins := poolAssetsCoins(assets)
		if len(coins) != 8 {
			b.Fatal("unexpected len")
		}
	}
}

func BenchmarkPoolAssetsCoins_Sorted500(b *testing.B) {
	assets := makeSortedPoolAssets(500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		coins := poolAssetsCoins(assets)
		if len(coins) != 500 {
			b.Fatal("unexpected len")
		}
	}
}

func legacyPoolAssetsCoins(assets []PoolAsset) sdk.Coins {
	coins := sdk.Coins{}
	for _, asset := range assets {
		coins = coins.Add(asset.Token)
	}
	return coins
}

func TestPoolAssetsCoins_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(314159))
	overUint64 := new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(77))

	for trial := 0; trial < 600; trial++ {
		n := rng.Intn(25)
		assets := make([]PoolAsset, n)
		sortedMode := trial%2 == 0
		for i := 0; i < n; i++ {
			var denom string
			if sortedMode {
				denom = fmt.Sprintf("udenom%03d", i)
			} else {
				denom = fmt.Sprintf("udenom%03d", rng.Intn(12))
			}
			var amt osmomath.Int
			switch rng.Intn(15) {
			case 0:
				amt = osmomath.ZeroInt()
			case 1:
				amt = osmomath.NewInt(1)
			case 2:
				amt = osmomath.NewIntFromBigInt(overUint64)
			default:
				amt = osmomath.NewInt(rng.Int63n(10_000_000) + 1)
			}
			assets[i] = PoolAsset{
				Token:  sdk.Coin{Denom: denom, Amount: amt},
				Weight: osmomath.NewInt(100),
			}
		}

		exp := legacyPoolAssetsCoins(assets)
		got := poolAssetsCoins(assets)
		require.Equal(t, exp == nil, got == nil, "trial %d nil-vs-empty mismatch", trial)
		require.Equal(t, exp, got, "trial %d coins mismatch", trial)
	}

	// Explicit boundary checks: nil, empty, negative parity, nil amount panic parity.
	require.Equal(t, legacyPoolAssetsCoins(nil), poolAssetsCoins(nil))
	require.Equal(t, legacyPoolAssetsCoins([]PoolAsset{}), poolAssetsCoins([]PoolAsset{}))

	negAssets := []PoolAsset{{Token: sdk.Coin{Denom: "ubadge", Amount: osmomath.NewInt(-1)}}}
	require.Equal(t, legacyPoolAssetsCoins(negAssets), poolAssetsCoins(negAssets))

	nilAmtAssets := []PoolAsset{{Token: sdk.Coin{Denom: "ubadge", Amount: osmomath.Int{}}}}
	require.Panics(t, func() { _ = legacyPoolAssetsCoins(nilAmtAssets) })
	require.Panics(t, func() { _ = poolAssetsCoins(nilAmtAssets) })
}
