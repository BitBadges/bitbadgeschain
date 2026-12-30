package keeper

import (
	sdkmath "cosmossdk.io/math"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// isExcludedFromHolderCount checks if address should be excluded from holder counting.
func (k Keeper) isExcludedFromHolderCount(ctx sdk.Context, collection *types.TokenCollection, address string) bool {
	if types.IsMintOrTotalAddress(address) {
		return true
	}
	if k.IsBackingPathAddress(ctx, collection, address) {
		return true
	}
	if k.IsWrappingPathAddress(ctx, collection, address) {
		return true
	}
	return false
}

// hasNonZeroBalance checks if UserBalanceStore has any non-zero balance.
func hasNonZeroBalance(balance *types.UserBalanceStore) bool {
	if balance == nil || len(balance.Balances) == 0 {
		return false
	}
	for _, bal := range balance.Balances {
		if bal.Amount.GT(zeroUint) {
			return true
		}
	}
	return false
}

// UpdateHolderCount updates holder count when balance changes.
func (k Keeper) UpdateHolderCount(
	ctx sdk.Context,
	collection *types.TokenCollection,
	address string,
	oldBalance *types.UserBalanceStore,
	newBalance *types.UserBalanceStore,
) error {
	return k.updateHolderCountWithKnownOld(ctx, collection, address, hasNonZeroBalance(oldBalance), newBalance)
}

// updateHolderCountWithKnownOld updates holder count using a precomputed old non-zero balance
// state so callers that already loaded the previous balance avoid re-reading KVStore.
func (k Keeper) updateHolderCountWithKnownOld(
	ctx sdk.Context,
	collection *types.TokenCollection,
	address string,
	hadBalance bool,
	newBalance *types.UserBalanceStore,
) error {
	if k.isExcludedFromHolderCount(ctx, collection, address) {
		return nil
	}

	hasBalance := hasNonZeroBalance(newBalance)

	if hadBalance == hasBalance {
		return nil
	}

	stats, _ := k.GetCollectionStatsFromStore(ctx, collection.CollectionId)

	if !hadBalance && hasBalance {
		stats.HolderCount = stats.HolderCount.Add(oneUint)
	} else if hadBalance && !hasBalance {
		if stats.HolderCount.GT(zeroUint) {
			stats.HolderCount = stats.HolderCount.Sub(oneUint)
		}
	}

	return k.SetCollectionStatsInStore(ctx, collection.CollectionId, stats)
}

// UpdateCirculatingSupplyOnBacking adds/subtracts from circulating supply using Balance[]
func (k Keeper) UpdateCirculatingSupplyOnBacking(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	balances []*types.Balance,
	isBacking bool,
) error {
	stats, _ := k.GetCollectionStatsFromStore(ctx, collectionId)

	var err error
	if isBacking {
		// Backing removes from circulation. Use non-clamping Subtract so any drift
		// between stats.Balances and the real balance store surfaces as a loud
		// error instead of silently sticking at zero.
		stats.Balances, err = types.SubtractBalances(ctx, balances, stats.Balances)
		if err != nil {
			return err
		}
	} else {
		// Unbacking adds to circulation
		stats.Balances, err = types.AddBalances(ctx, balances, stats.Balances)
		if err != nil {
			return err
		}
	}

	return k.SetCollectionStatsInStore(ctx, collectionId, stats)
}

// IncrementCirculatingSupplyOnMint adds minted balances to circulating supply
func (k Keeper) IncrementCirculatingSupplyOnMint(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	mintedBalances []*types.Balance,
) error {
	return k.applyMintCollectionStats(ctx, collectionId, mintedBalances, 0)
}

// applyHolderCountDelta applies a coalesced non-zero holder count delta in a
// single CollectionStats KVStore read+write.
func (k Keeper) applyHolderCountDelta(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	holderDelta int64,
) error {
	if holderDelta == 0 {
		return nil
	}
	return k.applyMintCollectionStats(ctx, collectionId, nil, holderDelta)
}

// applyMintCollectionStats updates circulating supply and holder count delta in a
// single CollectionStats KVStore read+write for mint transfers.
func (k Keeper) applyMintCollectionStats(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	mintedBalances []*types.Balance,
	holderDelta int64,
) error {
	if len(mintedBalances) == 0 && holderDelta == 0 {
		return nil
	}

	stats, _ := k.GetCollectionStatsFromStore(ctx, collectionId)

	if holderDelta > 0 {
		stats.HolderCount = stats.HolderCount.AddUint64(uint64(holderDelta))
	} else if holderDelta < 0 {
		dec := uint64(-holderDelta)
		if stats.HolderCount.GT(types.NewUintFromU64(dec)) {
			stats.HolderCount = stats.HolderCount.SubUint64(dec)
		} else {
			stats.HolderCount = zeroUint
		}
	}

	if len(mintedBalances) > 0 {
		var err error
		stats.Balances, err = types.AddBalances(ctx, mintedBalances, stats.Balances)
		if err != nil {
			return err
		}
	}

	return k.SetCollectionStatsInStore(ctx, collectionId, stats)
}
