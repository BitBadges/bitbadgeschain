package keeper

import (
	"bytes"
	"context"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestExecuteNettedCollectionCoinTransfers_DefenseInDepth(t *testing.T) {
	var k Keeper
	ctx := sdk.Context{}.WithContext(context.Background())

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x61}, 20)).String()
	initiator := sdk.AccAddress(bytes.Repeat([]byte{0x62}, 20)).String()
	collection := &types.TokenCollection{
		CollectionId:      sdkmath.NewUint(7),
		MintEscrowAddress: sdk.AccAddress(bytes.Repeat([]byte{0x63}, 20)).String(),
	}
	meta := TransferMetadata{
		From:          "Mint",
		To:            sdk.AccAddress(bytes.Repeat([]byte{0x64}, 20)).String(),
		InitiatedBy:   initiator,
		ApprovalLevel: "collection",
	}

	t.Run("rejects_overrideFromWithApproverAddress_without_credits", func(t *testing.T) {
		var used []CoinTransfers
		deferred := []*types.CoinTransfer{{
			To:                              merchant,
			OverrideFromWithApproverAddress: true,
			Coins:                           []*sdk.Coin{{Denom: "uusdc", Amount: sdkmath.NewInt(100)}},
		}}
		_, err := k.executeNettedCollectionCoinTransfers(ctx, deferred, nil, meta, &used, collection)
		require.Error(t, err)
		require.Contains(t, err.Error(), "overrideFromWithApproverAddress")
	})

	t.Run("rejects_overrideFromWithApproverAddress_with_matching_credits", func(t *testing.T) {
		var used []CoinTransfers
		deferred := []*types.CoinTransfer{{
			To:                              merchant,
			OverrideFromWithApproverAddress: true,
			Coins:                           []*sdk.Coin{{Denom: "uusdc", Amount: sdkmath.NewInt(100)}},
		}}
		credits := []incomingNettingCredit{{
			to:     merchant,
			denom:  "uusdc",
			amount: sdkmath.NewInt(100),
		}}
		_, err := k.executeNettedCollectionCoinTransfers(ctx, deferred, credits, meta, &used, collection)
		require.Error(t, err)
		require.Contains(t, err.Error(), "overrideFromWithApproverAddress")
	})

	t.Run("rejects_same_collection_cyclic_alias_even_when_fully_netted", func(t *testing.T) {
		var used []CoinTransfers
		aliasDenom := "badgeslp:7:utoken"
		deferred := []*types.CoinTransfer{{
			To:    merchant,
			Coins: []*sdk.Coin{{Denom: aliasDenom, Amount: sdkmath.NewInt(100)}},
		}}
		credits := []incomingNettingCredit{{
			to:     merchant,
			denom:  aliasDenom,
			amount: sdkmath.NewInt(100),
		}}
		_, err := k.executeNettedCollectionCoinTransfers(ctx, deferred, credits, meta, &used, collection)
		require.Error(t, err)
		require.Contains(t, err.Error(), "cyclic alias")
	})

	t.Run("rejects_active_call_stack_reentrant_alias_even_when_fully_netted", func(t *testing.T) {
		var used []CoinTransfers
		stackedCtx, pushErr := pushTransferCallStack(ctx, sdkmath.NewUint(99))
		require.NoError(t, pushErr)

		aliasDenom := "badgeslp:99:utoken"
		deferred := []*types.CoinTransfer{{
			To:    merchant,
			Coins: []*sdk.Coin{{Denom: aliasDenom, Amount: sdkmath.NewInt(100)}},
		}}
		credits := []incomingNettingCredit{{
			to:     merchant,
			denom:  aliasDenom,
			amount: sdkmath.NewInt(100),
		}}
		_, err := k.executeNettedCollectionCoinTransfers(stackedCtx, deferred, credits, meta, &used, collection)
		require.Error(t, err)
		require.Contains(t, err.Error(), "re-enters active collection")
	})

	t.Run("rejects_max_recursion_depth_exceeded_even_when_fully_netted", func(t *testing.T) {
		var used []CoinTransfers
		deepCtx := ctx
		for i := uint64(1); i <= MaxTransferRecursionDepth; i++ {
			var pushErr error
			deepCtx, pushErr = pushTransferCallStack(deepCtx, sdkmath.NewUint(100+i))
			require.NoError(t, pushErr)
		}

		aliasDenom := "badgeslp:200:utoken"
		deferred := []*types.CoinTransfer{{
			To:    merchant,
			Coins: []*sdk.Coin{{Denom: aliasDenom, Amount: sdkmath.NewInt(100)}},
		}}
		credits := []incomingNettingCredit{{
			to:     merchant,
			denom:  aliasDenom,
			amount: sdkmath.NewInt(100),
		}}
		_, err := k.executeNettedCollectionCoinTransfers(deepCtx, deferred, credits, meta, &used, collection)
		require.Error(t, err)
		require.Contains(t, err.Error(), "maximum transfer recursion depth")
	})
}
