package app_test

import (
	"encoding/json"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	packetforward "github.com/lfdt-ibc/ibc-go/v11/modules/apps/packet-forward-middleware"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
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

type capturedSentPacket struct {
	seq           uint64
	sourcePort    string
	sourceChannel string
	data          []byte
}

type capturedWrittenAck struct {
	packet ibcexported.PacketI
	ack    ibcexported.Acknowledgement
}

type captureICS4Wrapper struct {
	nextSeq uint64
	sent    []capturedSentPacket
	acks    []capturedWrittenAck
}

func (c *captureICS4Wrapper) SendPacket(
	_ sdk.Context,
	sourcePort, sourceChannel string,
	_ clienttypes.Height,
	_ uint64,
	data []byte,
) (uint64, error) {
	c.nextSeq++
	c.sent = append(c.sent, capturedSentPacket{
		seq:           c.nextSeq,
		sourcePort:    sourcePort,
		sourceChannel: sourceChannel,
		data:          append([]byte(nil), data...),
	})
	return c.nextSeq, nil
}

func (c *captureICS4Wrapper) WriteAcknowledgement(
	_ sdk.Context,
	packet ibcexported.PacketI,
	ack ibcexported.Acknowledgement,
) error {
	c.acks = append(c.acks, capturedWrittenAck{packet: packet, ack: ack})
	return nil
}

func (c *captureICS4Wrapper) GetAppVersion(_ sdk.Context, _, _ string) (string, bool) {
	return transfertypes.V1, true
}

// TestLegacyDenomIBCMiddleware_PFMRoundTripLegacyUbadgeToAbadge verifies that a
// counterparty user (e.g. on Osmosis) can migrate legacy 9-decimal `ubadge`
// vouchers into 18-decimal `abadge` vouchers in a single IBC transaction using
// Packet Forward Middleware (PFM):
//   - OnRecvPacket rewrites `transfer/channel-104311/ubadge` * 10^9 ->
//     `transfer/channel-104311/abadge`, preserving the PFM forward memo.
//   - PFM unescrows `abadge` to the deterministic intermediate account and
//     immediately forwards bare `abadge` back out on `channel-0` (re-escrowing
//     the exact amount, leaving channel escrow & intermediate balance invariant).
//   - Both success ack and error ack of the forwarded packet write the matching
//     async acknowledgement for the original inbound packet without leaking or
//     stranding funds on BitBadges.
func TestLegacyDenomIBCMiddleware_PFMRoundTripLegacyUbadgeToAbadge(t *testing.T) {
	runCase := func(t *testing.T, forwardAck ibcexported.Acknowledgement, expectAsyncAckSuccess bool) {
		t.Helper()
		testApp := app.Setup(false)
		ctx := testApp.NewContext(false)

		destPort := transfertypes.PortID
		destChan := "channel-0"
		counterpartyChan := "channel-104311"

		// Register open channel on BitBadges so transfer.Transfer & PFM forward succeed.
		testApp.IBCKeeper.ChannelKeeper.SetChannel(ctx, destPort, destChan, channeltypes.Channel{
			State:    channeltypes.OPEN,
			Ordering: channeltypes.UNORDERED,
			Counterparty: channeltypes.Counterparty{
				PortId:    transfertypes.PortID,
				ChannelId: counterpartyChan,
			},
			Version: transfertypes.V1,
		})

		// Seed post-v37 migrated channel-0 escrow with 10 BADGE (10e18 abadge).
		escrowAddr := transfertypes.GetEscrowAddress(destPort, destChan)
		escrowAmt := sdkmath.NewInt(10_000_000_000).Mul(v37.ConversionFactor)
		require.NoError(t, testApp.BankKeeper.MintCoins(ctx, "evm", sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))))
		require.NoError(t, testApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "evm", escrowAddr, sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))))
		testApp.TransferKeeper.SetTotalEscrowForDenom(ctx, sdk.NewCoin(appparams.BaseCoinUnit, escrowAmt))

		// Intercept outbound forwarded packets & async acks at PFM's ICS4Wrapper boundary.
		capICS4 := &captureICS4Wrapper{}
		testApp.PacketForwardKeeper.SetICS4Wrapper(capICS4)

		transferMod, ok := testApp.IBCKeeper.PortKeeper.Route(transfertypes.ModuleName)
		require.True(t, ok, "transfer route must be registered")

		relayer := sdk.AccAddress([]byte("ibc-relayer-pfm-0001"))
		pfmMemo := `{"forward":{"receiver":"osmo1migratedholder","port":"transfer","channel":"channel-0"}}`
		inData := transfertypes.NewFungibleTokenPacketData(
			"transfer/"+counterpartyChan+"/ubadge",
			"3000000000", // 3 BADGE in legacy 9-dec ubadge
			"osmo1legacyholder",
			"bb1ignoredbyPFM",
			pfmMemo,
		)
		inPkt := channeltypes.Packet{
			Sequence:           42,
			SourcePort:         transfertypes.PortID,
			SourceChannel:      counterpartyChan,
			DestinationPort:    destPort,
			DestinationChannel: destChan,
			Data:               inData.GetBytes(),
		}

		// Step 1: OnRecvPacket returns nil (async ack held by PFM until forwarded packet settles).
		ack := transferMod.OnRecvPacket(ctx, transfertypes.V1, inPkt, relayer)
		require.Nil(t, ack, "PFM must hold async acknowledgement for forwarded packet")

		// Verify PFM emitted exactly one forwarded packet carrying bare 18-dec abadge * 10^9.
		require.Len(t, capICS4.sent, 1, "PFM must forward exactly one outbound packet")
		fwdSent := capICS4.sent[0]
		require.Equal(t, destPort, fwdSent.sourcePort)
		require.Equal(t, destChan, fwdSent.sourceChannel)

		var fwdData transfertypes.FungibleTokenPacketData
		require.NoError(t, json.Unmarshal(fwdSent.data, &fwdData))
		expectedAbadge := sdkmath.NewInt(3_000_000_000).Mul(v37.ConversionFactor)
		require.Equal(t, appparams.BaseCoinUnit, fwdData.Denom, "forwarded packet must carry bare native abadge")
		require.Equal(t, expectedAbadge.String(), fwdData.Amount, "forwarded amount must be scaled 10^9 to abadge")
		require.Equal(t, "osmo1migratedholder", fwdData.Receiver)

		// Verify channel escrow is unchanged (-3e18 unescrowed + 3e18 re-escrowed) and
		// intermediate PFM receiver holds 0 abadge.
		require.Equal(t, escrowAmt, testApp.BankKeeper.GetBalance(ctx, escrowAddr, appparams.BaseCoinUnit).Amount)
		require.Equal(t, escrowAmt, testApp.TransferKeeper.GetTotalEscrowForDenom(ctx, appparams.BaseCoinUnit).Amount)
		intermediateAddrStr, err := packetforward.GetReceiver(testApp.AccountKeeper.AddressCodec(), destChan, "osmo1legacyholder")
		require.NoError(t, err)
		intermediateAddr, err := sdk.AccAddressFromBech32(intermediateAddrStr)
		require.NoError(t, err)
		require.True(t, testApp.BankKeeper.GetBalance(ctx, intermediateAddr, appparams.BaseCoinUnit).Amount.IsZero(),
			"PFM intermediate receiver must hold zero abadge after forwarding")

		// Step 2: Deliver acknowledgement for the forwarded packet back through transferMod.
		fwdPkt := channeltypes.Packet{
			Sequence:           fwdSent.seq,
			SourcePort:         destPort,
			SourceChannel:      destChan,
			DestinationPort:    transfertypes.PortID,
			DestinationChannel: counterpartyChan,
			Data:               fwdSent.data,
		}
		require.NoError(t, transferMod.OnAcknowledgementPacket(ctx, transfertypes.V1, fwdPkt, forwardAck.Acknowledgement(), relayer))

		// Verify PFM wrote the matching async ack for original inbound sequence 42,
		// and escrow + intermediate balances remain completely invariant in BOTH success and error cases.
		require.Len(t, capICS4.acks, 1, "PFM must write async acknowledgement for original inbound packet")
		require.Equal(t, inPkt.Sequence, capICS4.acks[0].packet.GetSequence())
		require.Equal(t, expectAsyncAckSuccess, capICS4.acks[0].ack.Success())
		require.Equal(t, escrowAmt, testApp.BankKeeper.GetBalance(ctx, escrowAddr, appparams.BaseCoinUnit).Amount)
		require.Equal(t, escrowAmt, testApp.TransferKeeper.GetTotalEscrowForDenom(ctx, appparams.BaseCoinUnit).Amount)
		require.True(t, testApp.BankKeeper.GetBalance(ctx, intermediateAddr, appparams.BaseCoinUnit).Amount.IsZero())
	}

	t.Run("success_ack", func(t *testing.T) {
		runCase(t, channeltypes.NewResultAcknowledgement([]byte{1}), true)
	})
	t.Run("error_ack_preserves_escrow_and_returns_err_ack_to_source", func(t *testing.T) {
		runCase(t, channeltypes.NewErrorAcknowledgement(errors.New("counterparty rejected")), false)
	})
}
