package keeper

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	tmproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

func setupMemGammKeeperForBench(tb testing.TB) (Keeper, sdk.Context, codec.Codec) {
	tb.Helper()
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() != "bb" {
		cfg.SetBech32PrefixForAccount("bb", "bbpub")
	}

	gammKey := storetypes.NewKVStoreKey(types.StoreKey)
	tokKey := storetypes.NewKVStoreKey("tokenization")

	db := dbm.NewMemDB()
	cms := store.NewCommitMultiStore(db, log.NewNopLogger())
	cms.MountStoreWithDB(gammKey, storetypes.StoreTypeIAVL, db)
	cms.MountStoreWithDB(tokKey, storetypes.StoreTypeIAVL, db)
	if err := cms.LoadLatestVersion(); err != nil {
		tb.Fatal(err)
	}

	ir := codectypes.NewInterfaceRegistry()
	types.RegisterInterfaces(ir)
	balancer.RegisterInterfaces(ir)
	cdc := codec.NewProtoCodec(ir)

	var authBz [20]byte
	authBz[19] = 1
	authAddr, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), authBz[:])
	if err != nil {
		tb.Fatal(err)
	}

	tokKeeper := tokenizationkeeper.NewKeeper(
		cdc,
		runtime.NewKVStoreService(tokKey),
		log.NewNopLogger(),
		authAddr,
		nil, nil, nil, nil, nil,
	)

	k := Keeper{
		storeKey:           gammKey,
		cdc:                cdc,
		tokenizationKeeper: &tokKeeper,
	}

	ctx := sdk.NewContext(cms, tmproto.Header{Time: time.Unix(1700000000, 0).UTC()}, false, log.NewNopLogger())
	return k, ctx, cdc
}

func makeGenesisStateFixture(tb testing.TB, numPools int) types.GenesisState {
	tb.Helper()
	anys := make([]*codectypes.Any, 0, numPools)
	now := time.Unix(1700000000, 0).UTC()
	for i := 0; i < numPools; i++ {
		poolId := uint64(i + 1)
		pool, err := balancer.NewBalancerPool(
			poolId,
			balancer.PoolParams{
				SwapFee: osmomath.NewDecWithPrec(1, 3),
				ExitFee: osmomath.ZeroDec(),
			},
			[]balancer.PoolAsset{
				{
					Token:  sdk.NewCoin(fmt.Sprintf("udenomA%04d", i), osmomath.NewInt(1_000_000)),
					Weight: osmomath.NewInt(100),
				},
				{
					Token:  sdk.NewCoin(fmt.Sprintf("udenomB%04d", i), osmomath.NewInt(2_000_000)),
					Weight: osmomath.NewInt(100),
				},
			},
			now,
		)
		if err != nil {
			tb.Fatal(err)
		}
		anyVal, err := codectypes.NewAnyWithValue(&pool)
		if err != nil {
			tb.Fatal(err)
		}
		anys = append(anys, anyVal)
	}
	return types.GenesisState{
		Pools:          anys,
		NextPoolNumber: uint64(numPools + 1),
		Params:         types.DefaultParams(),
	}
}

func BenchmarkInitGenesis_500Pools(b *testing.B) {
	genState := makeGenesisStateFixture(b, 500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		k, ctx, cdc := setupMemGammKeeperForBench(b)
		b.StartTimer()
		k.InitGenesis(ctx, genState, cdc)
	}
}

func legacyInitGenesis(k Keeper, ctx sdk.Context, genState types.GenesisState, unpacker codectypes.AnyUnpacker) {
	k.setParams(ctx, genState.Params)
	k.setNextPoolId(ctx, genState.NextPoolNumber)

	liquidity := sdk.Coins{}
	for _, any := range genState.Pools {
		var pool types.CFMMPoolI
		err := unpacker.UnpackAny(any, &pool)
		if err != nil {
			panic(err)
		}
		err = k.setPool(ctx, pool)
		if err != nil {
			panic(err)
		}
		k.tokenizationKeeper.SetPoolAddressInCache(ctx, pool.GetAddress().String(), pool.GetId())

		poolAssets := pool.GetTotalPoolLiquidity(ctx)
		for _, asset := range poolAssets {
			liquidity = liquidity.Add(asset)
		}
	}

	k.setTotalLiquidity(ctx, liquidity)
}

func TestSumGenesisLiquidity_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261230))
	denomPool := make([]string, 25)
	for i := range denomPool {
		denomPool[i] = fmt.Sprintf("uasset%02d", i)
	}
	bigVal := new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(12345))

	for trial := 0; trial < 500; trial++ {
		numPools := rng.Intn(20)
		allAssets := make([]sdk.Coins, numPools)
		for p := 0; p < numPools; p++ {
			numCoins := rng.Intn(5)
			coins := make(sdk.Coins, numCoins)
			for c := 0; c < numCoins; c++ {
				var amt osmomath.Int
				switch rng.Intn(12) {
				case 0:
					amt = osmomath.ZeroInt()
				case 1:
					amt = osmomath.NewInt(1)
				case 2:
					amt = osmomath.NewIntFromBigInt(bigVal)
				default:
					amt = osmomath.NewInt(rng.Int63n(1_000_000) + 1)
				}
				coins[c] = sdk.Coin{
					Denom:  denomPool[rng.Intn(len(denomPool))],
					Amount: amt,
				}
			}
			allAssets[p] = coins
		}

		// Legacy accumulation
		legacyLiq := sdk.Coins{}
		for _, poolAssets := range allAssets {
			for _, asset := range poolAssets {
				legacyLiq = legacyLiq.Add(asset)
			}
		}

		// Optimized map + sort accumulation
		totals := make(map[string]osmomath.Int)
		for _, poolAssets := range allAssets {
			for _, asset := range poolAssets {
				if asset.Amount.IsNegative() {
					panic(fmt.Sprintf("coin %s amount is not positive", asset))
				}
				if asset.Amount.IsZero() {
					continue
				}
				if prev, exists := totals[asset.Denom]; exists {
					totals[asset.Denom] = prev.Add(asset.Amount)
				} else {
					totals[asset.Denom] = asset.Amount
				}
			}
		}
		optLiq := sumGenesisLiquidity(totals)

		require.Equal(t, legacyLiq == nil, optLiq == nil, "trial %d nil-vs-empty mismatch", trial)
		require.Equal(t, legacyLiq, optLiq, "trial %d liquidity mismatch", trial)
	}
}

func TestInitGenesis_ExactStateAndGasParity(t *testing.T) {
	for _, numPools := range []int{0, 1, 25} {
		t.Run(fmt.Sprintf("pools=%d", numPools), func(t *testing.T) {
			genState := makeGenesisStateFixture(t, numPools)

			kLegacy, ctxLegacy, cdcLegacy := setupMemGammKeeperForBench(t)
			kOpt, ctxOpt, cdcOpt := setupMemGammKeeperForBench(t)

			ctxLegacy = ctxLegacy.WithGasMeter(storetypes.NewGasMeter(100_000_000))
			ctxOpt = ctxOpt.WithGasMeter(storetypes.NewGasMeter(100_000_000))

			legacyInitGenesis(kLegacy, ctxLegacy, genState, cdcLegacy)
			kOpt.InitGenesis(ctxOpt, genState, cdcOpt)

			require.Equal(t, ctxLegacy.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "exact GasConsumed mismatch")

			liqLegacy, err := kLegacy.GetTotalLiquidity(ctxLegacy)
			require.NoError(t, err)
			liqOpt, err := kOpt.GetTotalLiquidity(ctxOpt)
			require.NoError(t, err)
			require.Equal(t, liqLegacy, liqOpt, "total liquidity mismatch")
		})
	}
}
