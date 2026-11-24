package v37

import (
	"context"
	"fmt"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	feegrantkeeper "github.com/cosmos/cosmos-sdk/x/feegrant/keeper"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	mintkeeper "github.com/cosmos/cosmos-sdk/x/mint/keeper"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	erc20keeper "github.com/cosmos/evm/x/erc20/keeper"
	feemarketkeeper "github.com/cosmos/evm/x/feemarket/keeper"
	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	transferkeeper "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/keeper"

	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	ratelimitkeeper "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"
	poolmanager "github.com/bitbadges/bitbadgeschain/x/poolmanager"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

const (
	// UpgradeName is the v37 upgrade: the 9 -> 18 decimal migration + ML-DSA-65 auth param backfill.
	UpgradeName = "v37"
)

// Keepers is the set this upgrade needs. Passed as a struct because the list is
// long enough that positional arguments stop being readable.
type Keepers struct {
	Account      authkeeper.AccountKeeper
	Authz        authzkeeper.Keeper
	Bank         bankkeeper.BaseKeeper
	FeeGrant     feegrantkeeper.Keeper
	ERC20        erc20keeper.Keeper
	FeeMarket    feemarketkeeper.Keeper
	RateLimit    ratelimitkeeper.Keeper
	Transfer     *transferkeeper.Keeper
	Staking      *stakingkeeper.Keeper
	Mint         mintkeeper.Keeper
	Gov          *govkeeper.Keeper
	Distribution distrkeeper.Keeper
	EVM          *evmkeeper.Keeper
	Gamm         gammkeeper.Keeper
	PoolManager  poolmanager.Keeper
	Tokenization tokenizationkeeper.Keeper

	// PreciseBankStore is the retired x/precisebank store, mounted without its
	// module so this upgrade can pay out the fractional balances it holds
	// before the store goes away.
	PreciseBankStore storetypes.StoreKey
}

// CustomUpgradeHandlerLogic runs the 9 -> 18 decimal migration and ML-DSA-65
// auth param backfill.
//
// Order is load-bearing; the numbered comments in the body say why. The shape is:
// metadata, then bank, then every module that keeps its own copy of an amount,
// then the keys that embed the denom, then params.
//
// This is in a separate function so it can be run against a snapshot in a test.
func CustomUpgradeHandlerLogic(goCtx context.Context, k Keepers) error {
	ctx := sdk.UnwrapSDKContext(goCtx)

	// 0. Refuse outright on a chain whose bond denom this upgrade does not
	//    redenominate. PowerReduction is compiled into the binary and moves with
	//    the token scale; if the bond denom does not move with it, every
	//    validator's consensus power does. Checked before anything is written so
	//    a wrong chain fails with a message rather than a collapsed validator
	//    set. See powerreduction.go for the mainnet/dev divergence this covers.
	if err := AssertPowerReductionMatchesBondDenom(ctx, k.Staking); err != nil {
		return err
	}

	// 0b. Settle pending delegation rewards on any validator carrying foreign
	//     (non-native) outstanding rewards before bank balances and stake are
	//     scaled by 10^9, preserving exact 9-decimal foreign reward payouts.
	if _, err := SettleForeignDistributionRewards(ctx, k.Distribution, k.Staking); err != nil {
		return err
	}

	// 1. Denom metadata. x/vm derives the chain's decimals from the display
	//    unit's exponent here, so everything downstream that reads coin info
	//    must see 18 rather than 9 before it runs.
	MigrateDenomMetadata(ctx, k.Bank)

	// 2. Bank balances and supply. Everything backed by a bank balance —
	//    staking pools, gov's deposit escrow, GAMM pool reserves, IBC escrow
	//    accounts — converts as a side effect of this step.
	if _, err := RedenominateBank(ctx, k.Bank); err != nil {
		return err
	}

	// 2b. x/precisebank's fractional balances. The module is unwired as of this
	//     upgrade, but the sub-ubadge remainders it held on behalf of EVM
	//     accounts are real value and are not reflected in any bank balance.
	//     After step 2 a fractional unit is exactly one unit of the new denom,
	//     so this is a payout rather than a conversion.
	if _, err := MigratePreciseBank(ctx, k.PreciseBankStore, k.Bank); err != nil {
		return err
	}

	// 3-6. The module-owned accounting that bank balances do not cover. Each of
	//      these holds amounts in its own store, and each would be understated
	//      by 10^9 relative to the coins backing it if skipped.
	if _, err := RescaleStaking(ctx, k.Staking); err != nil {
		return err
	}
	if _, err := RescaleDistribution(ctx, k.Distribution, k.Staking); err != nil {
		return err
	}
	if _, err := RescaleGovDeposits(ctx, k.Gov); err != nil {
		return err
	}
	if _, err := RescaleGammPools(ctx, k.Gamm); err != nil {
		return err
	}
	if _, err := RescaleTokenizationCoinTransfers(ctx, k.Tokenization); err != nil {
		return err
	}
	// Runs after RedenominateBank because it moves an escrow *balance*, and
	// before MigrateDenomParams for the same reason as everything else here.
	if _, err := RescaleTokenizationBackedPaths(ctx, k.Tokenization, k.Bank, k.Account); err != nil {
		return err
	}
	if _, err := RescaleVestingAccounts(ctx, k.Account); err != nil {
		return err
	}
	if _, err := RescaleGrants(ctx, k.FeeGrant, k.Authz); err != nil {
		return err
	}
	if _, err := RescaleEconomics(ctx, k.Mint, k.FeeMarket, k.Transfer, k.PoolManager, k.EVM); err != nil {
		return err
	}

	// 7. State that names the denom without holding an amount of it — no
	//    number changes, so a value-conservation check cannot catch these.
	if _, err := RepointDenomReferences(ctx, k.ERC20, k.RateLimit); err != nil {
		return err
	}

	// 8. Store keys that embed the denom. Not an amount, but orphaned all the
	//    same by the rename.
	if _, err := RekeyTakerFees(ctx, k.PoolManager); err != nil {
		return err
	}

	// 9. Module params last, so nothing above reads a half-updated denom.
	if err := MigrateDenomParams(ctx, k.Staking, k.Mint, k.Gov, k.EVM, k.Tokenization, k.PoolManager); err != nil {
		return err
	}

	// 10. Backfill x/auth Params.SigVerifyCostMlDsa65 on chains upgrading from
	//     pre-ML-DSA-65 state where the field was stored as 0.
	if err := EnsureMLDSA65AuthParams(ctx, k.Account); err != nil {
		return fmt.Errorf("v37: ensure ML-DSA-65 auth params: %w", err)
	}
	// 11. Backfill chain-computed VerifiedStandards on all TokenCollections.
	if _, err := k.Tokenization.MigrateVerifiedStandards(ctx); err != nil {
		return fmt.Errorf("v37: backfill verified standards: %w", err)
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
