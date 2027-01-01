package approval_criteria

import (
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestAltTimeChecksChecker_NilTimezoneOffsetMinutesDoesNotPanic(t *testing.T) {
	checker := NewAltTimeChecksChecker(&types.AltTimeChecks{
		OfflineHours: []*types.UintRange{
			{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(12)},
		},
		// TimezoneOffsetMinutes intentionally left uninitialized (nil big.Int).
	})

	// Hour 10 UTC falls inside offline hours -> should return an error without panicking.
	ctxOffline := sdk.Context{}.WithBlockTime(time.Date(2025, 1, 1, 10, 30, 0, 0, time.UTC))
	require.NotPanics(t, func() {
		_, err := checker.Check(ctxOffline, &types.CollectionApproval{}, &types.TokenCollection{}, "", "", "", "collection", "", nil, nil, "", false)
		require.Error(t, err)
	})

	// Hour 14 UTC is outside offline hours -> should succeed without panicking.
	ctxOnline := sdk.Context{}.WithBlockTime(time.Date(2025, 1, 1, 14, 0, 0, 0, time.UTC))
	require.NotPanics(t, func() {
		_, err := checker.Check(ctxOnline, &types.CollectionApproval{}, &types.TokenCollection{}, "", "", "", "collection", "", nil, nil, "", false)
		require.NoError(t, err)
	})
}
