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

func tokenOneRange() []*types.UintRange {
	return []*types.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(1),
	}}
}

func twoTokenRanges() []*types.UintRange {
	return []*types.UintRange{{
		Start: sdkmath.NewUint(1),
		End:   sdkmath.NewUint(2),
	}}
}

func fullFrozenAllPermissions() *types.CollectionPermissions {
	frozenAction := []*types.ActionPermission{{
		PermanentlyPermittedTimes: []*types.UintRange{},
		PermanentlyForbiddenTimes: fullRanges(),
	}}
	frozenTokenIds := []*types.TokenIdsActionPermission{{
		TokenIds:                  fullRanges(),
		PermanentlyPermittedTimes: []*types.UintRange{},
		PermanentlyForbiddenTimes: fullRanges(),
	}}
	return &types.CollectionPermissions{
		CanDeleteCollection:              frozenAction,
		CanArchiveCollection:             frozenAction,
		CanUpdateStandards:               frozenAction,
		CanUpdateCustomData:              frozenAction,
		CanUpdateManager:                 frozenAction,
		CanUpdateCollectionMetadata:      frozenAction,
		CanUpdateValidTokenIds:           frozenTokenIds,
		CanUpdateTokenMetadata:           frozenTokenIds,
		CanAddMoreAliasPaths:             frozenAction,
		CanAddMoreCosmosCoinWrapperPaths: frozenAction,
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

func mustBech32WithHRP(t *testing.T, hrp string, bz []byte) string {
	t.Helper()
	addr, err := bech32.ConvertAndEncode(hrp, bz)
	require.NoError(t, err)
	return addr
}

func mustBech32BurnAddr(t *testing.T, bz []byte) string {
	t.Helper()
	return mustBech32WithHRP(t, "bb", bz)
}

func mustBech32Addr(t *testing.T, tag byte) string {
	t.Helper()
	bz := make([]byte, 20)
	for i := range bz {
		bz[i] = tag
	}
	return mustBech32WithHRP(t, "bb", bz)
}

func zeroBurnAddr(t *testing.T) string {
	t.Helper()
	return mustBech32BurnAddr(t, make([]byte, 20))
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
					TokenIds:       tokenOneRange(),
					OwnershipTimes: fullRanges(),
				},
			},
		},
	}
}

func validAliasPath(denom string, tokenId uint64) *types.AliasPath {
	return &types.AliasPath{
		Denom:  denom,
		Symbol: "SYM",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{
				Amount: sdkmath.NewUint(1),
			},
			SideB: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(tokenId), End: sdkmath.NewUint(tokenId)}},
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
	require.Len(t, types.CanonicalVerifiableStandards, 20)
	require.True(t, sort.StringsAreSorted(types.CanonicalVerifiableStandards))

	expected := []string{
		"Address List",
		"Agent Wallet",
		"Auction",
		"Bounty",
		"Credit Token",
		"Crowdfund",
		"Custom-2FA",
		"Fungible Tokens",
		"Liquidity Pools",
		"NFTs",
		"Non-Transferable",
		"PaymentLinkV1",
		"PaymentRequest",
		"PaymentRequestV2",
		"Prediction Market",
		"Products",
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
	burnAddr := zeroBurnAddr(t)
	valid := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "manager-add",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "bb1manageraddress",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
			{
				ApprovalId:        "manager-remove",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "bb1manageraddress",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardAddressList))

	// Spoof 1: open collection using only wildcard list IDs.
	spoofWildcards := &types.TokenCollection{
		Standards:     []string{types.StandardAddressList},
		ValidTokenIds: tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "open-p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v := types.VerifyStandard(spoofWildcards, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_MISSING_MANAGER_ADD"))
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_MISSING_MANAGER_REMOVE"))
	require.NotContains(t, types.VerifyAllStandards(spoofWildcards), types.StandardAddressList)

	// Spoof 2: missing manager-remove burn approval.
	spoofNoRemove := &types.TokenCollection{
		ValidTokenIds:       tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{valid.CollectionApprovals[0]},
	}
	v = types.VerifyStandard(spoofNoRemove, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_MISSING_MANAGER_REMOVE"))

	// Spoof 3: multi-token range (must be [{1, 1}]).
	spoofMultiIds := &types.TokenCollection{
		ValidTokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		CollectionApprovals: valid.CollectionApprovals,
	}
	v = types.VerifyStandard(spoofMultiIds, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_INVALID_TOKEN_IDS"))

	// Spoof 4: Mint approval missing OverridesFromOutgoingApprovals.
	spoofNoOverride := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "manager-add",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "bb1manageraddress",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
			},
			valid.CollectionApprovals[1],
		},
	}
	v = types.VerifyStandard(spoofNoOverride, types.StandardAddressList)
	require.True(t, hasViolationCode(v, "ADDRESS_LIST_MINT_MISSING_OVERRIDE"))

	// Reject blacklist list IDs (AllWithout... and !...) as concrete manager lists.
	otherAddr := mustBech32Addr(t, 0x42)
	for _, blacklistId := range []string{"AllWithout" + otherAddr, "!" + otherAddr, "!(" + otherAddr + ")", "!AllWithoutMint"} {
		blacklistAdd := &types.TokenCollection{
			ValidTokenIds: tokenOneRange(),
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "manager-add",
					FromListId:        "Mint",
					ToListId:          "All",
					InitiatedByListId: blacklistId,
					TransferTimes:     fullRanges(),
					TokenIds:          tokenOneRange(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
				},
				{
					ApprovalId:        "manager-remove",
					FromListId:        "!Mint",
					ToListId:          burnAddr,
					InitiatedByListId: blacklistId,
					TransferTimes:     fullRanges(),
					TokenIds:          tokenOneRange(),
					OwnershipTimes:    fullRanges(),
				},
			},
		}
		v = types.VerifyStandard(blacklistAdd, types.StandardAddressList)
		require.True(t, hasViolationCode(v, "ADDRESS_LIST_MISSING_MANAGER_ADD"), "expected blacklist %q to be rejected for manager-add", blacklistId)
		require.True(t, hasViolationCode(v, "ADDRESS_LIST_MISSING_MANAGER_REMOVE"), "expected blacklist %q to be rejected for manager-remove", blacklistId)
	}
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
		CollectionPermissions: fullFrozenAllPermissions(),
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
	backingAddr := mustBech32Addr(t, 0x11)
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

	// NoForcefulPostMintTransfers == true with unfrozen collection approvals must fail.
	unfrozenWithNoForceful := *validEscrow
	unfrozenWithNoForceful.CollectionPermissions = &types.CollectionPermissions{
		CanArchiveCollection: fullFrozenAllPermissions().CanArchiveCollection,
	}
	v := types.VerifyStandard(&unfrozenWithNoForceful, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNPROTECTED_TERMS"))
	require.NotContains(t, types.VerifyAllStandards(&unfrozenWithNoForceful), types.StandardAgentWallet)

	// Archived Agent Wallet must fail.
	archivedWallet := *validEscrow
	archivedWallet.IsArchived = true
	v = types.VerifyStandard(&archivedWallet, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_ARCHIVED"))

	// Unfrozen CanArchiveCollection must fail even when collection approvals are frozen.
	unfrozenArchive := *validEscrow
	unfrozenArchive.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
	}
	v = types.VerifyStandard(&unfrozenArchive, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNFROZEN_ARCHIVE_PERMISSION"))

	// Unbounded agent spending approval (unlimited transfers & infinite window).
	spoofUnbounded := &types.TokenCollection{
		Standards: []string{types.StandardAgentWallet},
		Invariants: &types.CollectionInvariants{
			NoForcefulPostMintTransfers: true,
		},
		CollectionPermissions: fullFrozenAllPermissions(),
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
	v = types.VerifyStandard(spoofUnbounded, types.StandardAgentWallet)
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNBOUNDED_SPENDING"))
	require.NotContains(t, types.VerifyAllStandards(spoofUnbounded), types.StandardAgentWallet)

	// Missing funding source and unprotected terms.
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
	require.True(t, hasViolationCode(v, "AGENT_WALLET_UNFROZEN_ARCHIVE_PERMISSION"))
}

// ---------------------------------------------------------------------------
// 3. Auction
// ---------------------------------------------------------------------------
func TestVerifyStandard_Auction(t *testing.T) {
	burnAddr := zeroBurnAddr(t)
	valid := &types.TokenCollection{
		ValidTokenIds:         tokenOneRange(),
		CollectionPermissions: fullFrozenAllPermissions(),
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:              sdkmath.NewUint(1),
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "auction-mint-to-winner",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "bb1selleraddr",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(2000)}},
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   false,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        "auction-tracker",
					},
					AutoDeletionOptions: &types.AutoDeletionOptions{
						AfterOneUse: true,
					},
				},
			},
			{
				ApprovalId:        "auction-burn",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardAuction))
	// Must NOT spoof Address List (auction-burn is public, not manager-scoped).
	require.NotContains(t, types.VerifyAllStandards(valid), types.StandardAddressList)

	// Valid single-copy Auction via non-scaling PredeterminedBalances (amount == 1) without MaxSupplyPerId.
	validViaPredetermined := *valid
	validViaPredetermined.Invariants = &types.CollectionInvariants{
		NoCustomOwnershipTimes:      true,
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
	}
	predMint := *valid.CollectionApprovals[0]
	predCrit := *predMint.ApprovalCriteria
	predCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
			},
		},
	}
	predMint.ApprovalCriteria = &predCrit
	validViaPredetermined.CollectionApprovals = []*types.CollectionApproval{&predMint, valid.CollectionApprovals[1]}
	require.Empty(t, types.VerifyStandard(&validViaPredetermined, types.StandardAuction))

	// Valid single-copy Auction via non-resetting ApprovalAmounts.OverallApprovalAmount == 1.
	validViaApprovalAmount := *valid
	validViaApprovalAmount.Invariants = &types.CollectionInvariants{
		NoCustomOwnershipTimes:      true,
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
	}
	amtMint := *valid.CollectionApprovals[0]
	amtCrit := *amtMint.ApprovalCriteria
	amtCrit.ApprovalAmounts = &types.ApprovalAmounts{
		OverallApprovalAmount: sdkmath.NewUint(1),
		AmountTrackerId:       "auction-amount-tracker",
	}
	amtMint.ApprovalCriteria = &amtCrit
	validViaApprovalAmount.CollectionApprovals = []*types.CollectionApproval{&amtMint, valid.CollectionApprovals[1]}
	require.Empty(t, types.VerifyStandard(&validViaApprovalAmount, types.StandardAuction))

	// Multi-copy mint rejected: unlimited MaxSupplyPerId with no single-unit mint cap.
	multiCopyUnlimited := *valid
	multiCopyUnlimited.Invariants = &types.CollectionInvariants{
		MaxSupplyPerId:              sdkmath.NewUint(0),
		NoCustomOwnershipTimes:      true,
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
	}
	v := types.VerifyStandard(&multiCopyUnlimited, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Multi-copy mint rejected: MaxSupplyPerId > 1 with no single-unit mint cap.
	multiCopySupplyTwo := *valid
	multiCopySupplyTwo.Invariants = &types.CollectionInvariants{
		MaxSupplyPerId:              sdkmath.NewUint(2),
		NoCustomOwnershipTimes:      true,
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
	}
	v = types.VerifyStandard(&multiCopySupplyTwo, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Multi-copy mint rejected: MaxSupplyPerId == 1 without NoCustomOwnershipTimes and no single-unit cap.
	multiCopyCustomTimes := *valid
	multiCopyCustomTimes.Invariants = &types.CollectionInvariants{
		MaxSupplyPerId:              sdkmath.NewUint(1),
		NoCustomOwnershipTimes:      false,
		NoForcefulPostMintTransfers: true,
		DisablePoolCreation:         true,
	}
	v = types.VerifyStandard(&multiCopyCustomTimes, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Multi-copy mint rejected: PredeterminedBalances with amount > 1 or AllowAmountScaling == true.
	multiCopyPredAmount := validViaPredetermined
	predAmtTwo := *predMint.ApprovalCriteria
	predAmtTwo.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(2), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
			},
		},
	}
	predMintTwo := predMint
	predMintTwo.ApprovalCriteria = &predAmtTwo
	multiCopyPredAmount.CollectionApprovals = []*types.CollectionApproval{&predMintTwo, valid.CollectionApprovals[1]}
	v = types.VerifyStandard(&multiCopyPredAmount, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	multiCopyPredScaling := validViaPredetermined
	predScaledCrit := *predMint.ApprovalCriteria
	predScaledCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			AllowAmountScaling:   true,
			MaxScalingMultiplier: sdkmath.NewUint(10),
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
			},
		},
	}
	predMintScaled := predMint
	predMintScaled.ApprovalCriteria = &predScaledCrit
	multiCopyPredScaling.CollectionApprovals = []*types.CollectionApproval{&predMintScaled, valid.CollectionApprovals[1]}
	v = types.VerifyStandard(&multiCopyPredScaling, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Multi-copy mint rejected: ApprovalAmounts > 1 or resetting ApprovalAmounts.
	multiCopyApprovalAmt := validViaApprovalAmount
	amtFiveCrit := *valid.CollectionApprovals[0].ApprovalCriteria
	amtFiveCrit.ApprovalAmounts = &types.ApprovalAmounts{
		OverallApprovalAmount: sdkmath.NewUint(5),
	}
	amtFiveMint := *valid.CollectionApprovals[0]
	amtFiveMint.ApprovalCriteria = &amtFiveCrit
	multiCopyApprovalAmt.CollectionApprovals = []*types.CollectionApproval{&amtFiveMint, valid.CollectionApprovals[1]}
	v = types.VerifyStandard(&multiCopyApprovalAmt, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	resettingApprovalAmt := validViaApprovalAmount
	amtResetCrit := *valid.CollectionApprovals[0].ApprovalCriteria
	amtResetCrit.ApprovalAmounts = &types.ApprovalAmounts{
		OverallApprovalAmount: sdkmath.NewUint(1),
		ResetTimeIntervals: &types.ResetTimeIntervals{
			StartTime:      sdkmath.NewUint(1),
			IntervalLength: sdkmath.NewUint(60000),
		},
	}
	amtResetMint := *valid.CollectionApprovals[0]
	amtResetMint.ApprovalCriteria = &amtResetCrit
	resettingApprovalAmt.CollectionApprovals = []*types.CollectionApproval{&amtResetMint, valid.CollectionApprovals[1]}
	v = types.VerifyStandard(&resettingApprovalAmt, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Multi-copy mint rejected: two active Mint approvals without MaxSupplyPerId == 1.
	twoSingleMintApprovals := validViaPredetermined
	secondPredMint := predMint
	secondPredMint.ApprovalId = "auction-mint-to-winner-2"
	twoSingleMintApprovals.CollectionApprovals = []*types.CollectionApproval{&predMint, &secondPredMint, valid.CollectionApprovals[1]}
	v = types.VerifyStandard(&twoSingleMintApprovals, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_SUPPLY"))

	// Archived Auction must fail.
	archivedAuction := *valid
	archivedAuction.IsArchived = true
	v = types.VerifyStandard(&archivedAuction, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_ARCHIVED"))

	// Unfrozen CanArchiveCollection must fail even when approvals are frozen.
	unfrozenArchiveAuction := *valid
	unfrozenArchiveAuction.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
	}
	v = types.VerifyStandard(&unfrozenArchiveAuction, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNFROZEN_ARCHIVE_PERMISSION"))

	// Spoof 1: FOREVER transfer window (unbounded auction).
	spoofForever := *valid
	spoofForever.CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "auction-forever",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "bb1selleraddr",
			TransferTimes:     fullRanges(),
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria:  valid.CollectionApprovals[0].ApprovalCriteria,
		},
	}
	v = types.VerifyStandard(&spoofForever, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNBOUNDED_TRANSFER_WINDOW"))

	// Spoof 2: overallMaxNumTransfers != 1.
	spoofMultiMint := *valid
	spoofMultiMint.CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "auction-multi",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "bb1selleraddr",
			TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(2000)}},
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(5),
				},
			},
		},
	}
	v = types.VerifyStandard(&spoofMultiMint, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_INVALID_MAX_TRANSFERS"))

	// Spoof 3: overridesToIncomingApprovals == true (bypasses bidder's payment intent).
	spoofOverrideIncoming := *valid
	spoofOverrideIncoming.CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "auction-force-incoming",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "bb1selleraddr",
			TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(2000)}},
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(1),
				},
			},
		},
	}
	v = types.VerifyStandard(&spoofOverrideIncoming, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_OVERRIDES_INCOMING"))

	// Spoof 4: unfrozen approvals.
	spoofUnfrozen := *valid
	spoofUnfrozen.CollectionPermissions = &types.CollectionPermissions{}
	v = types.VerifyStandard(&spoofUnfrozen, types.StandardAuction)
	require.True(t, hasViolationCode(v, "AUCTION_UNFROZEN_APPROVALS"))
}

// ---------------------------------------------------------------------------
// 4. Bounty
// ---------------------------------------------------------------------------
func TestVerifyStandard_Bounty(t *testing.T) {
	payout := sdk.NewInt64Coin("ubadge", 10000)
	makeBounty := func(tracker1, tracker2 string, reset *types.ResetTimeIntervals, frozen bool, invariants *types.CollectionInvariants) *types.TokenCollection {
		var perms *types.CollectionPermissions
		if frozen {
			perms = fullFrozenAllPermissions()
		}
		return &types.TokenCollection{
			ValidTokenIds:         tokenOneRange(),
			Invariants:            invariants,
			CollectionPermissions: perms,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "fulfill",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "judgeList",
					TransferTimes:     fullRanges(),
					TokenIds:          tokenOneRange(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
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
					TokenIds:          tokenOneRange(),
					OwnershipTimes:    fullRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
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

	validInvariants := &types.CollectionInvariants{
		MaxSupplyPerId:         sdkmath.NewUint(1),
		NoCustomOwnershipTimes: true,
	}

	b := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	require.Empty(t, types.VerifyStandard(b, types.StandardBounty))
	// Must NOT match PaymentRequestV2 (Bounty uses escrow OverrideFromWithApproverAddress).
	require.NotContains(t, types.VerifyAllStandards(b), types.StandardPaymentRequestV2)

	// Shared AmountTrackerId alone does NOT enforce mutual exclusion (tracker keys include approvalId).
	v := types.VerifyStandard(makeBounty("bounty-latch", "bounty-latch", nil, true, nil), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// MaxSupplyPerId == 1 without NoCustomOwnershipTimes does NOT enforce mutual exclusion.
	v = types.VerifyStandard(makeBounty("bounty-latch", "bounty-latch", nil, true, &types.CollectionInvariants{
		MaxSupplyPerId:         sdkmath.NewUint(1),
		NoCustomOwnershipTimes: false,
	}), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// Multi-token ValidTokenIds with MaxSupplyPerId == 1 does NOT enforce mutual exclusion across outcomes.
	multiTokenBounty := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	multiTokenBounty.ValidTokenIds = twoTokenRanges()
	v = types.VerifyStandard(multiTokenBounty, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// Resetting ResetTimeIntervals on latch must fail.
	reset := &types.ResetTimeIntervals{
		StartTime:      sdkmath.NewUint(1),
		IntervalLength: sdkmath.NewUint(86400000),
	}
	v = types.VerifyStandard(makeBounty("latch-a", "latch-b", reset, true, validInvariants), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_RESETTING_LATCH"))
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_MUTUAL_EXCLUSION"))

	// Unfrozen approvals must fail.
	v = types.VerifyStandard(makeBounty("latch-a", "latch-b", nil, false, validInvariants), types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_UNFROZEN_APPROVALS"))

	// Missing escrow payout must fail.
	noPayout := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	noPayout.CollectionApprovals[0].ApprovalCriteria.CoinTransfers = nil
	noPayout.CollectionApprovals[1].ApprovalCriteria.CoinTransfers = nil
	v = types.VerifyStandard(noPayout, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_MISSING_ESCROW_PAYOUT"))

	// Archived Bounty must fail.
	archivedBounty := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	archivedBounty.IsArchived = true
	v = types.VerifyStandard(archivedBounty, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_ARCHIVED"))

	// Unfrozen CanArchiveCollection must fail even when collection approvals are frozen.
	unfrozenArchiveBounty := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	unfrozenArchiveBounty.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
		CanUpdateValidTokenIds:       fullFrozenAllPermissions().CanUpdateValidTokenIds,
	}
	v = types.VerifyStandard(unfrozenArchiveBounty, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_UNFROZEN_ARCHIVE_PERMISSION"))

	// Unfrozen CanUpdateValidTokenIds must fail even when approvals and archiving are frozen.
	unfrozenValidTokenIdsBounty := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	unfrozenValidTokenIdsBounty.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
		CanArchiveCollection:         fullFrozenAllPermissions().CanArchiveCollection,
	}
	v = types.VerifyStandard(unfrozenValidTokenIdsBounty, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_UNFROZEN_VALID_TOKEN_IDS"))

	// Active Mint outcome approval not scoped to tokenIds == [{1, 1}] must fail.
	wideOutcomeTokenIds := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	wideOutcomeTokenIds.CollectionApprovals[0].TokenIds = fullRanges()
	v = types.VerifyStandard(wideOutcomeTokenIds, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_OUTCOME_INVALID_TOKEN_IDS"))

	twoTokenOutcome := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	twoTokenOutcome.CollectionApprovals[1].TokenIds = twoTokenRanges()
	v = types.VerifyStandard(twoTokenOutcome, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_OUTCOME_INVALID_TOKEN_IDS"))

	// Extra active Mint approval with OverallMaxNumTransfers != 1 must fail.
	extraMultiMint := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	extraMultiMint.CollectionApprovals = append(extraMultiMint.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "extra-mint",
		FromListId:        "Mint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "bb1manager",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(5),
				AmountTrackerId:        "extra-tracker",
			},
		},
	})
	v = types.VerifyStandard(extraMultiMint, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_NONCONFORMING_MINT_APPROVAL"))

	// Extra active wildcard approval including Mint must fail.
	extraWildcardMint := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	extraWildcardMint.CollectionApprovals = append(extraWildcardMint.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "wildcard-mint",
		FromListId:        "All",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "bb1manager",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
	})
	v = types.VerifyStandard(extraWildcardMint, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_NONCONFORMING_MINT_APPROVAL"))

	// Extra active non-Mint approval with escrow-funded CoinTransfers must fail.
	extraEscrowPostMint := makeBounty("latch-a", "latch-b", nil, true, validInvariants)
	extraEscrowPostMint.CollectionApprovals = append(extraEscrowPostMint.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "post-mint-escrow",
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "All",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			CoinTransfers: []*types.CoinTransfer{
				{
					To:                              "bb1extra",
					Coins:                           []*sdk.Coin{&payout},
					OverrideFromWithApproverAddress: true,
				},
			},
		},
	})
	v = types.VerifyStandard(extraEscrowPostMint, types.StandardBounty)
	require.True(t, hasViolationCode(v, "BOUNTY_NONCONFORMING_ESCROW_APPROVAL"))
}

// ---------------------------------------------------------------------------
// 5. Credit Token
// ---------------------------------------------------------------------------
func TestVerifyStandard_CreditToken(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 1)
	valid := &types.TokenCollection{
		ValidTokenIds:         tokenOneRange(),
		CollectionPermissions: fullFrozenAllPermissions(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "credit-scaled",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					CoinTransfers: []*types.CoinTransfer{
						{To: "bb1selleraddr", Coins: []*sdk.Coin{&coin}},
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							AllowAmountScaling:   true,
							MaxScalingMultiplier: sdkmath.NewUint(math.MaxUint64),
							StartBalances: []*types.Balance{
								{Amount: sdkmath.NewUint(100), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
							},
						},
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardCreditToken))

	// Spoof 1: peer-to-peer transfer approval present.
	spoofP2P := *valid
	spoofP2P.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	spoofP2P.CollectionApprovals = append(spoofP2P.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "p2p-trade",
		FromListId:        "!Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
	})
	v := types.VerifyStandard(&spoofP2P, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_PEER_TRANSFER_APPROVAL"))

	// Spoof 2: unfrozen post-mint approvals (manager could add P2P transfers later).
	spoofUnfrozen := *valid
	spoofUnfrozen.CollectionPermissions = &types.CollectionPermissions{}
	v = types.VerifyStandard(&spoofUnfrozen, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_UNFROZEN_POST_MINT_APPROVALS"))

	// Spoof 3: multi-token IDs.
	spoofMulti := *valid
	spoofMulti.ValidTokenIds = twoTokenRanges()
	v = types.VerifyStandard(&spoofMulti, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_INVALID_TOKEN_IDS"))

	// AllowSpecialWrapping without configured wrapper paths must NOT exempt P2P transfers.
	wrapNoPaths := *valid
	wrapNoPaths.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	wrapNoPaths.CollectionApprovals = append(wrapNoPaths.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "p2p-with-wrap-flag",
		FromListId:        "!Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowSpecialWrapping: true,
			MustPrioritize:       true,
		},
	})
	v = types.VerifyStandard(&wrapNoPaths, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_PEER_TRANSFER_APPROVAL"))

	// AllowSpecialWrapping with a configured wrapper path still rejects wildcard P2P endpoints.
	wrapperAddr := mustBech32Addr(t, 0x55)
	wrapWildcardP2P := wrapNoPaths
	wrapWildcardP2P.CosmosCoinWrapperPaths = []*types.CosmosCoinWrapperPath{{Address: wrapperAddr, Denom: "uwrap"}}
	v = types.VerifyStandard(&wrapWildcardP2P, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_PEER_TRANSFER_APPROVAL"))

	// AllowSpecialWrapping strictly scoped to the configured wrapper path address is accepted.
	wrapScoped := *valid
	wrapScoped.CosmosCoinWrapperPaths = []*types.CosmosCoinWrapperPath{{Address: wrapperAddr, Denom: "uwrap"}}
	wrapScoped.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	wrapScoped.CollectionApprovals = append(wrapScoped.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "scoped-wrap",
		FromListId:        "!Mint",
		ToListId:          wrapperAddr,
		InitiatedByListId: "All",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowSpecialWrapping: true,
			MustPrioritize:       true,
		},
	})
	require.Empty(t, types.VerifyStandard(&wrapScoped, types.StandardCreditToken))

	// AllowBackedMinting without a configured backed path must NOT exempt P2P transfers.
	backedNoPath := *valid
	backedNoPath.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	backedNoPath.CollectionApprovals = append(backedNoPath.CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "p2p-with-backed-flag",
		FromListId:        "!Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     fullRanges(),
		TokenIds:          tokenOneRange(),
		OwnershipTimes:    fullRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowBackedMinting: true,
			MustPrioritize:     true,
		},
	})
	v = types.VerifyStandard(&backedNoPath, types.StandardCreditToken)
	require.True(t, hasViolationCode(v, "CREDIT_TOKEN_PEER_TRANSFER_APPROVAL"))
}

// ---------------------------------------------------------------------------
// 6. Crowdfund
// ---------------------------------------------------------------------------
func TestVerifyStandard_Crowdfund(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 100)
	burnAddr := zeroBurnAddr(t)
	valid := &types.TokenCollection{
		ValidTokenIds:         twoTokenRanges(),
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "deposit-refund",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5000)}},
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "Mint", Coins: []*sdk.Coin{&coin}}},
				},
			},
			{
				ApprovalId:        "deposit-progress",
				FromListId:        "Mint",
				ToListId:          "bb1crowdfunder",
				InitiatedByListId: "All",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5000)}},
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
			{
				ApprovalId:        "success",
				FromListId:        "Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "bb1crowdfunder",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(5001), End: sdkmath.NewUint(math.MaxUint64)}},
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers: []*types.CoinTransfer{{
						Coins:                           []*sdk.Coin{&coin},
						OverrideFromWithApproverAddress: true,
						OverrideToWithInitiator:         true,
					}},
				},
			},
			{
				ApprovalId:        "refund",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "All",
				TransferTimes:     []*types.UintRange{{Start: sdkmath.NewUint(5001), End: sdkmath.NewUint(math.MaxUint64)}},
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{
						Coins:                           []*sdk.Coin{&coin},
						OverrideFromWithApproverAddress: true,
						OverrideToWithInitiator:         true,
					}},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardCrowdfund))

	// Spoof 1: infinite contribution window.
	spoofInfinite := *valid
	spoofInfinite.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	infContrib := *valid.CollectionApprovals[0]
	infContrib.TransferTimes = fullRanges()
	spoofInfinite.CollectionApprovals[0] = &infContrib
	v := types.VerifyStandard(&spoofInfinite, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_INFINITE_WINDOW"))

	// Spoof 2: missing release/refund branch & < 4 approvals.
	spoofNoRelease := &types.TokenCollection{
		ValidTokenIds:         twoTokenRanges(),
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals:   []*types.CollectionApproval{valid.CollectionApprovals[0], valid.CollectionApprovals[1]},
	}
	v = types.VerifyStandard(spoofNoRelease, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_MISSING_RELEASE_OR_REFUND"))
	require.True(t, hasViolationCode(v, "CROWDFUND_INSUFFICIENT_APPROVALS"))

	// Spoof 3: wrong validTokenIds (must be [{1, 2}]).
	spoofWrongIds := *valid
	spoofWrongIds.ValidTokenIds = tokenOneRange()
	v = types.VerifyStandard(&spoofWrongIds, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_INVALID_TOKEN_IDS"))

	// Contribution coinTransfer targeting a non-escrow external address must fail.
	escrowAddr := mustBech32Addr(t, 0x77)
	nonEscrowContrib := *valid
	nonEscrowContrib.MintEscrowAddress = escrowAddr
	nonEscrowContrib.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	badDeposit := *valid.CollectionApprovals[0]
	badDeposit.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		CoinTransfers:                  []*types.CoinTransfer{{To: mustBech32Addr(t, 0x88), Coins: []*sdk.Coin{&coin}}},
	}
	nonEscrowContrib.CollectionApprovals[0] = &badDeposit
	v = types.VerifyStandard(&nonEscrowContrib, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_MISSING_CONTRIBUTION_APPROVAL"))

	// Contribution coinTransfer with overrideToWithInitiator == true must fail.
	overrideToInit := nonEscrowContrib
	overrideToInit.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	initDeposit := *valid.CollectionApprovals[0]
	initDeposit.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		CoinTransfers: []*types.CoinTransfer{{
			To:                      "Mint",
			Coins:                   []*sdk.Coin{&coin},
			OverrideToWithInitiator: true,
		}},
	}
	overrideToInit.CollectionApprovals[0] = &initDeposit
	v = types.VerifyStandard(&overrideToInit, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_MISSING_CONTRIBUTION_APPROVAL"))

	// Contribution coinTransfer explicitly targeting MintEscrowAddress passes.
	explicitEscrow := nonEscrowContrib
	explicitEscrow.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	escrowDeposit := *valid.CollectionApprovals[0]
	escrowDeposit.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		CoinTransfers:                  []*types.CoinTransfer{{To: escrowAddr, Coins: []*sdk.Coin{&coin}}},
	}
	explicitEscrow.CollectionApprovals[0] = &escrowDeposit
	require.Empty(t, types.VerifyStandard(&explicitEscrow, types.StandardCrowdfund))

	// Archived Crowdfund must fail.
	archivedCrowdfund := *valid
	archivedCrowdfund.IsArchived = true
	v = types.VerifyStandard(&archivedCrowdfund, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_ARCHIVED"))

	// Unfrozen CanArchiveCollection must fail even when collection approvals are frozen.
	unfrozenArchiveCrowdfund := *valid
	unfrozenArchiveCrowdfund.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
	}
	v = types.VerifyStandard(&unfrozenArchiveCrowdfund, types.StandardCrowdfund)
	require.True(t, hasViolationCode(v, "CROWDFUND_UNFROZEN_ARCHIVE_PERMISSION"))
}

// ---------------------------------------------------------------------------
// 7. Custom-2FA
// ---------------------------------------------------------------------------
func TestVerifyStandard_Custom2FA(t *testing.T) {
	valid := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: false,
			DisablePoolCreation:    true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "custom-2fa-mint",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "bb1manager",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					AutoDeletionOptions: &types.AutoDeletionOptions{
						AllowPurgeIfExpired: true,
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardCustom2FA))

	// Spoof 1: pool creation enabled (disablePoolCreation == false).
	spoofPool := *valid
	spoofPool.Invariants = &types.CollectionInvariants{NoCustomOwnershipTimes: false, DisablePoolCreation: false}
	v := types.VerifyStandard(&spoofPool, types.StandardCustom2FA)
	require.True(t, hasViolationCode(v, "CUSTOM_2FA_POOL_CREATION_ENABLED"))

	// Spoof 2: missing allowPurgeIfExpired.
	spoofNoPurge := *valid
	spoofNoPurge.CollectionApprovals = []*types.CollectionApproval{
		{
			ApprovalId:        "mint",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "bb1manager",
			TransferTimes:     fullRanges(),
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		},
	}
	v = types.VerifyStandard(&spoofNoPurge, types.StandardCustom2FA)
	require.True(t, hasViolationCode(v, "CUSTOM_2FA_MISSING_PURGE_IF_EXPIRED"))

	// Spoof 3: noCustomOwnershipTimes == true (cannot expire).
	spoofNoExpire := *valid
	spoofNoExpire.Invariants = &types.CollectionInvariants{NoCustomOwnershipTimes: true, DisablePoolCreation: true}
	v = types.VerifyStandard(&spoofNoExpire, types.StandardCustom2FA)
	require.True(t, hasViolationCode(v, "CUSTOM_2FA_CUSTOM_OWNERSHIP_TIMES_DISABLED"))
}

// ---------------------------------------------------------------------------
// 8. Fungible Tokens
// ---------------------------------------------------------------------------
func TestVerifyStandard_FungibleTokens(t *testing.T) {
	validUnlimited := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(0),
		},
	}
	require.Empty(t, types.VerifyStandard(validUnlimited, types.StandardFungibleTokens))

	validCapped := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1_000_000),
		},
	}
	require.Empty(t, types.VerifyStandard(validCapped, types.StandardFungibleTokens))

	// Spoof 1: maxSupplyPerId == 1 (NFT, not fungible).
	spoofNFT := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1),
		},
	}
	v := types.VerifyStandard(spoofNFT, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_MAX_SUPPLY_IS_ONE"))

	// Spoof 2: multi-ID range.
	spoofMultiId := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		Invariants:    &types.CollectionInvariants{NoCustomOwnershipTimes: true},
	}
	v = types.VerifyStandard(spoofMultiId, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_NOT_SINGLE_TOKEN_ID"))

	// Spoof 3: custom ownership times enabled.
	spoofCustomTimes := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants:    &types.CollectionInvariants{NoCustomOwnershipTimes: false},
	}
	v = types.VerifyStandard(spoofCustomTimes, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_CUSTOM_OWNERSHIP_TIMES_ENABLED"))

	// Spoof 4: Mint approval missing OverridesFromOutgoingApprovals (JS verifyFungibleToken parity).
	spoofMintNoOverride := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants:    &types.CollectionInvariants{NoCustomOwnershipTimes: true},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v = types.VerifyStandard(spoofMintNoOverride, types.StandardFungibleTokens)
	require.True(t, hasViolationCode(v, "FUNGIBLE_MINT_MISSING_OVERRIDE"))
}

// ---------------------------------------------------------------------------
// 9. Liquidity Pools
// ---------------------------------------------------------------------------
func TestVerifyStandard_LiquidityPools(t *testing.T) {
	valid := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants:    &types.CollectionInvariants{DisablePoolCreation: false},
		AliasPaths:    []*types.AliasPath{validAliasPath("utoken", 1)},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardLiquidityPools))

	// Spoof 1: disablePoolCreation == true.
	spoofDisabled := *valid
	spoofDisabled.Invariants = &types.CollectionInvariants{DisablePoolCreation: true}
	v := types.VerifyStandard(&spoofDisabled, types.StandardLiquidityPools)
	require.True(t, hasViolationCode(v, "LIQUIDITY_POOLS_DISABLED"))

	// Spoof 2: missing alias path.
	spoofNoAlias := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants:    &types.CollectionInvariants{DisablePoolCreation: false},
	}
	v = types.VerifyStandard(spoofNoAlias, types.StandardLiquidityPools)
	require.True(t, hasViolationCode(v, "LIQUIDITY_POOLS_MISSING_ALIAS_PATH"))
}

// ---------------------------------------------------------------------------
// 10. NFTs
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

	// Spoof 1: maxSupplyPerId == 0 or > 1.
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

	// Spoof 2: custom ownership times enabled.
	spoofCustomTimes := &types.TokenCollection{
		ValidTokenIds: valid.ValidTokenIds,
		Invariants: &types.CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: false,
		},
	}
	v := types.VerifyStandard(spoofCustomTimes, types.StandardNFTs)
	require.True(t, hasViolationCode(v, "NFTS_CUSTOM_OWNERSHIP_TIMES_ENABLED"))

	// Spoof 3: Mint approval missing OverridesFromOutgoingApprovals.
	spoofNoOverride := &types.TokenCollection{
		ValidTokenIds: valid.ValidTokenIds,
		Invariants:    valid.Invariants,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
			},
		},
	}
	v = types.VerifyStandard(spoofNoOverride, types.StandardNFTs)
	require.True(t, hasViolationCode(v, "NFTS_MINT_MISSING_OVERRIDE"))
}

// ---------------------------------------------------------------------------
// 11. Non-Transferable
// ---------------------------------------------------------------------------
func TestVerifyStandard_NonTransferable(t *testing.T) {
	zeroBurn := zeroBurnAddr(t)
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
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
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
// 12. PaymentLinkV1
// ---------------------------------------------------------------------------
func TestVerifyStandard_PaymentLinkV1(t *testing.T) {
	burnAddr := zeroBurnAddr(t)
	coin := sdk.NewInt64Coin("ubadge", 500)
	valid := &types.TokenCollection{
		ValidTokenIds:         tokenOneRange(),
		CollectionPermissions: fullFrozenAllPermissions(),
		CustomData:            `{"paymentRequest":{"version":2,"kind":"payment-link","obligations":[{"id":"tip"}]}}`,
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
			MaxSupplyPerId:              sdkmath.NewUint(0),
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "payment-v2-tip",
				FromListId:        "Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "!(bb1merchant)",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MustPrioritize:                 true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardPaymentLinkV1))
	// Must NOT match PaymentRequestV2 (reusable link is unbounded).
	require.NotContains(t, types.VerifyAllStandards(valid), types.StandardPaymentRequestV2)

	// Spoof 1: invoice customData kind instead of payment-link.
	spoofInvoiceKind := *valid
	spoofInvoiceKind.CustomData = `{"paymentRequest":{"version":2,"kind":"invoice","obligations":[{"id":"inv"}]}}`
	v := types.VerifyStandard(&spoofInvoiceKind, types.StandardPaymentLinkV1)
	require.True(t, hasViolationCode(v, "PAYMENT_LINK_INVALID_CUSTOM_DATA"))

	// Spoof 2: bounded link (overallMaxNumTransfers == 1 is not reusable).
	spoofBounded := *valid
	boundedAppr := *valid.CollectionApprovals[0]
	boundedCrit := *boundedAppr.ApprovalCriteria
	boundedCrit.MaxNumTransfers = &types.MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)}
	boundedAppr.ApprovalCriteria = &boundedCrit
	spoofBounded.CollectionApprovals = []*types.CollectionApproval{&boundedAppr}
	v = types.VerifyStandard(&spoofBounded, types.StandardPaymentLinkV1)
	require.True(t, hasViolationCode(v, "PAYMENT_LINK_INVALID_APPROVAL"))

	// Spoof 3: archived.
	spoofArchived := *valid
	spoofArchived.IsArchived = true
	v = types.VerifyStandard(&spoofArchived, types.StandardPaymentLinkV1)
	require.True(t, hasViolationCode(v, "PAYMENT_LINK_ARCHIVED"))
}

// ---------------------------------------------------------------------------
// 13. PaymentRequest (v1)
// ---------------------------------------------------------------------------
func TestVerifyStandard_PaymentRequest(t *testing.T) {
	burnAddr := zeroBurnAddr(t)
	coin := sdk.NewInt64Coin("ubadge", 2500)
	window := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(9999999999)}}

	validSpecific := &types.TokenCollection{
		ValidTokenIds:         tokenOneRange(),
		CollectionPermissions: fullFrozenAllPermissions(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			MaxSupplyPerId:              sdkmath.NewUint(1),
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "payment-request-pay",
				FromListId:        "Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "bb1payer",
				TransferTimes:     window,
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        "pr-latch",
					},
					CoinTransfers: []*types.CoinTransfer{
						{To: "bb1merchant", Coins: []*sdk.Coin{&coin}},
					},
				},
			},
			{
				ApprovalId:        "payment-request-deny",
				FromListId:        "Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "bb1payer",
				TransferTimes:     window,
				TokenIds:          fullRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        "pr-latch",
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validSpecific, types.StandardPaymentRequest))

	// Valid public pay-only request (initiatedByListId == "All", 1 approval).
	validPublic := *validSpecific
	publicPay := *validSpecific.CollectionApprovals[0]
	publicPay.InitiatedByListId = "All"
	validPublic.CollectionApprovals = []*types.CollectionApproval{&publicPay}
	require.Empty(t, types.VerifyStandard(&validPublic, types.StandardPaymentRequest))

	// Spoof 1: self-payment (payer == recipient).
	spoofSelfPay := *validSpecific
	selfPay := *validSpecific.CollectionApprovals[0]
	selfPayCrit := *selfPay.ApprovalCriteria
	selfPayCrit.CoinTransfers = []*types.CoinTransfer{{To: "bb1payer", Coins: []*sdk.Coin{&coin}}}
	selfPay.ApprovalCriteria = &selfPayCrit
	spoofSelfPay.CollectionApprovals = []*types.CollectionApproval{&selfPay, validSpecific.CollectionApprovals[1]}
	v := types.VerifyStandard(&spoofSelfPay, types.StandardPaymentRequest)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_V1_SELF_PAYMENT"))

	// Spoof 2: escrow debit (overrideFromWithApproverAddress == true).
	spoofEscrow := *validSpecific
	escrowPay := *validSpecific.CollectionApprovals[0]
	escrowCrit := *escrowPay.ApprovalCriteria
	escrowCrit.CoinTransfers = []*types.CoinTransfer{{
		To:                              "bb1merchant",
		Coins:                           []*sdk.Coin{&coin},
		OverrideFromWithApproverAddress: true,
	}}
	escrowPay.ApprovalCriteria = &escrowCrit
	spoofEscrow.CollectionApprovals = []*types.CollectionApproval{&escrowPay, validSpecific.CollectionApprovals[1]}
	v = types.VerifyStandard(&spoofEscrow, types.StandardPaymentRequest)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_V1_INVALID_PAY_COIN_TRANSFER"))

	// Spoof 3: unfrozen collection permissions.
	spoofUnfrozen := *validSpecific
	spoofUnfrozen.CollectionPermissions = &types.CollectionPermissions{}
	v = types.VerifyStandard(&spoofUnfrozen, types.StandardPaymentRequest)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_V1_UNFROZEN_PERMISSIONS"))

	// Shared AmountTrackerId without MaxSupplyPerId == 1 must fail mutual exclusion.
	noMaxSupply := *validSpecific
	noMaxSupply.Invariants = &types.CollectionInvariants{
		NoCustomOwnershipTimes: true,
		MaxSupplyPerId:         sdkmath.NewUint(0),
	}
	v = types.VerifyStandard(&noMaxSupply, types.StandardPaymentRequest)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_V1_MISSING_MUTUAL_EXCLUSION"))

	// MaxSupplyPerId == 1 without NoCustomOwnershipTimes must fail mutual exclusion.
	customOwnershipTimes := *validSpecific
	customOwnershipTimes.Invariants = &types.CollectionInvariants{
		NoCustomOwnershipTimes: false,
		MaxSupplyPerId:         sdkmath.NewUint(1),
	}
	v = types.VerifyStandard(&customOwnershipTimes, types.StandardPaymentRequest)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_V1_MISSING_MUTUAL_EXCLUSION"))
}

// ---------------------------------------------------------------------------
// 14. PaymentRequestV2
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validSingleUse, types.StandardPaymentRequestV2))

	// Valid 2: multi-payment threshold invoice (OverallMaxNumTransfers == 3, non-resetting).
	validMultiPay := *validSingleUse
	multiAppr := *validSingleUse.CollectionApprovals[0]
	multiCrit := *multiAppr.ApprovalCriteria
	multiCrit.MaxNumTransfers = &types.MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(3)}
	multiAppr.ApprovalCriteria = &multiCrit
	validMultiPay.CollectionApprovals = []*types.CollectionApproval{&multiAppr}
	require.Empty(t, types.VerifyStandard(&validMultiPay, types.StandardPaymentRequestV2))

	// Valid 3: single-use via AutoDeletionOptions.AfterOneUse.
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
					AutoDeletionOptions:            &types.AutoDeletionOptions{AfterOneUse: true},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validAfterOneUse, types.StandardPaymentRequestV2))

	// Valid 4: partial payments with cumulative ApprovalAmounts cap.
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
				},
			},
		},
	}
	v := types.VerifyStandard(spoofUnlimited, types.StandardPaymentRequestV2)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_UNBOUNDED_PAYMENT"))

	// Spoof 2: resetting ResetTimeIntervals on latch.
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coin}}},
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

	// Spoof 4: escrow coinTransfer (overrideFromWithApproverAddress == true).
	spoofEscrow := *validSingleUse
	escrowAppr := *validSingleUse.CollectionApprovals[0]
	escrowCrit := *escrowAppr.ApprovalCriteria
	escrowCrit.CoinTransfers = []*types.CoinTransfer{{
		To:                              "bb1merchant",
		Coins:                           []*sdk.Coin{&coin},
		OverrideFromWithApproverAddress: true,
	}}
	escrowAppr.ApprovalCriteria = &escrowCrit
	spoofEscrow.CollectionApprovals = []*types.CollectionApproval{&escrowAppr}
	v = types.VerifyStandard(&spoofEscrow, types.StandardPaymentRequestV2)
	require.True(t, hasViolationCode(v, "PAYMENT_REQUEST_ESCROW_COIN_TRANSFER"))
}

// ---------------------------------------------------------------------------
// 15. Prediction Market
// ---------------------------------------------------------------------------
func TestVerifyStandard_PredictionMarket(t *testing.T) {
	burnAddr := zeroBurnAddr(t)
	coin := sdk.NewInt64Coin("uusdc", 1)
	valid := &types.TokenCollection{
		ValidTokenIds:         twoTokenRanges(),
		CollectionPermissions: fullFrozenAllPermissions(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         false,
		},
		AliasPaths: []*types.AliasPath{
			validAliasPath("uyes", 1),
			validAliasPath("uno", 2),
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "pm-mint",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          twoTokenRanges(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "Mint", Coins: []*sdk.Coin{&coin}}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							AllowAmountScaling:   true,
							MaxScalingMultiplier: sdkmath.NewUint(math.MaxUint64),
							StartBalances: []*types.Balance{
								{Amount: sdkmath.NewUint(1), TokenIds: twoTokenRanges(), OwnershipTimes: fullRanges()},
							},
						},
					},
				},
			},
			{
				ApprovalId:        "pm-settle-yes",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{{
						Coins:                           []*sdk.Coin{&coin},
						OverrideFromWithApproverAddress: true,
						OverrideToWithInitiator:         true,
					}},
					VotingChallenges: []*types.VotingChallenge{{
						ProposalId:      "pm-yes-prop",
						QuorumThreshold: sdkmath.NewUint(100),
						Voters:          []*types.Voter{{Address: "bb1verifier", Weight: sdkmath.NewUint(1)}},
					}},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardPredictionMarket))

	// Spoof 1: missing 2 alias paths.
	spoofOneAlias := *valid
	spoofOneAlias.AliasPaths = []*types.AliasPath{validAliasPath("uyes", 1)}
	v := types.VerifyStandard(&spoofOneAlias, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INSUFFICIENT_ALIAS_PATHS"))

	// Spoof 2: missing votingChallenges settlement.
	spoofNoSettlement := *valid
	spoofNoSettlement.CollectionApprovals = []*types.CollectionApproval{valid.CollectionApprovals[0]}
	v = types.VerifyStandard(&spoofNoSettlement, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_SETTLEMENT"))

	// Spoof 3: wrong validTokenIds (must be [{1, 2}]).
	spoofOneToken := *valid
	spoofOneToken.ValidTokenIds = tokenOneRange()
	v = types.VerifyStandard(&spoofOneToken, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INVALID_TOKEN_IDS"))

	// Paired mint deposit targeting an external address instead of Mint / MintEscrowAddress must fail.
	pmEscrowAddr := mustBech32Addr(t, 0x61)
	pmExternalDeposit := *valid
	pmExternalDeposit.MintEscrowAddress = pmEscrowAddr
	pmExternalDeposit.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmMintExt := *valid.CollectionApprovals[0]
	pmMintExtCrit := *pmMintExt.ApprovalCriteria
	pmMintExtCrit.CoinTransfers = []*types.CoinTransfer{{To: mustBech32Addr(t, 0x62), Coins: []*sdk.Coin{&coin}}}
	pmMintExt.ApprovalCriteria = &pmMintExtCrit
	pmExternalDeposit.CollectionApprovals[0] = &pmMintExt
	v = types.VerifyStandard(&pmExternalDeposit, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))

	// Paired mint deposit with overrideToWithInitiator == true must fail.
	pmOverrideToInit := pmExternalDeposit
	pmOverrideToInit.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmMintInit := *valid.CollectionApprovals[0]
	pmMintInitCrit := *pmMintInit.ApprovalCriteria
	pmMintInitCrit.CoinTransfers = []*types.CoinTransfer{{
		To:                      "Mint",
		Coins:                   []*sdk.Coin{&coin},
		OverrideToWithInitiator: true,
	}}
	pmMintInit.ApprovalCriteria = &pmMintInitCrit
	pmOverrideToInit.CollectionApprovals[0] = &pmMintInit
	v = types.VerifyStandard(&pmOverrideToInit, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))

	// Paired mint deposit targeting MintEscrowAddress passes.
	pmExplicitEscrow := pmExternalDeposit
	pmExplicitEscrow.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmMintEscrow := *valid.CollectionApprovals[0]
	pmMintEscrowCrit := *pmMintEscrow.ApprovalCriteria
	pmMintEscrowCrit.CoinTransfers = []*types.CoinTransfer{{To: pmEscrowAddr, Coins: []*sdk.Coin{&coin}}}
	pmMintEscrow.ApprovalCriteria = &pmMintEscrowCrit
	pmExplicitEscrow.CollectionApprovals[0] = &pmMintEscrow
	require.Empty(t, types.VerifyStandard(&pmExplicitEscrow, types.StandardPredictionMarket))

	// Valid paired mint with separate equal positive StartBalances entries for YES (1) and NO (2) passes.
	pmSplitEqual := *valid
	pmSplitEqual.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmSplitMint := *valid.CollectionApprovals[0]
	pmSplitCrit := *pmSplitMint.ApprovalCriteria
	pmSplitCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			AllowAmountScaling:   true,
			MaxScalingMultiplier: sdkmath.NewUint(math.MaxUint64),
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(10), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
				{Amount: sdkmath.NewUint(10), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: fullRanges()},
			},
		},
	}
	pmSplitMint.ApprovalCriteria = &pmSplitCrit
	pmSplitEqual.CollectionApprovals[0] = &pmSplitMint
	require.Empty(t, types.VerifyStandard(&pmSplitEqual, types.StandardPredictionMarket))

	// Extra active Mint approval without escrow deposit must fail even when a valid paired mint exists.
	for _, extraFrom := range []string{"Mint", "All", "!AllWithoutMint", "customMintList"} {
		pmExtraMint := *valid
		pmExtraMint.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
		pmExtraMint.CollectionApprovals = append(pmExtraMint.CollectionApprovals, &types.CollectionApproval{
			ApprovalId:        "pm-extra-unbacked-mint",
			FromListId:        extraFrom,
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges(),
			TokenIds:          twoTokenRanges(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
			},
		})
		v = types.VerifyStandard(&pmExtraMint, types.StandardPredictionMarket)
		require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INVALID_MINT_APPROVAL"), "expected extra mint approval with fromListId %q to fail", extraFrom)
	}

	// Unpaired mint (only token ID 1 or only token ID 2) must fail.
	for _, singleId := range [][]*types.UintRange{
		tokenOneRange(),
		{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
	} {
		pmUnpaired := *valid
		pmUnpaired.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
		unpairedMint := *valid.CollectionApprovals[0]
		unpairedCrit := *unpairedMint.ApprovalCriteria
		unpairedCrit.PredeterminedBalances = &types.PredeterminedBalances{
			IncrementedBalances: &types.IncrementedBalances{
				AllowAmountScaling:   true,
				MaxScalingMultiplier: sdkmath.NewUint(math.MaxUint64),
				StartBalances: []*types.Balance{
					{Amount: sdkmath.NewUint(1), TokenIds: singleId, OwnershipTimes: fullRanges()},
				},
			},
		}
		unpairedMint.ApprovalCriteria = &unpairedCrit
		pmUnpaired.CollectionApprovals[0] = &unpairedMint
		v = types.VerifyStandard(&pmUnpaired, types.StandardPredictionMarket)
		require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))
		require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INVALID_MINT_APPROVAL"))
	}

	// Unequal YES vs NO mint amounts must fail.
	pmUnequal := *valid
	pmUnequal.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	unequalMint := *valid.CollectionApprovals[0]
	unequalCrit := *unequalMint.ApprovalCriteria
	unequalCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			AllowAmountScaling:   true,
			MaxScalingMultiplier: sdkmath.NewUint(math.MaxUint64),
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(2), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
				{Amount: sdkmath.NewUint(1), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: fullRanges()},
			},
		},
	}
	unequalMint.ApprovalCriteria = &unequalCrit
	pmUnequal.CollectionApprovals[0] = &unequalMint
	v = types.VerifyStandard(&pmUnequal, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INVALID_MINT_APPROVAL"))

	// Extra unpaired mint alongside a valid paired mint must fail.
	pmExtraUnpaired := *valid
	pmExtraUnpaired.CollectionApprovals = []*types.CollectionApproval{
		valid.CollectionApprovals[0],
		&unequalMint,
		valid.CollectionApprovals[1],
	}
	v = types.VerifyStandard(&pmExtraUnpaired, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_INVALID_MINT_APPROVAL"))

	// Paired mint with positive durationFromTimestamp or allowOverrideTimestamp must fail.
	pmDuration := *valid
	pmDuration.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmMintDur := *valid.CollectionApprovals[0]
	pmMintDurCrit := *pmMintDur.ApprovalCriteria
	pmMintDurPB := *pmMintDurCrit.PredeterminedBalances
	pmMintDurInc := *pmMintDurPB.IncrementedBalances
	pmMintDurInc.DurationFromTimestamp = sdkmath.NewUint(3600)
	pmMintDurPB.IncrementedBalances = &pmMintDurInc
	pmMintDurCrit.PredeterminedBalances = &pmMintDurPB
	pmMintDur.ApprovalCriteria = &pmMintDurCrit
	pmDuration.CollectionApprovals[0] = &pmMintDur
	v = types.VerifyStandard(&pmDuration, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))

	pmOverrideTs := *valid
	pmOverrideTs.CollectionApprovals = append([]*types.CollectionApproval(nil), valid.CollectionApprovals...)
	pmMintOvr := *valid.CollectionApprovals[0]
	pmMintOvrCrit := *pmMintOvr.ApprovalCriteria
	pmMintOvrPB := *pmMintOvrCrit.PredeterminedBalances
	pmMintOvrInc := *pmMintOvrPB.IncrementedBalances
	pmMintOvrInc.AllowOverrideTimestamp = true
	pmMintOvrPB.IncrementedBalances = &pmMintOvrInc
	pmMintOvrCrit.PredeterminedBalances = &pmMintOvrPB
	pmMintOvr.ApprovalCriteria = &pmMintOvrCrit
	pmOverrideTs.CollectionApprovals[0] = &pmMintOvr
	v = types.VerifyStandard(&pmOverrideTs, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_MISSING_PAIRED_MINT"))

	// Archived Prediction Market must fail.
	archivedPM := *valid
	archivedPM.IsArchived = true
	v = types.VerifyStandard(&archivedPM, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_ARCHIVED"))

	// Unfrozen CanArchiveCollection must fail even when collection approvals are frozen.
	unfrozenArchivePM := *valid
	unfrozenArchivePM.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: fullFrozenAllPermissions().CanUpdateCollectionApprovals,
	}
	v = types.VerifyStandard(&unfrozenArchivePM, types.StandardPredictionMarket)
	require.True(t, hasViolationCode(v, "PREDICTION_MARKET_UNFROZEN_ARCHIVE_PERMISSION"))
}

// ---------------------------------------------------------------------------
// 16. Products
// ---------------------------------------------------------------------------
func TestVerifyStandard_Products(t *testing.T) {
	coin := sdk.NewInt64Coin("uusdc", 1000)
	valid := &types.TokenCollection{
		ValidTokenIds: twoTokenRanges(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			DisablePoolCreation:    true,
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "product-purchase-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1store", Coins: []*sdk.Coin{&coin}}},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardProducts))

	// Spoof 1: noCustomOwnershipTimes == false.
	spoofCustomTimes := *valid
	spoofCustomTimes.Invariants = &types.CollectionInvariants{NoCustomOwnershipTimes: false}
	v := types.VerifyStandard(&spoofCustomTimes, types.StandardProducts)
	require.True(t, hasViolationCode(v, "PRODUCTS_CUSTOM_OWNERSHIP_TIMES_ENABLED"))

	// Spoof 2: missing coinTransfers on purchase approval.
	spoofFree := *valid
	freeAppr := *valid.CollectionApprovals[0]
	freeCrit := *freeAppr.ApprovalCriteria
	freeCrit.CoinTransfers = nil
	freeAppr.ApprovalCriteria = &freeCrit
	spoofFree.CollectionApprovals = []*types.CollectionApproval{&freeAppr}
	v = types.VerifyStandard(&spoofFree, types.StandardProducts)
	require.True(t, hasViolationCode(v, "PRODUCTS_MISSING_COIN_TRANSFERS"))

	// Spoof 3: archived.
	spoofArchived := *valid
	spoofArchived.IsArchived = true
	v = types.VerifyStandard(&spoofArchived, types.StandardProducts)
	require.True(t, hasViolationCode(v, "PRODUCTS_ARCHIVED"))
}

// ---------------------------------------------------------------------------
// 17. Smart Token
// ---------------------------------------------------------------------------
func TestVerifyStandard_SmartToken(t *testing.T) {
	backingAddr := mustBech32Addr(t, 0x31)
	valid := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath: validBackedPath(backingAddr),
		},
		AliasPaths: []*types.AliasPath{validAliasPath("uvbadge", 1)},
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
		AliasPaths:          valid.AliasPaths,
		CollectionApprovals: valid.CollectionApprovals,
	}
	v := types.VerifyStandard(spoofNoPath, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_MISSING_BACKED_PATH"))

	// Spoof 2: unbacked Mint approval present.
	spoofUnbackedMint := &types.TokenCollection{
		Invariants: valid.Invariants,
		AliasPaths: valid.AliasPaths,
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

	// Spoof 3: second backed approval missing MustPrioritize (bypass vector!).
	spoofBypass := &types.TokenCollection{
		Invariants: valid.Invariants,
		AliasPaths: valid.AliasPaths,
		CollectionApprovals: []*types.CollectionApproval{
			valid.CollectionApprovals[0],
			{
				ApprovalId:        "backed-bypass",
				FromListId:        "AllWithoutMint",
				ToListId:          backingAddr,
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
	v = types.VerifyStandard(spoofBypass, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_UNPRIORITIZED_BACKED_APPROVAL"))

	// Spoof 4: missing alias path (JS verifySmartToken parity).
	spoofNoAlias := *valid
	spoofNoAlias.AliasPaths = nil
	v = types.VerifyStandard(&spoofNoAlias, types.StandardSmartToken)
	require.True(t, hasViolationCode(v, "SMART_TOKEN_MISSING_ALIAS_PATH"))
}

// ---------------------------------------------------------------------------
// 18. Spendable Credit
// ---------------------------------------------------------------------------
func TestVerifyStandard_SpendableCredit(t *testing.T) {
	coin := sdk.NewInt64Coin("ubadge", 10)
	burnAddr := zeroBurnAddr(t)
	valid := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes:      true,
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		CollectionPermissions: fullFrozenAllPermissions(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "spendable-purchase",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1issuer", Coins: []*sdk.Coin{&coin}}},
				},
			},
			{
				ApprovalId:        "spendable-consume",
				FromListId:        "!Mint",
				ToListId:          burnAddr,
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					RequireFromEqualsInitiatedBy: true,
					MustPrioritize:               true,
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(valid, types.StandardSpendableCredit))

	// Spoof 1: forceful post-mint confiscation enabled.
	spoofForceful := *valid
	spoofForceful.Invariants = &types.CollectionInvariants{
		NoCustomOwnershipTimes:      true,
		NoForcefulPostMintTransfers: false,
		DisablePoolCreation:         true,
	}
	v := types.VerifyStandard(&spoofForceful, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_FORCEFUL_TRANSFERS_ALLOWED"))

	// Spoof 2: missing redemption path.
	spoofNoRedeem := *valid
	spoofNoRedeem.CollectionApprovals = []*types.CollectionApproval{valid.CollectionApprovals[0]}
	v = types.VerifyStandard(&spoofNoRedeem, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_MISSING_REDEMPTION_APPROVAL"))

	// Spoof 3: unfrozen terms.
	spoofUnfrozen := *valid
	spoofUnfrozen.CollectionPermissions = &types.CollectionPermissions{}
	v = types.VerifyStandard(&spoofUnfrozen, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_UNFROZEN_APPROVALS"))

	// Spoof 4: wrapped spendable credit with aliasPath (JS inspectSpendableCredit rejects).
	spoofWrapped := *valid
	spoofWrapped.AliasPaths = []*types.AliasPath{validAliasPath("uwrap", 1)}
	v = types.VerifyStandard(&spoofWrapped, types.StandardSpendableCredit)
	require.True(t, hasViolationCode(v, "SPENDABLE_CREDIT_HAS_CONVERSION_PATHS"))
}

// ---------------------------------------------------------------------------
// 19. Subscriptions
// ---------------------------------------------------------------------------
func TestVerifyStandard_Subscriptions(t *testing.T) {
	coin := sdk.NewInt64Coin("uusdc", 1000)
	validDuration := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		Invariants:    &types.CollectionInvariants{NoCustomOwnershipTimes: false},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "subscription-tier-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1creator", Coins: []*sdk.Coin{&coin}}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances: []*types.Balance{
								{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
							},
							DurationFromTimestamp:  sdkmath.NewUint(2_592_000_000),
							AllowOverrideTimestamp: true,
						},
					},
				},
			},
		},
	}
	require.Empty(t, types.VerifyStandard(validDuration, types.StandardSubscriptions))

	validRecurring := &types.TokenCollection{
		ValidTokenIds: tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "recurring-sub",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances: []*types.Balance{
								{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
							},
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
		ValidTokenIds: tokenOneRange(),
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "plain-mint",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRanges(),
				TokenIds:          tokenOneRange(),
				OwnershipTimes:    fullRanges(),
				ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
			},
		},
	}
	v := types.VerifyStandard(spoofNoDuration, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_MISSING_DURATION"))

	// Spoof 2: noCustomOwnershipTimes == true.
	spoofNoCustom := *validDuration
	spoofNoCustom.Invariants = &types.CollectionInvariants{NoCustomOwnershipTimes: true}
	v = types.VerifyStandard(&spoofNoCustom, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_CUSTOM_OWNERSHIP_TIMES_DISABLED"))

	// Spoof 3: conflicting durationFromTimestamp + recurringOwnershipTimes (JS mutual-exclusivity check).
	spoofConflict := *validDuration
	conflictAppr := *validDuration.CollectionApprovals[0]
	conflictCrit := *conflictAppr.ApprovalCriteria
	conflictCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
			},
			DurationFromTimestamp:  sdkmath.NewUint(2_592_000_000),
			AllowOverrideTimestamp: true,
			RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
				StartTime:      sdkmath.NewUint(1000),
				IntervalLength: sdkmath.NewUint(86400000),
			},
		},
	}
	conflictAppr.ApprovalCriteria = &conflictCrit
	spoofConflict.CollectionApprovals = []*types.CollectionApproval{&conflictAppr}
	v = types.VerifyStandard(&spoofConflict, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_CONFLICTING_TIME_METHODS"))

	// Spoof 4: allowOverrideTimestamp == false (cannot renew).
	spoofNoRenew := *validDuration
	noRenewAppr := *validDuration.CollectionApprovals[0]
	noRenewCrit := *noRenewAppr.ApprovalCriteria
	noRenewCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
			},
			DurationFromTimestamp:  sdkmath.NewUint(2_592_000_000),
			AllowOverrideTimestamp: false,
		},
	}
	noRenewAppr.ApprovalCriteria = &noRenewCrit
	spoofNoRenew.CollectionApprovals = []*types.CollectionApproval{&noRenewAppr}
	v = types.VerifyStandard(&spoofNoRenew, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_MISSING_ALLOW_OVERRIDE_TIMESTAMP"))

	// Additional active Mint approval missing predeterminedBalances.incrementedBalances must be flagged.
	extraUnboundedMint := *validDuration
	extraUnboundedMint.CollectionApprovals = []*types.CollectionApproval{
		validDuration.CollectionApprovals[0],
		{
			ApprovalId:        "extra-mint-no-predetermined",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges(),
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		},
	}
	v = types.VerifyStandard(&extraUnboundedMint, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_MISSING_INCREMENTED_BALANCES"))

	// Additional active Mint approval with incrementedBalances but neither duration nor recurring must be flagged.
	extraNoTimeMethod := *validDuration
	extraNoTimeMethod.CollectionApprovals = []*types.CollectionApproval{
		validDuration.CollectionApprovals[0],
		{
			ApprovalId:        "extra-mint-no-duration",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRanges(),
			TokenIds:          tokenOneRange(),
			OwnershipTimes:    fullRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances: []*types.Balance{
							{Amount: sdkmath.NewUint(1), TokenIds: tokenOneRange(), OwnershipTimes: fullRanges()},
						},
					},
				},
			},
		},
	}
	v = types.VerifyStandard(&extraNoTimeMethod, types.StandardSubscriptions)
	require.True(t, hasViolationCode(v, "SUBSCRIPTION_MISSING_DURATION"))
}

// ---------------------------------------------------------------------------
// 20. Vault
// ---------------------------------------------------------------------------
func TestVerifyStandard_Vault(t *testing.T) {
	backingAddr := mustBech32Addr(t, 0x41)
	vaultPerms := &types.CollectionPermissions{
		CanArchiveCollection: []*types.ActionPermission{
			{
				PermanentlyPermittedTimes: []*types.UintRange{},
				PermanentlyForbiddenTimes: fullRanges(),
			},
		},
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
		ValidTokenIds: tokenOneRange(),
		Invariants: &types.CollectionInvariants{
			CosmosCoinBackedPath:        validBackedPath(backingAddr),
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		AliasPaths:            []*types.AliasPath{validAliasPath("uvault", 1)},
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
	spoofHoneypot := *valid
	spoofHoneypot.Standards = []string{types.StandardVault}
	spoofHoneypot.CollectionApprovals = []*types.CollectionApproval{deposit}
	v := types.VerifyStandard(&spoofHoneypot, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_MISSING_WITHDRAWAL_APPROVAL"))
	require.NotContains(t, types.VerifyAllStandards(&spoofHoneypot), types.StandardVault)

	// Spoof 2: unfrozen approvals.
	spoofUnfrozen := *valid
	spoofUnfrozen.CollectionPermissions = &types.CollectionPermissions{}
	v = types.VerifyStandard(&spoofUnfrozen, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_UNFROZEN_APPROVALS"))

	// Spoof 3: forceful post-mint transfers allowed.
	spoofForceful := *valid
	spoofForceful.Invariants = &types.CollectionInvariants{
		CosmosCoinBackedPath:        validBackedPath(backingAddr),
		NoForcefulPostMintTransfers: false,
	}
	v = types.VerifyStandard(&spoofForceful, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_FORCEFUL_TRANSFERS_ALLOWED"))

	// Spoof 4: extra backed approval missing MustPrioritize.
	spoofUnprioritized := *valid
	spoofUnprioritized.CollectionApprovals = []*types.CollectionApproval{
		deposit,
		withdraw,
		{
			ApprovalId:        "extra-backed-bypass",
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
	}
	v = types.VerifyStandard(&spoofUnprioritized, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_UNPRIORITIZED_BACKED_APPROVAL"))

	// Unfrozen CanArchiveCollection permission must fail Vault verification.
	unfrozenArchive := *valid
	unfrozenArchive.CollectionPermissions = &types.CollectionPermissions{
		CanUpdateCollectionApprovals: vaultPerms.CanUpdateCollectionApprovals,
	}
	v = types.VerifyStandard(&unfrozenArchive, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_UNFROZEN_ARCHIVE_PERMISSION"))

	// Archived collection must fail Vault verification.
	archivedVault := *valid
	archivedVault.IsArchived = true
	v = types.VerifyStandard(&archivedVault, types.StandardVault)
	require.True(t, hasViolationCode(v, "VAULT_ARCHIVED"))
}

// ---------------------------------------------------------------------------
// Burn Address HRP, Negated AllWithout, and Custom AddressList Handling
// ---------------------------------------------------------------------------
func TestVerifyStandard_BurnAddressRequiresConfiguredHRP(t *testing.T) {
	zeroBytes := make([]byte, 20)
	deadBytes := make([]byte, 20)
	deadBytes[18] = 0xde
	deadBytes[19] = 0xad

	bbZero := mustBech32WithHRP(t, "bb", zeroBytes)
	bbDead := mustBech32WithHRP(t, "bb", deadBytes)
	cosmosZero := mustBech32WithHRP(t, "cosmos", zeroBytes)
	cosmosDead := mustBech32WithHRP(t, "cosmos", deadBytes)
	osmoZero := mustBech32WithHRP(t, "osmo", zeroBytes)
	osmoDead := mustBech32WithHRP(t, "osmo", deadBytes)

	makeNonTransferableWithBurn := func(toAddr string) *types.TokenCollection {
		return &types.TokenCollection{
			CollectionPermissions: fullFrozenPostMintPermissions(),
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "holder-burn",
					FromListId:        "AllWithoutMint",
					ToListId:          toAddr,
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
	}

	require.Empty(t, types.VerifyStandard(makeNonTransferableWithBurn(bbZero), types.StandardNonTransferable))
	require.Empty(t, types.VerifyStandard(makeNonTransferableWithBurn(bbDead), types.StandardNonTransferable))

	for _, foreign := range []string{cosmosZero, cosmosDead, osmoZero, osmoDead} {
		v := types.VerifyStandard(makeNonTransferableWithBurn(foreign), types.StandardNonTransferable)
		require.True(t, hasViolationCode(v, "NON_TRANSFERABLE_POST_MINT_APPROVAL"), "foreign HRP burn address %q must be rejected", foreign)
	}
}

func TestVerifyStandard_NegatedAllWithoutAndCustomAddressLists(t *testing.T) {
	backingAddr := mustBech32Addr(t, 0x91)
	otherAddr := mustBech32Addr(t, 0x92)

	baseVault := func() *types.TokenCollection {
		return &types.TokenCollection{
			ValidTokenIds: tokenOneRange(),
			Invariants: &types.CollectionInvariants{
				CosmosCoinBackedPath:        validBackedPath(backingAddr),
				NoForcefulPostMintTransfers: true,
				DisablePoolCreation:         true,
			},
			AliasPaths: []*types.AliasPath{validAliasPath("uvault", 1)},
			CollectionPermissions: &types.CollectionPermissions{
				CanArchiveCollection: []*types.ActionPermission{{
					PermanentlyForbiddenTimes: fullRanges(),
				}},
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
			},
			CollectionApprovals: []*types.CollectionApproval{
				{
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
				},
				{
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
				},
			},
		}
	}

	require.Empty(t, types.VerifyStandard(baseVault(), types.StandardVault))

	// 1. Negated AllWithout expressions containing Mint and custom stored list IDs in FromListId
	// must be flagged as potential unbacked Mint approvals.
	for _, fromId := range []string{
		"!AllWithout" + otherAddr + ":Mint",
		"!(AllWithout" + otherAddr + ":Mint)",
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"customMintList",
		"!customMintList",
	} {
		col := baseVault()
		col.CollectionApprovals = append(col.CollectionApprovals, &types.CollectionApproval{
			ApprovalId:        "extra-approval",
			FromListId:        fromId,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRanges(),
			TokenIds:          fullRanges(),
			OwnershipTimes:    fullRanges(),
		})
		v := types.VerifyStandard(col, types.StandardVault)
		require.True(t, hasViolationCode(v, "VAULT_UNBACKED_MINT_APPROVAL"), "expected FromListId %q to trigger VAULT_UNBACKED_MINT_APPROVAL", fromId)
		sv := types.VerifyStandard(col, types.StandardSmartToken)
		require.True(t, hasViolationCode(sv, "SMART_TOKEN_UNBACKED_MINT_APPROVAL"), "expected FromListId %q to trigger SMART_TOKEN_UNBACKED_MINT_APPROVAL", fromId)
	}

	// 2. First-match permission rule permitting updates for !AllWithout<addr>:Mint,
	// !AllWithoutMint, or a custom stored list ID between post-mint forbid and Mint forbid
	// must prevent isCollectionApprovalsFullyFrozen from returning true.
	for _, permFromId := range []string{
		"!AllWithout" + otherAddr + ":Mint",
		"!(AllWithout" + otherAddr + ":Mint)",
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"customMintList",
	} {
		col := baseVault()
		col.CollectionPermissions.CanUpdateCollectionApprovals = []*types.CollectionApprovalPermission{
			fullFrozenPostMintPermissions().CanUpdateCollectionApprovals[0],
			{
				FromListId:                permFromId,
				ToListId:                  "All",
				InitiatedByListId:         "All",
				ApprovalId:                "All",
				TransferTimes:             fullRanges(),
				TokenIds:                  fullRanges(),
				OwnershipTimes:            fullRanges(),
				PermanentlyPermittedTimes: fullRanges(),
			},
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
		}
		v := types.VerifyStandard(col, types.StandardVault)
		require.True(t, hasViolationCode(v, "VAULT_UNFROZEN_APPROVALS"), "expected permitting rule with FromListId %q to fail VAULT_UNFROZEN_APPROVALS", permFromId)
	}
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
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
				},
			},
		},
	}
	require.Equal(t, []string{types.StandardNFTs, types.StandardNonTransferable}, types.VerifyAllStandards(unclaimedNFT))

	// Collection claiming ALL 20 standards while structurally qualifying for NONE.
	spoofAll := &types.TokenCollection{
		Standards: append([]string(nil), types.CanonicalVerifiableStandards...),
	}
	require.Nil(t, types.VerifyAllStandards(spoofAll))
}

func TestVerifyStandards_NilSafetyAndDeterminism(t *testing.T) {
	require.Nil(t, types.VerifyAllStandards(nil))
	require.Equal(t, "COLLECTION_NIL", types.VerifyStandard(nil, types.StandardNFTs)[0].Code)

	tricky := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{nil, {}},
		CustomData:    "{invalid-json",
		AliasPaths:    []*types.AliasPath{nil, {Denom: "x", Conversion: &types.ConversionWithoutDenom{SideB: []*types.Balance{nil}}}},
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
			CanDeleteCollection:    []*types.ActionPermission{nil, {}},
			CanUpdateValidTokenIds: []*types.TokenIdsActionPermission{nil, {}},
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
					CoinTransfers:    []*types.CoinTransfer{nil, {To: "bb1y", Coins: []*sdk.Coin{nil, {Denom: "ubadge"}}}},
					VotingChallenges: []*types.VotingChallenge{nil, {Voters: []*types.Voter{nil, {}}}},
					MaxNumTransfers: &types.MaxNumTransfers{
						ResetTimeIntervals: &types.ResetTimeIntervals{},
					},
					ApprovalAmounts: &types.ApprovalAmounts{
						ResetTimeIntervals: &types.ResetTimeIntervals{},
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:           []*types.Balance{nil, {}},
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
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: "bb1treasury", Coins: []*sdk.Coin{&coin}}},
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
					OverridesFromOutgoingApprovals: true,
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
