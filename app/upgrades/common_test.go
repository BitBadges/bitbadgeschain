package upgrades_test

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	upgradetypes "github.com/cosmos/cosmos-sdk/x/upgrade/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/app/upgrades"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestWrapUpgradeHandlerWithStandardMaintenance_RecomputesOnEveryUpgrade(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	fullTimes := []*tokenizationtypes.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(math.MaxUint64),
	}}
	tokenOne := []*tokenizationtypes.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(1),
	}}

	store := ctx.KVStore(testApp.GetKey(tokenizationtypes.StoreKey))
	writeRaw := func(col *tokenizationtypes.TokenCollection) {
		bz, err := testApp.AppCodec().Marshal(col)
		require.NoError(t, err)
		key := make([]byte, len(tokenizationkeeper.CollectionKey)+8)
		copy(key, tokenizationkeeper.CollectionKey)
		binary.BigEndian.PutUint64(key[len(tokenizationkeeper.CollectionKey):], col.CollectionId.Uint64())
		store.Set(key, bz)
	}

	// Collection 1: Stored with stale VerifiedStandards from an older binary where a micro-change
	// changed what the collection qualifies for (now qualifies for Fungible Tokens + Liquidity Pools).
	writeRaw(&tokenizationtypes.TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: tokenOne,
		Standards:     []string{"UntrustedUserTag"},
		Invariants: &tokenizationtypes.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			DisablePoolCreation:    false,
		},
		AliasPaths: []*tokenizationtypes.AliasPath{
			{
				Denom:  "utoken",
				Symbol: "TOKEN",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       tokenOne,
						OwnershipTimes: fullTimes,
					}},
				},
			},
		},
		VerifiedStandards: []string{"OutdatedLegacyStandard"},
	})

	// Collection 2: Stored with stale "Vault" tag that it no longer qualifies for,
	// and our simulated v38 handler mutates it in-place (simulating an upgrade migration
	// that changes structural fields).
	writeRaw(&tokenizationtypes.TokenCollection{
		CollectionId:  sdkmath.NewUint(2),
		ValidTokenIds: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		Invariants: &tokenizationtypes.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &tokenizationtypes.CollectionPermissions{},
		VerifiedStandards:     []string{tokenizationtypes.StandardVault},
	})

	innerRan := false
	// Simulated future v38 upgrade handler containing ZERO VerifiedStandards boilerplate.
	v38Handler := func(runCtx context.Context, plan upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		innerRan = true
		require.Equal(t, "v38", plan.Name)

		// Simulate a v38 migration freezing post-mint approvals on Collection 2 directly in store.
		sdkCtx := sdk.UnwrapSDKContext(runCtx)
		col2, found := testApp.TokenizationKeeper.GetCollectionFromStore(sdkCtx, sdkmath.NewUint(2))
		require.True(t, found)
		col2.CollectionPermissions = &tokenizationtypes.CollectionPermissions{
			CanUpdateCollectionApprovals: []*tokenizationtypes.CollectionApprovalPermission{{
				FromListId:                "AllWithoutMint",
				ToListId:                  "AllWithoutMint",
				InitiatedByListId:         "AllWithoutMint",
				ApprovalId:                "All",
				TransferTimes:             fullTimes,
				TokenIds:                  fullTimes,
				OwnershipTimes:            fullTimes,
				PermanentlyForbiddenTimes: fullTimes,
			}},
		}
		writeRaw(col2)

		out := module.VersionMap{"tokenization": 38}
		return out, nil
	}

	wrapped := upgrades.WrapUpgradeHandlerWithStandardMaintenance(v38Handler, testApp.TokenizationKeeper)
	vm, err := wrapped(ctx, upgradetypes.Plan{Name: "v38"}, module.VersionMap{"tokenization": 37})
	require.NoError(t, err)
	require.True(t, innerRan)
	require.Equal(t, uint64(38), vm["tokenization"])

	// Collection 1 automatically recomputed: outdated tag replaced with exact current standards.
	post1, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Equal(t, []string{tokenizationtypes.StandardFungibleTokens, tokenizationtypes.StandardLiquidityPools}, post1.VerifiedStandards)
	require.Equal(t, []string{"UntrustedUserTag"}, post1.Standards)

	// Collection 2 automatically recomputed AFTER the v38 migration ran:
	// stale "Vault" dropped, "NFTs" + "Non-Transferable" gained!
	post2, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(2))
	require.True(t, found)
	require.Equal(t, []string{tokenizationtypes.StandardNFTs, tokenizationtypes.StandardNonTransferable}, post2.VerifiedStandards)
}

func TestWrapUpgradeHandlerWithStandardMaintenance_PropagatesErrorAndNilSafe(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	store := ctx.KVStore(testApp.GetKey(tokenizationtypes.StoreKey))
	bz, err := testApp.AppCodec().Marshal(&tokenizationtypes.TokenCollection{
		CollectionId:      sdkmath.NewUint(1),
		VerifiedStandards: []string{"ShouldNotChangeOnError"},
	})
	require.NoError(t, err)
	key := make([]byte, len(tokenizationkeeper.CollectionKey)+8)
	copy(key, tokenizationkeeper.CollectionKey)
	binary.BigEndian.PutUint64(key[len(tokenizationkeeper.CollectionKey):], 1)
	store.Set(key, bz)

	boom := errors.New("boom")
	failing := func(_ context.Context, _ upgradetypes.Plan, _ module.VersionMap) (module.VersionMap, error) {
		return nil, boom
	}

	wrappedErr := upgrades.WrapUpgradeHandlerWithStandardMaintenance(failing, testApp.TokenizationKeeper)
	_, err = wrappedErr(ctx, upgradetypes.Plan{Name: "v39"}, module.VersionMap{})
	require.ErrorIs(t, err, boom)

	// Store must remain untouched when the inner upgrade handler fails.
	unchanged, found := testApp.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Equal(t, []string{"ShouldNotChangeOnError"}, unchanged.VerifiedStandards)

	// Nil keeper and nil inner handler are both safe no-ops.
	wrappedNil := upgrades.WrapUpgradeHandlerWithStandardMaintenance(nil, nil)
	vm, err := wrappedNil(ctx, upgradetypes.Plan{Name: "v40"}, module.VersionMap{"x": 1})
	require.NoError(t, err)
	require.Equal(t, uint64(1), vm["x"])
}
