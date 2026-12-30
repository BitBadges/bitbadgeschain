package keeper

import (
	"fmt"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

type mutationTrackerKey struct{}

// MutationTracker is a request-scoped write detector attached to an sdk.Context
// for a single IBC packet lifecycle. It contains no global or keeper-level
// mutable state and is 100% deterministic across validators.
type MutationTracker struct {
	parent  *MutationTracker
	mutated bool
}

// Mutated reports whether any x/ibc-rate-limit KVStore write executed against
// the tracked context (or any derived child context, including CacheContext).
func (t *MutationTracker) Mutated() bool {
	return t != nil && t.mutated
}

// WithMutationTracker returns a derived sdk.Context carrying a fresh
// request-scoped MutationTracker. Nested trackers propagate writes upward.
func WithMutationTracker(ctx sdk.Context) (sdk.Context, *MutationTracker) {
	parent, _ := ctx.Value(mutationTrackerKey{}).(*MutationTracker)
	t := &MutationTracker{parent: parent}
	return ctx.WithValue(mutationTrackerKey{}, t), t
}

func markMutated(ctx sdk.Context) {
	t, _ := ctx.Value(mutationTrackerKey{}).(*MutationTracker)
	for t != nil && !t.mutated {
		t.mutated = true
		t = t.parent
	}
}

// RateLimitSnapshot captures the KVStore state already loaded during
// CheckRateLimitWithSnapshot so the subsequent tracking update and
// pending-window recording for the same packet can reuse it without re-reading
// the exact same keys 2-3x.
type RateLimitSnapshot struct {
	Params       types.Params
	Configs      []ConfigSnapshot
	CheckedDelta sdkmath.Int
	CheckedAbs   sdkmath.Int
}

type ConfigSnapshot struct {
	Config        *types.RateLimitConfig
	FlowChannel   string
	SupplyShifts  []SupplyShiftSnapshot
	UniqueSenders []UniqueSenderSnapshot
	Addresses     []AddressLimitSnapshot
}

type SupplyShiftSnapshot struct {
	Limit       types.TimeframeLimit
	Now         int64
	Duration    int64
	WindowStart int64
	Active      bool
	NetFlow     sdkmath.Int
	NextNetFlow sdkmath.Int
	FlowKey     []byte // populated when Active; WindowKey when !Active
	WindowKey   []byte
}

type UniqueSenderSnapshot struct {
	Limit          types.UniqueSenderLimit
	Now            int64
	Duration       int64
	WindowStart    int64
	WindowDuration int64
	Active         bool
	Count          uint64
	SenderChecked  bool
	SenderExists   bool
	FromLegacy     bool
	CountKey       []byte
	MemberKey      []byte
}

type AddressLimitSnapshot struct {
	Limit           types.AddressLimit
	Now             int64
	Duration        int64
	WindowStart     int64
	Active          bool
	TransferCount   int64
	TotalAmount     sdkmath.Int
	NextTotalAmount sdkmath.Int
	DataKey         []byte // populated when Active; WindowKey when !Active
	WindowKey       []byte
}

type Keeper struct {
	cdc      codec.BinaryCodec
	storeKey storetypes.StoreKey

	bankKeeper types.BankKeeper
	authority  string
}

func NewKeeper(
	cdc codec.BinaryCodec,
	storeKey storetypes.StoreKey,
	bankKeeper types.BankKeeper,
	authority string,
) Keeper {
	if _, err := sdk.AccAddressFromBech32(authority); err != nil {
		panic(fmt.Sprintf("invalid authority address: %s", authority))
	}

	return Keeper{
		cdc:        cdc,
		storeKey:   storeKey,
		bankKeeper: bankKeeper,
		authority:  authority,
	}
}

// Logger returns a module-specific logger
func (k Keeper) Logger(ctx sdk.Context) log.Logger {
	return ctx.Logger().With("module", "x/"+types.ModuleName)
}

// GetAuthority returns the module's authority
func (k Keeper) GetAuthority() string {
	return k.authority
}

// GetParams get all parameters as types.Params
func (k Keeper) GetParams(ctx sdk.Context) types.Params {
	store := ctx.KVStore(k.storeKey)
	bz := store.Get(types.ParamsKey)
	if bz == nil {
		return types.DefaultParams()
	}

	var params types.Params
	k.cdc.MustUnmarshal(bz, &params)
	return params
}

// SetParams set the params
func (k Keeper) SetParams(ctx sdk.Context, params types.Params) error {
	if err := params.Validate(); err != nil {
		return err
	}

	markMutated(ctx)
	store := ctx.KVStore(k.storeKey)
	bz, err := k.cdc.Marshal(&params)
	if err != nil {
		return err
	}
	store.Set(types.ParamsKey, bz)

	return nil
}

// GetChannelFlow gets the current flow state for a channel and denom (backward compatibility - uses legacy key)
func (k Keeper) GetChannelFlow(ctx sdk.Context, channelID, denom string) (types.ChannelFlow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowKeyLegacy(channelID, denom)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlow{NetFlow: sdkmath.ZeroInt()}, false
	}

	var flow types.ChannelFlow
	k.cdc.MustUnmarshal(bz, &flow)
	return flow, true
}

// SetChannelFlow sets the flow state for a channel and denom (backward compatibility - uses legacy key)
func (k Keeper) SetChannelFlow(ctx sdk.Context, channelID, denom string, flow types.ChannelFlow) {
	markMutated(ctx)
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowKeyLegacy(channelID, denom)
	bz := k.cdc.MustMarshal(&flow)
	store.Set(key, bz)
}

// GetChannelFlowWindow gets the time window for a channel and denom (backward compatibility - uses legacy key)
func (k Keeper) GetChannelFlowWindow(ctx sdk.Context, channelID, denom string) (types.ChannelFlowWindow, bool) {
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowWindowKeyLegacy(channelID, denom)
	bz := store.Get(key)
	if bz == nil {
		return types.ChannelFlowWindow{}, false
	}

	var window types.ChannelFlowWindow
	k.cdc.MustUnmarshal(bz, &window)
	return window, true
}

// SetChannelFlowWindow sets the time window for a channel and denom (backward compatibility - uses legacy key)
func (k Keeper) SetChannelFlowWindow(ctx sdk.Context, channelID, denom string, window types.ChannelFlowWindow) {
	markMutated(ctx)
	store := ctx.KVStore(k.storeKey)
	key := types.ChannelFlowWindowKeyLegacy(channelID, denom)
	bz := k.cdc.MustMarshal(&window)
	store.Set(key, bz)
}

// ResetChannelFlowWindow resets the flow window for a channel and denom if it has expired (legacy function)
// Uses fixed window approach: window expires when currentHeight >= WindowStart + WindowDuration
// DEPRECATED: This function is kept for backward compatibility. Use ResetChannelFlowWindowWithTimeframe instead.
func (k Keeper) ResetChannelFlowWindow(ctx sdk.Context, channelID, denom string, windowDuration int64) {
	currentHeight := ctx.BlockHeight()
	window, found := k.GetChannelFlowWindow(ctx, channelID, denom)

	// Fixed window expiration check (overflow-safe)
	if !found || isWindowExpired(currentHeight, window.WindowStart, window.WindowDuration) {
		newWindow := types.ChannelFlowWindow{
			WindowStart:    currentHeight, // Always set to current block height (never future)
			WindowDuration: windowDuration,
		}
		k.SetChannelFlowWindow(ctx, channelID, denom, newWindow)
		// Reset flow to zero when window expires
		k.SetChannelFlow(ctx, channelID, denom, types.ChannelFlow{NetFlow: sdkmath.ZeroInt()})
	}
}

// UpdateChannelFlow updates the net flow for a channel and denom (legacy function)
// This function is kept for backward compatibility but should not be used with new configs
// positive amount = inflow, negative amount = outflow
// DEPRECATED: This function uses legacy window tracking. Use timeframe-based tracking instead.
func (k Keeper) UpdateChannelFlow(ctx sdk.Context, channelID, denom string, amount sdkmath.Int) {
	// This function is deprecated and should not be used
	// It's kept for backward compatibility with old test code
	// New code should use timeframe-based tracking via ApplyTransferTracking
}

// CheckRateLimit checks if a transfer would exceed ANY matching rate limit
// (both exact-channel configs and wildcard "" configs).
// CheckRateLimit is strictly read-only: it computes effective window state in
// memory without mutating KVStore so rejected packets cannot reset expired windows.
// Returns error acknowledgement if any rate limit would be exceeded, success acknowledgement otherwise.
// senderAddr is the address of the sender (empty string if not available).
func (k Keeper) CheckRateLimit(ctx sdk.Context, channelID string, denom string, amount sdkmath.Int, isInflow bool, senderAddr string) ibcexported.Acknowledgement {
	ack, _ := k.CheckRateLimitWithSnapshot(ctx, channelID, denom, amount, isInflow, senderAddr)
	return ack
}

// CheckRateLimitWithSnapshot performs the exact read-only rate-limit check as
// CheckRateLimit and, on success, returns a request-scoped RateLimitSnapshot
// containing the already-loaded Params, windows, flows, unique-sender metadata,
// and per-address counters so ApplyTransferTracking avoids re-reading KVStore.
func (k Keeper) CheckRateLimitWithSnapshot(
	ctx sdk.Context,
	channelID string,
	denom string,
	amount sdkmath.Int,
	isInflow bool,
	senderAddr string,
) (ibcexported.Acknowledgement, *RateLimitSnapshot) {
	store := ctx.KVStore(k.storeKey)
	params := k.getParamsFromStore(store)

	// Find ALL matching configs for this channel and denom (exact-channel + wildcard "")
	configs := params.FindMatchingConfigs(channelID, denom)

	// If no config matches, allow the transfer (no rate limit)
	if len(configs) == 0 {
		return types.NewSuccessAcknowledgement(), &RateLimitSnapshot{Params: params}
	}

	checkedDelta := amount
	if !isInflow {
		checkedDelta = amount.Neg()
	}
	snap := &RateLimitSnapshot{
		Params:       params,
		Configs:      make([]ConfigSnapshot, 0, len(configs)),
		CheckedDelta: checkedDelta,
		CheckedAbs:   amount.Abs(),
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(channelID)
		cfgSnap := ConfigSnapshot{
			Config:      config,
			FlowChannel: flowChannel,
		}

		// Check multiple timeframe supply shift limits
		if len(config.SupplyShiftLimits) > 0 {
			cfgSnap.SupplyShifts = make([]SupplyShiftSnapshot, 0, len(config.SupplyShiftLimits))
			for _, limit := range config.SupplyShiftLimits {
				if limit.MaxAmount.IsZero() {
					continue // Limit disabled
				}

				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				windowKey := types.ChannelFlowWindowKey(flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration)
				window, found := k.getChannelFlowWindowByKey(store, windowKey)

				active := found && !isWindowExpired(now, window.WindowStart, windowDuration)
				currentNetFlow := zeroInt
				var flowKey []byte
				if active {
					flowKey = types.ChannelFlowKey(flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration)
					flow, _ := k.getChannelFlowByKey(store, flowKey)
					currentNetFlow = flow.NetFlow
				}

				// Calculate new flow after this transfer
				newFlow := currentNetFlow
				if isInflow {
					newFlow = newFlow.Add(amount)
				} else {
					newFlow = newFlow.Sub(amount)
				}

				// Check if the absolute value of net flow exceeds the limit
				absNewFlow := newFlow.Abs()
				if absNewFlow.GT(limit.MaxAmount) {
					return types.NewCustomErrorAcknowledgement(
						fmt.Sprintf("rate limit exceeded: supply shift limit exceeded: channel=%s, denom=%s, amount=%s, limit=%s, new_flow=%s", flowChannel, denom, amount.String(), limit.MaxAmount.String(), absNewFlow.String()),
					), nil
				}

				cfgSnap.SupplyShifts = append(cfgSnap.SupplyShifts, SupplyShiftSnapshot{
					Limit:       limit,
					Now:         now,
					Duration:    windowDuration,
					WindowStart: window.WindowStart,
					Active:      active,
					NetFlow:     currentNetFlow,
					NextNetFlow: newFlow,
					FlowKey:     flowKey,
					WindowKey:   windowKey,
				})
			}
		}

		// Check unique sender limits (only for inflows with sender address)
		if isInflow && senderAddr != "" && len(config.UniqueSenderLimits) > 0 {
			cfgSnap.UniqueSenders = make([]UniqueSenderSnapshot, 0, len(config.UniqueSenderLimits))
			for _, limit := range config.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue // Limit disabled
				}

				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				uSnap, ok := k.checkUniqueSenderLimit(store, flowChannel, denom, senderAddr, limit, now, windowDuration)
				if !ok {
					return types.NewCustomErrorAcknowledgement(
						fmt.Sprintf("rate limit exceeded: unique sender limit exceeded: channel=%s, denom=%s, sender=%s, current_unique_senders=%d, max_unique_senders=%d", flowChannel, denom, senderAddr, uSnap.Count, limit.MaxUniqueSenders),
					), nil
				}

				cfgSnap.UniqueSenders = append(cfgSnap.UniqueSenders, uSnap)
			}
		}

		// Check per-address limits (only if sender address is provided)
		if senderAddr != "" && len(config.AddressLimits) > 0 {
			cfgSnap.Addresses = make([]AddressLimitSnapshot, 0, len(config.AddressLimits))
			for _, limit := range config.AddressLimits {
				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				windowKey := types.AddressTransferWindowKey(senderAddr, flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration)
				window, found := k.getAddressTransferWindowByKey(store, windowKey)

				active := found && !isWindowExpired(now, window.WindowStart, windowDuration)
				currentCount := int64(0)
				currentAmount := zeroInt
				var dataKey []byte
				if active {
					dataKey = types.AddressTransferDataKey(senderAddr, flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration)
					data, _ := k.getAddressTransferDataByKey(store, dataKey)
					currentCount = data.TransferCount
					currentAmount = data.TotalAmount
				}

				// Check transfer count limit
				if limit.MaxTransfers > 0 {
					newCount := currentCount + 1
					if newCount > limit.MaxTransfers {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address transfer count limit exceeded: channel=%s, denom=%s, sender=%s, current_count=%d, max_transfers=%d", flowChannel, denom, senderAddr, currentCount, limit.MaxTransfers),
						), nil
					}
				}

				// Check amount limit
				var nextTotalAmount sdkmath.Int
				if !limit.MaxAmount.IsZero() {
					nextTotalAmount = currentAmount.Add(amount)
					if nextTotalAmount.GT(limit.MaxAmount) {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address amount limit exceeded: channel=%s, denom=%s, sender=%s, current_amount=%s, new_amount=%s, max_amount=%s", flowChannel, denom, senderAddr, currentAmount.String(), nextTotalAmount.String(), limit.MaxAmount.String()),
						), nil
					}
				}

				cfgSnap.Addresses = append(cfgSnap.Addresses, AddressLimitSnapshot{
					Limit:           limit,
					Now:             now,
					Duration:        windowDuration,
					WindowStart:     window.WindowStart,
					Active:          active,
					TransferCount:   currentCount,
					TotalAmount:     currentAmount,
					NextTotalAmount: nextTotalAmount,
					DataKey:         dataKey,
					WindowKey:       windowKey,
				})
			}
		}

		snap.Configs = append(snap.Configs, cfgSnap)
	}

	return types.NewSuccessAcknowledgement(), snap
}

func (k Keeper) getParamsFromStore(store storetypes.KVStore) types.Params {
	bz := store.Get(types.ParamsKey)
	if bz == nil {
		return types.DefaultParams()
	}

	var params types.Params
	k.cdc.MustUnmarshal(bz, &params)
	return params
}

// PendingScopeForConfig namespaces wildcard config pending-window records
// separately from exact-channel config records so both can coexist for the
// same packet and timeframe without overwriting each other.
func PendingScopeForConfig(baseScope string, config *types.RateLimitConfig) string {
	if config.ChannelId == "" {
		return baseScope + ":*"
	}
	return baseScope
}

// ApplyTransferTracking updates supply-shift, unique-sender, per-address, and
// optional pending-transfer window tracking for a completed packet in a single
// pass. When snap is non-nil (produced by CheckRateLimitWithSnapshot with no
// intervening rate-limit store mutations), it writes directly from snap with
// zero redundant KV reads. When snap is nil (e.g. after re-entrant store
// mutations during OnRecvPacket), it reloads fresh state in a single pass.
func (k Keeper) ApplyTransferTracking(
	ctx sdk.Context,
	port string,
	channelID string,
	sequence uint64,
	denom string,
	amount sdkmath.Int,
	isInflow bool,
	senderAddr string,
	recordPending bool,
	snap *RateLimitSnapshot,
) {
	store := ctx.KVStore(k.storeKey)
	absAmount := amount.Abs()

	setPending := func(scope string, timeframeType types.TimeframeType, timeframeDuration int64, windowStart int64) {
		var key []byte
		if isInflow {
			key = types.PendingReceiveKey(port, channelID, sequence, scope, int32(timeframeType), timeframeDuration)
		} else {
			key = types.PendingSendKey(port, channelID, sequence, scope, int32(timeframeType), timeframeDuration)
		}
		store.Set(key, sdk.Uint64ToBigEndian(uint64(windowStart)))
	}

	if snap != nil {
		if len(snap.Configs) == 0 {
			return
		}
		markMutated(ctx)
		deltaMatches := !snap.CheckedDelta.IsNil() && snap.CheckedDelta.Equal(amount)
		absMatches := !snap.CheckedAbs.IsNil() && snap.CheckedAbs.Equal(absAmount)

		for i := range snap.Configs {
			cfgSnap := &snap.Configs[i]
			flowChannel := cfgSnap.FlowChannel
			supplyScope := PendingScopeForConfig(types.PendingSendScopeSupplyShift, cfgSnap.Config)
			addrScope := PendingScopeForConfig(types.PendingSendScopeAddress, cfgSnap.Config)

			for _, s := range cfgSnap.SupplyShifts {
				var windowStart int64
				var newNetFlow sdkmath.Int
				var flowKey []byte
				if !s.Active {
					windowStart = s.Now
					winKey := s.WindowKey
					if winKey == nil {
						winKey = types.ChannelFlowWindowKey(flowChannel, denom, int32(s.Limit.TimeframeType), s.Limit.TimeframeDuration)
					}
					k.setChannelFlowWindowByKey(store, winKey, types.ChannelFlowWindow{
						WindowStart:    s.Now,
						WindowDuration: s.Duration,
					})
					flowKey = make([]byte, len(winKey))
					copy(flowKey, winKey)
					flowKey[0] = types.KeyPrefixChannelFlow[0]
					newNetFlow = amount
				} else {
					windowStart = s.WindowStart
					flowKey = s.FlowKey
					if flowKey == nil {
						flowKey = types.ChannelFlowKey(flowChannel, denom, int32(s.Limit.TimeframeType), s.Limit.TimeframeDuration)
					}
					if deltaMatches && !s.NextNetFlow.IsNil() {
						newNetFlow = s.NextNetFlow
					} else {
						newNetFlow = s.NetFlow.Add(amount)
					}
				}
				k.setChannelFlowByKey(store, flowKey, types.ChannelFlow{
					NetFlow: newNetFlow,
				})
				if recordPending {
					setPending(supplyScope, s.Limit.TimeframeType, s.Limit.TimeframeDuration, windowStart)
				}
			}

			if isInflow && senderAddr != "" {
				for _, u := range cfgSnap.UniqueSenders {
					k.applyUniqueSenderSnapshot(store, flowChannel, denom, senderAddr, u)
				}
			}

			if senderAddr != "" {
				for _, a := range cfgSnap.Addresses {
					var windowStart int64
					var newData types.AddressTransferData
					var dataKey []byte
					if !a.Active {
						windowStart = a.Now
						winKey := a.WindowKey
						if winKey == nil {
							winKey = types.AddressTransferWindowKey(senderAddr, flowChannel, denom, int32(a.Limit.TimeframeType), a.Limit.TimeframeDuration)
						}
						k.setAddressTransferWindowByKey(store, winKey, types.ChannelFlowWindow{
							WindowStart:    a.Now,
							WindowDuration: a.Duration,
						})
						dataKey = make([]byte, len(winKey))
						copy(dataKey, winKey)
						dataKey[0] = types.KeyPrefixAddressTransferData[0]
						newData = types.AddressTransferData{
							TransferCount: 1,
							TotalAmount:   absAmount,
						}
					} else {
						windowStart = a.WindowStart
						dataKey = a.DataKey
						if dataKey == nil {
							dataKey = types.AddressTransferDataKey(senderAddr, flowChannel, denom, int32(a.Limit.TimeframeType), a.Limit.TimeframeDuration)
						}
						var nextTotal sdkmath.Int
						if absMatches && !a.NextTotalAmount.IsNil() {
							nextTotal = a.NextTotalAmount
						} else {
							nextTotal = a.TotalAmount.Add(absAmount)
						}
						newData = types.AddressTransferData{
							TransferCount: a.TransferCount + 1,
							TotalAmount:   nextTotal,
						}
					}
					k.setAddressTransferDataByKey(store, dataKey, newData)
					if recordPending {
						setPending(addrScope, a.Limit.TimeframeType, a.Limit.TimeframeDuration, windowStart)
					}
				}
			}
		}
		return
	}

	// Fallback path (no snapshot or re-entrant mutation detected): load fresh
	// KV state in a single pass with zero redundant reads/writes.
	params := k.getParamsFromStore(store)
	configs := params.FindMatchingConfigs(channelID, denom)
	if len(configs) == 0 {
		return
	}
	markMutated(ctx)

	for _, config := range configs {
		flowChannel := config.FlowChannelID(channelID)
		supplyScope := PendingScopeForConfig(types.PendingSendScopeSupplyShift, config)
		addrScope := PendingScopeForConfig(types.PendingSendScopeAddress, config)

		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
			window, found := k.getChannelFlowWindowWithTimeframe(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			var windowStart int64
			var newNetFlow sdkmath.Int
			if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
				windowStart = now
				k.setChannelFlowWindowWithTimeframe(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, types.ChannelFlowWindow{
					WindowStart:    now,
					WindowDuration: windowDuration,
				})
				newNetFlow = amount
			} else {
				windowStart = window.WindowStart
				flow, _ := k.getChannelFlowWithTimeframe(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				newNetFlow = flow.NetFlow.Add(amount)
			}
			k.setChannelFlowWithTimeframe(store, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, types.ChannelFlow{
				NetFlow: newNetFlow,
			})
			if recordPending {
				setPending(supplyScope, limit.TimeframeType, limit.TimeframeDuration, windowStart)
			}
		}

		if isInflow && senderAddr != "" {
			for _, limit := range config.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue
				}
				k.addUniqueSenderToStore(ctx, store, flowChannel, denom, senderAddr, limit.TimeframeType, limit.TimeframeDuration)
			}
		}

		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				window, found := k.getAddressTransferWindow(store, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				var windowStart int64
				var newData types.AddressTransferData
				if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
					windowStart = now
					k.setAddressTransferWindow(store, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, types.ChannelFlowWindow{
						WindowStart:    now,
						WindowDuration: windowDuration,
					})
					newData = types.AddressTransferData{
						TransferCount: 1,
						TotalAmount:   absAmount,
					}
				} else {
					windowStart = window.WindowStart
					data, _ := k.getAddressTransferData(store, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
					data.TransferCount++
					data.TotalAmount = data.TotalAmount.Add(absAmount)
					newData = data
				}
				k.setAddressTransferData(store, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, newData)
				if recordPending {
					setPending(addrScope, limit.TimeframeType, limit.TimeframeDuration, windowStart)
				}
			}
		}
	}
}
