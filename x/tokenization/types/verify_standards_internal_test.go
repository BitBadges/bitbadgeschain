package types

import (
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

func testBech32Addr(t *testing.T, hrp string, fill byte) string {
	t.Helper()
	bz := make([]byte, 20)
	for i := range bz {
		bz[i] = fill
	}
	addr, err := bech32.ConvertAndEncode(hrp, bz)
	require.NoError(t, err)
	return addr
}

func TestListIdMayIncludeMint_NegationAndCustomLists(t *testing.T) {
	addrA := testBech32Addr(t, "bb", 0x11)
	addrB := testBech32Addr(t, "bb", 0x22)

	cases := []struct {
		id       string
		expected bool
	}{
		{"", false},
		{"None", false},
		{"!All", false},
		{"!(All)", false},
		{"!AllWithMint", false},
		{"!(AllWithMint)", false},
		{"Mint", true},
		{"All", true},
		{"AllWithMint", true},
		{"!None", true},
		{"!(None)", true},
		{"AllWithoutMint", false},
		{"!Mint", false},
		{"!(Mint)", false},
		// Double-negated AllWithout expressions flip back to whitelists.
		{"!AllWithoutMint", true},
		{"!(AllWithoutMint)", true},
		{"AllWithout" + addrA + ":Mint", false},
		{"!AllWithout" + addrA + ":Mint", true},
		{"!(AllWithout" + addrA + ":Mint)", true},
		{"!AllWithout" + addrA, false},
		{"!(AllWithout" + addrA + ")", false},
		{"AllWithout" + addrA, true},
		// Canonical literal addresses and lists.
		{addrA, false},
		{addrA + ":" + addrB, false},
		{"!" + addrA, true},
		{"!(" + addrA + ")", true},
		{addrA + ":Mint", true},
		{"!" + addrA + ":Mint", false},
		{"!(" + addrA + ":Mint)", false},
		// Unresolved / custom stored address lists are treated conservatively.
		{"customStoredList", true},
		{"!customStoredList", true},
		{"!(customStoredList)", true},
		{"AllWithoutCustomList", true},
	}

	for _, tc := range cases {
		require.Equal(t, tc.expected, listIdMayIncludeMint(tc.id), "listIdMayIncludeMint(%q)", tc.id)
	}
}

func TestIsUnspendableBurnAddress_HRPValidation(t *testing.T) {
	zero := make([]byte, 20)
	dead := make([]byte, 20)
	dead[18] = 0xde
	dead[19] = 0xad

	bbZero, err := bech32.ConvertAndEncode("bb", zero)
	require.NoError(t, err)
	bbDead, err := bech32.ConvertAndEncode("bb", dead)
	require.NoError(t, err)
	cosmosZero, err := bech32.ConvertAndEncode("cosmos", zero)
	require.NoError(t, err)
	cosmosDead, err := bech32.ConvertAndEncode("cosmos", dead)
	require.NoError(t, err)
	osmoZero, err := bech32.ConvertAndEncode("osmo", zero)
	require.NoError(t, err)
	osmoDead, err := bech32.ConvertAndEncode("osmo", dead)
	require.NoError(t, err)

	require.True(t, isUnspendableBurnAddress(bbZero))
	require.True(t, isUnspendableBurnAddress(bbDead))
	require.False(t, isUnspendableBurnAddress(cosmosZero))
	require.False(t, isUnspendableBurnAddress(cosmosDead))
	require.False(t, isUnspendableBurnAddress(osmoZero))
	require.False(t, isUnspendableBurnAddress(osmoDead))
	require.False(t, isUnspendableBurnAddress(testBech32Addr(t, "bb", 0x01)))
}

func TestIsConcreteAddressListId_RejectsBlacklists(t *testing.T) {
	addrA := testBech32Addr(t, "bb", 0x11)
	addrB := testBech32Addr(t, "bb", 0x22)

	require.True(t, isConcreteAddressListId(addrA))
	require.True(t, isConcreteAddressListId(addrA+":"+addrB))
	require.True(t, isConcreteAddressListId("managersList"))

	for _, nonConcrete := range []string{
		"",
		"All",
		"AllWithMint",
		"AllWithoutMint",
		"None",
		"Mint",
		"Total",
		"!Mint",
		"!(Mint)",
		"!" + addrA,
		"!(" + addrA + ")",
		"AllWithout" + addrA,
		"AllWithout" + addrA + ":Mint",
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"!customList",
		addrA + ":Mint",
	} {
		require.False(t, isConcreteAddressListId(nonConcrete), "isConcreteAddressListId(%q)", nonConcrete)
	}
}

func TestIsCollectionApprovalsFullyFrozen_FirstMatchEdgeCases(t *testing.T) {
	full := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	addrA := testBech32Addr(t, "bb", 0x33)

	makeRule := func(from string, permit bool) *CollectionApprovalPermission {
		r := &CollectionApprovalPermission{
			FromListId:        from,
			ToListId:          "All",
			InitiatedByListId: "All",
			ApprovalId:        "All",
			TransferTimes:     full,
			TokenIds:          full,
			OwnershipTimes:    full,
		}
		if permit {
			r.PermanentlyPermittedTimes = full
		} else {
			r.PermanentlyForbiddenTimes = full
		}
		return r
	}

	// Permitting rule for !AllWithout<addr>:Mint before Mint is frozen must NOT be skipped.
	colNegated := &TokenCollection{
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{
				makeRule("AllWithoutMint", false),
				makeRule("!AllWithout"+addrA+":Mint", true),
				makeRule("Mint", false),
			},
		},
	}
	require.False(t, isCollectionApprovalsFullyFrozen(colNegated))

	// Permitting rule for !AllWithoutMint before Mint is frozen must NOT be skipped.
	colDoubleNegMint := &TokenCollection{
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{
				makeRule("AllWithoutMint", false),
				makeRule("!AllWithoutMint", true),
				makeRule("Mint", false),
			},
		},
	}
	require.False(t, isCollectionApprovalsFullyFrozen(colDoubleNegMint))

	// Permitting rule for custom stored list ID before Mint is frozen must NOT be skipped.
	colCustom := &TokenCollection{
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{
				makeRule("AllWithoutMint", false),
				makeRule("customMintList", true),
				makeRule("Mint", false),
			},
		},
	}
	require.False(t, isCollectionApprovalsFullyFrozen(colCustom))

	// Permitting rule for custom stored list ID before post-mint is frozen must NOT be skipped.
	colCustomPostMint := &TokenCollection{
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{
				makeRule("Mint", false),
				makeRule("customPostMintList", true),
				makeRule("AllWithoutMint", false),
			},
		},
	}
	require.False(t, isCollectionApprovalsFullyFrozen(colCustomPostMint))

	// Permitting rule for a single canonical non-Mint address AFTER post-mint is already
	// frozen is shadowed by the earlier AllWithoutMint forbid rule.
	colShadowed := &TokenCollection{
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{
				makeRule("AllWithoutMint", false),
				makeRule(addrA, true),
				makeRule("Mint", false),
			},
		},
	}
	require.True(t, isCollectionApprovalsFullyFrozen(colShadowed))
}

func TestHasEqualPairedStartBalances(t *testing.T) {
	full := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	one := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	two := []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}
	both := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}

	// Combined {1, 2} range with positive amount passes.
	require.True(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(1), TokenIds: both, OwnershipTimes: full},
	}))

	// Separate entries for token ID 1 and 2 with equal amounts and matching ownership times pass.
	require.True(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(5), TokenIds: one, OwnershipTimes: full},
		{Amount: sdkmath.NewUint(5), TokenIds: two, OwnershipTimes: full},
	}))

	// Unequal amounts fail.
	require.False(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(5), TokenIds: one, OwnershipTimes: full},
		{Amount: sdkmath.NewUint(4), TokenIds: two, OwnershipTimes: full},
	}))

	// Mismatched ownership times between token 1 and 2 fail.
	require.False(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(1), TokenIds: one, OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}}},
		{Amount: sdkmath.NewUint(1), TokenIds: two, OwnershipTimes: full},
	}))

	// Token ID outside {1, 2} fails.
	require.False(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(1), TokenIds: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(3)}}, OwnershipTimes: full},
	}))

	// Zero amount or empty slice fails.
	require.False(t, hasEqualPairedStartBalances(nil))
	require.False(t, hasEqualPairedStartBalances([]*Balance{
		{Amount: sdkmath.NewUint(0), TokenIds: both, OwnershipTimes: full},
	}))
}

func TestIsSingleUnitMintApproval(t *testing.T) {
	full := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	one := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	colNoCustom := &TokenCollection{
		Invariants: &CollectionInvariants{NoCustomOwnershipTimes: true},
	}

	// ManualBalances fixing 1 unit of token 1 passes; amount 2 fails.
	manualOne := &CollectionApproval{
		ApprovalCriteria: &ApprovalCriteria{
			PredeterminedBalances: &PredeterminedBalances{
				ManualBalances: []*ManualBalances{{
					Balances: []*Balance{{Amount: sdkmath.NewUint(1), TokenIds: one, OwnershipTimes: full}},
				}},
			},
		},
	}
	require.True(t, isSingleUnitMintApproval(colNoCustom, manualOne))

	manualTwo := &CollectionApproval{
		ApprovalCriteria: &ApprovalCriteria{
			PredeterminedBalances: &PredeterminedBalances{
				ManualBalances: []*ManualBalances{{
					Balances: []*Balance{{Amount: sdkmath.NewUint(2), TokenIds: one, OwnershipTimes: full}},
				}},
			},
		},
	}
	require.False(t, isSingleUnitMintApproval(colNoCustom, manualTwo))

	// IncrementedBalances with AllowOverrideWithAnyValidToken or IncrementTokenIdsBy > 0 fails.
	incOverride := &CollectionApproval{
		ApprovalCriteria: &ApprovalCriteria{
			PredeterminedBalances: &PredeterminedBalances{
				IncrementedBalances: &IncrementedBalances{
					AllowOverrideWithAnyValidToken: true,
					StartBalances:                  []*Balance{{Amount: sdkmath.NewUint(1), TokenIds: one, OwnershipTimes: full}},
				},
			},
		},
	}
	require.False(t, isSingleUnitMintApproval(colNoCustom, incOverride))

	incShift := &CollectionApproval{
		ApprovalCriteria: &ApprovalCriteria{
			PredeterminedBalances: &PredeterminedBalances{
				IncrementedBalances: &IncrementedBalances{
					IncrementTokenIdsBy: sdkmath.NewUint(1),
					StartBalances:       []*Balance{{Amount: sdkmath.NewUint(1), TokenIds: one, OwnershipTimes: full}},
				},
			},
		},
	}
	require.False(t, isSingleUnitMintApproval(colNoCustom, incShift))
}
