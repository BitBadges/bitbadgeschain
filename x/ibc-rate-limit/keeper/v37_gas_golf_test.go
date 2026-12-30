package keeper_test

import (
	"fmt"
	"math"
	"sort"
	"testing"
	"time"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"
	ratelimitmodule "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/module"
	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

func setupV37Keeper(t *testing.T) (keeper.Keeper, storetypes.StoreKey, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	db := dbm.NewMemDB()
	stateStore := store.NewCommitMultiStore(db, log.NewNopLogger())
	stateStore.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, stateStore.LoadLatestVersion())

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := keeper.NewKeeper(cdc, storeKey, &MockBankKeeper{supplies: make(map[string]sdk.Coin)}, "cosmos1w6t0l7z0yerj49ehnqwqaayxqpe3u7e23edgma")
	ctx := sdk.NewContext(stateStore, cmtproto.Header{
		Height: 100,
		Time:   time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
	}, false, log.NewNopLogger())
	return k, storeKey, ctx
}

func TestV37EncodeDecodeUniqueSenderMeta(t *testing.T) {
	cases := []struct {
		ws, wd int64
		count  uint64
	}{
		{0, 1, 0},
		{100, 1000, 32},
		{1700000000, 86400, 1000},
		{1700000000, 86400, 100000},
		{math.MaxInt64, math.MaxInt64, math.MaxUint64},
	}
	for _, tc := range cases {
		bz := types.EncodeUniqueSenderMeta(tc.ws, tc.wd, tc.count)
		ws, wd, c, ok := types.DecodeUniqueSenderMeta(bz)
		require.True(t, ok)
		require.Equal(t, tc.ws, ws)
		require.Equal(t, tc.wd, wd)
		require.Equal(t, tc.count, c)
	}

	// Malformed inputs must fail cleanly.
	for _, bad := range [][]byte{
		nil,
		{},
		{0x01},
		{0x01, 0x02},
		{0x01, 0x02, 0x03, 0x04}, // trailing byte
		{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x02}, // uvarint overflow
	} {
		_, _, _, ok := types.DecodeUniqueSenderMeta(bad)
		require.False(t, ok, "expected malformed meta %x to fail", bad)
	}
}

func TestV37UniqueSenders_1_32_1000_EnforcementRolloverAndPruning(t *testing.T) {
	for _, maxSenders := range []int{1, 32, 1000} {
		t.Run(fmt.Sprintf("senders_%d", maxSenders), func(t *testing.T) {
			k, storeKey, ctx := setupV37Keeper(t)
			channelID := "channel-0"
			denom := "uatom"
			tfType := types.TimeframeType_TIMEFRAME_TYPE_DAY
			tfDur := int64(1)

			params := types.Params{
				RateLimits: []types.RateLimitConfig{{
					ChannelId: channelID,
					Denom:     denom,
					UniqueSenderLimits: []types.UniqueSenderLimit{{
						MaxUniqueSenders:  int64(maxSenders),
						TimeframeType:     tfType,
						TimeframeDuration: tfDur,
					}},
				}},
			}
			require.NoError(t, k.SetParams(ctx, params))

			expected := make([]string, maxSenders)
			for i := 0; i < maxSenders; i++ {
				sender := fmt.Sprintf("cosmos1sender%030d", i)
				expected[i] = sender
				ack, snap := k.CheckRateLimitWithSnapshot(ctx, channelID, denom, sdkmath.NewInt(10), true, sender)
				require.True(t, ack.Success(), "sender %d should pass", i)
				k.ApplyTransferTracking(ctx, "transfer", channelID, uint64(i+1), denom, sdkmath.NewInt(10), true, sender, false, snap)
			}

			// Verify O(1) count and membership parity.
			cnt, found := k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
			require.True(t, found)
			require.Equal(t, uint64(maxSenders), cnt)

			// Verify legacy 0x03 blob was NEVER written.
			require.Nil(t, ctx.KVStore(storeKey).Get(types.UniqueSendersKey(channelID, denom, int32(tfType), tfDur)))

			// Verify cap rejection for sender N+1.
			overflowSender := fmt.Sprintf("cosmos1sender%030d", maxSenders+1)
			ack := k.CheckRateLimit(ctx, channelID, denom, sdkmath.NewInt(10), true, overflowSender)
			require.False(t, ack.Success(), "sender %d+1 must be rejected at cap", maxSenders)

			// Verify repeat senders (first, middle, last) are STILL accepted at cap and do not inflate count.
			for _, idx := range []int{0, maxSenders / 2, maxSenders - 1} {
				rep := expected[idx]
				require.True(t, k.HasUniqueSender(ctx, channelID, denom, rep, tfType, tfDur))
				ack, snap := k.CheckRateLimitWithSnapshot(ctx, channelID, denom, sdkmath.NewInt(10), true, rep)
				require.True(t, ack.Success(), "repeat sender %s must be allowed at cap", rep)
				k.ApplyTransferTracking(ctx, "transfer", channelID, 99999, denom, sdkmath.NewInt(10), true, rep, false, snap)
			}
			cnt, _ = k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
			require.Equal(t, uint64(maxSenders), cnt)

			// Verify GetUniqueSenders returns all senders in deterministic sorted order.
			gotList, ok := k.GetUniqueSenders(ctx, channelID, denom, tfType, tfDur)
			require.True(t, ok)
			sort.Strings(expected)
			require.Equal(t, expected, gotList.Senders)

			// Advance past 1-day window and confirm O(1) rollover.
			oldWindowStart := ctx.BlockTime().Unix()
			nextDayCtx := ctx.WithBlockHeight(ctx.BlockHeight() + 1).WithBlockTime(ctx.BlockTime().Add(24 * time.Hour))
			rolloverGasCtx := nextDayCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ack, snap := k.CheckRateLimitWithSnapshot(rolloverGasCtx, channelID, denom, sdkmath.NewInt(10), true, overflowSender)
			require.True(t, ack.Success(), "new window must allow new sender")
			k.ApplyTransferTracking(rolloverGasCtx, "transfer", channelID, 100000, denom, sdkmath.NewInt(10), true, overflowSender, false, snap)
			// Rollover gas must stay O(1) regardless of whether previous window had 1 or 1,000 senders.
			require.Less(t, rolloverGasCtx.GasMeter().GasConsumed(), uint64(25_000),
				"rollover must be O(1) in user tx gas even after %d senders", maxSenders)

			cnt, _ = k.GetUniqueSenderCount(nextDayCtx, channelID, denom, tfType, tfDur)
			require.Equal(t, uint64(1), cnt)
			require.True(t, k.HasUniqueSender(nextDayCtx, channelID, denom, overflowSender, tfType, tfDur))
			require.False(t, k.HasUniqueSender(nextDayCtx, channelID, denom, expected[0], tfType, tfDur))

			// Verify stale window was queued under 0x0b and bounded EndBlock pruning drains it completely.
			staleKey := types.StaleUniqueSendersWindowKey(channelID, denom, int32(tfType), tfDur, oldWindowStart)
			require.NotNil(t, nextDayCtx.KVStore(storeKey).Get(staleKey))

			totalPruned := 0
			am := ratelimitmodule.NewAppModule(codec.NewProtoCodec(codectypes.NewInterfaceRegistry()), k)
			for step := 0; step < 10; step++ {
				if nextDayCtx.KVStore(storeKey).Get(staleKey) == nil {
					break
				}
				// Verify AppModule.EndBlock invokes bounded pruning on step 0, and
				// PruneStaleUniqueSenderWindows drains any remainder.
				if step == 0 {
					require.NoError(t, am.EndBlock(nextDayCtx))
					if maxSenders <= keeper.DefaultMaxStaleUniqueSenderPrunesPerBlock {
						totalPruned += maxSenders
					} else {
						totalPruned += keeper.DefaultMaxStaleUniqueSenderPrunesPerBlock
					}
				} else {
					totalPruned += k.PruneStaleUniqueSenderWindows(nextDayCtx, keeper.DefaultMaxStaleUniqueSenderPrunesPerBlock)
				}
			}
			require.Equal(t, maxSenders, totalPruned)
			require.Nil(t, nextDayCtx.KVStore(storeKey).Get(staleKey), "stale queue entry must be deleted after draining")

			// Verify zero stale 0x0a entries remain for oldWindowStart while active window marker is untouched.
			oldPrefix := types.UniqueSenderMemberWindowPrefix(channelID, denom, int32(tfType), tfDur, oldWindowStart)
			it := storetypes.KVStorePrefixIterator(nextDayCtx.KVStore(storeKey), oldPrefix)
			require.False(t, it.Valid(), "all stale member markers must be pruned")
			it.Close()
			require.True(t, k.HasUniqueSender(nextDayCtx, channelID, denom, overflowSender, tfType, tfDur))
		})
	}
}

func TestV37LegacyCoexistenceAndPromotion(t *testing.T) {
	k, storeKey, ctx := setupV37Keeper(t)
	channelID := "channel-0"
	denom := "uatom"
	tfType := types.TimeframeType_TIMEFRAME_TYPE_BLOCK
	tfDur := int64(1000)

	params := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: channelID,
			Denom:     denom,
			UniqueSenderLimits: []types.UniqueSenderLimit{{
				MaxUniqueSenders:  33,
				TimeframeType:     tfType,
				TimeframeDuration: tfDur,
			}},
		}},
	}
	require.NoError(t, k.SetParams(ctx, params))

	// Seed pre-v37 legacy 0x04 + 0x03 state with 32 senders.
	legacySenders := make([]string, 32)
	for i := 0; i < 32; i++ {
		legacySenders[i] = fmt.Sprintf("cosmos1legacy%030d", i)
	}
	k.SetUniqueSendersWindow(ctx, channelID, denom, tfType, tfDur, types.ChannelFlowWindow{
		WindowStart:    ctx.BlockHeight(),
		WindowDuration: tfDur,
	})
	k.SetUniqueSenders(ctx, channelID, denom, tfType, tfDur, types.UniqueSenders{Senders: legacySenders})

	// Before promotion: count, membership, and GetUniqueSenders work seamlessly from legacy 0x03.
	cnt, ok := k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
	require.True(t, ok)
	require.Equal(t, uint64(32), cnt)
	require.True(t, k.HasUniqueSender(ctx, channelID, denom, legacySenders[15], tfType, tfDur))
	require.False(t, k.HasUniqueSender(ctx, channelID, denom, "cosmos1new33", tfType, tfDur))

	// Repeat sender does not mutate or inflate count.
	ack, snap := k.CheckRateLimitWithSnapshot(ctx, channelID, denom, sdkmath.NewInt(5), true, legacySenders[0])
	require.True(t, ack.Success())
	k.ApplyTransferTracking(ctx, "transfer", channelID, 1, denom, sdkmath.NewInt(5), true, legacySenders[0], false, snap)
	cnt, _ = k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
	require.Equal(t, uint64(32), cnt)

	// New sender #33 promotes cleanly to 0x09 + 0x0a and deletes legacy 0x03.
	ack, snap = k.CheckRateLimitWithSnapshot(ctx, channelID, denom, sdkmath.NewInt(5), true, "cosmos1new33")
	require.True(t, ack.Success())
	k.ApplyTransferTracking(ctx, "transfer", channelID, 2, denom, sdkmath.NewInt(5), true, "cosmos1new33", false, snap)

	require.Nil(t, ctx.KVStore(storeKey).Get(types.UniqueSendersKey(channelID, denom, int32(tfType), tfDur)),
		"legacy 0x03 key must be deleted after promotion")
	require.NotNil(t, ctx.KVStore(storeKey).Get(types.UniqueSenderCountKey(channelID, denom, int32(tfType), tfDur)),
		"v37 0x09 metadata key must exist after promotion")

	cnt, _ = k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
	require.Equal(t, uint64(33), cnt)
	for _, s := range append(legacySenders, "cosmos1new33") {
		require.True(t, k.HasUniqueSender(ctx, channelID, denom, s, tfType, tfDur))
	}

	// Sender #34 is now rejected at cap=33.
	ack = k.CheckRateLimit(ctx, channelID, denom, sdkmath.NewInt(5), true, "cosmos1new34")
	require.False(t, ack.Success())
}

func TestV37GenesisExportImportConsistency(t *testing.T) {
	k1, _, ctx1 := setupV37Keeper(t)
	params := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: "channel-0",
			Denom:     "uatom",
			SupplyShiftLimits: []types.TimeframeLimit{{
				MaxAmount:         sdkmath.NewInt(1_000_000),
				TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_HOUR,
				TimeframeDuration: 1,
			}},
			UniqueSenderLimits: []types.UniqueSenderLimit{{
				MaxUniqueSenders:  500,
				TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_DAY,
				TimeframeDuration: 1,
			}},
		}},
	}
	ratelimitmodule.InitGenesis(ctx1, k1, &types.GenesisState{Params: params})
	exported := ratelimitmodule.ExportGenesis(ctx1, k1)
	require.Equal(t, params, exported.Params)

	k2, _, ctx2 := setupV37Keeper(t)
	ratelimitmodule.InitGenesis(ctx2, k2, &exported)
	require.Equal(t, params, k2.GetParams(ctx2))
}

func TestV37PruneClockRewindGuard(t *testing.T) {
	k, storeKey, ctx := setupV37Keeper(t)
	channelID := "channel-0"
	denom := "uatom"
	tfType := types.TimeframeType_TIMEFRAME_TYPE_BLOCK
	tfDur := int64(10)

	k.AddUniqueSender(ctx, channelID, denom, "cosmos1alice", tfType, tfDur)
	activeStart := ctx.BlockHeight()

	// Manually inject a stale marker pointing to the currently active windowStart.
	staleKey := types.StaleUniqueSendersWindowKey(channelID, denom, int32(tfType), tfDur, activeStart)
	ctx.KVStore(storeKey).Set(staleKey, []byte{1})

	deleted := k.PruneStaleUniqueSenderWindows(ctx, 100)
	require.Equal(t, 0, deleted, "clock-rewind guard must not delete active window members")
	require.Nil(t, ctx.KVStore(storeKey).Get(staleKey), "stale queue entry matching active window should be cleared")
	require.True(t, k.HasUniqueSender(ctx, channelID, denom, "cosmos1alice", tfType, tfDur))
}

func TestV37PruneBoundedForEmptyStaleEntries(t *testing.T) {
	k, storeKey, ctx := setupV37Keeper(t)
	store := ctx.KVStore(storeKey)

	const totalEntries = 500
	const batchLimit = 100
	for i := 0; i < totalEntries; i++ {
		staleKey := types.StaleUniqueSendersWindowKey("channel-0", "uatom", int32(types.TimeframeType_TIMEFRAME_TYPE_BLOCK), 10, int64(i+1))
		store.Set(staleKey, []byte{1})
	}

	countStale := func() int {
		it := storetypes.KVStorePrefixIterator(store, types.KeyPrefixStaleUniqueSendersWindow)
		defer it.Close()
		n := 0
		for ; it.Valid(); it.Next() {
			n++
		}
		return n
	}

	require.Equal(t, totalEntries, countStale())
	for step := 1; step <= totalEntries/batchLimit; step++ {
		deletedMembers := k.PruneStaleUniqueSenderWindows(ctx, batchLimit)
		require.Equal(t, 0, deletedMembers)
		require.Equal(t, totalEntries-step*batchLimit, countStale(),
			"step %d must delete strictly %d empty 0x0b entries", step, batchLimit)
	}
	require.Equal(t, 0, countStale())
}

func TestV37SetUniqueSenders_MaintainsMarkerParity(t *testing.T) {
	k, storeKey, ctx := setupV37Keeper(t)
	store := ctx.KVStore(storeKey)
	channelID := "channel-0"
	denom := "uatom"
	tfType := types.TimeframeType_TIMEFRAME_TYPE_BLOCK
	tfDur := int64(100)

	// 1. Same-windowStart overwrite: v37 markers must be deleted immediately so
	// promoting the new legacy list preserves exact count == actual markers.
	k.AddUniqueSender(ctx, channelID, denom, "cosmos1oldA", tfType, tfDur)
	k.AddUniqueSender(ctx, channelID, denom, "cosmos1oldB", tfType, tfDur)
	winStart := ctx.BlockHeight()

	k.SetUniqueSenders(ctx, channelID, denom, tfType, tfDur, types.UniqueSenders{Senders: []string{"cosmos1newA"}})
	require.Nil(t, store.Get(types.UniqueSenderCountKey(channelID, denom, int32(tfType), tfDur)))

	// Old 0x0a markers at the same windowStart must be gone immediately.
	it := storetypes.KVStorePrefixIterator(store, types.UniqueSenderMemberWindowPrefix(channelID, denom, int32(tfType), tfDur, winStart))
	require.False(t, it.Valid(), "same-window 0x0a markers must be deleted on SetUniqueSenders")
	it.Close()

	// Promoting by adding cosmos1newB must produce exact count=2 matching 2 markers.
	k.AddUniqueSender(ctx, channelID, denom, "cosmos1newB", tfType, tfDur)
	cnt, ok := k.GetUniqueSenderCount(ctx, channelID, denom, tfType, tfDur)
	require.True(t, ok)
	require.Equal(t, uint64(2), cnt)
	got, _ := k.GetUniqueSenders(ctx, channelID, denom, tfType, tfDur)
	require.Equal(t, []string{"cosmos1newA", "cosmos1newB"}, got.Senders)

	// 2. Different-windowStart overwrite: old markers must be queued in 0x0b.
	// Simulate 0x04 pointing to a different windowStart than 0x09.
	store.Set(types.UniqueSendersWindowKey(channelID, denom, int32(tfType), tfDur),
		codec.NewProtoCodec(codectypes.NewInterfaceRegistry()).MustMarshal(&types.ChannelFlowWindow{WindowStart: winStart + 50, WindowDuration: tfDur}))
	k.SetUniqueSenders(ctx, channelID, denom, tfType, tfDur, types.UniqueSenders{Senders: []string{"cosmos1other"}})
	staleKey := types.StaleUniqueSendersWindowKey(channelID, denom, int32(tfType), tfDur, winStart)
	require.NotNil(t, store.Get(staleKey), "old windowStart markers must be queued in 0x0b")
	require.Equal(t, 2, k.PruneStaleUniqueSenderWindows(ctx, 100))
	require.Nil(t, store.Get(staleKey))
}

func TestV37SetUniqueSendersWindow_QueuesStaleMarkersOnWindowChange(t *testing.T) {
	k, storeKey, ctx := setupV37Keeper(t)
	store := ctx.KVStore(storeKey)
	channelID := "channel-0"
	denom := "uatom"
	tfType := types.TimeframeType_TIMEFRAME_TYPE_BLOCK
	tfDur := int64(100)

	k.AddUniqueSender(ctx, channelID, denom, "cosmos1alice", tfType, tfDur)
	k.AddUniqueSender(ctx, channelID, denom, "cosmos1bob", tfType, tfDur)
	oldStart := ctx.BlockHeight()

	// Shift windowStart via SetUniqueSendersWindow.
	k.SetUniqueSendersWindow(ctx, channelID, denom, tfType, tfDur, types.ChannelFlowWindow{
		WindowStart:    oldStart + 50,
		WindowDuration: tfDur,
	})

	require.Nil(t, store.Get(types.UniqueSenderCountKey(channelID, denom, int32(tfType), tfDur)),
		"0x09 metadata must be deleted when windowStart changes")
	staleKey := types.StaleUniqueSendersWindowKey(channelID, denom, int32(tfType), tfDur, oldStart)
	require.NotNil(t, store.Get(staleKey), "old windowStart must be queued under 0x0b")

	// Pruning must delete both old markers and clear the 0x0b entry.
	require.Equal(t, 2, k.PruneStaleUniqueSenderWindows(ctx, 100))
	require.Nil(t, store.Get(staleKey))
	it := storetypes.KVStorePrefixIterator(store, types.UniqueSenderMemberWindowPrefix(channelID, denom, int32(tfType), tfDur, oldStart))
	require.False(t, it.Valid())
	it.Close()
}

func TestV37RateLimitConfigRejectsPipeDelimiter(t *testing.T) {
	k, _, ctx := setupV37Keeper(t)

	badChannel := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: "channel-0|extra",
			Denom:     "uatom",
		}},
	}
	require.Error(t, badChannel.Validate())
	require.Contains(t, badChannel.Validate().Error(), "channel_id")
	require.Error(t, k.SetParams(ctx, badChannel))

	badDenom := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: "channel-0",
			Denom:     "uatom|evil",
		}},
	}
	require.Error(t, badDenom.Validate())
	require.Contains(t, badDenom.Validate().Error(), "denom")
	require.Error(t, k.SetParams(ctx, badDenom))
}
