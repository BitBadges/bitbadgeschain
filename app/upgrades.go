package app

import (
	"github.com/bitbadges/bitbadgeschain/app/upgrades"
	v34 "github.com/bitbadges/bitbadgeschain/app/upgrades/v34"
	v35 "github.com/bitbadges/bitbadgeschain/app/upgrades/v35"
	v36 "github.com/bitbadges/bitbadgeschain/app/upgrades/v36"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

// registerUpgradeHandler registers an upgrade handler wrapped with automatic
// post-upgrade VerifiedStandards maintenance (app/upgrades/common.go).
//
// EVERY new chain upgrade (v37, v38, ...) MUST be registered through this helper
// so that micro-changes to standard verification rules automatically re-verify all
// existing TokenCollections in store without per-upgrade boilerplate.
func (app *App) registerUpgradeHandler(name string, handler upgradetypes.UpgradeHandler) {
	app.UpgradeKeeper.SetUpgradeHandler(
		name,
		upgrades.WrapUpgradeHandlerWithStandardMaintenance(handler, app.TokenizationKeeper),
	)
}

// V37Keepers builds the keeper set the v37 9 -> 18 decimal migration needs.
func (app *App) V37Keepers() v37.Keepers {
	return v37.Keepers{
		Account:      app.AccountKeeper,
		Authz:        app.AuthzKeeper,
		Bank:         app.BankKeeper.(bankkeeper.BaseKeeper),
		Distribution: app.DistrKeeper,
		ERC20:        app.ERC20Keeper,
		EVM:          app.EVMKeeper,
		FeeGrant:     app.FeeGrantKeeper,
		FeeMarket:    app.FeeMarketKeeper,
		Gamm:         app.GammKeeper,
		Gov:          app.GovKeeper,
		Mint:         app.MintKeeper,
		PoolManager:  app.PoolManagerKeeper,
		RateLimit:    app.IBCRateLimitKeeper,
		Staking:      app.StakingKeeper,
		Tokenization: *app.TokenizationKeeper,
		Transfer:     app.TransferKeeper,

		PreciseBankStore: app.LegacyPreciseBankKey,
	}
}

// RegisterUpgradeHandlers registers all upgrade handlers
func (app *App) RegisterUpgradeHandlers() {
	app.UpgradeKeeper.SetUpgradeHandler(
		v34.UpgradeName,
		v34.CreateUpgradeHandler(
			app.ModuleManager,
			app.Configurator(),
			app.AccountKeeper,
		),
	)
	app.UpgradeKeeper.SetUpgradeHandler(
		v35.UpgradeName,
		v35.CreateUpgradeHandler(
			app.ModuleManager,
			app.Configurator(),
			v35.Keepers{
				Account:         app.AccountKeeper,
				ConsensusParams: app.ConsensusParamsKeeper,
				FeeMarket:       app.FeeMarketKeeper,
				IBCRateLimit:    app.IBCRateLimitKeeper,
				Tokenization:    app.TokenizationKeeper,
				ManagerSplitter: app.ManagerSplitterKeeper,
			},
		),
	)
	app.UpgradeKeeper.SetUpgradeHandler(
		v36.UpgradeName,
		v36.CreateUpgradeHandler(
			app.ModuleManager,
			app.Configurator(),
			v36.Keepers{
				Account:         app.AccountKeeper,
				LegacyAmino:     app.legacyAmino,
				LegacyParamsKey: app.GetKey(v36.LegacyParamsStoreKey),
				PoolManager:     &app.PoolManagerKeeper,
			},
		),
	)
	// All upgrades v37+ are registered via registerUpgradeHandler so that
	// VerifiedStandards is automatically recomputed across all collections on every upgrade.
	app.registerUpgradeHandler(
		v37.UpgradeName,
		v37.CreateUpgradeHandler(
			app.ModuleManager,
			app.Configurator(),
			app.V37Keepers(),
		),
	)

	// When a planned upgrade height is reached, the old binary will panic
	// writing on disk the height and name of the upgrade that triggered it
	// This will read that value, and execute the preparations for the upgrade.
	upgradeInfo, err := app.UpgradeKeeper.ReadUpgradeInfoFromDisk()
	if err != nil {
		panic(err)
	}

	if app.UpgradeKeeper.IsSkipHeight(upgradeInfo.Height) {
		return
	}

	var storeUpgrades *storetypes.StoreUpgrades

	switch upgradeInfo.Name {
	case v37.UpgradeName:
		storeUpgrades = &storetypes.StoreUpgrades{
			Renamed: []storetypes.StoreRename{},
			// x/precisebank is retired by v37, but its KV store is deliberately
			// kept mounted here (not deleted by the store loader) so the v37
			// upgrade handler can read and pay out every fractional balance.
			Deleted: []string{},
			Added:   []string{},
		}
	case v34.UpgradeName:
		storeUpgrades = &storetypes.StoreUpgrades{
			Renamed: []storetypes.StoreRename{},
			// v34 drops two module stores:
			//   crisis - x/crisis left the SDK in v0.54
			//   group  - x/group moved out of the SDK in v0.54 (enterprise)
			//
			// precisebank is deliberately NOT deleted. cosmos/evm v0.7 moved the
			// module to contrib rather than deleting it, and this chain still
			// needs it (see app.go) because BADGE is 9-decimal. Its v33 store
			// carries the fractional balances and must survive the upgrade.
			//
			// Both are registered modules in v33 (see the v33 genesis, which
			// carries "crisis" and "group" app_state) and are gone in v34, so
			// their stores would otherwise be orphaned on disk forever. The
			// upgrade completes either way — the SDK tolerates an unmounted
			// store — but leaving them behind keeps dead state around and is
			// inconsistent with how crisis is handled.
			Deleted: []string{"crisis", "group"},
			Added:   []string{},
		}
	}

	if storeUpgrades != nil {
		// configure store loader that checks if version == upgradeHeight and applies store upgrades
		app.SetStoreLoader(upgradetypes.UpgradeStoreLoader(upgradeInfo.Height, storeUpgrades))
	}
}
