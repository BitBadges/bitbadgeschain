package messages

import (
	"context"
	"fmt"
	"testing"

	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	module "github.com/bitbadges/bitbadgeschain/x/sendmanager/module"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

type statefulBankKeeper struct {
	balances map[string]map[string]sdkmath.Int // addr -> denom -> amt
	blocked  map[string]bool
	disabled map[string]bool
}

func newStatefulBankKeeper() *statefulBankKeeper {
	return &statefulBankKeeper{
		balances: make(map[string]map[string]sdkmath.Int),
		blocked:  make(map[string]bool),
		disabled: make(map[string]bool),
	}
}

func (b *statefulBankKeeper) setBalance(addr sdk.AccAddress, denom string, amt sdkmath.Int) {
	k := addr.String()
	if b.balances[k] == nil {
		b.balances[k] = make(map[string]sdkmath.Int)
	}
	b.balances[k][denom] = amt
}

func (b *statefulBankKeeper) balanceOf(addr sdk.AccAddress, denom string) sdkmath.Int {
	if m := b.balances[addr.String()]; m != nil {
		if v, ok := m[denom]; ok {
			return v
		}
	}
	return sdkmath.ZeroInt()
}

func (b *statefulBankKeeper) totalSupply(denom string) sdkmath.Int {
	sum := sdkmath.ZeroInt()
	for _, m := range b.balances {
		if v, ok := m[denom]; ok {
			sum = sum.Add(v)
		}
	}
	return sum
}

func (b *statefulBankKeeper) IsSendEnabledCoins(_ context.Context, coins ...sdk.Coin) error {
	for _, c := range coins {
		if b.disabled[c.Denom] {
			return fmt.Errorf("denom %s send disabled", c.Denom)
		}
	}
	return nil
}

func (b *statefulBankKeeper) BlockedAddr(addr sdk.AccAddress) bool {
	return b.blocked[addr.String()]
}

func (b *statefulBankKeeper) GetBalance(_ context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	return sdk.NewCoin(denom, b.balanceOf(addr, denom))
}

func (b *statefulBankKeeper) SpendableCoins(ctx context.Context, addr sdk.AccAddress) sdk.Coins {
	return b.GetAllBalances(ctx, addr)
}

func (b *statefulBankKeeper) SendCoins(_ context.Context, from, to sdk.AccAddress, coins sdk.Coins) error {
	for _, c := range coins {
		if c.Amount.IsNegative() {
			return fmt.Errorf("negative coin amount")
		}
		cur := b.balanceOf(from, c.Denom)
		if cur.LT(c.Amount) {
			return fmt.Errorf("insufficient funds: %s < %s", cur, c.Amount)
		}
		b.setBalance(from, c.Denom, cur.Sub(c.Amount))
		b.setBalance(to, c.Denom, b.balanceOf(to, c.Denom).Add(c.Amount))
	}
	return nil
}

func (b *statefulBankKeeper) MintCoins(context.Context, string, sdk.Coins) error { return nil }
func (b *statefulBankKeeper) BurnCoins(context.Context, string, sdk.Coins) error { return nil }
func (b *statefulBankKeeper) SendCoinsFromModuleToAccount(context.Context, string, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (b *statefulBankKeeper) SendCoinsFromAccountToModule(context.Context, sdk.AccAddress, string, sdk.Coins) error {
	return nil
}

func (b *statefulBankKeeper) GetAllBalances(_ context.Context, addr sdk.AccAddress) sdk.Coins {
	var coins sdk.Coins
	for d, amt := range b.balances[addr.String()] {
		if amt.IsPositive() {
			coins = coins.Add(sdk.NewCoin(d, amt))
		}
	}
	return coins.Sort()
}

type noopDistrKeeper struct{}

func (noopDistrKeeper) FundCommunityPool(context.Context, sdk.Coins, sdk.AccAddress) error { return nil }
func (noopDistrKeeper) DistributeFromFeePool(context.Context, sdk.Coins, sdk.AccAddress) error {
	return nil
}

type statefulAliasRouter struct {
	active   map[string]bool
	balances map[string]map[string]sdkmath.Uint // addr -> denom -> amt
}

func newStatefulAliasRouter() *statefulAliasRouter {
	return &statefulAliasRouter{
		active:   make(map[string]bool),
		balances: make(map[string]map[string]sdkmath.Uint),
	}
}

func (r *statefulAliasRouter) CheckIsAliasDenom(_ sdk.Context, denom string) bool {
	return r.active[denom]
}

func (r *statefulAliasRouter) SendNativeTokensViaAliasDenom(_ sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	cur := r.balanceOf(from, denom)
	if cur.LT(amount) {
		return fmt.Errorf("insufficient alias balance: %s < %s", cur, amount)
	}
	r.setBalance(from, denom, cur.Sub(amount))
	r.setBalance(to, denom, r.balanceOf(to, denom).Add(amount))
	return nil
}

func (r *statefulAliasRouter) FundCommunityPoolViaAliasDenom(ctx sdk.Context, from, moduleAddr, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, moduleAddr, denom, amount)
}
func (r *statefulAliasRouter) SpendFromCommunityPoolViaAliasDenom(ctx sdk.Context, from, to, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, to, denom, amount)
}
func (r *statefulAliasRouter) SendFromModuleToAccountViaAliasDenom(ctx sdk.Context, moduleAddr, to, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, moduleAddr, to, denom, amount)
}
func (r *statefulAliasRouter) SendFromAccountToModuleViaAliasDenom(ctx sdk.Context, from, moduleAddr, denom string, amount sdkmath.Uint) error {
	return r.SendNativeTokensViaAliasDenom(ctx, from, moduleAddr, denom, amount)
}
func (r *statefulAliasRouter) GetBalanceWithAliasRouting(_ sdk.Context, addr sdk.AccAddress, denom string) (sdk.Coin, error) {
	return sdk.NewCoin(denom, sdkmath.NewIntFromBigInt(r.balanceOf(addr.String(), denom).BigInt())), nil
}

func (r *statefulAliasRouter) setBalance(addr, denom string, amt sdkmath.Uint) {
	if r.balances[addr] == nil {
		r.balances[addr] = make(map[string]sdkmath.Uint)
	}
	r.balances[addr][denom] = amt
}

func (r *statefulAliasRouter) balanceOf(addr, denom string) sdkmath.Uint {
	if m := r.balances[addr]; m != nil {
		if v, ok := m[denom]; ok {
			return v
		}
	}
	return sdkmath.ZeroUint()
}

func (r *statefulAliasRouter) totalSupply(denom string) sdkmath.Uint {
	sum := sdkmath.ZeroUint()
	for _, m := range r.balances {
		if v, ok := m[denom]; ok {
			sum = sum.Add(v)
		}
	}
	return sum
}

// FuzzSendWithAliasRouting executes real SendmanagerKeeper MsgServer
// SendWithAliasRouting calls against stateful bank and alias-router ledgers,
// verifying graceful error handling on malformed inputs, blocked-address
// enforcement, send-disabled rejection, and strict supply conservation.
func FuzzSendWithAliasRouting(f *testing.F) {
	alice := sdk.AccAddress([]byte("alice_sendmgr_fuzz_1"))
	bob := sdk.AccAddress([]byte("bob___sendmgr_fuzz_2"))
	blocked := sdk.AccAddress([]byte("block_sendmgr_fuzz_3"))

	f.Add(alice.String(), bob.String(), "ubadge", int64(1000))
	f.Add(alice.String(), bob.String(), "badgeslp:1:alias", int64(500))
	f.Add(alice.String(), bob.String(), "badgeslp:999:orphaned", int64(250))
	f.Add(alice.String(), blocked.String(), "ubadge", int64(100))
	f.Add(alice.String(), bob.String(), "disabledcoin", int64(100))
	f.Add("not-a-bech32", bob.String(), "ubadge", int64(100))
	f.Add(alice.String(), "bad-recipient", "ubadge", int64(100))
	f.Add(alice.String(), bob.String(), "", int64(100))
	f.Add(alice.String(), bob.String(), "ubadge", int64(0))
	f.Add(alice.String(), bob.String(), "ubadge", int64(-50))

	encCfg := moduletestutil.MakeTestEncodingConfig(module.AppModule{})
	addrCodec := addresscodec.NewBech32Codec(sdk.GetConfig().GetBech32AccountAddrPrefix())
	authority := authtypes.NewModuleAddress(types.GovModuleName)

	f.Fuzz(func(t *testing.T, fromAddr, toAddr, denom string, amount int64) {
		storeKey := storetypes.NewKVStoreKey(types.StoreKey)
		ctx := testutil.DefaultContextWithDB(t, storeKey, storetypes.NewTransientStoreKey("t_sendmgr")).Ctx

		bank := newStatefulBankKeeper()
		bank.setBalance(alice, "ubadge", sdkmath.NewInt(1_000_000))
		bank.setBalance(alice, "badgeslp:999:orphaned", sdkmath.NewInt(1_000_000))
		bank.blocked[blocked.String()] = true
		bank.disabled["disabledcoin"] = true

		aliasRouter := newStatefulAliasRouter()
		aliasRouter.active["badgeslp:1:alias"] = true
		aliasRouter.setBalance(alice.String(), "badgeslp:1:alias", sdkmath.NewUint(1_000_000))

		k := keeper.NewKeeper(encCfg.Codec, runtime.NewKVStoreService(storeKey), addrCodec, authority, bank, noopDistrKeeper{})
		k.SetAliasRouter(aliasRouter)
		msgSrv := keeper.NewMsgServerImpl(k)

		bankSupplyBefore := bank.totalSupply(denom)
		aliasSupplyBefore := aliasRouter.totalSupply(denom)

		// Construct coin without panicking on negative/invalid denom strings.
		msg := &types.MsgSendWithAliasRouting{
			FromAddress: fromAddr,
			ToAddress:   toAddr,
			Amount: sdk.Coins{
				{Denom: denom, Amount: sdkmath.NewInt(amount)},
			},
		}

		_, err := msgSrv.SendWithAliasRouting(ctx, msg)

		// Hard security invariants:
		if toAddr == blocked.String() || denom == "disabledcoin" || amount <= 0 || denom == "" {
			require.Error(t, err, "blocked/disabled/non-positive/empty-denom send MUST fail")
		}
		if err == nil {
			// Supply conservation across both ledgers on any successful send.
			require.True(t, bank.totalSupply(denom).Equal(bankSupplyBefore),
				"bank supply drifted for %s: before=%s after=%s", denom, bankSupplyBefore, bank.totalSupply(denom))
			require.True(t, aliasRouter.totalSupply(denom).Equal(aliasSupplyBefore),
				"alias supply drifted for %s: before=%s after=%s", denom, aliasSupplyBefore, aliasRouter.totalSupply(denom))
		} else {
			// Failed sends must leave supplies untouched.
			require.True(t, bank.totalSupply(denom).Equal(bankSupplyBefore))
			require.True(t, aliasRouter.totalSupply(denom).Equal(aliasSupplyBefore))
		}
	})
}
