package types

import (
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/testutil/sample"
)

func fullTestRanges() []*UintRange {
	return []*UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(math.MaxUint64),
	}}
}

func oneTestRange() []*UintRange {
	return []*UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(1),
	}}
}

func testBackedPathAddObject(denom string) *CosmosCoinBackedPathAddObject {
	return &CosmosCoinBackedPathAddObject{
		Conversion: &Conversion{
			SideA: &ConversionSideAWithDenom{
				Amount: sdkmath.NewUint(1),
				Denom:  denom,
			},
			SideB: []*Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       oneTestRange(),
				OwnershipTimes: fullTestRanges(),
			}},
		},
	}
}

func testApprovalWithFromList(approvalID, fromListID string) *CollectionApproval {
	return &CollectionApproval{
		ApprovalId:        approvalID,
		FromListId:        fromListID,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TokenIds:          oneTestRange(),
		TransferTimes:     fullTestRanges(),
		OwnershipTimes:    fullTestRanges(),
		ApprovalCriteria:  &ApprovalCriteria{},
		Version:           sdkmath.ZeroUint(),
	}
}

func TestStaticListIdIncludesMint(t *testing.T) {
	addr1 := sample.AccAddress()
	addr2 := sample.AccAddress()

	tests := []struct {
		name         string
		listID       string
		includesMint bool
		known        bool
	}{
		// Statically includes Mint
		{name: "exact Mint", listID: MintAddress, includesMint: true, known: true},
		{name: "All", listID: "All", includesMint: true, known: true},
		{name: "AllWithMint", listID: "AllWithMint", includesMint: true, known: true},
		{name: "negated None", listID: "!None", includesMint: true, known: true},
		{name: "parenthesized negated None", listID: "!(None)", includesMint: true, known: true},
		{name: "colon list starting with Mint", listID: MintAddress + ":" + addr1, includesMint: true, known: true},
		{name: "colon list ending with Mint", listID: addr1 + ":" + MintAddress, includesMint: true, known: true},
		{name: "negated single address", listID: "!" + addr1, includesMint: true, known: true},
		{name: "parenthesized negated single address", listID: "!(" + addr1 + ")", includesMint: true, known: true},
		{name: "negated colon address pair", listID: "!" + addr1 + ":" + addr2, includesMint: true, known: true},
		{name: "parenthesized negated colon address pair", listID: "!(" + addr1 + ":" + addr2 + ")", includesMint: true, known: true},
		{name: "AllWithout user address", listID: "AllWithout" + addr1, includesMint: true, known: true},
		{name: "AllWithout user address pair", listID: "AllWithout" + addr1 + ":" + addr2, includesMint: true, known: true},
		{name: "negated AllWithoutMint", listID: "!AllWithoutMint", includesMint: true, known: true},
		{name: "parenthesized negated AllWithoutMint", listID: "!(AllWithoutMint)", includesMint: true, known: true},
		{name: "negated AllWithoutMint with address", listID: "!AllWithoutMint:" + addr1, includesMint: true, known: true},
		{name: "parenthesized negated AllWithoutMint with address", listID: "!(AllWithoutMint:" + addr1 + ")", includesMint: true, known: true},

		// Statically excludes Mint
		{name: "AllWithoutMint", listID: "AllWithoutMint", includesMint: false, known: true},
		{name: "AllWithoutMint with address", listID: "AllWithoutMint:" + addr1, includesMint: false, known: true},
		{name: "negated Mint", listID: "!Mint", includesMint: false, known: true},
		{name: "parenthesized negated Mint", listID: "!(Mint)", includesMint: false, known: true},
		{name: "negated colon list containing Mint", listID: "!Mint:" + addr1, includesMint: false, known: true},
		{name: "parenthesized negated colon list containing Mint", listID: "!(Mint:" + addr1 + ")", includesMint: false, known: true},
		{name: "None", listID: "None", includesMint: false, known: true},
		{name: "negated All", listID: "!All", includesMint: false, known: true},
		{name: "parenthesized negated All", listID: "!(All)", includesMint: false, known: true},
		{name: "negated AllWithMint", listID: "!AllWithMint", includesMint: false, known: true},
		{name: "parenthesized negated AllWithMint", listID: "!(AllWithMint)", includesMint: false, known: true},
		{name: "single concrete address", listID: addr1, includesMint: false, known: true},
		{name: "multiple concrete addresses", listID: addr1 + ":" + addr2, includesMint: false, known: true},
		{name: "negated AllWithout user address", listID: "!AllWithout" + addr1, includesMint: false, known: true},
		{name: "parenthesized negated AllWithout user address", listID: "!(AllWithout" + addr1 + ")", includesMint: false, known: true},

		// Unknown / custom stored list IDs (deferred to keeper store lookup)
		{name: "custom list id", listID: "myCustomList", includesMint: false, known: false},
		{name: "negated custom list id", listID: "!myCustomList", includesMint: false, known: false},
		{name: "parenthesized negated custom list id", listID: "!(myCustomList)", includesMint: false, known: false},
		{name: "bare AllWithout", listID: "AllWithout", includesMint: false, known: false},
		{name: "empty", listID: "", includesMint: false, known: false},
		{name: "empty parenthesized negation", listID: "!()", includesMint: false, known: false},
		{name: "malformed colon list with Mint", listID: "Mint:notanaddress", includesMint: false, known: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			includesMint, known := StaticListIdIncludesMint(tc.listID)
			require.Equal(t, tc.known, known, "known mismatch for %q", tc.listID)
			require.Equal(t, tc.includesMint, includesMint, "includesMint mismatch for %q", tc.listID)
		})
	}
}

func TestValidateCollectionApprovalsWithInvariants_BackedPathRejectsMint(t *testing.T) {
	addr := sample.AccAddress()
	backedCol := &TokenCollection{
		Invariants: &CollectionInvariants{
			CosmosCoinBackedPath: &CosmosCoinBackedPath{
				Address:    sample.AccAddress(),
				Conversion: testBackedPathAddObject("ibc/backedtest").Conversion,
			},
		},
	}

	rejectedFromLists := []string{
		MintAddress,
		"All",
		"AllWithMint",
		"!None",
		"!(None)",
		MintAddress + ":" + addr,
		addr + ":" + MintAddress,
		"!" + addr,
		"!(" + addr + ")",
		"AllWithout" + addr,
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"!AllWithoutMint:" + addr,
		"!(AllWithoutMint:" + addr + ")",
	}

	for _, fromListID := range rejectedFromLists {
		err := ValidateCollectionApprovalsWithInvariants(
			sdk.Context{},
			[]*CollectionApproval{testApprovalWithFromList("a1", fromListID)},
			false,
			backedCol,
		)
		require.Error(t, err, "expected Mint-capable FromListId %q to be rejected on backed collection", fromListID)
		require.Contains(t, err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")
	}

	allowedFromLists := []string{
		"AllWithoutMint",
		"!Mint",
		"!(Mint)",
		"AllWithoutMint:" + addr,
		"!Mint:" + addr,
		"None",
		"!All",
		"!(All)",
		"!AllWithMint",
		addr,
		"myCustomStoredList",
	}

	for _, fromListID := range allowedFromLists {
		err := ValidateCollectionApprovalsWithInvariants(
			sdk.Context{},
			[]*CollectionApproval{testApprovalWithFromList("a1", fromListID)},
			false,
			backedCol,
		)
		require.NoError(t, err, "expected FromListId %q to pass stateless validation on backed collection", fromListID)
	}

	// Non-backed collections must continue allowing Mint-capable FromListIds.
	nonBackedCol := &TokenCollection{
		Invariants: &CollectionInvariants{},
	}
	for _, fromListID := range []string{MintAddress, "All", "AllWithMint", "!" + addr} {
		err := ValidateCollectionApprovalsWithInvariants(
			sdk.Context{},
			[]*CollectionApproval{testApprovalWithFromList("a1", fromListID)},
			false,
			nonBackedCol,
		)
		require.NoError(t, err, "non-backed collection should allow FromListId %q", fromListID)
	}
}

func TestMsgCreateCollection_ValidateBasic_BackedPathRejectsMintAndDefaultBalances(t *testing.T) {
	creator := sample.AccAddress()
	other := sample.AccAddress()

	rejectedFromLists := []string{
		MintAddress,
		"All",
		"AllWithMint",
		"!None",
		"!(None)",
		MintAddress + ":" + other,
		"!" + other,
		"!(" + other + ")",
		"AllWithout" + other,
		"!AllWithoutMint",
		"!(AllWithoutMint)",
	}

	for _, fromListID := range rejectedFromLists {
		msg := &MsgCreateCollection{
			Creator: creator,
			Invariants: &InvariantsAddObject{
				CosmosCoinBackedPath: testBackedPathAddObject("ibc/createbasic"),
			},
			CollectionApprovals: []*CollectionApproval{
				testApprovalWithFromList("bad-mint", fromListID),
			},
		}
		err := msg.ValidateBasic()
		require.Error(t, err, "MsgCreateCollection.ValidateBasic should reject FromListId %q", fromListID)
		require.Contains(t, err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")
	}

	// Non-empty DefaultBalances.Balances must also be rejected at ValidateBasic time.
	msgWithDefaultBals := &MsgCreateCollection{
		Creator: creator,
		Invariants: &InvariantsAddObject{
			CosmosCoinBackedPath: testBackedPathAddObject("ibc/createbasic"),
		},
		DefaultBalances: &UserBalanceStore{
			Balances: []*Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       oneTestRange(),
				OwnershipTimes: fullTestRanges(),
			}},
		},
	}
	err := msgWithDefaultBals.ValidateBasic()
	require.Error(t, err)
	require.Contains(t, err.Error(), "DefaultBalances.Balances must be empty")

	// Valid backed collection with non-Mint FromListId passes ValidateBasic.
	validMsg := &MsgCreateCollection{
		Creator: creator,
		Invariants: &InvariantsAddObject{
			CosmosCoinBackedPath: testBackedPathAddObject("ibc/createbasic"),
		},
		CollectionApprovals: []*CollectionApproval{
			testApprovalWithFromList("ok-1", "AllWithoutMint"),
			testApprovalWithFromList("ok-2", other),
		},
	}
	require.NoError(t, validMsg.ValidateBasic())
}

func TestMsgUniversalUpdateCollection_ValidateBasic_BackedPathRejectsMint(t *testing.T) {
	creator := sample.AccAddress()
	other := sample.AccAddress()

	for _, fromListID := range []string{MintAddress, "All", "AllWithMint", "!None", "!" + other, "AllWithout" + other, "!AllWithoutMint"} {
		msg := &MsgUniversalUpdateCollection{
			Creator:                   creator,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateCollectionApprovals: true,
			Invariants: &InvariantsAddObject{
				CosmosCoinBackedPath: testBackedPathAddObject("ibc/univbasic"),
			},
			CollectionApprovals: []*CollectionApproval{
				testApprovalWithFromList("bad-mint", fromListID),
			},
		}
		err := msg.ValidateBasic()
		require.Error(t, err, "MsgUniversalUpdateCollection.ValidateBasic should reject FromListId %q", fromListID)
		require.Contains(t, err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")
	}

	validMsg := &MsgUniversalUpdateCollection{
		Creator:                   creator,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateCollectionApprovals: true,
		Invariants: &InvariantsAddObject{
			CosmosCoinBackedPath: testBackedPathAddObject("ibc/univbasic"),
		},
		CollectionApprovals: []*CollectionApproval{
			testApprovalWithFromList("ok-1", "AllWithoutMint"),
		},
	}
	require.NoError(t, validMsg.ValidateBasic())
}
