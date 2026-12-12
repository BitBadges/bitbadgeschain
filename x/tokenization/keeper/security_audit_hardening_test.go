package keeper_test

import (
	"math"
	"strings"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
)

// TestSecurity_C1_ReservedProtocolPoolDoesNotInheritDefaultBalances verifies CHAIN-C1:
// Reserved protocol addresses (GAMM pools, wrapper/backed paths, intermediate addresses)
// must NEVER inherit DefaultBalances.OutgoingApprovals / IncomingApprovals / UserPermissions.
func (suite *TestSuite) TestSecurity_C1_ReservedProtocolPoolDoesNotInheritDefaultBalances() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	// Create collection with DefaultBalances.OutgoingApprovals granting attacker (alice) transfer rights.
	_, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:             bob,
		CollectionId:        sdkmath.NewUint(0),
		UpdateValidTokenIds: true,
		ValidTokenIds:       GetFullUintRanges(),
		UpdateManager:       true,
		Manager:             bob,
		DefaultBalances: &types.UserBalanceStore{
			OutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ApprovalId:        "attacker-drain",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: alice,
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
				},
			},
			IncomingApprovals: []*types.UserIncomingApproval{
				{
					ApprovalId:        "default-in",
					FromListId:        "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
				},
			},
			AutoApproveAllIncomingTransfers:           true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "mint-test",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				ApprovalId:        "transfer-test",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: false,
					OverridesToIncomingApprovals:   false,
				},
			},
		},
		AliasPathsToAdd: []*types.AliasPathAddObject{
			{
				Denom: "tok",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{
						{
							Amount:         sdkmath.NewUint(1),
							TokenIds:       GetOneUintRange(),
							OwnershipTimes: GetFullUintRanges(),
						},
					},
				},
				Symbol:     "TOK",
				DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tok", IsDefaultDisplay: true}},
			},
		},
	})
	suite.Require().NoError(err)
	collection, err := GetCollection(suite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)

	// Mint 100 tokens to bob.
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{bob},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(100),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
			},
		},
	}))

	// Fund bob with abadge to pay pool creation fee and initial liquidity.
	bobAcc := sdk.MustAccAddressFromBech32(bob)
	fundCoins := sdk.NewCoins(sdk.NewInt64Coin("abadge", 10_000_000_000_000))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", fundCoins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAcc, fundCoins))

	aliasDenom := keeper.AliasDenomPrefix + "1:tok"
	poolMsg := balancer.NewMsgCreateBalancerPool(
		bobAcc,
		balancer.PoolParams{
			SwapFee: osmomath.ZeroDec(),
			ExitFee: osmomath.ZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 50)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("abadge", 50_000_000)},
		},
	)
	poolID, err := suite.app.PoolManagerKeeper.CreatePool(suite.ctx, poolMsg)
	suite.Require().NoError(err)

	pool, err := suite.app.GammKeeper.GetPool(suite.ctx, poolID)
	suite.Require().NoError(err)
	poolAddr := pool.GetAddress().String()

	suite.Require().True(suite.app.TokenizationKeeper.IsAddressReservedProtocolInStore(suite.ctx, poolAddr))

	// Pool balance store must NOT contain the inherited OutgoingApprovals or IncomingApprovals.
	poolBalStore, err := GetUserBalance(suite, wctx, sdkmath.NewUint(1), poolAddr)
	suite.Require().NoError(err)
	suite.Require().Empty(poolBalStore.OutgoingApprovals, "pool address must not inherit DefaultBalances.OutgoingApprovals")
	suite.Require().Empty(poolBalStore.IncomingApprovals, "pool address must not inherit DefaultBalances.IncomingApprovals")

	// Attacker (alice) attempts to drain pool via MsgTransferTokens(Creator: alice, From: poolAddr, To: alice).
	drainErr := TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        poolAddr,
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(10),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
			},
		},
	})
	suite.Require().Error(drainErr, "attacker must NOT be able to drain GAMM pool via DefaultBalances.OutgoingApprovals")

	// Also verify SetAllAutoApprovalFlagsForIntermediateAddress never inherits DefaultBalances approvals.
	intermediateAddr := sdk.AccAddress("intermediate-ibc-addr").String()
	suite.Require().NoError(suite.app.TokenizationKeeper.SetAllAutoApprovalFlagsForIntermediateAddress(suite.ctx, collection, intermediateAddr))
	intBal, err := GetUserBalance(suite, wctx, sdkmath.NewUint(1), intermediateAddr)
	suite.Require().NoError(err)
	suite.Require().Empty(intBal.OutgoingApprovals)
	suite.Require().Empty(intBal.IncomingApprovals)
	suite.Require().True(intBal.AutoApproveAllIncomingTransfers)
}

type reentryAttemptChecker struct {
	fn func(ctx sdk.Context) error
}

func (c *reentryAttemptChecker) Name() string { return "reentry-attempt-test" }
func (c *reentryAttemptChecker) Check(ctx sdk.Context, from, to, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) (string, error) {
	if err := c.fn(ctx); err != nil {
		return err.Error(), err
	}
	return "", nil
}

// TestSecurity_C2_TwoHopMutualAliasReentrancyRejected verifies CHAIN-C2:
// Mutual 2-hop badgeslp: approvals (C1 -> badgeslp:C2 -> badgeslp:C1) are rejected and supply is conserved.
func (suite *TestSuite) TestSecurity_C2_TwoHopMutualAliasReentrancyRejected() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	// Create Collection 1 with alias badgeslp:1:toka (no coinTransfer yet).
	col1 := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col1[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "toka",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), OwnershipTimes: GetFullUintRanges(), TokenIds: GetOneUintRange()}},
			},
			Symbol:     "TOKA",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "toka", IsDefaultDisplay: true}},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, col1))

	// Create Collection 2 with alias badgeslp:2:tokb and approval requiring badgeslp:1:toka.
	alias1 := keeper.AliasDenomPrefix + "1:toka"
	alias2 := keeper.AliasDenomPrefix + "2:tokb"

	col2 := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col2[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "tokb",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), OwnershipTimes: GetFullUintRanges(), TokenIds: GetOneUintRange()}},
			},
			Symbol:     "TOKB",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tokb", IsDefaultDisplay: true}},
		},
	}
	col2[0].CollectionApprovals = []*types.CollectionApproval{
		col2[0].CollectionApprovals[0], // mint approval
		{
			ApprovalId:        "c2-requires-c1",
			FromListId:        "AllWithoutMint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				CoinTransfers: []*types.CoinTransfer{
					{
						To:    alice,
						Coins: []*sdk.Coin{{Denom: alias1, Amount: sdkmath.NewInt(1)}},
					},
				},
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, col2))

	// Update Collection 1 approval to require badgeslp:2:tok2 (closing the C1 -> C2 -> C1 cycle).
	// Also keep auto-scannable fallback OFF so C1 must use the coinTransfer approval.
	_, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.NewUint(1),
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			col1[0].CollectionApprovals[0], // mint approval
			{
				ApprovalId:        "c1-requires-c2",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					CoinTransfers: []*types.CoinTransfer{
						{
							To:    alice,
							Coins: []*sdk.Coin{{Denom: alias2, Amount: sdkmath.NewInt(1)}},
						},
					},
				},
			},
		},
	})
	suite.Require().NoError(err)

	// Mint 9 more on both C1 and C2 so bob has 10 on each.
	for _, cid := range []uint64{1, 2} {
		suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: sdkmath.NewUint(cid),
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances:    []*types.Balance{{Amount: sdkmath.NewUint(9), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}},
				},
			},
		}))
	}

	// Make C2 have an auto-scannable transfer approval so C1's badgeslp:2:tokb coinTransfer
	// legitimately enters C2 via x/sendmanager, and register a checker that attempts 2-hop
	// re-entry back into C1 via badgeslp:1:toka (both via sendmanager AND via ExecuteCoinTransfers).
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.NewUint(2),
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			col2[0].CollectionApprovals[0],
			{
				ApprovalId:        "c2-auto-transfer",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	})
	suite.Require().NoError(err)

	var reentrySendErr error
	var reentryCoinTransferErr error
	bobAcc := sdk.MustAccAddressFromBech32(bob)
	aliceAcc := sdk.MustAccAddressFromBech32(alice)
	suite.app.TokenizationKeeper.RegisterCustomGlobalTransferChecker(
		func(ctx sdk.Context, from, to, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []keeper.GlobalTransferChecker {
			if !collection.CollectionId.Equal(sdkmath.NewUint(2)) {
				return nil
			}
			return []keeper.GlobalTransferChecker{
				&reentryAttemptChecker{fn: func(innerCtx sdk.Context) error {
					// 1) Attempt 2-hop re-entry via ExecuteCoinTransfers referencing active C1
					var ctUsed []keeper.CoinTransfers
					_, reentryCoinTransferErr = suite.app.TokenizationKeeper.ExecuteCoinTransfers(
						innerCtx,
						[]*types.CoinTransfer{{To: alice, Coins: []*sdk.Coin{{Denom: alias1, Amount: sdkmath.NewInt(1)}}}},
						keeper.TransferMetadata{From: from, To: to, InitiatedBy: initiatedBy, ApprovalLevel: "collection"},
						&ctUsed,
						collection,
						nil,
					)
					// 2) Attempt 2-hop re-entry directly through x/sendmanager -> C1 HandleTransfers
					c := sdk.NewInt64Coin(alias1, 1)
					reentrySendErr = suite.app.SendmanagerKeeper.SendCoinWithAliasRouting(innerCtx, bobAcc, aliceAcc, &c)
					return reentrySendErr
				}},
			}
		},
	)

	// Trigger C1 -> badgeslp:2:tokb -> C2 -> attempt badgeslp:1:toka -> MUST fail with re-entrancy error!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        bob,
				ToAddresses: []string{alice},
				Balances:    []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{ApprovalId: "c1-requires-c2", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				},
			},
		},
	})
	suite.Require().Error(err, "2-hop mutual re-entrancy C1 -> C2 -> C1 MUST be rejected")
	suite.Require().Error(reentryCoinTransferErr, "ExecuteCoinTransfers must reject re-entry into active collection 1")
	suite.Require().Contains(reentryCoinTransferErr.Error(), "re-enters active collection 1")
	suite.Require().Error(reentrySendErr, "HandleTransfers must reject re-entry into active collection 1")
	suite.Require().Contains(reentrySendErr.Error(), "re-entrant transfer into collection 1 is not allowed")

	// Verify supply and balances are conserved on both C1 and C2 (bob still has 10, alice still has 0).
	for _, cid := range []uint64{1, 2} {
		bobBal, err := GetUserBalance(suite, wctx, sdkmath.NewUint(cid), bob)
		suite.Require().NoError(err)
		bobTok, err := types.GetBalancesForIds(suite.ctx, GetOneUintRange(), GetFullUintRanges(), bobBal.Balances)
		suite.Require().NoError(err)
		AssertBalancesEqual(suite, []*types.Balance{{Amount: sdkmath.NewUint(10), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}}, bobTok)

		aliceBal, err := GetUserBalance(suite, wctx, sdkmath.NewUint(cid), alice)
		suite.Require().NoError(err)
		aliceTok, err := types.GetBalancesForIds(suite.ctx, GetOneUintRange(), GetFullUintRanges(), aliceBal.Balances)
		suite.Require().NoError(err)
		AssertBalancesEqual(suite, []*types.Balance{{Amount: sdkmath.NewUint(0), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}}, aliceTok)
	}
}

// TestSecurity_C3_CheckIsAliasDenomPrefixAndDeleteCollectionPoolGuard verifies CHAIN-C3:
// CheckIsAliasDenom returns false for badges: prefix, and DeleteCollection is blocked when a pool exists.
func (suite *TestSuite) TestSecurity_C3_CheckIsAliasDenomPrefixAndDeleteCollectionPoolGuard() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	col := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "myalias",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), OwnershipTimes: GetFullUintRanges(), TokenIds: GetOneUintRange()}},
			},
			Symbol:     "ALIAS",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "myalias", IsDefaultDisplay: true}},
		},
	}
	col[0].CollectionApprovals[1].ApprovalCriteria.OverridesFromOutgoingApprovals = true
	col[0].CollectionApprovals[1].ApprovalCriteria.OverridesToIncomingApprovals = true
	suite.Require().NoError(CreateCollections(suite, wctx, col))

	// CheckIsAliasDenom MUST match badgeslp: ONLY, never badges:.
	suite.Require().True(suite.app.TokenizationKeeper.CheckIsAliasDenom(suite.ctx, "badgeslp:1:myalias"))
	suite.Require().False(suite.app.TokenizationKeeper.CheckIsAliasDenom(suite.ctx, "badges:1:myalias"))

	// Create a GAMM pool with badgeslp:1:myalias + abadge, then verify DeleteCollection is blocked.
	bobAcc := sdk.MustAccAddressFromBech32(bob)
	fundCoins := sdk.NewCoins(sdk.NewInt64Coin("abadge", 10_000_000_000_000))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", fundCoins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAcc, fundCoins))

	poolMsg := balancer.NewMsgCreateBalancerPool(
		bobAcc,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("badgeslp:1:myalias", 1)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("abadge", 50_000_000)},
		},
	)
	_, err := suite.app.PoolManagerKeeper.CreatePool(suite.ctx, poolMsg)
	suite.Require().NoError(err)

	_, delErr := suite.msgServer.DeleteCollection(wctx, &types.MsgDeleteCollection{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
	})
	suite.Require().Error(delErr, "DeleteCollection must be blocked while pool exists for alias denom")
	suite.Require().Contains(delErr.Error(), "pool asset")
}

// TestSecurity_H4_NoForcefulPostMintTransfersBlocksDefaultBalancesBypass verifies CHAIN-H4.
func (suite *TestSuite) TestSecurity_H4_NoForcefulPostMintTransfersBlocksDefaultBalancesBypass() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	newBase := func() *types.MsgUniversalUpdateCollection {
		return &types.MsgUniversalUpdateCollection{
			Creator:             bob,
			CollectionId:        sdkmath.NewUint(0),
			UpdateValidTokenIds: true,
			ValidTokenIds:       GetFullUintRanges(),
			UpdateManager:       true,
			Manager:             bob,
			Invariants: &types.InvariantsAddObject{
				NoForcefulPostMintTransfers: true,
			},
			DefaultBalances: &types.UserBalanceStore{},
		}
	}

	// Case 1: non-empty DefaultBalances.OutgoingApprovals -> rejected
	c1 := newBase()
	c1.DefaultBalances.OutgoingApprovals = []*types.UserOutgoingApproval{
		{
			ApprovalId:        "out-1",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
		},
	}
	_, err := suite.msgServer.UniversalUpdateCollection(wctx, c1)
	suite.Require().Error(err)

	// Case 2: non-empty DefaultBalances.IncomingApprovals -> rejected
	c2 := newBase()
	c2.DefaultBalances.IncomingApprovals = []*types.UserIncomingApproval{
		{
			ApprovalId:        "in-1",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
		},
	}
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c2)
	suite.Require().Error(err)

	// Case 3: DefaultBalances.AutoApproveAllIncomingTransfers == true (with unfrozen user permission) -> accepted
	c3 := newBase()
	c3.DefaultBalances.AutoApproveAllIncomingTransfers = true
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c3)
	suite.Require().NoError(err)

	// Case 4: PermanentlyForbiddenTimes on CanUpdateOutgoingApprovals -> rejected
	c4 := newBase()
	c4.DefaultBalances.UserPermissions = &types.UserPermissions{
		CanUpdateOutgoingApprovals: []*types.UserOutgoingApprovalPermission{
			{
				ToListId:                  "All",
				InitiatedByListId:         "All",
				TransferTimes:             GetFullUintRanges(),
				TokenIds:                  GetFullUintRanges(),
				OwnershipTimes:            GetFullUintRanges(),
				ApprovalId:                "All",
				PermanentlyForbiddenTimes: GetFullUintRanges(),
			},
		},
	}
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c4)
	suite.Require().Error(err)

	// Case 5: PermanentlyForbiddenTimes on CanUpdateIncomingApprovals -> rejected
	c5 := newBase()
	c5.DefaultBalances.UserPermissions = &types.UserPermissions{
		CanUpdateIncomingApprovals: []*types.UserIncomingApprovalPermission{
			{
				FromListId:                "All",
				InitiatedByListId:         "All",
				TransferTimes:             GetFullUintRanges(),
				TokenIds:                  GetFullUintRanges(),
				OwnershipTimes:            GetFullUintRanges(),
				ApprovalId:                "All",
				PermanentlyForbiddenTimes: GetFullUintRanges(),
			},
		},
	}
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c5)
	suite.Require().Error(err)

	// Case 6: PermanentlyForbiddenTimes on CanUpdateAutoApproveAllIncomingTransfers -> rejected
	c6 := newBase()
	c6.DefaultBalances.UserPermissions = &types.UserPermissions{
		CanUpdateAutoApproveAllIncomingTransfers: []*types.ActionPermission{
			{PermanentlyForbiddenTimes: GetFullUintRanges()},
		},
	}
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c6)
	suite.Require().Error(err)

	// Case 7: Clean DefaultBalances -> accepted
	c7 := newBase()
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, c7)
	suite.Require().NoError(err)
}

// TestSecurity_H5_UpdateUserApprovalsVersionIncrementOnAppliedDefault verifies CHAIN-H5:
// Modifying an inherited default approval on the user's first UpdateUserApprovals (appliedDefault == true)
// increments its version to 1 instead of resetting it to 0.
func (suite *TestSuite) TestSecurity_H5_UpdateUserApprovalsVersionIncrementOnAppliedDefault() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	_, err := suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:             bob,
		CollectionId:        sdkmath.NewUint(0),
		UpdateValidTokenIds: true,
		ValidTokenIds:       GetFullUintRanges(),
		UpdateManager:       true,
		Manager:             bob,
		DefaultBalances: &types.UserBalanceStore{
			OutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ApprovalId:        "def-out",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
				},
			},
			IncomingApprovals: []*types.UserIncomingApproval{
				{
					ApprovalId:        "def-in",
					FromListId:        "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetFullUintRanges(),
					OwnershipTimes:    GetFullUintRanges(),
				},
			},
		},
	})
	suite.Require().NoError(err)

	// Alice has no stored balance entry yet (appliedDefault == true).
	// Alice modifies both "def-out" and "def-in" on her first UpdateUserApprovals call.
	_, err = suite.msgServer.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
		Creator:                 alice,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ApprovalId:        "def-out",
				ToListId:          bob, // modified from AllWithoutMint
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
			},
		},
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "def-in",
				FromListId:        bob, // modified from AllWithoutMint
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
			},
		},
	})
	suite.Require().NoError(err)

	aliceBal, err := GetUserBalance(suite, wctx, sdkmath.NewUint(1), alice)
	suite.Require().NoError(err)
	suite.Require().Len(aliceBal.OutgoingApprovals, 1)
	suite.Require().Equal(sdkmath.NewUint(1), aliceBal.OutgoingApprovals[0].Version, "modified default outgoing approval must increment version to 1")
	suite.Require().Len(aliceBal.IncomingApprovals, 1)
	suite.Require().Equal(sdkmath.NewUint(1), aliceBal.IncomingApprovals[0].Version, "modified default incoming approval must increment version to 1")
}

// TestSecurity_H6_ReservedListKeywordsRejectedAsApprovalId verifies CHAIN-H6.
func (suite *TestSuite) TestSecurity_H6_ReservedListKeywordsRejectedAsApprovalId() {
	reserved := []string{"None", "All", "AllWithMint", "Mint", "Total", "Manager", "AllWithout", "AllWithoutMint", "AllWithoutFoo"}
	for _, id := range reserved {
		err := types.ValidateCollectionApprovals(suite.ctx, []*types.CollectionApproval{
			{
				ApprovalId:        id,
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
			},
		}, false)
		suite.Require().Error(err, "reserved keyword %q must be rejected as ApprovalId", id)
	}
}

// TestSecurity_H7_SendCoinsFromPoolRejectsBlockedAndSendDisabled verifies CHAIN-H7 in tokenization pool_integration.
func (suite *TestSuite) TestSecurity_H7_SendCoinsFromPoolRejectsBlockedAndSendDisabled() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	col := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "tok",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), OwnershipTimes: GetFullUintRanges(), TokenIds: GetOneUintRange()}},
			},
			Symbol:     "TOK",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tok", IsDefaultDisplay: true}},
		},
	}
	col[0].CollectionApprovals[1].ApprovalCriteria.OverridesFromOutgoingApprovals = true
	col[0].CollectionApprovals[1].ApprovalCriteria.OverridesToIncomingApprovals = true
	suite.Require().NoError(CreateCollections(suite, wctx, col))

	bobAcc := sdk.MustAccAddressFromBech32(bob)
	aliceAcc := sdk.MustAccAddressFromBech32(alice)
	fundCoins := sdk.NewCoins(sdk.NewInt64Coin("abadge", 10_000_000_000_000))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", fundCoins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAcc, fundCoins))

	aliasDenom := keeper.AliasDenomPrefix + "1:tok"
	poolMsg := balancer.NewMsgCreateBalancerPool(
		bobAcc,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 1)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("abadge", 50_000_000)},
		},
	)
	poolID, err := suite.app.PoolManagerKeeper.CreatePool(suite.ctx, poolMsg)
	suite.Require().NoError(err)
	pool, err := suite.app.GammKeeper.GetPool(suite.ctx, poolID)
	suite.Require().NoError(err)

	// Blocked module account (distribution) must be rejected for BOTH alias and bank coins.
	blockedAddr := authtypes.NewModuleAddress(distrtypes.ModuleName)
	suite.Require().True(suite.app.BankKeeper.BlockedAddr(blockedAddr))
	suite.Require().Error(suite.app.TokenizationKeeper.SendCoinsFromPoolWithAliasRouting(
		suite.ctx, pool.GetAddress(), blockedAddr, sdk.NewCoins(sdk.NewInt64Coin(aliasDenom, 1)),
	), "blocked address must be rejected for badgeslp: pool payout")
	suite.Require().Error(suite.app.TokenizationKeeper.SendCoinsFromPoolWithAliasRouting(
		suite.ctx, pool.GetAddress(), blockedAddr, sdk.NewCoins(sdk.NewInt64Coin("abadge", 1)),
	), "blocked address must be rejected for bank pool payout")

	// Disable send for aliasDenom and verify SendCoinsFromPoolWithAliasRouting rejects it.
	suite.app.BankKeeper.SetSendEnabled(suite.ctx, aliasDenom, false)
	suite.Require().Error(suite.app.TokenizationKeeper.SendCoinsFromPoolWithAliasRouting(
		suite.ctx, pool.GetAddress(), aliceAcc, sdk.NewCoins(sdk.NewInt64Coin(aliasDenom, 1)),
	), "send-disabled badgeslp: denom must be rejected")

	// Also verify bank params send_enabled=false blocks abadge.
	suite.app.BankKeeper.SetSendEnabled(suite.ctx, "abadge", false)
	suite.Require().Error(suite.app.TokenizationKeeper.SendCoinsFromPoolWithAliasRouting(
		suite.ctx, pool.GetAddress(), aliceAcc, sdk.NewCoins(sdk.NewInt64Coin("abadge", 1)),
	), "send-disabled bank denom must be rejected")
	// Clean up send enabled state.
	suite.app.BankKeeper.SetSendEnabled(suite.ctx, "abadge", true)
	suite.app.BankKeeper.SetSendEnabled(suite.ctx, aliasDenom, true)
	_ = banktypes.SendEnabled{}
}

// TestSecurity_M6_M8_M9_L1_L2_ValidationAndSafetyChecks verifies CHAIN-M6, M8, M9, L1/L2.
func (suite *TestSuite) TestSecurity_M6_M8_M9_L1_L2_ValidationAndSafetyChecks() {
	// L1/L2: AliasPathsToAdd rejects braces ({ or }).
	badAliasMsg := &types.MsgUniversalUpdateCollection{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(0),
		AliasPathsToAdd: []*types.AliasPathAddObject{
			{
				Denom: "tok_{id}",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), OwnershipTimes: GetFullUintRanges(), TokenIds: GetOneUintRange()}},
				},
				Symbol:     "TOK",
				DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tok", IsDefaultDisplay: true}},
			},
		},
	}
	suite.Require().Error(badAliasMsg.ValidateBasic(), "alias path denom containing {id} must be rejected")

	// L1/L2: LeafSigner and EthSignatureChallenge.Signer strict 0x+40 hex non-zero check.
	badETHAddrs := []string{"", "notanaddr", "0x1234", "1234567890123456789012345678901234567890", "0x0000000000000000000000000000000000000000", "0xGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGG"}
	for _, addr := range badETHAddrs {
		suite.Require().Error(types.ValidateStrictETHAddress(addr), "expected invalid ETH address: %q", addr)
	}
	suite.Require().NoError(types.ValidateStrictETHAddress("0x1234567890abcdef1234567890ABCDEF12345678"))

	// M8: Nil guards & MerkleProofs cap > 100.
	msgNilTransfer := &types.MsgTransferTokens{Creator: bob, CollectionId: sdkmath.NewUint(1), Transfers: []*types.Transfer{nil}}
	suite.Require().Error(msgNilTransfer.ValidateBasic())

	msgNilPrio := &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:                 bob,
				ToAddresses:          []string{alice},
				Balances:             []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{nil},
			},
		},
	}
	suite.Require().Error(msgNilPrio.ValidateBasic())

	tooManyProofs := make([]*types.MerkleProof, types.MaxMerkleProofs+1)
	for i := range tooManyProofs {
		tooManyProofs[i] = &types.MerkleProof{Leaf: "leaf"}
	}
	msgTooManyProofs := &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:         bob,
				ToAddresses:  []string{alice},
				Balances:     []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}},
				MerkleProofs: tooManyProofs,
			},
		},
	}
	suite.Require().Error(msgTooManyProofs.ValidateBasic())

	// M8: uint256 overflow in GetBalancesToTransferWithAlias must return error instead of panicking.
	maxU256, parseErr := sdkmath.ParseUint("115792089237316195423570985008687907853269984665640564039457584007913129639935")
	suite.Require().NoError(parseErr)
	hugeCol := &types.TokenCollection{
		CollectionId: sdkmath.NewUint(1),
		AliasPaths: []*types.AliasPath{
			{
				Denom: "big",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{{Amount: sdkmath.NewUint(2), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}},
				},
			},
		},
	}
	_, overflowErr := keeper.GetBalancesToTransferWithAlias(hugeCol, "badgeslp:1:big", maxU256)
	suite.Require().Error(overflowErr, "uint256 multiplication overflow must return error, not panic")
	suite.Require().True(strings.Contains(overflowErr.Error(), "256-bit") || strings.Contains(overflowErr.Error(), "overflow"))

	// M9: Deterministic total-order tie-breaker in SetBalances for equal amounts.
	b1 := &types.Balance{Amount: sdkmath.NewUint(5), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(20)}}}
	b2 := &types.Balance{Amount: sdkmath.NewUint(5), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(3)}}, OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}}
	resA, err := types.SetBalances([]*types.Balance{b1, b2}, nil)
	suite.Require().NoError(err)
	resB, err := types.SetBalances([]*types.Balance{b2, b1}, nil)
	suite.Require().NoError(err)
	suite.Require().Equal(len(resA), len(resB))
	for i := range resA {
		suite.Require().Equal(resA[i].TokenIds[0].Start, resB[i].TokenIds[0].Start)
	}

	// L1/L2: ManualBalances exhaustion returns explicit error in GetPredeterminedBalancesForPrecalculationId.
	wctx := sdk.WrapSDKContext(suite.ctx)
	_, err = suite.msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.NewUint(0),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             GetFullUintRanges(),
		UpdateManager:             true,
		Manager:                   bob,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "manual-only-one",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "manual-tracker",
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						ManualBalances: []*types.ManualBalances{
							{Balances: []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: GetOneUintRange(), OwnershipTimes: GetFullUintRanges()}}},
						},
						OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
					},
				},
			},
		},
	})
	suite.Require().NoError(err)
	_ = uint64(math.MaxUint64)
	manualColId := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx).Sub(sdkmath.NewUint(1))
	precalcTransfer := &types.Transfer{
		From:        "Mint",
		ToAddresses: []string{alice},
		PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
			ApprovalId:    "manual-only-one",
			ApprovalLevel: "collection",
			Version:       sdkmath.NewUint(0),
		},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
			{ApprovalId: "manual-only-one", ApprovalLevel: "collection", Version: sdkmath.NewUint(0)},
		},
	}
	// First transfer uses ManualBalances[0] -> succeeds.
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: manualColId,
		Transfers:    []*types.Transfer{precalcTransfer},
	}))
	// Second transfer exhausts ManualBalances -> MUST error cleanly.
	precalcTransfer2 := &types.Transfer{
		From:        "Mint",
		ToAddresses: []string{alice},
		PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
			ApprovalId:    "manual-only-one",
			ApprovalLevel: "collection",
			Version:       sdkmath.NewUint(0),
		},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
			{ApprovalId: "manual-only-one", ApprovalLevel: "collection", Version: sdkmath.NewUint(0)},
		},
	}
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: manualColId,
		Transfers:    []*types.Transfer{precalcTransfer2},
	})
	suite.Require().Error(err, "exhausted ManualBalances must return an explicit error")
}
