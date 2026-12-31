package poolmanager

import (
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

var IntMaxValue = intMaxValue

func (k Keeper) GetNextPoolIdAndIncrement(ctx sdk.Context) uint64 {
	return k.getNextPoolIdAndIncrement(ctx)
}

// SetPoolRoutesUnsafe sets the given routes to the poolmanager keeper
// to allow routing from a pool type to a certain swap module.
// For example, balancer -> gamm.
// This utility function is only exposed for testing and should not be moved
// outside of the _test.go files.
func (k *Keeper) SetPoolRoutesUnsafe(routes map[types.PoolType]types.PoolModuleI) {
	k.routes = routes
}

// GetPoolRoutesUnsafe returns a shallow copy of the poolmanager keeper's in-memory routes map.
// Only exposed for testing so suites reusing a cached app can restore default routes.
func (k *Keeper) GetPoolRoutesUnsafe() map[types.PoolType]types.PoolModuleI {
	cp := make(map[types.PoolType]types.PoolModuleI, len(k.routes))
	for pt, mod := range k.routes {
		cp[pt] = mod
	}
	return cp
}

// SetPoolModulesUnsafe sets the given modules to the poolmanager keeper.
// This utility function is only exposed for testing and should not be moved
// outside of the _test.go files.
func (k *Keeper) SetPoolModulesUnsafe(poolModules []types.PoolModuleI) {
	k.poolModules = poolModules
}

// GetPoolModulesUnsafe returns a copy of the poolmanager keeper's in-memory poolModules slice.
// Only exposed for testing so suites reusing a cached app can restore default pool modules.
func (k *Keeper) GetPoolModulesUnsafe() []types.PoolModuleI {
	cp := make([]types.PoolModuleI, len(k.poolModules))
	copy(cp, k.poolModules)
	return cp
}

func (k Keeper) GetAllPoolRoutes(ctx sdk.Context) []types.ModuleRoute {
	return k.getAllPoolRoutes(ctx)
}

func (k Keeper) ValidateCreatedPool(ctx sdk.Context, poolId uint64, pool types.PoolI) error {
	return k.validateCreatedPool(poolId, pool)
}

func (k Keeper) CreateMultihopExpectedSwapOuts(
	ctx sdk.Context,
	route []types.SwapAmountOutRoute,
	tokenOut sdk.Coin,
) ([]osmomath.Int, error) {
	return k.createMultihopExpectedSwapOuts(ctx, route, tokenOut)
}

func (k Keeper) ChargeTakerFee(ctx sdk.Context, tokenIn sdk.Coin, tokenOutDenom string, sender sdk.AccAddress, exactIn bool) (sdk.Coin, sdk.Coin, error) {
	return k.chargeTakerFee(ctx, tokenIn, tokenOutDenom, sender, exactIn)
}

// func (k Keeper) QueryAndCheckAlloyedDenom(ctx sdk.Context, contractAddr sdk.AccAddress) (string, error) {
// 	return k.queryAndCheckAlloyedDenom(ctx, contractAddr)
// }

// func (k Keeper) SnapshotTakerFeeShareAlloyComposition(ctx sdk.Context, contractAddr sdk.AccAddress) ([]types.TakerFeeShareAgreement, error) {
// 	return k.snapshotTakerFeeShareAlloyComposition(ctx, contractAddr)
// }

// func (k Keeper) RecalculateAndSetTakerFeeShareAlloyComposition(ctx sdk.Context, poolId uint64) error {
// 	return k.recalculateAndSetTakerFeeShareAlloyComposition(ctx, poolId)
// }

func (k Keeper) GetAlloyedDenomFromPoolId(ctx sdk.Context, poolId uint64) (string, error) {
	return k.getAlloyedDenomFromPoolId(ctx, poolId)
}

func (k Keeper) GetTakerFeeShareAgreements(ctx sdk.Context, denomsInvolvedInRoute []string) ([]types.TakerFeeShareAgreement, []types.TakerFeeShareAgreement) {
	return k.getTakerFeeShareAgreements(ctx, denomsInvolvedInRoute)
}

func (k Keeper) ProcessShareAgreements(ctx sdk.Context, shareAgreements []types.TakerFeeShareAgreement, totalTakerFees sdk.Coins) error {
	return k.processShareAgreements(ctx, shareAgreements, totalTakerFees)
}

func (k Keeper) ValidatePercentage(percentage osmomath.Dec) error {
	return k.validatePercentage(percentage)
}

// func (k Keeper) CreateNormalizationFactorsMap(assetConfigs []alloyedpooltypes.AssetConfig) (map[string]osmomath.Dec, error) {
// 	return k.createNormalizationFactorsMap(assetConfigs)
// }

func (k Keeper) CalculateTakerFeeShareAgreements(ctx sdk.Context, totalPoolLiquidity []sdk.Coin, normalizationFactors map[string]osmomath.Dec) ([]types.TakerFeeShareAgreement, error) {
	return k.calculateTakerFeeShareAgreements(ctx, totalPoolLiquidity, normalizationFactors)
}

// func (k *Keeper) SetRegisteredAlloyedPool(ctx sdk.Context, poolId uint64) error {
// 	return k.setRegisteredAlloyedPool(ctx, poolId)
// }

func (k Keeper) GetAllTakerFeeShareAgreementsMap(ctx sdk.Context) (map[string]types.TakerFeeShareAgreement, error) {
	return k.getAllTakerFeeShareAgreementsMap(ctx)
}

func (k Keeper) IncreaseTakerFeeShareDenomsToAccruedValue(ctx sdk.Context, takerFeeShareDenom string, takerFeeChargedDenom string, additiveValue osmomath.Int) error {
	return k.increaseTakerFeeShareDenomsToAccruedValue(ctx, takerFeeShareDenom, takerFeeChargedDenom, additiveValue)
}

func (k Keeper) GetAllRegisteredAlloyedPoolsByDenomMap(ctx sdk.Context) (map[string]types.AlloyContractTakerFeeShareState, error) {
	return k.getAllRegisteredAlloyedPoolsByDenomMap(ctx)
}

func (k Keeper) GetAllRegisteredAlloyedPoolsIdArray(ctx sdk.Context) ([]uint64, error) {
	return k.getAllRegisteredAlloyedPoolsIdArray(ctx)
}

func (k Keeper) GetTakerFeeShareAgreementFromDenom(ctx sdk.Context, takerFeeShareDenom string) (types.TakerFeeShareAgreement, bool) {
	return k.getTakerFeeShareAgreementFromDenom(ctx, takerFeeShareDenom)
}

func (k Keeper) GetRegisteredAlloyedPoolFromDenom(ctx sdk.Context, alloyedDenom string) (types.AlloyContractTakerFeeShareState, bool) {
	return k.getRegisteredAlloyedPoolFromDenom(ctx, alloyedDenom)
}

func (k Keeper) GetRegisteredAlloyedPoolFromPoolId(ctx sdk.Context, poolId uint64) (types.AlloyContractTakerFeeShareState, error) {
	return k.getRegisteredAlloyedPoolFromPoolId(ctx, poolId)
}

func CalculatePriceDeviation(currFromCoin, tokenOut sdk.Coin, spotPrice osmomath.Dec) osmomath.Dec {
	return calculatePriceDeviation(currFromCoin, tokenOut, spotPrice).Dec()
}

// nolint: unused

// nolint: unused

// func (k Keeper) FundCommunityPoolIfNotWhitelisted(ctx sdk.Context, sender sdk.AccAddress) error {
// 	return k.fundCommunityPoolIfNotWhitelisted(ctx, sender)
// }
