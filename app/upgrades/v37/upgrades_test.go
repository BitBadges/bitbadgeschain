package v37_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
)

func TestEnsureMLDSA65AuthParams(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Point staking bond denom at the native denom so the v37 PowerReduction
	// safety guard accepts this chain (app.Setup defaults to SDK "stake").
	stakingParams, err := testApp.StakingKeeper.GetParams(ctx)
	require.NoError(t, err)
	stakingParams.BondDenom = appparams.BaseCoinUnit
	require.NoError(t, testApp.StakingKeeper.SetParams(ctx, stakingParams))

	// Simulate pre-ML-DSA-65 stored x/auth params where SigVerifyCostMlDsa65 == 0.
	params := testApp.AccountKeeper.GetParams(ctx)
	params.SigVerifyCostMlDsa65 = 0
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, params))

	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, testApp.V37Keepers()))

	updated := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, authtypes.DefaultSigVerifyCostMlDsa65, updated.SigVerifyCostMlDsa65)

	// Idempotent: custom non-zero governance value must be preserved.
	const customCost uint64 = 1234
	updated.SigVerifyCostMlDsa65 = customCost
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, updated))

	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, testApp.V37Keepers()))
	preserved := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, customCost, preserved.SigVerifyCostMlDsa65)
}
