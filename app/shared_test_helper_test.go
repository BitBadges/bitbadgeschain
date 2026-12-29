package app

import (
	"sync"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

var (
	sharedUnitTestAppOnce sync.Once
	sharedUnitTestApp     *App
	sharedUnitTestBaseCtx sdk.Context
)

// setupSharedTestAppCtx initializes a single BitBadges test app once per `app`
// test binary and returns an isolated CacheContext with fresh gas meters and
// event manager for tests that do not execute ABCI block commits or mutate
// global app/keeper registrations.
func setupSharedTestAppCtx() (*App, sdk.Context) {
	sharedUnitTestAppOnce.Do(func() {
		a := Setup(false)
		sharedUnitTestApp = a
		sharedUnitTestBaseCtx = a.NewContext(false)
	})

	sharedUnitTestApp.PoolManagerKeeper.ResetCaches()
	ctx, _ := sharedUnitTestBaseCtx.CacheContext()
	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithEventManager(sdk.NewEventManager())
	return sharedUnitTestApp, ctx
}
