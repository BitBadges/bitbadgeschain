package keeper_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	"cosmossdk.io/core/address"
	errorsmod "cosmossdk.io/errors"
	log "cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/store/v2/rootmulti"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/evm/x/vm/store/snapshotmulti"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	gogoproto "github.com/cosmos/gogoproto/proto"
	"github.com/grpc-ecosystem/grpc-gateway/runtime"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/bitbadges/bitbadgeschain/x/evmbank"
	"github.com/bitbadges/bitbadgeschain/x/evmbank/keeper"
	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

const (
	testIntDenom = "ubadge"
	testExtDenom = "abadge"
	testFactor   = int64(1_000_000_000) // 10^9
)

func initTestEVMConfig(t *testing.T) {
	t.Helper()
	cfg := evmtypes.NewEVMConfigurator()
	cfg.ResetTestConfig()
	require.NoError(t, cfg.WithEVMCoinInfo(evmtypes.EvmCoinInfo{
		Denom:         testIntDenom,
		ExtendedDenom: testExtDenom,
		DisplayDenom:  "badge",
		Decimals:      uint32(evmtypes.NineDecimals),
	}).Configure())
}

// ----------------------------------------------------------------------------
// Deterministic KVStore-backed mock bank & account keepers for isolated unit +
// 12,000-op stateful fuzz testing (supports CacheContext rollback!).
// ----------------------------------------------------------------------------

type mockAccountKeeper struct {
	addrCodec address.Codec
	modules   map[string]*authtypes.ModuleAccount
}

func newMockAccountKeeper() *mockAccountKeeper {
	ak := &mockAccountKeeper{
		addrCodec: addresscodec.NewBech32Codec("bb"),
		modules:   make(map[string]*authtypes.ModuleAccount),
	}
	ak.registerModule(types.ModuleName, authtypes.Minter, authtypes.Burner)
	ak.registerModule(evmtypes.ModuleName, authtypes.Minter, authtypes.Burner)
	ak.registerModule("mint", authtypes.Minter, authtypes.Burner)
	ak.registerModule("viewer") // no mint/burn perms
	return ak
}

func (m *mockAccountKeeper) registerModule(name string, perms ...string) {
	addr := authtypes.NewModuleAddress(name)
	base := authtypes.NewBaseAccountWithAddress(addr)
	m.modules[name] = authtypes.NewModuleAccount(base, name, perms...)
}

func (m *mockAccountKeeper) AddressCodec() address.Codec { return m.addrCodec }
func (m *mockAccountKeeper) GetModuleAccount(_ context.Context, name string) sdk.ModuleAccountI {
	acc, ok := m.modules[name]
	if !ok {
		return nil
	}
	return acc
}
func (m *mockAccountKeeper) GetModuleAddress(name string) sdk.AccAddress {
	acc, ok := m.modules[name]
	if !ok {
		return nil
	}
	return acc.GetAddress()
}
func (m *mockAccountKeeper) GetSequence(_ context.Context, _ sdk.AccAddress) (uint64, error) {
	return 0, nil
}

// kvMockBankKeeper stores balances, supply, and locks inside a real KVStore so
// CacheContext rollbacks behave identically to x/bank in production.
type kvMockBankKeeper struct {
	storeKey        storetypes.StoreKey
	ak              *mockAccountKeeper
	blocked         map[string]bool
	sendDisabled    map[string]bool
	metadata        map[string]banktypes.Metadata
	sendRestriction func(ctx context.Context, fromAddr, toAddr sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error)
	failNextMint    bool
	failMintCount   int
	failNextBurn    bool
	failBurnCount   int
}

func newKVMockBankKeeper(storeKey storetypes.StoreKey, ak *mockAccountKeeper) *kvMockBankKeeper {
	bk := &kvMockBankKeeper{
		storeKey:     storeKey,
		ak:           ak,
		blocked:      make(map[string]bool),
		sendDisabled: make(map[string]bool),
		metadata:     make(map[string]banktypes.Metadata),
	}
	// Block module accounts by default (matching app_config.go).
	for _, acc := range ak.modules {
		bk.blocked[string(acc.GetAddress())] = true
	}
	return bk
}

func balKey(addr sdk.AccAddress, denom string) []byte {
	k := make([]byte, 0, 1+1+len(addr)+len(denom))
	k = append(k, 0x10, byte(len(addr)))
	k = append(k, addr...)
	k = append(k, denom...)
	return k
}

func supplyKey(denom string) []byte {
	return append([]byte{0x20}, denom...)
}

func lockKey(addr sdk.AccAddress, denom string) []byte {
	k := make([]byte, 0, 1+1+len(addr)+len(denom))
	k = append(k, 0x30, byte(len(addr)))
	k = append(k, addr...)
	k = append(k, denom...)
	return k
}

func readInt(store storetypes.KVStore, key []byte) sdkmath.Int {
	bz := store.Get(key)
	if bz == nil {
		return sdkmath.ZeroInt()
	}
	var v sdkmath.Int
	if err := v.Unmarshal(bz); err != nil {
		panic(err)
	}
	return v
}

func writeInt(store storetypes.KVStore, key []byte, v sdkmath.Int) {
	if v.IsZero() {
		store.Delete(key)
		return
	}
	bz, err := v.Marshal()
	if err != nil {
		panic(err)
	}
	store.Set(key, bz)
}

func (b *kvMockBankKeeper) setLocked(ctx sdk.Context, addr sdk.AccAddress, denom string, amt sdkmath.Int) {
	writeInt(ctx.KVStore(b.storeKey), lockKey(addr, denom), amt)
}

func (b *kvMockBankKeeper) IsSendEnabledCoin(_ context.Context, coin sdk.Coin) bool {
	return !b.sendDisabled[coin.Denom]
}

func (b *kvMockBankKeeper) IsSendEnabledCoins(ctx context.Context, coins ...sdk.Coin) error {
	for _, c := range coins {
		if !b.IsSendEnabledCoin(ctx, c) {
			return banktypes.ErrSendDisabled.Wrapf("%s disabled", c.Denom)
		}
	}
	return nil
}

func (b *kvMockBankKeeper) GetBalance(goCtx context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	ctx := sdk.UnwrapSDKContext(goCtx)
	return sdk.NewCoin(denom, readInt(ctx.KVStore(b.storeKey), balKey(addr, denom)))
}

func (b *kvMockBankKeeper) GetAllBalances(goCtx context.Context, addr sdk.AccAddress) sdk.Coins {
	ctx := sdk.UnwrapSDKContext(goCtx)
	var out sdk.Coins
	b.IterateAccountBalances(ctx, addr, func(c sdk.Coin) bool {
		out = out.Add(c)
		return false
	})
	return out
}

func (b *kvMockBankKeeper) GetSupply(goCtx context.Context, denom string) sdk.Coin {
	ctx := sdk.UnwrapSDKContext(goCtx)
	return sdk.NewCoin(denom, readInt(ctx.KVStore(b.storeKey), supplyKey(denom)))
}

func (b *kvMockBankKeeper) LockedCoins(goCtx context.Context, addr sdk.AccAddress) sdk.Coins {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	prefix := append([]byte{0x30, byte(len(addr))}, addr...)
	end := storetypes.PrefixEndBytes(prefix)
	iter := store.Iterator(prefix, end)
	defer iter.Close()
	var coins sdk.Coins
	for ; iter.Valid(); iter.Next() {
		denom := string(iter.Key()[len(prefix):])
		amt := readInt(store, iter.Key())
		if amt.IsPositive() {
			coins = coins.Add(sdk.NewCoin(denom, amt))
		}
	}
	return coins
}

func (b *kvMockBankKeeper) SpendableCoin(goCtx context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	total := readInt(store, balKey(addr, denom))
	locked := readInt(store, lockKey(addr, denom))
	if total.LTE(locked) {
		return sdk.NewCoin(denom, sdkmath.ZeroInt())
	}
	return sdk.NewCoin(denom, total.Sub(locked))
}

func (b *kvMockBankKeeper) BlockedAddr(addr sdk.AccAddress) bool {
	return b.blocked[string(addr)]
}

func (b *kvMockBankKeeper) SendCoins(goCtx context.Context, from, to sdk.AccAddress, amt sdk.Coins) error {
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if b.sendRestriction != nil {
		newTo, err := b.sendRestriction(goCtx, from, to, amt)
		if err != nil {
			return err
		}
		to = newTo
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	for _, c := range amt {
		if b.SpendableCoin(ctx, from, c.Denom).Amount.LT(c.Amount) {
			return errorsmod.Wrapf(sdkerrors.ErrInsufficientFunds, "spendable %s < %s", b.SpendableCoin(ctx, from, c.Denom), c)
		}
	}
	for _, c := range amt {
		fromBal := readInt(store, balKey(from, c.Denom)).Sub(c.Amount)
		writeInt(store, balKey(from, c.Denom), fromBal)
		toBal := readInt(store, balKey(to, c.Denom)).Add(c.Amount)
		writeInt(store, balKey(to, c.Denom), toBal)
	}
	return nil
}

func (b *kvMockBankKeeper) SendCoinsFromAccountToModule(goCtx context.Context, sender sdk.AccAddress, mod string, amt sdk.Coins) error {
	acc := b.ak.GetModuleAccount(goCtx, mod)
	if acc == nil {
		panic(fmt.Sprintf("module %s does not exist", mod))
	}
	return b.SendCoins(goCtx, sender, acc.GetAddress(), amt)
}

func (b *kvMockBankKeeper) SendCoinsFromModuleToAccount(goCtx context.Context, mod string, recipient sdk.AccAddress, amt sdk.Coins) error {
	addr := b.ak.GetModuleAddress(mod)
	if addr == nil {
		panic(fmt.Sprintf("module %s does not exist", mod))
	}
	if b.BlockedAddr(recipient) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "%s is blocked", recipient)
	}
	return b.SendCoins(goCtx, addr, recipient, amt)
}

func (b *kvMockBankKeeper) SendCoinsFromModuleToModule(goCtx context.Context, fromMod, toMod string, amt sdk.Coins) error {
	from := b.ak.GetModuleAddress(fromMod)
	to := b.ak.GetModuleAddress(toMod)
	if from == nil || to == nil {
		panic("module does not exist")
	}
	return b.SendCoins(goCtx, from, to, amt)
}

func (b *kvMockBankKeeper) SendCoinsFromModuleToAccountVirtual(ctx context.Context, fromMod string, to sdk.AccAddress, amt sdk.Coins) error {
	return b.SendCoinsFromModuleToAccount(ctx, fromMod, to, amt)
}

func (b *kvMockBankKeeper) SendCoinsFromAccountToModuleVirtual(ctx context.Context, from sdk.AccAddress, toMod string, amt sdk.Coins) error {
	return b.SendCoinsFromAccountToModule(ctx, from, toMod, amt)
}

func (b *kvMockBankKeeper) UncheckedSetBalance(goCtx context.Context, addr sdk.AccAddress, amt sdk.Coin) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	prev := readInt(store, balKey(addr, amt.Denom))
	writeInt(store, balKey(addr, amt.Denom), amt.Amount)
	sup := readInt(store, supplyKey(amt.Denom)).Sub(prev).Add(amt.Amount)
	writeInt(store, supplyKey(amt.Denom), sup)
	return nil
}

func (b *kvMockBankKeeper) MintCoins(goCtx context.Context, mod string, amt sdk.Coins) error {
	if b.failNextMint {
		b.failMintCount--
		if b.failMintCount <= 0 {
			b.failNextMint = false
			return errors.New("injected mint failure")
		}
	}
	acc := b.ak.GetModuleAccount(goCtx, mod)
	if acc == nil {
		panic(fmt.Sprintf("module %s does not exist", mod))
	}
	if !acc.HasPermission(authtypes.Minter) {
		panic(fmt.Sprintf("module %s lacks Minter permission", mod))
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	for _, c := range amt {
		cur := readInt(store, balKey(acc.GetAddress(), c.Denom))
		writeInt(store, balKey(acc.GetAddress(), c.Denom), cur.Add(c.Amount))
		sup := readInt(store, supplyKey(c.Denom))
		writeInt(store, supplyKey(c.Denom), sup.Add(c.Amount))
	}
	return nil
}

func (b *kvMockBankKeeper) BurnCoins(goCtx context.Context, mod string, amt sdk.Coins) error {
	if b.failNextBurn {
		b.failBurnCount--
		if b.failBurnCount <= 0 {
			b.failNextBurn = false
			return errors.New("injected burn failure")
		}
	}
	acc := b.ak.GetModuleAccount(goCtx, mod)
	if acc == nil {
		panic(fmt.Sprintf("module %s does not exist", mod))
	}
	if !acc.HasPermission(authtypes.Burner) {
		panic(fmt.Sprintf("module %s lacks Burner permission", mod))
	}
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	for _, c := range amt {
		if b.SpendableCoin(ctx, acc.GetAddress(), c.Denom).Amount.LT(c.Amount) {
			return errorsmod.Wrapf(sdkerrors.ErrInsufficientFunds, "insufficient funds to burn %s", c)
		}
	}
	for _, c := range amt {
		cur := readInt(store, balKey(acc.GetAddress(), c.Denom))
		writeInt(store, balKey(acc.GetAddress(), c.Denom), cur.Sub(c.Amount))
		sup := readInt(store, supplyKey(c.Denom))
		writeInt(store, supplyKey(c.Denom), sup.Sub(c.Amount))
	}
	return nil
}

func (b *kvMockBankKeeper) IterateAllBalances(goCtx context.Context, cb func(sdk.AccAddress, sdk.Coin) bool) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	iter := store.Iterator([]byte{0x10}, []byte{0x11})
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		k := iter.Key()
		addrLen := int(k[1])
		addr := sdk.AccAddress(append([]byte(nil), k[2:2+addrLen]...))
		denom := string(k[2+addrLen:])
		amt := readInt(store, k)
		if cb(addr, sdk.NewCoin(denom, amt)) {
			break
		}
	}
}

func (b *kvMockBankKeeper) IterateAccountBalances(goCtx context.Context, addr sdk.AccAddress, cb func(sdk.Coin) bool) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	prefix := append([]byte{0x10, byte(len(addr))}, addr...)
	iter := store.Iterator(prefix, storetypes.PrefixEndBytes(prefix))
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		denom := string(iter.Key()[len(prefix):])
		amt := readInt(store, iter.Key())
		if cb(sdk.NewCoin(denom, amt)) {
			break
		}
	}
}

func (b *kvMockBankKeeper) IterateTotalSupply(goCtx context.Context, cb func(sdk.Coin) bool) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	store := ctx.KVStore(b.storeKey)
	iter := store.Iterator([]byte{0x20}, []byte{0x21})
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		denom := string(iter.Key()[1:])
		amt := readInt(store, iter.Key())
		if cb(sdk.NewCoin(denom, amt)) {
			break
		}
	}
}

func (b *kvMockBankKeeper) GetDenomMetaData(_ context.Context, denom string) (banktypes.Metadata, bool) {
	m, ok := b.metadata[denom]
	return m, ok
}

func (b *kvMockBankKeeper) SetDenomMetaData(_ context.Context, m banktypes.Metadata) {
	b.metadata[m.Base] = m
}

type testEnv struct {
	ctx      sdk.Context
	cdc      codec.Codec
	storeKey *storetypes.KVStoreKey
	bankKey  *storetypes.KVStoreKey
	ak       *mockAccountKeeper
	bk       *kvMockBankKeeper
	k        keeper.Keeper
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	initTestEVMConfig(t)

	db := dbm.NewMemDB()
	cms := rootmulti.NewStore(db, log.NewNopLogger())
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	bankKey := storetypes.NewKVStoreKey("mockbank")
	cms.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	cms.MountStoreWithDB(bankKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, cms.LoadLatestVersion())

	reg := codectypes.NewInterfaceRegistry()
	cdc := codec.NewProtoCodec(reg)
	ak := newMockAccountKeeper()
	bk := newKVMockBankKeeper(bankKey, ak)
	k := keeper.NewKeeper(cdc, storeKey, bk, ak)
	bk.sendRestriction = k.SendRestrictionFn
	ctx := sdk.NewContext(cms, cmtproto.Header{Height: 1}, false, log.NewNopLogger())

	return &testEnv{
		ctx:      ctx,
		cdc:      cdc,
		storeKey: storeKey,
		bankKey:  bankKey,
		ak:       ak,
		bk:       bk,
		k:        k,
	}
}

func testAddr(seed byte) sdk.AccAddress {
	b := make([]byte, 20)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return sdk.AccAddress(b)
}

func assertInvariants(t *testing.T, env *testEnv, ctx sdk.Context) {
	t.Helper()
	factor := types.ConversionFactor()

	// 1. Raw x/bank MUST NEVER hold any extended denom (abadge).
	require.True(t, env.bk.GetSupply(ctx, testExtDenom).Amount.IsZero(),
		"raw x/bank holds unbacked %s supply: %s", testExtDenom, env.bk.GetSupply(ctx, testExtDenom))

	// 2. Scan RAW KVStore directly to verify zero zombie keys and strict bounds.
	rawStore := ctx.KVStore(env.storeKey)
	iter := rawStore.Iterator(nil, nil)
	defer iter.Close()

	sumFrac := sdkmath.ZeroInt()
	var rawRem sdkmath.Int
	hasRem := false

	for ; iter.Valid(); iter.Next() {
		key := iter.Key()
		val := iter.Value()
		require.NotEmpty(t, key, "empty key in precisebank store")

		switch key[0] {
		case 0x01:
			var amt sdkmath.Int
			require.NoError(t, amt.Unmarshal(val))
			require.True(t, amt.IsPositive() && amt.LT(factor),
				"stored fractional balance out of (0, %s): %s", factor, amt)
			sumFrac = sumFrac.Add(amt)
		case 0x02:
			require.Equal(t, []byte{0x02}, key, "unexpected remainder key %x", key)
			require.NoError(t, rawRem.Unmarshal(val))
			require.True(t, rawRem.IsPositive() && rawRem.LT(factor),
				"stored remainder out of (0, %s): %s", factor, rawRem)
			hasRem = true
		default:
			t.Fatalf("unexpected key prefix 0x%02x in precisebank store", key[0])
		}
	}
	if !hasRem {
		rawRem = sdkmath.ZeroInt()
	}

	require.True(t, sumFrac.Equal(env.k.GetTotalSumFractionalBalances(ctx)))
	require.True(t, rawRem.Equal(env.k.GetRemainderAmount(ctx)))

	// 3. Reserve solvency: reserve_ubadge * 10^9 == sum(fractional) + remainder.
	reserveAddr := env.ak.GetModuleAddress(types.ModuleName)
	reserveInt := env.bk.GetBalance(ctx, reserveAddr, testIntDenom).Amount
	require.True(t, sumFrac.Add(rawRem).Equal(reserveInt.Mul(factor)),
		"reserve insolvent: sumFrac(%s) + rem(%s) != reserve(%s) * %s",
		sumFrac, rawRem, reserveInt, factor)

	// 4. Reserve extended balance view must always be 0.
	require.True(t, env.k.GetBalance(ctx, reserveAddr, testExtDenom).Amount.IsZero())
	require.True(t, env.k.SpendableCoin(ctx, reserveAddr, testExtDenom).Amount.IsZero())
}

// ----------------------------------------------------------------------------
// 1. Hard Compile-Time / Reflection Bypass Prevention
// ----------------------------------------------------------------------------

func TestKeeperHasNoEmbeddedStructs(t *testing.T) {
	rt := reflect.TypeOf(keeper.Keeper{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		require.False(t, f.Anonymous,
			"keeper.Keeper must NOT embed %s (embedded keepers risk silent bypass on future cosmos/evm methods)", f.Type)
	}
}

// ----------------------------------------------------------------------------
// 2. Byte-for-Byte Mainnet Store Key & Encoding Parity
// ----------------------------------------------------------------------------

func TestStoreKeyAndEncodingParity(t *testing.T) {
	env := setupEnv(t)

	require.Equal(t, "precisebank", types.ModuleName)
	require.Equal(t, "precisebank", types.StoreKey)
	require.Equal(t, "precisebank", types.RouterKey)
	require.Equal(t, []byte{0x01}, types.FractionalBalancePrefix)
	require.Equal(t, []byte{0x02}, types.RemainderBalanceKey)
	require.Equal(t, uint64(1), evmbank.ConsensusVersion)

	addr := testAddr(0x42)
	rawStore := env.ctx.KVStore(env.storeKey)

	// Write via keeper and verify EXACT raw KVStore keys & bytes match upstream.
	env.k.SetFractionalBalance(env.ctx, addr, sdkmath.NewInt(123_456_789))
	env.k.SetRemainderAmount(env.ctx, sdkmath.NewInt(876_543_211))

	expectedFracKey := append([]byte{0x01}, addr.Bytes()...)
	require.Equal(t, []byte("123456789"), rawStore.Get(expectedFracKey))
	require.Equal(t, []byte("876543211"), rawStore.Get([]byte{0x02}))

	// Writing zero MUST delete both keys (no zero-value zombies).
	env.k.SetFractionalBalance(env.ctx, addr, sdkmath.ZeroInt())
	env.k.SetRemainderAmount(env.ctx, sdkmath.ZeroInt())
	require.False(t, rawStore.Has(expectedFracKey))
	require.False(t, rawStore.Has([]byte{0x02}))
	require.True(t, env.k.GetFractionalBalance(env.ctx, addr).IsZero())
	require.True(t, env.k.GetRemainderAmount(env.ctx).IsZero())

	// Pre-populate raw mainnet bytes and verify keeper reads & exports them cleanly.
	rawStore.Set(expectedFracKey, []byte("42"))
	rawStore.Set([]byte{0x02}, []byte("999999958"))
	require.Equal(t, "42", env.k.GetFractionalBalance(env.ctx, addr).String())
	require.Equal(t, "999999958", env.k.GetRemainderAmount(env.ctx).String())

	exported := evmbank.ExportGenesis(env.ctx, env.k)
	require.Len(t, exported.Balances, 1)
	require.Equal(t, addr.String(), exported.Balances[0].Address)
	require.Equal(t, "42", exported.Balances[0].Amount.String())
	require.Equal(t, "999999958", exported.Remainder.String())
}

// ----------------------------------------------------------------------------
// 3. Protobuf Wire, Genesis JSON, HybridResolver, gRPC & REST Gateway Parity
// ----------------------------------------------------------------------------

type directQueryClientConn struct {
	srv types.QueryServer
}

func (d directQueryClientConn) Invoke(ctx context.Context, method string, args, reply any, _ ...grpc.CallOption) error {
	switch method {
	case "/cosmos.evm.precisebank.v1.Query/Remainder":
		res, err := d.srv.Remainder(ctx, args.(*types.QueryRemainderRequest))
		if err != nil {
			return err
		}
		*reply.(*types.QueryRemainderResponse) = *res
		return nil
	case "/cosmos.evm.precisebank.v1.Query/FractionalBalance":
		res, err := d.srv.FractionalBalance(ctx, args.(*types.QueryFractionalBalanceRequest))
		if err != nil {
			return err
		}
		*reply.(*types.QueryFractionalBalanceResponse) = *res
		return nil
	default:
		return fmt.Errorf("unexpected method %s", method)
	}
}

func (directQueryClientConn) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	return nil, errors.New("unimplemented")
}

type codecGatewayMarshaler struct {
	cdc codec.JSONCodec
}

func (m codecGatewayMarshaler) ContentType() string { return "application/json" }
func (m codecGatewayMarshaler) Marshal(v any) ([]byte, error) {
	return m.cdc.MarshalJSON(v.(gogoproto.Message))
}
func (m codecGatewayMarshaler) Unmarshal(data []byte, v any) error {
	return m.cdc.UnmarshalJSON(data, v.(gogoproto.Message))
}
func (m codecGatewayMarshaler) NewDecoder(r io.Reader) runtime.Decoder {
	return runtime.DecoderFunc(func(v any) error {
		bz, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		return m.Unmarshal(bz, v)
	})
}
func (m codecGatewayMarshaler) NewEncoder(w io.Writer) runtime.Encoder {
	return runtime.EncoderFunc(func(v any) error {
		bz, err := m.Marshal(v)
		if err != nil {
			return err
		}
		_, err = w.Write(bz)
		return err
	})
}

func TestWireGenesisGRPCAndRESTParity(t *testing.T) {
	env := setupEnv(t)

	// 1. Verify gogoproto.HybridResolver finds the exact upstream descriptors
	// required by Cosmos SDK BaseApp GRPCQueryRouter.
	for _, fullName := range []string{
		"cosmos.evm.precisebank.v1.GenesisState",
		"cosmos.evm.precisebank.v1.FractionalBalance",
		"cosmos.evm.precisebank.v1.Query",
		"cosmos.evm.precisebank.v1.Query.Remainder",
		"cosmos.evm.precisebank.v1.Query.FractionalBalance",
	} {
		desc, err := gogoproto.HybridResolver.FindDescriptorByName(protoreflect.FullName(fullName))
		require.NoError(t, err, "HybridResolver must find %s", fullName)
		require.NotNil(t, desc)
	}
	// Direct descriptor check via gogoproto/proto FileDescriptor lookup.
	require.NotEmpty(t, gogoproto.FileDescriptor("cosmos/evm/precisebank/v1/genesis.proto"))
	require.NotEmpty(t, gogoproto.FileDescriptor("cosmos/evm/precisebank/v1/query.proto"))
	require.NotNil(t, gogoproto.MessageType("cosmos.evm.precisebank.v1.GenesisState"))
	require.NotNil(t, gogoproto.MessageType("cosmos.evm.precisebank.v1.QueryRemainderResponse"))
	require.NotNil(t, gogoproto.MessageType("cosmos.evm.precisebank.v1.QueryFractionalBalanceResponse"))

	// 2. Default genesis JSON matches upstream byte-for-byte.
	modBasic := evmbank.NewAppModuleBasic()
	defJSON := modBasic.DefaultGenesis(env.cdc)
	require.JSONEq(t, `{"balances":[],"remainder":"0"}`, string(defJSON))
	require.NoError(t, modBasic.ValidateGenesis(env.cdc, nil, defJSON))

	// 3. Non-empty genesis JSON & protobuf binary round-trip + Init/ExportGenesis.
	addr := testAddr(0x11)
	rawGenJSON := fmt.Sprintf(`{"balances":[{"address":%q,"amount":"250000000"}],"remainder":"750000000"}`, addr.String())
	var decoded types.GenesisState
	env.cdc.MustUnmarshalJSON([]byte(rawGenJSON), &decoded)
	require.NoError(t, decoded.Validate())
	require.Equal(t, "250000000", decoded.Balances[0].Amount.String())
	require.Equal(t, "750000000", decoded.Remainder.String())

	// Protobuf binary round-trip.
	bin, err := decoded.Marshal()
	require.NoError(t, err)
	require.Equal(t, decoded.Size(), len(bin))
	var decodedBin types.GenesisState
	require.NoError(t, decodedBin.Unmarshal(bin))
	require.Equal(t, decoded.Balances, decodedBin.Balances)
	require.True(t, decoded.Remainder.Equal(decodedBin.Remainder))

	// Fund reserve with 1 ubadge and InitGenesis.
	require.NoError(t, env.bk.MintCoins(env.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))
	evmbank.InitGenesis(env.ctx, env.k, env.ak, env.bk, &decoded)
	assertInvariants(t, env, env.ctx)

	// ExportGenesis matches input.
	exp := evmbank.ExportGenesis(env.ctx, env.k)
	require.JSONEq(t, rawGenJSON, string(env.cdc.MustMarshalJSON(exp)))

	// 4. gRPC QueryServer + QueryClient + REST gateway routes:
	//    GET /cosmos/evm/precisebank/v1/remainder
	//    GET /cosmos/evm/precisebank/v1/fractional_balance/{address}
	qSrv := keeper.NewQueryServerImpl(env.k)
	qClient := types.NewQueryClient(directQueryClientConn{srv: qSrv})

	mux := runtime.NewServeMux(runtime.WithMarshalerOption(runtime.MIMEWildcard, codecGatewayMarshaler{cdc: env.cdc}))
	require.NoError(t, types.RegisterQueryHandlerClient(context.Background(), mux, qClient))

	// GET /cosmos/evm/precisebank/v1/remainder
	req := httptest.NewRequest(http.MethodGet, "/cosmos/evm/precisebank/v1/remainder", nil).WithContext(env.ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var remPayload map[string]map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &remPayload))
	require.Equal(t, testExtDenom, remPayload["remainder"]["denom"])
	require.Equal(t, "750000000", remPayload["remainder"]["amount"])

	// GET /cosmos/evm/precisebank/v1/fractional_balance/{address}
	req = httptest.NewRequest(http.MethodGet, "/cosmos/evm/precisebank/v1/fractional_balance/"+addr.String(), nil).WithContext(env.ctx)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var fracPayload map[string]map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &fracPayload))
	require.Equal(t, testExtDenom, fracPayload["fractional_balance"]["denom"])
	require.Equal(t, "250000000", fracPayload["fractional_balance"]["amount"])
}

// ----------------------------------------------------------------------------
// 4. Exhaustive 4-Case Send, Mint, Burn Matrices
// ----------------------------------------------------------------------------

func TestSendExtendedCoinsAllFourCases(t *testing.T) {
	alice := testAddr(0x01)
	bob := testAddr(0x02)

	cases := []struct {
		name             string
		aliceInt         int64
		aliceFrac        int64
		bobInt           int64
		bobFrac          int64
		sendAmt          int64
		wantAliceInt     int64
		wantAliceFrac    int64
		wantBobInt       int64
		wantBobFrac      int64
		wantReserveDelta int64
	}{
		{
			name:             "case1_borrow_and_carry",
			aliceInt:         5,
			aliceFrac:        200_000_000,
			bobInt:           1,
			bobFrac:          800_000_000,
			sendAmt:          2*testFactor + 500_000_000,
			wantAliceInt:     2,
			wantAliceFrac:    700_000_000,
			wantBobInt:       4,
			wantBobFrac:      300_000_000,
			wantReserveDelta: 0,
		},
		{
			name:             "case2_borrow_no_carry",
			aliceInt:         5,
			aliceFrac:        100_000_000,
			bobInt:           1,
			bobFrac:          200_000_000,
			sendAmt:          1*testFactor + 400_000_000,
			wantAliceInt:     3,
			wantAliceFrac:    700_000_000,
			wantBobInt:       2,
			wantBobFrac:      600_000_000,
			wantReserveDelta: 1,
		},
		{
			name:             "case3_no_borrow_carry",
			aliceInt:         5,
			aliceFrac:        900_000_000,
			bobInt:           1,
			bobFrac:          700_000_000,
			sendAmt:          1*testFactor + 500_000_000,
			wantAliceInt:     4,
			wantAliceFrac:    400_000_000,
			wantBobInt:       3,
			wantBobFrac:      200_000_000,
			wantReserveDelta: -1,
		},
		{
			name:             "case4_no_borrow_no_carry",
			aliceInt:         5,
			aliceFrac:        600_000_000,
			bobInt:           1,
			bobFrac:          100_000_000,
			sendAmt:          1*testFactor + 400_000_000,
			wantAliceInt:     4,
			wantAliceFrac:    200_000_000,
			wantBobInt:       2,
			wantBobFrac:      500_000_000,
			wantReserveDelta: 0,
		},
		{
			name:             "exact_zero_out_sender_fractional_deletes_key",
			aliceInt:         3,
			aliceFrac:        400_000_000,
			bobInt:           0,
			bobFrac:          600_000_000,
			sendAmt:          400_000_000,
			wantAliceInt:     3,
			wantAliceFrac:    0,
			wantBobInt:       1,
			wantBobFrac:      0,
			wantReserveDelta: -1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := setupEnv(t)

			// Seed initial balances via MintCoins + SendCoins so reserve is naturally solvent.
			aliceSeed := tc.aliceInt*testFactor + tc.aliceFrac
			bobSeed := tc.bobInt*testFactor + tc.bobFrac
			if aliceSeed > 0 {
				c := sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, aliceSeed))
				require.NoError(t, env.k.MintCoins(env.ctx, "mint", c))
				require.NoError(t, env.k.SendCoinsFromModuleToAccount(env.ctx, "mint", alice, c))
			}
			if bobSeed > 0 {
				c := sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, bobSeed))
				require.NoError(t, env.k.MintCoins(env.ctx, "mint", c))
				require.NoError(t, env.k.SendCoinsFromModuleToAccount(env.ctx, "mint", bob, c))
			}
			assertInvariants(t, env, env.ctx)

			reserveBefore := env.bk.GetBalance(env.ctx, env.ak.GetModuleAddress(types.ModuleName), testIntDenom).Amount

			err := env.k.SendCoins(env.ctx, alice, bob, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, tc.sendAmt)))
			require.NoError(t, err)

			require.Equal(t, tc.wantAliceInt, env.bk.GetBalance(env.ctx, alice, testIntDenom).Amount.Int64())
			require.Equal(t, tc.wantAliceFrac, env.k.GetFractionalBalance(env.ctx, alice).Int64())
			require.Equal(t, tc.wantBobInt, env.bk.GetBalance(env.ctx, bob, testIntDenom).Amount.Int64())
			require.Equal(t, tc.wantBobFrac, env.k.GetFractionalBalance(env.ctx, bob).Int64())

			reserveAfter := env.bk.GetBalance(env.ctx, env.ak.GetModuleAddress(types.ModuleName), testIntDenom).Amount
			require.Equal(t, tc.wantReserveDelta, reserveAfter.Sub(reserveBefore).Int64())
			assertInvariants(t, env, env.ctx)
		})
	}
}

func TestMintAndBurnExtendedCoinsAllFourCases(t *testing.T) {
	// Exercise all 4 mint cases and all 4 burn cases by walking remainder + fractional state.
	env := setupEnv(t)
	evmAddr := env.ak.GetModuleAddress(evmtypes.ModuleName)

	// Mint case 2: no carry, remainder insufficient (rem 0 -> 700M, frac 0 -> 300M, reserve +1).
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 300_000_000))))
	require.Equal(t, int64(300_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(700_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Mint case 1: no carry, remainder sufficient (rem 700M -> 500M, frac 300M -> 500M, reserve +0).
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 200_000_000))))
	require.Equal(t, int64(500_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(500_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Mint case 3: carry, remainder sufficient (mint 500M -> frac 0, rem 0, int 1, reserve -1).
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 500_000_000))))
	require.Equal(t, int64(0), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(0), env.k.GetRemainderAmount(env.ctx).Int64())
	require.Equal(t, int64(1), env.bk.GetBalance(env.ctx, evmAddr, testIntDenom).Amount.Int64())
	assertInvariants(t, env, env.ctx)

	// Seed frac=600M, rem=400M so we can hit Mint case 4 (carry && topup).
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 600_000_000))))
	// Mint case 4: mint 700M (> rem 400M, frac 600M+700M=1.3B carries -> direct int +1, frac 300M, rem 700M).
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 700_000_000))))
	require.Equal(t, int64(300_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(700_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	require.Equal(t, int64(2), env.bk.GetBalance(env.ctx, evmAddr, testIntDenom).Amount.Int64())
	assertInvariants(t, env, env.ctx)

	// Burn case 4: no borrow, no overflow (burn 100M -> frac 200M, rem 800M).
	require.NoError(t, env.k.BurnCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 100_000_000))))
	require.Equal(t, int64(200_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(800_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Burn case 3: no borrow, overflowing rem (burn 200M -> frac 0, rem 0, reserve -1).
	require.NoError(t, env.k.BurnCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 200_000_000))))
	require.Equal(t, int64(0), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(0), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Burn case 2: borrow, no overflow (burn 300M from int=2, frac=0, rem=0 -> int=1, frac=700M, rem=300M, reserve +1).
	require.NoError(t, env.k.BurnCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 300_000_000))))
	require.Equal(t, int64(1), env.bk.GetBalance(env.ctx, evmAddr, testIntDenom).Amount.Int64())
	require.Equal(t, int64(700_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(300_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Burn case 1: borrow AND overflowing rem (burn 800M from int=1, frac=700M, rem=300M -> int=0, frac=900M, rem=100M, reserve +0).
	require.NoError(t, env.k.BurnCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 800_000_000))))
	require.Equal(t, int64(0), env.bk.GetBalance(env.ctx, evmAddr, testIntDenom).Amount.Int64())
	require.Equal(t, int64(900_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(100_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)

	// Insufficient burn fails BEFORE mutating any state (try burning 1.9B when only 0.9B exists).
	err := env.k.BurnCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, testFactor+900_000_000)))
	require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds)
	require.Equal(t, int64(900_000_000), env.k.GetFractionalBalance(env.ctx, evmAddr).Int64())
	require.Equal(t, int64(100_000_000), env.k.GetRemainderAmount(env.ctx).Int64())
	assertInvariants(t, env, env.ctx)
}

// ----------------------------------------------------------------------------
// 5. Hard Reserve Protection, Mixed-Coin Atomicity, Vesting & Virtual Guards
// ----------------------------------------------------------------------------

func TestReserveAndRawExtendedDenomProtection(t *testing.T) {
	env := setupEnv(t)
	alice := testAddr(0x0A)
	bob := testAddr(0x0B)
	reserveAddr := env.ak.GetModuleAddress(types.ModuleName)
	evmAddr := env.ak.GetModuleAddress(evmtypes.ModuleName)

	// Seed Alice with 10 ubadge + 50 uatom.
	require.NoError(t, env.bk.MintCoins(env.ctx, "mint", sdk.NewCoins(
		sdk.NewInt64Coin(testIntDenom, 10),
		sdk.NewInt64Coin("uatom", 50),
	)))
	require.NoError(t, env.bk.SendCoinsFromModuleToAccount(env.ctx, "mint", alice, sdk.NewCoins(
		sdk.NewInt64Coin(testIntDenom, 10),
		sdk.NewInt64Coin("uatom", 50),
	)))

	// 1. BlockedAddr ALWAYS blocks reserve even if x/bank's blocked map is cleared!
	delete(env.bk.blocked, string(reserveAddr))
	require.True(t, env.k.BlockedAddr(reserveAddr))
	env.bk.blocked[string(reserveAddr)] = true

	// 2. Every direct reserve transfer / set / mint / burn is rejected.
	oneExt := sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 500_000_000))
	oneInt := sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))
	require.ErrorIs(t, env.k.SendCoins(env.ctx, alice, reserveAddr, oneExt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoins(env.ctx, reserveAddr, alice, oneInt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoinsFromAccountToModule(env.ctx, alice, types.ModuleName, oneExt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoinsFromModuleToAccount(env.ctx, types.ModuleName, alice, oneInt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoinsFromModuleToModule(env.ctx, types.ModuleName, evmtypes.ModuleName, oneInt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoinsFromModuleToModule(env.ctx, evmtypes.ModuleName, types.ModuleName, oneExt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.UncheckedSetBalance(env.ctx, reserveAddr, sdk.NewInt64Coin(testExtDenom, 100)), sdkerrors.ErrUnauthorized)
	require.Panics(t, func() { _ = env.k.MintCoins(env.ctx, types.ModuleName, oneExt) })
	require.Panics(t, func() { _ = env.k.BurnCoins(env.ctx, types.ModuleName, oneExt) })
	require.Panics(t, func() { _ = env.k.MintCoins(env.ctx, "viewer", oneExt) })
	require.Panics(t, func() { _ = env.k.BurnCoins(env.ctx, "viewer", oneExt) })

	// 3. Virtual transfer guards refuse extended denom and reserve account.
	require.ErrorIs(t, env.k.SendCoinsFromModuleToAccountVirtual(env.ctx, "mint", alice, oneExt), sdkerrors.ErrInvalidCoins)
	require.ErrorIs(t, env.k.SendCoinsFromAccountToModuleVirtual(env.ctx, alice, "mint", oneExt), sdkerrors.ErrInvalidCoins)
	require.ErrorIs(t, env.k.SendCoinsFromModuleToAccountVirtual(env.ctx, types.ModuleName, alice, oneInt), sdkerrors.ErrUnauthorized)
	require.ErrorIs(t, env.k.SendCoinsFromAccountToModuleVirtual(env.ctx, alice, types.ModuleName, oneInt), sdkerrors.ErrUnauthorized)

	// 4. Mixed multi-denom SendCoins (ubadge + abadge + uatom) is strictly atomic:
	// Alice has 10 ubadge + 50 uatom; sending 10 ubadge + 500M abadge + 10 uatom
	// MUST fail and leave BOTH ubadge AND uatom completely untouched!
	mixedOverspend := sdk.NewCoins(
		sdk.NewInt64Coin(testExtDenom, 500_000_000),
		sdk.NewInt64Coin("uatom", 10),
		sdk.NewInt64Coin(testIntDenom, 10),
	)
	require.ErrorIs(t, env.k.SendCoins(env.ctx, alice, bob, mixedOverspend), sdkerrors.ErrInsufficientFunds)
	require.Equal(t, int64(10), env.bk.GetBalance(env.ctx, alice, testIntDenom).Amount.Int64())
	require.Equal(t, int64(50), env.bk.GetBalance(env.ctx, alice, "uatom").Amount.Int64())
	require.True(t, env.bk.GetAllBalances(env.ctx, bob).Empty())
	assertInvariants(t, env, env.ctx)

	// Valid mixed multi-denom send (3 ubadge + 500M abadge + 10 uatom) moves everything atomically.
	mixedValid := sdk.NewCoins(
		sdk.NewInt64Coin(testExtDenom, 500_000_000),
		sdk.NewInt64Coin("uatom", 10),
		sdk.NewInt64Coin(testIntDenom, 3),
	)
	require.NoError(t, env.k.SendCoins(env.ctx, alice, bob, mixedValid))
	require.Equal(t, int64(6*testFactor+500_000_000), env.k.GetBalance(env.ctx, alice, testExtDenom).Amount.Int64())
	require.Equal(t, int64(3*testFactor+500_000_000), env.k.GetBalance(env.ctx, bob, testExtDenom).Amount.Int64())
	require.Equal(t, int64(10), env.bk.GetBalance(env.ctx, bob, "uatom").Amount.Int64())
	assertInvariants(t, env, env.ctx)

	// 5. Self-send with sufficient balance is a conservation-preserving no-op;
	// self-send exceeding spendable fails with ErrInsufficientFunds.
	bobBefore := env.k.GetBalance(env.ctx, bob, testExtDenom).Amount
	require.NoError(t, env.k.SendCoins(env.ctx, bob, bob, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 750_000_000))))
	require.Equal(t, bobBefore.String(), env.k.GetBalance(env.ctx, bob, testExtDenom).Amount.String())
	require.ErrorIs(t, env.k.SendCoins(env.ctx, bob, bob, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, bobBefore.Int64()+1))), sdkerrors.ErrInsufficientFunds)
	assertInvariants(t, env, env.ctx)

	// 6. UncheckedSetBalance on a blocked non-evm address rolls back atomically
	// (no orphaned minted coins left in evm module account!).
	viewerAddr := env.ak.GetModuleAddress("viewer")
	require.True(t, env.k.BlockedAddr(viewerAddr))
	evmBefore := env.k.GetBalance(env.ctx, evmAddr, testExtDenom).Amount
	require.ErrorIs(t, env.k.UncheckedSetBalance(env.ctx, viewerAddr, sdk.NewInt64Coin(testExtDenom, 1_234_567_890)), sdkerrors.ErrUnauthorized)
	require.Equal(t, evmBefore.String(), env.k.GetBalance(env.ctx, evmAddr, testExtDenom).Amount.String(),
		"failed UncheckedSetBalance must not leak minted coins into evm module account")
	assertInvariants(t, env, env.ctx)

	// 7. Vesting/locked ubadge cannot be spent via abadge SendCoins or UncheckedSetBalance.
	env.bk.setLocked(env.ctx, alice, testIntDenom, sdkmath.NewInt(5))
	require.Equal(t, int64(5*testFactor), env.k.LockedCoins(env.ctx, alice).AmountOf(testIntDenom).Int64())
	require.Equal(t, int64(1*testFactor+500_000_000), env.k.SpendableCoin(env.ctx, alice, testExtDenom).Amount.Int64())
	require.ErrorIs(t, env.k.SendCoins(env.ctx, alice, bob, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 1*testFactor+500_000_001))), sdkerrors.ErrInsufficientFunds)
	require.ErrorIs(t, env.k.UncheckedSetBalance(env.ctx, alice, sdk.NewInt64Coin(testExtDenom, 4*testFactor+999_999_999)), sdkerrors.ErrInsufficientFunds)
	assertInvariants(t, env, env.ctx)

	// 8. IsSendEnabledCoin maps abadge -> ubadge send-enabled policy.
	require.True(t, env.k.IsSendEnabledCoin(env.ctx, sdk.NewInt64Coin(testExtDenom, 1)))
	env.bk.sendDisabled[testIntDenom] = true
	require.False(t, env.k.IsSendEnabledCoin(env.ctx, sdk.NewInt64Coin(testExtDenom, 1)))
	require.ErrorIs(t, env.k.IsSendEnabledCoins(env.ctx, sdk.NewInt64Coin(testExtDenom, 1)), banktypes.ErrSendDisabled)
}

// ----------------------------------------------------------------------------
// 6. Crypto-Audit Stateful Property / Fuzz Test (12,000 deterministic ops)
// ----------------------------------------------------------------------------

func TestStatefulPropertyAudit12kOps(t *testing.T) {
	env := setupEnv(t)
	rng := rand.New(rand.NewSource(0x585b17bad9e))

	users := []sdk.AccAddress{
		testAddr(0x21), testAddr(0x22), testAddr(0x23),
		testAddr(0x24), testAddr(0x25), testAddr(0x26),
	}
	modules := []string{evmtypes.ModuleName, "mint"}
	modAddrs := []sdk.AccAddress{
		env.ak.GetModuleAddress(evmtypes.ModuleName),
		env.ak.GetModuleAddress("mint"),
	}
	allAddrs := append(append([]sdk.AccAddress(nil), users...), modAddrs...)

	// Independent reference accounting model (in extended wei units).
	modelBal := make(map[string]int64, len(allAddrs))
	modelLockedInt := make(map[string]int64, len(allAddrs))
	var totalSupplyModel int64

	// Fund users with initial ubadge (and lock part of users[0], users[1]).
	for i, u := range users {
		initInt := int64(20 + i*5)
		c := sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, initInt), sdk.NewInt64Coin("uatom", 100))
		require.NoError(t, env.bk.MintCoins(env.ctx, "mint", c))
		require.NoError(t, env.bk.SendCoinsFromModuleToAccount(env.ctx, "mint", u, c))
		modelBal[string(u)] = initInt * testFactor
		totalSupplyModel += initInt * testFactor
	}
	// Lock 10 ubadge on users[0] and 12 ubadge on users[1].
	env.bk.setLocked(env.ctx, users[0], testIntDenom, sdkmath.NewInt(10))
	modelLockedInt[string(users[0])] = 10
	env.bk.setLocked(env.ctx, users[1], testIntDenom, sdkmath.NewInt(12))
	modelLockedInt[string(users[1])] = 12

	randExtAmt := func() int64 {
		switch rng.Intn(5) {
		case 0:
			return 1 + rng.Int63n(testFactor-1) // pure fractional
		case 1:
			return (1 + rng.Int63n(4)) * testFactor // pure integer
		case 2:
			return (1+rng.Int63n(3))*testFactor + 1 + rng.Int63n(testFactor-1) // mixed
		case 3:
			return testFactor - 1 // boundary max frac
		default:
			return 1 // boundary 1 wei
		}
	}

	const totalOps = 12_000
	for step := 0; step < totalOps; step++ {
		op := rng.Intn(10)
		switch op {
		case 0, 1: // SendCoins (pure abadge) between users (including self-sends)
			from := users[rng.Intn(len(users))]
			to := users[rng.Intn(len(users))]
			amt := randExtAmt()
			spendableBefore := modelBal[string(from)] - modelLockedInt[string(from)]*testFactor
			err := env.k.SendCoins(env.ctx, from, to, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			if amt <= spendableBefore {
				require.NoError(t, err, "step %d", step)
				if !from.Equals(to) {
					modelBal[string(from)] -= amt
					modelBal[string(to)] += amt
				}
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 2: // Mixed multi-denom SendCoins (ubadge + abadge + uatom)
			from := users[rng.Intn(len(users))]
			to := users[rng.Intn(len(users))]
			if from.Equals(to) {
				continue
			}
			intAmt := 1 + rng.Int63n(3)
			extAmt := randExtAmt()
			uatomAmt := int64(1)
			coins := sdk.NewCoins(
				sdk.NewInt64Coin(testExtDenom, extAmt),
				sdk.NewInt64Coin(testIntDenom, intAmt),
				sdk.NewInt64Coin("uatom", uatomAmt),
			)
			hasUatom := env.bk.GetBalance(env.ctx, from, "uatom").Amount.Int64() >= uatomAmt
			intSpendable := env.bk.SpendableCoin(env.ctx, from, testIntDenom).Amount.Int64()
			fromFrac := env.k.GetFractionalBalance(env.ctx, from).Int64()
			afterFirstIntSpendable := intSpendable - intAmt
			extSpendableAfter := afterFirstIntSpendable*testFactor + fromFrac
			err := env.k.SendCoins(env.ctx, from, to, coins)
			if hasUatom && afterFirstIntSpendable >= 0 && extAmt <= extSpendableAfter {
				require.NoError(t, err, "step %d", step)
				delta := intAmt*testFactor + extAmt
				modelBal[string(from)] -= delta
				modelBal[string(to)] += delta
			} else {
				require.Error(t, err, "step %d", step)
			}

		case 3: // MintCoins to module
			mi := rng.Intn(len(modules))
			amt := randExtAmt()
			require.NoError(t, env.k.MintCoins(env.ctx, modules[mi], sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt))), "step %d", step)
			modelBal[string(modAddrs[mi])] += amt
			totalSupplyModel += amt

		case 4: // BurnCoins from module
			mi := rng.Intn(len(modules))
			amt := randExtAmt()
			err := env.k.BurnCoins(env.ctx, modules[mi], sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			if amt <= modelBal[string(modAddrs[mi])] {
				require.NoError(t, err, "step %d", step)
				modelBal[string(modAddrs[mi])] -= amt
				totalSupplyModel -= amt
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 5: // SendCoinsFromModuleToAccount
			mi := rng.Intn(len(modules))
			to := users[rng.Intn(len(users))]
			amt := randExtAmt()
			err := env.k.SendCoinsFromModuleToAccount(env.ctx, modules[mi], to, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			if amt <= modelBal[string(modAddrs[mi])] {
				require.NoError(t, err, "step %d", step)
				modelBal[string(modAddrs[mi])] -= amt
				modelBal[string(to)] += amt
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 6: // SendCoinsFromAccountToModule
			from := users[rng.Intn(len(users))]
			mi := rng.Intn(len(modules))
			amt := randExtAmt()
			spendableBefore := modelBal[string(from)] - modelLockedInt[string(from)]*testFactor
			err := env.k.SendCoinsFromAccountToModule(env.ctx, from, modules[mi], sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			if amt <= spendableBefore {
				require.NoError(t, err, "step %d", step)
				modelBal[string(from)] -= amt
				modelBal[string(modAddrs[mi])] += amt
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 7: // SendCoinsFromModuleToModule
			s := rng.Intn(len(modules))
			r := rng.Intn(len(modules))
			amt := randExtAmt()
			err := env.k.SendCoinsFromModuleToModule(env.ctx, modules[s], modules[r], sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			if amt <= modelBal[string(modAddrs[s])] {
				require.NoError(t, err, "step %d", step)
				if s != r {
					modelBal[string(modAddrs[s])] -= amt
					modelBal[string(modAddrs[r])] += amt
				}
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 8: // UncheckedSetBalance (on users OR evm module account)
			var target sdk.AccAddress
			if rng.Intn(4) == 0 {
				target = modAddrs[0] // evm module account
			} else {
				target = users[rng.Intn(len(users))]
			}
			cur := modelBal[string(target)]
			lockedExt := modelLockedInt[string(target)] * testFactor
			var next int64
			switch rng.Intn(3) {
			case 0:
				next = cur + randExtAmt()
			case 1:
				sub := randExtAmt()
				if cur >= sub {
					next = cur - sub
				} else {
					next = 0
				}
			default:
				next = lockedExt // exact boundary
			}
			err := env.k.UncheckedSetBalance(env.ctx, target, sdk.NewInt64Coin(testExtDenom, next))
			if next >= cur || (cur-next) <= (cur-lockedExt) {
				require.NoError(t, err, "step %d", step)
				totalSupplyModel += next - cur
				modelBal[string(target)] = next
			} else {
				require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds, "step %d", step)
			}

		case 9: // Reverted CacheContext tx (must leave zero state drift)
			cacheCtx, _ := env.ctx.CacheContext()
			amt := randExtAmt()
			_ = env.k.MintCoins(cacheCtx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			_ = env.k.SendCoinsFromModuleToAccount(cacheCtx, evmtypes.ModuleName, users[0], sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, amt)))
			// Deliberately discard cacheCtx without writing!
		}

		// Assert full crypto invariants AFTER EVERY SINGLE OPERATION!
		assertInvariants(t, env, env.ctx)

		var sumAll int64
		for _, addr := range allAddrs {
			got := env.k.GetBalance(env.ctx, addr, testExtDenom).Amount.Int64()
			require.Equal(t, modelBal[string(addr)], got, "step %d: balance drift for %s", step, addr)
			require.GreaterOrEqual(t, env.bk.GetBalance(env.ctx, addr, testIntDenom).Amount.Int64(), modelLockedInt[string(addr)],
				"step %d: locked balance breached for %s", step, addr)
			sumAll += got
		}
		require.Equal(t, totalSupplyModel, sumAll, "step %d: global supply conservation violated", step)

		// Verify effective extended supply formula matches bankSupply(ubadge) - reserve + fracSum.
		reserveInt := env.bk.GetBalance(env.ctx, env.ak.GetModuleAddress(types.ModuleName), testIntDenom).Amount
		bankIntSupply := env.bk.GetSupply(env.ctx, testIntDenom).Amount
		fracSum := env.k.GetTotalSumFractionalBalances(env.ctx)
		effectiveSupply := bankIntSupply.Sub(reserveInt).MulRaw(testFactor).Add(fracSum)
		require.Equal(t, totalSupplyModel, effectiveSupply.Int64(), "step %d: effective bank supply mismatch", step)
	}

	// Deterministic ExportGenesis ordering check at end of 12,000-op run.
	exported := evmbank.ExportGenesis(env.ctx, env.k)
	require.NoError(t, exported.Validate())
	rawKeys := make([]string, len(exported.Balances))
	for i, b := range exported.Balances {
		rawKeys[i] = string(sdk.MustAccAddressFromBech32(b.Address))
	}
	require.True(t, sort.StringsAreSorted(rawKeys), "exported fractional balances must be strictly sorted by address bytes")
}

// ----------------------------------------------------------------------------
// 7. Audit Hardening Tests: SendRestriction, Virtual Unsorted Guard, Nil/Empty
//    Guards, 2-Op Mint/Burn Atomic Rollback, and O(1) Snapshot Stack Depth
// ----------------------------------------------------------------------------

func TestSendRestrictionFnBlocksReserveAndRawExtendedDenom(t *testing.T) {
	env := setupEnv(t)
	alice := testAddr(0x51)
	bob := testAddr(0x52)
	reserveAddr := env.ak.GetModuleAddress(types.ModuleName)

	// Fund Alice with 5 ubadge and reserve with 1 ubadge (direct mint bypasses SendCoins).
	require.NoError(t, env.bk.MintCoins(env.ctx, "mint", sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 5))))
	require.NoError(t, env.bk.SendCoinsFromModuleToAccount(env.ctx, "mint", alice, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 5))))
	require.NoError(t, env.bk.MintCoins(env.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))

	// Direct x/bank SendCoins to or from reserve MUST fail (unauthorized).
	err := env.bk.SendCoins(env.ctx, alice, reserveAddr, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1)))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	err = env.bk.SendCoins(env.ctx, reserveAddr, alice, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1)))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	err = env.bk.SendCoinsFromAccountToModule(env.ctx, alice, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1)))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)
	err = env.bk.SendCoinsFromModuleToModule(env.ctx, "mint", types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1)))
	require.ErrorIs(t, err, sdkerrors.ErrUnauthorized)

	// Direct SendRestrictionFn unconditionally rejects raw extended denom (even unsorted).
	unsorted := sdk.Coins{
		sdk.NewInt64Coin(testIntDenom, 1),
		sdk.NewInt64Coin(testExtDenom, 1),
	}
	_, err = env.k.SendRestrictionFn(env.ctx, alice, bob, unsorted)
	require.ErrorIs(t, err, sdkerrors.ErrInvalidCoins)

	// Normal x/evmbank fractional send (which internally borrows from Alice into reserve) succeeds!
	// Drain the manually seeded reserve first so invariants hold cleanly.
	require.NoError(t, env.bk.BurnCoins(env.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))
	require.NoError(t, env.k.SendCoins(env.ctx, alice, bob, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 500_000_000))))
	assertInvariants(t, env, env.ctx)
}

func TestVirtualSendRejectsUnsortedExtendedDenom(t *testing.T) {
	env := setupEnv(t)
	alice := testAddr(0x55)

	// Unsorted coins: "ubadge" before "abadge" would evade binary search in AmountOf
	// if amt.IsValid() were not checked first.
	unsorted := sdk.Coins{
		sdk.NewInt64Coin(testIntDenom, 1),
		sdk.NewInt64Coin(testExtDenom, 1),
	}
	require.False(t, unsorted.IsValid())

	require.ErrorIs(t, env.k.SendCoinsFromModuleToAccountVirtual(env.ctx, "mint", alice, unsorted), sdkerrors.ErrInvalidCoins)
	require.ErrorIs(t, env.k.SendCoinsFromAccountToModuleVirtual(env.ctx, alice, "mint", unsorted), sdkerrors.ErrInvalidCoins)
}

func TestInputNilEmptyAndStrictGenesisGuards(t *testing.T) {
	env := setupEnv(t)
	alice := testAddr(0x61)
	reserveAddr := env.ak.GetModuleAddress(types.ModuleName)

	// UncheckedSetBalance nil/negative/empty guards return error (no panic).
	require.ErrorIs(t, env.k.UncheckedSetBalance(env.ctx, nil, sdk.NewInt64Coin(testExtDenom, 1)), sdkerrors.ErrInvalidAddress)
	require.Error(t, env.k.UncheckedSetBalance(env.ctx, alice, sdk.Coin{Denom: testExtDenom}))
	require.Error(t, env.k.UncheckedSetBalance(env.ctx, alice, sdk.Coin{Denom: testExtDenom, Amount: sdkmath.NewInt(-1)}))

	// IsSendEnabledCoin must never panic on nil or negative coin amount.
	require.NotPanics(t, func() {
		require.True(t, env.k.IsSendEnabledCoin(env.ctx, sdk.Coin{Denom: testExtDenom}))
		require.True(t, env.k.IsSendEnabledCoin(env.ctx, sdk.Coin{Denom: testExtDenom, Amount: sdkmath.NewInt(-5)}))
	})

	// SendCoins rejects empty sender/recipient with ErrInvalidAddress.
	require.ErrorIs(t, env.k.SendCoins(env.ctx, nil, alice, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 1))), sdkerrors.ErrInvalidAddress)
	require.ErrorIs(t, env.k.SendCoins(env.ctx, alice, nil, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 1))), sdkerrors.ErrInvalidAddress)

	// Get/Delete fractional balance handle empty address safely.
	require.True(t, env.k.GetFractionalBalance(env.ctx, nil).IsZero())
	require.NotPanics(t, func() { env.k.DeleteFractionalBalance(env.ctx, nil) })

	// SetFractionalBalance panics on reserve address or nil Int; SetRemainderAmount panics on nil Int.
	require.Panics(t, func() { env.k.SetFractionalBalance(env.ctx, reserveAddr, sdkmath.NewInt(1)) })
	require.Panics(t, func() { env.k.SetFractionalBalance(env.ctx, alice, sdkmath.Int{}) })
	require.Panics(t, func() { env.k.SetRemainderAmount(env.ctx, sdkmath.Int{}) })

	// Strict InitGenesis checks:
	// 1. Nil genesis panics.
	require.Panics(t, func() { evmbank.InitGenesis(env.ctx, env.k, env.ak, env.bk, nil) })
	// 2. Empty default genesis with non-zero reserve panics (strict solvency!).
	require.NoError(t, env.bk.MintCoins(env.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))
	require.Panics(t, func() { evmbank.InitGenesis(env.ctx, env.k, env.ak, env.bk, types.DefaultGenesisState()) })
	// 3. Reserve address in genesis balances panics.
	badGen := types.NewGenesisState(
		types.FractionalBalances{types.NewFractionalBalance(reserveAddr.String(), sdkmath.NewInt(500_000_000))},
		sdkmath.NewInt(500_000_000),
	)
	require.Panics(t, func() { evmbank.InitGenesis(env.ctx, env.k, env.ak, env.bk, badGen) })
}

func TestMintAndBurnTwoOpAtomicRollbackAndInsolvencyPanic(t *testing.T) {
	// 1. MintCoins 2-op atomic rollback: intMint > 0 && !carry && needReserveTopup.
	// First bank op mints intMint to evm; second bank op mints 1 to reserve (fails).
	// CacheContext MUST roll back the first mint so evm balance and reserve stay untouched!
	env := setupEnv(t)
	evmAddr := env.ak.GetModuleAddress(evmtypes.ModuleName)
	env.bk.failNextMint = true
	env.bk.failMintCount = 2 // let 1st mint succeed, fail 2nd (reserve top-up)
	err := env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 2*testFactor+300_000_000)))
	require.Error(t, err)
	require.True(t, env.bk.GetBalance(env.ctx, evmAddr, testIntDenom).Amount.IsZero(),
		"1st integer mint must be rolled back when 2nd reserve mint fails")
	assertInvariants(t, env, env.ctx)

	// 2. MintCoins Case 3 reserve insolvency panics loudly.
	require.NoError(t, env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 600_000_000))))
	// Corrupt reserve by burning its 1 ubadge directly.
	require.NoError(t, env.bk.BurnCoins(env.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))
	// Now frac=600M, rem=400M; minting 400M hits Case 3 (carry && !needReserveTopup) and must panic!
	require.Panics(t, func() {
		_ = env.k.MintCoins(env.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 400_000_000)))
	})

	// 3. BurnCoins Case 3 reserve insolvency panics loudly.
	env2 := setupEnv(t)
	require.NoError(t, env2.k.MintCoins(env2.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 2*testFactor+300_000_000))))
	// frac=300M, rem=700M, reserve=1. Corrupt reserve to 0.
	require.NoError(t, env2.bk.BurnCoins(env2.ctx, types.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testIntDenom, 1))))
	// Burning 300M hits Case 3 (!needsBorrow && overflowingRem) -> reserve burn fails -> must panic!
	require.Panics(t, func() {
		_ = env2.k.BurnCoins(env2.ctx, evmtypes.ModuleName, sdk.NewCoins(sdk.NewInt64Coin(testExtDenom, 300_000_000)))
	})
}

func TestUncheckedSetBalanceSnapshotDepthIsO1(t *testing.T) {
	env := setupEnv(t)

	// Wrap the real MultiStore inside cosmos/evm's snapshotmulti.Store,
	// replicating EVM StateDB.Commit execution.
	keys := map[string]storetypes.StoreKey{
		env.storeKey.Name(): env.storeKey,
		env.bankKey.Name():  env.bankKey,
	}
	snapStore := snapshotmulti.NewStore(env.ctx.MultiStore().CacheMultiStore(), keys)
	snapCtx := env.ctx.WithMultiStore(snapStore)

	outerSnap := snapStore.Snapshot()
	depthAfterOuter := snapStore.LatestVersion()

	const numAccounts = 2000
	for i := 0; i < numAccounts; i++ {
		addr := make([]byte, 20)
		addr[0] = 0xAA
		addr[18] = byte(i >> 8)
		addr[19] = byte(i)
		amt := int64(i%5)*testFactor + int64(i+1)
		require.NoError(t, env.k.UncheckedSetBalance(snapCtx, sdk.AccAddress(addr), sdk.NewInt64Coin(testExtDenom, amt)))
	}

	// Snapshot stack depth MUST stay O(1) — zero extra Snapshot() frames pushed!
	require.Equal(t, depthAfterOuter, snapStore.LatestVersion(),
		"UncheckedSetBalance must not push snapshotmulti.Store frames (O(N^2) regression)")
	assertInvariants(t, env, snapCtx)

	// Reverting the outer EVM snapshot MUST cleanly roll back all 2,000 mutations!
	snapStore.RevertToSnapshot(outerSnap)
	assertInvariants(t, env, snapCtx)
	require.True(t, env.k.GetTotalSumFractionalBalances(snapCtx).IsZero())
	require.True(t, env.k.GetRemainderAmount(snapCtx).IsZero())
	require.True(t, env.bk.GetSupply(snapCtx, testIntDenom).Amount.IsZero())
}
