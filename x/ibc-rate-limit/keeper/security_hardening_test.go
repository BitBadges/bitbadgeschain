package keeper_test

import (
	"math"

	sdkmath "cosmossdk.io/math"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

// TestWildcardAndPerChannelLimitsBothEnforced verifies CHAIN-H9:
// a wildcard ("") config placed BEFORE a stricter per-channel config never shadows
// the stricter per-channel limit, and a per-channel config placed BEFORE a wildcard
// never bypasses the global wildcard cap.
func (suite *KeeperTestSuite) TestWildcardAndPerChannelLimitsBothEnforced() {
	wildcardCfg := ratelimittypes.RateLimitConfig{
		ChannelId: "",
		Denom:     "uatom",
		SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
			MaxAmount:         sdkmath.NewInt(1_000),
			TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
			TimeframeDuration: 100,
		}},
	}
	strictChannelCfg := ratelimittypes.RateLimitConfig{
		ChannelId: "channel-0",
		Denom:     "uatom",
		SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
			MaxAmount:         sdkmath.NewInt(200),
			TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
			TimeframeDuration: 100,
		}},
	}

	// Order 1: wildcard first, stricter channel-0 second.
	params := ratelimittypes.DefaultParams()
	params.RateLimits = []ratelimittypes.RateLimitConfig{wildcardCfg, strictChannelCfg}
	suite.Require().NoError(suite.keeper.SetParams(suite.ctx, params))

	// Amount 250 is under wildcard (1000) but exceeds channel-0 limit (200) -> MUST be rejected!
	ack := suite.keeper.CheckRateLimit(suite.ctx, "channel-0", "uatom", sdkmath.NewInt(250), true, "cosmos1a")
	suite.Require().False(ack.Success(), "stricter per-channel limit must not be shadowed by wildcard")

	// Amount 150 is under both -> allowed.
	ack = suite.keeper.CheckRateLimit(suite.ctx, "channel-0", "uatom", sdkmath.NewInt(150), true, "cosmos1a")
	suite.Require().True(ack.Success())

	// Channel-1 only matches wildcard (1000) -> 500 allowed, 1001 rejected.
	ack = suite.keeper.CheckRateLimit(suite.ctx, "channel-1", "uatom", sdkmath.NewInt(500), true, "cosmos1a")
	suite.Require().True(ack.Success())
	ack = suite.keeper.CheckRateLimit(suite.ctx, "channel-1", "uatom", sdkmath.NewInt(1_001), true, "cosmos1a")
	suite.Require().False(ack.Success())

	// Order 2: stricter channel-0 first, wildcard second, with existing global flow of 900.
	params.RateLimits = []ratelimittypes.RateLimitConfig{strictChannelCfg, wildcardCfg}
	suite.Require().NoError(suite.keeper.SetParams(suite.ctx, params))
	suite.keeper.SetChannelFlowWindowWithTimeframe(suite.ctx, "", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 100,
		ratelimittypes.ChannelFlowWindow{WindowStart: suite.ctx.BlockHeight(), WindowDuration: 100})
	suite.keeper.SetChannelFlowWithTimeframe(suite.ctx, "", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 100,
		ratelimittypes.ChannelFlow{NetFlow: sdkmath.NewInt(900)})

	// Amount 150 is under channel-0 limit (200) but 900+150=1050 exceeds global wildcard cap (1000) -> MUST be rejected!
	ack = suite.keeper.CheckRateLimit(suite.ctx, "channel-0", "uatom", sdkmath.NewInt(150), true, "cosmos1a")
	suite.Require().False(ack.Success(), "global wildcard cap must still apply when per-channel config appears first")
}

// TestDuplicateConfigsAndTimeframesRejected verifies CHAIN-H9 validation rules.
func (suite *KeeperTestSuite) TestDuplicateConfigsAndTimeframesRejected() {
	// Duplicate (ChannelId, Denom) pair in Params
	dupParams := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{
			{ChannelId: "channel-0", Denom: "uatom"},
			{ChannelId: "channel-0", Denom: "uatom"},
		},
	}
	suite.Require().Error(dupParams.Validate())
	suite.Require().Contains(dupParams.Validate().Error(), "duplicate rate limit config")

	// Duplicate wildcard ("", "uatom") pair
	dupWildcard := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{
			{ChannelId: "", Denom: "uatom"},
			{ChannelId: "", Denom: "uatom"},
		},
	}
	suite.Require().Error(dupWildcard.Validate())

	// Wildcard + exact channel for same denom is VALID
	validBoth := ratelimittypes.Params{
		RateLimits: []ratelimittypes.RateLimitConfig{
			{ChannelId: "", Denom: "uatom"},
			{ChannelId: "channel-0", Denom: "uatom"},
		},
	}
	suite.Require().NoError(validBoth.Validate())

	// Duplicate (TimeframeType, TimeframeDuration) in SupplyShiftLimits
	dupSupply := ratelimittypes.RateLimitConfig{
		ChannelId: "channel-0",
		Denom:     "uatom",
		SupplyShiftLimits: []ratelimittypes.TimeframeLimit{
			{MaxAmount: sdkmath.NewInt(100), TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, TimeframeDuration: 10},
			{MaxAmount: sdkmath.NewInt(200), TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, TimeframeDuration: 10},
		},
	}
	suite.Require().Error(dupSupply.Validate())
	suite.Require().Contains(dupSupply.Validate().Error(), "duplicate supply_shift_limits")

	// Duplicate (TimeframeType, TimeframeDuration) in UniqueSenderLimits
	dupSenders := ratelimittypes.RateLimitConfig{
		ChannelId: "channel-0",
		Denom:     "uatom",
		UniqueSenderLimits: []ratelimittypes.UniqueSenderLimit{
			{MaxUniqueSenders: 5, TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR, TimeframeDuration: 1},
			{MaxUniqueSenders: 10, TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR, TimeframeDuration: 1},
		},
	}
	suite.Require().Error(dupSenders.Validate())
	suite.Require().Contains(dupSenders.Validate().Error(), "duplicate unique_sender_limits")

	// Duplicate (TimeframeType, TimeframeDuration) in AddressLimits
	dupAddr := ratelimittypes.RateLimitConfig{
		ChannelId: "channel-0",
		Denom:     "uatom",
		AddressLimits: []ratelimittypes.AddressLimit{
			{MaxTransfers: 5, MaxAmount: sdkmath.NewInt(100), TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY, TimeframeDuration: 1},
			{MaxTransfers: 10, MaxAmount: sdkmath.NewInt(200), TimeframeType: ratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY, TimeframeDuration: 1},
		},
	}
	suite.Require().Error(dupAddr.Validate())
	suite.Require().Contains(dupAddr.Validate().Error(), "duplicate address_limits")
}

// TestOverflowSafeWindowExpiry verifies CHAIN-M13:
// a window with a huge WindowDuration (such as math.MaxInt64) where
// WindowStart + WindowDuration would overflow int64 MUST NOT spuriously expire.
func (suite *KeeperTestSuite) TestOverflowSafeWindowExpiry() {
	suite.ctx = suite.ctx.WithBlockHeight(100)
	suite.keeper.SetChannelFlowWindowWithTimeframe(suite.ctx, "channel-0", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, math.MaxInt64,
		ratelimittypes.ChannelFlowWindow{WindowStart: 100, WindowDuration: math.MaxInt64})
	suite.keeper.SetChannelFlowWithTimeframe(suite.ctx, "channel-0", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, math.MaxInt64,
		ratelimittypes.ChannelFlow{NetFlow: sdkmath.NewInt(500)})

	// Advance 5 blocks: 100 + MaxInt64 overflows int64 to negative, but elapsed=5 < MaxInt64 so window must NOT reset!
	suite.ctx = suite.ctx.WithBlockHeight(105)
	suite.keeper.ResetChannelFlowWindowWithTimeframe(suite.ctx, "channel-0", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, math.MaxInt64)

	flow, found := suite.keeper.GetChannelFlowWithTimeframe(suite.ctx, "channel-0", "uatom",
		ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, math.MaxInt64)
	suite.Require().True(found)
	suite.Require().Equal(sdkmath.NewInt(500), flow.NetFlow,
		"overflow-safe window expiry must not reset flow when elapsed < duration")
}

// TestRejectedPacketDoesNotResetExpiredWindow verifies CHAIN-M13:
// CheckRateLimit is read-only and must NOT mutate KVStore (e.g. resetting an
// expired window) when evaluating or rejecting a packet.
func (suite *KeeperTestSuite) TestRejectedPacketDoesNotResetExpiredWindow() {
	channelID := "channel-0"
	denom := "uatom"
	sender := "cosmos1sender"

	params := ratelimittypes.DefaultParams()
	params.RateLimits = []ratelimittypes.RateLimitConfig{{
		ChannelId: channelID,
		Denom:     denom,
		SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
			MaxAmount:         sdkmath.NewInt(1_000),
			TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
			TimeframeDuration: 10,
		}},
		UniqueSenderLimits: []ratelimittypes.UniqueSenderLimit{{
			MaxUniqueSenders:  2,
			TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
			TimeframeDuration: 10,
		}},
		AddressLimits: []ratelimittypes.AddressLimit{{
			MaxTransfers:      2,
			MaxAmount:         sdkmath.NewInt(1_000),
			TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
			TimeframeDuration: 10,
		}},
	}}
	suite.Require().NoError(suite.keeper.SetParams(suite.ctx, params))

	// Seed active windows at height 10.
	suite.ctx = suite.ctx.WithBlockHeight(10)
	oldWindow := ratelimittypes.ChannelFlowWindow{WindowStart: 10, WindowDuration: 10}
	suite.keeper.SetChannelFlowWindowWithTimeframe(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, oldWindow)
	suite.keeper.SetChannelFlowWithTimeframe(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, ratelimittypes.ChannelFlow{NetFlow: sdkmath.NewInt(900)})
	suite.keeper.SetUniqueSendersWindow(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, oldWindow)
	suite.keeper.SetUniqueSenders(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, ratelimittypes.UniqueSenders{Senders: []string{"cosmos1a", "cosmos1b"}})
	suite.keeper.SetAddressTransferWindow(suite.ctx, sender, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, oldWindow)
	suite.keeper.SetAddressTransferData(suite.ctx, sender, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10, ratelimittypes.AddressTransferData{TransferCount: 2, TotalAmount: sdkmath.NewInt(800)})

	// Advance past expiry to height 50 and submit a packet that exceeds MaxAmount (2000 > 1000).
	suite.ctx = suite.ctx.WithBlockHeight(50)
	ack := suite.keeper.CheckRateLimit(suite.ctx, channelID, denom, sdkmath.NewInt(2_000), true, sender)
	suite.Require().False(ack.Success(), "oversized packet must be rejected")

	// Stored windows and counters MUST remain completely unmodified in KVStore.
	wFlow, _ := suite.keeper.GetChannelFlowWindowWithTimeframe(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10)
	suite.Require().Equal(int64(10), wFlow.WindowStart, "rejected packet must not reset expired flow window")
	flow, _ := suite.keeper.GetChannelFlowWithTimeframe(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10)
	suite.Require().Equal(sdkmath.NewInt(900), flow.NetFlow, "rejected packet must not clear stored net flow")

	wSenders, _ := suite.keeper.GetUniqueSendersWindow(suite.ctx, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10)
	suite.Require().Equal(int64(10), wSenders.WindowStart, "rejected packet must not reset expired unique senders window")

	wAddr, _ := suite.keeper.GetAddressTransferWindow(suite.ctx, sender, channelID, denom, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 10)
	suite.Require().Equal(int64(10), wAddr.WindowStart, "rejected packet must not reset expired address window")
}
