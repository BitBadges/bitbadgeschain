package v37_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/bitbadges/bitbadgeschain/app"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
)

func TestEnsureMLDSA65AuthParams(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Simulate pre-ML-DSA-65 stored x/auth params where SigVerifyCostMlDsa65 == 0.
	params := testApp.AccountKeeper.GetParams(ctx)
	params.SigVerifyCostMlDsa65 = 0
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, params))

	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, v37.Keepers{Account: testApp.AccountKeeper}))

	updated := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, authtypes.DefaultSigVerifyCostMlDsa65, updated.SigVerifyCostMlDsa65)

	// Idempotent: custom non-zero governance value must be preserved.
	const customCost uint64 = 1234
	updated.SigVerifyCostMlDsa65 = customCost
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, updated))

	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, v37.Keepers{Account: testApp.AccountKeeper}))
	preserved := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, customCost, preserved.SigVerifyCostMlDsa65)
}
