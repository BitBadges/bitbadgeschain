package hooks

import (
	"encoding/json"
	"testing"

	sdkmath "cosmossdk.io/math"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	"github.com/stretchr/testify/require"

	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

// TestWildcardAndPerChannelHooksTrackAndRefundBoth verifies CHAIN-H9 across
// SendPacketOverride, updateTrackingAfterTransfer, and refundSendTracking when
// both a global wildcard ("") config and a stricter per-channel config match.
func TestWildcardAndPerChannelHooksTrackAndRefundBoth(t *testing.T) {
	h, k, ctx := newTestHooks(t)

	params := ratelimittypes.DefaultParams()
	params.RateLimits = []ratelimittypes.RateLimitConfig{
		{
			// Wildcard placed FIRST — must NOT shadow channel-0!
			ChannelId: "",
			Denom:     testDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
				MaxAmount:         sdkmath.NewInt(500),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 1000,
			}},
		},
		{
			ChannelId: "channel-0",
			Denom:     testDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
				MaxAmount:         sdkmath.NewInt(300),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 1000,
			}},
		},
		{
			ChannelId: "channel-1",
			Denom:     testDenom,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
				MaxAmount:         sdkmath.NewInt(400),
				TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 1000,
			}},
		},
	}
	require.NoError(t, k.SetParams(ctx, params))

	sendOnChannel := func(ch string, amt string, seq uint64) (channeltypes.Packet, error) {
		data := transfertypes.FungibleTokenPacketData{
			Denom:    testDenom,
			Amount:   amt,
			Sender:   testSender,
			Receiver: "cosmos1receiver00000000000000000000000000",
		}
		bz, err := json.Marshal(data)
		require.NoError(t, err)
		pkt := channeltypes.Packet{
			Sequence:           seq,
			SourcePort:         testSourcePort,
			SourceChannel:      ch,
			DestinationPort:    "transfer",
			DestinationChannel: "channel-99",
			Data:               bz,
			TimeoutHeight:      clienttypes.Height{RevisionNumber: 0, RevisionHeight: 1000},
		}
		ics4 := ibchooks.NewICS4Middleware(stubChannel{seq: seq}, nil)
		_, err = h.SendPacketOverride(ics4, ctx, pkt.SourcePort, pkt.SourceChannel, pkt.TimeoutHeight, pkt.TimeoutTimestamp, pkt.Data)
		return pkt, err
	}

	// 1. 350 on channel-0 exceeds channel-0's 300 cap (even though wildcard is 500) -> rejected.
	_, err := sendOnChannel("channel-0", "350", 1)
	require.Error(t, err, "stricter per-channel limit must reject 350 on channel-0")

	// 2. 300 on channel-0 succeeds -> updates BOTH channel-0 (-300) AND wildcard "" (-300).
	pkt0, err := sendOnChannel("channel-0", "300", 1)
	require.NoError(t, err)

	flowCh0, _ := k.GetChannelFlowWithTimeframe(ctx, "channel-0", testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	flowGlobal, _ := k.GetChannelFlowWithTimeframe(ctx, "", testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	require.Equal(t, sdkmath.NewInt(-300), flowCh0.NetFlow)
	require.Equal(t, sdkmath.NewInt(-300), flowGlobal.NetFlow)

	// 3. 250 on channel-1 is under channel-1's 400 cap, but 300+250=550 exceeds global wildcard cap (500) -> rejected.
	_, err = sendOnChannel("channel-1", "250", 2)
	require.Error(t, err, "global wildcard cap must reject 250 on channel-1 after 300 on channel-0")

	// 4. Refund pkt0 (e.g. error ack / timeout) must reverse BOTH channel-0 AND wildcard "" flows!
	h.refundSendTracking(ctx, pkt0)
	flowCh0, _ = k.GetChannelFlowWithTimeframe(ctx, "channel-0", testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	flowGlobal, _ = k.GetChannelFlowWithTimeframe(ctx, "", testDenom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
	require.True(t, flowCh0.NetFlow.IsZero(), "channel-0 flow must be refunded to 0, got %s", flowCh0.NetFlow)
	require.True(t, flowGlobal.NetFlow.IsZero(), "wildcard flow must be refunded to 0, got %s", flowGlobal.NetFlow)
}
