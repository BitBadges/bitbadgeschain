package keeper_test

import (
	"fmt"
	"math"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sendmanagerkeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	sendmanagertypes "github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// helper to create a tokenization collection with an alias path (badgeslp:<id>:<aliasDenom>)
// and a cosmos coin wrapper path (badges:<id>:<wrapDenom>), with optional restricted transfer whitelist
// and optional invariants.
func (s *KeeperTestSuite) createGuardrailCollection(
	creator sdk.AccAddress,
	aliasDenom string,
	wrapDenom string,
	allowedTransferAddrs []string, // nil => AllWithoutMint; non-nil => whitelist only (creator + allowedTransferAddrs + pools via address list)
	invariants *tokenizationtypes.InvariantsAddObject,
) (collectionID sdkmath.Uint, aliasFullDenom string, wrapFullDenom string, wrapperAddr string) {
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)

	// Decide transfer FromListId / ToListId / InitiatedByListId
	fromList := "AllWithoutMint"
	toList := "AllWithoutMint"
	initList := "AllWithoutMint"
	if allowedTransferAddrs != nil {
		// Create an explicit whitelist address list ID (alphanumeric only)
		listId := fmt.Sprintf("whitelist%d", len(allowedTransferAddrs))
		_, err := tokMsgServer.CreateAddressLists(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgCreateAddressLists{
			Creator: creator.String(),
			AddressLists: []*tokenizationtypes.AddressListInput{
				{
					ListId:    listId,
					Addresses: allowedTransferAddrs,
					Whitelist: true,
				},
			},
		})
		s.Require().NoError(err)
		fromList = listId
		toList = listId
		initList = listId
	}

	wrapperAddr = tokenizationkeeper.MustGenerateWrapperPathAddress(wrapDenom)
	approvals := []*tokenizationtypes.CollectionApproval{
		{
			ApprovalId:        "mint",
			FromListId:        "Mint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
		{
			ApprovalId:        "transfer",
			FromListId:        fromList,
			ToListId:          toList,
			InitiatedByListId: initList,
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
				// OverridesFromOutgoingApprovals MUST remain false so transfers from reserved protocol
				// addresses (like GAMM pools) check the pool's one-time outgoing approval properly.
				OverridesFromOutgoingApprovals: false,
				OverridesToIncomingApprovals:   true,
			},
		},
		{
			ApprovalId:        "wrap",
			FromListId:        "AllWithoutMint",
			ToListId:          wrapperAddr,
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
				AllowSpecialWrapping:           true,
				MustPrioritize:                 true,
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
		{
			ApprovalId:        "unwrap",
			FromListId:        wrapperAddr,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
				AllowSpecialWrapping:           true,
				MustPrioritize:                 true,
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
	}

	resp, err := tokMsgServer.UniversalUpdateCollection(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   creator.String(),
		CollectionId:              sdkmath.NewUint(0),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             oneRange,
		UpdateManager:             true,
		Manager:                   creator.String(),
		UpdateCollectionApprovals: true,
		CollectionApprovals:       approvals,
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			UserPermissions:                           &tokenizationtypes.UserPermissions{},
		},
		Invariants: invariants,
		AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
			{
				Denom: aliasDenom,
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "ATOK",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: aliasDenom, IsDefaultDisplay: true}},
			},
		},
		CosmosCoinWrapperPathsToAdd: []*tokenizationtypes.CosmosCoinWrapperPathAddObject{
			{
				Denom: wrapDenom,
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "WTOK",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: wrapDenom, IsDefaultDisplay: true}},
			},
		},
	})
	s.Require().NoError(err)

	collectionID = resp.CollectionId
	aliasFullDenom = tokenizationkeeper.AliasDenomPrefix + collectionID.String() + ":" + aliasDenom
	wrapFullDenom = tokenizationkeeper.WrappedDenomPrefix + collectionID.String() + ":" + wrapDenom
	return collectionID, aliasFullDenom, wrapFullDenom, wrapperAddr
}

func (s *KeeperTestSuite) mintCollectionTokens(collectionID sdkmath.Uint, to sdk.AccAddress, amount uint64) {
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)
	_, err := tokMsgServer.TransferTokens(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgTransferTokens{
		Creator:      to.String(),
		CollectionId: collectionID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{to.String()},
				Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amount), TokenIds: oneRange, OwnershipTimes: fullRange}},
			},
		},
	})
	s.Require().NoError(err)
}

func (s *KeeperTestSuite) wrapCollectionTokens(collectionID sdkmath.Uint, user sdk.AccAddress, wrapperAddr string, amount uint64) {
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)
	_, err := tokMsgServer.TransferTokens(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgTransferTokens{
		Creator:      user.String(),
		CollectionId: collectionID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        user.String(),
				ToAddresses: []string{wrapperAddr},
				Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amount), TokenIds: oneRange, OwnershipTimes: fullRange}},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "wrap", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				},
			},
		},
	})
	s.Require().NoError(err)
}

func (s *KeeperTestSuite) setCollectionArchived(creator sdk.AccAddress, collectionID sdkmath.Uint, archived bool) {
	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)
	_, err := tokMsgServer.SetIsArchived(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgSetIsArchived{
		Creator:      creator.String(),
		CollectionId: collectionID,
		IsArchived:   archived,
	})
	s.Require().NoError(err)
}

// TestGuardrails_SingleSidedJoinExitBlockedOnTokenizationPools verifies that all four
// single-sided LP operations (JoinSwapExactAmountIn, JoinSwapShareAmountOut,
// ExitSwapShareAmountIn, ExitSwapExactAmountOut) are blocked on both badgeslp: and badges:
// pools, while continuing to work on plain [foo, bar] pools.
func (s *KeeperTestSuite) TestGuardrails_SingleSidedJoinExitBlockedOnTokenizationPools() {
	s.SetupTest()

	creator := s.TestAccs[0]
	colID, aliasDenom, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "alptok", "wraptok", nil, nil)
	s.mintCollectionTokens(colID, creator, 200_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 100_000)
	s.FundAcc(creator, sdk.NewCoins(
		sdk.NewInt64Coin("ubadge", 10_000_000),
		sdk.NewInt64Coin("foo", 10_000_000),
		sdk.NewInt64Coin("bar", 10_000_000),
	))

	// 1. Create a badgeslp: pool
	aliasPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	// 2. Create a badges: wrapped coin pool
	wrapPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(wrapDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	// 3. Create a plain [foo, bar] pool
	plainPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("foo", 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("bar", 10_000)},
		},
	))
	s.Require().NoError(err)

	for _, tc := range []struct {
		name   string
		poolID uint64
	}{
		{name: "badgeslp pool", poolID: aliasPoolID},
		{name: "badges wrapped pool", poolID: wrapPoolID},
	} {
		_, err = s.App.GammKeeper.JoinSwapExactAmountIn(s.Ctx, creator, tc.poolID, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 100)), osmomath.OneInt())
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "%s: JoinSwapExactAmountIn must be blocked", tc.name)

		_, err = s.App.GammKeeper.JoinSwapShareAmountOut(s.Ctx, creator, tc.poolID, "ubadge", types.OneShare, osmomath.NewInt(1_000_000))
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "%s: JoinSwapShareAmountOut must be blocked", tc.name)

		_, err = s.App.GammKeeper.ExitSwapShareAmountIn(s.Ctx, creator, tc.poolID, "ubadge", types.OneShare, osmomath.OneInt())
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "%s: ExitSwapShareAmountIn must be blocked", tc.name)

		_, err = s.App.GammKeeper.ExitSwapExactAmountOut(s.Ctx, creator, tc.poolID, sdk.NewInt64Coin("ubadge", 100), types.InitPoolSharesSupply)
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "%s: ExitSwapExactAmountOut must be blocked", tc.name)
	}

	// Plain [foo, bar] pool continues to allow all four single-sided operations.
	sharesOut, err := s.App.GammKeeper.JoinSwapExactAmountIn(s.Ctx, creator, plainPoolID, sdk.NewCoins(sdk.NewInt64Coin("foo", 100)), osmomath.OneInt())
	s.Require().NoError(err)
	s.Require().True(sharesOut.IsPositive())

	tokenInAmt, err := s.App.GammKeeper.JoinSwapShareAmountOut(s.Ctx, creator, plainPoolID, "foo", types.OneShare, osmomath.NewInt(1_000_000))
	s.Require().NoError(err)
	s.Require().True(tokenInAmt.IsPositive())

	tokenOutAmt, err := s.App.GammKeeper.ExitSwapShareAmountIn(s.Ctx, creator, plainPoolID, "foo", types.OneShare, osmomath.OneInt())
	s.Require().NoError(err)
	s.Require().True(tokenOutAmt.IsPositive())

	sharesIn, err := s.App.GammKeeper.ExitSwapExactAmountOut(s.Ctx, creator, plainPoolID, sdk.NewInt64Coin("foo", 50), types.InitPoolSharesSupply)
	s.Require().NoError(err)
	s.Require().True(sharesIn.IsPositive())
}

// TestGuardrails_DustRoundingExitPoolBlocked verifies that ExitPool rejects exits where
// the tokenization asset truncates to 0 while the non-tokenization leg is positive, and succeeds
// when the tokenization leg exits >= 1 unit (enforcing x/tokenization approvals).
func (s *KeeperTestSuite) TestGuardrails_DustRoundingExitPoolBlocked() {
	s.SetupTest()

	creator := s.TestAccs[0]
	colID, aliasDenom, _, _ := s.createGuardrailCollection(creator, "dusttok", "dustwrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 1_000)
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 100_000_000_000)))

	// Highly asymmetric pool: 100 badgeslp vs 100_000_000_000 ubadge (totalShares = 100 * 10^18).
	poolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 100)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 100_000_000_000)},
		},
	))
	s.Require().NoError(err)

	// Exiting 0.5% of total shares: ubadge yields 500_000_000 (> 0), but badgeslp truncates floor(100 * 0.005) = 0!
	halfPercentShares := types.InitPoolSharesSupply.QuoRaw(200)
	_, err = s.App.GammKeeper.ExitPool(s.Ctx, creator, poolID, halfPercentShares, sdk.Coins{})
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "dust exit truncating badgeslp to 0 must be blocked")

	// Exiting 2% of total shares: badgeslp yields 2 (>= 1) and ubadge yields 2_000_000_000 -> succeeds!
	twoPercentShares := types.InitPoolSharesSupply.QuoRaw(50)
	exitCoins, err := s.App.GammKeeper.ExitPool(s.Ctx, creator, poolID, twoPercentShares, sdk.Coins{})
	s.Require().NoError(err)
	s.Require().True(exitCoins.AmountOf(aliasDenom).GTE(osmomath.OneInt()))
	s.Require().True(exitCoins.AmountOf("ubadge").IsPositive())
}

// TestGuardrails_BalancedLPAndSwapsEnforceTokenizationApprovals verifies:
// - Balanced JoinPoolNoSwap & ExitPool succeed for whitelisted users and fail for non-whitelisted users.
// - Direct & multi-hop swaps enforce x/tokenization approvals (including affiliate fee recipients).
func (s *KeeperTestSuite) TestGuardrails_BalancedLPAndSwapsEnforceTokenizationApprovals() {
	s.SetupTest()

	creator := s.TestAccs[0]
	compliantUser := s.TestAccs[1]
	blockedUser := s.TestAccs[2]

	// First create a collection with open approvals so we can compute the pool address,
	// then update collection approvals to whitelist only {creator, compliantUser, poolAddr1}.
	colID, aliasDenom, _, _ := s.createGuardrailCollection(creator, "kyctok", "kycwrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 100_000)
	s.mintCollectionTokens(colID, compliantUser, 100_000)
	s.mintCollectionTokens(colID, blockedUser, 100_000)

	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000), sdk.NewInt64Coin("uatom", 10_000_000)))
	s.FundAcc(compliantUser, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000), sdk.NewInt64Coin("uatom", 10_000_000)))
	s.FundAcc(blockedUser, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000), sdk.NewInt64Coin("uatom", 10_000_000)))

	// Pool 1: [badgeslp:1:kyctok, ubadge]
	pool1ID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	// Pool 2: [ubadge, uatom] for multi-hop swap uatom -> ubadge -> badgeslp
	pool2ID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("uatom", 10_000)},
		},
	))
	s.Require().NoError(err)

	pool1, err := s.App.GammKeeper.GetPool(s.Ctx, pool1ID)
	s.Require().NoError(err)

	// Now tighten collection approvals to whitelist ONLY {creator, compliantUser, pool1.GetAddress()}.
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)

	_, err = tokMsgServer.CreateAddressLists(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgCreateAddressLists{
		Creator: creator.String(),
		AddressLists: []*tokenizationtypes.AddressListInput{
			{
				ListId:    "kyconly",
				Addresses: []string{creator.String(), compliantUser.String(), pool1.GetAddress().String()},
				Whitelist: true,
			},
		},
	})
	s.Require().NoError(err)

	_, err = tokMsgServer.UniversalUpdateCollection(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   creator.String(),
		CollectionId:              colID,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "kyc-transfer",
				FromListId:        "kyconly",
				ToListId:          "kyconly",
				InitiatedByListId: "kyconly",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: false,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	})
	s.Require().NoError(err)

	// 1. Balanced JoinPoolNoSwap & ExitPool: compliantUser succeeds, blockedUser fails!
	_, sharesOut, err := s.App.GammKeeper.JoinPoolNoSwap(s.Ctx, compliantUser, pool1ID, types.OneShare.MulRaw(10), sdk.Coins{})
	s.Require().NoError(err)
	s.Require().True(sharesOut.IsPositive())

	exitCoins, err := s.App.GammKeeper.ExitPool(s.Ctx, compliantUser, pool1ID, sharesOut.QuoRaw(2), sdk.Coins{})
	s.Require().NoError(err)
	s.Require().True(exitCoins.AmountOf(aliasDenom).IsPositive())

	_, _, err = s.App.GammKeeper.JoinPoolNoSwap(s.Ctx, blockedUser, pool1ID, types.OneShare.MulRaw(10), sdk.Coins{})
	s.Require().Error(err, "unwhitelisted user must fail balanced JoinPoolNoSwap via x/tokenization")

	// 2. Direct swap ubadge -> badgeslp: compliantUser succeeds, blockedUser fails!
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, compliantUser,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: pool1ID, TokenOutDenom: aliasDenom}},
		sdk.NewInt64Coin("ubadge", 500), osmomath.OneInt(), nil,
	)
	s.Require().NoError(err)

	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, blockedUser,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: pool1ID, TokenOutDenom: aliasDenom}},
		sdk.NewInt64Coin("ubadge", 500), osmomath.OneInt(), nil,
	)
	s.Require().Error(err, "unwhitelisted user must fail direct swap into badgeslp")

	// 3. Multi-hop swap uatom -> ubadge -> badgeslp: compliantUser succeeds, blockedUser fails!
	multiHop := []poolmanagertypes.SwapAmountInRoute{
		{PoolId: pool2ID, TokenOutDenom: "ubadge"},
		{PoolId: pool1ID, TokenOutDenom: aliasDenom},
	}
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, compliantUser, multiHop,
		sdk.NewInt64Coin("uatom", 500), osmomath.OneInt(), nil,
	)
	s.Require().NoError(err)

	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, blockedUser, multiHop,
		sdk.NewInt64Coin("uatom", 500), osmomath.OneInt(), nil,
	)
	s.Require().Error(err, "unwhitelisted user must fail multi-hop swap into badgeslp")

	// 4. Direct swap with unwhitelisted affiliate recipient in badgeslp output MUST fail!
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, compliantUser,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: pool1ID, TokenOutDenom: aliasDenom}},
		sdk.NewInt64Coin("ubadge", 500), osmomath.NewInt(100),
		[]poolmanagertypes.Affiliate{{Address: blockedUser.String(), BasisPointsFee: "500"}},
	)
	s.Require().Error(err, "swap paying badgeslp affiliate fee to unwhitelisted affiliate must fail")

	// Affiliate fee paid to whitelisted creator succeeds!
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, compliantUser,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: pool1ID, TokenOutDenom: aliasDenom}},
		sdk.NewInt64Coin("ubadge", 500), osmomath.NewInt(100),
		[]poolmanagertypes.Affiliate{{Address: creator.String(), BasisPointsFee: "500"}},
	)
	s.Require().NoError(err)
}

// TestGuardrails_LPShareTransfersRestrictedForTokenizationPools verifies that gamm/pool/<id>
// LP shares of badgeslp: and badges: pools cannot be transferred via MsgSend, MsgMultiSend,
// x/sendmanager, direct send to gamm module address, PreciseBankKeeper, IBC TransferKeeper,
// or pool-of-pools, while plain pool LP shares remain transferable.
func (s *KeeperTestSuite) TestGuardrails_LPShareTransfersRestrictedForTokenizationPools() {
	s.SetupTest()

	creator := s.TestAccs[0]
	recipient := s.TestAccs[1]
	colID, aliasDenom, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "lpsharealias", "lpsharewrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 200_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 100_000)
	s.FundAcc(creator, sdk.NewCoins(
		sdk.NewInt64Coin("ubadge", 10_000_000),
		sdk.NewInt64Coin("foo", 10_000_000),
		sdk.NewInt64Coin("bar", 10_000_000),
	))

	aliasPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	wrapPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(wrapDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	plainPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("foo", 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("bar", 10_000)},
		},
	))
	s.Require().NoError(err)

	bankMsgServer := bankkeeper.NewMsgServerImpl(s.App.BankKeeper)
	smMsgServer := sendmanagerkeeper.NewMsgServerImpl(s.App.SendmanagerKeeper)
	gammModuleAddr := authtypes.NewModuleAddress(types.ModuleName)
	wctx := sdk.WrapSDKContext(s.Ctx)

	for _, tc := range []struct {
		name   string
		poolID uint64
	}{
		{name: "badgeslp pool shares", poolID: aliasPoolID},
		{name: "badges wrapped pool shares", poolID: wrapPoolID},
	} {
		shareDenom := types.GetPoolShareDenom(tc.poolID)
		shareCoin := sdk.NewCoin(shareDenom, types.OneShare)
		shareCoins := sdk.NewCoins(shareCoin)

		// 1. x/bank MsgSend -> blocked
		_, err = bankMsgServer.Send(wctx, &banktypes.MsgSend{
			FromAddress: creator.String(),
			ToAddress:   recipient.String(),
			Amount:      shareCoins,
		})
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: MsgSend must be blocked", tc.name)

		// 2. x/bank MsgMultiSend -> blocked
		_, err = bankMsgServer.MultiSend(wctx, &banktypes.MsgMultiSend{
			Inputs:  []banktypes.Input{{Address: creator.String(), Coins: shareCoins}},
			Outputs: []banktypes.Output{{Address: recipient.String(), Coins: shareCoins}},
		})
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: MsgMultiSend must be blocked", tc.name)

		// 3. x/sendmanager MsgSendWithAliasRouting & keeper -> blocked
		_, err = smMsgServer.SendWithAliasRouting(wctx, &sendmanagertypes.MsgSendWithAliasRouting{
			FromAddress: creator.String(),
			ToAddress:   recipient.String(),
			Amount:      shareCoins,
		})
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: x/sendmanager Msg must be blocked", tc.name)

		err = s.App.SendmanagerKeeper.SendCoinsWithAliasRouting(s.Ctx, creator, recipient, shareCoins)
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: x/sendmanager keeper must be blocked", tc.name)

		// 4. Direct send to gamm module address outside BurnPoolShareFromAccount -> blocked!
		err = s.App.BankKeeper.SendCoins(s.Ctx, creator, gammModuleAddr, shareCoins)
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: direct SendCoins to gamm module addr must be blocked", tc.name)

		err = s.App.BankKeeper.SendCoinsFromAccountToModule(s.Ctx, creator, types.ModuleName, shareCoins)
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: SendCoinsFromAccountToModule without context tag must be blocked", tc.name)

		// 5. PreciseBankKeeper (used by EVM precompile 0x0804 / ERC20 / EVM paths) -> blocked!
		err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, shareCoins)
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: PreciseBankKeeper.SendCoins must be blocked", tc.name)

		// 6. Pool-of-pools CreatePool with [gamm/pool/<restricted>, ubadge] -> blocked!
		_, err = s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
			creator,
			balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
			[]balancer.PoolAsset{
				{Weight: osmomath.NewInt(1), Token: shareCoin},
				{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
			},
		))
		s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted, "%s: pool-of-pools must be blocked", tc.name)

		// Verify recipient still has zero shares.
		s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, recipient, shareDenom).IsZero())
	}

	// Plain [foo, bar] pool LP shares stay freely transferable across bank, multi-send, sendmanager, precisebank, and pool-of-pools!
	plainShareDenom := types.GetPoolShareDenom(plainPoolID)
	plainShareCoins := sdk.NewCoins(sdk.NewCoin(plainShareDenom, types.OneShare))

	_, err = bankMsgServer.Send(wctx, &banktypes.MsgSend{
		FromAddress: creator.String(),
		ToAddress:   recipient.String(),
		Amount:      plainShareCoins,
	})
	s.Require().NoError(err)

	_, err = bankMsgServer.MultiSend(wctx, &banktypes.MsgMultiSend{
		Inputs:  []banktypes.Input{{Address: creator.String(), Coins: plainShareCoins}},
		Outputs: []banktypes.Output{{Address: recipient.String(), Coins: plainShareCoins}},
	})
	s.Require().NoError(err)

	err = s.App.SendmanagerKeeper.SendCoinsWithAliasRouting(s.Ctx, creator, recipient, plainShareCoins)
	s.Require().NoError(err)

	err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, plainShareCoins)
	s.Require().NoError(err)

	_, err = s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin(plainShareDenom, types.OneShare)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err, "pool-of-pools with plain pool shares must remain allowed")
}

// TestGuardrails_BadgeslpBankBlockedAndFailClosedRouting verifies:
// - Direct x/bank transfers of badgeslp:* (registered or unregistered) are ALWAYS blocked.
// - SendCoinsToPoolWithAliasRouting & SendCoinsFromPoolWithAliasRouting fail closed on unregistered badgeslp:.
// - CheckIsAliasDenom("badges:1:<alias>") == false and CheckIsAliasDenom("badgeslp:1:<alias>") == true.
// - SendmanagerKeeper.IsICS20Compatible returns false for all badgeslp: denoms even if unregistered.
func (s *KeeperTestSuite) TestGuardrails_BadgeslpBankBlockedAndFailClosedRouting() {
	s.SetupTest()

	creator := s.TestAccs[0]
	recipient := s.TestAccs[1]
	colID, aliasDenom, _, _ := s.createGuardrailCollection(creator, "samealias", "otherwrap", nil, nil)

	// Prefix confusion check: badges:<id>:<alias> MUST NOT be classified as alias denom!
	s.Require().True(s.App.TokenizationKeeper.CheckIsAliasDenom(s.Ctx, aliasDenom))
	s.Require().False(s.App.TokenizationKeeper.CheckIsAliasDenom(s.Ctx, tokenizationkeeper.WrappedDenomPrefix+colID.String()+":samealias"))

	// IsICS20Compatible MUST return false for registered AND unregistered badgeslp: denoms.
	unregisteredAlias := "badgeslp:999:doesnotexist"
	unregisteredOnExistingCol := tokenizationkeeper.AliasDenomPrefix + colID.String() + ":notregistered"
	s.Require().False(s.App.SendmanagerKeeper.IsICS20Compatible(s.Ctx, aliasDenom))
	s.Require().False(s.App.SendmanagerKeeper.IsICS20Compatible(s.Ctx, unregisteredAlias))
	s.Require().False(s.App.SendmanagerKeeper.IsICS20Compatible(s.Ctx, unregisteredOnExistingCol))
	s.Require().True(s.App.SendmanagerKeeper.IsICS20Compatible(s.Ctx, "ubadge"))

	// Direct x/bank transfers of ANY badgeslp: denom are ALWAYS blocked.
	for _, denom := range []string{aliasDenom, unregisteredAlias, unregisteredOnExistingCol} {
		coins := sdk.NewCoins(sdk.NewInt64Coin(denom, 10))
		s.Require().NoError(s.App.BankKeeper.MintCoins(s.Ctx, "mint", coins))

		err := s.App.BankKeeper.SendCoinsFromModuleToAccount(s.Ctx, "mint", creator, coins)
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "x/bank transfer of %s must be blocked", denom)

		err = s.App.BankKeeper.SendCoins(s.Ctx, creator, recipient, coins)
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "x/bank SendCoins of %s must be blocked", denom)

		err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, coins)
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "PreciseBankKeeper.SendCoins of %s must be blocked", denom)
	}

	// SendCoinsToPoolWithAliasRouting & SendCoinsFromPoolWithAliasRouting MUST fail closed on unregistered badgeslp:.
	for _, denom := range []string{unregisteredAlias, unregisteredOnExistingCol} {
		coins := sdk.NewCoins(sdk.NewInt64Coin(denom, 10))

		err := s.App.TokenizationKeeper.SendCoinsToPoolWithAliasRouting(s.Ctx, creator, recipient, coins)
		s.Require().Error(err, "SendCoinsToPoolWithAliasRouting must fail closed for unregistered %s", denom)

		err = s.App.TokenizationKeeper.SendCoinsFromPoolWithAliasRouting(s.Ctx, creator, recipient, coins)
		s.Require().Error(err, "SendCoinsFromPoolWithAliasRouting must fail closed for unregistered %s", denom)
	}
}

// TestGuardrails_ArchivedWrappedBadgesFrozenAndResumed verifies that badges:<id>:<denom>
// works when active, is completely frozen across x/bank, x/sendmanager, PreciseBankKeeper,
// and x/gamm when IsArchived = true, and resumes cleanly when unarchived.
func (s *KeeperTestSuite) TestGuardrails_ArchivedWrappedBadgesFrozenAndResumed() {
	s.SetupTest()

	creator := s.TestAccs[0]
	recipient := s.TestAccs[1]
	colID, _, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "archalias", "archwrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 100_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 50_000)
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000)))
	s.FundAcc(recipient, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000)))

	// Create pool with wrapped denom while active -> succeeds!
	poolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(wrapDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	// While active: x/bank transfer, PreciseBankKeeper transfer, and x/gamm swap ALL succeed.
	s.Require().NoError(s.App.BankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 100))))
	s.Require().NoError(s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 100))))
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, recipient,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: wrapDenom}},
		sdk.NewInt64Coin("ubadge", 100), osmomath.OneInt(), nil,
	)
	s.Require().NoError(err)

	// Archive the collection -> ALL paths MUST freeze!
	s.setCollectionArchived(creator, colID, true)

	err = s.App.BankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "archived badges: bank send must fail")

	err = s.App.SendmanagerKeeper.SendCoinsWithAliasRouting(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "archived badges: sendmanager send must fail")

	err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "archived badges: precisebank send must fail")

	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, recipient,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: wrapDenom}},
		sdk.NewInt64Coin("ubadge", 100), osmomath.OneInt(), nil,
	)
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "archived badges: gamm swap must fail")

	// Unarchive the collection -> transfers & swaps resume cleanly!
	s.setCollectionArchived(creator, colID, false)

	s.Require().NoError(s.App.BankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10))))
	s.Require().NoError(s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10))))
	_, err = s.App.PoolManagerKeeper.RouteExactAmountIn(
		s.Ctx, recipient,
		[]poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: wrapDenom}},
		sdk.NewInt64Coin("ubadge", 100), osmomath.OneInt(), nil,
	)
	s.Require().NoError(err)

	// Malformed/unknown badges: denom fails closed in SendRestrictionFn too!
	err = s.App.BankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin("badges:9999:ghost", 1)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed)
}

// TestGuardrails_ValidatePoolCreationAllowedAndShareDenomParsing verifies all fail-closed
// checks in ValidatePoolCreationAllowed and GetPoolIdFromShareDenom edge cases.
func (s *KeeperTestSuite) TestGuardrails_ValidatePoolCreationAllowedAndShareDenomParsing() {
	s.SetupTest()

	// 1. GetPoolIdFromShareDenom edge cases
	id, err := types.GetPoolIdFromShareDenom("gamm/pool/12")
	s.Require().NoError(err)
	s.Require().Equal(uint64(12), id)

	for _, bad := range []string{"pool/12", "gamm/pool/abc", "gamm/pool/01", "gamm/pool/", "gamm/pool/l1", "gggamm/pool/1"} {
		_, err := types.GetPoolIdFromShareDenom(bad)
		s.Require().Error(err, "GetPoolIdFromShareDenom(%q) must fail", bad)
	}

	creator := s.TestAccs[0]
	colID, aliasDenom, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "valalias", "valwrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 100_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 50_000)
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000)))

	// Create a collection with DisablePoolCreation: true
	disabledColID, disabledAlias, _, _ := s.createGuardrailCollection(
		creator, "disalias", "diswrap", nil,
		&tokenizationtypes.InvariantsAddObject{DisablePoolCreation: true},
	)
	s.Require().True(disabledColID.GT(sdkmath.ZeroUint()))

	// Create a valid pool with aliasDenom to test pool-of-pools rejection
	restrictedPoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 1_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 1_000)},
		},
	))
	s.Require().NoError(err)

	// Fail-closed ValidatePoolCreationAllowed checks:
	// a. Non-existent collection (badges: and badgeslp:)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("badges:9999:foo", 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrTokenizationPoolOperationDisallowed,
	)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("badgeslp:9999:foo", 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrTokenizationPoolOperationDisallowed,
	)

	// b. Unregistered badgeslp: on existing collection
	unregAlias := tokenizationkeeper.AliasDenomPrefix + colID.String() + ":unregistered"
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin(unregAlias, 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrTokenizationPoolOperationDisallowed,
	)

	// c. DisablePoolCreation: true
	err = s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin(disabledAlias, 10), sdk.NewInt64Coin("ubadge", 10)))
	s.Require().Error(err)
	s.Require().Contains(err.Error(), "disablePoolCreation")

	// d. Archived collection
	s.setCollectionArchived(creator, colID, true)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin(aliasDenom, 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrTokenizationPoolOperationDisallowed,
	)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrTokenizationPoolOperationDisallowed,
	)
	s.setCollectionArchived(creator, colID, false)

	// e. Pool-of-pools referencing restricted pool, unknown pool, or malformed share denom
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin(types.GetPoolShareDenom(restrictedPoolID), 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrPoolShareTransferRestricted,
	)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("gamm/pool/99999", 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrPoolShareTransferRestricted,
	)
	s.Require().ErrorIs(
		s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("gamm/pool/abc", 10), sdk.NewInt64Coin("ubadge", 10))),
		types.ErrPoolShareTransferRestricted,
	)
}

// TestGuardrails_BankRestrictionSharedAcrossTransferAndPreciseBank verifies that
// BankKeeper.AppendSendRestriction registered in app.New propagates to all keepers that
// received app.BankKeeper by value (TransferKeeper/IBC escrow, PreciseBankKeeper/EVM precompile
// bank path, SendmanagerKeeper) via the shared *sendRestriction pointer.
func (s *KeeperTestSuite) TestGuardrails_BankRestrictionSharedAcrossTransferAndPreciseBank() {
	s.SetupTest()

	creator := s.TestAccs[0]
	recipient := s.TestAccs[1]
	colID, aliasDenom, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "ibcalias", "ibcwrap", nil, nil)
	s.mintCollectionTokens(colID, creator, 100_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 50_000)
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000)))

	poolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 10_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000)},
		},
	))
	s.Require().NoError(err)

	shareDenom := types.GetPoolShareDenom(poolID)
	shareCoin := sdk.NewCoin(shareDenom, types.OneShare)

	// 1. TransferKeeper (IBC transfer unescrow path) enforces SendRestrictionFn via shared BankKeeper *sendRestriction!
	// Fund the IBC channel escrow address with wrapDenom while active, then archive the collection and verify
	// returning the native token via TransferKeeper.OnRecvPacket (which calls k.bankKeeper.SendCoins(escrow -> receiver))
	// is rejected by SendRestrictionFn, and succeeds once unarchived.
	escrowAddr := transfertypes.GetEscrowAddress("transfer", "channel-1")
	s.Require().NoError(s.App.BankKeeper.SendCoins(s.Ctx, creator, escrowAddr, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 100))))
	s.App.TransferKeeper.SetTotalEscrowForDenom(s.Ctx, sdk.NewInt64Coin(wrapDenom, 100))

	returningNativeToken := transfertypes.Token{
		Denom: transfertypes.Denom{
			Base:  wrapDenom,
			Trace: []transfertypes.Hop{{PortId: "transfer", ChannelId: "channel-0"}},
		},
		Amount: "10",
	}

	s.setCollectionArchived(creator, colID, true)
	err = s.App.TransferKeeper.OnRecvPacket(s.Ctx, transfertypes.InternalTransferRepresentation{
		Token:  returningNativeToken,
		Sender: "remote-sender", Receiver: recipient.String(),
	}, "transfer", "channel-0", "transfer", "channel-1")
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "TransferKeeper must enforce SendRestrictionFn on archived wrapped badges: denom")

	// Also verify TransferKeeper rejects unescrowing restricted LP shares via OnRecvPacket.
	err = s.App.TransferKeeper.OnRecvPacket(s.Ctx, transfertypes.InternalTransferRepresentation{
		Token: transfertypes.Token{
			Denom: transfertypes.Denom{
				Base:  shareDenom,
				Trace: []transfertypes.Hop{{PortId: "transfer", ChannelId: "channel-0"}},
			},
			Amount: types.OneShare.String(),
		},
		Sender: "remote-sender", Receiver: recipient.String(),
	}, "transfer", "channel-0", "transfer", "channel-1")
	s.Require().Error(err, "TransferKeeper must enforce SendRestrictionFn on restricted LP shares")

	// Unarchiving resumes TransferKeeper unescrow of wrapDenom cleanly!
	s.setCollectionArchived(creator, colID, false)
	err = s.App.TransferKeeper.OnRecvPacket(s.Ctx, transfertypes.InternalTransferRepresentation{
		Token:  returningNativeToken,
		Sender: "remote-sender", Receiver: recipient.String(),
	}, "transfer", "channel-0", "transfer", "channel-1")
	s.Require().NoError(err, "TransferKeeper unescrow must succeed once collection is unarchived")
	s.Require().Equal(sdkmath.NewInt(10), s.App.BankKeeper.GetBalance(s.Ctx, recipient, wrapDenom).Amount)

	// Re-archive for PreciseBankKeeper checks below.
	s.setCollectionArchived(creator, colID, true)

	// 2. PreciseBankKeeper (backs EVM Bank precompile 0x0804, SendManager precompile 0x1003, ERC20)
	// rejects restricted LP shares, archived wrapped coins, and badgeslp: denoms.
	err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(shareCoin))
	s.Require().ErrorIs(err, types.ErrPoolShareTransferRestricted)

	err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 10)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed)

	err = s.App.PreciseBankKeeper.SendCoins(s.Ctx, creator, recipient, sdk.NewCoins(sdk.NewInt64Coin(aliasDenom, 10)))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed)
}

func (s *KeeperTestSuite) TestPoolCreationRejectsNonCanonicalTokenizationDenoms() {
	s.SetupTest()

	creator := s.TestAccs[0]
	colID, aliasDenom, wrapDenom, wrapperAddr := s.createGuardrailCollection(creator, "foo", "wrapfoo", nil, nil)
	s.Require().Equal(sdkmath.NewUint(1), colID)
	s.mintCollectionTokens(colID, creator, 100_000)
	s.wrapCollectionTokens(colID, creator, wrapperAddr, 50_000)
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("ubadge", 10_000_000)))

	nonCanonicalAlias := "badgeslp:01:foo"
	nonCanonicalAlias2 := "badgeslp:001:foo"
	nonCanonicalWrap := "badges:01:wrapfoo"

	// ValidatePoolCreationAllowed rejects non-canonical collection IDs and
	// canonical/non-canonical asset pairs referencing the same collection.
	for _, coins := range []sdk.Coins{
		sdk.NewCoins(sdk.NewInt64Coin(nonCanonicalAlias, 100), sdk.NewInt64Coin("ubadge", 100)),
		sdk.NewCoins(sdk.NewInt64Coin(nonCanonicalAlias2, 100), sdk.NewInt64Coin("ubadge", 100)),
		sdk.NewCoins(sdk.NewInt64Coin(nonCanonicalWrap, 100), sdk.NewInt64Coin("ubadge", 100)),
		sdk.NewCoins(sdk.NewInt64Coin(aliasDenom, 100), sdk.NewInt64Coin(nonCanonicalAlias, 100)),
		sdk.NewCoins(sdk.NewInt64Coin(wrapDenom, 100), sdk.NewInt64Coin(nonCanonicalWrap, 100)),
	} {
		err := s.App.GammKeeper.ValidatePoolCreationAllowed(s.Ctx, coins)
		s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed, "expected ValidatePoolCreationAllowed to reject %s", coins.String())
	}

	// End-to-end CreatePool rejects non-canonical alias denom and duplicate canonical/non-canonical pairs.
	_, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(nonCanonicalAlias, 1_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 1_000)},
		},
	))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed)

	_, err = s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 1_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(nonCanonicalAlias, 1_000)},
		},
	))
	s.Require().ErrorIs(err, types.ErrTokenizationPoolOperationDisallowed)

	// Canonical alias denom still succeeds.
	_, err = s.App.PoolManagerKeeper.CreatePool(s.Ctx, balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 1_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 1_000)},
		},
	))
	s.Require().NoError(err)
}
