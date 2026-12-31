package v37

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	feemarketkeeper "github.com/cosmos/evm/x/feemarket/keeper"
	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/ethereum/go-ethereum/common"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

const UpgradeName = "v37"

// Keepers is the set of keepers the v37 upgrade handler needs.
type Keepers struct {
	Account      authkeeper.AccountKeeper
	EVM          *evmkeeper.Keeper
	FeeMarket    feemarketkeeper.Keeper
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
	if err := AlignActiveStaticPrecompiles(sdkCtx, k.EVM); err != nil {
		return fmt.Errorf("v37: align active static precompiles: %w", err)
	}
	if err := EnsureFeeMarketBaseFeeFloor(sdkCtx, k.FeeMarket); err != nil {
		return fmt.Errorf("v37: ensure feemarket base fee floor: %w", err)
	}
	return nil
}

// AlignActiveStaticPrecompiles prunes any unregistered addresses from x/vm
// Params.ActiveStaticPrecompiles so every active entry resolves to a registered
// static precompile instance on the EVM keeper.
// Idempotent: leaves an empty list untouched and preserves all registered entries.
func AlignActiveStaticPrecompiles(ctx sdk.Context, ek *evmkeeper.Keeper) error {
	if ek == nil {
		return nil
	}
	evmParams := ek.GetParams(ctx)
	if len(evmParams.ActiveStaticPrecompiles) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(evmParams.ActiveStaticPrecompiles))
	filtered := make([]string, 0, len(evmParams.ActiveStaticPrecompiles))
	for _, rawAddr := range evmParams.ActiveStaticPrecompiles {
		if !common.IsHexAddress(rawAddr) {
			continue
		}
		addr := common.HexToAddress(rawAddr)
		if !hasRegisteredStaticPrecompile(ek, addr) {
			continue
		}
		canonical := addr.Hex()
		if _, exists := seen[canonical]; exists {
			continue
		}
		seen[canonical] = struct{}{}
		filtered = append(filtered, canonical)
	}
	slices.Sort(filtered)

	if slices.Equal(evmParams.ActiveStaticPrecompiles, filtered) {
		return nil
	}

	evmParams.ActiveStaticPrecompiles = filtered
	if err := evmParams.Validate(); err != nil {
		return fmt.Errorf("validate x/vm params: %w", err)
	}
	return ek.SetParams(ctx, evmParams)
}

func hasRegisteredStaticPrecompile(evmKeeper *evmkeeper.Keeper, addr common.Address) (registered bool) {
	if evmKeeper == nil {
		return false
	}
	defer func() {
		if recover() != nil {
			registered = false
		}
	}()
	probeParams := evmtypes.Params{
		ActiveStaticPrecompiles: []string{addr.Hex()},
	}
	instance, found, err := evmKeeper.GetStaticPrecompileInstance(&probeParams, addr)
	return err == nil && found && instance != nil
}

// EnsureFeeMarketBaseFeeFloor clamps x/feemarket Params.BaseFee up to
// Params.MinGasPrice when EIP-1559 base fee is active and MinGasPrice is positive.
// Idempotent: leaves NoBaseFee chains and base fees already at or above the floor untouched.
func EnsureFeeMarketBaseFeeFloor(ctx sdk.Context, fk feemarketkeeper.Keeper) error {
	if reflect.ValueOf(fk).IsZero() {
		return nil
	}
	fmParams := fk.GetParams(ctx)
	if fmParams.NoBaseFee || fmParams.MinGasPrice.IsNil() || !fmParams.MinGasPrice.IsPositive() {
		return nil
	}
	if !fmParams.BaseFee.IsNil() && fmParams.BaseFee.GTE(fmParams.MinGasPrice) {
		return nil
	}
	fmParams.BaseFee = fmParams.MinGasPrice
	if err := fmParams.Validate(); err != nil {
		return fmt.Errorf("validate x/feemarket params: %w", err)
	}
	return fk.SetParams(ctx, fmParams)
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
