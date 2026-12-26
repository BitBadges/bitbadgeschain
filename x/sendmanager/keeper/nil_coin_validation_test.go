package keeper_test

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

func TestNilCoinAmountRejectedWithoutPanic(t *testing.T) {
	f := initFixture(t)
	ctx := sdk.UnwrapSDKContext(f.ctx)
	k := f.keeper
	from := sdk.AccAddress("sender1-------------")
	to := sdk.AccAddress("recipient1----------")
	nilAmountCoin := sdk.Coin{Denom: "ubadge"}
	nilAmountCoins := sdk.Coins{nilAmountCoin}

	msgServer := keeper.NewMsgServerImpl(k)
	require.NotPanics(t, func() {
		_, err := msgServer.SendWithAliasRouting(sdk.WrapSDKContext(ctx), &types.MsgSendWithAliasRouting{
			FromAddress: from.String(),
			ToAddress:   to.String(),
			Amount:      nilAmountCoins,
		})
		require.Error(t, err)
	})

	require.NotPanics(t, func() {
		err := k.SendCoinWithAliasRouting(ctx, from, to, &nilAmountCoin)
		require.Error(t, err)
	})

	require.NotPanics(t, func() {
		err := k.FundCommunityPoolWithAliasRouting(ctx, from, nilAmountCoins)
		require.Error(t, err)
	})

	require.NotPanics(t, func() {
		err := k.SpendFromCommunityPoolWithAliasRouting(ctx, to, nilAmountCoins)
		require.Error(t, err)
	})

	require.NotPanics(t, func() {
		err := k.SendCoinsFromModuleToAccountWithAliasRouting(ctx, "distribution", to, nilAmountCoins)
		require.Error(t, err)
	})

	require.NotPanics(t, func() {
		err := k.SendCoinsFromAccountToModuleWithAliasRouting(ctx, from, "distribution", nilAmountCoins)
		require.Error(t, err)
	})
}
