package keeper_test

import (
	"math"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkmath "cosmossdk.io/math"
)

func AssertUintsEqual(s testSuiteProvider, expected sdkmath.Uint, actual sdkmath.Uint) {
	suite := s.baseSuite()
	suite.Require().Equal(expected.Equal(actual), true, "Uints not equal %s %s", expected.String(), actual.String())
}

func AssertUintRangesEqual(s testSuiteProvider, expected []*types.UintRange, actual []*types.UintRange) {
	suite := s.baseSuite()
	remainingOne, _ := types.RemoveUintRangesFromUintRanges(actual, expected)
	remainingTwo, _ := types.RemoveUintRangesFromUintRanges(expected, actual)
	suite.Require().Equal(len(remainingOne), 0, "UintRanges not equal %s %s", expected, actual)
	suite.Require().Equal(len(remainingTwo), 0, "UintRanges not equal %s %s", expected, actual)
}

func AssertBalancesEqual(s testSuiteProvider, expected []*types.Balance, actual []*types.Balance) {
	suite := s.baseSuite()
	// suite.Require().Equal(len(expected), len(actual), "Balances length not equal %d %d", len(expected), len(actual))

	err := *new(error)
	for _, balance := range expected {
		actual, err = types.SubtractBalance(suite.ctx, actual, balance, false)
		suite.Require().Nil(err, "Underflow error comparing balances: %s")
	}

	suite.Require().Equal(len(actual), 0, "Balances not equal %s %s", expected, actual)
}

func GetFullUintRanges() []*types.UintRange {
	return []*types.UintRange{
		{
			Start: sdkmath.NewUint(1),
			End:   sdkmath.NewUint(math.MaxUint64),
		},
	}
}

func GetBottomHalfUintRanges() []*types.UintRange {
	return []*types.UintRange{
		{
			Start: sdkmath.NewUint(1),
			End:   sdkmath.NewUint(math.MaxUint32),
		},
	}
}

func GetTopHalfUintRanges() []*types.UintRange {
	return []*types.UintRange{
		{
			Start: sdkmath.NewUint(math.MaxUint32 + 1),
			End:   sdkmath.NewUint(math.MaxUint64),
		},
	}
}

func GetOneUintRange() []*types.UintRange {
	return []*types.UintRange{
		{
			Start: sdkmath.NewUint(1),
			End:   sdkmath.NewUint(1),
		},
	}
}

func GetTwoUintRanges() []*types.UintRange {
	return []*types.UintRange{
		{
			Start: sdkmath.NewUint(2),
			End:   sdkmath.NewUint(2),
		},
	}
}

func GetCollectionsToCreate() []*types.MsgNewCollection {
	collectionsToCreate := []*types.MsgNewCollection{
		{
			Creator: bob,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ToListId:          "AllWithoutMint",
					FromListId:        "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),
					ApprovalId:        "test",
					ApprovalCriteria: &types.ApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(1000),
							AmountTrackerId:        "test-tracker",
						},
						ApprovalAmounts: &types.ApprovalAmounts{
							PerFromAddressApprovalAmount: sdkmath.NewUint(1),
							AmountTrackerId:              "test-tracker",
						},
					},
				}},
			DefaultIncomingApprovals: []*types.UserIncomingApproval{
				{
					FromListId:        "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),

					ApprovalId: "test",
					ApprovalCriteria: &types.IncomingApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(1000),
							AmountTrackerId:        "test-tracker",
						},
						ApprovalAmounts: &types.ApprovalAmounts{
							PerFromAddressApprovalAmount: sdkmath.NewUint(1),
							AmountTrackerId:              "test-tracker",
						},
					},
				},
			},
			DefaultOutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),

					ApprovalId: "test",
					ApprovalCriteria: &types.OutgoingApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(1000),
							AmountTrackerId:        "test-tracker",
						},
						ApprovalAmounts: &types.ApprovalAmounts{
							PerFromAddressApprovalAmount: sdkmath.NewUint(1),
							AmountTrackerId:              "test-tracker",
						},
					},
				},
			},

			TokensToCreate: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetFullUintRanges(),
					OwnershipTimes: GetFullUintRanges(),
				},
			},
			Permissions: &types.CollectionPermissions{
				CanArchiveCollection:         []*types.ActionPermission{},
				CanUpdateStandards:           []*types.ActionPermission{},
				CanUpdateCustomData:          []*types.ActionPermission{},
				CanDeleteCollection:          []*types.ActionPermission{},
				CanUpdateManager:             []*types.ActionPermission{},
				CanUpdateCollectionMetadata:  []*types.ActionPermission{},
				CanUpdateTokenMetadata:       []*types.TokenIdsActionPermission{},
				CanUpdateCollectionApprovals: []*types.CollectionApprovalPermission{},
				CanUpdateValidTokenIds: []*types.TokenIdsActionPermission{
					{
						PermanentlyPermittedTimes: GetFullUintRanges(),
					},
				},
			},
		},
	}

	return collectionsToCreate
}

func GetTransferableCollectionToCreateAllMintedToCreator(creator string) []*types.MsgNewCollection {
	collectionsToCreate := GetCollectionsToCreate()
	collectionsToCreate[0].CollectionApprovals[0].ApprovalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount = sdkmath.NewUint(uint64(math.MaxUint64))
	collectionsToCreate[0].CollectionApprovals = append([]*types.CollectionApproval{{

		ToListId:          "AllWithoutMint",
		FromListId:        "Mint",
		InitiatedByListId: "AllWithoutMint",

		TransferTimes:  GetFullUintRanges(),
		TokenIds:       GetFullUintRanges(),
		OwnershipTimes: GetFullUintRanges(),
		ApprovalId:     "mint-test",
		ApprovalCriteria: &types.ApprovalCriteria{
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(1000),
				AmountTrackerId:        "mint-test-tracker",
			},
			ApprovalAmounts: &types.ApprovalAmounts{
				PerFromAddressApprovalAmount: sdkmath.NewUint(1000),
				AmountTrackerId:              "mint-test-tracker",
			},
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
		},
	},
	}, collectionsToCreate[0].CollectionApprovals...,
	)

	// Only add transfers if invariants are not set (invariants are set after this function is called)
	// If invariants will be set, transfers should be empty to comply with the rule that no normal mint transfers are allowed
	// The caller should clear transfers after setting invariants if needed
	collectionsToCreate[0].Transfers = []*types.Transfer{
		{
			From:        "Mint",
			ToAddresses: []string{creator},
			Balances: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetFullUintRanges(),
					OwnershipTimes: GetFullUintRanges(),
				},
			},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{
					ApprovalId:      GetBobApproval().ApprovalId,
					ApprovalLevel:   "collection",
					ApproverAddress: "",
					Version:         sdkmath.NewUint(0),
				},
				{
					ApprovalId:      "mint-test",
					ApprovalLevel:   "collection",
					ApproverAddress: "",
					Version:         sdkmath.NewUint(0),
				},
			},
		},
	}

	return collectionsToCreate
}
