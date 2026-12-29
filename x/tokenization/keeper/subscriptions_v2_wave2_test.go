package keeper_test

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func subV2TransferWithPrecalc(
	suite *TestSuite,
	creator string,
	colId sdkmath.Uint,
	recipient string,
	approvalId string,
	onlyPrioritized bool,
	opts *types.PrecalculationOptions,
) error {
	return TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      creator,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{recipient},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    approvalId,
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: onlyPrioritized,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:            approvalId,
				ApprovalLevel:         "collection",
				Version:               sdkmath.ZeroUint(),
				PrecalculationOptions: opts,
			},
		}},
	})
}

// TestSubV2_15_ExactBoundaryTimestampsAndClockSkew verifies every exact millisecond boundary
// of CoinPullAllowance pre-expiry charge windows, post-expiry grace windows, zero-grace mode,
// and validUntilMs expiration.
func (suite *TestSuite) TestSubV2_15_ExactBoundaryTimestampsAndClockSkew() {
	suite.SetupTest()
	merchant := bob
	affiliate := charlie
	subscriber := alice
	keeperAddr := charlie

	t0 := uint64(1_760_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	colId := buildSubV2Collection(suite, merchant, affiliate, false, true)
	subV2FundDenom(suite, subscriber, subV2Denom, 500_000)

	period1Start := t0 + subV2PeriodMs
	preWindowStart := period1Start - subV2ChargeWin
	graceEnd := period1Start + subV2GraceWin

	// Grant allowance for Period 0 starting at period1Start with validUntilMs = graceEnd
	_, err := suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-boundary-1",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_010), // exact 10_000 + 10 (0.1% protocol fee)
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(period1Start),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.NewUint(graceEnd),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// 1. Exact boundary preWindowStart - 1ms -> MUST reject (ErrOutsideChargePeriod)
	setBlockTimeMs(suite, int64(preWindowStart-1))
	_, err = suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-boundary-1",
	})
	suite.Require().ErrorIs(err, types.ErrOutsideChargePeriod)

	// 2. Exact boundary validUntilMs + 1ms -> MUST reject (ErrPullAllowanceExpired)
	setBlockTimeMs(suite, int64(graceEnd+1))
	_, err = suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-boundary-1",
	})
	suite.Require().ErrorIs(err, types.ErrPullAllowanceExpired)

	// 3. Exact boundary preWindowStart -> MUST succeed with zero-gap mint [period1Start, period1Start + L - 1]
	setBlockTimeMs(suite, int64(preWindowStart))
	resp, err := suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-boundary-1",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, resp.Outcome)
	suite.Require().Equal(sdkmath.NewUint(period1Start), resp.MintedOwnershipTime.Start)
	suite.Require().Equal(sdkmath.NewUint(period1Start+subV2PeriodMs-1), resp.MintedOwnershipTime.End)

	// 4. Zero-grace allowance tested at exact periodStart (succeeds without re-anchor) vs periodStart + 1ms (rejected)
	sub2 := sdk.AccAddress([]byte("subv2-zero-grace-usr")).String()
	subV2FundDenom(suite, sub2, subV2Denom, 500_000)
	_, err = suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           sub2,
		AllowanceId:          "pull-zero-grace",
		Beneficiary:          sub2,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_010),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(period1Start),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.ZeroUint(),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// period1Start + 1ms with graceWindowAfterMs == 0 MUST reject!
	setBlockTimeMs(suite, int64(period1Start+1))
	_, err = suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   sub2,
		CollectionId: colId,
		AllowanceId:  "pull-zero-grace",
	})
	suite.Require().ErrorIs(err, types.ErrOutsideChargePeriod)

	// Exact period1Start with graceWindowAfterMs == 0 MUST succeed seamlessly (zero re-anchor)!
	setBlockTimeMs(suite, int64(period1Start))
	resp2, err := suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   sub2,
		CollectionId: colId,
		AllowanceId:  "pull-zero-grace",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, resp2.Outcome)
	suite.Require().Equal(sdkmath.NewUint(period1Start), resp2.MintedOwnershipTime.Start)
	suite.Require().Equal(sdkmath.NewUint(period1Start+subV2PeriodMs-1), resp2.MintedOwnershipTime.End)
}

// TestSubV2_16_MultiHopUpgradeConservationAndZeroValueCreation builds a 3-tier collection
// (Starter $10 -> Pro $20 -> Enterprise $60) and proves:
// 1. Exact bank coin conservation across all accounts + community pool on multi-hop upgrades.
// 2. Exact Day-20 (10d/30d remaining) proration math: Pro $20 -> Enterprise $60 charges exact 13_333_334 base units ($13.333334).
// 3. Multi-hop upgrade cost >= direct upgrade cost with rounding dust strictly <= 1 base unit.
// 4. Zero leftover lower-tier ownership after every hop.
func (suite *TestSuite) TestSubV2_16_MultiHopUpgradeConservationAndZeroValueCreation() {
	suite.SetupTest()
	merchant := bob
	subMulti := alice
	subDirect := charlie
	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()

	t0 := uint64(1_760_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	p1 := sdk.NewInt64Coin(subV2Denom, 10_000_000)  // $10.00
	p2 := sdk.NewInt64Coin(subV2Denom, 20_000_000)  // $20.00
	p3 := sdk.NewInt64Coin(subV2Denom, 60_000_000)  // $60.00
	d12 := sdk.NewInt64Coin(subV2Denom, 10_000_000) // $10 delta
	d23 := sdk.NewInt64Coin(subV2Denom, 40_000_000) // $40 delta
	d13 := sdk.NewInt64Coin(subV2Denom, 50_000_000) // $50 delta

	makeTierFaucet := func(id uint64, price *sdk.Coin) *types.CollectionApproval {
		return &types.CollectionApproval{
			ApprovalId:        "tier-" + sdkmath.NewUint(id).String(),
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(id), End: sdkmath.NewUint(id)}},
			OwnershipTimes:    full,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				CoinTransfers:                  []*types.CoinTransfer{{To: merchant, Coins: []*sdk.Coin{price}, MinCoinAmount: sdkmath.ZeroUint()}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(id), End: sdkmath.NewUint(id)}}, OwnershipTimes: full}},
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
						DurationFromTimestamp:     sdkmath.NewUint(subV2PeriodMs),
						AllowOverrideTimestamp:    true,
						MaxScalingMultiplier:      sdkmath.ZeroUint(),
					},
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
				},
			},
		}
	}

	makeLinearUpgrade := func(id string, fromId, toId uint64, delta *sdk.Coin) *types.CollectionApproval {
		return &types.CollectionApproval{
			ApprovalId:        id,
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(toId), End: sdkmath.NewUint(toId)}},
			OwnershipTimes:    full,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				MustPrioritize:                 true,
				RequireToEqualsInitiatedBy:     true,
				RequiredTokenSurrenders: []*types.RequiredTokenSurrender{{
					CollectionId:                sdkmath.ZeroUint(),
					TokenIds:                    []*types.UintRange{{Start: sdkmath.NewUint(fromId), End: sdkmath.NewUint(fromId)}},
					Amount:                      sdkmath.OneUint(),
					FromParty:                   "initiator",
					ToAddress:                   burnAddr,
					MatchTransferOwnershipTimes: true,
					MustExhaustFutureOwnership:  true,
				}},
				CoinTransfers: []*types.CoinTransfer{{
					To:            merchant,
					Coins:         []*sdk.Coin{delta},
					ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL,
					MinCoinAmount: sdkmath.ZeroUint(),
				}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(toId), End: sdkmath.NewUint(toId)}}, OwnershipTimes: full}},
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
						DurationFromTimestamp:     sdkmath.ZeroUint(),
						MaxScalingMultiplier:      sdkmath.ZeroUint(),
						TimeWindowBounds: &types.TimeWindowBounds{
							MinDurationMs:             sdkmath.OneUint(),
							MaxDurationMs:             sdkmath.ZeroUint(),
							ReferenceDurationMs:       sdkmath.NewUint(subV2PeriodMs),
							RequireStartAtOrAfterNow:  true,
							MaxStartDriftMs:           sdkmath.ZeroUint(),
							AllowPrecalcFromSurrender: true,
						},
					},
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
				},
			},
		}
	}

	colMsg := &types.MsgUniversalUpdateCollection{
		Creator:                     merchant,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &types.CollectionPermissions{},
		UpdateManager:               true,
		Manager:                     merchant,
		UpdateCollectionApprovals:   true,
		CollectionApprovals: []*types.CollectionApproval{
			makeTierFaucet(1, &p1),
			makeTierFaucet(2, &p2),
			makeTierFaucet(3, &p3),
			makeLinearUpgrade("up-1-to-2", 1, 2, &d12),
			makeLinearUpgrade("up-2-to-3", 2, 3, &d23),
			makeLinearUpgrade("up-1-to-3", 1, 3, &d13),
		},
		UpdateStandards: true,
		Standards:       []string{types.StandardSubscriptions},
		Invariants: &types.InvariantsAddObject{
			MaxSupplyPerId:              sdkmath.ZeroUint(),
			NoForcefulPostMintTransfers: true,
		},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		},
	}
	res, err := UpdateCollectionWithRes(suite, sdk.WrapSDKContext(suite.ctx), colMsg)
	suite.Require().NoError(err)
	colId := res.CollectionId

	subV2FundDenom(suite, subMulti, subV2Denom, 200_000_000)
	subV2FundDenom(suite, subDirect, subV2Denom, 200_000_000)

	// Both subscribe to Tier 1 ($10) at t0 -> period [t0, t0 + 30d - 1]
	for _, sub := range []string{subMulti, subDirect} {
		suite.Require().NoError(subV2TransferWithPrecalc(suite, sub, colId, sub, "tier-1", false, nil))
	}

	// Jump to Day 20 (exact 10 days remaining = 1/3 of 30d cycle)
	tDay20 := t0 + 20*subV2DayMs
	setBlockTimeMs(suite, int64(tDay20))

	supplyBefore := suite.app.BankKeeper.GetSupply(suite.ctx, subV2Denom).Amount
	merchBefore := subV2BankBal(suite, merchant, subV2Denom)
	multiBefore := subV2BankBal(suite, subMulti, subV2Denom)
	directBefore := subV2BankBal(suite, subDirect, subV2Denom)

	// subMulti performs 2-hop upgrade: Tier 1 ($10) -> Tier 2 ($20) -> Tier 3 ($60)
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subMulti, colId, subMulti, "up-1-to-2", true, nil))
	merchAfterHop1 := subV2BankBal(suite, merchant, subV2Denom)
	suite.Require().Equal(sdkmath.NewInt(3_333_334), merchAfterHop1.Sub(merchBefore)) // ceil($10 / 3)

	suite.Require().NoError(subV2TransferWithPrecalc(suite, subMulti, colId, subMulti, "up-2-to-3", true, nil))
	merchAfterMulti := subV2BankBal(suite, merchant, subV2Denom)
	// Exact Pro ($20) -> Enterprise ($60) at 10d/30d remaining:
	// Unused Pro credit = -$6.666667, Enterprise remainder = +$20.000000, Net due = $13.333334 (ceil(40_000_000 / 3))
	suite.Require().Equal(sdkmath.NewInt(13_333_334), merchAfterMulti.Sub(merchAfterHop1))
	multiPaidToMerchant := merchAfterMulti.Sub(merchBefore)
	suite.Require().Equal(sdkmath.NewInt(16_666_668), multiPaidToMerchant)

	// subDirect performs 1-hop upgrade: Tier 1 ($10) -> Tier 3 ($60)
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subDirect, colId, subDirect, "up-1-to-3", true, nil))
	merchAfterDirect := subV2BankBal(suite, merchant, subV2Denom)
	directPaidToMerchant := merchAfterDirect.Sub(merchAfterMulti)
	// Expected: ceil(50_000_000 / 3) = 16_666_667
	suite.Require().Equal(sdkmath.NewInt(16_666_667), directPaidToMerchant)

	// Conservation & super-additivity proofs:
	// 1. Multi-hop paid >= direct paid, with rounding dust == 1 base unit ($0.000001)
	dust := multiPaidToMerchant.Sub(directPaidToMerchant)
	suite.Require().Equal(sdkmath.NewInt(1), dust)
	// 2. Total denom supply is strictly conserved (zero coins created or destroyed)
	supplyAfter := suite.app.BankKeeper.GetSupply(suite.ctx, subV2Denom).Amount
	suite.Require().Equal(supplyBefore, supplyAfter)
	// 3. Both subscribers debited >= merchant receipts (difference = exact 0.1% protocol fee to community pool)
	multiSpent := multiBefore.Sub(subV2BankBal(suite, subMulti, subV2Denom))
	directSpent := directBefore.Sub(subV2BankBal(suite, subDirect, subV2Denom))
	suite.Require().True(multiSpent.GTE(multiPaidToMerchant))
	suite.Require().True(directSpent.GTE(directPaidToMerchant))
	// 4. Zero leftover Tier 1 or Tier 2 balance for subMulti; exact Tier 3 ownership on [tDay20, t0+30d-1]
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subMulti, 1, tDay20))
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subMulti, 2, tDay20))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subMulti, 3, tDay20))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subMulti, 3, t0+subV2PeriodMs-1))
}

// TestSubV2_17_RapidUpgradeDowngradePauseResumeCycle verifies an end-to-end subscriber lifecycle:
// Subscribe Tier 1 -> Upgrade Tier 2 -> Pause (Revoke) -> Resume (New Allowance) -> Schedule Downgrade Tier 1 -> Execute Downgrade -> Re-Upgrade Tier 2.
func (suite *TestSuite) TestSubV2_17_RapidUpgradeDowngradePauseResumeCycle() {
	suite.SetupTest()
	merchant := bob
	affiliate := charlie
	subscriber := alice
	keeperAddr := charlie

	t0 := uint64(1_760_000_000_000)
	t1End := t0 + subV2PeriodMs - 1
	setBlockTimeMs(suite, int64(t0))

	colId := buildSubV2Collection(suite, merchant, affiliate, false, true)
	subV2FundDenom(suite, subscriber, subV2Denom, 500_000)

	// 1. Subscribe Tier 1 + grant Pull Allowance A1
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "subscription-tier-1", false, nil))
	_, err := suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-a1",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_010),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(t1End + 1),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
	})
	suite.Require().NoError(err)

	// 2. Day 5: Atomic Upgrade Tier 1 -> Tier 2 (revokes A1, grants A2 for Tier 2)
	tDay5 := t0 + 5*subV2DayMs
	setBlockTimeMs(suite, int64(tDay5))
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "subscription-upgrade-1-to-2-ceil", true, &types.PrecalculationOptions{
		ExpectedMaxEndTime: sdkmath.NewUint(t1End),
	}))
	_, err = suite.msgServer.RevokeCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgRevokeCoinPullAllowance{
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-a1",
	})
	suite.Require().NoError(err)
	_, err = suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-a2",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-2",
		MaxAmountPerPeriod:   sdkmath.NewUint(25_025),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(t1End + 1),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
	})
	suite.Require().NoError(err)

	// 3. Day 10: Billing Pause (revoke A2) — paid Tier 2 access remains untouched!
	tDay10 := t0 + 10*subV2DayMs
	setBlockTimeMs(suite, int64(tDay10))
	_, err = suite.msgServer.RevokeCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgRevokeCoinPullAllowance{
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-a2",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 2, tDay10))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 2, t1End))

	// 4. Day 12: Resume with scheduled end-of-period downgrade to Tier 1 at t1End + 1 (A3)
	tDay12 := t0 + 12*subV2DayMs
	setBlockTimeMs(suite, int64(tDay12))
	_, err = suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-a3-downgrade",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_010),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(t1End + 1),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
	})
	suite.Require().NoError(err)

	// 5. Day 28 (inside 7d pre-expiry window): Keeper executes scheduled downgrade for Cycle 2!
	tDay28 := t0 + 28*subV2DayMs
	setBlockTimeMs(suite, int64(tDay28))
	resp, err := suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-a3-downgrade",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, resp.Outcome)
	// Verify zero overlap: Tier 2 still active on t1End; Tier 1 begins at exact t1End + 1
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 2, t1End))
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subscriber, 1, t1End))
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subscriber, 2, t1End+1))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 1, t1End+1))

	// 6. Cycle 2 Day 1: Subscriber re-upgrades Tier 1 -> Tier 2 cleanly (zero stuck state)
	tCycle2Day1 := t1End + 1 + subV2DayMs
	setBlockTimeMs(suite, int64(tCycle2Day1))
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "subscription-upgrade-1-to-2-ceil", true, nil))
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subscriber, 1, tCycle2Day1))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 2, tCycle2Day1))
}

// TestSubV2_18_MultiDenomSlippageCapAndUnexpectedDenomRejection proves that maxCoinPayment
// rejects unexpected multi-denom charges and accepts exact multi-denom caps.
func (suite *TestSuite) TestSubV2_18_MultiDenomSlippageCapAndUnexpectedDenomRejection() {
	suite.SetupTest()
	merchant := bob
	subscriber := alice
	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()

	t0 := uint64(1_760_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	basicPrice := sdk.NewInt64Coin(subV2Denom, 10_000)
	upUsdc := sdk.NewInt64Coin(subV2Denom, 15_000)
	upBadge := sdk.NewInt64Coin("ubadge", 500)

	colMsg := &types.MsgUniversalUpdateCollection{
		Creator:                     merchant,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(5)}},
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &types.CollectionPermissions{},
		UpdateManager:               true,
		Manager:                     merchant,
		UpdateCollectionApprovals:   true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "tier-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: merchant, Coins: []*sdk.Coin{&basicPrice}, MinCoinAmount: sdkmath.ZeroUint()}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}, OwnershipTimes: full}},
							IncrementTokenIdsBy:       sdkmath.ZeroUint(),
							IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
							DurationFromTimestamp:     sdkmath.NewUint(subV2PeriodMs),
							AllowOverrideTimestamp:    true,
							MaxScalingMultiplier:      sdkmath.ZeroUint(),
						},
						OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
					},
				},
			},
			{
				ApprovalId:        "upgrade-multi-denom",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					RequireToEqualsInitiatedBy:     true,
					RequiredTokenSurrenders: []*types.RequiredTokenSurrender{{
						CollectionId:                sdkmath.ZeroUint(),
						TokenIds:                    []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
						Amount:                      sdkmath.OneUint(),
						FromParty:                   "initiator",
						ToAddress:                   burnAddr,
						MatchTransferOwnershipTimes: true,
						MustExhaustFutureOwnership:  true,
					}},
					CoinTransfers: []*types.CoinTransfer{{
						To:            merchant,
						Coins:         []*sdk.Coin{&upUsdc, &upBadge},
						ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS,
						MinCoinAmount: sdkmath.ZeroUint(),
					}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: full}},
							IncrementTokenIdsBy:       sdkmath.ZeroUint(),
							IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
							DurationFromTimestamp:     sdkmath.ZeroUint(),
							MaxScalingMultiplier:      sdkmath.ZeroUint(),
							TimeWindowBounds: &types.TimeWindowBounds{
								MinDurationMs:             sdkmath.OneUint(),
								MaxDurationMs:             sdkmath.ZeroUint(),
								ReferenceDurationMs:       sdkmath.NewUint(subV2PeriodMs),
								RequireStartAtOrAfterNow:  true,
								MaxStartDriftMs:           sdkmath.ZeroUint(),
								AllowPrecalcFromSurrender: true,
							},
						},
						OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
					},
				},
			},
		},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		},
	}
	res, err := UpdateCollectionWithRes(suite, sdk.WrapSDKContext(suite.ctx), colMsg)
	suite.Require().NoError(err)
	colId := res.CollectionId

	subV2FundDenom(suite, subscriber, subV2Denom, 100_000)
	subV2FundDenom(suite, subscriber, "ubadge", 100_000)

	// Subscribe Tier 1
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "tier-1", false, nil))

	// Upgrade with maxCoinPayment covering ONLY uusdc (omitting ubadge) -> MUST reject!
	err = subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "upgrade-multi-denom", true, &types.PrecalculationOptions{
		MaxCoinPayment: []*sdk.Coin{&upUsdc},
	})
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "not authorized in maxCoinPayment")

	// Upgrade with maxCoinPayment covering BOTH uusdc and ubadge -> MUST succeed!
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "upgrade-multi-denom", true, &types.PrecalculationOptions{
		MaxCoinPayment: []*sdk.Coin{&upUsdc, &upBadge},
	}))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subscriber, 2, t0))
}

// TestSubV2_19_PullAllowanceOverlapDoubleChargeAndFailFastGrant verifies:
// 1. GrantCoinPullAllowance fails fast if maxAmountPerPeriod forgets the 0.1% protocol fee.
// 2. ExecuteCoinPullAllowance rejects when beneficiary already owns a partial overlapping period
//    starting mid-window [mintStart + 5d, mintEnd] (not just mintStart alone).
func (suite *TestSuite) TestSubV2_19_PullAllowanceOverlapDoubleChargeAndFailFastGrant() {
	suite.SetupTest()
	merchant := bob
	affiliate := charlie
	subscriber := alice
	keeperAddr := charlie

	t0 := uint64(1_760_000_000_000)
	period1Start := t0 + subV2PeriodMs
	setBlockTimeMs(suite, int64(t0))

	colId := buildSubV2Collection(suite, merchant, affiliate, false, true)
	subV2FundDenom(suite, subscriber, subV2Denom, 200_000)

	// 1. Fail-fast grant check: 10_000 price needs 10_010 (price + 0.1% fee), so 10_000 MUST reject!
	_, err := suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-too-low-cap",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_000), // missing 10 uusdc protocol fee!
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(period1Start),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
	})
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "protocol fee")

	// Grant valid allowance with 10_010 cap
	_, err = suite.msgServer.GrantCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgGrantCoinPullAllowance{
		Subscriber:           subscriber,
		AllowanceId:          "pull-overlap-check",
		Beneficiary:          subscriber,
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_010),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(period1Start),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
	})
	suite.Require().NoError(err)

	// Beneficiary manually prepays starting 5 days AFTER period1Start (overlaps [period1Start, period1End]!)
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "subscription-tier-1", false, &types.PrecalculationOptions{
		OverrideTimestamp: sdkmath.NewUint(period1Start + 5*subV2DayMs),
	}))

	// Keeper attempts pull renewal inside pre-expiry window -> MUST reject because of overlap inside [mintStart, mintEnd]!
	setBlockTimeMs(suite, int64(period1Start-subV2DayMs))
	_, err = suite.msgServer.ExecuteCoinPullAllowance(sdk.WrapSDKContext(suite.ctx), &types.MsgExecuteCoinPullAllowance{
		Executor:     keeperAddr,
		Subscriber:   subscriber,
		CollectionId: colId,
		AllowanceId:  "pull-overlap-check",
	})
	suite.Require().Error(err)
	suite.Require().Contains(err.Error(), "overlapping period")
}

// TestSubV2_20_ConcurrentApprovalConsumptionAndSeatUpgrade proves that:
// 1. Multi-seat (3 seats) atomic upgrade scales both surrender amount and minted amount cleanly.
// 2. Concurrent / duplicate upgrade attempt in the exact same block fails cleanly (zero double-mint, zero double-debit).
func (suite *TestSuite) TestSubV2_20_ConcurrentApprovalConsumptionAndSeatUpgrade() {
	suite.SetupTest()
	merchant := bob
	subscriber := alice
	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()

	t0 := uint64(1_760_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	basicPrice := sdk.NewInt64Coin(subV2Denom, 10_000)
	deltaPrice := sdk.NewInt64Coin(subV2Denom, 15_000)

	colMsg := &types.MsgUniversalUpdateCollection{
		Creator:                     merchant,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(5)}},
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &types.CollectionPermissions{},
		UpdateManager:               true,
		Manager:                     merchant,
		UpdateCollectionApprovals:   true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "tier-1-seats",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: merchant, Coins: []*sdk.Coin{&basicPrice}, MinCoinAmount: sdkmath.ZeroUint()}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}, OwnershipTimes: full}},
							IncrementTokenIdsBy:       sdkmath.ZeroUint(),
							IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
							DurationFromTimestamp:     sdkmath.NewUint(subV2PeriodMs),
							AllowOverrideTimestamp:    true,
							AllowAmountScaling:        true,
							MaxScalingMultiplier:      sdkmath.NewUint(50),
						},
						OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
					},
				},
			},
			{
				ApprovalId:        "upgrade-1-to-2-seats",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					RequireToEqualsInitiatedBy:     true,
					RequiredTokenSurrenders: []*types.RequiredTokenSurrender{{
						CollectionId:                sdkmath.ZeroUint(),
						TokenIds:                    []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
						Amount:                      sdkmath.OneUint(),
						FromParty:                   "initiator",
						ToAddress:                   burnAddr,
						MatchTransferOwnershipTimes: true,
						MustExhaustFutureOwnership:  true,
					}},
					CoinTransfers: []*types.CoinTransfer{{
						To:            merchant,
						Coins:         []*sdk.Coin{&deltaPrice},
						ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS,
						MinCoinAmount: sdkmath.ZeroUint(),
					}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: full}},
							IncrementTokenIdsBy:       sdkmath.ZeroUint(),
							IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
							DurationFromTimestamp:     sdkmath.ZeroUint(),
							AllowAmountScaling:        true,
							MaxScalingMultiplier:      sdkmath.NewUint(50),
							TimeWindowBounds: &types.TimeWindowBounds{
								MinDurationMs:             sdkmath.OneUint(),
								MaxDurationMs:             sdkmath.ZeroUint(),
								ReferenceDurationMs:       sdkmath.NewUint(subV2PeriodMs),
								RequireStartAtOrAfterNow:  true,
								MaxStartDriftMs:           sdkmath.ZeroUint(),
								AllowPrecalcFromSurrender: true,
							},
						},
						OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
					},
				},
			},
		},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		},
	}
	res, err := UpdateCollectionWithRes(suite, sdk.WrapSDKContext(suite.ctx), colMsg)
	suite.Require().NoError(err)
	colId := res.CollectionId

	subV2FundDenom(suite, subscriber, subV2Denom, 500_000)

	// Buy 3 seats of Tier 1
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "tier-1-seats", false, &types.PrecalculationOptions{
		ScalingMultiplier: sdkmath.NewUint(3),
	}))
	suite.Require().Equal(sdkmath.NewUint(3), subV2TokenBalAt(suite, colId, subscriber, 1, t0))

	// Upgrade all 3 seats atomically at Day 10
	tDay10 := t0 + 10*subV2DayMs
	setBlockTimeMs(suite, int64(tDay10))
	suite.Require().NoError(subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "upgrade-1-to-2-seats", true, &types.PrecalculationOptions{
		ScalingMultiplier: sdkmath.NewUint(3),
	}))
	suite.Require().Equal(sdkmath.ZeroUint(), subV2TokenBalAt(suite, colId, subscriber, 1, tDay10))
	suite.Require().Equal(sdkmath.NewUint(3), subV2TokenBalAt(suite, colId, subscriber, 2, tDay10))

	// Duplicate/concurrent upgrade tx in the exact same block MUST fail with zero debit!
	balBeforeDup := subV2BankBal(suite, subscriber, subV2Denom)
	err = subV2TransferWithPrecalc(suite, subscriber, colId, subscriber, "upgrade-1-to-2-seats", true, &types.PrecalculationOptions{
		ScalingMultiplier: sdkmath.NewUint(3),
	})
	suite.Require().Error(err)
	suite.Require().Equal(balBeforeDup, subV2BankBal(suite, subscriber, subV2Denom))
	suite.Require().Equal(sdkmath.NewUint(3), subV2TokenBalAt(suite, colId, subscriber, 2, tDay10))
}
