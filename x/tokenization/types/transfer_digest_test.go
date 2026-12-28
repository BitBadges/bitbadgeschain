package types

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestValidateTransferDigest(t *testing.T) {
	valid := strings.Repeat("0123456789abcdef", 4)
	require.Len(t, valid, 64)
	require.NoError(t, ValidateTransferDigest(valid))

	invalidCases := []struct {
		name   string
		digest string
	}{
		{"empty", ""},
		{"too_short_63", strings.Repeat("a", 63)},
		{"too_long_65", strings.Repeat("a", 65)},
		{"uppercase_hex", strings.Repeat("A", 64)},
		{"mixed_case_hex", strings.Repeat("a", 63) + "F"},
		{"with_0x_prefix", "0x" + strings.Repeat("a", 62)},
		{"non_hex_g", strings.Repeat("a", 63) + "g"},
		{"whitespace", strings.Repeat("a", 63) + " "},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, ValidateTransferDigest(tc.digest))
		})
	}
}

func TestComputeTransferDigest_ErrorsAndValidation(t *testing.T) {
	validRange := []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}
	validBalances := []*Balance{{Amount: sdkmath.NewUint(1), TokenIds: validRange, OwnershipTimes: validRange}}

	_, err := ComputeTransferDigest("", "bb1recipient", validBalances)
	require.Error(t, err)

	_, err = ComputeTransferDigest("Mint", "", validBalances)
	require.Error(t, err)

	_, err = ComputeTransferDigest("Mint", "bb1recipient", nil)
	require.Error(t, err)

	_, err = ComputeTransferDigest("Mint", "bb1recipient", []*Balance{})
	require.Error(t, err)

	// Zero-amount and empty-range only -> empty canonical slice -> error
	_, err = ComputeTransferDigest("Mint", "bb1recipient", []*Balance{
		nil,
		{Amount: sdkmath.ZeroUint(), TokenIds: validRange, OwnershipTimes: validRange},
		{Amount: sdkmath.NewUint(5), TokenIds: nil, OwnershipTimes: validRange},
		{Amount: sdkmath.NewUint(5), TokenIds: validRange, OwnershipTimes: nil},
	})
	require.Error(t, err)

	// Invalid range (Start > End) -> error
	_, err = ComputeTransferDigest("Mint", "bb1recipient", []*Balance{
		{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(2))},
			OwnershipTimes: validRange,
		},
	})
	require.Error(t, err)
}

func TestComputeTransferDigest_CanonicalEquivalenceAndTieBreak(t *testing.T) {
	fullTime := []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(math.MaxUint64))}

	// 1. Split/adjacent ranges within one Balance and across multiple Balances match merged form
	merged := []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))},
			OwnershipTimes: fullTime,
		},
	}
	splitInOne := []*Balance{
		{
			Amount: sdkmath.NewUint(5),
			TokenIds: []*UintRange{
				CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2)),
				CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1)),
			},
			OwnershipTimes: fullTime,
		},
	}
	splitAcrossTwo := []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
			OwnershipTimes: fullTime,
		},
		{
			Amount:         sdkmath.ZeroUint(),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(99), sdkmath.NewUint(100))},
			OwnershipTimes: fullTime,
		},
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
			OwnershipTimes: fullTime,
		},
	}

	dMerged, err := ComputeTransferDigest("Mint", "bb1recipient", merged)
	require.NoError(t, err)
	require.NoError(t, ValidateTransferDigest(dMerged))

	dSplitInOne, err := ComputeTransferDigest("Mint", "bb1recipient", splitInOne)
	require.NoError(t, err)
	require.Equal(t, dMerged, dSplitInOne)

	dSplitAcrossTwo, err := ComputeTransferDigest("Mint", "bb1recipient", splitAcrossTwo)
	require.NoError(t, err)
	require.Equal(t, dMerged, dSplitAcrossTwo)

	// 2. Fixed-point cross-balance merge even when a smaller-amount entry is present
	smallEntry := &Balance{
		Amount:         sdkmath.NewUint(1),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(99), sdkmath.NewUint(99))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
	}
	fpCanonical := []*Balance{
		smallEntry,
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
		},
	}
	fpSplit := []*Balance{
		smallEntry,
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
		},
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))},
		},
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(6), sdkmath.NewUint(10))},
		},
	}
	dFP1, err := ComputeTransferDigest("bb1alice", "bb1bob", fpCanonical)
	require.NoError(t, err)
	dFP2, err := ComputeTransferDigest("bb1alice", "bb1bob", fpSplit)
	require.NoError(t, err)
	require.Equal(t, dFP1, dFP2)

	// 3. Overlapping balances across entries reduce algebraically
	overlapped := []*Balance{
		{
			Amount:         sdkmath.NewUint(3),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))},
			OwnershipTimes: fullTime,
		},
		{
			Amount:         sdkmath.NewUint(2),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(7))},
			OwnershipTimes: fullTime,
		},
	}
	reducedManual := []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(5))},
			OwnershipTimes: fullTime,
		},
		{
			Amount:         sdkmath.NewUint(3),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))},
			OwnershipTimes: fullTime,
		},
		{
			Amount:         sdkmath.NewUint(2),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(6), sdkmath.NewUint(7))},
			OwnershipTimes: fullTime,
		},
	}
	dOverlap, err := ComputeTransferDigest("bb1alice", "bb1bob", overlapped)
	require.NoError(t, err)
	dReduced, err := ComputeTransferDigest("bb1alice", "bb1bob", reducedManual)
	require.NoError(t, err)
	require.Equal(t, dOverlap, dReduced)

	// 4. Total deterministic tie-breaking sort order:
	//    Amount asc -> len(TokenIds) asc -> TokenIds elem-wise -> len(OwnershipTimes) asc -> OwnershipTimes elem-wise
	// Note: 1-range [10-10] MUST sort BEFORE 2-range [1-1, 3-3] when Amounts are equal!
	bLen1Tid10 := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(10))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))},
	}
	bLen2Tid1and3 := &Balance{
		Amount: sdkmath.NewUint(5),
		TokenIds: []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1)),
			CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3)),
		},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20))},
	}
	bAmount10 := &Balance{
		Amount:         sdkmath.NewUint(10),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
	}
	bAmount2 := &Balance{
		Amount:         sdkmath.NewUint(2),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(20))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
	}

	canonOrderA, err := CanonicalizeBalancesForDigest([]*Balance{bAmount10, bLen2Tid1and3, bLen1Tid10, bAmount2})
	require.NoError(t, err)
	require.Len(t, canonOrderA, 4)
	require.Equal(t, sdkmath.NewUint(2), canonOrderA[0].Amount)
	require.Equal(t, sdkmath.NewUint(5), canonOrderA[1].Amount)
	require.Len(t, canonOrderA[1].TokenIds, 1) // len(TokenIds)=1 before len(TokenIds)=2
	require.Equal(t, sdkmath.NewUint(10), canonOrderA[1].TokenIds[0].Start)
	require.Equal(t, sdkmath.NewUint(5), canonOrderA[2].Amount)
	require.Len(t, canonOrderA[2].TokenIds, 2)
	require.Equal(t, sdkmath.NewUint(10), canonOrderA[3].Amount) // numeric 10 > 5 > 2

	dOrderA, err := ComputeTransferDigest("bb1alice", "bb1bob", []*Balance{bAmount10, bLen2Tid1and3, bLen1Tid10, bAmount2})
	require.NoError(t, err)
	dOrderB, err := ComputeTransferDigest("bb1alice", "bb1bob", []*Balance{bAmount2, bLen1Tid10, bLen2Tid1and3, bAmount10})
	require.NoError(t, err)
	require.Equal(t, dOrderA, dOrderB)

	// 5. Mutation sensitivity & length-prefix boundary safety
	d1, err := ComputeTransferDigest("ab", "c", merged)
	require.NoError(t, err)
	d2, err := ComputeTransferDigest("a", "bc", merged)
	require.NoError(t, err)
	require.NotEqual(t, d1, d2, "length-prefixing must separate from/to boundaries")

	dSwap, err := ComputeTransferDigest("bb1bob", "bb1alice", fpCanonical)
	require.NoError(t, err)
	require.NotEqual(t, dFP1, dSwap)
}

func TestComputeTransferDigest_GoldenVectors(t *testing.T) {
	maxU64 := sdkmath.NewUint(math.MaxUint64)

	vectors := []struct {
		name             string
		from             string
		to               string
		balances         []*Balance
		expectedPreimage string
		expectedDigest   string
	}{
		{
			name: "V1_Mint_SingleBalance_FullOwnership",
			from: "Mint",
			to:   "bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu",
			balances: []*Balance{
				{
					Amount:         sdkmath.NewUint(10),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), maxU64)},
				},
			},
			expectedPreimage: "BitBadges Transfer Digest v1\n" +
				"4:Mint" +
				"41:bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu" +
				"1:1" +
				"2:10" +
				"1:1" + "1:1" + "1:1" +
				"1:1" + "1:1" + "20:18446744073709551615",
			expectedDigest: "7229a6b9878e453551748225a8aa57394d5eaf28e7604d2aab64821e3acb8c22",
		},
		{
			name: "V2_MultiBalance_EqualAmount_TieBreakSort",
			from: "bb1sender000000000000000000000000000000000",
			to:   "bb1recip0000000000000000000000000000000000",
			balances: []*Balance{
				// Deliberately unsorted; equal-amount=5 entries test len(TokenIds) tie-break and OwnershipTimes tie-break
				{
					Amount:         sdkmath.NewUint(10),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100))},
				},
				{
					Amount: sdkmath.NewUint(5),
					TokenIds: []*UintRange{
						CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1)),
						CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3)),
					},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20))},
				},
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(10))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))},
				},
				{
					Amount:         sdkmath.NewUint(2),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(20))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(50))},
				},
			},
			expectedPreimage: "BitBadges Transfer Digest v1\n" +
				"42:bb1sender000000000000000000000000000000000" +
				"42:bb1recip0000000000000000000000000000000000" +
				"1:4" +
				// 1) Amount=2
				"1:2" + "1:1" + "2:20" + "2:20" + "1:1" + "1:1" + "2:50" +
				// 2) Amount=5, len(TokenIds)=1 ([10-10])
				"1:5" + "1:1" + "2:10" + "2:10" + "1:1" + "1:1" + "1:5" +
				// 3) Amount=5, len(TokenIds)=2 ([1-1],[3-3])
				"1:5" + "1:2" + "1:1" + "1:1" + "1:3" + "1:3" + "1:1" + "2:10" + "2:20" +
				// 4) Amount=10
				"2:10" + "1:1" + "1:2" + "1:2" + "1:1" + "1:1" + "3:100",
			expectedDigest: "9c26dd623c79995382fff1277c7869e8de8aabc471648fd530723223fad64d60",
		},
		{
			name: "V3_SplitAdjacentRangeMerging_1to1_2to2_Equals_1to2",
			from: "bb1alice0000000000000000000000000000000000",
			to:   "bb1bob000000000000000000000000000000000000",
			balances: []*Balance{
				{
					Amount:         sdkmath.NewUint(7),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(200))},
				},
				{
					Amount:         sdkmath.NewUint(7),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(200))},
				},
				{
					Amount:         sdkmath.ZeroUint(),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(50), sdkmath.NewUint(60))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
				},
			},
			expectedPreimage: "BitBadges Transfer Digest v1\n" +
				"42:bb1alice0000000000000000000000000000000000" +
				"42:bb1bob000000000000000000000000000000000000" +
				"1:1" +
				"1:7" +
				"1:1" + "1:1" + "1:2" +
				"1:1" + "3:100" + "3:200",
			expectedDigest: "82a2fe9d447bb677e6c3897c8d6c88ef5deeb549d0c9865592acbc82b62b1e2f",
		},
		{
			name: "V4_Uint64MaxRangeAndAmount",
			from: "Mint",
			to:   "bb1max000000000000000000000000000000000000",
			balances: []*Balance{
				{
					Amount:         maxU64,
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(math.MaxUint64-1), maxU64)},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), maxU64)},
				},
			},
			expectedPreimage: "BitBadges Transfer Digest v1\n" +
				"4:Mint" +
				"42:bb1max000000000000000000000000000000000000" +
				"1:1" +
				"20:18446744073709551615" +
				"1:1" + "20:18446744073709551614" + "20:18446744073709551615" +
				"1:1" + "1:1" + "20:18446744073709551615",
			expectedDigest: "39964a1cd95138a2eb2610124841cd93af7a5487549f2472c2a8a04187fbce67",
		},
	}

	for _, v := range vectors {
		t.Run(v.name, func(t *testing.T) {
			preimage, err := TransferDigestPreimage(v.from, v.to, v.balances)
			require.NoError(t, err)
			require.Equal(t, v.expectedPreimage, preimage)

			digest, err := ComputeTransferDigest(v.from, v.to, v.balances)
			require.NoError(t, err)
			require.NoError(t, ValidateTransferDigest(digest))
			require.Equal(t, v.expectedDigest, digest)

			sum := sha256.Sum256([]byte(v.expectedPreimage))
			require.Equal(t, hex.EncodeToString(sum[:]), digest)
		})
	}
}

func TestETHSignatureChallengeMessageBound(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	v2 := ETHSignatureChallengeMessage("bitbadges-1", "nonce-1", "bb1init", "1", "", "collection", "app-1", "ch-1")
	v3 := ETHSignatureChallengeMessageBound("bitbadges-1", "nonce-1", "bb1init", "1", "", "collection", "app-1", "ch-1", digest)

	require.NotEqual(t, v2, v3)
	require.Equal(
		t,
		"BitBadges ETH Signature Challenge v3\n11:bitbadges-17:nonce-17:bb1init1:10:10:collection5:app-14:ch-164:"+digest,
		v3,
	)

	digest2 := strings.Repeat("cd", 32)
	require.NotEqual(t, v3, ETHSignatureChallengeMessageBound("bitbadges-1", "nonce-1", "bb1init", "1", "", "collection", "app-1", "ch-1", digest2))
}

func TestComputeTransferDigest_V5_LShapeUShapeAndMaxUint64Slabs(t *testing.T) {
	// V5: L-shape 2D canonicalization — order-independent and decomposition-independent
	balA := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
	}
	balB := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))},
	}
	balC := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
		OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
	}

	lDecompositions := []struct {
		name     string
		balances []*Balance
	}{
		{"ABC", []*Balance{balA, balB, balC}},
		{"ACB", []*Balance{balA, balC, balB}},
		{"CBA", []*Balance{balC, balB, balA}},
		{
			"VerticalSplit",
			[]*Balance{
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20))},
				},
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
				},
			},
		},
		{
			"HorizontalSplit",
			[]*Balance{
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
				},
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))},
				},
			},
		},
	}

	expectedV5Preimage := "BitBadges Transfer Digest v1\n" +
		"8:bb1alice" +
		"6:bb1bob" +
		"1:2" +
		"1:5" + "1:1" + "1:1" + "1:1" + "1:1" + "2:11" + "2:20" +
		"1:5" + "1:1" + "1:1" + "1:2" + "1:1" + "1:1" + "2:10"
	const expectedV5Digest = "046242f2d16e87280134b0ccefaba4d14b44cea209a3848458ea4912287c605c"
	sumV5 := sha256.Sum256([]byte(expectedV5Preimage))
	require.Equal(t, expectedV5Digest, hex.EncodeToString(sumV5[:]))

	for _, tc := range lDecompositions {
		t.Run("LShape_"+tc.name, func(t *testing.T) {
			canonical, err := CanonicalizeBalancesForDigest(tc.balances)
			require.NoError(t, err)
			require.Len(t, canonical, 2)
			require.Equal(t, sdkmath.NewUint(5), canonical[0].Amount)
			require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, canonical[0].TokenIds)
			require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))}, canonical[0].OwnershipTimes)
			require.Equal(t, sdkmath.NewUint(5), canonical[1].Amount)
			require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))}, canonical[1].TokenIds)
			require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))}, canonical[1].OwnershipTimes)

			preimage, err := TransferDigestPreimage("bb1alice", "bb1bob", tc.balances)
			require.NoError(t, err)
			require.Equal(t, expectedV5Preimage, preimage)

			digest, err := ComputeTransferDigest("bb1alice", "bb1bob", tc.balances)
			require.NoError(t, err)
			require.Equal(t, expectedV5Digest, digest)
			t.Logf("GOLDEN V5 (%s) => %s", tc.name, digest)
		})
	}

	// U-shape 2D canonicalization: disjoint time bands sharing identical X(Y_k) coalesce into one entry
	uHorizontal := []*Balance{
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(3))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(21), sdkmath.NewUint(30))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(21), sdkmath.NewUint(30))}},
	}
	uVertical := []*Balance{
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(30))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))}},
		{Amount: sdkmath.NewUint(5), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(30))}},
	}
	uCanonH, err := CanonicalizeBalancesForDigest(uHorizontal)
	require.NoError(t, err)
	require.Len(t, uCanonH, 2)
	// len(TokenIds)=1 ([1-3]) sorts before len(TokenIds)=2 ([1-1],[3-3])
	require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(3))}, uCanonH[0].TokenIds)
	require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(11), sdkmath.NewUint(20))}, uCanonH[0].OwnershipTimes)
	require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1)), CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(3))}, uCanonH[1].TokenIds)
	require.Equal(t, []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)), CreateUintRange(sdkmath.NewUint(21), sdkmath.NewUint(30))}, uCanonH[1].OwnershipTimes)

	dUH, err := ComputeTransferDigest("bb1alice", "bb1bob", uHorizontal)
	require.NoError(t, err)
	dUV, err := ComputeTransferDigest("bb1alice", "bb1bob", uVertical)
	require.NoError(t, err)
	require.Equal(t, dUH, dUV)

	// math.MaxUint64 boundary slab test (ensures r.End + 1 never overflows)
	maxU64 := sdkmath.NewUint(math.MaxUint64)
	maxMinus1 := sdkmath.NewUint(math.MaxUint64 - 1)
	maxSlabVertical := []*Balance{
		{Amount: sdkmath.NewUint(9), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), maxU64)}},
		{Amount: sdkmath.NewUint(9), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), maxMinus1)}},
	}
	maxSlabHorizontal := []*Balance{
		{Amount: sdkmath.NewUint(9), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))}, OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), maxMinus1)}},
		{Amount: sdkmath.NewUint(9), TokenIds: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))}, OwnershipTimes: []*UintRange{CreateUintRange(maxU64, maxU64)}},
	}
	dMaxV, err := ComputeTransferDigest("Mint", "bb1bob", maxSlabVertical)
	require.NoError(t, err)
	dMaxH, err := ComputeTransferDigest("Mint", "bb1bob", maxSlabHorizontal)
	require.NoError(t, err)
	require.Equal(t, dMaxV, dMaxH)
}

func TestComputeTransferDigestWithCtx_GasMetering(t *testing.T) {
	balances := []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
		},
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(2), sdkmath.NewUint(2))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20))},
		},
	}

	ctx := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewInfiniteGasMeter())
	require.Equal(t, uint64(0), ctx.GasMeter().GasConsumed())

	meteredDigest, err := ComputeTransferDigestWithCtx(ctx, "bb1alice", "bb1bob", balances)
	require.NoError(t, err)
	require.Greater(t, ctx.GasMeter().GasConsumed(), TransferDigestHashBaseGas)

	pureDigest, err := ComputeTransferDigest("bb1alice", "bb1bob", balances)
	require.NoError(t, err)
	require.Equal(t, pureDigest, meteredDigest)
}

func makeNonOverlappingSlabInput(numTokenIds, numTimeSlabs int) []*Balance {
	tokenRanges := make([]*UintRange, 0, numTokenIds)
	for i := 0; i < numTokenIds; i++ {
		id := sdkmath.NewUint(uint64(i*2 + 1))
		tokenRanges = append(tokenRanges, CreateUintRange(id, id))
	}

	timeRanges := make([]*UintRange, 0, numTimeSlabs)
	for i := 0; i < numTimeSlabs; i++ {
		ts := sdkmath.NewUint(uint64(i*2 + 1))
		timeRanges = append(timeRanges, CreateUintRange(ts, ts))
	}

	maxTime := sdkmath.NewUint(uint64(numTimeSlabs*2 + 10))
	disjointToken := sdkmath.NewUint(1_000_000)

	return []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       tokenRanges,
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), maxTime)},
		},
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(disjointToken, disjointToken)},
			OwnershipTimes: timeRanges,
		},
	}
}

func TestComputeTransferDigestWithCtx_GasScalesWithRanges(t *testing.T) {
	measureSlabGas := func(numTokenIds, numTimeSlabs int) uint64 {
		// Use a gas-metered context without underlying context.Context to isolate slab & hash metering.
		ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := ComputeTransferDigestWithCtx(ctx, "bb1alice", "bb1bob", makeNonOverlappingSlabInput(numTokenIds, numTimeSlabs))
		require.NoError(t, err)
		return ctx.GasMeter().GasConsumed()
	}

	// Scaling TokenIds with fixed OwnershipTimes slabs must scale gas strictly beyond flat per-entry scan cost.
	gasT2 := measureSlabGas(2, 10)
	gasT20 := measureSlabGas(20, 10)
	gasT80 := measureSlabGas(80, 10)
	require.Less(t, gasT2, gasT20)
	require.Less(t, gasT20, gasT80)
	// Confirm per-range copy/sort/format gas dominates over flat 20 gas * (slabs * entries).
	require.Greater(t, gasT80-gasT2, uint64(10_000))

	// Scaling OwnershipTimes slabs with fixed TokenIds must also scale gas strictly.
	gasY2 := measureSlabGas(10, 2)
	gasY10 := measureSlabGas(10, 10)
	gasY30 := measureSlabGas(10, 30)
	require.Less(t, gasY2, gasY10)
	require.Less(t, gasY10, gasY30)
}

func TestComputeTransferDigest_SlabRangeWorkCeiling(t *testing.T) {
	// Moderate input within MaxDigestSlabRangeWork succeeds.
	_, err := ComputeTransferDigest("bb1alice", "bb1bob", makeNonOverlappingSlabInput(20, 20))
	require.NoError(t, err)

	// Excessive slab range expansion (500 TokenIds across ~500 elementary time slabs = ~250k copies > 100k limit)
	// is rejected cleanly before unbounded allocation.
	_, err = ComputeTransferDigest("bb1alice", "bb1bob", makeNonOverlappingSlabInput(500, 250))
	require.Error(t, err)
	require.ErrorContains(t, err, "exceeds maximum allowed")
}
