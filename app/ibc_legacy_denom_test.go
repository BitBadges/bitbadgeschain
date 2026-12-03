package app_test

import (
	"encoding/json"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	porttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

type captureIBCModule struct {
	lastRecv    channeltypes.Packet
	lastAck     channeltypes.Packet
	lastTimeout channeltypes.Packet
}

func (c *captureIBCModule) OnChanOpenInit(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "", nil
}
func (c *captureIBCModule) OnChanOpenTry(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "", nil
}
func (c *captureIBCModule) OnChanOpenAck(sdk.Context, string, string, string, string) error {
	return nil
}
func (c *captureIBCModule) OnChanOpenConfirm(sdk.Context, string, string) error { return nil }
func (c *captureIBCModule) OnChanCloseInit(sdk.Context, string, string) error   { return nil }
func (c *captureIBCModule) OnChanCloseConfirm(sdk.Context, string, string) error {
	return nil
}
func (c *captureIBCModule) OnRecvPacket(_ sdk.Context, _ string, packet channeltypes.Packet, _ sdk.AccAddress) ibcexported.Acknowledgement {
	c.lastRecv = packet
	return channeltypes.NewResultAcknowledgement([]byte{1})
}
func (c *captureIBCModule) OnAcknowledgementPacket(_ sdk.Context, _ string, packet channeltypes.Packet, _ []byte, _ sdk.AccAddress) error {
	c.lastAck = packet
	return nil
}
func (c *captureIBCModule) OnTimeoutPacket(_ sdk.Context, _ string, packet channeltypes.Packet, _ sdk.AccAddress) error {
	c.lastTimeout = packet
	return nil
}
func (c *captureIBCModule) SetICS4Wrapper(porttypes.ICS4Wrapper) {}

func TestLegacyDenomIBCMiddleware_RewriteRules(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	capMod := &captureIBCModule{}
	mw := app.NewLegacyDenomIBCMiddleware(capMod, nil)

	// 1. Returning legacy voucher from Osmosis (transfer/channel-104311/ubadge) -> scaled 10^9 to abadge
	recvData := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/ubadge",
		"9280895846359322", // exact mainnet channel-0 escrow!
		"osmo1sender",
		"bb1receiver",
		`{"keep":"memo"}`,
	)
	recvPkt := channeltypes.Packet{
		Sequence:           42,
		SourcePort:         "transfer",
		SourceChannel:      "channel-104311",
		DestinationPort:    "transfer",
		DestinationChannel: "channel-0",
		Data:               recvData.GetBytes(),
	}
	ack := mw.OnRecvPacket(ctx, transfertypes.V1, recvPkt, nil)
	require.True(t, ack.Success())

	var gotRecv transfertypes.FungibleTokenPacketData
	require.NoError(t, json.Unmarshal(capMod.lastRecv.Data, &gotRecv))
	require.Equal(t, "transfer/channel-104311/abadge", gotRecv.Denom)
	require.Equal(t, "9280895846359322000000000", gotRecv.Amount)
	require.Equal(t, `{"keep":"memo"}`, gotRecv.Memo)
	require.Equal(t, "bb1receiver", gotRecv.Receiver)

	// 2. Already-migrated abadge voucher MUST NOT be scaled again
	newData := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/abadge",
		"1000000000000000000",
		"osmo1sender",
		"bb1receiver",
		"",
	)
	newPkt := recvPkt
	newPkt.Data = newData.GetBytes()
	mw.OnRecvPacket(ctx, transfertypes.V1, newPkt, nil)
	require.NoError(t, json.Unmarshal(capMod.lastRecv.Data, &gotRecv))
	require.Equal(t, "transfer/channel-104311/abadge", gotRecv.Denom)
	require.Equal(t, "1000000000000000000", gotRecv.Amount)

	// 3. Foreign denom (uosmo) MUST pass through unchanged
	foreignData := transfertypes.NewFungibleTokenPacketData("uosmo", "5000000", "osmo1sender", "bb1receiver", "")
	foreignPkt := recvPkt
	foreignPkt.Data = foreignData.GetBytes()
	mw.OnRecvPacket(ctx, transfertypes.V1, foreignPkt, nil)
	require.NoError(t, json.Unmarshal(capMod.lastRecv.Data, &gotRecv))
	require.Equal(t, "uosmo", gotRecv.Denom)
	require.Equal(t, "5000000", gotRecv.Amount)

	// 4. Multi-hop non-origin voucher (extra hop prefix) MUST NOT rewrite
	multiHopData := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/transfer/channel-99/ubadge",
		"1000",
		"osmo1sender",
		"bb1receiver",
		"",
	)
	multiHopPkt := recvPkt
	multiHopPkt.Data = multiHopData.GetBytes()
	mw.OnRecvPacket(ctx, transfertypes.V1, multiHopPkt, nil)
	require.NoError(t, json.Unmarshal(capMod.lastRecv.Data, &gotRecv))
	require.Equal(t, "transfer/channel-104311/transfer/channel-99/ubadge", gotRecv.Denom)
	require.Equal(t, "1000", gotRecv.Amount)

	// 5. Pre-v37 outbound ubadge timeout & error-ack refund -> scaled 10^9 to abadge
	outData := transfertypes.NewFungibleTokenPacketData("ubadge", "12345", "bb1sender", "osmo1receiver", "")
	outPkt := channeltypes.Packet{
		Sequence:           7,
		SourcePort:         "transfer",
		SourceChannel:      "channel-0",
		DestinationPort:    "transfer",
		DestinationChannel: "channel-104311",
		Data:               outData.GetBytes(),
	}
	require.NoError(t, mw.OnTimeoutPacket(ctx, transfertypes.V1, outPkt, nil))
	var gotOut transfertypes.FungibleTokenPacketData
	require.NoError(t, json.Unmarshal(capMod.lastTimeout.Data, &gotOut))
	require.Equal(t, "abadge", gotOut.Denom)
	require.Equal(t, "12345000000000", gotOut.Amount)

	errAck := channeltypes.NewErrorAcknowledgement(errors.New("counterparty error")).Acknowledgement()
	require.NoError(t, mw.OnAcknowledgementPacket(ctx, transfertypes.V1, outPkt, errAck, nil))
	require.NoError(t, json.Unmarshal(capMod.lastAck.Data, &gotOut))
	require.Equal(t, "abadge", gotOut.Denom)
	require.Equal(t, "12345000000000", gotOut.Amount)
}

func TestLegacyDenomIBCMiddleware_EndToEndEscrowRedemptionAndRateLimit(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Simulate post-v37 migrated channel-0 escrow holding 10 BADGE (10^19 abadge)
	destPort := transfertypes.PortID
	destChan := "channel-0"
	escrowAddr := transfertypes.GetEscrowAddress(destPort, destChan)
	escrowAmt := sdkmath.NewInt(10_000_000_000).Mul(v37.ConversionFactor) // 10 BADGE in abadge

	require.NoError(t, testApp.BankKeeper.MintCoins(ctx, "evm", sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))))
	require.NoError(t, testApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "evm", escrowAddr, sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))))
	testApp.TransferKeeper.SetTotalEscrowForDenom(ctx, sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))

	// Configure a migrated abadge rate limit on channel-0 capping inflow at 8 BADGE
	rlParams := testApp.IBCRateLimitKeeper.GetParams(ctx)
	rlParams.RateLimits = append(rlParams.RateLimits, ratelimittypes.RateLimitConfig{
		ChannelId: destChan,
		Denom:     appparams.BaseCoinUnit,
		SupplyShiftLimits: []ratelimittypes.TimeframeLimit{
			{
				MaxAmount:         sdkmath.NewInt(8_000_000_000).Mul(v37.ConversionFactor),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 100,
			},
		},
	})
	testApp.IBCRateLimitKeeper.SetParams(ctx, rlParams)

	receiver := sdk.AccAddress([]byte("legacy-redeemer-0001"))
	relayer := sdk.AccAddress([]byte("ibc-relayer-00000001"))

	// Fetch the wired transfer IBCModule from the real app router (outermost = LegacyDenomIBCMiddleware)
	transferMod, ok := testApp.IBCKeeper.PortKeeper.Route(transfertypes.ModuleName)
	require.True(t, ok, "transfer route must be registered")

	// A. Returning 3 BADGE in legacy 9-dec ubadge succeeds and credits 3e18 abadge!
	pkt1Data := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/ubadge",
		"3000000000", // 3 BADGE in ubadge
		"osmo1holder",
		receiver.String(),
		"",
	)
	pkt1 := channeltypes.Packet{
		Sequence:           1,
		SourcePort:         "transfer",
		SourceChannel:      "channel-104311",
		DestinationPort:    destPort,
		DestinationChannel: destChan,
		Data:               pkt1Data.GetBytes(),
	}
	ack1 := transferMod.OnRecvPacket(ctx, transfertypes.V1, pkt1, relayer)
	require.True(t, ack1.Success(), "returning legacy ubadge voucher should succeed: %s", string(ack1.Acknowledgement()))

	expectedRecv := sdkmath.NewInt(3_000_000_000).Mul(v37.ConversionFactor)
	require.Equal(t, expectedRecv, testApp.BankKeeper.GetBalance(ctx, receiver, appparams.BaseCoinUnit).Amount)
	require.Equal(t, escrowAmt.Sub(expectedRecv), testApp.BankKeeper.GetBalance(ctx, escrowAddr, appparams.BaseCoinUnit).Amount)
	require.Equal(t, escrowAmt.Sub(expectedRecv), testApp.TransferKeeper.GetTotalEscrowForDenom(ctx, appparams.BaseCoinUnit).Amount)

	// B. Returning another 6 BADGE exceeds the 8 BADGE abadge rate limit (3 + 6 = 9 > 8) -> rejected!
	pkt2Data := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/ubadge",
		"6000000000", // 6 BADGE in ubadge
		"osmo1holder",
		receiver.String(),
		"",
	)
	pkt2 := pkt1
	pkt2.Sequence = 2
	pkt2.Data = pkt2Data.GetBytes()
	ack2 := transferMod.OnRecvPacket(ctx, transfertypes.V1, pkt2, relayer)
	require.False(t, ack2.Success(), "rate limit must reject legacy voucher inflow exceeding migrated abadge cap")

	// C. Attempting to redeem more than remaining escrow (e.g. 20 BADGE with rate limit disabled) fails closed!
	rlParams.RateLimits = nil
	testApp.IBCRateLimitKeeper.SetParams(ctx, rlParams)
	pkt3Data := transfertypes.NewFungibleTokenPacketData(
		"transfer/channel-104311/ubadge",
		"20000000000", // 20 BADGE > 7 BADGE left in escrow
		"osmo1attacker",
		receiver.String(),
		"",
	)
	pkt3 := pkt1
	pkt3.Sequence = 3
	pkt3.Data = pkt3Data.GetBytes()
	ack3 := transferMod.OnRecvPacket(ctx, transfertypes.V1, pkt3, relayer)
	require.False(t, ack3.Success(), "over-redemption beyond channel escrow must fail closed")

	// D. Pre-v37 outbound ubadge packet timing out refunds 2e18 abadge back to sender!
	sender := sdk.AccAddress([]byte("pre-v37-sender-00001"))
	outData := transfertypes.NewFungibleTokenPacketData("ubadge", "2000000000", sender.String(), "osmo1dest", "")
	outPkt := channeltypes.Packet{
		Sequence:           9,
		SourcePort:         destPort,
		SourceChannel:      destChan,
		DestinationPort:    "transfer",
		DestinationChannel: "channel-104311",
		Data:               outData.GetBytes(),
	}
	require.NoError(t, transferMod.OnTimeoutPacket(ctx, transfertypes.V1, outPkt, relayer))
	expectedRefund := sdkmath.NewInt(2_000_000_000).Mul(v37.ConversionFactor)
	require.Equal(t, expectedRefund, testApp.BankKeeper.GetBalance(ctx, sender, appparams.BaseCoinUnit).Amount)

	// E. Crafted near-256-bit amount must NOT panic sdkmath.Int.Mul (returns clean error ack).
	hugeAmt := "10000000000000000000000000000000000000000000000000000000000000000000000000000" // 77 digits (~255 bits)
	hugeData := transfertypes.NewFungibleTokenPacketData("transfer/channel-104311/ubadge", hugeAmt, "osmo1attacker", receiver.String(), "")
	hugePkt := pkt1
	hugePkt.Sequence = 10
	hugePkt.Data = hugeData.GetBytes()
	require.NotPanics(t, func() {
		ack := transferMod.OnRecvPacket(ctx, transfertypes.V1, hugePkt, relayer)
		require.False(t, ack.Success(), "overflowing legacy voucher amount must fail closed without panicking")
	})
}
