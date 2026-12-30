package keeper

import (
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

// GetTotalLiquidity returns the total liquidity across all GAMM pools as a
// canonical sorted sdk.Coins slice.
// Adapted from upstream Osmosis (Apache-2.0): accumulate positive denom
// balances into a pre-allocated slice and sort once instead of calling
// coins.Add inside the iterator loop (O(N log N) vs O(N^2)).
func (k Keeper) GetTotalLiquidity(ctx sdk.Context) (sdk.Coins, error) {
	coins := make(sdk.Coins, 0, 16)
	k.IterateDenomLiquidity(ctx, func(coin sdk.Coin) bool {
		if coin.IsPositive() {
			coins = append(coins, coin)
		}
		return false
	})
	coins.Sort()
	return coins, nil
}

func (k Keeper) setTotalLiquidity(ctx sdk.Context, coins sdk.Coins) {
	for _, coin := range coins {
		k.setDenomLiquidity(ctx, coin.Denom, coin.Amount)
	}
}

func (k Keeper) setDenomLiquidity(ctx sdk.Context, denom string, amount osmomath.Int) {
	store := ctx.KVStore(k.storeKey)
	bz, err := amount.Marshal()
	if err != nil {
		panic(err)
	}
	store.Set(types.GetDenomPrefix(denom), bz)
}

func (k Keeper) GetDenomLiquidity(ctx sdk.Context, denom string) osmomath.Int {
	store := ctx.KVStore(k.storeKey)
	bz := store.Get(types.GetDenomPrefix(denom))
	if bz == nil {
		return osmomath.NewInt(0)
	}

	var amount osmomath.Int
	if err := amount.Unmarshal(bz); err != nil {
		panic(err)
	}
	return amount
}

func (k Keeper) IterateDenomLiquidity(ctx sdk.Context, cb func(sdk.Coin) bool) {
	store := ctx.KVStore(k.storeKey)
	prefixStore := prefix.NewStore(store, types.KeyTotalLiquidity)

	iterator := prefixStore.Iterator(nil, nil)
	defer iterator.Close()

	for ; iterator.Valid(); iterator.Next() {
		var amount osmomath.Int
		if err := amount.Unmarshal(iterator.Value()); err != nil {
			panic(err)
		}

		if cb(sdk.NewCoin(string(iterator.Key()), amount)) {
			break
		}
	}
}

func (k Keeper) RecordTotalLiquidityIncrease(ctx sdk.Context, coins sdk.Coins) {
	store := ctx.KVStore(k.storeKey)
	for _, coin := range coins {
		key := types.GetDenomPrefix(coin.Denom)
		amount := osmomath.NewInt(0)
		if bz := store.Get(key); bz != nil {
			if err := amount.Unmarshal(bz); err != nil {
				panic(err)
			}
		}
		amount = amount.Add(coin.Amount)
		bz, err := amount.Marshal()
		if err != nil {
			panic(err)
		}
		store.Set(key, bz)
	}
}

func (k Keeper) RecordTotalLiquidityDecrease(ctx sdk.Context, coins sdk.Coins) {
	store := ctx.KVStore(k.storeKey)
	for _, coin := range coins {
		key := types.GetDenomPrefix(coin.Denom)
		amount := osmomath.NewInt(0)
		if bz := store.Get(key); bz != nil {
			if err := amount.Unmarshal(bz); err != nil {
				panic(err)
			}
		}
		amount = amount.Sub(coin.Amount)
		bz, err := amount.Marshal()
		if err != nil {
			panic(err)
		}
		store.Set(key, bz)
	}
}
