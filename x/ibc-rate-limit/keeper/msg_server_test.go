package keeper_test

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

func (suite *KeeperTestSuite) TestMsgServerNilRequestsAndNilMaxAmount() {
	msgServer := keeper.NewMsgServerImpl(suite.keeper)
	wctx := sdk.WrapSDKContext(suite.ctx)
	authority := suite.keeper.GetAuthority()

	// Nil UpdateParams request must return a clean error without panicking.
	suite.Require().NotPanics(func() {
		_, err := msgServer.UpdateParams(wctx, nil)
		suite.Require().Error(err)
		suite.Require().ErrorIs(err, sdkerrors.ErrInvalidRequest)
	})

	// Nil UpdateRateLimit request must return a clean error without panicking.
	suite.Require().NotPanics(func() {
		_, err := msgServer.UpdateRateLimit(wctx, nil)
		suite.Require().Error(err)
		suite.Require().ErrorIs(err, sdkerrors.ErrInvalidRequest)
	})

	// UpdateParams with nil MaxAmount in TimeframeLimit must return validation error without panicking.
	suite.Require().NotPanics(func() {
		_, err := msgServer.UpdateParams(wctx, &ratelimittypes.MsgUpdateParams{
			Authority: authority,
			Params: ratelimittypes.Params{
				RateLimits: []ratelimittypes.RateLimitConfig{{
					ChannelId: "channel-0",
					Denom:     "uatom",
					SupplyShiftLimits: []ratelimittypes.TimeframeLimit{{
						MaxAmount:         sdkmath.Int{},
						TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
						TimeframeDuration: 100,
					}},
				}},
			},
		})
		suite.Require().Error(err)
		suite.Require().Contains(err.Error(), "max_amount cannot be nil")
	})

	// UpdateRateLimit with nil MaxAmount in AddressLimit must return validation error without panicking.
	suite.Require().NotPanics(func() {
		_, err := msgServer.UpdateRateLimit(wctx, &ratelimittypes.MsgUpdateRateLimit{
			Authority: authority,
			RateLimit: ratelimittypes.RateLimitConfig{
				ChannelId: "channel-1",
				Denom:     "uatom",
				AddressLimits: []ratelimittypes.AddressLimit{{
					MaxTransfers:      10,
					MaxAmount:         sdkmath.Int{},
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				}},
			},
		})
		suite.Require().Error(err)
		suite.Require().Contains(err.Error(), "max_amount cannot be nil")
	})
}
