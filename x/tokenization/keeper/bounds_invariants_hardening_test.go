package keeper_test

import (
	"bytes"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestPrecalculateBalances_NoCustomOwnershipTimesCreationAndTransferEnforcement(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wctx := sdk.WrapSDKContext(suite.ctx)
	fullTimes := GetFullUintRanges()
	customTimes := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}}
	tokenOne := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	tokenTwo := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}

	newOrderMethod := func() *types.PredeterminedOrderCalculationMethod {
		return &types.PredeterminedOrderCalculationMethod{
			UseOverallNumTransfers: true,
		}
	}

	makeCollectionMsg := func(pb *types.PredeterminedBalances) *types.MsgUniversalUpdateCollection {
		return &types.MsgUniversalUpdateCollection{
			Creator:             bob,
			CollectionId:        sdkmath.ZeroUint(),
			UpdateValidTokenIds: true,
			ValidTokenIds:       tokenOne,
			UpdateManager:       true,
			Manager:             bob,
			Invariants: &types.InvariantsAddObject{
				NoCustomOwnershipTimes: true,
				MaxSupplyPerId:         sdkmath.NewUint(1),
			},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "mint-precalc",
					FromListId:        types.MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullTimes,
					TokenIds:          tokenOne,
					OwnershipTimes:    fullTimes,
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(10),
							AmountTrackerId:        "mint-tracker",
						},
						PredeterminedBalances: pb,
					},
				},
			},
		}
	}

	// 1. Creation-time rejection for all predetermined-balance shapes that can emit custom ownership times.
	invalidCreationCases := []struct {
		name string
		pb   *types.PredeterminedBalances
	}{
		{
			name: "manual balances with custom ownership times",
			pb: &types.PredeterminedBalances{
				OrderCalculationMethod: newOrderMethod(),
				ManualBalances: []*types.ManualBalances{
					{
						Balances: []*types.Balance{
							{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: customTimes},
						},
					},
				},
			},
		},
		{
			name: "incremented startBalances with custom ownership times",
			pb: &types.PredeterminedBalances{
				OrderCalculationMethod: newOrderMethod(),
				IncrementedBalances: &types.IncrementedBalances{
					StartBalances: []*types.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: customTimes},
					},
				},
			},
		},
		{
			name: "incremented durationFromTimestamp > 0",
			pb: &types.PredeterminedBalances{
				OrderCalculationMethod: newOrderMethod(),
				IncrementedBalances: &types.IncrementedBalances{
					StartBalances: []*types.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: fullTimes},
					},
					DurationFromTimestamp: sdkmath.NewUint(1000),
				},
			},
		},
		{
			name: "incremented incrementOwnershipTimesBy > 0",
			pb: &types.PredeterminedBalances{
				OrderCalculationMethod: newOrderMethod(),
				IncrementedBalances: &types.IncrementedBalances{
					StartBalances: []*types.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: fullTimes},
					},
					IncrementOwnershipTimesBy: sdkmath.NewUint(10),
				},
			},
		},
		{
			name: "incremented recurringOwnershipTimes configured",
			pb: &types.PredeterminedBalances{
				OrderCalculationMethod: newOrderMethod(),
				IncrementedBalances: &types.IncrementedBalances{
					StartBalances: []*types.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: fullTimes},
					},
					RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
						StartTime:          sdkmath.NewUint(1000),
						IntervalLength:     sdkmath.NewUint(500),
						ChargePeriodLength: sdkmath.NewUint(100),
					},
				},
			},
		},
	}

	for _, tc := range invalidCreationCases {
		t.Run("creation_rejects_"+tc.name, func(t *testing.T) {
			_, err := suite.msgServer.UniversalUpdateCollection(wctx, makeCollectionMsg(tc.pb))
			require.Error(t, err, "expected creation rejection for %s", tc.name)
		})
	}

	// 2. Transfer-time enforcement: even if a collection already exists in store with
	// NoCustomOwnershipTimes == true and MaxSupplyPerId == 1 and a precalc approval that
	// produces custom ownership times, MsgTransferTokens must reject it before mutating balances.
	legacyColId := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx)
	require.NoError(t, suite.app.TokenizationKeeper.IncrementNextCollectionId(suite.ctx))
	legacyCol := &types.TokenCollection{
		CollectionId:          legacyColId,
		ValidTokenIds:         tokenOne,
		Manager:               bob,
		CreatedBy:             bob,
		MintEscrowAddress:     sdk.AccAddress(bytes.Repeat([]byte{0x44}, 20)).String(),
		CollectionPermissions: &types.CollectionPermissions{},
		DefaultBalances:       &types.UserBalanceStore{},
		Invariants: &types.CollectionInvariants{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1),
		},
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "legacy-custom-time-precalc",
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    fullTimes,
				Version:           sdkmath.NewUint(1),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "legacy-tracker",
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						OrderCalculationMethod: newOrderMethod(),
						ManualBalances: []*types.ManualBalances{
							{
								Balances: []*types.Balance{
									{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: customTimes},
								},
							},
						},
					},
				},
			},
		},
	}
	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, legacyCol, true))

	_, err := suite.msgServer.TransferTokens(wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: legacyColId,
		Transfers: []*types.Transfer{
			{
				From:        types.MintAddress,
				ToAddresses: []string{alice},
				Balances:    []*types.Balance{},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "legacy-custom-time-precalc",
					ApprovalLevel: "collection",
					Version:       sdkmath.NewUint(1),
				},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{
						ApprovalId:    "legacy-custom-time-precalc",
						ApprovalLevel: "collection",
						Version:       sdkmath.NewUint(1),
					},
				},
			},
		},
	})
	require.Error(t, err, "transfer-time precalculation must enforce NoCustomOwnershipTimes")

	aliceBal, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(suite.ctx, legacyCol, alice)
	require.NoError(t, err)
	require.Empty(t, aliceBal.Balances, "rejected precalculation transfer must not mint tokens")

	// 3. Valid full-range precalculation with multiple recipients must NOT mutate shared transfer.Balances
	// and must deliver distinct precalculated balances per recipient.
	createRes, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:             bob,
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       tokenTwo,
		UpdateManager:       true,
		Manager:             bob,
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes: true,
			MaxSupplyPerId:         sdkmath.NewUint(1),
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "multi-recipient-precalc",
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenTwo,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(2),
						AmountTrackerId:        "multi-tracker",
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						OrderCalculationMethod: newOrderMethod(),
						ManualBalances: []*types.ManualBalances{
							{
								Balances: []*types.Balance{
									{Amount: sdkmath.NewUint(1), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: fullTimes},
								},
							},
							{
								Balances: []*types.Balance{
									{Amount: sdkmath.NewUint(1), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: fullTimes},
								},
							},
						},
					},
				},
			},
		},
	})
	require.NoError(t, err)

	col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, createRes.CollectionId)
	require.True(t, found)
	precalcVer := col.CollectionApprovals[0].Version

	sharedTransfer := &types.Transfer{
		From:        types.MintAddress,
		ToAddresses: []string{alice, charlie},
		Balances:    []*types.Balance{},
		PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
			ApprovalId:    "multi-recipient-precalc",
			ApprovalLevel: "collection",
			Version:       precalcVer,
		},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
			{
				ApprovalId:    "multi-recipient-precalc",
				ApprovalLevel: "collection",
				Version:       precalcVer,
			},
		},
	}

	_, err = suite.msgServer.TransferTokens(wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: createRes.CollectionId,
		Transfers:    []*types.Transfer{sharedTransfer},
	})
	require.NoError(t, err)
	require.Empty(t, sharedTransfer.Balances, "shared transfer.Balances must not be mutated during per-recipient precalculation")

	aliceBal, _, err = suite.app.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(suite.ctx, col, alice)
	require.NoError(t, err)
	require.Len(t, aliceBal.Balances, 1)
	require.Equal(t, sdkmath.NewUint(1), aliceBal.Balances[0].TokenIds[0].Start)

	charlieBal, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(suite.ctx, col, charlie)
	require.NoError(t, err)
	require.Len(t, charlieBal.Balances, 1)
	require.Equal(t, sdkmath.NewUint(2), charlieBal.Balances[0].TokenIds[0].Start)

	// 4. User-level approval update must also reject predetermined balances with custom ownership times
	// when collection.Invariants.NoCustomOwnershipTimes == true.
	_, err = suite.msgServer.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
		Creator:                 alice,
		CollectionId:            createRes.CollectionId,
		UpdateOutgoingApprovals: true,
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ApprovalId:        "user-custom-time-precalc",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenTwo,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        "user-tracker",
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						OrderCalculationMethod: newOrderMethod(),
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances: []*types.Balance{
								{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: fullTimes},
							},
							DurationFromTimestamp: sdkmath.NewUint(500),
						},
					},
				},
			},
		},
	})
	require.Error(t, err, "user outgoing approval with custom-time predetermined balances must be rejected")
}

func TestTransferTokens_EmptyBalancesAndEmptyRecipientsRejectedWithoutSideEffects(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wctx := sdk.WrapSDKContext(suite.ctx)
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, sdkmath.NewUint(1))
	require.True(t, found)

	// Record event count before attempting invalid transfers
	freshRecipient := sdk.AccAddress(bytes.Repeat([]byte{0x99}, 20)).String()
	recipientKey := keeper.ConstructBalanceKey(freshRecipient, sdkmath.NewUint(1))
	_, storedBefore := suite.app.TokenizationKeeper.GetUserBalanceFromStore(suite.ctx, recipientKey)
	require.False(t, storedBefore)

	freshCtx := suite.ctx.WithEventManager(sdk.NewEventManager())
	freshWCtx := sdk.WrapSDKContext(freshCtx)

	// 1. Empty balances (non-precalc) must fail with zero events and no balance store entry created for recipient.
	_, err := suite.msgServer.TransferTokens(freshWCtx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        bob,
				ToAddresses: []string{freshRecipient},
				Balances:    []*types.Balance{},
			},
		},
	})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrInvalidTransfers)
	require.Empty(t, freshCtx.EventManager().Events(), "rejected empty-balance transfer must not emit events")

	_, recipientStored := suite.app.TokenizationKeeper.GetUserBalanceFromStore(freshCtx, recipientKey)
	require.False(t, recipientStored, "rejected empty-balance transfer must not write KVStore entries")

	// 2. Empty recipients must fail with zero events and no KVStore writes.
	freshCtx2 := suite.ctx.WithEventManager(sdk.NewEventManager())
	freshWCtx2 := sdk.WrapSDKContext(freshCtx2)

	_, err = suite.msgServer.TransferTokens(freshWCtx2, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        bob,
				ToAddresses: []string{},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
			},
		},
	})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrInvalidTransfers)
	require.Empty(t, freshCtx2.EventManager().Events(), "rejected empty-recipient transfer must not emit events")

	// 3. DeductAndGetUserApprovals fails closed when passed empty or zero-amount balances directly.
	approvalsUsed := []keeper.ApprovalsUsed{}
	coinTransfers := []keeper.CoinTransfers{}
	_, err = suite.app.TokenizationKeeper.DeductAndGetUserApprovals(
		suite.ctx,
		col,
		[]*types.Balance{},
		&types.Transfer{From: bob, ToAddresses: []string{alice}, Balances: []*types.Balance{}},
		col.CollectionApprovals,
		keeper.TransferMetadata{From: bob, To: alice, InitiatedBy: bob, ApprovalLevel: "collection"},
		&keeper.EventTracking{ApprovalsUsed: &approvalsUsed, CoinTransfers: &coinTransfers},
		"collection",
		nil,
	)
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrInvalidTransfers)
}

func TestUniversalUpdateCollection_AllowSpecialWrappingScopedOnSameTxCreate(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wctx := sdk.WrapSDKContext(suite.ctx)
	fullTimes := GetFullUintRanges()
	tokenOne := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	makeWrapperPathAdd := func(denom, symbol string) *types.CosmosCoinWrapperPathAddObject {
		return &types.CosmosCoinWrapperPathAddObject{
			Denom:  denom,
			Symbol: symbol,
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{
					{Amount: sdkmath.NewUint(1), TokenIds: tokenOne, OwnershipTimes: fullTimes},
				},
			},
			DenomUnits: []*types.DenomUnit{
				{Decimals: sdkmath.NewUint(6), Symbol: symbol + "u", IsDefaultDisplay: true},
			},
		}
	}

	// 1. Same-tx creation with wrapper path + UNSCOPED allowSpecialWrapping approval must fail.
	_, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                     bob,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               tokenOne,
		UpdateManager:               true,
		Manager:                     bob,
		CosmosCoinWrapperPathsToAdd: []*types.CosmosCoinWrapperPathAddObject{makeWrapperPathAdd("wrapone", "WONE")},
		UpdateCollectionApprovals:   true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "unscoped-wrap",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
		},
	})
	require.Error(t, err, "same-tx create with unscoped allowSpecialWrapping approval must fail Rule 1")

	// 2. Same-tx creation with wrapper path + SCOPED allowSpecialWrapping approval must succeed.
	wrapOneAddr, err := keeper.GenerateWrapperPathAddressForTest("wrapone")
	require.NoError(t, err)

	createRes, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                     bob,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               tokenOne,
		UpdateManager:               true,
		Manager:                     bob,
		CosmosCoinWrapperPathsToAdd: []*types.CosmosCoinWrapperPathAddObject{makeWrapperPathAdd("wrapone", "WONE")},
		UpdateCollectionApprovals:   true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "scoped-wrap-one",
				FromListId:        "AllWithoutMint",
				ToListId:          wrapOneAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullTimes,
				TokenIds:          tokenOne,
				OwnershipTimes:    fullTimes,
				ApprovalCriteria: &types.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
		},
	})
	require.NoError(t, err, "same-tx create with properly scoped allowSpecialWrapping approval must succeed")

	// 3. Same-tx update on collection that already has wrapone, adding wraptwo + approval scoped to wraptwo must succeed.
	wrapTwoAddr, err := keeper.GenerateWrapperPathAddressForTest("wraptwo")
	require.NoError(t, err)

	col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, createRes.CollectionId)
	require.True(t, found)

	updatedApprovals := append([]*types.CollectionApproval(nil), col.CollectionApprovals...)
	updatedApprovals = append(updatedApprovals, &types.CollectionApproval{
		ApprovalId:        "scoped-wrap-two",
		FromListId:        "AllWithoutMint",
		ToListId:          wrapTwoAddr,
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullTimes,
		TokenIds:          tokenOne,
		OwnershipTimes:    fullTimes,
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowSpecialWrapping: true,
			MustPrioritize:       true,
		},
	})

	_, err = suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                     bob,
		CollectionId:                createRes.CollectionId,
		CosmosCoinWrapperPathsToAdd: []*types.CosmosCoinWrapperPathAddObject{makeWrapperPathAdd("wraptwo", "WTWO")},
		UpdateCollectionApprovals:   true,
		CollectionApprovals:         updatedApprovals,
	})
	require.NoError(t, err, "same-tx update adding second wrapper path and approval scoped to it must succeed")

	// 4. Same-tx update adding wrapthree + UNSCOPED allowSpecialWrapping approval must fail.
	badApprovals := append([]*types.CollectionApproval(nil), updatedApprovals...)
	badApprovals = append(badApprovals, &types.CollectionApproval{
		ApprovalId:        "unscoped-wrap-three",
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullTimes,
		TokenIds:          tokenOne,
		OwnershipTimes:    fullTimes,
		ApprovalCriteria: &types.ApprovalCriteria{
			AllowSpecialWrapping: true,
			MustPrioritize:       true,
		},
	})

	_, err = suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                     bob,
		CollectionId:                createRes.CollectionId,
		CosmosCoinWrapperPathsToAdd: []*types.CosmosCoinWrapperPathAddObject{makeWrapperPathAdd("wrapthree", "WTHREE")},
		UpdateCollectionApprovals:   true,
		CollectionApprovals:         badApprovals,
	})
	require.Error(t, err, "same-tx update adding wrapper path with unscoped allowSpecialWrapping approval must fail")
}

func TestExecuteCoinTransfers_NilAndUninitializedGuards(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	col := &types.TokenCollection{
		CollectionId:      sdkmath.NewUint(1),
		MintEscrowAddress: sdk.AccAddress(bytes.Repeat([]byte{0x22}, 20)).String(),
	}
	meta := keeper.TransferMetadata{
		From:            bob,
		To:              alice,
		InitiatedBy:     bob,
		ApproverAddress: bob,
		ApprovalLevel:   "outgoing",
	}

	// 1. Nil coinTransfer entry with UserApprovalSettings.AllowedDenoms configured
	require.NotPanics(t, func() {
		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{nil},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{AllowedDenoms: []string{"ubadge"}},
		)
		require.Error(t, err)
	})

	// 2. Nil coin inside CoinTransfer.Coins with UserApprovalSettings.AllowedDenoms configured
	require.NotPanics(t, func() {
		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{{To: alice, Coins: []*sdk.Coin{nil}}},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{AllowedDenoms: []string{"ubadge"}},
		)
		require.Error(t, err)
	})

	// 3. Nil coin inside CoinTransfer.Coins with module Params.AllowedDenoms configured
	params := suite.app.TokenizationKeeper.GetParams(suite.ctx)
	params.AllowedDenoms = []string{"ubadge"}
	require.NoError(t, suite.app.TokenizationKeeper.SetParams(suite.ctx, params))
	require.NotPanics(t, func() {
		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{{To: alice, Coins: []*sdk.Coin{nil}}},
			keeper.TransferMetadata{From: bob, To: alice, InitiatedBy: bob, ApprovalLevel: "collection"},
			&used,
			col,
			nil,
		)
		require.Error(t, err)
	})

	// 4. Uninitialized royalty percentage (nil sdkmath.Uint) must return ErrUintUnititialized without panicking
	validCoin := sdk.NewInt64Coin("ubadge", 100)
	require.NotPanics(t, func() {
		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{{To: alice, Coins: []*sdk.Coin{&validCoin}}},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					PayoutAddress: charlie,
					// Percentage intentionally left uninitialized (nil)
				},
			},
		)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrUintUnititialized)
	})
}

func TestHandleSpecialAddressWrapping_DisjointValidTokenIds(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	wrapAddr, err := keeper.GenerateWrapperPathAddressForTest("item-{id}")
	require.NoError(t, err)

	fullTimes := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	col := &types.TokenCollection{
		CollectionId: sdkmath.NewUint(42),
		ValidTokenIds: []*types.UintRange{
			{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
			{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(200)},
		},
		CosmosCoinWrapperPaths: []*types.CosmosCoinWrapperPath{
			{
				Address:                        wrapAddr,
				Denom:                          "item-{id}",
				AllowOverrideWithAnyValidToken: true,
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{
						{
							Amount:         sdkmath.NewUint(1),
							TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
							OwnershipTimes: fullTimes,
						},
					},
				},
			},
		},
	}
	require.NoError(t, suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, col, true))

	// Token ID 50 lies in the gap between [1, 10] and [100, 200] -> must be rejected.
	gapBalances := []*types.Balance{
		{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(50)}},
			OwnershipTimes: fullTimes,
		},
	}
	err = suite.app.TokenizationKeeper.HandleSpecialAddressWrapping(suite.ctx, col, gapBalances, bob, wrapAddr, bob)
	require.Error(t, err)
	require.ErrorIs(t, err, keeper.ErrInvalidConversion)

	// Token ID 5 (in [1, 10]) and Token ID 150 (in [100, 200]) must succeed.
	for _, validId := range []uint64{5, 150} {
		validBalances := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(validId), End: sdkmath.NewUint(validId)}},
				OwnershipTimes: fullTimes,
			},
		}
		err = suite.app.TokenizationKeeper.HandleSpecialAddressWrapping(suite.ctx, col, validBalances, bob, wrapAddr, bob)
		require.NoError(t, err, "valid token ID %d should wrap cleanly", validId)

		bobAcc, accErr := sdk.AccAddressFromBech32(bob)
		require.NoError(t, accErr)
		expectedDenom := keeper.WrappedDenomPrefix + "42:item-" + sdkmath.NewUint(validId).String()
		coin := suite.app.BankKeeper.GetBalance(suite.ctx, bobAcc, expectedDenom)
		require.Equal(t, sdkmath.NewInt(2), coin.Amount)
	}
}
