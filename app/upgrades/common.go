package upgrades

import (
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

// WrapUpgradeHandlerWithStandardMaintenance wraps any chain upgrade handler so that
// after the upgrade's custom logic and module migrations complete, VerifiedStandards
// is automatically recomputed across every existing TokenCollection in store.
//
// Standard upgrade boilerplate (v37, v38, ...):
//   Register every new upgrade handler via `app.registerUpgradeHandler(...)` in
//   `app/upgrades.go` (which applies this wrapper automatically). Even micro-changes
//   to on-chain standard verification predicates in `x/tokenization/types/verify_standards.go`
//   will then re-verify all historical collections cleanly with zero forgotten boilerplate.
//
//   Post-upgrade indexer / MongoDB step (in BitBadges/bitbadges-monorepo):
//     scripts/chain-upgrade/post-upgrade-reseed.sh   (runs `bb-cron backfill-verified-standards`)
func WrapUpgradeHandlerWithStandardMaintenance(
	handler upgradetypes.UpgradeHandler,
	tk *tokenizationkeeper.Keeper,
) upgradetypes.UpgradeHandler {
	return func(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		var (
			vm  module.VersionMap
			err error
		)
		if handler != nil {
			vm, err = handler(ctx, plan, fromVM)
			if err != nil {
				return nil, err
			}
		} else {
			vm = fromVM
		}

		if tk != nil {
			sdkCtx := sdk.UnwrapSDKContext(ctx)
			count, err := tk.MigrateVerifiedStandards(sdkCtx)
			if err != nil {
				return nil, fmt.Errorf("post-upgrade standard maintenance (%s): %w", plan.Name, err)
			}
			sdkCtx.Logger().Info(
				"recomputed verifiedStandards across all token collections during upgrade",
				"upgrade", plan.Name,
				"collections", count,
			)
		}

		return vm, nil
	}
}
