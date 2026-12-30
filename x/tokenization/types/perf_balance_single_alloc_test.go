package types

import (
	"math"
	"sync"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestBalance2DAndRangeFastPaths_ParityAndIsolation(t *testing.T) {
	t.Run("NewUintFromU64_parity", func(t *testing.T) {
		for _, v := range []uint64{0, 1, 2, 127, 255, 256, 10000, math.MaxUint64 - 1, math.MaxUint64} {
			require.True(t, NewUintFromU64(v).Equal(sdkmath.NewUint(v)))
		}
	})

	t.Run("SearchUintRangesForUint64_parity", func(t *testing.T) {
		huge, err := sdkmath.ParseUint("99999999999999999999999999999")
		require.NoError(t, err)
		rangeSets := [][]*UintRange{
			nil,
			{},
			{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}, {Start: sdkmath.NewUint(20), End: sdkmath.NewUint(30)}},
			{{Start: sdkmath.NewUint(20), End: sdkmath.NewUint(30)}, {Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}, // unsorted
			{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(15)}, {Start: sdkmath.NewUint(10), End: sdkmath.NewUint(20)}}, // overlapping
			{{Start: sdkmath.NewUint(1), End: huge}},
		}
		queries := []uint64{0, 1, 5, 10, 15, 20, 30, 31, math.MaxUint64}
		for _, rs := range rangeSets {
			for _, q := range queries {
				wantFound, wantErr := SearchUintRangesForUint(sdkmath.NewUint(q), rs)
				gotFound, gotErr := SearchUintRangesForUint64(q, rs)
				if wantErr != nil {
					require.Error(t, gotErr)
				} else {
					require.NoError(t, gotErr)
					require.Equal(t, wantFound, gotFound)
				}
			}
		}
	})

	t.Run("DeepCopyNonZeroBalances_parity_and_isolation", func(t *testing.T) {
		orig := []*Balance{
			{Amount: sdkmath.NewUint(0), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}},
			{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(4)}}, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}},
		}
		want := FilterZeroBalances(DeepCopyBalances(orig))
		got := DeepCopyNonZeroBalances(orig)
		require.Equal(t, want, got)

		// Mutating returned slice/ranges must not mutate orig.
		got[0].TokenIds[0].End = sdkmath.NewUint(999)
		require.True(t, orig[1].TokenIds[0].End.Equal(sdkmath.NewUint(4)))
	})

	t.Run("balance2DScratchPool_concurrent_race_and_gas_parity", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(id uint64) {
				defer wg.Done()
				for iter := 0; iter < 100; iter++ {
					gmFast := storetypes.NewInfiniteGasMeter()
					gmSlow := storetypes.NewInfiniteGasMeter()
					ctxFast := sdk.Context{}.WithGasMeter(gmFast)
					ctxSlow := sdk.Context{}.WithGasMeter(gmSlow)

					bal := []*Balance{{
						Amount:         NewUintFromU64(10 + id),
						TokenIds:       []*UintRange{{Start: NewUintFromU64(1), End: NewUintFromU64(100)}},
						OwnershipTimes: []*UintRange{{Start: NewUintFromU64(1), End: NewUintFromU64(math.MaxUint64)}},
					}}
					qIds := []*UintRange{{Start: NewUintFromU64(10 + id), End: NewUintFromU64(50 + id)}}
					qTimes := []*UintRange{{Start: NewUintFromU64(1), End: NewUintFromU64(math.MaxUint64)}}

					gotFast, errFast := GetBalancesForIds(ctxFast, qIds, qTimes, bal)
					gotSlow, errSlow := getBalancesForIdsSlow(ctxSlow, qIds, qTimes, bal)
					require.NoError(t, errFast)
					require.NoError(t, errSlow)
					require.Equal(t, gmSlow.GasConsumed(), gmFast.GasConsumed())
					require.Equal(t, len(gotSlow), len(gotFast))

					delFast, errDF := DeleteBalances(ctxFast, qIds, qTimes, bal)
					delSlow, errDS := deleteBalancesSlow(ctxSlow, qIds, qTimes, bal)
					require.NoError(t, errDF)
					require.NoError(t, errDS)
					require.Equal(t, gmSlow.GasConsumed(), gmFast.GasConsumed())
					require.Equal(t, len(delSlow), len(delFast))
				}
			}(uint64(g))
		}
		wg.Wait()
	})
}

func BenchmarkSingleBalance2DHotPath(b *testing.B) {
	bal := []*Balance{{
		Amount:         sdkmath.NewUint(100),
		TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
	}}
	qIds := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}
	qTimes := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

	b.Run("GetBalancesForIds_1x1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := GetBalancesForIds(ctx, qIds, qTimes, bal)
			if err != nil || len(out) != 1 {
				b.Fatal(err)
			}
		}
	})

	b.Run("DeleteBalances_1x1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := DeleteBalances(ctx, qIds, qTimes, bal)
			if err != nil || len(out) != 0 {
				b.Fatal(err)
			}
		}
	})

	b.Run("DeepCopyBalances_1x1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out := DeepCopyBalances(bal)
			if len(out) != 1 {
				b.Fatal("unexpected")
			}
		}
	})

	b.Run("SearchUintRangesForUint64_1", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ok, err := SearchUintRangesForUint64(1700000000000, qTimes)
			if err != nil || !ok {
				b.Fatal(err)
			}
		}
	})
}
