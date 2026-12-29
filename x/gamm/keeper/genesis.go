package keeper

import (
	"sort"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

// sumGenesisLiquidity builds the canonical sorted sdk.Coins slice from accumulated
// positive denom totals in O(D log D) instead of calling sdk.Coins.Add inside the
// nested pool-asset loop (O(D^2)).
func sumGenesisLiquidity(totals map[string]osmomath.Int) sdk.Coins {
	if len(totals) == 0 {
		return sdk.Coins{}
	}
	denoms := make([]string, 0, len(totals))
	for denom := range totals {
		denoms = append(denoms, denom)
	}
	sort.Strings(denoms)

	liquidity := make(sdk.Coins, 0, len(denoms))
	for _, denom := range denoms {
		liquidity = append(liquidity, sdk.Coin{Denom: denom, Amount: totals[denom]})
	}
	return liquidity
}

// InitGenesis initializes the x/gamm module's state from a provided genesis
// state, which includes the current live pools, global pool parameters (e.g. pool creation fee), next pool id etc.
func (k Keeper) InitGenesis(ctx sdk.Context, genState types.GenesisState, unpacker codectypes.AnyUnpacker) {
	k.setParams(ctx, genState.Params)
	k.setNextPoolId(ctx, genState.NextPoolNumber)

	// Sums up the liquidity in all genesis state pools to find the total liquidity across all pools.
	// Also adds each genesis state pool to the x/gamm module's state
	liquidityTotals := make(map[string]osmomath.Int, len(genState.Pools)*2)
	var fallbackLiquidity sdk.Coins
	useFallback := false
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
		// The tokenization pool-address cache is not part of any genesis export; rebuild it here.
		k.tokenizationKeeper.SetPoolAddressInCache(ctx, pool.GetAddress().String(), pool.GetId())

		poolAssets := pool.GetTotalPoolLiquidity(ctx)
		for _, asset := range poolAssets {
			if useFallback {
				fallbackLiquidity = fallbackLiquidity.Add(asset)
				continue
			}
			if asset.Amount.IsNil() || asset.Amount.IsNegative() {
				fallbackLiquidity = sumGenesisLiquidity(liquidityTotals).Add(asset)
				liquidityTotals = nil
				useFallback = true
				continue
			}
			if asset.Amount.IsZero() {
				continue
			}
			if prev, exists := liquidityTotals[asset.Denom]; exists {
				liquidityTotals[asset.Denom] = prev.Add(asset.Amount)
			} else {
				liquidityTotals[asset.Denom] = asset.Amount
			}
		}
	}

	if useFallback {
		k.setTotalLiquidity(ctx, fallbackLiquidity)
		return
	}
	k.setTotalLiquidity(ctx, sumGenesisLiquidity(liquidityTotals))

}

// ExportGenesis returns the capability module's exported genesis.
func (k Keeper) ExportGenesis(ctx sdk.Context) *types.GenesisState {

	pools, err := k.GetPoolsAndPoke(ctx)
	if err != nil {
		panic(err)
	}
	poolAnys := []*codectypes.Any{}
	for _, poolI := range pools {
		any, err := codectypes.NewAnyWithValue(poolI)
		if err != nil {
			panic(err)
		}
		poolAnys = append(poolAnys, any)
	}
	return &types.GenesisState{
		NextPoolNumber: k.GetNextPoolId(ctx),
		Pools:          poolAnys,
		Params:         k.GetParams(ctx),
	}
}
