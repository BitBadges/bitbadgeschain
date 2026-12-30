package tokenization

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/codec/address"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	accountkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	distributionkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app/params"
	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// diffMockSendManagerKeeper satisfies the SendManagerKeeper dependency for fast,
// deterministic in-package differential testing with direct KVStore visibility.
type diffMockSendManagerKeeper struct {
	bankKeeper bankkeeper.Keeper
}

func (m *diffMockSendManagerKeeper) SendCoinWithAliasRouting(ctx sdk.Context, fromAddressAcc sdk.AccAddress, toAddressAcc sdk.AccAddress, coin *sdk.Coin) error {
	return m.bankKeeper.SendCoins(ctx, fromAddressAcc, toAddressAcc, sdk.NewCoins(*coin))
}

func (m *diffMockSendManagerKeeper) SendCoinsWithAliasRouting(ctx sdk.Context, fromAddressAcc sdk.AccAddress, toAddressAcc sdk.AccAddress, coins sdk.Coins) error {
	return m.bankKeeper.SendCoins(ctx, fromAddressAcc, toAddressAcc, coins)
}

func (m *diffMockSendManagerKeeper) FundCommunityPoolWithAliasRouting(ctx sdk.Context, fromAddressAcc sdk.AccAddress, coins sdk.Coins) error {
	return nil
}

func (m *diffMockSendManagerKeeper) GetBalanceWithAliasRouting(ctx sdk.Context, address sdk.AccAddress, denom string) (sdk.Coin, error) {
	return m.bankKeeper.GetBalance(ctx, address, denom), nil
}

func (m *diffMockSendManagerKeeper) IsICS20Compatible(ctx sdk.Context, denom string) bool {
	return true
}

func (m *diffMockSendManagerKeeper) StandardName(ctx sdk.Context, denom string) string {
	return "x/bank"
}

func (m *diffMockSendManagerKeeper) SendCoinsFromModuleToAccountWithAliasRouting(ctx sdk.Context, moduleName string, toAddressAcc sdk.AccAddress, coins sdk.Coins) error {
	return m.bankKeeper.SendCoinsFromModuleToAccount(ctx, moduleName, toAddressAcc, coins)
}

func (m *diffMockSendManagerKeeper) SendCoinsFromAccountToModuleWithAliasRouting(ctx sdk.Context, fromAddressAcc sdk.AccAddress, moduleName string, coins sdk.Coins) error {
	return m.bankKeeper.SendCoinsFromAccountToModule(ctx, fromAddressAcc, moduleName, coins)
}

func (m *diffMockSendManagerKeeper) SpendFromCommunityPoolWithAliasRouting(ctx sdk.Context, toAddressAcc sdk.AccAddress, coins sdk.Coins) error {
	return m.bankKeeper.SendCoinsFromModuleToAccount(ctx, "distribution", toAddressAcc, coins)
}

var (
	diffBaseOnce     sync.Once
	diffBaseKeeper   tokenizationkeeper.Keeper
	diffBaseCtx      sdk.Context
	diffBaseStoreKey *storetypes.KVStoreKey
)

var diffFixedBlockTime = time.UnixMilli(1735689600123).UTC()

func initDiffBase(t testing.TB) {
	diffBaseOnce.Do(func() {
		params.InitSDKConfigWithoutSeal()

		storeKey := storetypes.NewKVStoreKey(tokenizationtypes.StoreKey)
		memStoreKey := storetypes.NewMemoryStoreKey(tokenizationtypes.MemStoreKey)
		transientStoreKey := customhookstypes.TransientStoreKey

		db := dbm.NewMemDB()
		stateStore := store.NewCommitMultiStore(db, log.NewNopLogger())
		stateStore.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
		stateStore.MountStoreWithDB(memStoreKey, storetypes.StoreTypeMemory, nil)
		stateStore.MountStoreWithDB(transientStoreKey, storetypes.StoreTypeTransient, db)
		if err := stateStore.LoadLatestVersion(); err != nil {
			panic(err)
		}

		registry := codectypes.NewInterfaceRegistry()
		authtypes.RegisterInterfaces(registry)
		appCodec := codec.NewProtoCodec(registry)

		bech32Codec := address.NewBech32Codec("bb")
		authorityAddr := authtypes.NewModuleAddress(govtypes.ModuleName)
		authorityStr, err := bech32Codec.BytesToString(authorityAddr)
		if err != nil {
			panic(err)
		}

		ak := accountkeeper.NewAccountKeeper(
			appCodec,
			runtime.NewKVStoreService(storeKey),
			func() sdk.AccountI { return &authtypes.BaseAccount{} },
			map[string][]string{},
			bech32Codec,
			"bb",
			authorityStr,
		)
		bk := bankkeeper.NewBaseKeeper(
			appCodec,
			runtime.NewKVStoreService(storeKey),
			ak,
			map[string]bool{},
			authorityStr,
			log.NewNopLogger(),
		)
		dk := distributionkeeper.Keeper{}
		smk := &diffMockSendManagerKeeper{bankKeeper: bk}

		k := tokenizationkeeper.NewKeeper(
			appCodec,
			runtime.NewKVStoreService(storeKey),
			log.NewNopLogger(),
			authorityStr,
			bk,
			ak,
			dk,
			smk,
			nil,
		)

		ctx := sdk.NewContext(stateStore, cmtproto.Header{
			Height: 100,
			Time:   diffFixedBlockTime,
		}, false, log.NewNopLogger())

		if err := k.SetParams(ctx, tokenizationtypes.DefaultParams()); err != nil {
			panic(err)
		}
		k.SetNextCollectionId(ctx, sdkmath.NewUint(1))
		k.SetNextDynamicStoreId(ctx, sdkmath.NewUint(1))
		k.SetPort(ctx, tokenizationtypes.PortID)

		diffBaseKeeper = k
		diffBaseCtx = ctx
		diffBaseStoreKey = storeKey
	})
}

type diffEnv struct {
	keeper     *tokenizationkeeper.Keeper
	ctx        sdk.Context
	storeKey   *storetypes.KVStoreKey
	precompile *Precompile
	msgServer  tokenizationtypes.MsgServer
}

func newDiffEnv(t testing.TB) *diffEnv {
	initDiffBase(t)
	k := diffBaseKeeper
	ctx, _ := diffBaseCtx.CacheContext()
	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithEventManager(sdk.NewEventManager()).
		WithBlockHeight(100).
		WithBlockTime(diffFixedBlockTime)
	return &diffEnv{
		keeper:     &k,
		ctx:        ctx,
		storeKey:   diffBaseStoreKey,
		precompile: NewPrecompile(&k, nil),
		msgServer:  tokenizationkeeper.NewMsgServerImpl(&k),
	}
}

type kvEntry struct {
	key []byte
	val []byte
}

// snapshotKVStore captures every key-value pair in the tokenization KVStore in deterministic order.
func snapshotKVStore(ctx sdk.Context, key *storetypes.KVStoreKey) ([]kvEntry, [32]byte) {
	kv := ctx.KVStore(key)
	iter := kv.Iterator(nil, nil)
	defer iter.Close()

	var entries []kvEntry
	h := sha256.New()
	var lenBuf [8]byte
	for ; iter.Valid(); iter.Next() {
		k := append([]byte(nil), iter.Key()...)
		v := append([]byte(nil), iter.Value()...)
		entries = append(entries, kvEntry{key: k, val: v})
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(k)))
		h.Write(lenBuf[:])
		h.Write(k)
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(v)))
		h.Write(lenBuf[:])
		h.Write(v)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return entries, sum
}

func assertKVStoreEqual(t testing.TB, label string, ctxA, ctxB sdk.Context, key *storetypes.KVStoreKey) {
	t.Helper()
	entriesA, hashA := snapshotKVStore(ctxA, key)
	entriesB, hashB := snapshotKVStore(ctxB, key)
	if hashA == hashB {
		return
	}
	minLen := len(entriesA)
	if len(entriesB) < minLen {
		minLen = len(entriesB)
	}
	for i := 0; i < minLen; i++ {
		if !bytes.Equal(entriesA[i].key, entriesB[i].key) || !bytes.Equal(entriesA[i].val, entriesB[i].val) {
			t.Fatalf("%s: KVStore diverged at entry %d: A=(key=%x, valLen=%d) B=(key=%x, valLen=%d)",
				label, i, entriesA[i].key, len(entriesA[i].val), entriesB[i].key, len(entriesB[i].val))
		}
	}
	t.Fatalf("%s: KVStore entry count diverged: len(A)=%d != len(B)=%d", label, len(entriesA), len(entriesB))
}

func assertKVSnapshotUnchanged(t testing.TB, label string, before []kvEntry, beforeHash [32]byte, ctx sdk.Context, key *storetypes.KVStoreKey) {
	t.Helper()
	after, afterHash := snapshotKVStore(ctx, key)
	if beforeHash == afterHash {
		return
	}
	t.Fatalf("%s: unexpected KVStore mutation (before=%d entries, after=%d entries)", label, len(before), len(after))
}

func newPrecompileContract(caller common.Address, input []byte, gas uint64) *vm.Contract {
	addr := common.HexToAddress(TokenizationPrecompileAddress)
	c := vm.NewContract(caller, addr, uint256.NewInt(0), gas, nil)
	c.Input = input
	return c
}

func packJSONCall(t testing.TB, p *Precompile, methodName string, payload interface{}) ([]byte, abi.Method) {
	t.Helper()
	m, ok := p.ABI.Methods[methodName]
	require.True(t, ok, "method %s must exist in ABI", methodName)
	var jsonStr string
	switch v := payload.(type) {
	case string:
		jsonStr = v
	case proto.Message:
		bz, err := tokenizationtypes.ModuleCdc.MarshalJSON(v)
		require.NoError(t, err)
		jsonStr = string(bz)
	default:
		bz, err := json.Marshal(v)
		require.NoError(t, err)
		jsonStr = string(bz)
	}
	packed, err := m.Inputs.Pack(jsonStr)
	require.NoError(t, err)
	return append(append([]byte(nil), m.ID...), packed...), m
}

// executePrecompileMetered invokes Execute on an atomic context with a finite gas meter
// that mirrors EVM precompile execution semantics (out-of-gas panic -> error + rollback,
// application error -> rollback, success -> commit).
func executePrecompileMetered(ctx sdk.Context, p *Precompile, caller common.Address, input []byte, gas uint64, readOnly bool) (res []byte, err error) {
	reqGas := p.RequiredGas(input)
	if gas < reqGas {
		return nil, vm.ErrOutOfGas
	}
	remaining := gas - reqGas
	contract := newPrecompileContract(caller, input, remaining)

	cacheCtx, writeCache := ctx.CacheContext()
	execCtx := cacheCtx.WithGasMeter(storetypes.NewGasMeter(remaining)).WithEventManager(sdk.NewEventManager())

	defer func() {
		if r := recover(); r != nil {
			switch r.(type) {
			case storetypes.ErrorOutOfGas, storetypes.ErrorGasOverflow:
				res = nil
				err = vm.ErrOutOfGas
			default:
				panic(r)
			}
		}
	}()

	res, err = p.Execute(execCtx, contract, readOnly)
	if err != nil {
		return nil, err
	}
	writeCache()
	ctx.EventManager().EmitEvents(execCtx.EventManager().Events())
	return res, nil
}

// seedRichState sets up a collection with DefaultBalances (including default approvals whose
// versions initialize lazily on first mutating access), active balances, address list, and
// dynamic store so every mutating and read-only method can be exercised meaningfully.
func seedRichState(t testing.TB, env *diffEnv, aliceEVM, bobEVM common.Address) (sdkmath.Uint, sdkmath.Uint) {
	t.Helper()
	alice := sdk.AccAddress(aliceEVM.Bytes()).String()
	bob := sdk.AccAddress(bobEVM.Bytes()).String()
	full := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneToTen := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}

	resp, err := env.msgServer.UniversalUpdateCollection(env.ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                     alice,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               oneToTen,
		UpdateManager:               true,
		Manager:                     alice,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "https://example.com/c1", CustomData: "init"},
		UpdateCustomData:            true,
		CustomData:                  "init-custom",
		UpdateStandards:             true,
		Standards:                   []string{"ERC1155"},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances: []*tokenizationtypes.Balance{},
			IncomingApprovals: []*tokenizationtypes.UserIncomingApproval{
				{
					ApprovalId:        "default-in",
					FromListId:        "All",
					InitiatedByListId: "All",
					TransferTimes:     full,
					TokenIds:          oneToTen,
					OwnershipTimes:    full,
					ApprovalCriteria:  &tokenizationtypes.IncomingApprovalCriteria{},
				},
			},
			OutgoingApprovals: []*tokenizationtypes.UserOutgoingApproval{
				{
					ApprovalId:        "default-out",
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     full,
					TokenIds:          oneToTen,
					OwnershipTimes:    full,
					ApprovalCriteria:  &tokenizationtypes.OutgoingApprovalCriteria{},
				},
			},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint-all",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     full,
				TokenIds:          oneToTen,
				OwnershipTimes:    full,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				ApprovalId:        "transfer-all",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     full,
				TokenIds:          oneToTen,
				OwnershipTimes:    full,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: false,
					OverridesToIncomingApprovals:   false,
				},
			},
		},
		AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
			{
				Denom: "lpone",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: full},
					},
				},
				Symbol:     "LPONE",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "lpone", IsDefaultDisplay: true}},
			},
		},
	})
	require.NoError(t, err)
	colID := resp.CollectionId

	// Mint 500 tokens to Alice.
	_, err = env.msgServer.TransferTokens(env.ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        tokenizationtypes.MintAddress,
				ToAddresses: []string{alice},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(500), TokenIds: oneToTen, OwnershipTimes: full},
				},
			},
		},
	})
	require.NoError(t, err)

	// Create address list & dynamic store.
	_, err = env.msgServer.CreateAddressLists(env.ctx, &tokenizationtypes.MsgCreateAddressLists{
		Creator: alice,
		AddressLists: []*tokenizationtypes.AddressListInput{
			{ListId: "seedlist", Addresses: []string{alice, bob}, Whitelist: true, Uri: "https://example.com/list"},
		},
	})
	require.NoError(t, err)

	dsResp, err := env.msgServer.CreateDynamicStore(env.ctx, &tokenizationtypes.MsgCreateDynamicStore{
		Creator:      alice,
		DefaultValue: false,
		Uri:          "https://example.com/ds",
		CustomData:   "ds-init",
	})
	require.NoError(t, err)

	return colID, dsResp.StoreId
}

// TestStaticCallImmutabilityAllMethods exhaustively verifies EVERY SINGLE ABI method on
// 0x...1001:
//  1. Every ABI method's stateMutability matches IsTransaction().
//  2. Every mutating method rejects cleanly under readOnly == true (STATICCALL) with
//     ZERO KVStore mutations and ZERO emitted events.
//  3. Every query and pure helper method executes with ZERO KVStore mutations (including
//     zero lazy DefaultBalances/approval-version persistence) and ZERO emitted events under
//     both STATICCALL (readOnly == true) and CALL (readOnly == false).
func TestStaticCallImmutabilityAllMethods(t *testing.T) {
	env := newDiffEnv(t)
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bobEVM := common.HexToAddress("0x2222222222222222222222222222222222222222")
	freshEVM := common.HexToAddress("0x3333333333333333333333333333333333333333")
	aliceBech32 := sdk.AccAddress(aliceEVM.Bytes()).String()
	bobBech32 := sdk.AccAddress(bobEVM.Bytes()).String()
	freshBech32 := sdk.AccAddress(freshEVM.Bytes()).String()

	colID, storeID := seedRichState(t, env, aliceEVM, bobEVM)

	// 1. Verify ABI stateMutability <-> IsTransaction classification for ALL methods.
	var txMethods, viewMethods []string
	for name, m := range env.precompile.ABI.Methods {
		isTx := env.precompile.IsTransaction(&m)
		if m.IsConstant() {
			require.False(t, isTx, "view/pure ABI method %s must NOT be classified as transaction", name)
			viewMethods = append(viewMethods, name)
		} else {
			require.True(t, isTx, "mutating ABI method %s MUST be classified as transaction", name)
			txMethods = append(txMethods, name)
		}
	}
	sort.Strings(txMethods)
	sort.Strings(viewMethods)
	require.Len(t, txMethods, 26, "expected all 26 mutating methods in ABI")
	require.Len(t, viewMethods, 26, "expected all 26 view/pure methods in ABI")

	// Build valid payloads for every single mutating method so they would succeed if readOnly were ignored.
	type batchTuple struct {
		MessageType string `abi:"messageType"`
		MsgJson     string `abi:"msgJson"`
	}
	mutatingInputs := map[string][]byte{}
	mutatingPayloads := map[string]string{
		TransferTokensMethod: fmt.Sprintf(
			`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"1","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}]}]}`,
			colID, aliceBech32, bobBech32),
		SetIncomingApprovalMethod: fmt.Sprintf(
			`{"collectionId":%q,"approval":{"approvalId":"in1","fromListId":"All","initiatedByListId":"All","transferTimes":[{"start":"1","end":"100"}],"tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}],"approvalCriteria":{}}}`,
			colID),
		SetOutgoingApprovalMethod: fmt.Sprintf(
			`{"collectionId":%q,"approval":{"approvalId":"out1","toListId":"All","initiatedByListId":"All","transferTimes":[{"start":"1","end":"100"}],"tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}],"approvalCriteria":{}}}`,
			colID),
		CreateCollectionMethod: `{"validTokenIds":[{"start":"1","end":"5"}],"collectionPermissions":{},"manager":` + fmt.Sprintf("%q", aliceBech32) + `,"collectionMetadata":{"uri":"https://x"}}`,
		UpdateCollectionMethod: fmt.Sprintf(
			`{"collectionId":%q,"validTokenIds":[{"start":"1","end":"10"}],"collectionPermissions":{},"manager":%q,"collectionMetadata":{"uri":"https://y"}}`,
			colID, aliceBech32),
		DeleteCollectionMethod:   fmt.Sprintf(`{"collectionId":%q}`, colID),
		CreateAddressListsMethod: `{"addressLists":[{"listId":"staticlist","addresses":[` + fmt.Sprintf("%q", bobBech32) + `],"whitelist":true}]}`,
		UpdateUserApprovalsMethod: fmt.Sprintf(
			`{"collectionId":%q,"updateIncomingApprovals":true,"incomingApprovals":[]}`, colID),
		DeleteIncomingApprovalMethod: fmt.Sprintf(`{"collectionId":%q,"approvalId":"default-in"}`, colID),
		DeleteOutgoingApprovalMethod: fmt.Sprintf(`{"collectionId":%q,"approvalId":"default-out"}`, colID),
		PurgeApprovalsMethod: fmt.Sprintf(
			`{"collectionId":%q,"approverAddress":%q,"approvalsToPurge":[{"approvalId":"default-in","approvalLevel":"incoming"}]}`, colID, aliceBech32),
		CreateDynamicStoreMethod: `{"defaultValue":true,"uri":"https://ds2"}`,
		UpdateDynamicStoreMethod: fmt.Sprintf(`{"storeId":%q,"defaultValue":true,"updateDefaultValue":true}`, storeID),
		DeleteDynamicStoreMethod: fmt.Sprintf(`{"storeId":%q}`, storeID),
		SetDynamicStoreValueMethod: fmt.Sprintf(
			`{"storeId":%q,"address":%q,"value":true}`, storeID, bobBech32),
		SetValidTokenIdsMethod: fmt.Sprintf(
			`{"collectionId":%q,"validTokenIds":[{"start":"1","end":"20"}]}`, colID),
		SetManagerMethod: fmt.Sprintf(`{"collectionId":%q,"manager":%q}`, colID, bobBech32),
		SetCollectionMetadataMethod: fmt.Sprintf(
			`{"collectionId":%q,"collectionMetadata":{"uri":"https://new"}}`, colID),
		SetTokenMetadataMethod: fmt.Sprintf(
			`{"collectionId":%q,"tokenMetadata":[{"uri":"https://t","tokenIds":[{"start":"1","end":"1"}]}]}`, colID),
		SetCustomDataMethod: fmt.Sprintf(`{"collectionId":%q,"customData":"mutated"}`, colID),
		SetStandardsMethod:  fmt.Sprintf(`{"collectionId":%q,"standards":["ERC721"]}`, colID),
		SetCollectionApprovalsMethod: fmt.Sprintf(
			`{"collectionId":%q,"collectionApprovals":[]}`, colID),
		SetIsArchivedMethod: fmt.Sprintf(`{"collectionId":%q,"isArchived":true}`, colID),
		CastVoteMethod: fmt.Sprintf(
			`{"collectionId":%q,"approverAddress":%q,"approvalLevel":"collection","approvalId":"mint-all","proposalId":"p1","vote":true}`, colID, aliceBech32),
		UniversalUpdateCollectionMethod: fmt.Sprintf(
			`{"collectionId":%q,"updateCustomData":true,"customData":"mutated"}`, colID),
	}

	for name, jsonPayload := range mutatingPayloads {
		in, _ := packJSONCall(t, env.precompile, name, jsonPayload)
		mutatingInputs[name] = in
	}
	batchInput, err := env.precompile.ABI.Pack(ExecuteMultipleMethod, []batchTuple{
		{MessageType: SetCustomDataMethod, MsgJson: fmt.Sprintf(`{"collectionId":%q,"customData":"batch-mut"}`, colID)},
	})
	require.NoError(t, err)
	mutatingInputs[ExecuteMultipleMethod] = batchInput

	// 2. Assert EVERY SINGLE mutating method is rejected under readOnly == true with ZERO KV writes and ZERO events.
	for _, name := range txMethods {
		input, ok := mutatingInputs[name]
		require.True(t, ok, "missing staticcall test input for mutating method %s", name)

		env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())
		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)

		c := newPrecompileContract(aliceEVM, input, 5_000_000)
		out, execErr := env.precompile.Execute(env.ctx, c, true)
		require.Error(t, execErr, "STATICCALL must reject mutating method %s", name)
		require.ErrorIs(t, execErr, vm.ErrWriteProtection, "STATICCALL on %s must return ErrWriteProtection", name)
		require.Nil(t, out)
		assertKVSnapshotUnchanged(t, "STATICCALL "+name, beforeEntries, beforeHash, env.ctx, env.storeKey)
		require.Empty(t, env.ctx.EventManager().Events(), "STATICCALL %s must emit zero events", name)
	}

	// 3. Build inputs for EVERY SINGLE query & pure helper method (targeting freshEVM where applicable
	// to catch any lazy DefaultBalances/approval-version persistence!).
	viewInputs := map[string][]byte{}
	jsonQueries := map[string]string{
		GetCollectionMethod:                   fmt.Sprintf(`{"collectionId":%q}`, colID),
		GetBalanceMethod:                      fmt.Sprintf(`{"collectionId":%q,"address":%q}`, colID, freshBech32),
		GetAddressListMethod:                  `{"listId":"seedlist"}`,
		GetApprovalTrackerMethod:              fmt.Sprintf(`{"collectionId":%q,"approverAddress":%q,"approvalId":"mint-all","amountTrackerId":"t1","approvalLevel":"collection","trackerType":"overall","approvedAddress":%q}`, colID, aliceBech32, bobBech32),
		GetChallengeTrackerMethod:             fmt.Sprintf(`{"collectionId":%q,"approverAddress":%q,"approvalLevel":"collection","approvalId":"mint-all","challengeTrackerId":"c1","leafIndex":"0"}`, colID, aliceBech32),
		GetETHSignatureTrackerMethod:          fmt.Sprintf(`{"collectionId":%q,"approverAddress":%q,"approvalLevel":"collection","approvalId":"mint-all","challengeTrackerId":"e1","signature":"sig"}`, colID, aliceBech32),
		GetDynamicStoreMethod:                 fmt.Sprintf(`{"storeId":%q}`, storeID),
		GetDynamicStoreValueMethod:            fmt.Sprintf(`{"storeId":%q,"address":%q}`, storeID, freshBech32),
		GetWrappableBalancesMethod:            fmt.Sprintf(`{"denom":"badgeslp:%s:lpone","address":%q}`, colID, freshBech32),
		IsAddressReservedProtocolMethod:       fmt.Sprintf(`{"address":%q}`, freshBech32),
		GetAllReservedProtocolAddressesMethod: `{}`,
		GetVoteMethod:                         fmt.Sprintf(`{"collectionId":%q,"approverAddress":%q,"approvalLevel":"collection","approvalId":"mint-all","proposalId":"p1","voterAddress":%q}`, colID, aliceBech32, freshBech32),
		GetVotesMethod:                        fmt.Sprintf(`{"collectionId":%q,"approverAddress":%q,"approvalLevel":"collection","approvalId":"mint-all","proposalId":"p1"}`, colID, aliceBech32),
		GetCollectionStatsMethod:              fmt.Sprintf(`{"collectionId":%q}`, colID),
		GetBalanceForTokenMethod:              fmt.Sprintf(`{"collectionId":%q,"address":%q,"tokenId":"1","time":"100"}`, colID, freshBech32),
		ResolveDenomMethod:                    fmt.Sprintf(`{"denom":"badgeslp:%s:lpone"}`, colID),
		ParamsMethod:                          `{}`,
		GetBalanceAmountMethod:                fmt.Sprintf(`{"collectionId":%q,"address":%q,"tokenId":"1","ownershipTime":"100"}`, colID, freshBech32),
		GetTotalSupplyMethod:                  fmt.Sprintf(`{"collectionId":%q,"tokenId":"1","ownershipTime":"100"}`, colID),
	}
	for name, q := range jsonQueries {
		in, _ := packJSONCall(t, env.precompile, name, q)
		viewInputs[name] = in
	}
	mustPack := func(name string, args ...interface{}) []byte {
		b, packErr := env.precompile.ABI.Pack(name, args...)
		require.NoError(t, packErr)
		return b
	}
	viewInputs[ConvertEvmAddressToBech32Method] = mustPack(ConvertEvmAddressToBech32Method, freshEVM)
	viewInputs[ConvertBech32ToEvmAddressMethod] = mustPack(ConvertBech32ToEvmAddressMethod, freshBech32)
	viewInputs[RangeContainsMethod] = mustPack(RangeContainsMethod, big.NewInt(1), big.NewInt(10), big.NewInt(5))
	viewInputs[RangesOverlapMethod] = mustPack(RangesOverlapMethod, big.NewInt(1), big.NewInt(10), big.NewInt(5), big.NewInt(15))
	viewInputs[SearchInRangesMethod] = mustPack(SearchInRangesMethod, `[{"start":"1","end":"10"}]`, big.NewInt(5))
	viewInputs[GetBalanceForIdAndTimeMethod] = mustPack(GetBalanceForIdAndTimeMethod, `[{"amount":"7","badgeIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`, big.NewInt(5), big.NewInt(50))
	viewInputs[GetReservedListIdMethod] = mustPack(GetReservedListIdMethod, freshEVM)

	// Only genuinely unseeded lookup methods (no tracker/vote stored for these keys)
	// may return a not-found error; every seeded view and pure helper MUST succeed.
	allowUnseededError := map[string]bool{
		GetApprovalTrackerMethod:  true,
		GetChallengeTrackerMethod: true,
		GetVoteMethod:             true,
		GetVotesMethod:            true,
	}

	for _, readOnly := range []bool{true, false} {
		for _, name := range viewMethods {
			input, ok := viewInputs[name]
			require.True(t, ok, "missing test input for view/pure method %s", name)

			env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())
			beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)

			c := newPrecompileContract(aliceEVM, input, 5_000_000)
			out, execErr := env.precompile.Execute(env.ctx, c, readOnly)
			if !allowUnseededError[name] {
				require.NoError(t, execErr, "seeded view/pure method %s (readOnly=%v) must succeed", name, readOnly)
				require.NotEmpty(t, out, "seeded view/pure method %s (readOnly=%v) must return encoded output", name, readOnly)
			}

			assertKVSnapshotUnchanged(t, fmt.Sprintf("view %s (readOnly=%v)", name, readOnly), beforeEntries, beforeHash, env.ctx, env.storeKey)
			require.Empty(t, env.ctx.EventManager().Events(), "view %s (readOnly=%v) must emit zero events", name, readOnly)
		}
	}

	// Verify freshEVM's default incoming/outgoing approval versions were NEVER persisted.
	col, found := env.keeper.GetCollectionFromStore(env.ctx, colID)
	require.True(t, found)
	cacheCtx, _ := env.ctx.CacheContext()
	freshStore, appliedDefault, err := env.keeper.GetBalanceOrApplyDefault(cacheCtx, col, freshBech32)
	require.NoError(t, err)
	require.True(t, appliedDefault, "fresh address must still have no persisted balance store")
	require.True(t, freshStore.IncomingApprovals[0].Version.IsZero(), "default incoming approval version must remain uninitialized (0)")
	require.True(t, freshStore.OutgoingApprovals[0].Version.IsZero(), "default outgoing approval version must remain uninitialized (0)")
}

// TestRevertAtomicityAndGasExhaustion verifies that partial failures inside executeMultiple,
// multi-transfer TransferTokens, and Out-Of-Gas terminations leave ZERO KVStore mutations,
// ZERO holder-count drift, and ZERO leaked events.
func TestRevertAtomicityAndGasExhaustion(t *testing.T) {
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bobEVM := common.HexToAddress("0x2222222222222222222222222222222222222222")
	charlieEVM := common.HexToAddress("0x3333333333333333333333333333333333333333")
	alice := sdk.AccAddress(aliceEVM.Bytes()).String()
	bob := sdk.AccAddress(bobEVM.Bytes()).String()
	charlie := sdk.AccAddress(charlieEVM.Bytes()).String()

	t.Run("executeMultiple_partial_failure_rolls_back_all_writes_and_events", func(t *testing.T) {
		env := newDiffEnv(t)
		colID, _ := seedRichState(t, env, aliceEVM, bobEVM)

		env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())
		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)
		statsBefore, err := env.keeper.GetCollectionStats(env.ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: colID.String()})
		require.NoError(t, err)

		type batchTuple struct {
			MessageType string `abi:"messageType"`
			MsgJson     string `abi:"msgJson"`
		}
		// Msg 0 mutates collection customData + transfers tokens to new holder Charlie (mutating holder count!).
		// Msg 1 attempts an impossible transfer (999999 > 500 balance) -> MUST fail & roll back Msg 0 & Msg 1!
		batchInput, err := env.precompile.ABI.Pack(ExecuteMultipleMethod, []batchTuple{
			{
				MessageType: SetCustomDataMethod,
				MsgJson:     fmt.Sprintf(`{"collectionId":%q,"customData":"should-revert"}`, colID),
			},
			{
				MessageType: TransferTokensMethod,
				MsgJson: fmt.Sprintf(
					`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"10","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}]}]}`,
					colID, alice, charlie),
			},
			{
				MessageType: TransferTokensMethod,
				MsgJson: fmt.Sprintf(
					`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"999999","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}]}]}`,
					colID, alice, bob),
			},
		})
		require.NoError(t, err)

		// Direct Execute (not wrapped in outer CacheContext!) must STILL roll back atomically.
		contract := newPrecompileContract(aliceEVM, batchInput, 5_000_000)
		_, execErr := env.precompile.Execute(env.ctx, contract, false)
		require.Error(t, execErr)

		assertKVSnapshotUnchanged(t, "executeMultiple partial failure", beforeEntries, beforeHash, env.ctx, env.storeKey)
		require.Empty(t, env.ctx.EventManager().Events(), "rolled-back executeMultiple must leak zero events")

		statsAfter, err := env.keeper.GetCollectionStats(env.ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: colID.String()})
		require.NoError(t, err)
		require.Equal(t, statsBefore.Stats.HolderCount, statsAfter.Stats.HolderCount, "holder count must not drift on revert")
	})

	t.Run("insufficient_gas_levels_revert_cleanly_without_panic_or_state_leak", func(t *testing.T) {
		env := newDiffEnv(t)
		colID, _ := seedRichState(t, env, aliceEVM, bobEVM)

		transferInput, _ := packJSONCall(t, env.precompile, TransferTokensMethod, fmt.Sprintf(
			`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"10","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}]}]}`,
			colID, alice, charlie))
		createInput, _ := packJSONCall(t, env.precompile, CreateCollectionMethod,
			fmt.Sprintf(`{"validTokenIds":[{"start":"1","end":"5"}],"collectionPermissions":{},"manager":%q,"collectionMetadata":{"uri":"https://oog"}}`, alice))
		queryInput, _ := packJSONCall(t, env.precompile, GetBalanceAmountMethod, fmt.Sprintf(
			`{"collectionId":%q,"address":%q,"tokenId":"1","ownershipTime":"10"}`, colID, alice))

		reqTransfer := env.precompile.RequiredGas(transferInput)
		gasBudgets := []uint64{0, 1, 100, 1000, 50_000, reqTransfer, reqTransfer + 1, reqTransfer + 50, reqTransfer + 500}

		for _, input := range [][]byte{transferInput, createInput, queryInput} {
			for _, gas := range gasBudgets {
				env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())
				beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)

				_, execErr := executePrecompileMetered(env.ctx, env.precompile, aliceEVM, input, gas, false)
				if execErr != nil {
					assertKVSnapshotUnchanged(t, fmt.Sprintf("OOG gas=%d", gas), beforeEntries, beforeHash, env.ctx, env.storeKey)
					require.Empty(t, env.ctx.EventManager().Events(), "OOG gas=%d must emit zero events", gas)
				}
			}
		}
	})

	t.Run("getBalanceAmount_rejects_empty_zero_and_invalid_addresses_instead_of_returning_default_balance", func(t *testing.T) {
		env := newDiffEnv(t)
		colID, _ := seedRichState(t, env, aliceEVM, bobEVM)
		// Simulate a legacy collection whose DefaultBalances includes a non-zero balance (amount=7 for tokenId=1).
		col, found := env.keeper.GetCollectionFromStore(env.ctx, colID)
		require.True(t, found)
		col.DefaultBalances.Balances = []*tokenizationtypes.Balance{{
			Amount:         sdkmath.NewUint(7),
			TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		}}
		require.NoError(t, env.keeper.SetCollectionInStore(env.ctx, col, false))

		// Empty and malformed addresses MUST error instead of returning DefaultBalances (7).
		badAddrs := []string{
			"",
			"not-a-valid-address",
			"0x1234",
			"cosmos1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqnrql8a",
		}
		for _, bad := range badAddrs {
			in, _ := packJSONCall(t, env.precompile, GetBalanceAmountMethod, map[string]string{
				"collectionId":  colID.String(),
				"address":       bad,
				"tokenId":       "1",
				"ownershipTime": "10",
			})
			c := newPrecompileContract(aliceEVM, in, 2_000_000)
			_, err := env.precompile.Execute(env.ctx, c, true)
			require.Error(t, err, "getBalanceAmount must reject invalid/empty address %q", bad)
		}

		// Canonical zero addresses MUST return 0 (preserving EIP-20/ERC-3643 balanceOf(address(0)) == 0)
		// without leaking DefaultBalances (7) or writing to KVStore.
		zeroAddrs := []string{
			"0x0000000000000000000000000000000000000000",
			"0X0000000000000000000000000000000000000000",
			"0000000000000000000000000000000000000000",
			sdk.AccAddress(make([]byte, 20)).String(), // bb1qqqq... zero bech32
		}
		for _, zeroAddr := range zeroAddrs {
			beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)
			in, m := packJSONCall(t, env.precompile, GetBalanceAmountMethod, map[string]string{
				"collectionId":  colID.String(),
				"address":       zeroAddr,
				"tokenId":       "1",
				"ownershipTime": "10",
			})
			out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
			require.NoError(t, err, "getBalanceAmount must return 0 cleanly for canonical zero address %q", zeroAddr)
			unpacked, err := m.Outputs.Unpack(out)
			require.NoError(t, err)
			require.Equal(t, "0", unpacked[0].(*big.Int).String(),
				"zero address %q must return 0 and never leak DefaultBalances", zeroAddr)
			assertKVSnapshotUnchanged(t, "getBalanceAmount zero "+zeroAddr, beforeEntries, beforeHash, env.ctx, env.storeKey)
		}

		// Valid non-zero EVM 0x address returns default balance (7) without writing state.
		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)
		in, m := packJSONCall(t, env.precompile, GetBalanceAmountMethod, map[string]string{
			"collectionId":  colID.String(),
			"address":       charlieEVM.Hex(),
			"tokenId":       "1",
			"ownershipTime": "10",
		})
		out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
		require.NoError(t, err)
		unpacked, err := m.Outputs.Unpack(out)
		require.NoError(t, err)
		require.Equal(t, "7", unpacked[0].(*big.Int).String())
		assertKVSnapshotUnchanged(t, "getBalanceAmount valid 0x", beforeEntries, beforeHash, env.ctx, env.storeKey)
	})

	t.Run("validateNonOverlappingRanges_nil_bounds_return_error_not_panic", func(t *testing.T) {
		ranges := []struct {
			Start *big.Int `json:"start"`
			End   *big.Int `json:"end"`
		}{
			{Start: nil, End: big.NewInt(10)},
			{Start: big.NewInt(1), End: big.NewInt(5)},
		}
		require.NotPanics(t, func() {
			err := ValidateNonOverlappingRanges(ranges, "tokenIds")
			require.Error(t, err)
		})
	})
}

// runDifferentialProgram executes a deterministic stream of operations derived from seedBytes
// identically on Path A (native Cosmos MsgServer/QueryServer) and Path B (EVM precompile 0x...1001),
// asserting identical outcomes, decoded outputs, holder counts, and byte-for-byte KVStore parity.
func runDifferentialProgram(t testing.TB, seedBytes []byte, maxSteps int) {
	t.Helper()
	if len(seedBytes) == 0 {
		seedBytes = []byte{1, 2, 3, 4, 5, 6, 7, 8}
	}
	var seed int64
	for i := 0; i < len(seedBytes) && i < 8; i++ {
		seed = (seed << 8) | int64(seedBytes[i])
	}
	rng := rand.New(rand.NewSource(seed))

	native := newDiffEnv(t)
	evmEnv := newDiffEnv(t)

	actorsEVM := []common.Address{
		common.HexToAddress("0x1111111111111111111111111111111111111111"),
		common.HexToAddress("0x2222222222222222222222222222222222222222"),
		common.HexToAddress("0x3333333333333333333333333333333333333333"),
	}
	actorsBech32 := make([]string, len(actorsEVM))
	for i, a := range actorsEVM {
		actorsBech32[i] = sdk.AccAddress(a.Bytes()).String()
	}

	var colIDs []sdkmath.Uint
	var storeIDs []sdkmath.Uint
	var listIDs []string
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1_000_000)}}

	// Helper: execute a native Msg atomically (rolling back on error just like BaseApp/EVM).
	execNative := func(fn func(ctx sdk.Context) error) error {
		cacheCtx, write := native.ctx.CacheContext()
		err := fn(cacheCtx)
		if err == nil {
			write()
		}
		return err
	}

	// Helper: marshal a proto msg to JSON, optionally swapping bech32->0x hex to test EVM address normalization parity.
	execPrecompileMsg := func(callerIdx int, methodName string, msg proto.Message, useEVMHex bool) ([]byte, abi.Method, error) {
		bz, err := tokenizationtypes.ModuleCdc.MarshalJSON(msg)
		require.NoError(t, err)
		jsonStr := string(bz)
		if useEVMHex {
			for i, b32 := range actorsBech32 {
				jsonStr = strings.ReplaceAll(jsonStr, `"`+b32+`"`, `"`+actorsEVM[i].Hex()+`"`)
			}
		}
		input, m := packJSONCall(t, evmEnv.precompile, methodName, jsonStr)
		res, execErr := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[callerIdx], input, 20_000_000, false)
		return res, m, execErr
	}

	// Always bootstrap one collection via universalUpdateCollection (parity-checked) so step 0+ has state.
	bootstrapCollection := func(creatorIdx int) {
		creator := actorsBech32[creatorIdx]
		msg := &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:                     creator,
			CollectionId:                sdkmath.ZeroUint(),
			UpdateValidTokenIds:         true,
			ValidTokenIds:               []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
			UpdateManager:               true,
			Manager:                     creator,
			UpdateCollectionPermissions: true,
			CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
			UpdateCollectionMetadata:    true,
			CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: fmt.Sprintf("https://col/%d", len(colIDs)+1)},
			UpdateCustomData:            true,
			CustomData:                  "boot",
			DefaultBalances: &tokenizationtypes.UserBalanceStore{
				Balances: []*tokenizationtypes.Balance{},
				AutoApproveSelfInitiatedOutgoingTransfers: true,
				AutoApproveSelfInitiatedIncomingTransfers: true,
				AutoApproveAllIncomingTransfers:           true,
			},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*tokenizationtypes.CollectionApproval{
				{
					ApprovalId:        "mint-all",
					FromListId:        tokenizationtypes.MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
					},
				},
				{
					ApprovalId:        "xfer-all",
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
					OwnershipTimes:    fullRange,
					ApprovalCriteria:  &tokenizationtypes.ApprovalCriteria{},
				},
			},
		}
		var nativeID sdkmath.Uint
		errA := execNative(func(ctx sdk.Context) error {
			resp, err := native.msgServer.UniversalUpdateCollection(ctx, msg)
			if err == nil {
				nativeID = resp.CollectionId
			}
			return err
		})
		outB, m, errB := execPrecompileMsg(creatorIdx, UniversalUpdateCollectionMethod, msg, rng.Intn(2) == 0)
		require.Equal(t, errA == nil, errB == nil, "bootstrap universalUpdateCollection error parity: native=%v precompile=%v", errA, errB)
		require.NoError(t, errA)
		unpacked, err := m.Outputs.Unpack(outB)
		require.NoError(t, err)
		require.Equal(t, nativeID.String(), unpacked[0].(*big.Int).String())
		colIDs = append(colIDs, nativeID)
		assertKVStoreEqual(t, "bootstrap universalUpdateCollection", native.ctx, evmEnv.ctx, native.storeKey)
	}

	bootstrapCollection(0)

	for step := 0; step < maxSteps; step++ {
		var op byte
		if step < len(seedBytes) {
			op = seedBytes[step] % 16
		} else {
			op = byte(rng.Intn(16))
		}
		actorIdx := rng.Intn(len(actorsEVM))
		actor := actorsBech32[actorIdx]
		targetIdx := rng.Intn(len(actorsEVM))
		target := actorsBech32[targetIdx]
		colID := colIDs[rng.Intn(len(colIDs))]
		useHex := rng.Intn(2) == 0

		switch op {
		case 0: // createCollection
			msg := &tokenizationtypes.MsgCreateCollection{
				Creator:               actor,
				ValidTokenIds:         []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(uint64(5 + rng.Intn(20)))}},
				Manager:               target,
				CollectionPermissions: &tokenizationtypes.CollectionPermissions{},
				CollectionMetadata:    &tokenizationtypes.CollectionMetadata{Uri: fmt.Sprintf("https://c/%d", step)},
				CustomData:            fmt.Sprintf("cd-%d", step),
				Standards:             []string{"BitBadges"},
			}
			var nativeID sdkmath.Uint
			errA := execNative(func(ctx sdk.Context) error {
				resp, err := native.msgServer.CreateCollection(ctx, msg)
				if err == nil {
					nativeID = resp.CollectionId
				}
				return err
			})
			outB, m, errB := execPrecompileMsg(actorIdx, CreateCollectionMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d createCollection parity: native=%v precompile=%v", step, errA, errB)
			if errA == nil {
				unpacked, err := m.Outputs.Unpack(outB)
				require.NoError(t, err)
				require.Equal(t, nativeID.String(), unpacked[0].(*big.Int).String())
				colIDs = append(colIDs, nativeID)
			}

		case 1: // transferTokens (Mint -> actor)
			tid := uint64(1 + rng.Intn(10))
			amt := uint64(1 + rng.Intn(50))
			msg := &tokenizationtypes.MsgTransferTokens{
				Creator:      actor,
				CollectionId: colID,
				Transfers: []*tokenizationtypes.Transfer{
					{
						From:        tokenizationtypes.MintAddress,
						ToAddresses: []string{target},
						Balances: []*tokenizationtypes.Balance{
							{
								Amount:         sdkmath.NewUint(amt),
								TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(tid), End: sdkmath.NewUint(tid + 2)}},
								OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10_000)}},
							},
						},
					},
				},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.TransferTokens(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, TransferTokensMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d mint transferTokens parity: native=%v precompile=%v", step, errA, errB)

		case 2: // transferTokens (actor -> target)
			tid := uint64(1 + rng.Intn(10))
			amt := uint64(1 + rng.Intn(25))
			msg := &tokenizationtypes.MsgTransferTokens{
				Creator:      actor,
				CollectionId: colID,
				Transfers: []*tokenizationtypes.Transfer{
					{
						From:        actor,
						ToAddresses: []string{target},
						Balances: []*tokenizationtypes.Balance{
							{
								Amount:         sdkmath.NewUint(amt),
								TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(tid), End: sdkmath.NewUint(tid)}},
								OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5_000)}},
							},
						},
					},
				},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.TransferTokens(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, TransferTokensMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d p2p transferTokens parity: native=%v precompile=%v", step, errA, errB)

		case 3: // setOutgoingApproval
			appID := fmt.Sprintf("out-%d", rng.Intn(3))
			msg := &tokenizationtypes.MsgSetOutgoingApproval{
				Creator:      actor,
				CollectionId: colID,
				Approval: &tokenizationtypes.UserOutgoingApproval{
					ApprovalId:        appID,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					OwnershipTimes:    fullRange,
					ApprovalCriteria:  &tokenizationtypes.OutgoingApprovalCriteria{},
				},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.SetOutgoingApproval(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, SetOutgoingApprovalMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d setOutgoingApproval parity: native=%v precompile=%v", step, errA, errB)

		case 4: // setIncomingApproval
			appID := fmt.Sprintf("in-%d", rng.Intn(3))
			msg := &tokenizationtypes.MsgSetIncomingApproval{
				Creator:      actor,
				CollectionId: colID,
				Approval: &tokenizationtypes.UserIncomingApproval{
					ApprovalId:        appID,
					FromListId:        "All",
					InitiatedByListId: "All",
					TransferTimes:     fullRange,
					TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					OwnershipTimes:    fullRange,
					ApprovalCriteria:  &tokenizationtypes.IncomingApprovalCriteria{},
				},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.SetIncomingApproval(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, SetIncomingApprovalMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d setIncomingApproval parity: native=%v precompile=%v", step, errA, errB)

		case 5: // deleteOutgoingApproval
			appID := fmt.Sprintf("out-%d", rng.Intn(3))
			msg := &tokenizationtypes.MsgDeleteOutgoingApproval{
				Creator:      actor,
				CollectionId: colID,
				ApprovalId:   appID,
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.DeleteOutgoingApproval(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, DeleteOutgoingApprovalMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d deleteOutgoingApproval parity: native=%v precompile=%v", step, errA, errB)

		case 6: // deleteIncomingApproval
			appID := fmt.Sprintf("in-%d", rng.Intn(3))
			msg := &tokenizationtypes.MsgDeleteIncomingApproval{
				Creator:      actor,
				CollectionId: colID,
				ApprovalId:   appID,
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.DeleteIncomingApproval(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, DeleteIncomingApprovalMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d deleteIncomingApproval parity: native=%v precompile=%v", step, errA, errB)

		case 7: // updateUserApprovals
			msg := &tokenizationtypes.MsgUpdateUserApprovals{
				Creator:      actor,
				CollectionId: colID,
				UpdateAutoApproveSelfInitiatedOutgoingTransfers: true,
				AutoApproveSelfInitiatedOutgoingTransfers:       rng.Intn(2) == 0,
				UpdateAutoApproveAllIncomingTransfers:           true,
				AutoApproveAllIncomingTransfers:                 rng.Intn(2) == 0,
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.UpdateUserApprovals(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, UpdateUserApprovalsMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d updateUserApprovals parity: native=%v precompile=%v", step, errA, errB)

		case 8: // setCustomData
			msg := &tokenizationtypes.MsgSetCustomData{
				Creator:      actor,
				CollectionId: colID,
				CustomData:   fmt.Sprintf("custom-%d", step),
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.SetCustomData(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, SetCustomDataMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d setCustomData parity: native=%v precompile=%v", step, errA, errB)

		case 9: // setStandards
			msg := &tokenizationtypes.MsgSetStandards{
				Creator:      actor,
				CollectionId: colID,
				Standards:    []string{fmt.Sprintf("STD-%d", step%4)},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.SetStandards(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, SetStandardsMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d setStandards parity: native=%v precompile=%v", step, errA, errB)

		case 10: // setManager
			msg := &tokenizationtypes.MsgSetManager{
				Creator:      actor,
				CollectionId: colID,
				Manager:      target,
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.SetManager(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, SetManagerMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d setManager parity: native=%v precompile=%v", step, errA, errB)

		case 11: // createDynamicStore & setDynamicStoreValue
			if len(storeIDs) == 0 || rng.Intn(2) == 0 {
				msg := &tokenizationtypes.MsgCreateDynamicStore{
					Creator:      actor,
					DefaultValue: rng.Intn(2) == 0,
					Uri:          fmt.Sprintf("https://ds/%d", step),
					CustomData:   fmt.Sprintf("dscd-%d", step),
				}
				var nativeStoreID sdkmath.Uint
				errA := execNative(func(ctx sdk.Context) error {
					resp, err := native.msgServer.CreateDynamicStore(ctx, msg)
					if err == nil {
						nativeStoreID = resp.StoreId
					}
					return err
				})
				outB, m, errB := execPrecompileMsg(actorIdx, CreateDynamicStoreMethod, msg, useHex)
				require.Equal(t, errA == nil, errB == nil, "step %d createDynamicStore parity: native=%v precompile=%v", step, errA, errB)
				if errA == nil {
					unpacked, err := m.Outputs.Unpack(outB)
					require.NoError(t, err)
					require.Equal(t, nativeStoreID.String(), unpacked[0].(*big.Int).String())
					storeIDs = append(storeIDs, nativeStoreID)
				}
			} else {
				sid := storeIDs[rng.Intn(len(storeIDs))]
				msg := &tokenizationtypes.MsgSetDynamicStoreValue{
					Creator: actor,
					StoreId: sid,
					Address: target,
					Value:   rng.Intn(2) == 0,
				}
				errA := execNative(func(ctx sdk.Context) error {
					_, err := native.msgServer.SetDynamicStoreValue(ctx, msg)
					return err
				})
				_, _, errB := execPrecompileMsg(actorIdx, SetDynamicStoreValueMethod, msg, useHex)
				require.Equal(t, errA == nil, errB == nil, "step %d setDynamicStoreValue parity: native=%v precompile=%v", step, errA, errB)
			}

		case 12: // createAddressLists
			lid := fmt.Sprintf("list%d", step)
			msg := &tokenizationtypes.MsgCreateAddressLists{
				Creator: actor,
				AddressLists: []*tokenizationtypes.AddressListInput{
					{ListId: lid, Addresses: []string{actor, target}, Whitelist: rng.Intn(2) == 0, Uri: "https://l"},
				},
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.CreateAddressLists(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, CreateAddressListsMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d createAddressLists parity: native=%v precompile=%v", step, errA, errB)
			if errA == nil {
				listIDs = append(listIDs, lid)
			}

		case 13: // universalUpdateCollection (partial update)
			msg := &tokenizationtypes.MsgUniversalUpdateCollection{
				Creator:          actor,
				CollectionId:     colID,
				UpdateCustomData: true,
				CustomData:       fmt.Sprintf("univ-%d", step),
			}
			errA := execNative(func(ctx sdk.Context) error {
				_, err := native.msgServer.UniversalUpdateCollection(ctx, msg)
				return err
			})
			_, _, errB := execPrecompileMsg(actorIdx, UniversalUpdateCollectionMethod, msg, useHex)
			require.Equal(t, errA == nil, errB == nil, "step %d universalUpdateCollection parity: native=%v precompile=%v", step, errA, errB)

		case 14: // executeMultiple (2-message atomic batch vs sequential native execution)
			msg1 := &tokenizationtypes.MsgSetCustomData{
				Creator:      actor,
				CollectionId: colID,
				CustomData:   fmt.Sprintf("batch-%d", step),
			}
			msg2 := &tokenizationtypes.MsgSetStandards{
				Creator:      actor,
				CollectionId: colID,
				Standards:    []string{fmt.Sprintf("B%d", step)},
			}
			errA := execNative(func(ctx sdk.Context) error {
				if _, err := native.msgServer.SetCustomData(ctx, msg1); err != nil {
					return err
				}
				_, err := native.msgServer.SetStandards(ctx, msg2)
				return err
			})
			j1, err := tokenizationtypes.ModuleCdc.MarshalJSON(msg1)
			require.NoError(t, err)
			j2, err := tokenizationtypes.ModuleCdc.MarshalJSON(msg2)
			require.NoError(t, err)
			type batchTuple struct {
				MessageType string `abi:"messageType"`
				MsgJson     string `abi:"msgJson"`
			}
			batchIn, err := evmEnv.precompile.ABI.Pack(ExecuteMultipleMethod, []batchTuple{
				{MessageType: SetCustomDataMethod, MsgJson: string(j1)},
				{MessageType: SetStandardsMethod, MsgJson: string(j2)},
			})
			require.NoError(t, err)
			_, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], batchIn, 20_000_000, false)
			require.Equal(t, errA == nil, errB == nil, "step %d executeMultiple parity: native=%v precompile=%v", step, errA, errB)

		case 15: // Read-only QueryServer vs Precompile Query parity!
			tid := fmt.Sprintf("%d", 1+rng.Intn(10))
			tVal := fmt.Sprintf("%d", 1+rng.Intn(10_000))
			queryAddr := target
			if useHex {
				queryAddr = actorsEVM[targetIdx].Hex()
			}

			// 1. getCollection
			nativeCol, errA := native.keeper.GetCollection(native.ctx, &tokenizationtypes.QueryGetCollectionRequest{CollectionId: colID.String()})
			colIn, colM := packJSONCall(t, evmEnv.precompile, GetCollectionMethod, map[string]string{"collectionId": colID.String()})
			colOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], colIn, 5_000_000, true)
			require.Equal(t, errA == nil, errB == nil, "getCollection error parity")
			if errA == nil {
				unpacked, err := colM.Outputs.Unpack(colOut)
				require.NoError(t, err)
				var evmCol tokenizationtypes.QueryGetCollectionResponse
				require.NoError(t, tokenizationtypes.ModuleCdc.Unmarshal(unpacked[0].([]byte), &evmCol))
				require.Equal(t, nativeCol.Collection.String(), evmCol.Collection.String())
			}

			// 2. getCollectionStats (holder count & circulating supply)
			nativeStats, errA := native.keeper.GetCollectionStats(native.ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: colID.String()})
			statsIn, statsM := packJSONCall(t, evmEnv.precompile, GetCollectionStatsMethod, map[string]string{"collectionId": colID.String()})
			statsOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], statsIn, 5_000_000, true)
			require.Equal(t, errA == nil, errB == nil, "getCollectionStats error parity")
			if errA == nil {
				unpacked, err := statsM.Outputs.Unpack(statsOut)
				require.NoError(t, err)
				var evmStats tokenizationtypes.QueryGetCollectionStatsResponse
				require.NoError(t, tokenizationtypes.ModuleCdc.Unmarshal(unpacked[0].([]byte), &evmStats))
				require.Equal(t, nativeStats.Stats.HolderCount, evmStats.Stats.HolderCount)
				require.Equal(t, nativeStats.Stats.String(), evmStats.Stats.String())
			}

			// 3. getBalance
			nativeBal, errA := native.keeper.GetBalance(native.ctx, &tokenizationtypes.QueryGetBalanceRequest{CollectionId: colID.String(), Address: target})
			balIn, balM := packJSONCall(t, evmEnv.precompile, GetBalanceMethod, map[string]string{"collectionId": colID.String(), "address": queryAddr})
			balOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], balIn, 5_000_000, true)
			require.Equal(t, errA == nil, errB == nil, "getBalance error parity")
			if errA == nil {
				unpacked, err := balM.Outputs.Unpack(balOut)
				require.NoError(t, err)
				var evmBal tokenizationtypes.QueryGetBalanceResponse
				require.NoError(t, tokenizationtypes.ModuleCdc.Unmarshal(unpacked[0].([]byte), &evmBal))
				require.Equal(t, nativeBal.Balance.String(), evmBal.Balance.String())
			}

			// 4. getBalanceForToken & getBalanceAmount parity!
			nativeTokBal, errA := native.keeper.GetBalanceForToken(native.ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
				CollectionId: colID.String(),
				Address:      target,
				TokenId:      tid,
				Time:         tVal,
			})
			tokIn, tokM := packJSONCall(t, evmEnv.precompile, GetBalanceForTokenMethod, map[string]string{
				"collectionId": colID.String(),
				"address":      queryAddr,
				"tokenId":      tid,
				"time":         tVal,
			})
			tokOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], tokIn, 5_000_000, true)
			require.Equal(t, errA == nil, errB == nil, "getBalanceForToken error parity")
			if errA == nil {
				unpacked, err := tokM.Outputs.Unpack(tokOut)
				require.NoError(t, err)
				require.Equal(t, nativeTokBal.Balance, unpacked[0].(*big.Int).String())

				// Also cross-check getBalanceAmount returns identical uint256!
				amtIn, amtM := packJSONCall(t, evmEnv.precompile, GetBalanceAmountMethod, map[string]string{
					"collectionId":  colID.String(),
					"address":       queryAddr,
					"tokenId":       tid,
					"ownershipTime": tVal,
				})
				amtOut, amtErr := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], amtIn, 5_000_000, true)
				require.NoError(t, amtErr)
				amtUnpacked, err := amtM.Outputs.Unpack(amtOut)
				require.NoError(t, err)
				require.Equal(t, nativeTokBal.Balance, amtUnpacked[0].(*big.Int).String(), "getBalanceAmount must equal native GetBalanceForToken")
			}

			// 5. getTotalSupply vs native TotalAddress balance
			nativeTotal, errA := native.keeper.GetBalanceForToken(native.ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
				CollectionId: colID.String(),
				Address:      tokenizationtypes.TotalAddress,
				TokenId:      tid,
				Time:         tVal,
			})
			supIn, supM := packJSONCall(t, evmEnv.precompile, GetTotalSupplyMethod, map[string]string{
				"collectionId":  colID.String(),
				"tokenId":       tid,
				"ownershipTime": tVal,
			})
			supOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], supIn, 5_000_000, true)
			require.Equal(t, errA == nil, errB == nil, "getTotalSupply error parity")
			if errA == nil {
				unpacked, err := supM.Outputs.Unpack(supOut)
				require.NoError(t, err)
				require.Equal(t, nativeTotal.Balance, unpacked[0].(*big.Int).String())
			}

			// 6. Dynamic store & address list parity when present.
			if len(storeIDs) > 0 {
				sid := storeIDs[rng.Intn(len(storeIDs))]
				nDS, errA := native.keeper.GetDynamicStoreValue(native.ctx, &tokenizationtypes.QueryGetDynamicStoreValueRequest{StoreId: sid.String(), Address: target})
				dsIn, dsM := packJSONCall(t, evmEnv.precompile, GetDynamicStoreValueMethod, map[string]string{"storeId": sid.String(), "address": queryAddr})
				dsOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], dsIn, 5_000_000, true)
				require.Equal(t, errA == nil, errB == nil, "getDynamicStoreValue error parity")
				if errA == nil {
					unpacked, err := dsM.Outputs.Unpack(dsOut)
					require.NoError(t, err)
					var eDS tokenizationtypes.QueryGetDynamicStoreValueResponse
					require.NoError(t, tokenizationtypes.ModuleCdc.Unmarshal(unpacked[0].([]byte), &eDS))
					require.Equal(t, nDS.Value.Value, eDS.Value.Value)
				}
			}
			if len(listIDs) > 0 {
				lid := listIDs[rng.Intn(len(listIDs))]
				nL, errA := native.keeper.GetAddressList(native.ctx, &tokenizationtypes.QueryGetAddressListRequest{ListId: lid})
				lIn, lM := packJSONCall(t, evmEnv.precompile, GetAddressListMethod, map[string]string{"listId": lid})
				lOut, errB := executePrecompileMetered(evmEnv.ctx, evmEnv.precompile, actorsEVM[actorIdx], lIn, 5_000_000, true)
				require.Equal(t, errA == nil, errB == nil, "getAddressList error parity")
				if errA == nil {
					unpacked, err := lM.Outputs.Unpack(lOut)
					require.NoError(t, err)
					var eL tokenizationtypes.QueryGetAddressListResponse
					require.NoError(t, tokenizationtypes.ModuleCdc.Unmarshal(unpacked[0].([]byte), &eL))
					require.Equal(t, nL.List.String(), eL.List.String())
				}
			}
		}

		// Assert exact byte-for-byte KVStore equality after EVERY step!
		assertKVStoreEqual(t, fmt.Sprintf("step=%d op=%d", step, op), native.ctx, evmEnv.ctx, native.storeKey)
	}
}

// TestPrecompileDifferentialParity runs a deterministic multi-seed differential suite
// comparing Path A (Cosmos MsgServer/QueryServer) vs Path B (Precompile 0x...1001).
func TestPrecompileDifferentialParity(t *testing.T) {
	seeds := [][]byte{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 1, 2, 15, 14, 15},
		{1, 1, 2, 15, 3, 4, 15, 5, 6, 15, 7, 8, 9, 10, 11, 11, 12, 13, 14, 15},
		{42, 17, 99, 201, 55, 88, 13, 7, 250, 128, 64, 32, 16, 8, 4, 2, 1, 15},
	}
	for i, s := range seeds {
		t.Run(fmt.Sprintf("seed_%d", i), func(t *testing.T) {
			runDifferentialProgram(t, s, 40)
		})
	}
}

// TestABIDecodingAndUint256Bounds verifies ABI malformed calldata handling, uint256 boundary
// preservation (zero silent uint256->uint64 truncation), invalid UTF-8, address edge cases,
// and dynamic offset-aliasing rejection.
func TestABIDecodingAndUint256Bounds(t *testing.T) {
	env := newDiffEnv(t)
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bobEVM := common.HexToAddress("0x2222222222222222222222222222222222222222")
	colID, _ := seedRichState(t, env, aliceEVM, bobEVM)

	t.Run("truncated_and_unknown_selectors_never_panic", func(t *testing.T) {
		cases := [][]byte{
			nil,
			{},
			{0x01},
			{0x01, 0x02},
			{0x01, 0x02, 0x03},
			{0xde, 0xad, 0xbe, 0xef},
			append([]byte{0xde, 0xad, 0xbe, 0xef}, make([]byte, 64)...),
		}
		// Also test every valid selector with strictly truncated argument tails.
		for _, m := range env.precompile.ABI.Methods {
			cases = append(cases,
				append([]byte(nil), m.ID...),
				append(append([]byte(nil), m.ID...), make([]byte, 16)...),
				append(append([]byte(nil), m.ID...), make([]byte, 31)...),
			)
			// For dynamic-input methods (string/tuple[]), a 64-byte all-0xff tail has invalid offset/length.
			if len(m.Inputs) > 0 && (m.Inputs[0].Type.T == abi.StringTy || m.Inputs[0].Type.T == abi.SliceTy) {
				cases = append(cases, append(append([]byte(nil), m.ID...), bytes.Repeat([]byte{0xff}, 64)...))
			}
		}

		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)
		for _, raw := range cases {
			require.NotPanics(t, func() {
				_ = env.precompile.RequiredGas(raw)
				_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, raw, 2_000_000), false)
				require.Error(t, err)
			})
		}
		assertKVSnapshotUnchanged(t, "truncated/unknown selectors", beforeEntries, beforeHash, env.ctx, env.storeKey)
	})

	t.Run("abi_offset_aliasing_bomb_rejected", func(t *testing.T) {
		// Construct an executeMultiple calldata where 20 tuple offsets all alias the same dynamic tail.
		m := env.precompile.ABI.Methods[ExecuteMultipleMethod]
		var buf bytes.Buffer
		buf.Write(m.ID)
		writeWord := func(v uint64) {
			var w [32]byte
			binary.BigEndian.PutUint64(w[24:], v)
			buf.Write(w[:])
		}
		writeWord(32) // offset to tuple[]
		writeWord(20) // length = 20 elements
		// Point all 20 elements to the exact same tuple offset (20 * 32 = 640).
		for i := 0; i < 20; i++ {
			writeWord(20 * 32)
		}
		// Single shared tuple at offset 640: (string "", string "{}")
		writeWord(64) // offset to messageType
		writeWord(96) // offset to msgJson
		writeWord(0)  // len("")
		writeWord(2)  // len("{}")
		var tail [32]byte
		copy(tail[:], "{}")
		buf.Write(tail[:])

		_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, buf.Bytes(), 5_000_000), false)
		require.Error(t, err, "ABI offset-aliasing bomb must be rejected by CheckABIInputSize")
	})

	t.Run("uint256_above_uint64_never_silently_truncates", func(t *testing.T) {
		// 2^64 (would truncate to 0 if cast to uint64!) and 2^64 + 5 (would truncate to 5!) and MaxUint256.
		twoPow64 := new(big.Int).Lsh(big.NewInt(1), 64)
		twoPow64Plus5 := new(big.Int).Add(twoPow64, big.NewInt(5))
		maxU256 := new(big.Int).Set(MaxUint256)
		overflowU256 := new(big.Int).Add(maxU256, big.NewInt(1))

		// 1. rangeContains: [1, 10] must NOT contain 2^64 + 5 (which truncates to 5 mod 2^64!).
		m := env.precompile.ABI.Methods[RangeContainsMethod]
		calldata, err := env.precompile.ABI.Pack(RangeContainsMethod, big.NewInt(1), big.NewInt(10), twoPow64Plus5)
		require.NoError(t, err)
		out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, calldata, 500_000), true)
		require.NoError(t, err)
		unpacked, err := m.Outputs.Unpack(out)
		require.NoError(t, err)
		require.False(t, unpacked[0].(bool), "2^64+5 must NOT silently truncate to 5 in rangeContains")

		// rangeContains at MaxUint256 boundary: [MaxUint256, MaxUint256] contains MaxUint256.
		calldata, err = env.precompile.ABI.Pack(RangeContainsMethod, maxU256, maxU256, maxU256)
		require.NoError(t, err)
		out, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, calldata, 500_000), true)
		require.NoError(t, err)
		unpacked, err = m.Outputs.Unpack(out)
		require.NoError(t, err)
		require.True(t, unpacked[0].(bool))

		// 2. rangesOverlap: [1, 10] must NOT overlap [2^64+1, 2^64+10].
		calldata, err = env.precompile.ABI.Pack(RangesOverlapMethod, big.NewInt(1), big.NewInt(10),
			new(big.Int).Add(twoPow64, big.NewInt(1)), new(big.Int).Add(twoPow64, big.NewInt(10)))
		require.NoError(t, err)
		out, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, calldata, 500_000), true)
		require.NoError(t, err)
		unpacked, err = env.precompile.ABI.Methods[RangesOverlapMethod].Outputs.Unpack(out)
		require.NoError(t, err)
		require.False(t, unpacked[0].(bool), "rangesOverlap must not truncate uint256 to uint64")

		// 3. searchInRanges: [1, 10] must NOT match 2^64 + 5, and [2^64, MaxUint256] MUST match MaxUint256.
		calldata, err = env.precompile.ABI.Pack(SearchInRangesMethod, `[{"start":"1","end":"10"}]`, twoPow64Plus5)
		require.NoError(t, err)
		out, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, calldata, 500_000), true)
		require.NoError(t, err)
		unpacked, err = env.precompile.ABI.Methods[SearchInRangesMethod].Outputs.Unpack(out)
		require.NoError(t, err)
		require.False(t, unpacked[0].(bool))

		calldata, err = env.precompile.ABI.Pack(SearchInRangesMethod,
			fmt.Sprintf(`[{"start":%q,"end":%q}]`, twoPow64.String(), maxU256.String()), maxU256)
		require.NoError(t, err)
		out, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, calldata, 500_000), true)
		require.NoError(t, err)
		unpacked, err = env.precompile.ABI.Methods[SearchInRangesMethod].Outputs.Unpack(out)
		require.NoError(t, err)
		require.True(t, unpacked[0].(bool))

		// 4. getBalanceAmount & getBalanceForToken with tokenId = 2^64 + 1 (truncates to 1 mod 2^64!)
		// Alice holds 500 of tokenId 1..10, so querying 2^64+1 MUST return 0, NOT 500!
		twoPow64Plus1 := new(big.Int).Add(twoPow64, big.NewInt(1))
		for _, qm := range []struct {
			method string
			body   map[string]string
		}{
			{GetBalanceAmountMethod, map[string]string{"collectionId": colID.String(), "address": aliceEVM.Hex(), "tokenId": twoPow64Plus1.String(), "ownershipTime": "10"}},
			{GetBalanceForTokenMethod, map[string]string{"collectionId": colID.String(), "address": aliceEVM.Hex(), "tokenId": twoPow64Plus1.String(), "time": "10"}},
		} {
			inBz, meth := packJSONCall(t, env.precompile, qm.method, qm.body)
			out, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, inBz, 1_000_000), true)
			require.NoError(t, err)
			unpacked, err = meth.Outputs.Unpack(out)
			require.NoError(t, err)
			require.Equal(t, "0", unpacked[0].(*big.Int).String(), "%s must NOT truncate tokenId 2^64+1 to 1", qm.method)
		}

		// 5. CollectionId = 2^64 + 1 (would truncate to 1 = colID!) MUST return collection not found!
		for _, methodName := range []string{GetCollectionMethod, GetBalanceAmountMethod, GetTotalSupplyMethod, GetBalanceForTokenMethod} {
			body := map[string]string{
				"collectionId":  twoPow64Plus1.String(),
				"address":       aliceEVM.Hex(),
				"tokenId":       "1",
				"ownershipTime": "10",
				"time":          "10",
			}
			inBz, _ := packJSONCall(t, env.precompile, methodName, body)
			_, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, inBz, 1_000_000), true)
			require.Error(t, err, "%s must NOT truncate collectionId 2^64+1 to 1", methodName)
		}

		// 6. 2^256 (overflow beyond uint256) in JSON MUST be rejected cleanly!
		overflowIn, _ := packJSONCall(t, env.precompile, GetBalanceAmountMethod, map[string]string{
			"collectionId":  colID.String(),
			"address":       aliceEVM.Hex(),
			"tokenId":       overflowU256.String(),
			"ownershipTime": "10",
		})
		_, err = env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, overflowIn, 1_000_000), true)
		require.Error(t, err, "tokenId = 2^256 must be rejected")
	})

	t.Run("invalid_utf8_zero_caller_and_non_20byte_bech32", func(t *testing.T) {
		// Invalid UTF-8 bytes packed as ABI string must never panic.
		badUTF8 := string([]byte{0xff, 0xfe, 0xfd, 0x00, '{', '"', 'a', '"', ':', '1', '}'})
		in, _ := env.precompile.ABI.Pack(SetCustomDataMethod, badUTF8)
		require.NotPanics(t, func() {
			_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 1_000_000), false)
			require.Error(t, err)
		})

		// Zero address caller must be rejected on mutating methods.
		validIn, _ := packJSONCall(t, env.precompile, SetCustomDataMethod,
			fmt.Sprintf(`{"collectionId":%q,"customData":"zero-caller"}`, colID))
		_, err := env.precompile.Execute(env.ctx, newPrecompileContract(common.Address{}, validIn, 1_000_000), false)
		require.Error(t, err)

		// Invalid bech32 and 32-byte module address rejected by convertBech32ToEvmAddress.
		for _, badB32 := range []string{"", "notbech32", "bb1invalid", sdk.AccAddress(bytes.Repeat([]byte{0xab}, 32)).String()} {
			bIn, packErr := env.precompile.ABI.Pack(ConvertBech32ToEvmAddressMethod, badB32)
			require.NoError(t, packErr)
			_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, bIn, 500_000), true)
			require.Error(t, err, "convertBech32ToEvmAddress must reject %q", badB32)
		}
	})
}

// FuzzPrecompileDifferential is a native Go fuzz target comparing identical randomized
// operation sequences executed via Path A (Native Cosmos MsgServer/QueryServer) and
// Path B (EVM Precompile 0x...1001).
func FuzzPrecompileDifferential(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})
	f.Add([]byte{1, 1, 2, 15, 14, 15, 3, 5, 4, 6, 15})
	f.Add([]byte{15, 11, 11, 12, 15, 7, 8, 9, 10, 13, 15})
	f.Add([]byte{2, 2, 5, 6, 14, 15})

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) == 0 || len(ops) > 24 {
			if len(ops) > 24 {
				ops = ops[:24]
			}
		}
		runDifferentialProgram(t, ops, 12)
	})
}

// FuzzPrecompileABICalldata fuzzes raw calldata, gas limits, readOnly flag, and caller
// against 0x...1001 RequiredGas + Execute: must NEVER panic, NEVER mutate KVStore on error
// or readOnly, and NEVER emit events on error or readOnly.
func FuzzPrecompileABICalldata(f *testing.F) {
	f.Add([]byte{}, uint64(0), false, byte(1))
	f.Add([]byte{0x01, 0x02, 0x03}, uint64(100), true, byte(1))
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x00}, uint64(1000), false, byte(0))

	// Seed with real method selectors + malformed / valid ABI tails.
	initDiffBase(f)
	seedPrecompile := NewPrecompile(&diffBaseKeeper, nil)
	for _, name := range []string{
		TransferTokensMethod, CreateCollectionMethod, ExecuteMultipleMethod,
		GetBalanceAmountMethod, GetTotalSupplyMethod, GetBalanceForTokenMethod,
		RangeContainsMethod, ConvertBech32ToEvmAddressMethod, GetBalanceForIdAndTimeMethod,
	} {
		m := seedPrecompile.ABI.Methods[name]
		f.Add(append([]byte(nil), m.ID...), uint64(50_000), false, byte(1))
		f.Add(append(append([]byte(nil), m.ID...), make([]byte, 96)...), uint64(1_000_000), true, byte(1))
	}

	f.Fuzz(func(t *testing.T, calldata []byte, gas uint64, readOnly bool, callerSel byte) {
		if len(calldata) > 16*1024 {
			calldata = calldata[:16*1024]
		}
		if gas > 10_000_000 {
			gas = gas % 10_000_000
		}

		env := newDiffEnv(t)
		var caller common.Address
		if callerSel%4 != 0 {
			caller = common.BytesToAddress([]byte{callerSel, 0x11, 0x22, 0x33})
		}

		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)

		// Must never panic in RequiredGas or Execute.
		_ = env.precompile.RequiredGas(calldata)
		_, err := executePrecompileMetered(env.ctx, env.precompile, caller, calldata, gas, readOnly)

		if err != nil || readOnly {
			assertKVSnapshotUnchanged(t, "fuzz calldata", beforeEntries, beforeHash, env.ctx, env.storeKey)
			require.Empty(t, env.ctx.EventManager().Events(), "failed or readOnly call must emit zero events")
		}
	})
}

// FuzzPrecompileJSONAndUint256Bounds fuzzes adversarial JSON payloads, invalid UTF-8,
// uint256 boundary values, and method dispatch across all JSON-taking methods.
func FuzzPrecompileJSONAndUint256Bounds(f *testing.F) {
	f.Add(byte(0), `{}`, true)
	f.Add(byte(1), `{"collectionId":"1","address":"0x0000000000000000000000000000000000000000","tokenId":"1","ownershipTime":"1"}`, true)
	f.Add(byte(2), `{"collectionId":"18446744073709551617","address":"bb1invalid","tokenId":"115792089237316195423570985008687907853269984665640564039457584007913129639936","ownershipTime":"-1"}`, true)
	f.Add(byte(3), string([]byte{0xff, 0xfe, '{', '"', 'a', '"', ':', '"', 0x00, '"', '}'}), false)
	f.Add(byte(4), `{"collectionId":"0","transfers":[{"from":"0x1111111111111111111111111111111111111111","toAddresses":[""],"balances":[{"amount":"115792089237316195423570985008687907853269984665640564039457584007913129639935"}]}]}`, false)

	jsonMethods := []string{
		TransferTokensMethod,
		CreateCollectionMethod,
		UniversalUpdateCollectionMethod,
		SetIncomingApprovalMethod,
		SetOutgoingApprovalMethod,
		UpdateUserApprovalsMethod,
		SetCustomDataMethod,
		GetCollectionMethod,
		GetBalanceMethod,
		GetBalanceAmountMethod,
		GetBalanceForTokenMethod,
		GetTotalSupplyMethod,
		GetCollectionStatsMethod,
		ResolveDenomMethod,
		GetDynamicStoreValueMethod,
		IsAddressReservedProtocolMethod,
	}

	f.Fuzz(func(t *testing.T, methodIdx byte, jsonStr string, readOnly bool) {
		if len(jsonStr) > 32*1024 {
			jsonStr = jsonStr[:32*1024]
		}
		env := newDiffEnv(t)
		aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
		methodName := jsonMethods[int(methodIdx)%len(jsonMethods)]
		m := env.precompile.ABI.Methods[methodName]

		packed, err := m.Inputs.Pack(jsonStr)
		if err != nil {
			return
		}
		input := append(append([]byte(nil), m.ID...), packed...)

		beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)
		_, execErr := executePrecompileMetered(env.ctx, env.precompile, aliceEVM, input, 3_000_000, readOnly)

		if readOnly && env.precompile.IsTransaction(&m) {
			require.Error(t, execErr, "readOnly must reject transaction method %s", methodName)
		}
		if execErr != nil || readOnly {
			assertKVSnapshotUnchanged(t, "fuzz json "+methodName, beforeEntries, beforeHash, env.ctx, env.storeKey)
			require.Empty(t, env.ctx.EventManager().Events(), "failed or readOnly JSON call must emit zero events")
		}
	})
}
