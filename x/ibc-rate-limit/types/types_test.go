package types_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

func TestTimeframeLimitValidateNilMaxAmount(t *testing.T) {
	limit := types.TimeframeLimit{
		MaxAmount:         sdkmath.Int{},
		TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
		TimeframeDuration: 100,
	}

	require.NotPanics(t, func() {
		err := limit.Validate()
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_amount cannot be nil")
	})

	// Negative MaxAmount still rejected.
	neg := types.TimeframeLimit{
		MaxAmount:         sdkmath.NewInt(-1),
		TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
		TimeframeDuration: 100,
	}
	require.Error(t, neg.Validate())

	// Zero and positive MaxAmount succeed.
	zero := types.TimeframeLimit{
		MaxAmount:         sdkmath.ZeroInt(),
		TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
		TimeframeDuration: 100,
	}
	require.NoError(t, zero.Validate())
}

func TestAddressLimitValidateNilMaxAmount(t *testing.T) {
	limit := types.AddressLimit{
		MaxTransfers:      10,
		MaxAmount:         sdkmath.Int{},
		TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_HOUR,
		TimeframeDuration: 1,
	}

	require.NotPanics(t, func() {
		err := limit.Validate()
		require.Error(t, err)
		require.Contains(t, err.Error(), "max_amount cannot be nil")
	})

	// Params containing nil MaxAmount in SupplyShiftLimits or AddressLimits must not panic.
	paramsSupply := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: "channel-0",
			Denom:     "uatom",
			SupplyShiftLimits: []types.TimeframeLimit{{
				MaxAmount:         sdkmath.Int{},
				TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
				TimeframeDuration: 10,
			}},
		}},
	}
	require.NotPanics(t, func() {
		require.Error(t, paramsSupply.Validate())
	})

	paramsAddr := types.Params{
		RateLimits: []types.RateLimitConfig{{
			ChannelId: "channel-0",
			Denom:     "uatom",
			AddressLimits: []types.AddressLimit{{
				MaxTransfers:      5,
				MaxAmount:         sdkmath.Int{},
				TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_DAY,
				TimeframeDuration: 1,
			}},
		}},
	}
	require.NotPanics(t, func() {
		require.Error(t, paramsAddr.Validate())
	})
}
