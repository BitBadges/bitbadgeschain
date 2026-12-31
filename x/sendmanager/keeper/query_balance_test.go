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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	module "github.com/bitbadges/bitbadgeschain/x/sendmanager/module"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

// strictDenomBankKeeper mirrors x/bank's GetBalance behavior, which constructs sdk.NewCoin
// and panics if denom fails sdk.ValidateDenom.
type strictDenomBankKeeper struct {
	mockBankKeeper
}

func (b *strictDenomBankKeeper) GetBalance(_ context.Context, _ sdk.AccAddress, denom string) sdk.Coin {
	return sdk.NewCoin(denom, sdkmath.NewInt(42))
}

type simpleAliasRouter struct {
	prefix string
}

func (r *simpleAliasRouter) CheckIsAliasDenom(_ sdk.Context, denom string) bool {
	return len(denom) >= len(r.prefix) && denom[:len(r.prefix)] == r.prefix
}

func (r *simpleAliasRouter) SendNativeTokensViaAliasDenom(_ sdk.Context, _, _, _ string, _ sdkmath.Uint) error {
	return nil
}

func (r *simpleAliasRouter) FundCommunityPoolViaAliasDenom(_ sdk.Context, _, _, _ string, _ sdkmath.Uint) error {
	return nil
}

func (r *simpleAliasRouter) SpendFromCommunityPoolViaAliasDenom(_ sdk.Context, _, _, _ string, _ sdkmath.Uint) error {
	return nil
}

func (r *simpleAliasRouter) SendFromModuleToAccountViaAliasDenom(_ sdk.Context, _, _, _ string, _ sdkmath.Uint) error {
	return nil
}

func (r *simpleAliasRouter) SendFromAccountToModuleViaAliasDenom(_ sdk.Context, _, _, _ string, _ sdkmath.Uint) error {
	return nil
}

func (r *simpleAliasRouter) GetBalanceWithAliasRouting(_ sdk.Context, _ sdk.AccAddress, denom string) (sdk.Coin, error) {
	return sdk.Coin{Denom: denom, Amount: sdkmath.NewInt(7)}, nil
}

func TestBalanceQueryInvalidDenomReturnsErrorWithoutPanic(t *testing.T) {
	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModule{})
	addrCodec := addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	storeService := runtime.NewKVStoreService(storeKey)
	ctx := testutil.DefaultContextWithDB(t, storeKey, storetypes.NewTransientStoreKey("transient_bal")).Ctx
	authority := authtypes.NewModuleAddress(types.GovModuleName)
	authorityBytes, err := addrCodec.StringToBytes(authority.String())
	require.NoError(t, err)

	k := keeper.NewKeeper(encCfg.Codec, storeService, addrCodec, authorityBytes, &strictDenomBankKeeper{}, &mockDistributionKeeper{})
	require.NoError(t, k.SetParams(ctx, types.DefaultParams()))
	require.NoError(t, k.RegisterRouter(keeper.AliasDenomPrefix, &simpleAliasRouter{prefix: keeper.AliasDenomPrefix}))

	q := keeper.NewQueryServerImpl(k)
	wctx := sdk.WrapSDKContext(ctx)
	addr := sdk.AccAddress("balance-test-addr---")

	invalidDenoms := []string{"a", "1bad", "bad denom", "!@#", "ab"}
	for _, denom := range invalidDenoms {
		t.Run("invalid_"+denom, func(t *testing.T) {
			require.NotPanics(t, func() {
				_, err := k.GetBalanceWithAliasRouting(ctx, addr, denom)
				require.Error(t, err)
				require.ErrorIs(t, err, types.ErrInvalidRequest)
			})
			require.NotPanics(t, func() {
				_, err := q.Balance(wctx, &types.QueryBalanceRequest{
					Address: addr.String(),
					Denom:   denom,
				})
				require.Error(t, err)
				require.Equal(t, codes.InvalidArgument, status.Code(err))
			})
		})
	}

	// Valid standard denom succeeds.
	res, err := q.Balance(wctx, &types.QueryBalanceRequest{
		Address: addr.String(),
		Denom:   "ubadge",
	})
	require.NoError(t, err)
	require.Equal(t, sdk.NewInt64Coin("ubadge", 42), res.Balance)

	// Registered alias denom routes cleanly through alias router.
	aliasRes, err := q.Balance(wctx, &types.QueryBalanceRequest{
		Address: addr.String(),
		Denom:   "badgeslp:1:alias",
	})
	require.NoError(t, err)
	require.Equal(t, sdkmath.NewInt(7), aliasRes.Balance.Amount)
}
