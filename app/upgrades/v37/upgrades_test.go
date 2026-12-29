package v37_test

import (
	"encoding/binary"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/app/upgrades"
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
)

func TestEnsureMLDSA65AuthParams(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Simulate pre-ML-DSA-65 stored x/auth params where SigVerifyCostMlDsa65 == 0.
	params := testApp.AccountKeeper.GetParams(ctx)
	params.SigVerifyCostMlDsa65 = 0
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, params))

	keepers := v37.Keepers{
		Account:      testApp.AccountKeeper,
		Tokenization: testApp.TokenizationKeeper,
	}
	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, keepers))

	updated := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, appparams.MinSigVerifyCostMlDsa65, updated.SigVerifyCostMlDsa65)

	// Below-floor SDK default (750) is also raised to the calibrated floor.
	updated.SigVerifyCostMlDsa65 = authtypes.DefaultSigVerifyCostMlDsa65
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, updated))
	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, keepers))
	raised := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, appparams.MinSigVerifyCostMlDsa65, raised.SigVerifyCostMlDsa65)

	// Idempotent: custom governance value at or above the floor must be preserved.
	const customCost uint64 = 25_000
	raised.SigVerifyCostMlDsa65 = customCost
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, raised))

	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, keepers))
	preserved := testApp.AccountKeeper.GetParams(ctx)
	require.Equal(t, customCost, preserved.SigVerifyCostMlDsa65)

	// Missing x/auth params must return an error instead of writing zeroed defaults.
	require.NoError(t, testApp.AccountKeeper.Params.Remove(ctx))
	err := v37.EnsureMLDSA65AuthParams(ctx, testApp.AccountKeeper)
	require.Error(t, err)
	_, getErr := testApp.AccountKeeper.Params.Get(ctx)
	require.Error(t, getErr, "missing x/auth params must remain unset on error")
}

func TestV37UpgradeHandler_RunsEnsureMLDSA65AuthParamsAfterMigrations(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Simulate pre-v0.55 x/auth state: fromVM["auth"] = 6 and SigVerifyCostMlDsa65 == 0.
	params := testApp.AccountKeeper.GetParams(ctx)
	params.SigVerifyCostMlDsa65 = 0
	require.NoError(t, testApp.AccountKeeper.Params.Set(ctx, params))

	fromVM := testApp.ModuleManager.GetVersionMap()
	fromVM[authtypes.ModuleName] = 6

	handler := v37.CreateUpgradeHandler(testApp.ModuleManager, testApp.Configurator(), v37.Keepers{
		Account:      testApp.AccountKeeper,
		Tokenization: testApp.TokenizationKeeper,
	})
	_, err := handler(ctx, upgradetypes.Plan{Name: v37.UpgradeName}, fromVM)
	require.NoError(t, err)

	updated, err := testApp.AccountKeeper.Params.Get(ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, updated.SigVerifyCostMlDsa65, appparams.MinSigVerifyCostMlDsa65,
		"EnsureMLDSA65AuthParams must run after mm.RunMigrations so x/auth v6->v7 migration cannot leave SigVerifyCostMlDsa65 below floor")
	require.NoError(t, updated.Validate())
}

func TestBackfillVerifiedStandards(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	fullTimes := []*tokenizationtypes.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(math.MaxUint64),
	}}

	// Simulate pre-v37 on-disk collections by writing marshaled TokenCollections
	// directly to the tokenization KVStore (bypassing SetCollectionInStore) with
	// empty or stale VerifiedStandards.
	store := ctx.KVStore(testApp.GetKey(tokenizationtypes.StoreKey))
	writeRaw := func(col *tokenizationtypes.TokenCollection) {
		bz, err := testApp.AppCodec().Marshal(col)
		require.NoError(t, err)
		key := make([]byte, len(tokenizationkeeper.CollectionKey)+8)
		copy(key, tokenizationkeeper.CollectionKey)
		binary.BigEndian.PutUint64(key[len(tokenizationkeeper.CollectionKey):], col.CollectionId.Uint64())
		store.Set(key, bz)
	}

	// Collection 1: Pre-v37 non-transferable NFT with empty VerifiedStandards & empty claimed Standards.
	writeRaw(&tokenizationtypes.TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(50)}},
		Invariants: &tokenizationtypes.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{
			CanUpdateCollectionApprovals: []*tokenizationtypes.CollectionApprovalPermission{
				{
					FromListId:                "AllWithoutMint",
					ToListId:                  "AllWithoutMint",
					InitiatedByListId:         "AllWithoutMint",
					ApprovalId:                "All",
					TransferTimes:             fullTimes,
					TokenIds:                  fullTimes,
					OwnershipTimes:            fullTimes,
					PermanentlyForbiddenTimes: fullTimes,
				},
			},
		},
		VerifiedStandards: nil,
	})

	// Collection 2: Pre-v37 fungible token with stale/spoofed VerifiedStandards.
	writeRaw(&tokenizationtypes.TokenCollection{
		CollectionId:  sdkmath.NewUint(2),
		ValidTokenIds: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Standards:     []string{tokenizationtypes.StandardVault, tokenizationtypes.StandardNonTransferable},
		Invariants: &tokenizationtypes.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1_000_000),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{},
		VerifiedStandards:     []string{"StaleTag"},
	})

	// Collection 3: Pre-v37 spoofed collection claiming all standards while qualifying for none.
	writeRaw(&tokenizationtypes.TokenCollection{
		CollectionId:          sdkmath.NewUint(3),
		Standards:             append([]string(nil), tokenizationtypes.CanonicalVerifiableStandards...),
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{},
		VerifiedStandards:     []string{tokenizationtypes.StandardBounty},
	})

	// Confirm raw pre-upgrade state before running v37 upgrade.
	pre1, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Empty(t, pre1.VerifiedStandards)

	// CustomUpgradeHandlerLogic alone does not run VerifiedStandards backfill so the
	// registered upgrade handler wrapper performs the pass once post-migration.
	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, v37.Keepers{
		Account:      testApp.AccountKeeper,
		Tokenization: testApp.TokenizationKeeper,
	}))
	stillPre1, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Empty(t, stillPre1.VerifiedStandards)

	// Run wrapped v37 upgrade handler as registered via app.registerUpgradeHandler.
	wrapped := upgrades.WrapUpgradeHandlerWithStandardMaintenance(
		v37.CreateUpgradeHandler(testApp.ModuleManager, testApp.Configurator(), v37.Keepers{
			Account:      testApp.AccountKeeper,
			Tokenization: testApp.TokenizationKeeper,
		}),
		testApp.TokenizationKeeper,
	)
	_, err := wrapped(ctx, upgradetypes.Plan{Name: v37.UpgradeName}, testApp.ModuleManager.GetVersionMap())
	require.NoError(t, err)

	post1, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Equal(t, []string{tokenizationtypes.StandardNFTs, tokenizationtypes.StandardNonTransferable}, post1.VerifiedStandards)

	post2, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(2))
	require.True(t, found)
	require.Equal(t, []string{tokenizationtypes.StandardFungibleTokens}, post2.VerifiedStandards)
	// Claimed standards must remain untouched.
	require.Equal(t, []string{tokenizationtypes.StandardVault, tokenizationtypes.StandardNonTransferable}, post2.Standards)

	post3, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(3))
	require.True(t, found)
	require.Empty(t, post3.VerifiedStandards)

	// Direct BackfillVerifiedStandards call is idempotent and returns exact collection count.
	count, err := v37.BackfillVerifiedStandards(ctx, testApp.TokenizationKeeper)
	require.NoError(t, err)
	require.Equal(t, 3, count)

	// Nil keeper is handled safely.
	nilCount, err := v37.BackfillVerifiedStandards(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, 0, nilCount)
}
