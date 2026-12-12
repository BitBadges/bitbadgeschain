package routing

import (
	"context"
	"fmt"
	"strings"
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

type trackingBank struct {
	bankSendCount int
	balances      map[string]map[string]sdkmath.Int
}

func newTrackingBank() *trackingBank {
	return &trackingBank{balances: make(map[string]map[string]sdkmath.Int)}
}

func (b *trackingBank) set(addr sdk.AccAddress, denom string, amt sdkmath.Int) {
	if b.balances[addr.String()] == nil {
		b.balances[addr.String()] = make(map[string]sdkmath.Int)
	}
	b.balances[addr.String()][denom] = amt
}

func (b *trackingBank) get(addr sdk.AccAddress, denom string) sdkmath.Int {
	if m := b.balances[addr.String()]; m != nil {
		if v, ok := m[denom]; ok {
			return v
		}
	}
	return sdkmath.ZeroInt()
}

func (b *trackingBank) IsSendEnabledCoins(context.Context, ...sdk.Coin) error { return nil }
func (b *trackingBank) BlockedAddr(sdk.AccAddress) bool                       { return false }
func (b *trackingBank) GetBalance(_ context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	return sdk.NewCoin(denom, b.get(addr, denom))
}
func (b *trackingBank) SpendableCoins(ctx context.Context, addr sdk.AccAddress) sdk.Coins {
	return b.GetAllBalances(ctx, addr)
}
func (b *trackingBank) SendCoins(_ context.Context, from, to sdk.AccAddress, coins sdk.Coins) error {
	b.bankSendCount++
	for _, c := range coins {
		cur := b.get(from, c.Denom)
		if cur.LT(c.Amount) {
			return fmt.Errorf("insufficient bank funds")
		}
		b.set(from, c.Denom, cur.Sub(c.Amount))
		b.set(to, c.Denom, b.get(to, c.Denom).Add(c.Amount))
	}
	return nil
}
func (b *trackingBank) MintCoins(context.Context, string, sdk.Coins) error { return nil }
func (b *trackingBank) BurnCoins(context.Context, string, sdk.Coins) error { return nil }
func (b *trackingBank) SendCoinsFromModuleToAccount(context.Context, string, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (b *trackingBank) SendCoinsFromAccountToModule(context.Context, sdk.AccAddress, string, sdk.Coins) error {
	return nil
}
func (b *trackingBank) GetAllBalances(_ context.Context, addr sdk.AccAddress) sdk.Coins {
	var out sdk.Coins
	for d, amt := range b.balances[addr.String()] {
		if amt.IsPositive() {
			out = out.Add(sdk.NewCoin(d, amt))
		}
	}
	return out.Sort()
}

type noopDistr struct{}

func (noopDistr) FundCommunityPool(context.Context, sdk.Coins, sdk.AccAddress) error { return nil }
func (noopDistr) DistributeFromFeePool(context.Context, sdk.Coins, sdk.AccAddress) error {
	return nil
}

type trackingAliasRouter struct {
	aliasSendCount int
	activeDenoms   map[string]bool
	balances       map[string]map[string]sdkmath.Uint
}

func newTrackingAliasRouter() *trackingAliasRouter {
	return &trackingAliasRouter{
		activeDenoms: make(map[string]bool),
		balances:     make(map[string]map[string]sdkmath.Uint),
	}
}

func (r *trackingAliasRouter) set(addr, denom string, amt sdkmath.Uint) {
	if r.balances[addr] == nil {
		r.balances[addr] = make(map[string]sdkmath.Uint)
	}
	r.balances[addr][denom] = amt
}

func (r *trackingAliasRouter) get(addr, denom string) sdkmath.Uint {
	if m := r.balances[addr]; m != nil {
		if v, ok := m[denom]; ok {
			return v
		}
	}
	return sdkmath.ZeroUint()
}

func (r *trackingAliasRouter) CheckIsAliasDenom(_ sdk.Context, denom string) bool {
	return r.activeDenoms[denom]
}

func (r *trackingAliasRouter) SendNativeTokensViaAliasDenom(_ sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	r.aliasSendCount++
	cur := r.get(from, denom)
	if cur.LT(amount) {
		return fmt.Errorf("insufficient alias funds")
	}
	r.set(from, denom, cur.Sub(amount))
	r.set(to, denom, r.get(to, denom).Add(amount))
	return nil
}

func (r *trackingAliasRouter) FundCommunityPoolViaAliasDenom(ctx sdk.Context, from, moduleAddr, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, moduleAddr, denom, amount)
}
func (r *trackingAliasRouter) SpendFromCommunityPoolViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, to, denom, amount)
}
func (r *trackingAliasRouter) SendFromModuleToAccountViaAliasDenom(ctx sdk.Context, moduleAddr, to, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, moduleAddr, to, denom, amount)
}
func (r *trackingAliasRouter) SendFromAccountToModuleViaAliasDenom(ctx sdk.Context, from, moduleAddr, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, moduleAddr, denom, amount)
}
func (r *trackingAliasRouter) GetBalanceWithAliasRouting(_ sdk.Context, addr sdk.AccAddress, denom string) (sdk.Coin, error) {
	return sdk.NewCoin(denom, sdkmath.NewIntFromBigInt(r.get(addr.String(), denom).BigInt())), nil
}

// FuzzDenomRouting fuzzes SendmanagerKeeper.SendCoinWithAliasRouting across
// arbitrary denom strings, active vs orphaned badgeslp: aliases, and amounts,
// verifying exact routing dispatch (alias router vs x/bank) and balance
// conservation without panics.
func FuzzDenomRouting(f *testing.F) {
	f.Add("badgeslp:1:gold", true, int64(100))
	f.Add("badgeslp:1:orphaned", false, int64(100))
	f.Add("badges:1:wrapped", true, int64(50))
	f.Add("ubadge", false, int64(500))
	f.Add("uatom", true, int64(250))
	f.Add("", false, int64(10))
	f.Add("0", true, int64(45)) // invalid denom regression found by fuzzer
	f.Add("badgeslp:", true, int64(1))
	f.Add("badgeslp:1:neg", true, int64(-10))

	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModule{})
	addrCodec := addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())
	authority := authtypes.NewModuleAddress(types.GovModuleName)
	sender := sdk.AccAddress([]byte("routing_fuzz_sender1"))
	recipient := sdk.AccAddress([]byte("routing_fuzz_recip_2"))

	f.Fuzz(func(t *testing.T, denom string, aliasActive bool, amount int64) {
		storeKey := storetypes.NewKVStoreKey(types.StoreKey)
		ctx := testutil.DefaultContextWithDB(t, storeKey, storetypes.NewTransientStoreKey("t_routing")).Ctx

		bank := newTrackingBank()
		router := newTrackingAliasRouter()
		if aliasActive && denom != "" {
			router.activeDenoms[denom] = true
		}

		// Fund sender on both ledgers with 1_000_000 for valid positive test amounts.
		if denom != "" {
			bank.set(sender, denom, sdkmath.NewInt(1_000_000))
			router.set(sender.String(), denom, sdkmath.NewUint(1_000_000))
		}

		k := keeper.NewKeeper(encCfg.Codec, runtime.NewKVStoreService(storeKey), addrCodec, authority, bank, noopDistr{})
		k.SetAliasRouter(router)

		coin := &sdk.Coin{Denom: denom, Amount: sdkmath.NewInt(amount)}
		err := k.SendCoinWithAliasRouting(ctx, sender, recipient, coin)

		if denom == "" || coin.Validate() != nil {
			require.Error(t, err, "empty or invalid coin (%q, %d) must return error without panicking", denom, amount)
			require.Equal(t, 0, bank.bankSendCount)
			require.Equal(t, 0, router.aliasSendCount)
			return
		}

		expectAliasRoute := strings.HasPrefix(denom, keeper.AliasDenomPrefix) && aliasActive
		if expectAliasRoute {
			require.Equal(t, 0, bank.bankSendCount, "active badgeslp: alias denom must NEVER fall through to x/bank")
			require.Equal(t, 1, router.aliasSendCount, "active badgeslp: alias denom must route to AliasDenomRouter")
			if err == nil {
				require.True(t, router.get(sender.String(), denom).Add(router.get(recipient.String(), denom)).Equal(sdkmath.NewUint(1_000_000)),
					"alias balance conservation violated")
			}
		} else {
			require.Equal(t, 0, router.aliasSendCount, "non-active or non-badgeslp: denom must NEVER hit AliasDenomRouter")
			require.Equal(t, 1, bank.bankSendCount, "non-active/standard denom must route to x/bank")
			if err == nil {
				require.True(t, bank.get(sender, denom).Add(bank.get(recipient, denom)).Equal(sdkmath.NewInt(1_000_000)),
					"bank balance conservation violated")
			}
		}
	})
}
