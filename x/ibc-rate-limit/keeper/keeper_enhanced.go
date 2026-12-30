package keeper

import (
	"bytes"
	"slices"
	"strconv"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

// DefaultMaxStaleUniqueSenderPrunesPerBlock caps the number of expired
// unique-sender membership markers deleted per EndBlock so state cleanup
// remains bounded even after windows with tens of thousands of senders.
const DefaultMaxStaleUniqueSenderPrunesPerBlock = 256

var (
	uniqueSenderMarkerValue = []byte{1}
	zeroInt                 = sdkmath.ZeroInt()
)

// windowClock returns the current position and the window length for a
// timeframe: block height and blocks for BLOCK, unix seconds for HOUR and DAY.
func windowClock(ctx sdk.Context, timeframeType types.TimeframeType, timeframeDuration int64) (now, duration int64) {
	if timeframeType == types.TimeframeType_TIMEFRAME_TYPE_BLOCK {
		return ctx.BlockHeight(), timeframeDuration
	}
	return ctx.BlockTime().Unix(), types.TimeframeDurationInSeconds(timeframeType, timeframeDuration)
}

// isWindowExpired checks whether a fixed window starting at windowStart with
// length windowDuration has expired at clock position now, without signed
// addition overflow (e.g. when windowStart + windowDuration would exceed MaxInt64).
func isWindowExpired(now, windowStart, windowDuration int64) bool {
	if now < windowStart || windowDuration <= 0 {
		return true
	}
	return uint64(now)-uint64(windowStart) >= uint64(windowDuration)
}

func (k Keeper) getChannelFlowByKey(store storetypes.KVStore, key []byte) (types.ChannelFlow, bool) {
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlow{NetFlow: zeroInt}, false
	}

	var flow types.ChannelFlow
	k.cdc.MustUnmarshal(bz, &flow)
	return flow, true
}

func (k Keeper) setChannelFlowByKey(store storetypes.KVStore, key []byte, flow types.ChannelFlow) {
	bz := k.cdc.MustMarshal(&flow)
	store.Set(key, bz)
}

func (k Keeper) getChannelFlowWindowByKey(store storetypes.KVStore, key []byte) (types.ChannelFlowWindow, bool) {
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

func (k Keeper) setChannelFlowWindowByKey(store storetypes.KVStore, key []byte, window types.ChannelFlowWindow) {
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

func (k Keeper) getChannelFlowWithTimeframe(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlow, bool) {
	key := types.ChannelFlowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	return k.getChannelFlowByKey(store, key)
}

func (k Keeper) setChannelFlowWithTimeframe(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, flow types.ChannelFlow) {
	key := types.ChannelFlowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	k.setChannelFlowByKey(store, key, flow)
}

func (k Keeper) getChannelFlowWindowWithTimeframe(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	key := types.ChannelFlowWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	return k.getChannelFlowWindowByKey(store, key)
}

func (k Keeper) setChannelFlowWindowWithTimeframe(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	key := types.ChannelFlowWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	k.setChannelFlowWindowByKey(store, key, window)
}

// GetChannelFlowWithTimeframe gets the current flow state for a channel, denom, and timeframe
func (k Keeper) GetChannelFlowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlow, bool) {
	return k.getChannelFlowWithTimeframe(ctx.KVStore(k.storeKey), channelID, denom, timeframeType, timeframeDuration)
}

// SetChannelFlowWithTimeframe sets the flow state for a channel, denom, and timeframe
func (k Keeper) SetChannelFlowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, flow types.ChannelFlow) {
	markMutated(ctx)
	k.setChannelFlowWithTimeframe(ctx.KVStore(k.storeKey), channelID, denom, timeframeType, timeframeDuration, flow)
}

// GetChannelFlowWindowWithTimeframe gets the time window for a channel, denom, and timeframe
func (k Keeper) GetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	return k.getChannelFlowWindowWithTimeframe(ctx.KVStore(k.storeKey), channelID, denom, timeframeType, timeframeDuration)
}

// SetChannelFlowWindowWithTimeframe sets the time window for a channel, denom, and timeframe
func (k Keeper) SetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	markMutated(ctx)
	k.setChannelFlowWindowWithTimeframe(ctx.KVStore(k.storeKey), channelID, denom, timeframeType, timeframeDuration, window)
}

// ResetChannelFlowWindowWithTimeframe resets the flow window for a channel, denom, and timeframe if it has expired
// This uses a FIXED WINDOW approach (not sliding):
//   - Window starts at a fixed point (WindowStart): block height for BLOCK
//     timeframes, block time in unix seconds for HOUR and DAY timeframes
//   - Window expires after a fixed length (WindowDuration) in the same unit
//   - Window resets only when now >= WindowStart + WindowDuration
//   - This prevents gaming: windows cannot be extended and always expire properly
func (k Keeper) ResetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	_ = k.ResetAndGetChannelFlowWindowWithTimeframe(ctx, channelID, denom, timeframeType, timeframeDuration)
}

// ResetAndGetChannelFlowWindowWithTimeframe resets the flow window if expired
// and returns the active window without requiring a second KVStore Get.
func (k Keeper) ResetAndGetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) types.ChannelFlowWindow {
	store := ctx.KVStore(k.storeKey)
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.getChannelFlowWindowWithTimeframe(store, channelID, denom, timeframeType, timeframeDuration)

	// Fixed window expiration check (overflow-safe): expires when now < WindowStart || now - WindowStart >= windowDuration.
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		markMutated(ctx)
		newWindow := types.ChannelFlowWindow{
			WindowStart:    now, // Always set to the current clock (never future)
			WindowDuration: windowDuration,
		}
		k.setChannelFlowWindowWithTimeframe(store, channelID, denom, timeframeType, timeframeDuration, newWindow)
		// Reset flow to zero when window expires
		k.setChannelFlowWithTimeframe(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlow{NetFlow: sdkmath.ZeroInt()})
		return newWindow
	}
	return window
}

// GetUniqueSenders gets the unique senders for a channel, denom, and timeframe.
// Reads from the O(1) keyed v37 store layout (0x09 + 0x0a) when present and
// falls back to the legacy protobuf blob (0x03) for active pre-v37 windows.
func (k Keeper) GetUniqueSenders(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.UniqueSenders, bool) {
	store := ctx.KVStore(k.storeKey)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)
	if metaBz := store.Get(countKey); metaBz != nil {
		if winStart, _, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			senders := make([]string, 0, count)
			prefix := types.UniqueSenderMemberWindowPrefix(channelID, denom, int32(timeframeType), timeframeDuration, winStart)
			it := storetypes.KVStorePrefixIterator(store, prefix)
			defer it.Close()
			for ; it.Valid(); it.Next() {
				senders = append(senders, string(it.Key()[len(prefix):]))
			}
			return types.UniqueSenders{Senders: senders}, true
		}
	}

	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.UniqueSenders{Senders: []string{}}, false
	}

	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)
	return senders, true
}

// GetUniqueSenderCount returns the O(1) unique sender count for a channel,
// denom, and timeframe without iterating member keys. Falls back to legacy
// 0x03 protobuf records when no v37 metadata key exists yet.
func (k Keeper) GetUniqueSenderCount(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (uint64, bool) {
	store := ctx.KVStore(k.storeKey)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)
	if metaBz := store.Get(countKey); metaBz != nil {
		if _, _, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			return count, true
		}
	}
	legacyKey := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(legacyKey)
	if bz == nil {
		return 0, false
	}
	if count, _, ok := checkUniqueSendersWire(bz, ""); ok {
		return uint64(count), true
	}
	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)
	return uint64(len(senders.Senders)), true
}

// HasUniqueSender reports whether senderAddr is recorded in the current unique
// sender window in O(1) KV work (with legacy 0x03 fallback).
func (k Keeper) HasUniqueSender(ctx sdk.Context, channelID, denom, senderAddr string, timeframeType types.TimeframeType, timeframeDuration int64) bool {
	store := ctx.KVStore(k.storeKey)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)
	if metaBz := store.Get(countKey); metaBz != nil {
		if winStart, _, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			if count == 0 {
				return false
			}
			return store.Has(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, winStart, senderAddr))
		}
	}
	_, exists := k.getUniqueSendersCountAndContainsFromStore(store, channelID, denom, timeframeType, timeframeDuration, senderAddr)
	return exists
}

// SetUniqueSenders sets the legacy unique senders record for a channel, denom,
// and timeframe (retained for backward compatibility and legacy state tests).
// Clears any v37 count metadata key and cleans up or queues its 0x0a markers so
// 0x09/0x0a parity is never violated if the legacy record is later promoted.
func (k Keeper) SetUniqueSenders(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, senders types.UniqueSenders) {
	markMutated(ctx)
	store := ctx.KVStore(k.storeKey)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)
	if metaBz := store.Get(countKey); metaBz != nil {
		if oldStart, _, oldCount, ok := types.DecodeUniqueSenderMeta(metaBz); ok && oldCount > 0 {
			curWin, hasCurWin := k.getUniqueSendersWindow(store, channelID, denom, timeframeType, timeframeDuration)
			if hasCurWin && curWin.WindowStart == oldStart {
				prefix := types.UniqueSenderMemberWindowPrefix(channelID, denom, int32(timeframeType), timeframeDuration, oldStart)
				it := storetypes.KVStorePrefixIterator(store, prefix)
				var keys [][]byte
				for ; it.Valid(); it.Next() {
					keys = append(keys, append([]byte(nil), it.Key()...))
				}
				it.Close()
				for _, key := range keys {
					store.Delete(key)
				}
			} else {
				store.Set(types.StaleUniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration, oldStart), uniqueSenderMarkerValue)
			}
		}
		store.Delete(countKey)
	}
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&senders)
	store.Set(key, bz)
}

// checkUniqueSendersWire scans legacy protobuf-encoded types.UniqueSenders bytes
// directly without allocating a []string slice or per-sender string copies. It
// returns (count, exists, true) when bz consists solely of valid field-1
// length-delimited entries (tag 0x0a), and (0, false, false) on any
// unexpected/corrupt wire byte so callers fall back to k.cdc.MustUnmarshal.
func checkUniqueSendersWire(bz []byte, senderAddr string) (count int, exists bool, ok bool) {
	l := len(bz)
	i := 0
	for i < l {
		if bz[i] != 0x0a {
			return 0, false, false
		}
		i++
		if i >= l {
			return 0, false, false
		}
		var strLen int
		if b := bz[i]; b < 0x80 {
			strLen = int(b)
			i++
		} else {
			var v uint64
			for shift := uint(0); ; shift += 7 {
				if shift >= 64 || i >= l {
					return 0, false, false
				}
				b := bz[i]
				i++
				v |= uint64(b&0x7f) << shift
				if b < 0x80 {
					break
				}
			}
			strLen = int(v)
			if strLen < 0 {
				return 0, false, false
			}
		}
		end := i + strLen
		if end < i || end > l {
			return 0, false, false
		}
		if !exists && strLen == len(senderAddr) && string(bz[i:end]) == senderAddr {
			exists = true
		}
		count++
		i = end
	}
	return count, exists, true
}

func (k Keeper) getUniqueSendersCountAndContainsFromStore(
	store storetypes.KVStore,
	channelID, denom string,
	timeframeType types.TimeframeType,
	timeframeDuration int64,
	senderAddr string,
) (int, bool) {
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return 0, false
	}
	if count, exists, ok := checkUniqueSendersWire(bz, senderAddr); ok {
		return count, exists
	}
	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)
	return len(senders.Senders), slices.Contains(senders.Senders, senderAddr)
}

// checkUniqueSenderLimit performs the read-only O(1) unique sender limit check
// (with transparent legacy 0x03 fallback) and returns the snapshot plus whether
// the transfer is permitted.
func (k Keeper) checkUniqueSenderLimit(
	store storetypes.KVStore,
	flowChannel, denom, senderAddr string,
	limit types.UniqueSenderLimit,
	now, windowDuration int64,
) (UniqueSenderSnapshot, bool) {
	snap := UniqueSenderSnapshot{
		Limit:    limit,
		Now:      now,
		Duration: windowDuration,
	}

	countKey := types.UniqueSenderCountKey(flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration)
	snap.CountKey = countKey
	if metaBz := store.Get(countKey); metaBz != nil {
		if winStart, winDur, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			snap.WindowStart = winStart
			snap.WindowDuration = winDur
			snap.Count = count
			if !isWindowExpired(now, winStart, windowDuration) {
				snap.Active = true
				if count == 0 {
					snap.SenderChecked = true
					snap.SenderExists = false
					return snap, int64(0) < limit.MaxUniqueSenders
				}
				if limit.MaxUniqueSenders < 0 || count >= uint64(limit.MaxUniqueSenders) {
					memberKey := types.UniqueSenderMemberKey(flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration, winStart, senderAddr)
					exists := store.Has(memberKey)
					snap.SenderChecked = true
					snap.SenderExists = exists
					snap.MemberKey = memberKey
					if !exists {
						return snap, false
					}
				}
				return snap, true
			}
			// Expired v37 window: effective count is 0.
			snap.SenderChecked = true
			snap.SenderExists = false
			return snap, int64(0) < limit.MaxUniqueSenders
		}
	}

	// No v37 metadata yet: check legacy 0x04 window + 0x03 blob.
	window, found := k.getUniqueSendersWindow(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
	if !found {
		snap.SenderChecked = true
		snap.SenderExists = false
		return snap, int64(0) < limit.MaxUniqueSenders
	}

	snap.WindowStart = window.WindowStart
	snap.WindowDuration = window.WindowDuration
	snap.FromLegacy = true
	if isWindowExpired(now, window.WindowStart, windowDuration) {
		snap.SenderChecked = true
		snap.SenderExists = false
		return snap, int64(0) < limit.MaxUniqueSenders
	}

	count, exists := k.getUniqueSendersCountAndContainsFromStore(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, senderAddr)
	snap.Active = true
	snap.Count = uint64(count)
	snap.SenderChecked = true
	snap.SenderExists = exists
	if !exists && int64(count) >= limit.MaxUniqueSenders {
		return snap, false
	}
	return snap, true
}

// applyUniqueSenderSnapshot commits a unique-sender update using the snapshot
// already loaded in CheckRateLimitWithSnapshot, requiring zero redundant window
// or count reads.
func (k Keeper) applyUniqueSenderSnapshot(
	store storetypes.KVStore,
	flowChannel, denom, senderAddr string,
	u UniqueSenderSnapshot,
) {
	tfType := u.Limit.TimeframeType
	tfDur := u.Limit.TimeframeDuration

	countKey := u.CountKey
	if countKey == nil {
		countKey = types.UniqueSenderCountKey(flowChannel, denom, int32(tfType), tfDur)
	}

	if !u.Active {
		if !u.FromLegacy && u.Count > 0 && u.WindowStart != u.Now {
			store.Set(types.StaleUniqueSendersWindowKey(flowChannel, denom, int32(tfType), tfDur, u.WindowStart), uniqueSenderMarkerValue)
		}
		if u.FromLegacy {
			store.Delete(types.UniqueSendersKey(flowChannel, denom, int32(tfType), tfDur))
		}
		k.setUniqueSendersWindowRaw(store, flowChannel, denom, tfType, tfDur, types.ChannelFlowWindow{
			WindowStart:    u.Now,
			WindowDuration: u.Duration,
		})
		store.Set(types.UniqueSenderMemberKey(flowChannel, denom, int32(tfType), tfDur, u.Now, senderAddr), uniqueSenderMarkerValue)
		store.Set(countKey, types.EncodeUniqueSenderMeta(u.Now, u.Duration, 1))
		return
	}

	if u.FromLegacy {
		if u.SenderChecked && u.SenderExists {
			return
		}
		k.promoteLegacyUniqueSendersWithNew(store, flowChannel, denom, senderAddr, tfType, tfDur, u.WindowStart, u.WindowDuration)
		return
	}

	if u.SenderChecked && u.SenderExists {
		return
	}

	memberKey := u.MemberKey
	if memberKey == nil {
		memberKey = types.UniqueSenderMemberKey(flowChannel, denom, int32(tfType), tfDur, u.WindowStart, senderAddr)
	}
	if !u.SenderChecked && store.Has(memberKey) {
		return
	}

	store.Set(memberKey, uniqueSenderMarkerValue)
	store.Set(countKey, types.EncodeUniqueSenderMeta(u.WindowStart, u.WindowDuration, u.Count+1))
}

// promoteLegacyUniqueSendersWithNew migrates an active pre-v37 0x03 protobuf
// unique-senders blob plus a new senderAddr into O(1) 0x0a membership markers
// and 0x09 compact metadata, then deletes the legacy 0x03 key.
func (k Keeper) promoteLegacyUniqueSendersWithNew(
	store storetypes.KVStore,
	channelID, denom, senderAddr string,
	timeframeType types.TimeframeType,
	timeframeDuration, windowStart, windowDuration int64,
) {
	legacyKey := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(legacyKey)
	if bz == nil {
		store.Set(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, windowStart, senderAddr), uniqueSenderMarkerValue)
		store.Set(types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration), types.EncodeUniqueSenderMeta(windowStart, windowDuration, 1))
		return
	}

	if _, exists, ok := checkUniqueSendersWire(bz, senderAddr); ok && exists {
		return
	}

	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)
	if slices.Contains(senders.Senders, senderAddr) {
		return
	}

	// Deterministic deduplication in slice order (never iterates a Go map).
	seen := make(map[string]struct{}, len(senders.Senders)+1)
	var uniqueCount uint64
	for _, s := range senders.Senders {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		store.Set(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, windowStart, s), uniqueSenderMarkerValue)
		uniqueCount++
	}
	store.Set(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, windowStart, senderAddr), uniqueSenderMarkerValue)
	uniqueCount++
	store.Set(types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration), types.EncodeUniqueSenderMeta(windowStart, windowDuration, uniqueCount))
	store.Delete(legacyKey)
}

// AddUniqueSender adds a sender to the unique senders set if not already present.
// Ensures the window is initialized/reset if expired before mutating state, in a
// single O(1) pass.
func (k Keeper) AddUniqueSender(ctx sdk.Context, channelID, denom, senderAddr string, timeframeType types.TimeframeType, timeframeDuration int64) {
	markMutated(ctx)
	k.addUniqueSenderToStore(ctx, ctx.KVStore(k.storeKey), channelID, denom, senderAddr, timeframeType, timeframeDuration)
}

func (k Keeper) addUniqueSenderToStore(
	ctx sdk.Context,
	store storetypes.KVStore,
	channelID, denom, senderAddr string,
	timeframeType types.TimeframeType,
	timeframeDuration int64,
) {
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)

	if metaBz := store.Get(countKey); metaBz != nil {
		if winStart, winDur, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			if isWindowExpired(now, winStart, windowDuration) {
				if count > 0 && winStart != now {
					store.Set(types.StaleUniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration, winStart), uniqueSenderMarkerValue)
				}
				k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlowWindow{
					WindowStart:    now,
					WindowDuration: windowDuration,
				})
				store.Set(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, now, senderAddr), uniqueSenderMarkerValue)
				store.Set(countKey, types.EncodeUniqueSenderMeta(now, windowDuration, 1))
				return
			}

			memberKey := types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, winStart, senderAddr)
			if count > 0 && store.Has(memberKey) {
				return
			}
			store.Set(memberKey, uniqueSenderMarkerValue)
			store.Set(countKey, types.EncodeUniqueSenderMeta(winStart, winDur, count+1))
			return
		}
	}

	window, found := k.getUniqueSendersWindow(store, channelID, denom, timeframeType, timeframeDuration)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlowWindow{
			WindowStart:    now,
			WindowDuration: windowDuration,
		})
		store.Set(types.UniqueSenderMemberKey(channelID, denom, int32(timeframeType), timeframeDuration, now, senderAddr), uniqueSenderMarkerValue)
		store.Set(countKey, types.EncodeUniqueSenderMeta(now, windowDuration, 1))
		if found {
			store.Delete(types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration))
		}
		return
	}

	// Active pre-v37 legacy window: promote on new sender (or no-op if present).
	k.promoteLegacyUniqueSendersWithNew(store, channelID, denom, senderAddr, timeframeType, timeframeDuration, window.WindowStart, window.WindowDuration)
}

func (k Keeper) getUniqueSendersWindow(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	key := types.UniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

func (k Keeper) setUniqueSendersWindowRaw(store storetypes.KVStore, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	key := types.UniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

// GetUniqueSendersWindow gets the time window for unique sender tracking
func (k Keeper) GetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	return k.getUniqueSendersWindow(ctx.KVStore(k.storeKey), channelID, denom, timeframeType, timeframeDuration)
}

// SetUniqueSendersWindow sets the time window for unique sender tracking
func (k Keeper) SetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	markMutated(ctx)
	store := ctx.KVStore(k.storeKey)
	k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, window)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)
	if metaBz := store.Get(countKey); metaBz != nil {
		if oldStart, _, oldCount, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			if oldStart == window.WindowStart {
				store.Set(countKey, types.EncodeUniqueSenderMeta(window.WindowStart, window.WindowDuration, oldCount))
			} else {
				if oldCount > 0 {
					store.Set(types.StaleUniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration, oldStart), uniqueSenderMarkerValue)
				}
				store.Delete(countKey)
			}
		} else {
			store.Delete(countKey)
		}
	}
}

// ResetUniqueSendersWindow resets the unique senders window if it has expired.
// Uses fixed window approach (see ResetChannelFlowWindowWithTimeframe for details)
// and O(1) rollover by queueing expired v37 windows for bounded EndBlock cleanup.
func (k Keeper) ResetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	store := ctx.KVStore(k.storeKey)
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	countKey := types.UniqueSenderCountKey(channelID, denom, int32(timeframeType), timeframeDuration)

	if metaBz := store.Get(countKey); metaBz != nil {
		if winStart, _, count, ok := types.DecodeUniqueSenderMeta(metaBz); ok {
			if !isWindowExpired(now, winStart, windowDuration) {
				return
			}
			markMutated(ctx)
			if count > 0 && winStart != now {
				store.Set(types.StaleUniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration, winStart), uniqueSenderMarkerValue)
			}
			k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlowWindow{
				WindowStart:    now,
				WindowDuration: windowDuration,
			})
			store.Set(countKey, types.EncodeUniqueSenderMeta(now, windowDuration, 0))
			return
		}
	}

	window, found := k.getUniqueSendersWindow(store, channelID, denom, timeframeType, timeframeDuration)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		markMutated(ctx)
		k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlowWindow{
			WindowStart:    now,
			WindowDuration: windowDuration,
		})
		store.Set(countKey, types.EncodeUniqueSenderMeta(now, windowDuration, 0))
		if found {
			store.Delete(types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration))
		}
	}
}

// PruneStaleUniqueSenderWindows deletes expired unique-sender membership
// markers (0x0a) and stale-window queue entries (0x0b) in deterministic
// lexicographical order. Total KV delete operations (including empty or
// clock-rewind-skipped 0x0b entries) are unconditionally bounded by maxDeletes.
// Returns the number of expired member markers (0x0a) deleted.
func (k Keeper) PruneStaleUniqueSenderWindows(ctx sdk.Context, maxDeletes int) int {
	if maxDeletes <= 0 {
		return 0
	}
	store := ctx.KVStore(k.storeKey)
	ops := 0
	deletedMembers := 0

	for ops < maxDeletes {
		staleIt := storetypes.KVStorePrefixIterator(store, types.KeyPrefixStaleUniqueSendersWindow)
		if !staleIt.Valid() {
			staleIt.Close()
			return deletedMembers
		}
		staleKey := append([]byte(nil), staleIt.Key()...)
		staleIt.Close()

		suffix := staleKey[len(types.KeyPrefixStaleUniqueSendersWindow):]

		// Guard against deleting an active window's markers (e.g. after a clock rewind).
		if lastSep := bytes.LastIndexByte(suffix, '|'); lastSep >= 0 {
			if staleStart, err := strconv.ParseInt(string(suffix[lastSep+1:]), 10, 64); err == nil {
				countKey := make([]byte, 0, len(types.KeyPrefixUniqueSenderCount)+lastSep)
				countKey = append(countKey, types.KeyPrefixUniqueSenderCount...)
				countKey = append(countKey, suffix[:lastSep]...)
				if metaBz := store.Get(countKey); metaBz != nil {
					if activeStart, _, _, ok := types.DecodeUniqueSenderMeta(metaBz); ok && activeStart == staleStart {
						markMutated(ctx)
						store.Delete(staleKey)
						ops++
						continue
					}
				}
			}
		}

		memberPrefix := make([]byte, 0, len(types.KeyPrefixUniqueSenderMember)+len(suffix)+1)
		memberPrefix = append(memberPrefix, types.KeyPrefixUniqueSenderMember...)
		memberPrefix = append(memberPrefix, suffix...)
		memberPrefix = append(memberPrefix, '|')

		remaining := maxDeletes - ops
		keys := make([][]byte, 0, remaining)
		memberIt := storetypes.KVStorePrefixIterator(store, memberPrefix)
		for ; memberIt.Valid() && len(keys) < remaining; memberIt.Next() {
			keys = append(keys, append([]byte(nil), memberIt.Key()...))
		}
		moreLeft := memberIt.Valid()
		memberIt.Close()

		markMutated(ctx)
		for _, key := range keys {
			store.Delete(key)
		}
		deletedMembers += len(keys)
		ops += len(keys)

		if !moreLeft {
			store.Delete(staleKey)
			ops++
		} else {
			break
		}
	}

	return deletedMembers
}

func (k Keeper) getAddressTransferDataByKey(store storetypes.KVStore, key []byte) (types.AddressTransferData, bool) {
	bz := store.Get(key)
	if bz == nil {
		return types.AddressTransferData{
			TransferCount: 0,
			TotalAmount:   zeroInt,
		}, false
	}

	var data types.AddressTransferData
	k.cdc.MustUnmarshal(bz, &data)
	return data, true
}

func (k Keeper) setAddressTransferDataByKey(store storetypes.KVStore, key []byte, data types.AddressTransferData) {
	bz := k.cdc.MustMarshal(&data)
	store.Set(key, bz)
}

func (k Keeper) getAddressTransferWindowByKey(store storetypes.KVStore, key []byte) (types.ChannelFlowWindow, bool) {
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

func (k Keeper) setAddressTransferWindowByKey(store storetypes.KVStore, key []byte, window types.ChannelFlowWindow) {
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

func (k Keeper) getAddressTransferData(store storetypes.KVStore, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.AddressTransferData, bool) {
	key := types.AddressTransferDataKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	return k.getAddressTransferDataByKey(store, key)
}

func (k Keeper) setAddressTransferData(store storetypes.KVStore, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, data types.AddressTransferData) {
	key := types.AddressTransferDataKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	k.setAddressTransferDataByKey(store, key, data)
}

func (k Keeper) getAddressTransferWindow(store storetypes.KVStore, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	key := types.AddressTransferWindowKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	return k.getAddressTransferWindowByKey(store, key)
}

func (k Keeper) setAddressTransferWindow(store storetypes.KVStore, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	key := types.AddressTransferWindowKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	k.setAddressTransferWindowByKey(store, key, window)
}

// GetAddressTransferData gets the transfer data for an address, channel, denom, and timeframe
func (k Keeper) GetAddressTransferData(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.AddressTransferData, bool) {
	return k.getAddressTransferData(ctx.KVStore(k.storeKey), address, channelID, denom, timeframeType, timeframeDuration)
}

// SetAddressTransferData sets the transfer data for an address, channel, denom, and timeframe
func (k Keeper) SetAddressTransferData(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, data types.AddressTransferData) {
	markMutated(ctx)
	k.setAddressTransferData(ctx.KVStore(k.storeKey), address, channelID, denom, timeframeType, timeframeDuration, data)
}

// GetAddressTransferWindow gets the time window for address transfer tracking
func (k Keeper) GetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	return k.getAddressTransferWindow(ctx.KVStore(k.storeKey), address, channelID, denom, timeframeType, timeframeDuration)
}

// SetAddressTransferWindow sets the time window for address transfer tracking
func (k Keeper) SetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	markMutated(ctx)
	k.setAddressTransferWindow(ctx.KVStore(k.storeKey), address, channelID, denom, timeframeType, timeframeDuration, window)
}

// ResetAddressTransferWindow resets the address transfer window if it has expired
// Uses fixed window approach (see ResetChannelFlowWindowWithTimeframe for details)
func (k Keeper) ResetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	_ = k.ResetAndGetAddressTransferWindow(ctx, address, channelID, denom, timeframeType, timeframeDuration)
}

// ResetAndGetAddressTransferWindow resets the address transfer window if expired
// and returns the active window without requiring a second KVStore Get.
func (k Keeper) ResetAndGetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) types.ChannelFlowWindow {
	store := ctx.KVStore(k.storeKey)
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.getAddressTransferWindow(store, address, channelID, denom, timeframeType, timeframeDuration)

	// Fixed window expiration check (overflow-safe)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		markMutated(ctx)
		newWindow := types.ChannelFlowWindow{
			WindowStart:    now, // Always set to the current clock (never future)
			WindowDuration: windowDuration,
		}
		k.setAddressTransferWindow(store, address, channelID, denom, timeframeType, timeframeDuration, newWindow)
		// Reset transfer data when window expires
		k.setAddressTransferData(store, address, channelID, denom, timeframeType, timeframeDuration, types.AddressTransferData{
			TransferCount: 0,
			TotalAmount:   sdkmath.ZeroInt(),
		})
		return newWindow
	}
	return window
}
