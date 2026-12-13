package types_test

import (
	"math"
	"sort"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func fullRanges() []*types.UintRange {
	return []*types.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(math.MaxUint64),
	}}
}

func fullFrozenAllPermissions() *types.CollectionPermissions {
	return &types.CollectionPermissions{
		CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
			{
				FromListId:                "All",
				ToListId:                  "All",
				InitiatedByListId:         "All",
				ApprovalId:                "All",
				TransferTimes:             fullRanges(),
				TokenIds:                  fullRanges(),
				OwnershipTimes:            fullRanges(),
				PermanentlyPermittedTimes: []*types.UintRange{},
				PermanentlyForbiddenTimes: fullRanges(),
			},
		},
	}
}

func fullFrozenPostMintPermissions() *types.CollectionPermissions {
	return &types.CollectionPermissions{
		CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
			{
				FromListId:                "AllWithoutMint",
				ToListId:                  "AllWithoutMint",
				InitiatedByListId:         "AllWithoutMint",
				ApprovalId:                "All",
				TransferTimes:             fullRanges(),
				TokenIds:                  fullRanges(),
				OwnershipTimes:            fullRanges(),
				PermanentlyPermittedTimes: []*types.UintRange{},
				PermanentlyForbiddenTimes: fullRanges(),
			},
		},
	}
}

func mustBech32BurnAddr(t *testing.T, bz []byte) string {
	t.Helper()
	addr, err := bech32.ConvertAndEncode("bb", bz)
	require.NoError(t, err)
	return addr
}

func validBackedPath(backingAddr string) *types.CosmosCoinBackedPath {
	return &types.CosmosCoinBackedPath{
		Address: backingAddr,
		Conversion: &types.Conversion{
			SideA: &types.ConversionSideAWithDenom{
				Amount: sdkmath.NewUint(100),
				Denom:  "ubadge",
			},
			SideB: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					OwnershipTimes: fullRanges(),
				},
			},
		},
	}
}

func hasViolationCode(violations []types.StandardViolation, code string) bool {
	for _, v := range violations {
		if v.Code == code {
			return true
		}
	}
	return false
}

func TestCanonicalVerifiableStandardsSortedAndComplete(t *testing.T) {
	require.Len(t, types.CanonicalVerifiableStandards, 12)
	require.True(t, sort.StringsAreSorted(types.CanonicalVerifiableStandards))

	expected := []string{
		"Address List",
		"Agent Wallet",
		"Bounty",
		"Crowdfund",
		"Fungible Tokens",
		"NFTs",
		"Non-Transferable",
		"PaymentRequestV2",
		"Smart Token",
		"Spendable Credit",
		"Subscriptions",
		"Vault",
	}
	require.Equal(t, expected, types.CanonicalVerifiableStandards)
}

func TestVerifyStandard_UnknownStandard(t *testing.T) {
	c := &types.TokenCollection{}
	v := types.VerifyStandard(c, "NonExistentStandard")
	require.Len(t, v, 1)
	require.Equal(t, "UNKNOWN_STANDARD", v[0].Code)
}

// ---------------------------------------------------------------------------
// 1. Address List
// ---------------------------------------------------------------------------
func TestVerifyStandard_AddressList(t *testing.T) {
	valid := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "whitelist-mint",
				FromListId:        "Mint",
				ToListId:          "vipHoldersList",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardAddressList))

	// Spoof: open collection using only wildcard list IDs.
	spoofWildcards := &types.TokenCollection{
		Standards:     []string{types.StandardAddressList},
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "open-p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v := types.VerifyStandard(spoofWildcards, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_NO_SCOPED_APPROVAL"))
	require.NotContains(t, types.VerifyAllStandards(spoofWildcards), types.StandardAddressList)

	// Spoof: missing validTokenIds.
	spoofNoIds := &types.TokenCollection{
		CollectionApprovals: valid.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofNoIds, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_NO_VALID_TOKEN_IDS"))
}

// ---------------------------------------------------------------------------
// 2. Agent Wallet
// ---------------------------------------------------------------------------
func TestVerifyStandard_AgentWallet(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 500)
	validEscrow := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			NoForcefulPostMintTransfers: true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "agent-spend",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "agentList",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              "bb1merchant",
							Coins:                           []*sdk.Coin{&coin},
							OverrideFromWithApproverAddress: true,
						},
					},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validEscrow, types.StandardAgentWallet))

	// Valid backed-path agent wallet with finite transfer window & frozen approvals.
	backingAddr := "bb1backingagentaddr"
	validBacked := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath: validBackedPath(backingAddr),
		},
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "agent-withdraw",
				FromListId:        "AllWithoutMint",
				ToListId:          backingAddr,
				InitiatedByListId: "agentList",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(2000)}},
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validBacked, types.StandardAgentWallet))

	// Spoof: unbounded agent spending approval (unlimited transfers & infinite window).
	spoofUnbounded := &types.TokenCollection{
		Standards: []string{types.StandardAgentWallet},
		Invariants: &types.CollectionInvariants{
			NoForcefulPostMintTransfers: true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "agent-unbounded",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "agentList",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              "bb1merchant",
							Coins:                           []*sdk.Coin{&coin},
							OverrideFromWithApproverAddress: true,
						},
					},
				},
			},
		},
	}
	v := types.VerifyStandard(spoofUnbounded, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNBOUNDED_SPENDING"))
	require.NotContains(t, types.VerifyAllStandards(spoofUnbounded), types.StandardAgentWallet)

	// Spoof: missing funding source and unprotected terms.
	spoofNoFunding := &types.TokenCollection{
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v = types.VerifyStandard(spoofNoFunding, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_MISSING_FUNDING_SOURCE"))
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNPROTECTED_TERMS"))
}

// ---------------------------------------------------------------------------
// 3. Bounty
// ---------------------------------------------------------------------------
func TestVerifyStandard_Bounty(t *testing.T) {
	payout := sdk.NewInt64Coin("ubadge", 10000)
	makeBounty := func(tracker1, tracker2 string, reset *types.ResetTimeIntervals, frozen bool) *types.TokenCollection {
		var perms *types.CollectionPermissions
		if frozen {
			perms = fullFrozenAllPermissions()
		}
		return &types.TokenCollection{
			CollectionPermissions: perms,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "fulfill",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "judgeList",
					TransferTimes:     fullRanges(),
					TokenIds:          fullRanges(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(1),
							AmountTrackerId:        tracker1,
							ResetTimeIntervals:     reset,
						},
						CoinTransfers: []*types.CoinTransfer{
							{
								To:                              "bb1winner",
								Coins:                           []*sdk.Coin{&payout},
								OverrideFromWithApproverAddress: true,
							},
						},
					},
				},
				{
					ApprovalId:        "refund",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "sponsorList",
					TransferTimes:     fullRanges(),
					TokenIds:          fullRanges(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(1),
							AmountTrackerId:        tracker2,
							ResetTimeIntervals:     reset,
						},
						CoinTransfers: []*types.CoinTransfer{
							{
								To:                              "bb1sponsor",
								Coins:                           []*sdk.Coin{&payout},
								OverrideFromWithApproverAddress: true,
							},
						},
					},
				},
			},
		}
	}

	require.Empty(t, types.VerifyStandard(makeBounty("bounty-latch", "bounty-latch", nil, true), types.StandardBounty))

	// Spoof 1: separate tracker IDs (fulfill + refund double-spend).
	v := types.VerifyStandard(makeBounty("latch-a", "latch-b", nil, true), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// Spoof 2: resetting ResetTimeIntervals on latch.
	reset := &types.ResetTimeIntervals{
		StartTime:      sdkmath.NewUint(1),
		IntervalLength: sdkmath.NewUint(86400000),
	}
	v = types.VerifyStandard(makeBounty("bounty-latch", "bounty-latch", reset, true), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_RESETTING_LATCH"))
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// Spoof 3: unfrozen approvals.
	v = types.VerifyStandard(makeBounty("bounty-latch", "bounty-latch", nil, false), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_UNFROZEN_APPROVALS"))

	// Spoof 4: missing escrow payout.
	noPayout := makeBounty("bounty-latch", "bounty-latch", nil, true)
	noPayout.CollectionApprovals[0].ApprovalCriteria.CoinTransfers = nil
	noPayout.CollectionApprovals[1].ApprovalCriteria.CoinTransfers = nil
	v = types.VerifyStandard(noPayout, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_ESCROW_PAYOUT"))
}

// ---------------------------------------------------------------------------
// 4. Crowdfund
// ---------------------------------------------------------------------------
func TestVerifyStandard_Crowdfund(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 100)
	valid := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "contribute",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(5000)}},
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{
						{
							To:    "bb1escrow",
							Coins: []*sdk.Coin{&coin},
						},
					},
				},
			},
			{
				ApprovalId:        "release",
				FromListId:        "AllWithoutMint",
				ToListId:          "bb1escrow",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              "bb1creator",
							Coins:                           []*sdk.Coin{&coin},
							OverrideFromWithApproverAddress: true,
						},
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardCrowdfund))

	// Spoof: infinite contribution window.
	spoofInfinite := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "contribute",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1escrow", Coins: []*sdk.Coin{&coin}}},
				},
			},
			valid.CollectionApprovals[1],
		},
	}
	v := types.VerifyStandard(spoofInfinite, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_INFINITE_WINDOW"))

	// Spoof: missing release/refund branch.
	spoofNoRelease := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals:   []*types.CollectionApproval{valid.CollectionApprovals[0]},
	}
	v = types.VerifyStandard(spoofNoRelease, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_MISSING_RELEASE_OR_REFUND"))
}

// ---------------------------------------------------------------------------
// 5. Fungible Tokens
// ---------------------------------------------------------------------------
func TestVerifyStandard_FungibleTokens(t *testing.T) {
	validUnlimited := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(0),
		},
	}
	require.Empty(t, types.VerifyStandard(validUnlimited, types.StandardFungibleTokens))

	validCapped := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1_000_000),
		},
	}
	require.Empty(t, types.VerifyStandard(validCapped, types.StandardFungibleTokens))

	// Spoof: maxSupplyPerId == 1 (NFT, not fungible).
	spoofNFT := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1),
		},
	}
	v := types.VerifyStandard(spoofNFT, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_MAX_SUPPLY_IS_ONE"))

	// Spoof: multi-ID range.
	spoofMultiId := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
		},
	}
	v = types.VerifyStandard(spoofMultiId, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_NOT_SINGLE_TOKEN_ID"))

	// Spoof: custom ownership times enabled.
	spoofCustomTimes := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: false,
		},
	}
	v = types.VerifyStandard(spoofCustomTimes, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_CUSTOM_OWNERSHIP_TIMES_ENABLED"))
}

// ---------------------------------------------------------------------------
// 6. NFTs
// ---------------------------------------------------------------------------
func TestVerifyStandard_NFTs(t *testing.T) {
	valid := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardNFTs))

	// Spoof: maxSupplyPerId == 0 or > 1.
	for _, supply := range []uint64{0, 2, 100} {
		spoof := &types.TokenCollection{
			ValidTokenIds: valid.ValidTokenIds,
			Invariants: &types.CollectionInvariants{
				MaxSupplyPerId:         sdkmath.NewUint(supply),
				NoCustomOwnershipTimes: true,
			},
		}
		v := types.VerifyStandard(spoof, types.StandardNFTs)
		require.True(t, hasViolationCode(v, "NFTS_INVALID_MAX_SUPPLY"))
	}

	// Spoof: custom ownership times enabled.
	spoofCustomTimes := &types.TokenCollection{
		ValidTokenIds: valid.ValidTokenIds,
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: false,
		},
	}
	v := types.VerifyStandard(spoofCustomTimes, types.StandardNFTs)
	require.True(t, hasViolationCode(v, "NFTS_CUSTOM_OWNERSHIP_TIMES_ENABLED"))
}

// ---------------------------------------------------------------------------
// 7. Non-Transferable
// ---------------------------------------------------------------------------
func TestVerifyStandard_NonTransferable(t *testing.T) {
	zeroBurn := mustBech32BurnAddr(t, make([]byte, 20))
	deadBytes := make([]byte, 20)
	deadBytes[18] = 0xde
	deadBytes[19] = 0xad
	deadBurn := mustBech32BurnAddr(t, deadBytes)

	validMintOnly := &types.TokenCollection{
		CollectionPermissions: fullFrozenPostMintPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint-only",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validMintOnly, types.StandardNonTransferable))

	// Valid: Mint + holder-initiated burn to zero/dead burn address.
	for _, burnAddr := range []string{zeroBurn, deadBurn} {
		validWithBurn := &types.TokenCollection{
			CollectionPermissions: fullFrozenPostMintPermissions(),
			CollectionApprovals: []*types.CollectionApproval{
				validMintOnly.CollectionApprovals[0],
				{
					ApprovalId:        "holder-burn",
					FromListId:        "AllWithoutMint",
					ToListId:          burnAddr,
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRanges(),
					TokenIds:          fullRanges(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						RequireFromEqualsInitiatedBy: true,
					},
				},
			},
		}
		require.Empty(t, types.VerifyStandard(validWithBurn, types.StandardNonTransferable))
	}

	// Valid: Mint updates still allowed at index 0, post-mint updates permanently frozen at index 1.
	validMintMutablePostMintFrozen := &types.TokenCollection{
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
				{
					FromListId:                "Mint",
					ToListId:                  "All",
					InitiatedByListId:         "All",
					ApprovalId:                "All",
					TransferTimes:             fullRanges(),
					TokenIds:                  fullRanges(),
					OwnershipTimes:            fullRanges(),
					PermanentlyPermittedTimes: fullRanges(),
				},
				fullFrozenPostMintPermissions().CanUpdateCollectionApprovals[0],
			},
		},
		CollectionApprovals: validMintOnly.CollectionApprovals,
	}
	require.Empty(t, types.VerifyStandard(validMintMutablePostMintFrozen, types.StandardNonTransferable))

	// Spoof 1: unfrozen canUpdateCollectionApprovals.
	spoofUnfrozen := &types.TokenCollection{
		Standards:             []string{types.StandardNonTransferable},
		CollectionPermissions: &types.CollectionPermissions{},
		CollectionApprovals:   validMintOnly.CollectionApprovals,
	}
	v := types.VerifyStandard(spoofUnfrozen, types.StandardNonTransferable)
	require.True(t, hasViolationCode(v, "NON_TRANSFERABLE_UNFROZEN_APPROVALS"))
	require.NotContains(t, types.VerifyAllStandards(spoofUnfrozen), types.StandardNonTransferable)

	// Spoof 2: active peer-to-peer post-mint approval.
	spoofP2P := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v = types.VerifyStandard(spoofP2P, types.StandardNonTransferable)
	require.True(t, hasViolationCode(v, "NON_TRANSFERABLE_POST_MINT_APPROVAL"))

	// Spoof 3: forceful burn (overridesFromOutgoingApprovals == true) must be rejected.
	spoofForcefulBurn := &types.TokenCollection{
		CollectionPermissions: fullFrozenPostMintPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "force-burn",
				FromListId:        "AllWithoutMint",
				ToListId:          zeroBurn,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					RequireFromEqualsInitiatedBy:   true,
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
	}
	v = types.VerifyStandard(spoofForcefulBurn, types.StandardNonTransferable)
	require.True(t, hasViolationCode(v, "NON_TRANSFERABLE_POST_MINT_APPROVAL"))

	// Spoof 4: first-match hole (earlier rule permits post-mint updates before blanket forbid).
	spoofFirstMatchHole := &types.TokenCollection{
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
				{
					FromListId:                "AllWithoutMint",
					ToListId:                  "AllWithoutMint",
					InitiatedByListId:         "AllWithoutMint",
					ApprovalId:                "backdoor",
					TransferTimes:             fullRanges(),
					TokenIds:                  fullRanges(),
					OwnershipTimes:            fullRanges(),
					PermanentlyPermittedTimes: fullRanges(),
				},
				fullFrozenPostMintPermissions().CanUpdateCollectionApprovals[0],
			},
		},
		CollectionApprovals: validMintOnly.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofFirstMatchHole, types.StandardNonTransferable)
	require.True(t, hasViolationCode(v, "NON_TRANSFERABLE_UNFROZEN_APPROVALS"))
}

// ---------------------------------------------------------------------------
// 8. PaymentRequestV2
// ---------------------------------------------------------------------------
func TestVerifyStandard_PaymentRequestV2(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 2500)

	// Valid 1: single-use via OverallMaxNumTransfers == 1.
	validSingleUse := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "invoice-pay",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validSingleUse, types.StandardPaymentRequestV2))

	// Valid 2: single-use via AutoDeletionOptions.AfterOneUse.
	validAfterOneUse := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "invoice-autodelete",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers:       []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validAfterOneUse, types.StandardPaymentRequestV2))

	// Valid 3: partial payments with cumulative ApprovalAmounts cap (ADR-approval-ergonomics.md).
	validPartialPay := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "invoice-partial",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							AllowAmountScaling:   true,
							MaxScalingMultiplier: sdkmath.NewUint(10),
						},
					},
					ApprovalAmounts: &types.ApprovalAmounts{
						OverallApprovalAmount: sdkmath.NewUint(100),
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validPartialPay, types.StandardPaymentRequestV2))

	// Spoof 1: unlimited repeatable invoice.
	spoofUnlimited := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "invoice-unlimited",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
				},
			},
		},
	}
	v := types.VerifyStandard(spoofUnlimited, types.StandardPaymentRequestV2)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_UNBOUNDED_PAYMENT"))

	// Spoof 2: resetting ResetTimeIntervals on single-use latch.
	spoofResetting := &types.TokenCollection{
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "invoice-resetting",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						ResetTimeIntervals: &types.ResetTimeIntervals{
							StartTime:      sdkmath.NewUint(1),
							IntervalLength: sdkmath.NewUint(60000),
						},
					},
				},
			},
		},
	}
	v = types.VerifyStandard(spoofResetting, types.StandardPaymentRequestV2)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_RESETTING_CAP"))

	// Spoof 3: unfrozen invoice terms.
	spoofUnfrozen := &types.TokenCollection{
		CollectionPermissions: &types.CollectionPermissions{},
		CollectionApprovals:   validSingleUse.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofUnfrozen, types.StandardPaymentRequestV2)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_UNFROZEN_APPROVALS"))
}

// ---------------------------------------------------------------------------
// 9. Smart Token
// ---------------------------------------------------------------------------
func TestVerifyStandard_SmartToken(t *testing.T) {
	backingAddr := "bb1smarttokenbacking"
	valid := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath: validBackedPath(backingAddr),
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "backed-mint",
				FromListId:        backingAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardSmartToken))

	// Spoof 1: missing cosmosCoinBackedPath.
	spoofNoPath := &types.TokenCollection{
		CollectionApprovals: valid.CollectionApprovals,
	}
	v := types.VerifyStandard(spoofNoPath, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_MISSING_BACKED_PATH"))

	// Spoof 2: unbacked Mint approval present.
	spoofUnbackedMint := &types.TokenCollection{
		Invariants: valid.Invariants,
		CollectionApprovals: []*types.CollectionApproval{
			valid.CollectionApprovals[0],
			{
				ApprovalId:        "unbacked-mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v = types.VerifyStandard(spoofUnbackedMint, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_UNBACKED_MINT_APPROVAL"))

	// Spoof 3: backed approval missing MustPrioritize.
	spoofNoPrioritize := &types.TokenCollection{
		Invariants: valid.Invariants,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "backed-no-prio",
				FromListId:        backingAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     false,
				},
			},
		},
	}
	v = types.VerifyStandard(spoofNoPrioritize, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_MISSING_BACKED_APPROVAL"))
}

// ---------------------------------------------------------------------------
// 10. Spendable Credit
// ---------------------------------------------------------------------------
func TestVerifyStandard_SpendableCredit(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 10)
	valid := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
		},
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "issue-credit",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1issuer", Coins: []*sdk.Coin{&coin}}},
				},
			},
			{
				ApprovalId:        "redeem-credit",
				FromListId:        "AllWithoutMint",
				ToListId:          "bb1issuer",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardSpendableCredit))

	// Spoof 1: forceful post-mint confiscation enabled.
	spoofForceful := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: false,
		},
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals:   valid.CollectionApprovals,
	}
	v := types.VerifyStandard(spoofForceful, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_FORCEFUL_TRANSFERS_ALLOWED"))

	// Spoof 2: missing redemption path.
	spoofNoRedeem := &types.TokenCollection{
		Invariants:            valid.Invariants,
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals:   []*types.CollectionApproval{valid.CollectionApprovals[0]},
	}
	v = types.VerifyStandard(spoofNoRedeem, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_MISSING_REDEMPTION_APPROVAL"))

	// Spoof 3: unfrozen terms.
	spoofUnfrozen := &types.TokenCollection{
		Invariants:            valid.Invariants,
		CollectionPermissions: &types.CollectionPermissions{},
		CollectionApprovals:   valid.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofUnfrozen, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_UNFROZEN_APPROVALS"))
}

// ---------------------------------------------------------------------------
// 11. Subscriptions
// ---------------------------------------------------------------------------
func TestVerifyStandard_Subscriptions(t *testing.T) {
	validDuration := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		Invariants:    &types.CollectionInvariants{NoCustomOwnershipTimes: false},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "monthly-sub",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							DurationFromTimestamp: sdkmath.NewUint(2_592_000_000),
						},
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validDuration, types.StandardSubscriptions))

	validRecurring := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "recurring-sub",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
								StartTime:      sdkmath.NewUint(1000),
								IntervalLength: sdkmath.NewUint(86400000),
							},
						},
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validRecurring, types.StandardSubscriptions))

	// Spoof 1: missing durationFromTimestamp and recurringOwnershipTimes.
	spoofNoDuration := &types.TokenCollection{
		Standards:     []string{types.StandardSubscriptions},
		ValidTokenIds: validDuration.ValidTokenIds,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "plain-mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v := types.VerifyStandard(spoofNoDuration, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_MISSING_DURATION"))

	// Spoof 2: noCustomOwnershipTimes == true.
	spoofNoCustom := &types.TokenCollection{
		ValidTokenIds:       validDuration.ValidTokenIds,
		Invariants:          &types.CollectionInvariants{NoCustomOwnershipTimes: true},
		CollectionApprovals: validDuration.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofNoCustom, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_CUSTOM_OWNERSHIP_TIMES_DISABLED"))
}

// ---------------------------------------------------------------------------
// 12. Vault
// ---------------------------------------------------------------------------
func TestVerifyStandard_Vault(t *testing.T) {
	backingAddr := "bb1vaultbackingaddr"
	// Include prepended Mint-only forbid (as ensureMintForbiddenPermission produces on-chain)
	// followed by AllWithoutMint forbid, confirming real chain-stored vaults verify cleanly.
	vaultPerms := &types.CollectionPermissions{
		CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
			{
				FromListId:                "Mint",
				ToListId:                  "All",
				InitiatedByListId:         "All",
				ApprovalId:                "All",
				TransferTimes:             fullRanges(),
				TokenIds:                  fullRanges(),
				OwnershipTimes:            fullRanges(),
				PermanentlyForbiddenTimes: fullRanges(),
			},
			fullFrozenPostMintPermissions().CanUpdateCollectionApprovals[0],
		},
	}

	deposit := &types.CollectionApproval{
		ApprovalId:        "deposit",
		FromListId:        backingAddr,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRanges(),
		TokenIds:          fullRanges(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowBackedMinting: true,
			MustPrioritize:     true,
		},
	}
	withdraw := &types.CollectionApproval{
		ApprovalId:        "withdraw",
		FromListId:        "AllWithoutMint",
		ToListId:          backingAddr,
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRanges(),
		TokenIds:          fullRanges(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowBackedMinting: true,
			MustPrioritize:     true,
		},
	}

	valid := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath:        validBackedPath(backingAddr),
			NoForcefulPostMintTransfers: true,
		},
		CollectionPermissions: vaultPerms,
		CollectionApprovals:   []*types.CollectionApproval{deposit, withdraw},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardVault))
	// A valid Vault is also a valid Smart Token, and NOT an unbounded Agent Wallet.
	verified := types.VerifyAllStandards(valid)
	require.Contains(t, verified, types.StandardVault)
	require.Contains(t, verified, types.StandardSmartToken)
	require.NotContains(t, verified, types.StandardAgentWallet)

	// Spoof 1: honeypot vault (missing withdrawal path).
	spoofHoneypot := &types.TokenCollection{
		Standards:             []string{types.StandardVault},
		Invariants:            valid.Invariants,
		CollectionPermissions: vaultPerms,
		CollectionApprovals:   []*types.CollectionApproval{deposit},
	}
	v := types.VerifyStandard(spoofHoneypot, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_MISSING_WITHDRAWAL_APPROVAL"))
	require.NotContains(t, types.VerifyAllStandards(spoofHoneypot), types.StandardVault)

	// Spoof 2: unfrozen approvals.
	spoofUnfrozen := &types.TokenCollection{
		Invariants:            valid.Invariants,
		CollectionPermissions: &types.CollectionPermissions{},
		CollectionApprovals:   valid.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofUnfrozen, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_UNFROZEN_APPROVALS"))

	// Spoof 3: forceful post-mint transfers allowed.
	spoofForceful := &types.TokenCollection{
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath:        validBackedPath(backingAddr),
			NoForcefulPostMintTransfers: false,
		},
		CollectionPermissions: vaultPerms,
		CollectionApprovals:   valid.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofForceful, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_FORCEFUL_TRANSFERS_ALLOWED"))
}

// ---------------------------------------------------------------------------
// VerifyAllStandards Ignores Claimed Standards, Nil Safety, & Determinism
// ---------------------------------------------------------------------------
func TestVerifyAllStandards_IgnoresUntrustedClaimedStandards(t *testing.T) {
	// Collection with EMPTY collection.Standards that structurally satisfies NFTs + Non-Transferable.
	unclaimedNFT := &types.TokenCollection{
		Standards:     nil,
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: fullFrozenPostMintPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	require.Equal(t, []string{types.StandardNFTs, types.StandardNonTransferable}, types.VerifyAllStandards(unclaimedNFT))

	// Collection claiming ALL 12 standards while structurally qualifying for NONE.
	spoofAll := &types.TokenCollection{
		Standards: append([]string(nil), types.CanonicalVerifiableStandards...),
	}
	require.Nil(t, types.VerifyAllStandards(spoofAll))
}

func TestVerifyStandards_NilSafetyAndDeterminism(t *testing.T) {
	// Must never panic on nil collection, zero-value structs, nil slice elements, or uninitialized sdkmath.Uint/Int.
	require.Nil(t, types.VerifyAllStandards(nil))
	require.Equal(t, "COLLECTION_NIL", types.VerifyStandard(nil, types.StandardNFTs)[0].Code)

	tricky := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{nil, {}},
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath: &types.CosmosCoinBackedPath{
				Address: "bb1x",
				Conversion: &types.Conversion{
					SideA: &types.ConversionSideAWithDenom{Denom: "ubadge"},
					SideB: []*types.Balance{nil, {TokenIds: []*types.UintRange{nil}, OwnershipTimes: []*types.UintRange{nil}}},
				},
			},
		},
		CollectionPermissions: &types.CollectionPermissions{
			CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{
				nil,
				{
					FromListId:                "All",
					ToListId:                  "All",
					InitiatedByListId:         "All",
					ApprovalId:                "All",
					TransferTimes:             []*types.UintRange{nil, {}},
					TokenIds:                  []*types.UintRange{nil, {}},
					OwnershipTimes:            []*types.UintRange{nil, {}},
					PermanentlyPermittedTimes: []*types.UintRange{nil, {}},
					PermanentlyForbiddenTimes: []*types.UintRange{nil, {}},
				},
			},
		},
		CollectionApprovals: []*types.CollectionApproval{
			nil,
			{
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     []*types.UintRange{nil, {Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				TokenIds:          []*types.UintRange{nil, {Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				OwnershipTimes:    []*types.UintRange{nil, {Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{nil, {To: "bb1y", Coins: []*sdk.Coin{nil, {Denom: "ubadge"}}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						ResetTimeIntervals: &types.ResetTimeIntervals{},
					},
					ApprovalAmounts: &types.ApprovalAmounts{
						ResetTimeIntervals: &types.ResetTimeIntervals{},
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							RecurringOwnershipTimes: &types.RecurringOwnershipTimes{},
						},
					},
					AutoDeletionOptions: &types.AutoDeletionOptions{},
				},
			},
		},
	}

	first := types.VerifyAllStandards(tricky)
	for i := 0; i < 50; i++ {
		require.Equal(t, first, types.VerifyAllStandards(tricky))
	}
}

func BenchmarkVerifyAllStandards(b *testing.B) {
	coin := sdk.NewInt64Coin("ubadge", 1000)
	col := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10000)}},
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:              sdkmath.NewUint(1),
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
		},
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint-whitelist",
				FromListId:        "Mint",
				ToListId:          "vipList",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(9999999)}},
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{To: "bb1treasury", Coins: []*sdk.Coin{&coin}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        "mint-latch",
					},
				},
			},
			{
				ApprovalId:        "mint-public",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					ApprovalAmounts: &types.ApprovalAmounts{
						OverallApprovalAmount: sdkmath.NewUint(1000),
					},
				},
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = types.VerifyAllStandards(col)
	}
}
