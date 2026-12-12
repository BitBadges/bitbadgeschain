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
	v37 "github.com/bitbadges/bitbadgeschain/app/upgrades/v37"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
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

func TestBackfillVerifiedStandards(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Point staking bond denom at the native denom so the v37 PowerReduction
	// safety guard accepts this chain (app.Setup defaults to SDK "stake").
	stakingParams, err := testApp.StakingKeeper.GetParams(ctx)
	require.NoError(t, err)
	stakingParams.BondDenom = appparams.BaseCoinUnit
	require.NoError(t, testApp.StakingKeeper.SetParams(ctx, stakingParams))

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

	// Run v37 upgrade logic.
	require.NoError(t, v37.CustomUpgradeHandlerLogic(ctx, testApp.V37Keepers()))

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
