package keeper

import (
	"slices"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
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

// GetChannelFlowWithTimeframe gets the current flow state for a channel, denom, and timeframe
func (k Keeper) GetChannelFlowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlow{NetFlow: sdkmath.ZeroInt()}, false
	}

	var flow types.ChannelFlow
	k.cdc.MustUnmarshal(bz, &flow)
	return flow, true
}

// SetChannelFlowWithTimeframe sets the flow state for a channel, denom, and timeframe
func (k Keeper) SetChannelFlowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, flow types.ChannelFlow) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&flow)
	store.Set(key, bz)
}

// GetChannelFlowWindowWithTimeframe gets the time window for a channel, denom, and timeframe
func (k Keeper) GetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

// SetChannelFlowWindowWithTimeframe sets the time window for a channel, denom, and timeframe
func (k Keeper) SetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

// ResetChannelFlowWindowWithTimeframe resets the flow window for a channel, denom, and timeframe if it has expired
// This uses a FIXED WINDOW approach (not sliding):
//   - Window starts at a fixed point (WindowStart): block height for BLOCK
//     timeframes, block time in unix seconds for HOUR and DAY timeframes
//   - Window expires after a fixed length (WindowDuration) in the same unit
//   - Window resets only when now >= WindowStart + WindowDuration
//   - This prevents gaming: windows cannot be extended and always expire properly
func (k Keeper) ResetChannelFlowWindowWithTimeframe(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.GetChannelFlowWindowWithTimeframe(ctx, channelID, denom, timeframeType, timeframeDuration)

	// Fixed window expiration check (overflow-safe): expires when now < WindowStart || now - WindowStart >= windowDuration.
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		newWindow := types.ChannelFlowWindow{
			WindowStart:    now, // Always set to the current clock (never future)
			WindowDuration: windowDuration,
		}
		k.SetChannelFlowWindowWithTimeframe(ctx, channelID, denom, timeframeType, timeframeDuration, newWindow)
		// Reset flow to zero when window expires
		k.SetChannelFlowWithTimeframe(ctx, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlow{NetFlow: sdkmath.ZeroInt()})
	}
}

// GetUniqueSenders gets the unique senders for a channel, denom, and timeframe
func (k Keeper) GetUniqueSenders(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.UniqueSenders, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.UniqueSenders{Senders: []string{}}, false
	}

	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)
	return senders, true
}

// SetUniqueSenders sets the unique senders for a channel, denom, and timeframe
func (k Keeper) SetUniqueSenders(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, senders types.UniqueSenders) {
	store := ctx.KVStore(k.storeKey)
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&senders)
	store.Set(key, bz)
}

// checkUniqueSendersWire scans protobuf-encoded types.UniqueSenders bytes directly
// without allocating a []string slice or per-sender string copies. It returns
// (count, exists, true) when bz consists solely of valid field-1 length-delimited
// entries (tag 0x0a), and (0, false, false) on any unexpected/corrupt wire byte so
// callers fall back to k.cdc.MustUnmarshal for exact error/panic parity.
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

// getUniqueSendersCountAndContains performs the exact same KVStore.Get as
// GetUniqueSenders (preserving identical GasConsumed) while counting senders and
// testing senderAddr membership directly over the wire bytes without allocating.
func (k Keeper) getUniqueSendersCountAndContains(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, senderAddr string) (int, bool) {
	store := ctx.KVStore(k.storeKey)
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

// AddUniqueSender adds a sender to the unique senders list if not already present.
// Ensures the window is initialized/reset if expired before mutating state.
func (k Keeper) AddUniqueSender(ctx sdk.Context, channelID, denom, senderAddr string, timeframeType types.TimeframeType, timeframeDuration int64) {
	k.ResetUniqueSendersWindow(ctx, channelID, denom, timeframeType, timeframeDuration)
	store := ctx.KVStore(k.storeKey)
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		k.SetUniqueSenders(ctx, channelID, denom, timeframeType, timeframeDuration, types.UniqueSenders{Senders: []string{senderAddr}})
		return
	}
	if _, exists, ok := checkUniqueSendersWire(bz, senderAddr); ok && exists {
		return // Already exists
	}

	var senders types.UniqueSenders
	k.cdc.MustUnmarshal(bz, &senders)

	if slices.Contains(senders.Senders, senderAddr) {
		return // Already exists
	}

	// Add new sender
	senders.Senders = append(senders.Senders, senderAddr)
	k.SetUniqueSenders(ctx, channelID, denom, timeframeType, timeframeDuration, senders)
}

// GetUniqueSendersWindow gets the time window for unique sender tracking
func (k Keeper) GetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.UniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

// SetUniqueSendersWindow sets the time window for unique sender tracking
func (k Keeper) SetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	store := ctx.KVStore(k.storeKey)
	key := types.UniqueSendersWindowKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

// ResetUniqueSendersWindow resets the unique senders window if it has expired
// Uses fixed window approach (see ResetChannelFlowWindowWithTimeframe for details)
func (k Keeper) ResetUniqueSendersWindow(ctx sdk.Context, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.GetUniqueSendersWindow(ctx, channelID, denom, timeframeType, timeframeDuration)

	// Fixed window expiration check (overflow-safe)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		newWindow := types.ChannelFlowWindow{
			WindowStart:    now, // Always set to the current clock (never future)
			WindowDuration: windowDuration,
		}
		k.SetUniqueSendersWindow(ctx, channelID, denom, timeframeType, timeframeDuration, newWindow)
		// Reset unique senders when window expires
		k.SetUniqueSenders(ctx, channelID, denom, timeframeType, timeframeDuration, types.UniqueSenders{Senders: []string{}})
	}
}

// GetAddressTransferData gets the transfer data for an address, channel, denom, and timeframe
func (k Keeper) GetAddressTransferData(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.AddressTransferData, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.AddressTransferDataKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.AddressTransferData{
			TransferCount: 0,
			TotalAmount:   sdkmath.ZeroInt(),
		}, false
	}

	var data types.AddressTransferData
	k.cdc.MustUnmarshal(bz, &data)
	return data, true
}

// SetAddressTransferData sets the transfer data for an address, channel, denom, and timeframe
func (k Keeper) SetAddressTransferData(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, data types.AddressTransferData) {
	store := ctx.KVStore(k.storeKey)
	key := types.AddressTransferDataKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&data)
	store.Set(key, bz)
}

// GetAddressTransferWindow gets the time window for address transfer tracking
func (k Keeper) GetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) (types.ChannelFlowWindow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.AddressTransferWindowKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

// SetAddressTransferWindow sets the time window for address transfer tracking
func (k Keeper) SetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64, window types.ChannelFlowWindow) {
	store := ctx.KVStore(k.storeKey)
	key := types.AddressTransferWindowKey(address, channelID, denom, int32(timeframeType), timeframeDuration)
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

// ResetAddressTransferWindow resets the address transfer window if it has expired
// Uses fixed window approach (see ResetChannelFlowWindowWithTimeframe for details)
func (k Keeper) ResetAddressTransferWindow(ctx sdk.Context, address, channelID, denom string, timeframeType types.TimeframeType, timeframeDuration int64) {
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.GetAddressTransferWindow(ctx, address, channelID, denom, timeframeType, timeframeDuration)

	// Fixed window expiration check (overflow-safe)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		newWindow := types.ChannelFlowWindow{
			WindowStart:    now, // Always set to the current clock (never future)
			WindowDuration: windowDuration,
		}
		k.SetAddressTransferWindow(ctx, address, channelID, denom, timeframeType, timeframeDuration, newWindow)
		// Reset transfer data when window expires
		k.SetAddressTransferData(ctx, address, channelID, denom, timeframeType, timeframeDuration, types.AddressTransferData{
			TransferCount: 0,
			TotalAmount:   sdkmath.ZeroInt(),
		})
	}
}
