package keeper_test

import (
	"encoding/binary"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenization "github.com/bitbadges/bitbadgeschain/x/tokenization/module"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type countingCollectionVerifier struct {
	calls int
}

func (v *countingCollectionVerifier) Name() string { return "counting-verifier" }
func (v *countingCollectionVerifier) VerifyCollection(_ sdk.Context, _ *types.TokenCollection) error {
	v.calls++
	return nil
}

func TestBackfillVerifiedStandards_StreamsAndSkipsUnchangedWrites(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	k := suite.app.TokenizationKeeper
	ctx := suite.ctx
	verifier := &countingCollectionVerifier{}
	k.RegisterCustomCollectionVerifier(verifier)

	store := ctx.KVStore(suite.app.GetKey(types.StoreKey))
	writeRaw := func(col *types.TokenCollection) {
		bz, err := suite.app.AppCodec().Marshal(col)
		require.NoError(t, err)
		key := make([]byte, len(keeper.CollectionKey)+8)
		copy(key, keeper.CollectionKey)
		binary.BigEndian.PutUint64(key[len(keeper.CollectionKey):], col.CollectionId.Uint64())
		store.Set(key, bz)
	}

	fullTimes := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	// Collection 1 has stale VerifiedStandards -> must be updated once.
	writeRaw(&types.TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(100),
			NoCustomOwnershipTimes: true,
		},
		VerifiedStandards: []string{"OutdatedTag"},
	})
	// Collection 2 already has up-to-date VerifiedStandards -> must NOT be rewritten.
	col2 := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(2),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{{
				FromListId:                "AllWithoutMint",
				ToListId:                  "AllWithoutMint",
				InitiatedByListId:         "AllWithoutMint",
				ApprovalId:                "All",
				TransferTimes:             fullTimes,
				TokenIds:                  fullTimes,
				OwnershipTimes:            fullTimes,
				PermanentlyForbiddenTimes: fullTimes,
			}},
		},
	}
	col2.VerifiedStandards = types.VerifyAllStandards(col2)
	writeRaw(col2)

	count, err := k.BackfillVerifiedStandards(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Equal(t, 1, verifier.calls, "only the changed collection should trigger a write")

	updated1, found := k.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)
	require.Equal(t, []string{types.StandardFungibleTokens}, updated1.VerifiedStandards)

	// Second pass must perform zero writes while visiting all collections.
	count, err = k.BackfillVerifiedStandards(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	require.Equal(t, 1, verifier.calls, "idempotent second pass must skip unchanged writes")
}

func TestGenesisExportFailsOnCorruptedTrackersAndInitValidates(t *testing.T) {
	t.Run("challenge tracker parse error fails export", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()
		store := suite.ctx.KVStore(suite.app.GetKey(types.StoreKey))
		store.Set(append(append([]byte{}, keeper.UsedClaimChallengeKey...), []byte("bad-key")...), []byte("not-a-uint"))

		_, _, err := suite.app.TokenizationKeeper.GetChallengeTrackersFromStore(suite.ctx)
		require.Error(t, err)
		require.Panics(t, func() {
			tokenization.ExportGenesis(suite.ctx, *suite.app.TokenizationKeeper)
		})
	})

	t.Run("approval tracker version parse error fails export", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()
		store := suite.ctx.KVStore(suite.app.GetKey(types.StoreKey))
		store.Set(append(append([]byte{}, keeper.ApprovalVersionKey...), []byte("bad-key")...), []byte("not-a-uint"))

		_, _, err := suite.app.TokenizationKeeper.GetApprovalTrackerVersionsFromStore(suite.ctx)
		require.Error(t, err)
		require.Panics(t, func() {
			tokenization.ExportGenesis(suite.ctx, *suite.app.TokenizationKeeper)
		})
	})

	t.Run("eth signature tracker parse error fails export", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()
		store := suite.ctx.KVStore(suite.app.GetKey(types.StoreKey))
		store.Set(append(append([]byte{}, keeper.ETHSignatureTrackerKey...), []byte("bad-key")...), []byte("not-a-uint"))

		_, _, err := suite.app.TokenizationKeeper.GetETHSignatureTrackersFromStore(suite.ctx)
		require.Error(t, err)
		require.Panics(t, func() {
			tokenization.ExportGenesis(suite.ctx, *suite.app.TokenizationKeeper)
		})
	})

	t.Run("InitGenesis validates genesis state", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()
		badGen := types.DefaultGenesis()
		badGen.Balances = []*types.UserBalanceStore{{}}
		badGen.BalanceStoreKeys = nil // mismatched parallel arrays

		require.Panics(t, func() {
			tokenization.InitGenesis(suite.ctx, *suite.app.TokenizationKeeper, *badGen)
		})
	})
}
