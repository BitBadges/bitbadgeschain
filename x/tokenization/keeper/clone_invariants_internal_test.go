package keeper

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestCloneCollectionInvariants_DoesNotAliasOriginal(t *testing.T) {
	require.Nil(t, cloneCollectionInvariants(nil))

	orig := &types.CollectionInvariants{
		NoCustomOwnershipTimes:      true,
		MaxSupplyPerId:              sdkmath.NewUint(5),
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
		CosmosCoinBackedPath: &types.CosmosCoinBackedPath{
			Address: "bb1backedpath",
			Conversion: &types.Conversion{
				SideA: &types.ConversionSideAWithDenom{
					Amount: sdkmath.NewUint(100),
					Denom:  "ubadge",
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					},
				},
			},
		},
		EvmQueryChallenges: []*types.EVMQueryChallenge{
			{ContractAddress: "0x0000000000000000000000000000000000000001"},
		},
	}

	cloned := cloneCollectionInvariants(orig)
	require.NotSame(t, orig, cloned)
	require.NotSame(t, orig.CosmosCoinBackedPath, cloned.CosmosCoinBackedPath)
	require.NotSame(t, orig.CosmosCoinBackedPath.Conversion, cloned.CosmosCoinBackedPath.Conversion)
	require.NotSame(t, orig.CosmosCoinBackedPath.Conversion.SideA, cloned.CosmosCoinBackedPath.Conversion.SideA)
	require.NotSame(t, orig.EvmQueryChallenges[0], cloned.EvmQueryChallenges[0])

	// Mutating the clone must not affect the original struct or nested fields.
	cloned.NoCustomOwnershipTimes = false
	cloned.MaxSupplyPerId = sdkmath.NewUint(0)
	cloned.NoForcefulPostMintTransfers = false
	cloned.DisablePoolCreation = false
	cloned.CosmosCoinBackedPath.Address = "bb1mutated"
	cloned.CosmosCoinBackedPath.Conversion.SideA.Denom = "uother"
	cloned.CosmosCoinBackedPath.Conversion.SideB[0].Amount = sdkmath.NewUint(999)
	cloned.EvmQueryChallenges[0].ContractAddress = "0x0000000000000000000000000000000000000002"

	require.True(t, orig.NoCustomOwnershipTimes)
	require.True(t, orig.MaxSupplyPerId.Equal(sdkmath.NewUint(5)))
	require.True(t, orig.NoForcefulPostMintTransfers)
	require.True(t, orig.DisablePoolCreation)
	require.Equal(t, "bb1backedpath", orig.CosmosCoinBackedPath.Address)
	require.Equal(t, "ubadge", orig.CosmosCoinBackedPath.Conversion.SideA.Denom)
	require.True(t, orig.CosmosCoinBackedPath.Conversion.SideB[0].Amount.Equal(sdkmath.NewUint(1)))
	require.Equal(t, "0x0000000000000000000000000000000000000001", orig.EvmQueryChallenges[0].ContractAddress)
}
