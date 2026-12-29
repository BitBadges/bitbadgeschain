package keeper

import (
	"crypto/sha256"
	"math/big"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/gogo/protobuf/proto"
)

// SetCoinPullAllowanceInStore persists a CoinPullAllowance in KVStore.
func (k Keeper) SetCoinPullAllowanceInStore(ctx sdk.Context, allowance *types.CoinPullAllowance) error {
	if allowance == nil {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "coinPullAllowance is nil")
	}
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	key := coinPullAllowanceStoreKey(allowance.Subscriber, allowance.CollectionId, allowance.AllowanceId)
	bz, err := k.cdc.Marshal(allowance)
	if err != nil {
		return err
	}
	storeAdapter.Set(key, bz)
	return nil
}

// GetCoinPullAllowanceFromStore fetches a CoinPullAllowance by (subscriber, collectionId, allowanceId).
func (k Keeper) GetCoinPullAllowanceFromStore(
	ctx sdk.Context,
	subscriber string,
	collectionId sdkmath.Uint,
	allowanceId string,
) (*types.CoinPullAllowance, bool) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	key := coinPullAllowanceStoreKey(subscriber, collectionId, allowanceId)
	bz := storeAdapter.Get(key)
	if bz == nil {
		return nil, false
	}
	var allowance types.CoinPullAllowance
	k.cdc.MustUnmarshal(bz, &allowance)
	return &allowance, true
}

// GetAllCoinPullAllowancesFromStore returns every CoinPullAllowance in KVStore in deterministic key order.
func (k Keeper) GetAllCoinPullAllowancesFromStore(ctx sdk.Context) []*types.CoinPullAllowance {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	prefixed := prefix.NewStore(storeAdapter, CoinPullAllowanceKey)
	iter := prefixed.Iterator(nil, nil)
	defer iter.Close()

	var result []*types.CoinPullAllowance
	for ; iter.Valid(); iter.Next() {
		var allowance types.CoinPullAllowance
		k.cdc.MustUnmarshal(iter.Value(), &allowance)
		result = append(result, &allowance)
	}
	return result
}

// ComputePullAllowanceTerms validates that `approval` is a well-formed subscription faucet
// approval and computes the canonical PullAllowanceTerms + SHA-256 termsHash over deterministic
// protobuf bytes. Any change to approval version, payout recipients, denom, unit price, or
// billing period length produces a different termsHash and triggers ErrTermsMutated.
func (k Keeper) ComputePullAllowanceTerms(
	collection *types.TokenCollection,
	approval *types.CollectionApproval,
) (*types.PullAllowanceTerms, []byte, *types.IncrementedBalances, error) {
	if collection == nil || approval == nil {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "collection and approval are required")
	}
	if approval.FromListId != types.MintAddress {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must mint from Mint")
	}
	crit := approval.ApprovalCriteria
	if crit == nil || !crit.OverridesFromOutgoingApprovals || crit.OverridesToIncomingApprovals {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must set overridesFromOutgoingApprovals == true and overridesToIncomingApprovals == false")
	}
	if crit.PredeterminedBalances == nil || crit.PredeterminedBalances.IncrementedBalances == nil {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must define predeterminedBalances.incrementedBalances")
	}
	inc := crit.PredeterminedBalances.IncrementedBalances
	if len(inc.StartBalances) != 1 || inc.StartBalances[0] == nil || !inc.StartBalances[0].Amount.Equal(sdkmath.OneUint()) {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must have 1 startBalance with amount == 1")
	}
	if inc.DurationFromTimestamp.IsNil() || inc.DurationFromTimestamp.IsZero() || !inc.AllowOverrideTimestamp {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must configure durationFromTimestamp > 0 with allowOverrideTimestamp == true")
	}
	if len(crit.CoinTransfers) == 0 {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must specify positive coinTransfers")
	}

	denom := ""
	totalPrice := new(big.Int)
	payouts := make([]*types.CoinTransfer, 0, len(crit.CoinTransfers))
	for _, ct := range crit.CoinTransfers {
		if ct == nil || ct.OverrideFromWithApproverAddress || ct.OverrideToWithInitiator || len(ct.Coins) == 0 {
			return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval has invalid coinTransfer flags")
		}
		coinsCopy := make([]*sdk.Coin, 0, len(ct.Coins))
		for _, c := range ct.Coins {
			if c == nil || c.Amount.IsNil() || !c.Amount.IsPositive() || c.Denom == "" {
				return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval coin must be positive with valid denom")
			}
			if denom == "" {
				denom = c.Denom
			} else if denom != c.Denom {
				return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "pull allowance target approval must use a single denom")
			}
			totalPrice.Add(totalPrice, c.Amount.BigInt())
			cc := sdk.NewCoin(c.Denom, c.Amount)
			coinsCopy = append(coinsCopy, &cc)
		}
		payouts = append(payouts, &types.CoinTransfer{
			To:            ct.To,
			Coins:         coinsCopy,
			ProrationMode: ct.ProrationMode,
			MinCoinAmount: ct.MinCoinAmount,
		})
	}
	if totalPrice.Sign() <= 0 || totalPrice.BitLen() > sdkmath.MaxBitLen {
		return nil, nil, nil, sdkerrors.Wrap(types.ErrInvalidRequest, "invalid pull allowance total price per unit")
	}

	terms := &types.PullAllowanceTerms{
		CollectionId:      collection.CollectionId,
		ApprovalId:        approval.ApprovalId,
		ApprovalVersion:   approval.Version,
		Denom:             denom,
		TotalPricePerUnit: sdkmath.NewUintFromBigInt(totalPrice),
		Payouts:           payouts,
		PeriodLengthMs:    inc.DurationFromTimestamp,
	}

	bz, err := proto.Marshal(terms)
	if err != nil {
		return nil, nil, nil, err
	}
	sum := sha256.Sum256(bz)
	return terms, sum[:], inc, nil
}
