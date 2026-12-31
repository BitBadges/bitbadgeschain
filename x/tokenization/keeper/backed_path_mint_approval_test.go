package keeper_test

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func backedPathApproval(approvalID, fromListID string) *types.CollectionApproval {
	return &types.CollectionApproval{
		ApprovalId:        approvalID,
		FromListId:        fromListID,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TokenIds:          GetOneUintRange(),
		TransferTimes:     GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		ApprovalCriteria:  &types.ApprovalCriteria{},
		Version:           sdkmath.ZeroUint(),
	}
}

func backedPathInvariants(denom string, sideAAmount uint64, sideBAmount uint64) *types.InvariantsAddObject {
	return &types.InvariantsAddObject{
		CosmosCoinBackedPath: &types.CosmosCoinBackedPathAddObject{
			Conversion: &types.Conversion{
				SideA: &types.ConversionSideAWithDenom{
					Amount: sdkmath.NewUint(sideAAmount),
					Denom:  denom,
				},
				SideB: []*types.Balance{{
					Amount:         sdkmath.NewUint(sideBAmount),
					OwnershipTimes: GetFullUintRanges(),
					TokenIds:       GetOneUintRange(),
				}},
			},
		},
	}
}

// seedBackedMintTestAddressLists registers custom stored address lists covering
// all whitelist/blacklist combinations with and without Mint.
func (suite *TestSuite) seedBackedMintTestAddressLists() {
	lists := []*types.AddressList{
		{
			ListId:    "wlWithMint",
			Addresses: []string{types.MintAddress, alice},
			Whitelist: true,
			CreatedBy: bob,
		},
		{
			ListId:    "wlNoMint",
			Addresses: []string{alice},
			Whitelist: true,
			CreatedBy: bob,
		},
		{
			ListId:    "blNoMint",
			Addresses: []string{alice},
			Whitelist: false,
			CreatedBy: bob,
		},
		{
			ListId:    "blWithMint",
			Addresses: []string{types.MintAddress},
			Whitelist: false,
			CreatedBy: bob,
		},
	}
	for _, list := range lists {
		suite.Require().NoError(suite.app.TokenizationKeeper.CreateAddressList(suite.ctx, list))
	}
}

func (suite *TestSuite) TestBackedPath_CreateCollection_RejectsMintCapableFromListIds() {
	suite.seedBackedMintTestAddressLists()
	wctx := sdk.WrapSDKContext(suite.ctx)
	msgServer := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

	rejectedFromLists := []string{
		types.MintAddress,
		"All",
		"AllWithMint",
		"!None",
		"!(None)",
		types.MintAddress + ":" + alice,
		alice + ":" + types.MintAddress,
		"!" + alice,
		"!(" + alice + ")",
		"AllWithout" + alice,
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"!AllWithoutMint:" + alice,
		"wlWithMint",
		"blNoMint",
		"!wlNoMint",
		"!(wlNoMint)",
		"!blWithMint",
		"!(blWithMint)",
	}

	for _, fromListID := range rejectedFromLists {
		// Run each rejected call in a cached context (matching tx rollback on error).
		cacheCtx, _ := suite.ctx.CacheContext()
		cacheWctx := sdk.WrapSDKContext(cacheCtx)

		// MsgCreateCollection must reject at create time.
		_, err := msgServer.CreateCollection(cacheWctx, &types.MsgCreateCollection{
			Creator:             bob,
			Manager:             bob,
			ValidTokenIds:       GetOneUintRange(),
			Invariants:          backedPathInvariants("ibc/createguard", 1, 1),
			CollectionApprovals: []*types.CollectionApproval{backedPathApproval("bad-mint", fromListID)},
		})
		suite.Require().Error(err, "CreateCollection must reject FromListId %q on backed collection", fromListID)
		suite.Require().Contains(err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")

		cacheCtx2, _ := suite.ctx.CacheContext()
		cacheWctx2 := sdk.WrapSDKContext(cacheCtx2)

		// MsgUniversalUpdateCollection (collectionId=0) must reject at create time.
		_, err = msgServer.UniversalUpdateCollection(cacheWctx2, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateManager:             true,
			Manager:                   bob,
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetOneUintRange(),
			UpdateCollectionApprovals: true,
			Invariants:                backedPathInvariants("ibc/createguard", 1, 1),
			CollectionApprovals:       []*types.CollectionApproval{backedPathApproval("bad-mint", fromListID)},
		})
		suite.Require().Error(err, "UniversalUpdateCollection(create) must reject FromListId %q on backed collection", fromListID)
		suite.Require().Contains(err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")
	}

	// Unregistered/non-existent custom list IDs must also be rejected at create time.
	for _, unknownListID := range []string{"uncreatedList", "!uncreatedList"} {
		cacheCtx, _ := suite.ctx.CacheContext()
		cacheWctx := sdk.WrapSDKContext(cacheCtx)

		_, err := msgServer.CreateCollection(cacheWctx, &types.MsgCreateCollection{
			Creator:             bob,
			Manager:             bob,
			ValidTokenIds:       GetOneUintRange(),
			Invariants:          backedPathInvariants("ibc/createguard", 1, 1),
			CollectionApprovals: []*types.CollectionApproval{backedPathApproval("unknown-list", unknownListID)},
		})
		suite.Require().Error(err, "CreateCollection must reject unregistered FromListId %q on backed collection", unknownListID)
		suite.Require().Contains(err.Error(), "address list")

		cacheCtx2, _ := suite.ctx.CacheContext()
		cacheWctx2 := sdk.WrapSDKContext(cacheCtx2)

		_, err = msgServer.UniversalUpdateCollection(cacheWctx2, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateManager:             true,
			Manager:                   bob,
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetOneUintRange(),
			UpdateCollectionApprovals: true,
			Invariants:                backedPathInvariants("ibc/createguard", 1, 1),
			CollectionApprovals:       []*types.CollectionApproval{backedPathApproval("unknown-list", unknownListID)},
		})
		suite.Require().Error(err, "UniversalUpdateCollection(create) must reject unregistered FromListId %q on backed collection", unknownListID)
		suite.Require().Contains(err.Error(), "address list")
	}

	// Non-empty DefaultBalances.Balances must also be rejected on backed collection creation.
	_, err := msgServer.CreateCollection(wctx, &types.MsgCreateCollection{
		Creator:       bob,
		Manager:       bob,
		ValidTokenIds: GetOneUintRange(),
		Invariants:    backedPathInvariants("ibc/createguard", 1, 1),
		DefaultBalances: &types.UserBalanceStore{
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(100),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
		},
	})
	suite.Require().Error(err, "CreateCollection must reject non-empty DefaultBalances.Balances on backed collection")

	// Legitimate non-Mint static and custom stored lists must succeed at create time.
	resp, err := msgServer.CreateCollection(wctx, &types.MsgCreateCollection{
		Creator:       bob,
		Manager:       bob,
		ValidTokenIds: GetOneUintRange(),
		Invariants:    backedPathInvariants("ibc/createguard", 1, 1),
		CollectionApprovals: []*types.CollectionApproval{
			backedPathApproval("ok-static", "AllWithoutMint"),
			backedPathApproval("ok-custom-wl", "wlNoMint"),
			backedPathApproval("ok-custom-bl", "blWithMint"),
		},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.OneUint(), resp.CollectionId)
}

func (suite *TestSuite) TestBackedPath_UpdateCollection_RejectsMintCapableFromListIds() {
	suite.seedBackedMintTestAddressLists()
	wctx := sdk.WrapSDKContext(suite.ctx)
	msgServer := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

	createResp, err := msgServer.CreateCollection(wctx, &types.MsgCreateCollection{
		Creator:       bob,
		Manager:       bob,
		ValidTokenIds: GetOneUintRange(),
		Invariants:    backedPathInvariants("ibc/updateguard", 1, 1),
		CollectionApprovals: []*types.CollectionApproval{
			backedPathApproval("peer-transfer", "AllWithoutMint"),
		},
	})
	suite.Require().NoError(err)
	collectionID := createResp.CollectionId

	collection, err := GetCollection(suite, wctx, collectionID)
	suite.Require().NoError(err)
	backingAddr := collection.Invariants.CosmosCoinBackedPath.Address

	rejectedFromLists := []string{
		types.MintAddress,
		"All",
		"AllWithMint",
		"!None",
		"!(None)",
		types.MintAddress + ":" + alice,
		"!" + alice,
		"!(" + alice + ")",
		"AllWithout" + alice,
		"!AllWithoutMint",
		"!(AllWithoutMint)",
		"wlWithMint",
		"blNoMint",
		"!wlNoMint",
		"!blWithMint",
	}

	for _, fromListID := range rejectedFromLists {
		badApprovals := []*types.CollectionApproval{
			backedPathApproval("peer-transfer", "AllWithoutMint"),
			backedPathApproval("bad-mint", fromListID),
		}

		// Direct keeper ValidateCollectionApprovalsWithInvariants check.
		err := suite.app.TokenizationKeeper.ValidateCollectionApprovalsWithInvariants(suite.ctx, badApprovals, false, collection)
		suite.Require().Error(err, "keeper.ValidateCollectionApprovalsWithInvariants must reject FromListId %q", fromListID)
		suite.Require().Contains(err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")

		// MsgUpdateCollection must reject.
		_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
			Creator:                   bob,
			CollectionId:              collectionID,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       badApprovals,
		})
		suite.Require().Error(err, "UpdateCollection must reject FromListId %q", fromListID)
		suite.Require().Contains(err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")

		// MsgSetCollectionApprovals must reject.
		_, err = msgServer.SetCollectionApprovals(wctx, &types.MsgSetCollectionApprovals{
			Creator:                      bob,
			CollectionId:                 collectionID,
			CollectionApprovals:          badApprovals,
			CanUpdateCollectionApprovals: collection.CollectionPermissions.CanUpdateCollectionApprovals,
		})
		suite.Require().Error(err, "SetCollectionApprovals must reject FromListId %q", fromListID)
		suite.Require().Contains(err.Error(), "cannot include Mint address when cosmosCoinBackedPath is set")
	}

	// Unregistered/non-existent custom list IDs must also be rejected at update time.
	for _, unknownListID := range []string{"uncreatedList", "!uncreatedList"} {
		badApprovals := []*types.CollectionApproval{
			backedPathApproval("peer-transfer", "AllWithoutMint"),
			backedPathApproval("unknown-list", unknownListID),
		}

		err := suite.app.TokenizationKeeper.ValidateCollectionApprovalsWithInvariants(suite.ctx, badApprovals, false, collection)
		suite.Require().Error(err, "keeper.ValidateCollectionApprovalsWithInvariants must reject unregistered FromListId %q", unknownListID)
		suite.Require().Contains(err.Error(), "address list")

		_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
			Creator:                   bob,
			CollectionId:              collectionID,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       badApprovals,
		})
		suite.Require().Error(err, "UpdateCollection must reject unregistered FromListId %q", unknownListID)
		suite.Require().Contains(err.Error(), "address list")

		_, err = msgServer.SetCollectionApprovals(wctx, &types.MsgSetCollectionApprovals{
			Creator:                      bob,
			CollectionId:                 collectionID,
			CollectionApprovals:          badApprovals,
			CanUpdateCollectionApprovals: collection.CollectionPermissions.CanUpdateCollectionApprovals,
		})
		suite.Require().Error(err, "SetCollectionApprovals must reject unregistered FromListId %q", unknownListID)
		suite.Require().Contains(err.Error(), "address list")
	}

	// Updating with legitimate backed minting approvals + non-Mint custom list succeeds.
	validApprovals := []*types.CollectionApproval{
		backedPathApproval("peer-transfer", "AllWithoutMint"),
		backedPathApproval("custom-wl-transfer", "wlNoMint"),
		{
			ApprovalId:        "backed-unback",
			FromListId:        backingAddr,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TokenIds:          GetOneUintRange(),
			TransferTimes:     GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				AllowBackedMinting: true,
				MustPrioritize:     true,
			},
		},
		{
			ApprovalId:        "backed-redeem",
			FromListId:        "AllWithoutMint",
			ToListId:          backingAddr,
			InitiatedByListId: "AllWithoutMint",
			TokenIds:          GetOneUintRange(),
			TransferTimes:     GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				AllowBackedMinting: true,
				MustPrioritize:     true,
			},
		},
	}
	_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
		Creator:                   bob,
		CollectionId:              collectionID,
		UpdateCollectionApprovals: true,
		CollectionApprovals:       validApprovals,
	})
	suite.Require().NoError(err)
}

func (suite *TestSuite) TestBackedPath_MetadataUpdateAndArchiveSucceed() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	msgServer := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

	createResp, err := msgServer.CreateCollection(wctx, &types.MsgCreateCollection{
		Creator:       bob,
		Manager:       bob,
		ValidTokenIds: GetOneUintRange(),
		Invariants:    backedPathInvariants("ibc/metaarchive", 1, 1),
		CollectionApprovals: []*types.CollectionApproval{
			backedPathApproval("peer-transfer", "AllWithoutMint"),
		},
	})
	suite.Require().NoError(err)
	collectionID := createResp.CollectionId

	// Metadata-only UpdateCollection succeeds on an existing backed collection.
	_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
		Creator:                  bob,
		CollectionId:             collectionID,
		UpdateCollectionMetadata: true,
		CollectionMetadata: &types.CollectionMetadata{
			Uri:        "https://example.com/updated-metadata.json",
			CustomData: "updated",
		},
	})
	suite.Require().NoError(err)

	updated, err := GetCollection(suite, wctx, collectionID)
	suite.Require().NoError(err)
	suite.Require().Equal("https://example.com/updated-metadata.json", updated.CollectionMetadata.Uri)

	// Simulate a pre-existing backed collection with legacy DefaultBalances.Balances persisted
	// in store and confirm metadata update and archival remain unblocked.
	updated.DefaultBalances = &types.UserBalanceStore{
		Balances: []*types.Balance{{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       GetOneUintRange(),
			OwnershipTimes: GetFullUintRanges(),
		}},
	}
	suite.Require().NoError(suite.app.TokenizationKeeper.SetCollectionInStore(suite.ctx, updated, true))

	_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
		Creator:                  bob,
		CollectionId:             collectionID,
		UpdateCollectionMetadata: true,
		CollectionMetadata: &types.CollectionMetadata{
			Uri:        "https://example.com/legacy-compat.json",
			CustomData: "legacy-compat",
		},
	})
	suite.Require().NoError(err)

	// SetIsArchived succeeds on the existing backed collection.
	_, err = msgServer.SetIsArchived(wctx, &types.MsgSetIsArchived{
		Creator:      bob,
		CollectionId: collectionID,
		IsArchived:   true,
	})
	suite.Require().NoError(err)

	archived, err := GetCollection(suite, wctx, collectionID)
	suite.Require().NoError(err)
	suite.Require().True(archived.IsArchived)
}

func (suite *TestSuite) TestBackedPath_SharedDenomConservationInvariant() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	msgServer := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)
	sharedDenom := "ibc/sharedconservation"

	createAndConfigureBackedCollection := func(creator string, sideAAmount, sideBAmount uint64) *types.TokenCollection {
		resp, err := msgServer.CreateCollection(wctx, &types.MsgCreateCollection{
			Creator:       creator,
			Manager:       creator,
			ValidTokenIds: GetOneUintRange(),
			DefaultBalances: &types.UserBalanceStore{
				AutoApproveSelfInitiatedIncomingTransfers: true,
				AutoApproveSelfInitiatedOutgoingTransfers: true,
			},
			Invariants: backedPathInvariants(sharedDenom, sideAAmount, sideBAmount),
		})
		suite.Require().NoError(err)

		col, err := GetCollection(suite, wctx, resp.CollectionId)
		suite.Require().NoError(err)
		backingAddr := col.Invariants.CosmosCoinBackedPath.Address

		_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
			Creator:                   creator,
			CollectionId:              resp.CollectionId,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "deposit-coins-for-tokens",
					FromListId:        backingAddr,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TokenIds:          GetOneUintRange(),
					TransferTimes:     GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						AllowBackedMinting: true,
						MustPrioritize:     true,
					},
				},
				{
					ApprovalId:        "redeem-tokens-for-coins",
					FromListId:        "AllWithoutMint",
					ToListId:          backingAddr,
					InitiatedByListId: "AllWithoutMint",
					TokenIds:          GetOneUintRange(),
					TransferTimes:     GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
					ApprovalCriteria: &types.ApprovalCriteria{
						AllowBackedMinting: true,
						MustPrioritize:     true,
					},
				},
			},
		})
		suite.Require().NoError(err)

		col, err = GetCollection(suite, wctx, resp.CollectionId)
		suite.Require().NoError(err)
		return col
	}

	// Collection 1 (alice): 100 coins <-> 1 token.
	col1 := createAndConfigureBackedCollection(alice, 100, 1)
	// Collection 2 (bob): shares the exact same SideA.Denom with 50 coins <-> 1 token.
	col2 := createAndConfigureBackedCollection(bob, 50, 1)

	sharedBackingAddr := col1.Invariants.CosmosCoinBackedPath.Address
	suite.Require().Equal(sharedBackingAddr, col2.Invariants.CosmosCoinBackedPath.Address)

	aliceAcc, err := sdk.AccAddressFromBech32(alice)
	suite.Require().NoError(err)
	bobAcc, err := sdk.AccAddressFromBech32(bob)
	suite.Require().NoError(err)
	backingAcc, err := sdk.AccAddressFromBech32(sharedBackingAddr)
	suite.Require().NoError(err)

	// Fund alice with 500 coins and bob with 100 coins.
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", sdk.NewCoins(sdk.NewCoin(sharedDenom, sdkmath.NewInt(600)))))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", aliceAcc, sdk.NewCoins(sdk.NewCoin(sharedDenom, sdkmath.NewInt(500)))))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAcc, sdk.NewCoins(sdk.NewCoin(sharedDenom, sdkmath.NewInt(100)))))

	// Alice deposits 500 coins into Collection 1 to obtain 5 tokens.
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: col1.CollectionId,
		Transfers: []*types.Transfer{{
			From:        sharedBackingAddr,
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col1),
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewInt(0), suite.app.BankKeeper.GetBalance(suite.ctx, aliceAcc, sharedDenom).Amount)
	suite.Require().Equal(sdkmath.NewInt(500), suite.app.BankKeeper.GetBalance(suite.ctx, backingAcc, sharedDenom).Amount)

	// Collection 2 cannot add any Mint-capable approval or execute a from=Mint transfer.
	_, err = msgServer.UpdateCollection(wctx, &types.MsgUpdateCollection{
		Creator:                   bob,
		CollectionId:              col2.CollectionId,
		UpdateCollectionApprovals: true,
		CollectionApprovals:       append(append([]*types.CollectionApproval{}, col2.CollectionApprovals...), backedPathApproval("mint-attempt", "All")),
	})
	suite.Require().Error(err)

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col2.CollectionId,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{bob},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
		}},
	})
	suite.Require().Error(err)

	// Bob cannot redeem tokens from Collection 2 without first depositing coins.
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col2.CollectionId,
		Transfers: []*types.Transfer{{
			From:        bob,
			ToAddresses: []string{sharedBackingAddr},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col2),
		}},
	})
	suite.Require().Error(err)

	// Bob deposits 100 coins into Collection 2 to obtain 2 tokens.
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col2.CollectionId,
		Transfers: []*types.Transfer{{
			From:        sharedBackingAddr,
			ToAddresses: []string{bob},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col2),
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewInt(0), suite.app.BankKeeper.GetBalance(suite.ctx, bobAcc, sharedDenom).Amount)
	suite.Require().Equal(sdkmath.NewInt(600), suite.app.BankKeeper.GetBalance(suite.ctx, backingAcc, sharedDenom).Amount)

	// Bob cannot redeem more tokens (3) than his Collection 2 balance (2).
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col2.CollectionId,
		Transfers: []*types.Transfer{{
			From:        bob,
			ToAddresses: []string{sharedBackingAddr},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(3),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col2),
		}},
	})
	suite.Require().Error(err)

	// Bob redeems his 2 Collection 2 tokens and recovers exactly the 100 coins he deposited (net-zero).
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col2.CollectionId,
		Transfers: []*types.Transfer{{
			From:        bob,
			ToAddresses: []string{sharedBackingAddr},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col2),
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewInt(100), suite.app.BankKeeper.GetBalance(suite.ctx, bobAcc, sharedDenom).Amount)
	suite.Require().Equal(sdkmath.NewInt(500), suite.app.BankKeeper.GetBalance(suite.ctx, backingAcc, sharedDenom).Amount)

	// Alice's 500 coins remain intact and she redeems all 5 Collection 1 tokens cleanly.
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: col1.CollectionId,
		Transfers: []*types.Transfer{{
			From:        alice,
			ToAddresses: []string{sharedBackingAddr},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: GetPrioritizedApprovalsFromCollection(suite.ctx, suite.app.TokenizationKeeper, col1),
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewInt(500), suite.app.BankKeeper.GetBalance(suite.ctx, aliceAcc, sharedDenom).Amount)
	suite.Require().Equal(sdkmath.NewInt(0), suite.app.BankKeeper.GetBalance(suite.ctx, backingAcc, sharedDenom).Amount)
}
