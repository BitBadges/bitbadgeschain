package v37

import (
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

const UpgradeName = "v37"

// Keepers is the set of keepers the v37 upgrade handler needs.
type Keepers struct {
	Account      authkeeper.AccountKeeper
	Tokenization *tokenizationkeeper.Keeper
}

// CustomUpgradeHandlerLogic runs the chain-specific v37 upgrade logic.
// Separated from CreateUpgradeHandler so it can be exercised directly in tests.
// VerifiedStandards maintenance runs once post-migration via
// upgrades.WrapUpgradeHandlerWithStandardMaintenance (registered in app/upgrades.go).
func CustomUpgradeHandlerLogic(ctx context.Context, k Keepers) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if err := EnsureMLDSA65AuthParams(sdkCtx, k.Account); err != nil {
		return fmt.Errorf("v37: ensure ML-DSA-65 auth params: %w", err)
	}
	return nil
}

// BackfillVerifiedStandards delegates to TokenizationKeeper.BackfillVerifiedStandards.
// Retained for direct caller compatibility; every upgrade registered via
// app.registerUpgradeHandler in app/upgrades.go automatically runs this maintenance
// pass post-migration via upgrades.WrapUpgradeHandlerWithStandardMaintenance.
func BackfillVerifiedStandards(ctx sdk.Context, k *tokenizationkeeper.Keeper) (int, error) {
	if k == nil {
		return 0, nil
	}
	return k.BackfillVerifiedStandards(ctx)
}

// EnsureMLDSA65AuthParams ensures x/auth Params.SigVerifyCostMlDsa65 meets the
// calibrated BitBadges minimum gas floor (appparams.MinSigVerifyCostMlDsa65) on
// chains upgrading from pre-ML-DSA-65 state or carrying the lower SDK default.
// Idempotent: leaves any governance-configured value at or above the floor untouched.
func EnsureMLDSA65AuthParams(ctx sdk.Context, ak authkeeper.AccountKeeper) error {
	params, err := ak.Params.Get(ctx)
	if err != nil {
		return fmt.Errorf("read x/auth params: %w", err)
	}
	if params.SigVerifyCostMlDsa65 >= appparams.MinSigVerifyCostMlDsa65 {
		return nil
	}
	params.SigVerifyCostMlDsa65 = appparams.MinSigVerifyCostMlDsa65
	if err := params.Validate(); err != nil {
		return fmt.Errorf("validate x/auth params: %w", err)
	}
	return ak.Params.Set(ctx, params)
}

func CreateUpgradeHandler(
	mm *module.Manager,
	configurator module.Configurator,
	k Keepers,
) func(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
	return func(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		vm, err := mm.RunMigrations(ctx, configurator, fromVM)
		if err != nil {
			return nil, err
		}
		if err := CustomUpgradeHandlerLogic(ctx, k); err != nil {
			return nil, err
		}
		return vm, nil
	}
}
