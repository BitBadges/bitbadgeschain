package types

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

type poolSettlementInProgressKey struct{}

// WithPoolSettlementInProgress marks ctx as executing inside an active GAMM
// pool settlement phase (pool creation, swap, join, or exit). Nested read-only
// GAMM precompile queries check IsPoolSettlementInProgress so they do not
// observe partially updated pool reserves, liquidity totals, or LP shares.
func WithPoolSettlementInProgress(ctx sdk.Context) sdk.Context {
	if ctx.Context() == nil {
		ctx = ctx.WithContext(context.Background())
	}
	return ctx.WithValue(poolSettlementInProgressKey{}, true)
}

// IsPoolSettlementInProgress reports whether ctx is currently executing inside
// an active GAMM pool settlement phase.
func IsPoolSettlementInProgress(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if sdkCtx, ok := ctx.(sdk.Context); ok && sdkCtx.Context() == nil {
		return false
	}
	inProgress, ok := ctx.Value(poolSettlementInProgressKey{}).(bool)
	return ok && inProgress
}
