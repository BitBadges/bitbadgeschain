package app

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	porttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
)

var _ porttypes.Middleware = &LegacyDenomIBCMiddleware{}

// LegacyDenomIBCMiddleware sits outermost on the ICS-20 transfer stack after
// the v37 9 -> 18 decimal migration so that legacy `ubadge` IBC vouchers
// minted on counterparty chains before v37 (e.g. Osmosis `channel-0`) remain
// permanently redeemable for 18-decimal `abadge` without stranding user funds,
// and in-flight pre-v37 outbound `ubadge` packets that time out or receive an
// error acknowledgement after v37 refund cleanly from the migrated `abadge`
// escrow account.
//
// Security invariant:
//   - OnRecvPacket ONLY rewrites packets whose wire denom is an exact
//     returning origin voucher `<sourcePort>/<sourceChannel>/ubadge`.
//     Underlying `transfer.Keeper` still enforces escrow solvency and
//     `TotalEscrowForDenom("abadge")`, so no more than the legitimately
//     escrowed balance on that channel can ever be redeemed.
//   - OnTimeoutPacket and OnAcknowledgementPacket ONLY rewrite outbound
//     packets whose wire denom is the bare legacy native denom `"ubadge"`.
//   - Sitting outside `ibc-hooks` / `ibc-rate-limit` ensures migrated `abadge`
//     rate-limit caps and flows are enforced on returning legacy vouchers and
//     refunded consistently on pre-v37 outbound timeouts/errors.
type LegacyDenomIBCMiddleware struct {
	app         porttypes.IBCModule
	ics4Wrapper porttypes.ICS4Wrapper
}

// NewLegacyDenomIBCMiddleware wraps an IBC transfer module stack.
func NewLegacyDenomIBCMiddleware(app porttypes.IBCModule, ics4 porttypes.ICS4Wrapper) *LegacyDenomIBCMiddleware {
	return &LegacyDenomIBCMiddleware{
		app:         app,
		ics4Wrapper: ics4,
	}
}

func (m *LegacyDenomIBCMiddleware) SetICS4Wrapper(wrapper porttypes.ICS4Wrapper) {
	m.ics4Wrapper = wrapper
}

func (m *LegacyDenomIBCMiddleware) SetUnderlyingApplication(app porttypes.IBCModule) {
	m.app = app
}

func (m *LegacyDenomIBCMiddleware) OnChanOpenInit(
	ctx sdk.Context,
	order channeltypes.Order,
	connectionHops []string,
	portID, channelID string,
	counterparty channeltypes.Counterparty,
	version string,
) (string, error) {
	return m.app.OnChanOpenInit(ctx, order, connectionHops, portID, channelID, counterparty, version)
}

func (m *LegacyDenomIBCMiddleware) OnChanOpenTry(
	ctx sdk.Context,
	order channeltypes.Order,
	connectionHops []string,
	portID, channelID string,
	counterparty channeltypes.Counterparty,
	counterpartyVersion string,
) (string, error) {
	return m.app.OnChanOpenTry(ctx, order, connectionHops, portID, channelID, counterparty, counterpartyVersion)
}

func (m *LegacyDenomIBCMiddleware) OnChanOpenAck(
	ctx sdk.Context,
	portID, channelID, counterpartyChannelID, counterpartyVersion string,
) error {
	return m.app.OnChanOpenAck(ctx, portID, channelID, counterpartyChannelID, counterpartyVersion)
}

func (m *LegacyDenomIBCMiddleware) OnChanOpenConfirm(ctx sdk.Context, portID, channelID string) error {
	return m.app.OnChanOpenConfirm(ctx, portID, channelID)
}

func (m *LegacyDenomIBCMiddleware) OnChanCloseInit(ctx sdk.Context, portID, channelID string) error {
	return m.app.OnChanCloseInit(ctx, portID, channelID)
}

func (m *LegacyDenomIBCMiddleware) OnChanCloseConfirm(ctx sdk.Context, portID, channelID string) error {
	return m.app.OnChanCloseConfirm(ctx, portID, channelID)
}

// OnRecvPacket rewrites returning legacy `<sourcePort>/<sourceChannel>/ubadge`
// vouchers into `<sourcePort>/<sourceChannel>/abadge` scaled by 10^9 so
// `ibc-rate-limit`, `ibc-hooks`, PFM, and `ibc/transfer` unescrow from the
// migrated `abadge` escrow account seamlessly.
func (m *LegacyDenomIBCMiddleware) OnRecvPacket(
	ctx sdk.Context,
	channelVersion string,
	packet channeltypes.Packet,
	relayer sdk.AccAddress,
) ibcexported.Acknowledgement {
	rewritten, changed := rewriteLegacyInboundPacket(ctx, packet)
	if changed {
		return m.app.OnRecvPacket(ctx, channelVersion, rewritten, relayer)
	}
	return m.app.OnRecvPacket(ctx, channelVersion, packet, relayer)
}

// OnAcknowledgementPacket rewrites bare legacy `"ubadge"` outbound packets
// sent prior to v37 so error-ack refunds unescrow migrated `abadge` and
// rate-limit refunds match migrated `abadge` flows.
func (m *LegacyDenomIBCMiddleware) OnAcknowledgementPacket(
	ctx sdk.Context,
	channelVersion string,
	packet channeltypes.Packet,
	acknowledgement []byte,
	relayer sdk.AccAddress,
) error {
	rewritten, changed := rewriteLegacyOutboundPacket(ctx, packet)
	if changed {
		return m.app.OnAcknowledgementPacket(ctx, channelVersion, rewritten, acknowledgement, relayer)
	}
	return m.app.OnAcknowledgementPacket(ctx, channelVersion, packet, acknowledgement, relayer)
}

// OnTimeoutPacket rewrites bare legacy `"ubadge"` outbound packets sent prior
// to v37 so timeout refunds unescrow migrated `abadge` and rate-limit refunds
// match migrated `abadge` flows.
func (m *LegacyDenomIBCMiddleware) OnTimeoutPacket(
	ctx sdk.Context,
	channelVersion string,
	packet channeltypes.Packet,
	relayer sdk.AccAddress,
) error {
	rewritten, changed := rewriteLegacyOutboundPacket(ctx, packet)
	if changed {
		return m.app.OnTimeoutPacket(ctx, channelVersion, rewritten, relayer)
	}
	return m.app.OnTimeoutPacket(ctx, channelVersion, packet, relayer)
}

func (m *LegacyDenomIBCMiddleware) SendPacket(
	ctx sdk.Context,
	sourcePort, sourceChannel string,
	timeoutHeight clienttypes.Height,
	timeoutTimestamp uint64,
	data []byte,
) (uint64, error) {
	return m.ics4Wrapper.SendPacket(ctx, sourcePort, sourceChannel, timeoutHeight, timeoutTimestamp, data)
}

func (m *LegacyDenomIBCMiddleware) WriteAcknowledgement(
	ctx sdk.Context,
	packet ibcexported.PacketI,
	ack ibcexported.Acknowledgement,
) error {
	return m.ics4Wrapper.WriteAcknowledgement(ctx, packet, ack)
}

func (m *LegacyDenomIBCMiddleware) GetAppVersion(ctx sdk.Context, portID, channelID string) (string, bool) {
	return m.ics4Wrapper.GetAppVersion(ctx, portID, channelID)
}

// rewriteLegacyInboundPacket checks whether `packet` carries an ICS-20
// returning voucher for the retired native denom on this channel:
// `data.Denom == "<sourcePort>/<sourceChannel>/ubadge"`.
// If so, it returns a shallow copy of `packet` whose Data JSON has
// `denom = "<sourcePort>/<sourceChannel>/abadge"` and `amount = amount * 10^9`.
func rewriteLegacyInboundPacket(ctx sdk.Context, packet channeltypes.Packet) (channeltypes.Packet, bool) {
	if appparams.LegacyBaseCoinUnit == appparams.BaseCoinUnit {
		return packet, false
	}

	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		return packet, false
	}

	prefix := fmt.Sprintf("%s/%s/", packet.GetSourcePort(), packet.GetSourceChannel())
	if !strings.HasPrefix(data.Denom, prefix) {
		return packet, false
	}
	baseDenom := strings.TrimPrefix(data.Denom, prefix)
	if baseDenom != appparams.LegacyBaseCoinUnit {
		return packet, false
	}

	amt, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok || !amt.IsPositive() {
		return packet, false
	}

	// Multiply in math/big before constructing sdkmath.Int so a crafted
	// near-256-bit packet amount cannot panic sdkmath.Int.Mul.
	bigScaled := new(big.Int).Mul(amt.BigInt(), v37.ConversionFactor.BigInt())
	if bigScaled.BitLen() > sdkmath.MaxBitLen {
		return packet, false
	}
	scaledAmt := sdkmath.NewIntFromBigInt(bigScaled)

	data.Denom = prefix + appparams.BaseCoinUnit
	data.Amount = scaledAmt.String()

	bz, err := json.Marshal(data)
	if err != nil {
		return packet, false
	}

	out := packet
	out.Data = bz

	ctx.Logger().Info(
		"v37 ibc legacy redemption: translated returning ubadge voucher to abadge",
		"dest_channel", packet.GetDestChannel(),
		"source_channel", packet.GetSourceChannel(),
		"sequence", packet.GetSequence(),
		"legacy_amount", amt.String(),
		"migrated_amount", scaledAmt.String(),
	)
	return out, true
}

// rewriteLegacyOutboundPacket checks whether an outbound packet sent before v37
// carries the bare retired native denom `"ubadge"` and translates it to
// `"abadge"` * 10^9 for timeout and error-ack refund handling.
func rewriteLegacyOutboundPacket(ctx sdk.Context, packet channeltypes.Packet) (channeltypes.Packet, bool) {
	if appparams.LegacyBaseCoinUnit == appparams.BaseCoinUnit {
		return packet, false
	}

	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		return packet, false
	}

	if data.Denom != appparams.LegacyBaseCoinUnit {
		return packet, false
	}

	amt, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok || !amt.IsPositive() {
		return packet, false
	}

	// Multiply in math/big before constructing sdkmath.Int so a crafted
	// near-256-bit packet amount cannot panic sdkmath.Int.Mul.
	bigScaled := new(big.Int).Mul(amt.BigInt(), v37.ConversionFactor.BigInt())
	if bigScaled.BitLen() > sdkmath.MaxBitLen {
		return packet, false
	}
	scaledAmt := sdkmath.NewIntFromBigInt(bigScaled)

	data.Denom = appparams.BaseCoinUnit
	data.Amount = scaledAmt.String()

	bz, err := json.Marshal(data)
	if err != nil {
		return packet, false
	}

	out := packet
	out.Data = bz

	ctx.Logger().Info(
		"v37 ibc legacy refund: translated pre-v37 outbound ubadge packet to abadge",
		"source_channel", packet.GetSourceChannel(),
		"sequence", packet.GetSequence(),
		"legacy_amount", amt.String(),
		"migrated_amount", scaledAmt.String(),
	)
	return out, true
}
