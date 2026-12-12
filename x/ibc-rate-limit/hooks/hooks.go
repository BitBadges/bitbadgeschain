package hooks

import (
	"encoding/json"
	"fmt"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"

	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"
	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

var (
	_ ibchooks.OnRecvPacketBeforeHooks              = &RateLimitHooks{}
	_ ibchooks.SendPacketBeforeHooks                = &RateLimitHooks{}
	_ ibchooks.OnRecvPacketOverrideHooks            = &RateLimitOverrideHooks{}
	_ ibchooks.SendPacketOverrideHooks              = &RateLimitOverrideHooks{}
	_ ibchooks.OnAcknowledgementPacketOverrideHooks = &RateLimitOverrideHooks{}
	_ ibchooks.OnTimeoutPacketOverrideHooks         = &RateLimitOverrideHooks{}
)

type RateLimitHooks struct {
	keeper keeper.Keeper
}

func NewRateLimitHooks(keeper keeper.Keeper) *RateLimitHooks {
	return &RateLimitHooks{
		keeper: keeper,
	}
}

// OnRecvPacketBeforeHook implements OnRecvPacketBeforeHooks
// This is called before processing an incoming IBC packet
func (h *RateLimitHooks) OnRecvPacketBeforeHook(ctx sdk.Context, channelID string, packet channeltypes.Packet, relayer sdk.AccAddress) {
	// Parse ICS20 packet
	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		// Not an ICS20 packet, skip
		return
	}

	// Extract amount
	amount, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok {
		// Invalid amount, will fail later
		return
	}

	// Extract denom (convert to local denom)
	// channelID is already provided as a parameter
	denom := extractDenomFromPacketOnRecv(packet, data.Denom)

	// Extract sender address
	senderAddr := data.Sender

	// Check rate limit for inflow
	ack := h.keeper.CheckRateLimit(ctx, channelID, denom, amount, true, senderAddr)
	if !ack.Success() {
		// Rate limit exceeded - this will be caught by the override hook
		h.keeper.Logger(ctx).Error("rate limit check failed on receive", "channel", channelID, "denom", denom, "amount", amount)
	}
}

// SendPacketBeforeHook implements SendPacketBeforeHooks
// This is called before sending an IBC packet
func (h *RateLimitHooks) SendPacketBeforeHook(ctx sdk.Context, sourcePort string, sourceChannel string, timeoutHeight clienttypes.Height, timeoutTimestamp uint64, data []byte) {
	// Parse ICS20 packet
	var packetData transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(data, &packetData); err != nil {
		// Not an ICS20 packet, skip
		return
	}

	// Extract amount
	amount, ok := sdkmath.NewIntFromString(packetData.Amount)
	if !ok {
		// Invalid amount, will fail later
		return
	}

	// Extract denom using unified function (security fix: MEDIUM-4)
	denom := extractDenomFromPacketOnSend(sourcePort, sourceChannel, packetData.Denom)

	// Extract sender address
	senderAddr := packetData.Sender

	// Check rate limit for outflow
	ack := h.keeper.CheckRateLimit(ctx, sourceChannel, denom, amount, false, senderAddr)
	if !ack.Success() {
		// Rate limit exceeded - log but don't fail here as we need to fail in override hook
		h.keeper.Logger(ctx).Error("rate limit check failed on send", "channel", sourceChannel, "denom", denom, "amount", amount)
	}
}

// OnRecvPacketOverrideHook implements OnRecvPacketOverrideHooks to actually reject packets
type RateLimitOverrideHooks struct {
	keeper keeper.Keeper
}

func NewRateLimitOverrideHooks(keeper keeper.Keeper) *RateLimitOverrideHooks {
	return &RateLimitOverrideHooks{
		keeper: keeper,
	}
}

// OnRecvPacketOverride implements OnRecvPacketOverrideHooks
func (h *RateLimitOverrideHooks) OnRecvPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelVersion string, packet channeltypes.Packet, relayer sdk.AccAddress) ibcexported.Acknowledgement {
	// Parse ICS20 packet
	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		// Not an ICS20 packet, pass through
		return im.App.OnRecvPacket(ctx, channelVersion, packet, relayer)
	}

	// Extract amount
	amount, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok {
		// Invalid amount, pass through (will fail later)
		return im.App.OnRecvPacket(ctx, channelVersion, packet, relayer)
	}

	// Extract denom
	denom := extractDenomFromPacketOnRecv(packet, data.Denom)

	// Extract sender address (from packet data)
	senderAddr := data.Sender

	// Check rate limit for inflow
	channelID := packet.GetDestChannel()
	rateLimitAck := h.keeper.CheckRateLimit(ctx, channelID, denom, amount, true, senderAddr)
	if !rateLimitAck.Success() {
		// Rate limit exceeded - reject packet
		h.keeper.Logger(ctx).Error("rate limit exceeded, rejecting packet",
			"channel", channelID,
			"denom", denom,
			"amount", amount.String(),
			"sender", senderAddr,
		)
		// Return the error acknowledgement from CheckRateLimit (already has deterministic error message)
		return rateLimitAck
	}

	// Rate limit check passed, process packet
	ack := im.App.OnRecvPacket(ctx, channelVersion, packet, relayer)

	// If packet was successful, update all tracking
	if ack == nil || ack.Success() {
		h.updateTrackingAfterTransfer(ctx, channelID, denom, amount, true, senderAddr)
		if ack == nil {
			h.recordPendingTransfer(ctx, packet.GetDestPort(), channelID, packet.GetSequence(), denom, senderAddr, true)
		}
	}

	return ack
}

// SendPacketOverride implements SendPacketOverrideHooks
func (h *RateLimitOverrideHooks) SendPacketOverride(i ibchooks.ICS4Middleware, ctx sdk.Context, sourcePort string, sourceChannel string, timeoutHeight clienttypes.Height, timeoutTimestamp uint64, data []byte) (uint64, error) {
	// Parse ICS20 packet
	var packetData transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(data, &packetData); err != nil {
		// Not an ICS20 packet, pass through
		return i.SendPacketNext(ctx, sourcePort, sourceChannel, timeoutHeight, timeoutTimestamp, data)
	}

	// Extract amount
	amount, ok := sdkmath.NewIntFromString(packetData.Amount)
	if !ok {
		// Invalid amount, pass through (will fail later)
		return i.SendPacketNext(ctx, sourcePort, sourceChannel, timeoutHeight, timeoutTimestamp, data)
	}

	// Extract denom using unified function (security fix: MEDIUM-4)
	denom := extractDenomFromPacketOnSend(sourcePort, sourceChannel, packetData.Denom)

	// Extract sender address (from packet data)
	senderAddr := packetData.Sender

	// Check rate limit for outflow
	ack := h.keeper.CheckRateLimit(ctx, sourceChannel, denom, amount, false, senderAddr)
	if !ack.Success() {
		// Rate limit exceeded - reject send
		h.keeper.Logger(ctx).Error("rate limit exceeded, rejecting send",
			"channel", sourceChannel,
			"denom", denom,
			"amount", amount.String(),
			"sender", senderAddr,
		)
		// Extract error message from acknowledgement for return
		channelAck, ok := ack.(channeltypes.Acknowledgement)
		if ok {
			if errResp, ok := channelAck.Response.(*channeltypes.Acknowledgement_Error); ok {
				return 0, fmt.Errorf("%s: %s", "rate limit exceeded", errResp.Error)
			}
		}
		// Fallback if acknowledgement format is unexpected
		return 0, fmt.Errorf("rate limit exceeded: channel=%s, denom=%s, amount=%s, sender=%s", sourceChannel, denom, amount.String(), senderAddr)
	}

	// Rate limit check passed, send packet
	seq, err := i.SendPacketNext(ctx, sourcePort, sourceChannel, timeoutHeight, timeoutTimestamp, data)
	if err == nil {
		// Update all tracking (negative for outflow)
		h.updateTrackingAfterTransfer(ctx, sourceChannel, denom, amount.Neg(), false, senderAddr)
		h.recordPendingSend(ctx, sourcePort, sourceChannel, seq, denom, senderAddr)
	}

	return seq, err
}

// recordPendingSend stores, per limit, the window the outbound debit landed in
// so that a later error ack or timeout can refund exactly that debit. Must run
// after updateTrackingAfterTransfer, which resets expired windows.
func (h *RateLimitOverrideHooks) recordPendingSend(ctx sdk.Context, sourcePort, sourceChannel string, sequence uint64, denom, senderAddr string) {
	h.recordPendingTransfer(ctx, sourcePort, sourceChannel, sequence, denom, senderAddr, false)
}

// pendingScopeForConfig namespaces wildcard config pending-window records
// separately from exact-channel config records so both can coexist for the
// same packet and timeframe without overwriting each other.
func pendingScopeForConfig(baseScope string, config *types.RateLimitConfig) string {
	if config.ChannelId == "" {
		return baseScope + ":*"
	}
	return baseScope
}

func (h *RateLimitOverrideHooks) recordPendingTransfer(ctx sdk.Context, sourcePort, sourceChannel string, sequence uint64, denom, senderAddr string, incoming bool) {
	setWindow := h.keeper.SetPendingSendWindow
	if incoming {
		setWindow = h.keeper.SetPendingReceiveWindow
	}
	params := h.keeper.GetParams(ctx)
	configs := params.FindMatchingConfigs(sourceChannel, denom)
	if len(configs) == 0 {
		return
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(sourceChannel)
		supplyScope := pendingScopeForConfig(types.PendingSendScopeSupplyShift, config)
		addrScope := pendingScopeForConfig(types.PendingSendScopeAddress, config)

		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			window, _ := h.keeper.GetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			setWindow(ctx, sourcePort, sourceChannel, sequence, supplyScope, limit.TimeframeType, limit.TimeframeDuration, window.WindowStart)
		}

		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				window, _ := h.keeper.GetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				setWindow(ctx, sourcePort, sourceChannel, sequence, addrScope, limit.TimeframeType, limit.TimeframeDuration, window.WindowStart)
			}
		}
	}
}

// OnAcknowledgementPacketOverride refunds outbound quota when the counterparty
// returns an error acknowledgement. A failed ACK means the sent tokens are
// refunded to the sender by the transfer module, so the quota we consumed on
// SendPacket must also be refunded or it is permanently burned. Successful
// ACKs are a no-op — the tracking applied at send time is correct.
func (h *RateLimitOverrideHooks) OnAcknowledgementPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelID string, packet channeltypes.Packet, acknowledgement []byte, relayer sdk.AccAddress) error {
	// Only refund on error acknowledgements.
	var ack channeltypes.Acknowledgement
	if err := transfertypes.ModuleCdc.UnmarshalJSON(acknowledgement, &ack); err != nil {
		// Malformed ack — let the inner module handle it; do not refund.
		return im.App.OnAcknowledgementPacket(ctx, channelID, packet, acknowledgement, relayer)
	}
	if ack.Success() {
		h.keeper.DeletePendingSend(ctx, packet.GetSourcePort(), packet.GetSourceChannel(), packet.GetSequence())
		return im.App.OnAcknowledgementPacket(ctx, channelID, packet, acknowledgement, relayer)
	}

	h.refundSendTracking(ctx, packet)
	return im.App.OnAcknowledgementPacket(ctx, channelID, packet, acknowledgement, relayer)
}

// OnTimeoutPacketOverride refunds outbound quota on packet timeout. A timeout
// means the packet was never received on the counterparty, so the transfer
// module refunds the coins and we must refund the quota we consumed.
func (h *RateLimitOverrideHooks) OnTimeoutPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelID string, packet channeltypes.Packet, relayer sdk.AccAddress) error {
	h.refundSendTracking(ctx, packet)
	return im.App.OnTimeoutPacket(ctx, channelID, packet, relayer)
}

// refundSendTracking undoes the tracking performed by updateTrackingAfterTransfer
// for a failed outbound transfer. The outflow was recorded as amount.Neg() on
// the netFlow, so the inverse is to add amount.Abs() back. A limit is only
// refunded when this packet holds a pending-send record for it and the window
// that record points at is still the current one; the records are then
// cleared so a packet can never be refunded twice.
func (h *RateLimitOverrideHooks) refundSendTracking(ctx sdk.Context, packet channeltypes.Packet) {
	h.refundTransferTracking(ctx, packet, false)
}

func (h *RateLimitOverrideHooks) WriteAcknowledgementAfterHook(ctx sdk.Context, packet ibcexported.PacketI, ack ibcexported.Acknowledgement, err error) {
	if err != nil || ack == nil {
		return
	}
	if ack.Success() {
		h.keeper.DeletePendingReceive(ctx, packet.GetDestPort(), packet.GetDestChannel(), packet.GetSequence())
		return
	}
	h.refundTransferTracking(ctx, packet, true)
}

func (h *RateLimitOverrideHooks) refundTransferTracking(ctx sdk.Context, packet ibcexported.PacketI, incoming bool) {
	var packetData transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &packetData); err != nil {
		return
	}
	amount, ok := sdkmath.NewIntFromString(packetData.Amount)
	if !ok {
		return
	}
	sourcePort := packet.GetSourcePort()
	sourceChannel := packet.GetSourceChannel()
	sequence := packet.GetSequence()
	denom := extractDenomFromPacketOnSend(sourcePort, sourceChannel, packetData.Denom)
	getWindow := h.keeper.GetPendingSendWindow
	deletePending := h.keeper.DeletePendingSend
	if incoming {
		sourcePort, sourceChannel = packet.GetDestPort(), packet.GetDestChannel()
		denom = extractDenomFromPacketOnRecv(channeltypes.Packet{SourcePort: packet.GetSourcePort(), SourceChannel: packet.GetSourceChannel(), DestinationPort: sourcePort, DestinationChannel: sourceChannel}, packetData.Denom)
		amount = amount.Neg()
		getWindow = h.keeper.GetPendingReceiveWindow
		deletePending = h.keeper.DeletePendingReceive
	}
	senderAddr := packetData.Sender
	defer deletePending(ctx, sourcePort, sourceChannel, sequence)

	params := h.keeper.GetParams(ctx)
	configs := params.FindMatchingConfigs(sourceChannel, denom)
	if len(configs) == 0 {
		return
	}

	hasExactConfig := false
	for _, cfg := range configs {
		if cfg.ChannelId != "" {
			hasExactConfig = true
			break
		}
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(sourceChannel)
		supplyScope := pendingScopeForConfig(types.PendingSendScopeSupplyShift, config)
		addrScope := pendingScopeForConfig(types.PendingSendScopeAddress, config)

		// Reverse supply shift tracking. Outflow added amount.Neg(); undo by adding amount.
		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			debitedAt, found := getWindow(ctx, sourcePort, sourceChannel, sequence, supplyScope, limit.TimeframeType, limit.TimeframeDuration)
			if !found && config.ChannelId == "" && !hasExactConfig {
				// Backward compatibility for in-flight wildcard packets stored under the un-namespaced scope.
				debitedAt, found = getWindow(ctx, sourcePort, sourceChannel, sequence, types.PendingSendScopeSupplyShift, limit.TimeframeType, limit.TimeframeDuration)
			}
			if !found {
				continue
			}
			h.keeper.ResetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			window, _ := h.keeper.GetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			if window.WindowStart != debitedAt {
				continue
			}
			flow, _ := h.keeper.GetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			flow.NetFlow = flow.NetFlow.Add(amount)
			h.keeper.SetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, flow)
		}

		// Reverse per-address tracking. TotalAmount is tracked as Abs(), so subtract Abs().
		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				debitedAt, found := getWindow(ctx, sourcePort, sourceChannel, sequence, addrScope, limit.TimeframeType, limit.TimeframeDuration)
				if !found && config.ChannelId == "" && !hasExactConfig {
					debitedAt, found = getWindow(ctx, sourcePort, sourceChannel, sequence, types.PendingSendScopeAddress, limit.TimeframeType, limit.TimeframeDuration)
				}
				if !found {
					continue
				}
				h.keeper.ResetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				window, _ := h.keeper.GetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				if window.WindowStart != debitedAt {
					continue
				}
				data, _ := h.keeper.GetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				if data.TransferCount > 0 {
					data.TransferCount--
				}
				absAmt := amount.Abs()
				if data.TotalAmount.GTE(absAmt) {
					data.TotalAmount = data.TotalAmount.Sub(absAmt)
				} else {
					data.TotalAmount = sdkmath.ZeroInt()
				}
				h.keeper.SetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, data)
			}
		}
	}
	// Unique-sender tracking is not reversed: we cannot know whether this sender
	// had other in-window transfers, and the cost of an over-count is a slightly
	// tighter limit, not a quota drain.
}

// updateTrackingAfterTransfer updates all tracking across every matching config after a successful transfer
func (h *RateLimitOverrideHooks) updateTrackingAfterTransfer(ctx sdk.Context, channelID, denom string, amount sdkmath.Int, isInflow bool, senderAddr string) {
	params := h.keeper.GetParams(ctx)
	configs := params.FindMatchingConfigs(channelID, denom)

	if len(configs) == 0 {
		return // No config, no tracking
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(channelID)

		// Update multiple timeframe supply shift limits
		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}
			h.keeper.ResetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			flow, _ := h.keeper.GetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
			flow.NetFlow = flow.NetFlow.Add(amount)
			h.keeper.SetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, flow)
		}

		// Update unique sender tracking (only for inflows)
		if isInflow && senderAddr != "" {
			for _, limit := range config.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue
				}
				h.keeper.ResetUniqueSendersWindow(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				h.keeper.AddUniqueSender(ctx, flowChannel, denom, senderAddr, limit.TimeframeType, limit.TimeframeDuration)
			}
		}

		// Update per-address tracking
		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				h.keeper.ResetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				data, _ := h.keeper.GetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				data.TransferCount++
				data.TotalAmount = data.TotalAmount.Add(amount.Abs()) // Use absolute value for tracking
				h.keeper.SetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration, data)
			}
		}
	}
}

// extractDenomFromPacketOnRecv extracts the local denom from a received packet
func extractDenomFromPacketOnRecv(packet channeltypes.Packet, packetDenom string) string {
	denom := packetDenom
	if transfertypes.ReceiverChainIsSource(packet.GetSourcePort(), packet.GetSourceChannel(), denom) {
		// Remove prefix added by sender chain
		voucherPrefix := transfertypes.GetDenomPrefix(packet.GetSourcePort(), packet.GetSourceChannel())
		unprefixedDenom := denom[len(voucherPrefix):]

		// coin denomination used in sending from the source chain
		denom = unprefixedDenom

		// The denomination used to send the coins is either the native denom or the hash of the path
		// if the denomination is not native.
		denomTrace := transfertypes.ParseDenomTrace(unprefixedDenom)
		if denomTrace.Path() != "" {
			denom = denomTrace.IBCDenom()
		} else {
			denom = unprefixedDenom
		}
	} else {
		// Chain is sink for the denom, build local denom
		denomTrace := transfertypes.ParseDenomTrace(transfertypes.GetDenomPrefix(packet.GetDestPort(), packet.GetDestChannel()) + denom)
		denom = denomTrace.IBCDenom()
	}
	return denom
}

// extractDenomFromPacketOnSend extracts the local denom for a sent packet
// This is the unified version that replaces duplicated inline logic
// (security fix: MEDIUM-4 - consistent denom extraction between send/receive paths)
func extractDenomFromPacketOnSend(sourcePort, sourceChannel, packetDenom string) string {
	denomTrace := transfertypes.ParseDenomTrace(packetDenom)
	if denomTrace.Path() == "" {
		return packetDenom
	}

	// ICS-20 packet data carries the full trace, while the local bank stores
	// vouchers under the hash of that full trace.
	return denomTrace.IBCDenom()
}
