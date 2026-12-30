package customhooks

import (
	"encoding/json"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/bech32fast"
	"github.com/bitbadges/bitbadgeschain/x/custom-hooks/keeper"
	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	ibchookstypes "github.com/bitbadges/bitbadgeschain/x/ibc-hooks/types"
)

// CustomHooks implements OnRecvPacketOverrideHooks to execute custom hooks and control acknowledgement
type CustomHooks struct {
	keeper              keeper.Keeper
	bech32PrefixAccAddr string
}

// NewCustomHooks creates a new CustomHooks instance
func NewCustomHooks(keeper keeper.Keeper, bech32PrefixAccAddr string) *CustomHooks {
	return &CustomHooks{
		keeper:              keeper,
		bech32PrefixAccAddr: bech32PrefixAccAddr,
	}
}

// OnRecvPacketOverride implements OnRecvPacketOverrideHooks interface
// This allows us to control the acknowledgement and fail the packet if the hook fails
// Both IBC transfer and hook execution are wrapped in a cached context to ensure atomicity
func (h *CustomHooks) OnRecvPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelID string, packet channeltypes.Packet, relayer sdk.AccAddress) ibcexported.Acknowledgement {
	h.keeper.Logger(ctx).Info("custom-hooks: OnRecvPacketOverride", "packet", packet)

	// Check if this is an ICS20 packet and parse hook data before executing IBC transfer.
	// Reuse already-unmarshaled ICS-20 packet data from upstream middleware (e.g. ibc-rate-limit)
	// when packet bytes match verbatim to avoid duplicate json.Unmarshal work.
	packetData := packet.GetData()
	data, isIcs20 := ibchooks.GetParsedICS20Packet(ctx, packetData)
	if !isIcs20 {
		isIcs20, data = isIcs20Packet(packetData)
	}
	var hookData *customhookstypes.HookData
	var parseErr error
	if isIcs20 {
		hookData, parseErr = customhookstypes.ParseHookDataFromMemo(data.GetMemo())
		if parseErr != nil {
			h.keeper.Logger(ctx).Error("custom-hooks: failed to parse memo", "error", parseErr)
			// Return custom error acknowledgement with deterministic error string
			return customhookstypes.NewCustomErrorAcknowledgement("failed to parse hook data from memo")
		}
	}

	// If no hook data, execute IBC transfer normally (no atomicity needed)
	if !isIcs20 || hookData == nil {
		return im.App.OnRecvPacket(ctx, channelID, packet, relayer)
	}

	// Derive intermediate sender address BEFORE executing the IBC transfer and
	// enforce that data.Receiver matches senderBech32. Otherwise a counterparty
	// sender could divert data.Receiver to another account while still invoking
	// ExecuteHook as senderAddr to sweep residual funds held at senderAddr.
	sender := data.GetSender()
	channel := packet.GetDestChannel()
	originalSender := sender

	senderBech32, err := ibchookstypes.DeriveIntermediateSender(channel, sender, h.bech32PrefixAccAddr)
	if err != nil {
		h.keeper.Logger(ctx).Error("custom-hooks: failed to derive intermediate sender", "error", err)
		return customhookstypes.NewCustomErrorAcknowledgement("failed to derive intermediate sender")
	}

	if data.GetReceiver() != senderBech32 {
		h.keeper.Logger(ctx).Error("custom-hooks: receiver mismatch", "expected", senderBech32, "got", data.GetReceiver())
		return customhookstypes.NewCustomErrorAcknowledgement(
			fmt.Sprintf("custom-hooks receiver must match derived intermediate sender: expected %s, got %s", senderBech32, data.GetReceiver()),
		)
	}

	// Convert sender string to AccAddress
	senderAddr, err := bech32fast.AccAddressFromBech32(senderBech32)
	if err != nil {
		h.keeper.Logger(ctx).Error("custom-hooks: failed to convert sender to AccAddress", "error", err)
		return customhookstypes.NewCustomErrorAcknowledgement(fmt.Sprintf("invalid sender address: %s", senderBech32))
	}

	// We have hook data - need atomicity between IBC transfer and hook execution
	// Wrap both operations in a cached context to ensure atomicity
	cacheCtx, writeCache := ctx.CacheContext()

	// Execute IBC transfer in cached context
	ack := im.App.OnRecvPacket(cacheCtx, channelID, packet, relayer)
	if ack == nil {
		return customhookstypes.NewCustomErrorAcknowledgement("custom hooks require synchronous transfer completion")
	}

	// If the IBC transfer itself failed, discard cache and return error
	if !ack.Success() {
		// Cache context is automatically discarded - no state changes committed
		return ack
	}

	// IBC transfer succeeded in cached context - now execute hook in same cached context
	// Extract amount and denom from already-parsed ICS-20 packet data
	amountSDK, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok {
		h.keeper.Logger(ctx).Error("custom-hooks: failed to parse amount from packet")
		// Cache context is automatically discarded - no state changes committed
		return customhookstypes.NewCustomErrorAcknowledgement(fmt.Sprintf("failed to parse amount from packet: %s", data.Amount))
	}

	// The packet's denom is the denom in the sender chain. This needs to be converted to the local denom.
	denom := extractLocalDenomOnRecv(packet, data.Denom)

	// log sender and channel
	h.keeper.Logger(ctx).Info("custom-hooks: sender", "sender", sender)
	h.keeper.Logger(ctx).Info("custom-hooks: channel", "channel", channel)

	tokenCoin := sdk.NewCoin(denom, amountSDK)

	// Execute hook in the same cached context as IBC transfer
	hookAck := h.keeper.ExecuteHook(cacheCtx, senderAddr, hookData, tokenCoin, originalSender)
	if !hookAck.Success() {
		h.keeper.Logger(ctx).Error("custom-hooks: failed to execute hook")
		// Cache context is automatically discarded - no state changes committed
		// Both IBC transfer and hook state changes are rolled back atomically
		return hookAck
	}

	// Both IBC transfer and hook succeeded in cached context
	// Commit all state changes atomically
	writeCache()

	// Return the IBC transfer ack (which we know is successful)
	// Both IBC transfer and hook state are now committed atomically
	return ack
}

// OnAcknowledgementPacketAfterHook handles post-acknowledgement recovery for outbound
// packets originated by swap_and_action hooks.
func (h *CustomHooks) OnAcknowledgementPacketAfterHook(ctx sdk.Context, packet channeltypes.Packet, acknowledgement []byte) {
	h.keeper.HandleIBCAcknowledgement(ctx, packet, acknowledgement)
}

// OnTimeoutPacketAfterHook handles post-timeout recovery for outbound packets
// originated by swap_and_action hooks.
func (h *CustomHooks) OnTimeoutPacketAfterHook(ctx sdk.Context, packet channeltypes.Packet) {
	h.keeper.HandleIBCTimeout(ctx, packet)
}

// OnAcknowledgementPacketOverride delegates to the underlying IBC application and then
// runs custom-hooks outbound recovery handling.
func (h *CustomHooks) OnAcknowledgementPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelID string, packet channeltypes.Packet, acknowledgement []byte, relayer sdk.AccAddress) error {
	if err := im.App.OnAcknowledgementPacket(ctx, channelID, packet, acknowledgement, relayer); err != nil {
		return err
	}
	h.OnAcknowledgementPacketAfterHook(ctx, packet, acknowledgement)
	return nil
}

// OnTimeoutPacketOverride delegates to the underlying IBC application and then
// runs custom-hooks outbound recovery handling.
func (h *CustomHooks) OnTimeoutPacketOverride(im ibchooks.IBCMiddleware, ctx sdk.Context, channelID string, packet channeltypes.Packet, relayer sdk.AccAddress) error {
	if err := im.App.OnTimeoutPacket(ctx, channelID, packet, relayer); err != nil {
		return err
	}
	h.OnTimeoutPacketAfterHook(ctx, packet)
	return nil
}

// isIcs20Packet checks if the packet data is an ICS20 transfer packet
func isIcs20Packet(data []byte) (bool, transfertypes.FungibleTokenPacketData) {
	var packetData transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(data, &packetData); err != nil {
		return false, packetData
	}
	return true, packetData
}

// extractLocalDenomOnRecv resolves the local denom from a received IBC packet and
// already-parsed ICS-20 denom field, avoiding a redundant json.Unmarshal of packet.GetData().
func extractLocalDenomOnRecv(packet channeltypes.Packet, packetDenom string) string {
	d := transfertypes.ExtractDenomFromPath(packetDenom)

	if d.HasPrefix(packet.GetSourcePort(), packet.GetSourceChannel()) {
		// Token is returning home — strip the sender's prefix
		d.Trace = d.Trace[1:]
	} else {
		// Foreign token arriving — prepend our dest port/channel
		d.Trace = append([]transfertypes.Hop{transfertypes.NewHop(packet.GetDestPort(), packet.GetDestChannel())}, d.Trace...)
	}

	return d.IBCDenom()
}

// extractDenomFromPacketOnRecv resolves the local denom from a received IBC packet.
// Mirrors the denom resolution logic in ibc-go's OnRecvPacket (relay.go).
func extractDenomFromPacketOnRecv(packet channeltypes.Packet) (string, error) {
	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		return "", fmt.Errorf("cannot unmarshal ICS-20 transfer packet data: %w", err)
	}

	return extractLocalDenomOnRecv(packet, data.Denom), nil
}
