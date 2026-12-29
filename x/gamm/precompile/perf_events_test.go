package gamm

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	"github.com/stretchr/testify/require"
)

func BenchmarkFormatRoutes_1000(b *testing.B) {
	routes := make([]poolmanagertypes.SwapAmountInRoute, 1000)
	for i := 0; i < 1000; i++ {
		routes[i] = poolmanagertypes.SwapAmountInRoute{
			PoolId:        uint64(i + 1),
			TokenOutDenom: fmt.Sprintf("udenom%04d", i),
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := formatRoutes(routes)
		if len(s) == 0 {
			b.Fatal("empty")
		}
	}
}

func legacyFormatRoutes(routes []poolmanagertypes.SwapAmountInRoute) string {
	if len(routes) == 0 {
		return "[]"
	}
	result := "["
	for i, route := range routes {
		if i > 0 {
			result += ","
		}
		result += fmt.Sprintf("%d:%s", route.PoolId, route.TokenOutDenom)
	}
	result += "]"
	return result
}

func TestFormatRoutes_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(271828))
	denoms := []string{"", "ubadge", "ibc/27394FB092D2ECCD56123C74F36E4C1F926001CEADA9CA97EA622B25F41E5EB2", "badges:1:wrap", "badgeslp:42:pool"}
	poolIDs := []uint64{0, 1, 9, 10, 42, 999999, math.MaxUint64 - 1, math.MaxUint64}

	require.Equal(t, legacyFormatRoutes(nil), formatRoutes(nil))
	require.Equal(t, legacyFormatRoutes([]poolmanagertypes.SwapAmountInRoute{}), formatRoutes([]poolmanagertypes.SwapAmountInRoute{}))

	for trial := 0; trial < 600; trial++ {
		n := rng.Intn(40)
		routes := make([]poolmanagertypes.SwapAmountInRoute, n)
		for i := 0; i < n; i++ {
			var pid uint64
			if rng.Intn(3) == 0 {
				pid = poolIDs[rng.Intn(len(poolIDs))]
			} else {
				pid = rng.Uint64()
			}
			routes[i] = poolmanagertypes.SwapAmountInRoute{
				PoolId:        pid,
				TokenOutDenom: denoms[rng.Intn(len(denoms))],
			}
		}
		require.Equal(t, legacyFormatRoutes(routes), formatRoutes(routes), "trial %d mismatch", trial)
	}
}
