package v37

import (
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"

	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

const UpgradeName = "v37"

// Keepers is the set of keepers the v37 upgrade handler needs.
type Keepers struct {
	Account      authkeeper.AccountKeeper
	Tokenization *tokenizationkeeper.Keeper
}

// CustomUpgradeHandlerLogic runs the chain-specific v37 upgrade logic.
// Separated from CreateUpgradeHandler so it can be exercised directly in tests.
func CustomUpgradeHandlerLogic(ctx context.Context, k Keepers) error {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if err := EnsureMLDSA65AuthParams(sdkCtx, k.Account); err != nil {
		return fmt.Errorf("v37: ensure ML-DSA-65 auth params: %w", err)
	}
	if k.Tokenization != nil {
		if _, err := BackfillVerifiedStandards(sdkCtx, k.Tokenization); err != nil {
			return fmt.Errorf("v37: backfill verified standards: %w", err)
		}
	}
	return nil
}

// BackfillVerifiedStandards recomputes and persists the chain-computed read-only
// VerifiedStandards field for every existing TokenCollection in store.
// Idempotent: safe to run multiple times and always derives VerifiedStandards
// strictly from on-chain structural state.
func BackfillVerifiedStandards(ctx sdk.Context, k *tokenizationkeeper.Keeper) (int, error) {
	if k == nil {
		return 0, nil
	}
	collections := k.GetCollectionsFromStore(ctx)
	count := 0
	for _, collection := range collections {
		if collection == nil {
			continue
		}
		collection.VerifiedStandards = tokenizationtypes.VerifyAllStandards(collection)
		if err := k.SetCollectionInStore(ctx, collection, true); err != nil {
			return count, fmt.Errorf("collection %s: %w", collection.CollectionId.String(), err)
		}
		count++
	}
	return count, nil
}

// EnsureMLDSA65AuthParams backfills x/auth Params.SigVerifyCostMlDsa65 on chains
// upgrading from pre-ML-DSA-65 state where the field was stored as 0.
// Idempotent: leaves any non-zero governance-configured value untouched.
func EnsureMLDSA65AuthParams(ctx sdk.Context, ak authkeeper.AccountKeeper) error {
	params := ak.GetParams(ctx)
	if params.SigVerifyCostMlDsa65 != 0 {
		return nil
	}
	params.SigVerifyCostMlDsa65 = authtypes.DefaultSigVerifyCostMlDsa65
	return ak.Params.Set(ctx, params)
}

func CreateUpgradeHandler(
	mm *module.Manager,
	configurator module.Configurator,
	k Keepers,
) func(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
	return func(ctx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		if err := CustomUpgradeHandlerLogic(ctx, k); err != nil {
			return nil, err
		}
		return mm.RunMigrations(ctx, configurator, fromVM)
	}
}
