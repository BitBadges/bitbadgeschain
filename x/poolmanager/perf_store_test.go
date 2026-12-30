package poolmanager

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"cosmossdk.io/log/v2"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

func setupPerfPoolManagerKeeper(t testing.TB) (Keeper, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	db := dbm.NewMemDB()
	stateStore := store.NewCommitMultiStore(db, log.NewNopLogger())
	stateStore.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, stateStore.LoadLatestVersion())

	k := Keeper{storeKey: storeKey}
	ctx := sdk.NewContext(stateStore, cmtproto.Header{Height: 1}, false, log.NewNopLogger())
	return k, ctx
}

func legacyGetAllTakerFeeShareAccumulators(k Keeper, ctx sdk.Context) ([]types.TakerFeeSkimAccumulator, error) {
	store := ctx.KVStore(k.storeKey)
	iter := storetypes.KVStorePrefixIterator(store, types.TakerFeeSkimAccrualPrefix)
	defer iter.Close()

	takerFeeAgreementDenomToCoins := make(map[string]sdk.Coins)
	var denoms []string

	for ; iter.Valid(); iter.Next() {
		accruedValue := sdk.IntProto{}
		if err := proto.Unmarshal(iter.Value(), &accruedValue); err != nil {
			return nil, err
		}
		keyParts := strings.Split(string(iter.Key()), types.KeySeparator)
		tierDenom := keyParts[1]
		takerFeeDenom := keyParts[2]
		accruedValueInt := accruedValue.Int
		currentCoins := takerFeeAgreementDenomToCoins[tierDenom]

		if _, exists := takerFeeAgreementDenomToCoins[tierDenom]; !exists {
			denoms = append(denoms, tierDenom)
		}

		takerFeeAgreementDenomToCoins[tierDenom] = currentCoins.Add(sdk.NewCoin(takerFeeDenom, accruedValueInt))
	}

	takerFeeSkimAccumulators := []types.TakerFeeSkimAccumulator{}
	for _, denom := range denoms {
		takerFeeSkimAccumulators = append(takerFeeSkimAccumulators, types.TakerFeeSkimAccumulator{
			Denom:            denom,
			SkimmedTakerFees: takerFeeAgreementDenomToCoins[denom],
		})
	}

	return takerFeeSkimAccumulators, nil
}

func TestGetAllTakerFeeShareAccumulators_DifferentialAndGasParity(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))

	for _, numDenoms := range []int{0, 1, 2, 10, 100, 300} {
		k, baseCtx := setupPerfPoolManagerKeeper(t)
		tiers := []string{"tierA", "tierB"}
		for _, tier := range tiers {
			for i := 0; i < numDenoms; i++ {
				denom := fmt.Sprintf("udenom%04d", i)
				var amt osmomath.Int
				if i%17 == 0 {
					amt = osmomath.ZeroInt()
				} else {
					amt = osmomath.NewInt(rng.Int63n(1_000_000) + 1)
				}
				require.NoError(t, k.SetTakerFeeShareDenomsToAccruedValue(baseCtx, tier, denom, amt))
			}
		}

		ctxOpt := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxRef := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())

		got, gotErr := k.GetAllTakerFeeShareAccumulators(ctxOpt)
		want, wantErr := legacyGetAllTakerFeeShareAccumulators(k, ctxRef)

		require.NoError(t, wantErr)
		require.NoError(t, gotErr)
		require.Equal(t, want, got, "numDenoms=%d mismatch", numDenoms)
		require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "numDenoms=%d GasConsumed mismatch", numDenoms)
	}

	// Single zero-only tier parity
	kZero, baseCtxZero := setupPerfPoolManagerKeeper(t)
	require.NoError(t, kZero.SetTakerFeeShareDenomsToAccruedValue(baseCtxZero, "tierZero", "uatom", osmomath.ZeroInt()))
	ctxOpt := baseCtxZero.WithGasMeter(storetypes.NewInfiniteGasMeter())
	ctxRef := baseCtxZero.WithGasMeter(storetypes.NewInfiniteGasMeter())
	got, gotErr := kZero.GetAllTakerFeeShareAccumulators(ctxOpt)
	want, wantErr := legacyGetAllTakerFeeShareAccumulators(kZero, ctxRef)
	require.NoError(t, wantErr)
	require.NoError(t, gotErr)
	require.Equal(t, want, got)
	require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
}

func BenchmarkGetAllTakerFeeShareAccumulators_500(b *testing.B) {
	k, baseCtx := setupPerfPoolManagerKeeper(b)
	for i := 0; i < 500; i++ {
		denom := fmt.Sprintf("udenom%04d", i)
		require.NoError(b, k.SetTakerFeeShareDenomsToAccruedValue(baseCtx, "tierA", denom, osmomath.NewInt(int64(i+1)*100)))
	}

	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := legacyGetAllTakerFeeShareAccumulators(k, ctx)
			if err != nil || len(res) != 1 || len(res[0].SkimmedTakerFees) != 500 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := k.GetAllTakerFeeShareAccumulators(ctx)
			if err != nil || len(res) != 1 || len(res[0].SkimmedTakerFees) != 500 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
}
