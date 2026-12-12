package keeper

import (
	"fmt"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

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
	// New code should use timeframe-based tracking via updateTrackingAfterTransfer
}

// CheckRateLimit checks if a transfer would exceed ANY matching rate limit
// (both exact-channel configs and wildcard "" configs).
// CheckRateLimit is strictly read-only: it computes effective window state in
// memory without mutating KVStore so rejected packets cannot reset expired windows.
// Returns error acknowledgement if any rate limit would be exceeded, success acknowledgement otherwise.
// senderAddr is the address of the sender (empty string if not available).
func (k Keeper) CheckRateLimit(ctx sdk.Context, channelID string, denom string, amount sdkmath.Int, isInflow bool, senderAddr string) ibcexported.Acknowledgement {
	params := k.GetParams(ctx)

	// Find ALL matching configs for this channel and denom (exact-channel + wildcard "")
	configs := params.FindMatchingConfigs(channelID, denom)

	// If no config matches, allow the transfer (no rate limit)
	if len(configs) == 0 {
		return types.NewSuccessAcknowledgement()
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(channelID)

		// Check multiple timeframe supply shift limits
		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue // Limit disabled
			}

			now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
			window, found := k.GetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

			currentNetFlow := sdkmath.ZeroInt()
			if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
				flow, _ := k.GetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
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
				)
			}
		}

		// Check unique sender limits (only for inflows with sender address)
		if isInflow && senderAddr != "" {
			for _, limit := range config.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue // Limit disabled
				}

				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				window, found := k.GetUniqueSendersWindow(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

				var currentSenders []string
				if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
					senders, _ := k.GetUniqueSenders(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
					currentSenders = senders.Senders
				}

				// Check if sender is already in the list
				senderExists := false
				for _, addr := range currentSenders {
					if addr == senderAddr {
						senderExists = true
						break
					}
				}

				// If sender doesn't exist, check if adding them would exceed limit
				if !senderExists {
					if int64(len(currentSenders)) >= limit.MaxUniqueSenders {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: unique sender limit exceeded: channel=%s, denom=%s, sender=%s, current_unique_senders=%d, max_unique_senders=%d", flowChannel, denom, senderAddr, len(currentSenders), limit.MaxUniqueSenders),
						)
					}
				}
			}
		}

		// Check per-address limits (only if sender address is provided)
		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				window, found := k.GetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

				currentCount := int64(0)
				currentAmount := sdkmath.ZeroInt()
				if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
					data, _ := k.GetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
					currentCount = data.TransferCount
					currentAmount = data.TotalAmount
				}

				// Check transfer count limit
				if limit.MaxTransfers > 0 {
					newCount := currentCount + 1
					if newCount > limit.MaxTransfers {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address transfer count limit exceeded: channel=%s, denom=%s, sender=%s, current_count=%d, max_transfers=%d", flowChannel, denom, senderAddr, currentCount, limit.MaxTransfers),
						)
					}
				}

				// Check amount limit
				if !limit.MaxAmount.IsZero() {
					newAmount := currentAmount.Add(amount)
					if newAmount.GT(limit.MaxAmount) {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address amount limit exceeded: channel=%s, denom=%s, sender=%s, current_amount=%s, new_amount=%s, max_amount=%s", flowChannel, denom, senderAddr, currentAmount.String(), newAmount.String(), limit.MaxAmount.String()),
						)
					}
				}
			}
		}
	}

	return types.NewSuccessAcknowledgement()
}
