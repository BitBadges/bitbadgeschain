package keeper_test

import (
	"context"
	"testing"

	sdkmath "cosmossdk.io/math"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	module "github.com/bitbadges/bitbadgeschain/x/sendmanager/module"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

type trackingBankKeeper struct {
	mockBankKeeper
	blocked map[string]bool
	modSendCalls int
}

func (b *trackingBankKeeper) BlockedAddr(addr sdk.AccAddress) bool {
	return b.blocked[addr.String()]
}

func (b *trackingBankKeeper) SendCoinsFromModuleToAccount(ctx context.Context, moduleName string, addr sdk.AccAddress, coins sdk.Coins) error {
	b.modSendCalls++
	return nil
}

type trackingDistrKeeper struct {
	mockDistributionKeeper
	distributeCalls int
}

func (d *trackingDistrKeeper) DistributeFromFeePool(ctx context.Context, amount sdk.Coins, receiveAddr sdk.AccAddress) error {
	d.distributeCalls++
	return nil
}

type recursiveMockRouter struct {
	k     *keeper.Keeper
	from  sdk.AccAddress
	to    sdk.AccAddress
	calls int
}

func (r *recursiveMockRouter) CheckIsAliasDenom(ctx sdk.Context, denom string) bool {
	return true
}

func (r *recursiveMockRouter) SendNativeTokensViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	r.calls++
	coin := sdk.NewInt64Coin(denom, 1)
	return r.k.SendCoinWithAliasRouting(ctx, r.from, r.to, &coin)
}

func (r *recursiveMockRouter) FundCommunityPoolViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return nil
}

func (r *recursiveMockRouter) SpendFromCommunityPoolViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return nil
}

func (r *recursiveMockRouter) SendFromModuleToAccountViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return nil
}

func (r *recursiveMockRouter) SendFromAccountToModuleViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return nil
}

func (r *recursiveMockRouter) GetBalanceWithAliasRouting(ctx sdk.Context, addr sdk.AccAddress, denom string) (sdk.Coin, error) {
	return sdk.NewInt64Coin(denom, 0), nil
}

func newSecuritySendManagerFixture(t *testing.T) (sdk.Context, keeper.Keeper, *trackingBankKeeper, *trackingDistrKeeper) {
	t.Helper()
	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModule{})
	addrCodec := addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	storeService := runtime.NewKVStoreService(storeKey)
	ctx := testutil.DefaultContextWithDB(t, storeKey, storetypes.NewTransientStoreKey("transient_sec")).Ctx
	authority := authtypes.NewModuleAddress(types.GovModuleName)
	authorityBytes, err := addrCodec.StringToBytes(authority.String())
	require.NoError(t, err)

	bk := &trackingBankKeeper{blocked: map[string]bool{}}
	dk := &trackingDistrKeeper{}
	k := keeper.NewKeeper(encCfg.Codec, storeService, addrCodec, authorityBytes, bk, dk)
	require.NoError(t, k.SetParams(ctx, types.DefaultParams()))
	return ctx, k, bk, dk
}

// TestSecurity_C2_AliasRoutingMaxRecursionDepth verifies CHAIN-C2 depth limit in x/sendmanager.
func TestSecurity_C2_AliasRoutingMaxRecursionDepth(t *testing.T) {
	ctx, k, _, _ := newSecuritySendManagerFixture(t)
	from := sdk.AccAddress("sender1-------------")
	to := sdk.AccAddress("recipient1----------")

	router := &recursiveMockRouter{k: &k, from: from, to: to}
	k.SetAliasRouter(router)

	coin := sdk.NewInt64Coin("badgeslp:1:loop", 1)
	err := k.SendCoinWithAliasRouting(ctx, from, to, &coin)
	require.Error(t, err, "unbounded alias routing recursion must be rejected")
	require.Contains(t, err.Error(), "recursion depth")
	require.Equal(t, keeper.MaxAliasRoutingDepth, router.calls)
}

// TestSecurity_H7_M4_BlockedAddrDistributeFromFeePoolAndPositiveCoin verifies CHAIN-H7 & CHAIN-M4 in x/sendmanager.
func TestSecurity_H7_M4_BlockedAddrDistributeFromFeePoolAndPositiveCoin(t *testing.T) {
	ctx, k, bk, dk := newSecuritySendManagerFixture(t)
	from := sdk.AccAddress("sender1-------------")
	normalTo := sdk.AccAddress("recipient1----------")
	blockedTo := sdk.AccAddress("blockedmodule-------")
	bk.blocked[blockedTo.String()] = true

	router := &recursiveMockRouter{k: &k, from: from, to: normalTo}
	k.SetAliasRouter(router)

	// 1. SendCoinWithAliasRouting rejects nil coin, zero coin, negative coin.
	require.Error(t, k.SendCoinWithAliasRouting(ctx, from, normalTo, nil))
	zeroCoin := sdk.NewInt64Coin("abadge", 0)
	require.Error(t, k.SendCoinWithAliasRouting(ctx, from, normalTo, &zeroCoin))
	zeroAlias := sdk.NewInt64Coin("badgeslp:1:tok", 0)
	require.Error(t, k.SendCoinWithAliasRouting(ctx, from, normalTo, &zeroAlias))
	negCoin := sdk.Coin{Denom: "abadge", Amount: sdkmath.NewInt(-1)}
	require.Error(t, k.SendCoinWithAliasRouting(ctx, from, normalTo, &negCoin))

	// 2. SpendFromCommunityPoolWithAliasRouting rejects blocked addr on BOTH alias and bank denoms.
	require.Error(t, k.SpendFromCommunityPoolWithAliasRouting(ctx, blockedTo, sdk.NewCoins(sdk.NewInt64Coin("badgeslp:1:tok", 10))))
	require.Error(t, k.SpendFromCommunityPoolWithAliasRouting(ctx, blockedTo, sdk.NewCoins(sdk.NewInt64Coin("abadge", 10))))

	// 3. SpendFromCommunityPoolWithAliasRouting uses DistributeFromFeePool (NOT bank SendCoinsFromModuleToAccount) for bank coins!
	require.NoError(t, k.SpendFromCommunityPoolWithAliasRouting(ctx, normalTo, sdk.NewCoins(sdk.NewInt64Coin("abadge", 10))))
	require.Equal(t, 1, dk.distributeCalls, "must call distributionKeeper.DistributeFromFeePool")
	require.Equal(t, 0, bk.modSendCalls, "must NOT bypass community pool accounting via bankKeeper.SendCoinsFromModuleToAccount")

	// 4. SendCoinsFromModuleToAccountWithAliasRouting rejects blocked addr on BOTH alias and bank denoms.
	require.Error(t, k.SendCoinsFromModuleToAccountWithAliasRouting(ctx, "distribution", blockedTo, sdk.NewCoins(sdk.NewInt64Coin("badgeslp:1:tok", 10))))
	require.Error(t, k.SendCoinsFromModuleToAccountWithAliasRouting(ctx, "distribution", blockedTo, sdk.NewCoins(sdk.NewInt64Coin("abadge", 10))))

	// 5. CHAIN-M4: Nil msg/req guards on MsgServer.
	msgServer := keeper.NewMsgServerImpl(k)
	_, err := msgServer.SendWithAliasRouting(sdk.WrapSDKContext(ctx), nil)
	require.Error(t, err)
	_, err = msgServer.UpdateParams(sdk.WrapSDKContext(ctx), nil)
	require.Error(t, err)
}
