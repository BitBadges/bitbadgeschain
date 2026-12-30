package hooks

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/store/v2"
	"github.com/cosmos/cosmos-sdk/store/v2/gaskv"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

// kvMetrics tracks exact KVStore operations and byte volumes for quantitative gas proofs.
type kvMetrics struct {
	Gets       int
	Has        int
	Sets       int
	Deletes    int
	ReadBytes  int
	WriteBytes int
	Gas        uint64
}

type countingKVStore struct {
	storetypes.KVStore
	m *kvMetrics
}

func (s *countingKVStore) Get(key []byte) []byte {
	v := s.KVStore.Get(key)
	s.m.Gets++
	s.m.ReadBytes += len(v)
	return v
}

func (s *countingKVStore) Has(key []byte) bool {
	s.m.Has++
	return s.KVStore.Has(key)
}

func (s *countingKVStore) Set(key, value []byte) {
	s.m.Sets++
	s.m.WriteBytes += len(value)
	s.KVStore.Set(key, value)
}

func (s *countingKVStore) Delete(key []byte) {
	s.m.Deletes++
	s.KVStore.Delete(key)
}

type countingMultiStore struct {
	storetypes.MultiStore
	targetKey storetypes.StoreKey
	m         *kvMetrics
}

func (cms *countingMultiStore) GetKVStore(key storetypes.StoreKey) storetypes.KVStore {
	base := cms.MultiStore.GetKVStore(key)
	if key == cms.targetKey {
		return &countingKVStore{KVStore: base, m: cms.m}
	}
	return base
}

func newBenchmarkHooksEnv(t *testing.T, params ratelimittypes.Params) (*RateLimitOverrideHooks, keeper.Keeper, storetypes.StoreKey, storetypes.CommitMultiStore, *codec.ProtoCodec, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(ratelimittypes.StoreKey)
	db := dbm.NewMemDB()
	stateStore := store.NewCommitMultiStore(db, log.NewNopLogger())
	stateStore.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, stateStore.LoadLatestVersion())

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, mockBank{}, "cosmos1w6t0l7z0yerj49ehnqwqaayxqpe3u7e23edgma")
	ctx := sdk.NewContext(stateStore, cmtproto.Header{
		Height: 100,
		Time:   time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
	}, false, log.NewNopLogger())
	require.NoError(t, k.SetParams(ctx, params))
	return NewRateLimitOverrideHooks(k), k, storeKey, stateStore, cdc, ctx
}

// measureKV runs fn with a real KVGasConfig gas meter and a counting KVStore
// wrapper on storeKey, returning exact gas and KV operation counts.
func measureKV(baseCtx sdk.Context, stateStore storetypes.MultiStore, storeKey storetypes.StoreKey, fn func(sdk.Context)) kvMetrics {
	m := &kvMetrics{}
	cms := &countingMultiStore{MultiStore: stateStore, targetKey: storeKey, m: m}
	gm := storetypes.NewInfiniteGasMeter()
	ctx := baseCtx.WithMultiStore(cms).WithGasMeter(gm).WithKVGasConfig(storetypes.KVGasConfig())
	fn(ctx)
	m.Gas = gm.GasConsumed()
	return *m
}

// legacyOnRecvPacketOverride executes the exact pre-v37 OnRecvPacketOverride
// logic (legacy 0x03 protobuf UniqueSenders blob + redundant KV reads across
// CheckRateLimit -> updateTrackingAfterTransfer -> recordPendingTransfer)
// directly against KVStore for apples-to-apples gas & KV-op benchmarking.
func legacyOnRecvPacketOverride(
	cdc codec.BinaryCodec,
	storeKey storetypes.StoreKey,
	ctx sdk.Context,
	packet channeltypes.Packet,
	asyncAck bool,
) ibcexported.Acknowledgement {
	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		return nil
	}
	amount, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok {
		return nil
	}
	denom := extractDenomFromPacketOnRecv(packet, data.Denom)
	senderAddr := data.Sender
	channelID := packet.GetDestChannel()

	store := gaskv.NewStore(ctx.MultiStore().GetKVStore(storeKey), ctx.GasMeter(), ctx.KVGasConfig())

	getParams := func() ratelimittypes.Params {
		bz := store.Get(ratelimittypes.ParamsKey)
		if bz == nil {
			return ratelimittypes.DefaultParams()
		}
		var p ratelimittypes.Params
		cdc.MustUnmarshal(bz, &p)
		return p
	}
	winClock := func(tf ratelimittypes.TimeframeType, dur int64) (int64, int64) {
		if tf == ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK {
			return ctx.BlockHeight(), dur
		}
		return ctx.BlockTime().Unix(), ratelimittypes.TimeframeDurationInSeconds(tf, dur)
	}
	isExpired := func(now, ws, wd int64) bool {
		if now < ws || wd <= 0 {
			return true
		}
		return uint64(now)-uint64(ws) >= uint64(wd)
	}
	getFlowWin := func(ch, d string, tf ratelimittypes.TimeframeType, dur int64) (ratelimittypes.ChannelFlowWindow, bool) {
		bz := store.Get(ratelimittypes.ChannelFlowWindowKey(ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.ChannelFlowWindow{}, false
		}
		var w ratelimittypes.ChannelFlowWindow
		cdc.MustUnmarshal(bz, &w)
		return w, true
	}
	getFlow := func(ch, d string, tf ratelimittypes.TimeframeType, dur int64) ratelimittypes.ChannelFlow {
		bz := store.Get(ratelimittypes.ChannelFlowKey(ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.ChannelFlow{NetFlow: sdkmath.ZeroInt()}
		}
		var f ratelimittypes.ChannelFlow
		cdc.MustUnmarshal(bz, &f)
		return f
	}
	getUSWin := func(ch, d string, tf ratelimittypes.TimeframeType, dur int64) (ratelimittypes.ChannelFlowWindow, bool) {
		bz := store.Get(ratelimittypes.UniqueSendersWindowKey(ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.ChannelFlowWindow{}, false
		}
		var w ratelimittypes.ChannelFlowWindow
		cdc.MustUnmarshal(bz, &w)
		return w, true
	}
	getUS := func(ch, d string, tf ratelimittypes.TimeframeType, dur int64) ratelimittypes.UniqueSenders {
		bz := store.Get(ratelimittypes.UniqueSendersKey(ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.UniqueSenders{}
		}
		var us ratelimittypes.UniqueSenders
		cdc.MustUnmarshal(bz, &us)
		return us
	}
	getAddrWin := func(addr, ch, d string, tf ratelimittypes.TimeframeType, dur int64) (ratelimittypes.ChannelFlowWindow, bool) {
		bz := store.Get(ratelimittypes.AddressTransferWindowKey(addr, ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.ChannelFlowWindow{}, false
		}
		var w ratelimittypes.ChannelFlowWindow
		cdc.MustUnmarshal(bz, &w)
		return w, true
	}
	getAddrData := func(addr, ch, d string, tf ratelimittypes.TimeframeType, dur int64) ratelimittypes.AddressTransferData {
		bz := store.Get(ratelimittypes.AddressTransferDataKey(addr, ch, d, int32(tf), dur))
		if bz == nil {
			return ratelimittypes.AddressTransferData{TotalAmount: sdkmath.ZeroInt()}
		}
		var ad ratelimittypes.AddressTransferData
		cdc.MustUnmarshal(bz, &ad)
		return ad
	}

	// 1. Pre-v37 CheckRateLimit
	params := getParams()
	for _, cfg := range params.FindMatchingConfigs(channelID, denom) {
		flowCh := cfg.FlowChannelID(channelID)
		for _, limit := range cfg.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
			w, found := getFlowWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
			net := sdkmath.ZeroInt()
			if found && !isExpired(now, w.WindowStart, wd) {
				net = getFlow(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration).NetFlow
			}
			if net.Add(amount).Abs().GT(limit.MaxAmount) {
				return ratelimittypes.NewCustomErrorAcknowledgement("supply shift exceeded")
			}
		}
		if senderAddr != "" {
			for _, limit := range cfg.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue
				}
				now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
				w, found := getUSWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				var senders []string
				if found && !isExpired(now, w.WindowStart, wd) {
					senders = getUS(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration).Senders
				}
				exists := false
				for _, s := range senders {
					if s == senderAddr {
						exists = true
						break
					}
				}
				if !exists && int64(len(senders)) >= limit.MaxUniqueSenders {
					return ratelimittypes.NewCustomErrorAcknowledgement("unique sender exceeded")
				}
			}
			for _, limit := range cfg.AddressLimits {
				now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
				w, found := getAddrWin(senderAddr, flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				var cnt int64
				tot := sdkmath.ZeroInt()
				if found && !isExpired(now, w.WindowStart, wd) {
					ad := getAddrData(senderAddr, flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
					cnt = ad.TransferCount
					tot = ad.TotalAmount
				}
				if limit.MaxTransfers > 0 && cnt+1 > limit.MaxTransfers {
					return ratelimittypes.NewCustomErrorAcknowledgement("addr count exceeded")
				}
				if !limit.MaxAmount.IsZero() && tot.Add(amount).GT(limit.MaxAmount) {
					return ratelimittypes.NewCustomErrorAcknowledgement("addr amount exceeded")
				}
			}
		}
	}

	// 2. Pre-v37 updateTrackingAfterTransfer (re-reads Params + all windows/state)
	params2 := getParams()
	for _, cfg := range params2.FindMatchingConfigs(channelID, denom) {
		flowCh := cfg.FlowChannelID(channelID)
		for _, limit := range cfg.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
			w, found := getFlowWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
			if !found || isExpired(now, w.WindowStart, wd) {
				store.Set(ratelimittypes.ChannelFlowWindowKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.ChannelFlowWindow{WindowStart: now, WindowDuration: wd}))
				store.Set(ratelimittypes.ChannelFlowKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.ChannelFlow{NetFlow: sdkmath.ZeroInt()}))
			}
			f := getFlow(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
			f.NetFlow = f.NetFlow.Add(amount)
			store.Set(ratelimittypes.ChannelFlowKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&f))
		}
		if senderAddr != "" {
			for _, limit := range cfg.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue
				}
				now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
				// ResetUniqueSendersWindow called in updateTrackingAfterTransfer
				w, found := getUSWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				if !found || isExpired(now, w.WindowStart, wd) {
					store.Set(ratelimittypes.UniqueSendersWindowKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.ChannelFlowWindow{WindowStart: now, WindowDuration: wd}))
					store.Set(ratelimittypes.UniqueSendersKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.UniqueSenders{}))
				}
				// ResetUniqueSendersWindow called AGAIN inside AddUniqueSender
				w, found = getUSWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				if !found || isExpired(now, w.WindowStart, wd) {
					store.Set(ratelimittypes.UniqueSendersWindowKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.ChannelFlowWindow{WindowStart: now, WindowDuration: wd}))
					store.Set(ratelimittypes.UniqueSendersKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.UniqueSenders{}))
				}
				us := getUS(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				exists := false
				for _, s := range us.Senders {
					if s == senderAddr {
						exists = true
						break
					}
				}
				if !exists {
					us.Senders = append(us.Senders, senderAddr)
					store.Set(ratelimittypes.UniqueSendersKey(flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&us))
				}
			}
			for _, limit := range cfg.AddressLimits {
				now, wd := winClock(limit.TimeframeType, limit.TimeframeDuration)
				w, found := getAddrWin(senderAddr, flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				if !found || isExpired(now, w.WindowStart, wd) {
					store.Set(ratelimittypes.AddressTransferWindowKey(senderAddr, flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.ChannelFlowWindow{WindowStart: now, WindowDuration: wd}))
					store.Set(ratelimittypes.AddressTransferDataKey(senderAddr, flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ratelimittypes.AddressTransferData{TotalAmount: sdkmath.ZeroInt()}))
				}
				ad := getAddrData(senderAddr, flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				ad.TransferCount++
				ad.TotalAmount = ad.TotalAmount.Add(amount.Abs())
				store.Set(ratelimittypes.AddressTransferDataKey(senderAddr, flowCh, denom, int32(limit.TimeframeType), limit.TimeframeDuration), cdc.MustMarshal(&ad))
			}
		}
	}

	// 3. Pre-v37 recordPendingTransfer (if async ack)
	if asyncAck {
		params3 := getParams()
		for _, cfg := range params3.FindMatchingConfigs(channelID, denom) {
			flowCh := cfg.FlowChannelID(channelID)
			sScope := keeper.PendingScopeForConfig(ratelimittypes.PendingSendScopeSupplyShift, cfg)
			aScope := keeper.PendingScopeForConfig(ratelimittypes.PendingSendScopeAddress, cfg)
			for _, limit := range cfg.SupplyShiftLimits {
				if limit.MaxAmount.IsZero() {
					continue
				}
				w, _ := getFlowWin(flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
				store.Set(ratelimittypes.PendingReceiveKey(packet.GetDestPort(), channelID, packet.GetSequence(), sScope, int32(limit.TimeframeType), limit.TimeframeDuration), sdk.Uint64ToBigEndian(uint64(w.WindowStart)))
			}
			if senderAddr != "" {
				for _, limit := range cfg.AddressLimits {
					w, _ := getAddrWin(senderAddr, flowCh, denom, limit.TimeframeType, limit.TimeframeDuration)
					store.Set(ratelimittypes.PendingReceiveKey(packet.GetDestPort(), channelID, packet.GetSequence(), aScope, int32(limit.TimeframeType), limit.TimeframeDuration), sdk.Uint64ToBigEndian(uint64(w.WindowStart)))
				}
			}
		}
		return nil
	}
	return channeltypes.NewResultAcknowledgement([]byte{1})
}

func makeRecvPacket(t *testing.T, seq uint64, sender, amount string) channeltypes.Packet {
	t.Helper()
	data := transfertypes.FungibleTokenPacketData{
		Denom:    testDenom,
		Amount:   amount,
		Sender:   sender,
		Receiver: "bb1receiver000000000000000000000000000000",
	}
	bz, err := json.Marshal(data)
	require.NoError(t, err)
	return channeltypes.Packet{
		Sequence:           seq,
		SourcePort:         "transfer",
		SourceChannel:      "channel-0",
		DestinationPort:    "transfer",
		DestinationChannel: "channel-99",
		Data:               bz,
		TimeoutHeight:      clienttypes.Height{RevisionNumber: 0, RevisionHeight: 9999},
	}
}

func TestV37GasAndKVReductionProof_32And1000Senders(t *testing.T) {
	samplePkt := makeRecvPacket(t, 1, "cosmos1sender000000000000000000000000000000", "100")
	localDenom := extractDenomFromPacketOnRecv(samplePkt, testDenom)

	params := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{{
			ChannelId: "channel-99",
			Denom:     localDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{
				{
					MaxAmount:         sdkmath.NewInt(100_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				},
				{
					MaxAmount:         sdkmath.NewInt(1_000_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
					TimeframeDuration: 1,
				},
			},
			UniqueSenderLimits: []ratelimittypes.UniqueSenderLimit{
				{
					MaxUniqueSenders:  5000,
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
					TimeframeDuration: 1,
				},
			},
			AddressLimits: []ratelimittypes.AddressLimit{
				{
					MaxTransfers:      100,
					MaxAmount:         sdkmath.NewInt(10_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				},
				{
					MaxTransfers:      500,
					MaxAmount:         sdkmath.NewInt(100_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
					TimeframeDuration: 1,
				},
			},
		}},
	}

	var gasAt32New, gasAt1000New uint64

	for _, n := range []int{32, 1000} {
		t.Run(fmt.Sprintf("senders_%d", n), func(t *testing.T) {
			// Setup BEFORE (legacy) and AFTER (v37) stores with N active senders already in window.
			_, _, legKey, legMS, legCdc, legCtx := newBenchmarkHooksEnv(t, params)
			hooks, _, optKey, optMS, _, optCtx := newBenchmarkHooksEnv(t, params)

			syncApp := &receiveModule{ack: channeltypes.NewResultAcknowledgement([]byte{1})}
			ics4 := ibchooks.NewICS4Middleware(stubChannel{}, hooks)
			syncIM := ibchooks.NewIBCMiddleware(syncApp, &ics4)
			asyncIM := ibchooks.NewIBCMiddleware(&receiveModule{ack: nil}, &ics4)

			// Seed N unique senders in both environments.
			for i := 0; i < n; i++ {
				sender := fmt.Sprintf("cosmos1sender%030d", i)
				pkt := makeRecvPacket(t, uint64(i+1), sender, "100")
				ack := legacyOnRecvPacketOverride(legCdc, legKey, legCtx, pkt, false)
				require.True(t, ack.Success())
				ack2 := syncIM.OnRecvPacket(optCtx, "ics20-1", pkt, nil)
				require.True(t, ack2.Success())
			}

			// Measure NEW sender (N+1) on sync OnRecvPacketOverride.
			newSender := fmt.Sprintf("cosmos1sender%030d", n+1)
			newPkt := makeRecvPacket(t, uint64(n+1), newSender, "250")
			beforeNew := measureKV(legCtx, legMS, legKey, func(ctx sdk.Context) {
				ack := legacyOnRecvPacketOverride(legCdc, legKey, ctx, newPkt, false)
				require.True(t, ack.Success())
			})
			afterNew := measureKV(optCtx, optMS, optKey, func(ctx sdk.Context) {
				ack := syncIM.OnRecvPacket(ctx, "ics20-1", newPkt, nil)
				require.True(t, ack.Success())
			})

			// Measure REPEAT sender (sender 0, already in set & already has active address windows) on sync recv.
			repPkt := makeRecvPacket(t, uint64(n+2), fmt.Sprintf("cosmos1sender%030d", 0), "250")
			beforeRep := measureKV(legCtx, legMS, legKey, func(ctx sdk.Context) {
				ack := legacyOnRecvPacketOverride(legCdc, legKey, ctx, repPkt, false)
				require.True(t, ack.Success())
			})
			afterRep := measureKV(optCtx, optMS, optKey, func(ctx sdk.Context) {
				ack := syncIM.OnRecvPacket(ctx, "ics20-1", repPkt, nil)
				require.True(t, ack.Success())
			})

			// Measure ASYNC recv (records pending receive windows too) for repeat sender.
			asyncPkt := makeRecvPacket(t, uint64(n+3), fmt.Sprintf("cosmos1sender%030d", 1), "250")
			beforeAsync := measureKV(legCtx, legMS, legKey, func(ctx sdk.Context) {
				ack := legacyOnRecvPacketOverride(legCdc, legKey, ctx, asyncPkt, true)
				require.Nil(t, ack)
			})
			afterAsync := measureKV(optCtx, optMS, optKey, func(ctx sdk.Context) {
				ack := asyncIM.OnRecvPacket(ctx, "ics20-1", asyncPkt, nil)
				require.Nil(t, ack)
			})

			t.Logf("[N=%d NEW SYNC]   BEFORE: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | AFTER: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | gas_delta=%.1f%%",
				n, beforeNew.Gas, beforeNew.Gets, beforeNew.Has, beforeNew.Sets, beforeNew.ReadBytes, beforeNew.WriteBytes,
				afterNew.Gas, afterNew.Gets, afterNew.Has, afterNew.Sets, afterNew.ReadBytes, afterNew.WriteBytes,
				100.0*(float64(afterNew.Gas)-float64(beforeNew.Gas))/float64(beforeNew.Gas))
			t.Logf("[N=%d REP SYNC]   BEFORE: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | AFTER: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | gas_delta=%.1f%%",
				n, beforeRep.Gas, beforeRep.Gets, beforeRep.Has, beforeRep.Sets, beforeRep.ReadBytes, beforeRep.WriteBytes,
				afterRep.Gas, afterRep.Gets, afterRep.Has, afterRep.Sets, afterRep.ReadBytes, afterRep.WriteBytes,
				100.0*(float64(afterRep.Gas)-float64(beforeRep.Gas))/float64(beforeRep.Gas))
			t.Logf("[N=%d REP ASYNC]  BEFORE: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | AFTER: gas=%d gets=%d has=%d sets=%d readB=%d writeB=%d | gas_delta=%.1f%%",
				n, beforeAsync.Gas, beforeAsync.Gets, beforeAsync.Has, beforeAsync.Sets, beforeAsync.ReadBytes, beforeAsync.WriteBytes,
				afterAsync.Gas, afterAsync.Gets, afterAsync.Has, afterAsync.Sets, afterAsync.ReadBytes, afterAsync.WriteBytes,
				100.0*(float64(afterAsync.Gas)-float64(beforeAsync.Gas))/float64(beforeAsync.Gas))

			// Assertions proving dramatic gas, KV-read, and WriteBytes reductions.
			require.Less(t, afterNew.Gets+afterNew.Has, beforeNew.Gets, "total read/has ops must drop significantly")
			require.Less(t, afterRep.Gets+afterRep.Has, beforeRep.Gets/2+1, "repeat sender reads must drop by ~50%%+")
			require.Less(t, afterAsync.Gets+afterAsync.Has, beforeAsync.Gets/2, "async recv reads must drop by >50%%")

			if n == 32 {
				gasAt32New = afterNew.Gas
				require.Less(t, float64(afterNew.Gas), float64(beforeNew.Gas)*0.50, "at 32 senders, gas must drop by >50%%")
				require.Less(t, afterNew.WriteBytes, beforeNew.WriteBytes/10, "at 32 senders, WriteBytes must drop by >90%%")
			}
			if n == 1000 {
				gasAt1000New = afterNew.Gas
				require.Greater(t, beforeNew.Gas, uint64(1_600_000), "baseline at 1,000 senders must exhibit >1.6M gas cliff")
				require.Less(t, afterNew.Gas, uint64(60_000), "v37 gas at 1,000 senders must stay flat O(1) (<60k gas)")
				require.Less(t, float64(afterNew.Gas), float64(beforeNew.Gas)*0.04, "at 1,000 senders, gas must drop by >96%%")
				require.Less(t, afterNew.WriteBytes, 100, "v37 WriteBytes at 1,000 senders must stay O(1)")
			}
		})
	}

	// Confirm O(1) scaling between 32 and 1,000 unique senders (tiny varint difference only).
	diff := int64(gasAt1000New) - int64(gasAt32New)
	if diff < 0 {
		diff = -diff
	}
	require.Less(t, diff, int64(500), "gas must be flat O(1) from 32 to 1,000 senders (32=%d, 1000=%d)", gasAt32New, gasAt1000New)
}

// reentrantRecvModule simulates Packet Forward Middleware (PFM) or custom-hooks
// invoking SendPacketOverride on the same wildcard/channel during OnRecvPacket.
type reentrantRecvModule struct {
	noopIBCModule
	hooks   *RateLimitOverrideHooks
	ics4    ibchooks.ICS4Middleware
	sendPkt channeltypes.Packet
	err     error
}

func (m *reentrantRecvModule) OnRecvPacket(ctx sdk.Context, _ string, _ channeltypes.Packet, _ sdk.AccAddress) ibcexported.Acknowledgement {
	_, m.err = m.hooks.SendPacketOverride(m.ics4, ctx, m.sendPkt.SourcePort, m.sendPkt.SourceChannel, m.sendPkt.TimeoutHeight, m.sendPkt.TimeoutTimestamp, m.sendPkt.Data)
	return channeltypes.NewResultAcknowledgement([]byte{1})
}

func TestV37OnRecvPacketOverride_ReentrantMutationFallback(t *testing.T) {
	h, k, ctx := newTestHooks(t)
	packet := buildICS20Packet(t, "500")
	localDenom := extractDenomFromPacketOnRecv(packet, testDenom)

	// Wildcard config matches both inbound recv (channel-99) and re-entrant outbound send (channel-0).
	params := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{{
			ChannelId: "",
			Denom:     localDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
				MaxAmount:         sdkmath.NewInt(10_000),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 1000,
			}},
			AddressLimits: []ratelimittypes.AddressLimit{{
				MaxTransfers:      10,
				MaxAmount:         sdkmath.NewInt(10_000),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 1000,
			}},
		}},
	}
	require.NoError(t, k.SetParams(ctx, params))

	// Build an outbound packet whose extractDenomFromPacketOnSend equals localDenom (native-style matching test).
	outData := transfertypes.FungibleTokenPacketData{
		Denom:    localDenom,
		Amount:   "200",
		Sender:   testSender,
		Receiver: "cosmos1dest",
	}
	outBz, err := json.Marshal(outData)
	require.NoError(t, err)
	outPkt := channeltypes.Packet{
		Sequence:      7,
		SourcePort:    "transfer",
		SourceChannel: "channel-0",
		Data:          outBz,
	}

	ics4 := ibchooks.NewICS4Middleware(stubChannel{seq: 7}, h)
	app := &reentrantRecvModule{hooks: h, ics4: ics4, sendPkt: outPkt}
	im := ibchooks.NewIBCMiddleware(app, &ics4)

	ack := im.OnRecvPacket(ctx, "ics20-1", packet, nil)
	require.True(t, ack.Success())
	require.NoError(t, app.err)

	// Re-entrant send recorded -200, then recv recorded +500 -> net flow MUST be +300 (NOT +500!).
	flow, found := k.GetChannelFlowWithTimeframe(ctx, "", localDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	require.True(t, found)
	require.Equal(t, sdkmath.NewInt(300), flow.NetFlow, "re-entrant mutation must not be overwritten by stale snapshot")

	// Address tracking must reflect BOTH transfers (count=2, totalAmount=700).
	addrData, found := k.GetAddressTransferData(ctx, testSender, "", localDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	require.True(t, found)
	require.Equal(t, int64(2), addrData.TransferCount)
	require.Equal(t, sdkmath.NewInt(700), addrData.TotalAmount)
}

func TestV37SendPacketOverride_GasAndKVReduction(t *testing.T) {
	params := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{{
			ChannelId: testChannelID,
			Denom:     testDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{
				{
					MaxAmount:         sdkmath.NewInt(10_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				},
				{
					MaxAmount:         sdkmath.NewInt(100_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
					TimeframeDuration: 1,
				},
			},
			AddressLimits: []ratelimittypes.AddressLimit{
				{
					MaxTransfers:      100,
					MaxAmount:         sdkmath.NewInt(10_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				},
				{
					MaxTransfers:      500,
					MaxAmount:         sdkmath.NewInt(100_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
					TimeframeDuration: 1,
				},
			},
		}},
	}

	h, k, storeKey, stateStore, _, baseCtx := newBenchmarkHooksEnv(t, params)

	// Warm up windows with packet #1.
	sendOutbound(t, h, baseCtx, "500", 1)

	// Steady-state outbound send #2: should use only 1 Params Get + 4 Flow (2W+2F) + 4 Addr (2W+2D) = 9 Gets total
	// (down from 23 Gets before v37!).
	pkt := buildICS20Packet(t, "500")
	pkt.Sequence = 2
	m := measureKV(baseCtx, stateStore, storeKey, func(ctx sdk.Context) {
		ics4 := ibchooks.NewICS4Middleware(stubChannel{seq: 2}, nil)
		seq, err := h.SendPacketOverride(ics4, ctx, pkt.SourcePort, pkt.SourceChannel, pkt.TimeoutHeight, pkt.TimeoutTimestamp, pkt.Data)
		require.NoError(t, err)
		require.Equal(t, uint64(2), seq)
	})

	t.Logf("[SendPacketOverride steady-state] gas=%d gets=%d sets=%d readB=%d writeB=%d", m.Gas, m.Gets, m.Sets, m.ReadBytes, m.WriteBytes)
	require.Equal(t, 9, m.Gets, "steady-state SendPacketOverride with 2 supply + 2 address limits must do exactly 9 Gets (was 23)")
	require.Equal(t, 8, m.Sets, "steady-state SendPacketOverride must write 2 flows + 2 addr data + 4 pending records = 8 Sets")

	// Verify state integrity & timeout refund parity.
	flowH, _ := k.GetChannelFlowWithTimeframe(baseCtx, testChannelID, testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR, 1)
	require.Equal(t, sdkmath.NewInt(-1000), flowH.NetFlow)

	require.NoError(t, h.OnTimeoutPacketOverride(newTestMiddleware(), baseCtx, testChannelID, pkt, sdk.AccAddress{}))
	flowH, _ = k.GetChannelFlowWithTimeframe(baseCtx, testChannelID, testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR, 1)
	require.Equal(t, sdkmath.NewInt(-500), flowH.NetFlow)
}

func TestV37Hooks_FullLifecycleParity_1_32_1000(t *testing.T) {
	samplePkt := makeRecvPacket(t, 1, "cosmos1sender000000000000000000000000000000", "100")
	localDenom := extractDenomFromPacketOnRecv(samplePkt, testDenom)

	for _, maxSenders := range []int{1, 32, 1000} {
		t.Run(fmt.Sprintf("senders_%d", maxSenders), func(t *testing.T) {
			params := ratelimittypes.Params{
				RateLimits: []ratelimittypes.RateLimitConfig{{
					ChannelId: "channel-99",
					Denom:     localDenom,
					SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
						MaxAmount:         sdkmath.NewInt(int64(maxSenders*100 + 500)),
						TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
						TimeframeDuration: 1,
					}},
					UniqueSenderLimits: []ratelimittypes.UniqueSenderLimit{{
						MaxUniqueSenders:  int64(maxSenders),
						TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
						TimeframeDuration: 1,
					}},
					AddressLimits: []ratelimittypes.AddressLimit{{
						MaxTransfers:      3,
						MaxAmount:         sdkmath.NewInt(1000),
						TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
						TimeframeDuration: 1,
					}},
				}},
			}

			hooks, k, _, _, _, ctx := newBenchmarkHooksEnv(t, params)
			ics4 := ibchooks.NewICS4Middleware(stubChannel{}, hooks)
			syncIM := ibchooks.NewIBCMiddleware(&receiveModule{ack: channeltypes.NewResultAcknowledgement([]byte{1})}, &ics4)
			asyncIM := ibchooks.NewIBCMiddleware(&receiveModule{ack: nil}, &ics4)

			// 1. Inflow from maxSenders distinct senders succeeds.
			for i := 0; i < maxSenders; i++ {
				sender := fmt.Sprintf("cosmos1sender%030d", i)
				pkt := makeRecvPacket(t, uint64(i+1), sender, "100")
				ack := syncIM.OnRecvPacket(ctx, "ics20-1", pkt, nil)
				require.True(t, ack.Success())
			}

			// 2. New sender N+1 is rejected by UniqueSenderLimits.
			overflowPkt := makeRecvPacket(t, uint64(maxSenders+1), fmt.Sprintf("cosmos1sender%030d", maxSenders+1), "100")
			ack := syncIM.OnRecvPacket(ctx, "ics20-1", overflowPkt, nil)
			require.False(t, ack.Success())

			// 3. Existing sender 0 can still send async recv, and an error ack refunds flow & address count.
			repSender := fmt.Sprintf("cosmos1sender%030d", 0)
			asyncPkt := makeRecvPacket(t, uint64(maxSenders+2), repSender, "200")
			require.Nil(t, asyncIM.OnRecvPacket(ctx, "ics20-1", asyncPkt, nil))

			flow, _ := k.GetChannelFlowWithTimeframe(ctx, "channel-99", localDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY, 1)
			require.Equal(t, sdkmath.NewInt(int64(maxSenders*100+200)), flow.NetFlow)

			errAck := channeltypes.NewErrorAcknowledgement(transfertypes.ErrReceiveDisabled)
			require.NoError(t, ics4.WriteAcknowledgement(ctx, asyncPkt, errAck))
			flow, _ = k.GetChannelFlowWithTimeframe(ctx, "channel-99", localDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY, 1)
			require.Equal(t, sdkmath.NewInt(int64(maxSenders*100)), flow.NetFlow)

			// 4. Advance past 1-day window: sender N+1 is now accepted.
			nextDayCtx := ctx.WithBlockHeight(ctx.BlockHeight() + 1).WithBlockTime(ctx.BlockTime().Add(24 * time.Hour))
			ack = syncIM.OnRecvPacket(nextDayCtx, "ics20-1", overflowPkt, nil)
			require.True(t, ack.Success())

			cnt, ok := k.GetUniqueSenderCount(nextDayCtx, "channel-99", localDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY, 1)
			require.True(t, ok)
			require.Equal(t, uint64(1), cnt)
		})
	}
}
