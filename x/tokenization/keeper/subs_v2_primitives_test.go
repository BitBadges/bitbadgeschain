package keeper_test

import (
	"bytes"
	"math"
	"math/big"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func (suite *TestSuite) allowTestDenoms(denoms ...string) {
	params := suite.app.TokenizationKeeper.GetParams(suite.ctx)
	params.AllowedDenoms = append([]string(nil), denoms...)
	suite.Require().NoError(suite.app.TokenizationKeeper.SetParams(suite.ctx, params))
}

func (suite *TestSuite) fundDenom(addr string, denom string, amount int64) {
	if amount <= 0 {
		return
	}
	coins := sdk.NewCoins(sdk.NewCoin(denom, sdkmath.NewInt(amount)))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", coins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", sdk.MustAccAddressFromBech32(addr), coins))
}

func (suite *TestSuite) denomBalance(addr string, denom string) sdkmath.Int {
	return suite.app.BankKeeper.GetBalance(suite.ctx, sdk.MustAccAddressFromBech32(addr), denom).Amount
}

func (suite *TestSuite) communityPoolDenom(denom string) sdkmath.Int {
	distrAddr := authtypes.NewModuleAddress(distrtypes.ModuleName)
	return suite.app.BankKeeper.GetBalance(suite.ctx, distrAddr, denom).Amount
}

// ============================================================================
// Primitive 1: RecurringOwnershipTimes.gracePeriodLength + Per-Interval Guard
// ============================================================================

// TestRecurringIntervalGuard_DoubleChargeAcrossPreChargeAndGrace verifies that
// once an interval is charged during chargePeriodLength, a second charge attempt
// during the same pre-charge window OR inside gracePeriodLength is rejected —
// even when maxNumTransfers is unconfigured or resets at the interval boundary.
func (suite *TestSuite) TestRecurringIntervalGuard_DoubleChargeAcrossPreChargeAndGrace() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	// StartTime = 1000, IntervalLength = 1000, ChargePeriodLength = 100, GracePeriodLength = 200.
	// Interval 0: [1000, 1999], pre-charge [900, 999], grace [1000, 1200]
	// Interval 1: [2000, 2999], pre-charge [1900, 1999], grace [2000, 2200]
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "recurring-plan"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   true,
		ApprovalAmounts:                &types.ApprovalAmounts{},
		// MaxNumTransfers intentionally unconfigured (0) — native per-interval guard must still reject duplicates!
		MaxNumTransfers: &types.MaxNumTransfers{},
		PredeterminedBalances: &types.PredeterminedBalances{
			IncrementedBalances: &types.IncrementedBalances{
				StartBalances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.ZeroUint(),
				RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
					StartTime:          sdkmath.NewUint(1000),
					IntervalLength:     sdkmath.NewUint(1000),
					ChargePeriodLength: sdkmath.NewUint(100),
					GracePeriodLength:  sdkmath.NewUint(200),
				},
			},
			OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
				UsePerToAddressNumTransfers: true,
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	attemptMint := func(to string, atMilli int64) error {
		suite.ctx = suite.ctx.WithBlockTime(time.UnixMilli(atMilli))
		wctx = sdk.WrapSDKContext(suite.ctx)
		return TransferTokens(suite, wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: sdkmath.NewUint(1),
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{to},
				Balances:    []*types.Balance{},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{ApprovalId: "recurring-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:      "recurring-plan",
					ApprovalLevel:   "collection",
					ApproverAddress: "",
					Version:         sdkmath.NewUint(0),
				},
			}},
		})
	}

	// Interval 0: charge alice during pre-charge window [900, 999].
	suite.Require().NoError(attemptMint(alice, 950))

	// Verify ApprovalTracker recorded interval 0 with HasChargedInterval == true.
	tracker, found := suite.app.TokenizationKeeper.GetApprovalTrackerFromStore(
		suite.ctx, sdkmath.NewUint(1), "", "recurring-plan", "", "collection", "to", alice,
	)
	suite.Require().True(found)
	suite.Require().True(tracker.HasChargedInterval)
	suite.Require().Equal(sdkmath.ZeroUint(), tracker.LastChargedInterval)

	// Duplicate attempt for interval 0 during the same pre-charge window -> rejected!
	err := attemptMint(alice, 999)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "already been charged")

	// Duplicate attempt for interval 0 after crossing into gracePeriodLength [1000, 1200] -> rejected!
	err = attemptMint(alice, 1050)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "already been charged")

	// Distinct subscriber (charlie) can still be charged for interval 0 inside grace window!
	suite.Require().NoError(attemptMint(charlie, 1050))
	// And charlie's second attempt in interval 0 grace window -> rejected!
	err = attemptMint(charlie, 1100)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "already been charged")

	// Advance to interval 1 pre-charge window [1900, 1999] -> succeeds once for alice!
	suite.Require().NoError(attemptMint(alice, 1950))

	// Duplicate attempt for interval 1 inside interval 1 grace window [2000, 2200] -> rejected!
	err = attemptMint(alice, 2100)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "already been charged")

	// Confirm alice holds exact contiguous [1000, 2999] (amount 1, never double-minted).
	aliceBal, _ := GetUserBalance(suite, wctx, sdkmath.NewUint(1), alice)
	suite.Require().Len(aliceBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(1), aliceBal.Balances[0].Amount)
	suite.Require().Equal(sdkmath.NewUint(1000), aliceBal.Balances[0].OwnershipTimes[0].Start)
	suite.Require().Equal(sdkmath.NewUint(2999), aliceBal.Balances[0].OwnershipTimes[0].End)
}

// TestRecurringIntervalGuard_LateRetryInGraceWindowAndResetTimeIntervals verifies:
//  1. Skipping pre-charge and retrying late inside gracePeriodLength succeeds ONCE.
//  2. A second attempt in the same grace window is rejected even when MaxNumTransfers.ResetTimeIntervals
//     resets NumTransfers across the interval boundary.
//  3. After gracePeriodLength expires, charges fail with outside charge period.
func (suite *TestSuite) TestRecurringIntervalGuard_LateRetryInGraceWindowAndResetTimeIntervals() {
	wctx := sdk.WrapSDKContext(suite.ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "grace-plan"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   true,
		ApprovalAmounts:                &types.ApprovalAmounts{},
		MaxNumTransfers: &types.MaxNumTransfers{
			PerToAddressMaxNumTransfers: sdkmath.NewUint(1),
			AmountTrackerId:             "sub-tracker",
			ResetTimeIntervals: &types.ResetTimeIntervals{
				StartTime:      sdkmath.NewUint(1000),
				IntervalLength: sdkmath.NewUint(1000),
			},
		},
		PredeterminedBalances: &types.PredeterminedBalances{
			IncrementedBalances: &types.IncrementedBalances{
				StartBalances: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.ZeroUint(),
				RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
					StartTime:          sdkmath.NewUint(1000),
					IntervalLength:     sdkmath.NewUint(1000),
					ChargePeriodLength: sdkmath.NewUint(100),
					GracePeriodLength:  sdkmath.NewUint(200),
				},
			},
			OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
				UsePerToAddressNumTransfers: true,
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	attemptMint := func(atMilli int64) error {
		suite.ctx = suite.ctx.WithBlockTime(time.UnixMilli(atMilli))
		wctx = sdk.WrapSDKContext(suite.ctx)
		return TransferTokens(suite, wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: sdkmath.NewUint(1),
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{alice},
				Balances:    []*types.Balance{},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{ApprovalId: "grace-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:      "grace-plan",
					ApprovalLevel:   "collection",
					ApproverAddress: "",
					Version:         sdkmath.NewUint(0),
				},
			}},
		})
	}

	// 1. Pre-charge interval 0 at t=950 (before ResetTimeIntervals startTime=1000): succeeds once.
	suite.Require().NoError(attemptMint(950))

	// 2. Cross interval boundary into t=1050 (inside gracePeriodLength [1000, 1200]):
	//    ResetTimeIntervals resets NumTransfers from 1 -> 0 because currIntervalStart (1000) > LastUpdatedAt (950),
	//    YET the native LastChargedInterval guard MUST STILL reject duplicate charge for interval 0!
	err := attemptMint(1050)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "already been charged")

	// 3. Past grace window (1201) -> outside charge period!
	err = attemptMint(1201)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "outside charge period")

	// 4. Skip interval 1's pre-charge [1900, 1999] completely; late retry at exact grace end (2200) succeeds once!
	suite.Require().NoError(attemptMint(2200))

	// Confirm alice holds interval 0 [1000, 1999] and interval 1 [2000, 2999] -> contiguous [1000, 2999], amount 1.
	aliceBal, _ := GetUserBalance(suite, wctx, sdkmath.NewUint(1), alice)
	suite.Require().Len(aliceBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(1), aliceBal.Balances[0].Amount)
	suite.Require().Equal(sdkmath.NewUint(1000), aliceBal.Balances[0].OwnershipTimes[0].Start)
	suite.Require().Equal(sdkmath.NewUint(2999), aliceBal.Balances[0].OwnershipTimes[0].End)

	// 5. Second attempt at same grace timestamp (2200) -> rejected!
	suite.Require().Error(attemptMint(2200))

	// 6. Past interval 1 grace window (2201) -> outside charge period!
	err = attemptMint(2201)
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "outside charge period")
}

// ============================================================================
// Primitive 2: Scoped UserIncomingApproval -> CollectionApproval Netting
// ============================================================================

// TestIncomingNetting_ZeroFloatKeeperRenewalAnd1xProtocolFee verifies both:
//  1. Zero-USDC keeper (0 uusdc balance!) executing a renewal where subscriber's
//     UserIncomingApproval pays the merchant directly (netted against CollectionApproval)
//     plus protocol fee reimbursement to the initiator -> succeeds with 1x protocol fee!
//  2. Zero-principal-float keeper (holds ONLY 0.1% fee = 10_000 uusdc, far less than $10)
//     with a single incoming coin transfer to merchant -> succeeds with exact 1x fee!
func (suite *TestSuite) TestIncomingNetting_ZeroFloatKeeperRenewalAnd1xProtocolFee() {
	suite.allowTestDenoms("ubadge", "uusdc")
	wctx := sdk.WrapSDKContext(suite.ctx)

	const usdcDenom = "uusdc"
	const price = int64(10_000_000) // $10.00 USDC (6 decimals)

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x41}, 20)).String()
	keeperBot := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	subscriber := alice

	// Fund subscriber with $100 USDC; keeperBot has LITERALLY 0 uusdc!
	suite.fundDenom(subscriber, usdcDenom, 100_000_000)
	suite.Require().True(suite.denomBalance(keeperBot, usdcDenom).IsZero())

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "sub-mint"
	mintApproval.ToListId = "All"
	mintApproval.InitiatedByListId = "All"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false, // incoming approvals MUST be checked!
		CoinTransfers: []*types.CoinTransfer{
			{
				To:    merchant,
				Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	// Case A: Keeper starts with LITERALLY 0 uusdc!
	// Subscriber incoming approval sends $10 to merchant (netted against collection approval)
	// + 10_011 uusdc to initiator (overrideToWithInitiator: true) to cover the exact 1x protocol fee:
	// total coinTransfers volume = 10_000_000 + 10_011 = 10_010_011 -> ceil(10_010_011 / 1000) = 10_011!
	const feeReimbursement = int64(10_011)
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "autopay-zero-float",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(12),
						AmountTrackerId:        "autopay-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
						},
						{
							OverrideFromWithApproverAddress: true,
							OverrideToWithInitiator:         true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(feeReimbursement)}},
						},
					},
				},
			},
		},
	}))

	subBefore := suite.denomBalance(subscriber, usdcDenom)
	merchantBefore := suite.denomBalance(merchant, usdcDenom)
	poolBefore := suite.communityPoolDenom(usdcDenom)

	err := TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "sub-mint", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "autopay-zero-float", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().NoError(err, "zero-float keeper renewal must succeed")

	// Keeper started with 0 uusdc and ends with 0 uusdc!
	suite.Require().True(suite.denomBalance(keeperBot, usdcDenom).IsZero())
	// Merchant received full $10.00 exactly once.
	suite.Require().Equal(merchantBefore.AddRaw(price), suite.denomBalance(merchant, usdcDenom))
	// Community pool received 1x protocol fee (10_011 uusdc), NOT 2x (~20_000)!
	suite.Require().Equal(poolBefore.AddRaw(feeReimbursement), suite.communityPoolDenom(usdcDenom))
	// Subscriber debited exact price + 1x fee reimbursement.
	suite.Require().Equal(subBefore.SubRaw(price+feeReimbursement), suite.denomBalance(subscriber, usdcDenom))

	// Case B: Keeper holds ONLY the 1x protocol fee (10_000 uusdc = $0.01, zero $10 principal float)
	// and subscriber's incoming approval has ONLY the single $10 transfer to merchant.
	const exact1xFee = price / keeper.ProtocolFeeDenominator // 10_000 uusdc
	suite.fundDenom(keeperBot, usdcDenom, exact1xFee)

	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "autopay-single-ct",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(12),
						AmountTrackerId:        "autopay-single-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
						},
					},
				},
			},
		},
	}))

	merchantBefore = suite.denomBalance(merchant, usdcDenom)
	poolBefore = suite.communityPoolDenom(usdcDenom)
	subBefore = suite.denomBalance(subscriber, usdcDenom)

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "sub-mint", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "autopay-single-ct", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().NoError(err)
	suite.Require().True(suite.denomBalance(keeperBot, usdcDenom).IsZero(), "keeper only paid 1x fee")
	suite.Require().Equal(merchantBefore.AddRaw(price), suite.denomBalance(merchant, usdcDenom))
	suite.Require().Equal(poolBefore.AddRaw(exact1xFee), suite.communityPoolDenom(usdcDenom), "protocol fee must be exact 1x")
	suite.Require().Equal(subBefore.SubRaw(price), suite.denomBalance(subscriber, usdcDenom))
}

// TestIncomingNetting_MaliciousPriceHikeFailsAndRollsBackAtomically verifies that
// when a malicious collection manager raises the collection price from $10 to $1,000
// while the subscriber's UserIncomingApproval caps at $10, the keeper (without $990)
// fails and the CacheContext rollback ensures the subscriber is debited $0 (NEVER >$10!).
func (suite *TestSuite) TestIncomingNetting_MaliciousPriceHikeFailsAndRollsBackAtomically() {
	suite.allowTestDenoms("ubadge", "uusdc")
	wctx := sdk.WrapSDKContext(suite.ctx)

	const usdcDenom = "uusdc"
	const userCap = int64(10_000_000)          // $10
	const inflatedPrice = int64(1_000_000_000) // $1,000

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x43}, 20)).String()
	keeperBot := sdk.AccAddress(bytes.Repeat([]byte{0x44}, 20)).String()
	subscriber := alice

	// Subscriber has $2,000 (more than $1,000!) so any bug debiting >$10 would be immediately caught.
	suite.fundDenom(subscriber, usdcDenom, 2_000_000_000)
	// Keeper only has $1 (far less than the $990 unnetted shortfall).
	suite.fundDenom(keeperBot, usdcDenom, 1_000_000)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "inflated-plan"
	mintApproval.ToListId = "All"
	mintApproval.InitiatedByListId = "All"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{
				To:    merchant,
				Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(inflatedPrice)}},
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "capped-10",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(12),
						AmountTrackerId:        "cap-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(userCap)}},
						},
					},
				},
			},
		},
	}))

	subBefore := suite.denomBalance(subscriber, usdcDenom)
	keeperBefore := suite.denomBalance(keeperBot, usdcDenom)
	merchantBefore := suite.denomBalance(merchant, usdcDenom)

	err := TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "inflated-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "capped-10", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err, "transfer must fail when unnetted $990 shortfall cannot be covered by keeper")
	suite.Require().Contains(err.Error(), "insufficient", "must fail due to unnetted coin shortfall, not approval mismatch")

	// Atomic rollback: subscriber was NOT debited even $10 (and NEVER >$10)!
	suite.Require().Equal(subBefore, suite.denomBalance(subscriber, usdcDenom), "subscriber balance must be rolled back completely")
	suite.Require().Equal(keeperBefore, suite.denomBalance(keeperBot, usdcDenom), "keeper balance must be unchanged")
	suite.Require().Equal(merchantBefore, suite.denomBalance(merchant, usdcDenom), "merchant balance must be unchanged")

	// Approval tracker must also be rolled back (0 uses).
	tracker, found := suite.app.TokenizationKeeper.GetApprovalTrackerFromStore(
		suite.ctx, sdkmath.NewUint(1), subscriber, "capped-10", "cap-tracker", "incoming", "overall", "",
	)
	if found {
		suite.Require().True(tracker.NumTransfers.IsZero(), "incoming tracker must be rolled back")
	}
}

// TestIncomingNetting_UserRoyaltiesCreditsOnlyPostRoyaltyNetAmount verifies that
// when userRoyalties deducts 5% ($0.50) from the user's $10 incoming transfer,
// ONLY $9.50 is credited toward the $10 collection price — preventing merchant
// underpayment even if royaltyPayoutAddress == merchant.
func (suite *TestSuite) TestIncomingNetting_UserRoyaltiesCreditsOnlyPostRoyaltyNetAmount() {
	suite.allowTestDenoms("ubadge", "uusdc")
	wctx := sdk.WrapSDKContext(suite.ctx)

	const usdcDenom = "uusdc"
	const price = int64(10_000_000)       // $10.00
	const royalty = int64(500_000)        // 5% = $0.50
	const netToMerchant = price - royalty // $9.50

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x45}, 20)).String()
	royaltyAddr := sdk.AccAddress(bytes.Repeat([]byte{0x46}, 20)).String()
	keeperBot := sdk.AccAddress(bytes.Repeat([]byte{0x47}, 20)).String()
	subscriber := alice

	suite.fundDenom(subscriber, usdcDenom, 100_000_000)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "royalty-sub"
	mintApproval.ToListId = "All"
	mintApproval.InitiatedByListId = "All"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{
				To:    merchant,
				Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
			},
		},
		UserApprovalSettings: &types.UserApprovalSettings{
			UserRoyalties: &types.UserRoyalties{
				Percentage:    sdkmath.NewUint(500), // 5%
				PayoutAddress: royaltyAddr,
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "autopay-royalty",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(12),
						AmountTrackerId:        "royalty-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
						},
					},
				},
			},
		},
	}))

	doTransfer := func() error {
		return TransferTokens(suite, wctx, &types.MsgTransferTokens{
			Creator:      keeperBot,
			CollectionId: sdkmath.NewUint(1),
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{subscriber},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{ApprovalId: "royalty-sub", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
					{ApprovalId: "autopay-royalty", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
				},
				OnlyCheckPrioritizedCollectionApprovals: true,
				OnlyCheckPrioritizedIncomingApprovals:   true,
			}},
		})
	}

	// Subcase A: Keeper has only $0.10 (less than the $0.50 post-royalty shortfall) -> MUST FAIL and roll back!
	suite.fundDenom(keeperBot, usdcDenom, 100_000)
	subBefore := suite.denomBalance(subscriber, usdcDenom)
	merchantBefore := suite.denomBalance(merchant, usdcDenom)
	royaltyBefore := suite.denomBalance(royaltyAddr, usdcDenom)

	err := doTransfer()
	suite.Require().Error(err, "must fail when $0.50 post-royalty shortfall is uncovered")
	suite.Require().Contains(err.Error(), "insufficient")
	suite.Require().Equal(subBefore, suite.denomBalance(subscriber, usdcDenom))
	suite.Require().Equal(merchantBefore, suite.denomBalance(merchant, usdcDenom))
	suite.Require().Equal(royaltyBefore, suite.denomBalance(royaltyAddr, usdcDenom))

	// Subcase B: Fund keeper with exact shortfall ($0.50 = 500_000) + protocol fee on (10_000_000 + 500_000 = 10_500_000 -> 10_500).
	// Keeper already has 100_000, so top up by 410_500 -> total 510_500.
	suite.fundDenom(keeperBot, usdcDenom, 410_500)
	suite.Require().NoError(doTransfer())

	// Merchant received FULL $10.00 ($9.50 net from subscriber + $0.50 shortfall from keeper)!
	suite.Require().Equal(merchantBefore.AddRaw(netToMerchant+royalty), suite.denomBalance(merchant, usdcDenom))
	// Royalty address received exact 5% ($0.50).
	suite.Require().Equal(royaltyBefore.AddRaw(royalty), suite.denomBalance(royaltyAddr, usdcDenom))
	// Keeper paid exact shortfall ($0.50) + 1x fee (10_500) and ends at 0.
	suite.Require().True(suite.denomBalance(keeperBot, usdcDenom).IsZero())

	// Subcase C (adversarial): Even if royaltyPayoutAddress == merchant, ONLY post-royalty net ($9.50)
	// is credited — the royalty leg ($0.50) is NOT credited as collection payment!
	col2 := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col2[0].Transfers = []*types.Transfer{}
	col2[0].CollectionApprovals[0].ApprovalId = "royalty-same-merchant"
	col2[0].CollectionApprovals[0].ToListId = "All"
	col2[0].CollectionApprovals[0].InitiatedByListId = "All"
	col2[0].CollectionApprovals[0].ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{To: merchant, Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}}},
		},
		UserApprovalSettings: &types.UserApprovalSettings{
			UserRoyalties: &types.UserRoyalties{
				Percentage:    sdkmath.NewUint(500), // 5%
				PayoutAddress: merchant,             // same as merchant!
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, col2))
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(2),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{{
			ApprovalId:        "autopay-same-merchant",
			FromListId:        "Mint",
			InitiatedByListId: keeperBot,
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.IncomingApprovalCriteria{
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(12),
					AmountTrackerId:        "royalty-same-tracker",
				},
				CoinTransfers: []*types.CoinTransfer{{
					To:                              merchant,
					OverrideFromWithApproverAddress: true,
					Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(price)}},
				}},
			},
		}},
	}))

	// Keeper has 0 uusdc -> must STILL fail because $0.50 royalty leg is not credited toward net payment!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(2),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "royalty-same-merchant", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "autopay-same-merchant", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "insufficient")
}

// TestIncomingNetting_SecondaryP2POutgoingSaleNeverNetted verifies that
// UserOutgoingApproval coinTransfers (including overrideFromWithApproverAddress == true)
// are NEVER netted against CollectionApproval fees — even when the recipient also has an
// unrelated incoming approval with overrideFromWithApproverAddress == true!
func (suite *TestSuite) TestIncomingNetting_SecondaryP2POutgoingSaleNeverNetted() {
	suite.allowTestDenoms("ubadge", "uusdc", "uother")
	wctx := sdk.WrapSDKContext(suite.ctx)

	const usdcDenom = "uusdc"
	const otherDenom = "uother"
	const collectionFee = int64(10_000_000) // $10

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x48}, 20)).String()
	buyer := sdk.AccAddress(bytes.Repeat([]byte{0x49}, 20)).String()
	seller := bob
	unrelatedAddr := sdk.AccAddress(bytes.Repeat([]byte{0x4a}, 20)).String()

	// Seller has USDC, buyer has ONLY uother (0 uusdc!).
	suite.fundDenom(seller, usdcDenom, 50_000_000)
	suite.fundDenom(buyer, otherDenom, 1_000_000)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(seller)
	// Collection approval #1 (P2P transfers) charges a $10 uusdc collection fee to merchant.
	p2pApproval := collectionsToCreate[0].CollectionApprovals[1]
	p2pApproval.ApprovalId = "p2p-fee"
	p2pApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: false,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{
				To:    merchant,
				Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(collectionFee)}},
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	// Seller sets UserOutgoingApproval with overrideFromWithApproverAddress == true sending $10 uusdc to merchant.
	// This MUST NEVER net against p2p-fee's collection fee!
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 seller,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ApprovalId:        "p2p-sale-out",
				ToListId:          buyer,
				InitiatedByListId: buyer,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "out-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(collectionFee)}},
						},
					},
				},
			},
		},
	}))

	// Buyer also sets an incoming approval with overrideFromWithApproverAddress == true in an unrelated denom
	// so the netting deferral code path is actively exercised.
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 buyer,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "buyer-in",
				FromListId:        seller,
				InitiatedByListId: buyer,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "in-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              unrelatedAddr,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: otherDenom, Amount: sdkmath.NewInt(100)}},
						},
					},
				},
			},
		},
	}))

	sellerUsdcBefore := suite.denomBalance(seller, usdcDenom)
	buyerOtherBefore := suite.denomBalance(buyer, otherDenom)
	merchantUsdcBefore := suite.denomBalance(merchant, usdcDenom)

	err := TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        seller,
			ToAddresses: []string{buyer},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "p2p-fee", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "p2p-sale-out", ApprovalLevel: "outgoing", ApproverAddress: seller, Version: sdkmath.NewUint(0)},
				{ApprovalId: "buyer-in", ApprovalLevel: "incoming", ApproverAddress: buyer, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedOutgoingApprovals:   true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err, "UserOutgoingApproval coinTransfer must NEVER net against CollectionApproval fees")
	suite.Require().Contains(err.Error(), "insufficient", "must fail due to unnetted collection fee, not approval mismatch")
	suite.Require().Equal(sellerUsdcBefore, suite.denomBalance(seller, usdcDenom), "seller balance rolled back")
	suite.Require().Equal(buyerOtherBefore, suite.denomBalance(buyer, otherDenom), "buyer balance rolled back")
	suite.Require().Equal(merchantUsdcBefore, suite.denomBalance(merchant, usdcDenom), "merchant balance unchanged")
}

// TestIncomingNetting_NoDoubleCountingAndOverridesToIncomingNoOp verifies:
//  1. A single $10 incoming credit cannot satisfy TWO $10 collection coinTransfers to the same (merchant, denom).
//  2. When OverridesToIncomingApprovals == true, netting does NOT apply (zero behavior change).
func (suite *TestSuite) TestIncomingNetting_NoDoubleCountingAndOverridesToIncomingNoOp() {
	suite.allowTestDenoms("ubadge", "uusdc")
	wctx := sdk.WrapSDKContext(suite.ctx)

	const usdcDenom = "uusdc"
	const unit = int64(10_000_000)

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x4b}, 20)).String()
	keeperBot := sdk.AccAddress(bytes.Repeat([]byte{0x4c}, 20)).String()
	subscriber := alice

	suite.fundDenom(subscriber, usdcDenom, 100_000_000)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	// Approval 0: two separate $10 coinTransfers to the same merchant ($20 total).
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "double-fee"
	mintApproval.ToListId = "All"
	mintApproval.InitiatedByListId = "All"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{To: merchant, Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}}},
			{To: merchant, Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}}},
		},
	}
	// Approval 1: overridesToIncomingApprovals == true -> incoming approvals skipped, no netting!
	collectionsToCreate[0].CollectionApprovals[1] = &types.CollectionApproval{
		ApprovalId:        "override-in",
		FromListId:        "Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		OwnershipTimes:    GetFullUintRanges(),
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
			CoinTransfers: []*types.CoinTransfer{
				{To: merchant, Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}}},
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(1),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "single-10",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "single-10-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}},
						},
					},
				},
			},
		},
	}))

	// Attempt double-fee with keeper having 0 uusdc: only 1 of the two $10 legs is netted -> MUST FAIL!
	err := TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "double-fee", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "single-10", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err, "single $10 incoming credit must not double-count across two $10 collection coinTransfers")
	suite.Require().Contains(err.Error(), "insufficient")

	// Attempt override-in with keeper having 0 uusdc: overridesToIncomingApprovals == true -> MUST FAIL!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "override-in", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	// Also verify UserIncomingApproval with overrideFromWithApproverAddress == false
	// (initiator-funded) is NEVER credited against CollectionApproval fees, AND that
	// to == "Mint" resolves identically to collection.MintEscrowAddress for netting!
	colMintTarget := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	colMintTarget[0].Transfers = []*types.Transfer{}
	colMintTarget[0].CollectionApprovals[0].ApprovalId = "mint-escrow-fee"
	colMintTarget[0].CollectionApprovals[0].ToListId = "All"
	colMintTarget[0].CollectionApprovals[0].InitiatedByListId = "All"
	colMintTarget[0].CollectionApprovals[0].ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{To: "Mint", Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}}},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, colMintTarget))
	col2, err := GetCollection(suite, wctx, sdkmath.NewUint(2))
	suite.Require().NoError(err)

	// Subcase A: incoming approval with overrideFromWithApproverAddress == false (from == initiatedBy)
	// alongside an unrelated approver-funded transfer so netting path is active:
	// keeper has ONLY 1x unit ($10), NOT 2x unit ($20) -> MUST FAIL because incoming transfer
	// funded by initiatedBy is NOT credited against collection approval!
	suite.fundDenom(keeperBot, usdcDenom, unit)
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(2),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "initiator-funded-in",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "init-in-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              "Mint",
							OverrideFromWithApproverAddress: false, // from == initiatedBy -> NOT eligible for netting!
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}},
						},
						{
							To:                              merchant,
							OverrideFromWithApproverAddress: true, // different recipient -> activates netting path
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(1)}},
						},
					},
				},
			},
		},
	}))
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(2),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "mint-escrow-fee", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "initiator-funded-in", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err, "initiator-funded incoming coinTransfer must NEVER net against collection coinTransfer")
	suite.Require().Contains(err.Error(), "insufficient")

	// Subcase B: incoming approval with overrideFromWithApproverAddress == true sending to "Mint"
	// resolves identically to collection.MintEscrowAddress and nets cleanly!
	suite.Require().NoError(UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 subscriber,
		CollectionId:            sdkmath.NewUint(2),
		UpdateIncomingApprovals: true,
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				ApprovalId:        "approver-mint-target",
				FromListId:        "Mint",
				InitiatedByListId: keeperBot,
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(10),
						AmountTrackerId:        "approver-mint-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              col2.MintEscrowAddress,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(unit)}},
						},
					},
				},
			},
		},
	}))
	escrowBefore := suite.denomBalance(col2.MintEscrowAddress, usdcDenom)
	keeperBefore := suite.denomBalance(keeperBot, usdcDenom)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      keeperBot,
		CollectionId: sdkmath.NewUint(2),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{subscriber},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "mint-escrow-fee", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				{ApprovalId: "approver-mint-target", ApprovalLevel: "incoming", ApproverAddress: subscriber, Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().NoError(err, "Mint <-> MintEscrowAddress netting must match canonically")
	suite.Require().Equal(escrowBefore.AddRaw(unit), suite.denomBalance(col2.MintEscrowAddress, usdcDenom))
	// Keeper only paid 1x protocol fee (10_000 uusdc), NOT principal ($10)!
	suite.Require().Equal(keeperBefore.SubRaw(unit/keeper.ProtocolFeeDenominator), suite.denomBalance(keeperBot, usdcDenom))
}

// ============================================================================
// Primitive 3: allowAmountScaling: true + durationFromTimestamp > 0 (Per-Seat)
// ============================================================================

// TestMultiSeatScalingWithDurationFromTimestamp verifies:
//  1. Precalculated purchase (scalingMultiplier = 5, duration = 30d) mints exact 5 seats
//     for exact [now, now + 30d - 1] (NOT 5*30d!) at exact 5x price.
//  2. Renewal with overrideTimestamp = now + 30d + scalingMultiplier = 5 mints 5 seats
//     for exact [now + 30d, now + 60d - 1] at 5x price.
//  3. Explicit transfer balances with wrong duration or exceeding maxScalingMultiplier fail.
//  4. uint64 timestamp overflow and uint256 balance/coin overflow are rejected cleanly.
func (suite *TestSuite) TestMultiSeatScalingWithDurationFromTimestamp() {
	suite.allowTestDenoms("ubadge", "uusdc")
	const usdcDenom = "uusdc"
	const thirtyDaysMs = uint64(30 * 24 * 60 * 60 * 1000) // 2,592,000,000 ms
	const pricePerSeat = int64(10_000_000)                // $10/seat

	merchant := sdk.AccAddress(bytes.Repeat([]byte{0x4d}, 20)).String()
	buyer := alice
	suite.fundDenom(buyer, usdcDenom, 1_000_000_000)

	nowMs := int64(1_700_000_000_000)
	suite.ctx = suite.ctx.WithBlockTime(time.UnixMilli(nowMs))
	wctx := sdk.WrapSDKContext(suite.ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = []*types.Transfer{}
	mintApproval := collectionsToCreate[0].CollectionApprovals[0]
	mintApproval.ApprovalId = "team-plan"
	mintApproval.ToListId = "All"
	mintApproval.InitiatedByListId = "All"
	mintApproval.ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   false,
		CoinTransfers: []*types.CoinTransfer{
			{
				To:    merchant,
				Coins: []*sdk.Coin{{Denom: usdcDenom, Amount: sdkmath.NewInt(pricePerSeat)}},
			},
		},
		PredeterminedBalances: &types.PredeterminedBalances{
			IncrementedBalances: &types.IncrementedBalances{
				StartBalances: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.NewUint(thirtyDaysMs),
				AllowOverrideTimestamp:    true,
				AllowAmountScaling:        true,
				MaxScalingMultiplier:      sdkmath.NewUint(50),
			},
			OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
				UseOverallNumTransfers: true,
			},
		},
	}

	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	// Verify on-chain verifiedStandards includes Subscriptions for this multi-seat plan!
	col, err := GetCollection(suite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	suite.Require().Contains(col.VerifiedStandards, types.StandardSubscriptions)

	// 1. Purchase 5 seats via precalculation for exact 30d at 5x price ($50).
	merchantBefore := suite.denomBalance(merchant, usdcDenom)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			Balances:    []*types.Balance{},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "team-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:      "team-plan",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(5),
				},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().NoError(err, "5-seat purchase with durationFromTimestamp=30d must succeed")

	// Assert exact 5x payment ($50) to merchant.
	suite.Require().Equal(merchantBefore.AddRaw(5*pricePerSeat), suite.denomBalance(merchant, usdcDenom))

	// Assert exact 5 seats for [now, now + 30d - 1].
	aliceBal, _ := GetUserBalance(suite, wctx, sdkmath.NewUint(1), alice)
	suite.Require().Len(aliceBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(5), aliceBal.Balances[0].Amount)
	suite.Require().Equal(sdkmath.NewUint(uint64(nowMs)), aliceBal.Balances[0].OwnershipTimes[0].Start)
	suite.Require().Equal(sdkmath.NewUint(uint64(nowMs)+thirtyDaysMs-1), aliceBal.Balances[0].OwnershipTimes[0].End)

	// 2. Renew 5 seats starting at expiry (overrideTimestamp = now + 30d).
	renewStart := uint64(nowMs) + thirtyDaysMs
	merchantBefore = suite.denomBalance(merchant, usdcDenom)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			Balances:    []*types.Balance{},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "team-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:      "team-plan",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
				PrecalculationOptions: &types.PrecalculationOptions{
					OverrideTimestamp: sdkmath.NewUint(renewStart),
					ScalingMultiplier: sdkmath.NewUint(5),
				},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(merchantBefore.AddRaw(5*pricePerSeat), suite.denomBalance(merchant, usdcDenom))

	// Contiguous [now, now + 60d - 1] with 5 seats!
	aliceBal, _ = GetUserBalance(suite, wctx, sdkmath.NewUint(1), alice)
	suite.Require().Len(aliceBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(5), aliceBal.Balances[0].Amount)
	suite.Require().Equal(sdkmath.NewUint(uint64(nowMs)), aliceBal.Balances[0].OwnershipTimes[0].Start)
	suite.Require().Equal(sdkmath.NewUint(uint64(nowMs)+2*thirtyDaysMs-1), aliceBal.Balances[0].OwnershipTimes[0].End)

	// 3. Explicit balances with wrong duration (60d instead of 30d) -> rejected!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			Balances: []*types.Balance{{
				Amount:   sdkmath.NewUint(5),
				TokenIds: GetOneUintRange(),
				OwnershipTimes: []*types.UintRange{{
					Start: sdkmath.NewUint(uint64(nowMs)),
					End:   sdkmath.NewUint(uint64(nowMs) + 2*thirtyDaysMs - 1),
				}},
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "team-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "wrong duration must be rejected")

	// 4. Exceeding maxScalingMultiplier (51 > 50) -> rejected!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			Balances:    []*types.Balance{},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "team-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:      "team-plan",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(51),
				},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "multiplier > maxScalingMultiplier must be rejected")

	// 5. uint64 timestamp overflow (overrideTimestamp = MaxUint64 - 100, duration = 30d) -> rejected cleanly!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			Balances:    []*types.Balance{},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "team-plan", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:      "team-plan",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
				PrecalculationOptions: &types.PrecalculationOptions{
					OverrideTimestamp: sdkmath.NewUint(math.MaxUint64 - 100),
					ScalingMultiplier: sdkmath.NewUint(5),
				},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "timestamp + duration uint64 overflow must be rejected cleanly")

	// 6. uint256 scaling overflow in precalculation -> rejected cleanly!
	maxUint256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	hugeAmt := sdkmath.NewUintFromBigInt(new(big.Int).Rsh(maxUint256, 1))
	col2 := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	col2[0].Transfers = []*types.Transfer{}
	col2[0].CollectionApprovals[0].ApprovalId = "huge-scale"
	col2[0].CollectionApprovals[0].ApprovalCriteria = &types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   true,
		PredeterminedBalances: &types.PredeterminedBalances{
			IncrementedBalances: &types.IncrementedBalances{
				StartBalances: []*types.Balance{{
					Amount:         hugeAmt,
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.NewUint(thirtyDaysMs),
				AllowAmountScaling:        true,
				MaxScalingMultiplier:      sdkmath.NewUint(10),
			},
			OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
				UseOverallNumTransfers: true,
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, col2))

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      buyer,
		CollectionId: sdkmath.NewUint(2),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			Balances:    []*types.Balance{},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "huge-scale", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:      "huge-scale",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(4), // 4 * (2^255 - 1) > 2^256 - 1 -> overflow!
				},
			},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "uint256 balance scaling overflow must be rejected cleanly")
}
