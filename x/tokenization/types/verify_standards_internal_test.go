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
