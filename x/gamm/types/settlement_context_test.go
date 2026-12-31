package types

import (
	"context"
	"testing"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestPoolSettlementContextMarker(t *testing.T) {
	require.False(t, IsPoolSettlementInProgress(nil))
	require.False(t, IsPoolSettlementInProgress(context.Background()))
	require.False(t, IsPoolSettlementInProgress(sdk.Context{}))
	require.True(t, IsPoolSettlementInProgress(WithPoolSettlementInProgress(sdk.Context{})))

	baseCtx := sdk.NewContext(nil, cmtproto.Header{}, false, nil)
	require.False(t, IsPoolSettlementInProgress(baseCtx))

	markedCtx := WithPoolSettlementInProgress(baseCtx)
	require.True(t, IsPoolSettlementInProgress(markedCtx))
	require.False(t, IsPoolSettlementInProgress(baseCtx), "parent context must remain unmarked")

	// Verify marker propagates through wrapped context values.
	type otherKey struct{}
	derivedCtx := markedCtx.WithValue(otherKey{}, "value")
	require.True(t, IsPoolSettlementInProgress(derivedCtx))
}
