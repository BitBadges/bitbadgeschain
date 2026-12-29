package keeper_test

import (
	"fmt"
	"math"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktestutil "github.com/cosmos/cosmos-sdk/x/bank/testutil"

	tokenizationmodule "github.com/bitbadges/bitbadgeschain/x/tokenization/module"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

const (
	subV2Denom     = types.USDCDenom
	subV2DayMs     = uint64(86_400_000)
	subV2PeriodMs  = uint64(30 * 86_400_000) // 30 days = 2,592,000,000 ms
	subV2ChargeWin = uint64(7 * 86_400_000)  // 7 days pre-expiry window
	subV2GraceWin  = uint64(3 * 86_400_000)  // 3 days post-expiry dunning grace window
)

func subV2BurnAddress() string {
	return sdk.AccAddress(make([]byte, 20)).String()
}

func subV2FundDenom(suite *TestSuite, addr string, denom string, amount int64) {
	coins := sdk.NewCoins(sdk.NewInt64Coin(denom, amount))
	suite.Require().NoError(banktestutil.FundAccount(suite.ctx, suite.app.BankKeeper, sdk.MustAccAddressFromBech32(addr), coins))
}

func subV2BankBal(suite *TestSuite, addr string, denom string) sdkmath.Int {
	return suite.app.BankKeeper.GetBalance(suite.ctx, sdk.MustAccAddressFromBech32(addr), denom).Amount
}

func subV2TokenBalAt(suite *TestSuite, collectionId sdkmath.Uint, addr string, tokenId uint64, atMs uint64) sdkmath.Uint {
	store, err := GetUserBalance(suite, sdk.WrapSDKContext(suite.ctx), collectionId, addr)
	if err != nil {
		return sdkmath.ZeroUint()
	}
	bals, err := types.GetBalancesForIds(
		suite.ctx,
		[]*types.UintRange{{Start: sdkmath.NewUint(tokenId), End: sdkmath.NewUint(tokenId)}},
		[]*types.UintRange{{Start: sdkmath.NewUint(atMs), End: sdkmath.NewUint(atMs)}},
		store.Balances,
	)
	suite.Require().NoError(err)
	bals = types.FilterZeroBalances(bals)
	if len(bals) == 0 {
		return sdkmath.ZeroUint()
	}
	return bals[0].Amount
}

// buildSubV2Collection creates a canonical Subscriptions v2 collection with:
//   - Tier 1 (Basic): 10_000 uusdc / 30d
//   - Tier 2 (Pro):   25_000 uusdc / 30d
//   - Upgrade 1->2 (CEIL_PERIODS):  delta 15_000 uusdc
//   - Upgrade 1->2 (LINEAR_CEIL):   delta 15_000 uusdc (split 90% merchant / 10% affiliate, floor 100 uusdc)
//   - Optional bounded seat scaling on Tier 1 + mid-cycle seat top-up approval
func buildSubV2Collection(
	suite *TestSuite,
	merchant string,
	affiliate string,
	enableSeats bool,
	freezeMint bool,
) sdkmath.Uint {
	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()

	tier1Inc := &types.IncrementedBalances{
		StartBalances: []*types.Balance{{
			Amount:         sdkmath.OneUint(),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes: full,
		}},
		IncrementTokenIdsBy:       sdkmath.ZeroUint(),
		IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
		DurationFromTimestamp:     sdkmath.NewUint(subV2PeriodMs),
		AllowOverrideTimestamp:    true,
		MaxScalingMultiplier:      sdkmath.ZeroUint(),
	}
	if enableSeats {
		tier1Inc.AllowAmountScaling = true
		tier1Inc.MaxScalingMultiplier = sdkmath.NewUint(100)
	}

	basicPrice := sdk.NewInt64Coin(subV2Denom, 10_000)
	proPrice := sdk.NewInt64Coin(subV2Denom, 25_000)
	deltaFull := sdk.NewInt64Coin(subV2Denom, 15_000)
	deltaMain := sdk.NewInt64Coin(subV2Denom, 13_500) // 90%
	deltaAff := sdk.NewInt64Coin(subV2Denom, 1_500)   // 10%

	approvals := []*types.CollectionApproval{
		{
			ApprovalId:        "subscription-tier-1",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes:    full,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				CoinTransfers: []*types.CoinTransfer{{
					To:            merchant,
					Coins:         []*sdk.Coin{&basicPrice},
					MinCoinAmount: sdkmath.ZeroUint(),
				}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: tier1Inc,
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
			},
		},
		{
			ApprovalId:        "subscription-tier-2",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
			OwnershipTimes:    full,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				CoinTransfers: []*types.CoinTransfer{{
					To:            merchant,
					Coins:         []*sdk.Coin{&proPrice},
					MinCoinAmount: sdkmath.ZeroUint(),
				}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances: []*types.Balance{{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
							OwnershipTimes: full,
						}},
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
						DurationFromTimestamp:     sdkmath.NewUint(subV2PeriodMs),
						AllowOverrideTimestamp:    true,
						MaxScalingMultiplier:      sdkmath.ZeroUint(),
					},
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
			},
		},
		{
			ApprovalId:        "subscription-upgrade-1-to-2-ceil",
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
					TokenIds:                    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					Amount:                      sdkmath.OneUint(),
					FromParty:                   "initiator",
					ToAddress:                   burnAddr,
					MatchTransferOwnershipTimes: true,
					MustExhaustFutureOwnership:  true,
				}},
				CoinTransfers: []*types.CoinTransfer{{
					To:            merchant,
					Coins:         []*sdk.Coin{&deltaFull},
					ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS,
					MinCoinAmount: sdkmath.ZeroUint(),
				}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances: []*types.Balance{{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
							OwnershipTimes: full,
						}},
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
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
			},
		},
		{
			ApprovalId:        "subscription-upgrade-1-to-2-linear",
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
					TokenIds:                    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					Amount:                      sdkmath.OneUint(),
					FromParty:                   "initiator",
					ToAddress:                   burnAddr,
					MatchTransferOwnershipTimes: true,
					MustExhaustFutureOwnership:  true,
				}},
				CoinTransfers: []*types.CoinTransfer{
					{
						To:            merchant,
						Coins:         []*sdk.Coin{&deltaMain},
						ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL,
						MinCoinAmount: sdkmath.NewUint(900), // 90% of 1000 min floor
					},
					{
						To:            affiliate,
						Coins:         []*sdk.Coin{&deltaAff},
						ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL,
						MinCoinAmount: sdkmath.NewUint(100), // 10% of 1000 min floor
					},
				},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances: []*types.Balance{{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
							OwnershipTimes: full,
						}},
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
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
			},
		},
	}

	if enableSeats {
		approvals = append(approvals, &types.CollectionApproval{
			ApprovalId:        "subscription-seats-topup-1",
			FromListId:        "Mint",
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes:    full,
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				MustPrioritize:                 true,
				MustOwnTokens: []*types.MustOwnTokens{{
					CollectionId:            sdkmath.ZeroUint(),
					TokenIds:                []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					OwnershipTimes:          full,
					AmountRange:             &types.UintRange{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)},
					OverrideWithCurrentTime: true,
					OwnershipCheckParty:     "recipient",
				}},
				CoinTransfers: []*types.CoinTransfer{{
					To:            merchant,
					Coins:         []*sdk.Coin{&basicPrice},
					ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL,
					MinCoinAmount: sdkmath.ZeroUint(),
				}},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances: []*types.Balance{{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
							OwnershipTimes: full,
						}},
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
						DurationFromTimestamp:     sdkmath.ZeroUint(),
						AllowAmountScaling:        true,
						MaxScalingMultiplier:      sdkmath.NewUint(100),
						TimeWindowBounds: &types.TimeWindowBounds{
							MinDurationMs:            sdkmath.OneUint(),
							MaxDurationMs:            sdkmath.NewUint(subV2PeriodMs),
							ReferenceDurationMs:      sdkmath.NewUint(subV2PeriodMs),
							RequireStartAtOrAfterNow: true,
							MaxStartDriftMs:          sdkmath.ZeroUint(),
						},
					},
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
			},
		})
	}

	perms := &types.CollectionPermissions{}
	if freezeMint {
		perms.CanUpdateCollectionApprovals = []*types.CollectionApprovalPermission{{
			FromListId:                "Mint",
			ToListId:                  "All",
			InitiatedByListId:         "All",
			ApprovalId:                "All",
			TransferTimes:             full,
			TokenIds:                  full,
			OwnershipTimes:            full,
			PermanentlyForbiddenTimes: full,
		}}
	}

	msg := &types.MsgUniversalUpdateCollection{
		Creator:                     merchant,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
		UpdateManager:               true,
		Manager:                     merchant,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       perms,
		UpdateCollectionApprovals:   true,
		CollectionApprovals:         approvals,
		UpdateStandards:             true,
		Standards:                   []string{types.StandardSubscriptions},
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes:      false,
			MaxSupplyPerId:              sdkmath.ZeroUint(),
			NoForcefulPostMintTransfers: true,
		},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
		},
	}

	res, err := UpdateCollectionWithRes(suite, sdk.WrapSDKContext(suite.ctx), msg)
	suite.Require().NoError(err)
	return res.CollectionId
}

func setBlockTimeMs(suite *TestSuite, ms int64) {
	suite.ctx = suite.ctx.WithBlockTime(time.UnixMilli(ms).UTC())
}

// ---------------------------------------------------------------------------
// Case 1: CEIL_PERIODS upgrade at day 1, day 15, and 1ms before expiry (BB-146 anti-gaming)
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_01_CeilPeriodsUpgradeAtDay1Day15And1msBeforeExpiry() {
	offsets := []struct {
		name      string
		elapsedMs uint64
	}{
		{"day_1", subV2DayMs},
		{"day_15", 15 * subV2DayMs},
		{"1ms_before_expiry", subV2PeriodMs - 1},
	}

	for _, tc := range offsets {
		suite.Run(tc.name, func() {
			suite.SetupTest()
			t0 := uint64(1_700_000_000_000)
			setBlockTimeMs(suite, int64(t0))

			subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
			colId := buildSubV2Collection(suite, bob, charlie, false, true)

			// Subscribe to Tier 1 (Basic, 10_000 uusdc) at t0 -> owns [t0, t0 + 30d - 1]
			err := TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
				Creator:      alice,
				CollectionId: colId,
				Transfers: []*types.Transfer{{
					From:        "Mint",
					ToAddresses: []string{alice},
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
						ApprovalId:    "subscription-tier-1",
						ApprovalLevel: "collection",
						Version:       sdkmath.ZeroUint(),
					}},
					PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
						ApprovalId:    "subscription-tier-1",
						ApprovalLevel: "collection",
						Version:       sdkmath.ZeroUint(),
					},
				}},
			})
			suite.Require().NoError(err)

			periodEnd := t0 + subV2PeriodMs - 1
			upgradeAt := t0 + tc.elapsedMs
			setBlockTimeMs(suite, int64(upgradeAt))

			merchantBefore := subV2BankBal(suite, bob, subV2Denom)
			aliceBefore := subV2BankBal(suite, alice, subV2Denom)

			// Atomic 1-tx mid-period upgrade Tier 1 -> Tier 2 via allowPrecalcFromSurrender
			err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
				Creator:      alice,
				CollectionId: colId,
				Transfers: []*types.Transfer{{
					From:        "Mint",
					ToAddresses: []string{alice},
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
						ApprovalId:    "subscription-upgrade-1-to-2-ceil",
						ApprovalLevel: "collection",
						Version:       sdkmath.ZeroUint(),
					}},
					OnlyCheckPrioritizedCollectionApprovals: true,
					PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
						ApprovalId:    "subscription-upgrade-1-to-2-ceil",
						ApprovalLevel: "collection",
						Version:       sdkmath.ZeroUint(),
						PrecalculationOptions: &types.PrecalculationOptions{
							ExpectedMaxEndTime: sdkmath.NewUint(periodEnd),
						},
					},
				}},
			})
			suite.Require().NoError(err)

			// CEIL_PERIODS charges full 15_000 delta even 1ms before expiry (+ 0.1% = 15 protocol fee)
			suite.Require().Equal(sdkmath.NewInt(15_000), subV2BankBal(suite, bob, subV2Denom).Sub(merchantBefore))
			suite.Require().Equal(sdkmath.NewInt(15_015), aliceBefore.Sub(subV2BankBal(suite, alice, subV2Denom)))

			// Zero dual-tier overlap: Tier 1 burned for [upgradeAt, periodEnd], Tier 2 minted for [upgradeAt, periodEnd]
			suite.Require().True(subV2TokenBalAt(suite, colId, alice, 1, upgradeAt).IsZero(), "Tier 1 must be burned at upgradeAt")
			suite.Require().True(subV2TokenBalAt(suite, colId, alice, 1, periodEnd).IsZero(), "Tier 1 must be burned at periodEnd")
			suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 2, upgradeAt), "Tier 2 must be active at upgradeAt")
			suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 2, periodEnd), "Tier 2 must preserve exact periodEnd")
			suite.Require().True(subV2TokenBalAt(suite, colId, alice, 2, periodEnd+1).IsZero(), "Tier 2 must not extend past periodEnd")
			// Burn address holds the surrendered Tier 1 slice
			suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, subV2BurnAddress(), 1, upgradeAt))
		})
	}
}

// ---------------------------------------------------------------------------
// Case 2: LINEAR_CEIL upgrade with split payouts & minCoinAmount floor
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_02_LinearCeilProrationSplitPayoutsAndFloor() {
	// Subcase A: Mid-period (exact 50% remaining -> 15d / 30d => 6750 merchant + 750 affiliate)
	suite.Run("mid_period_exact_split", func() {
		suite.SetupTest()
		t0 := uint64(1_700_000_000_000)
		setBlockTimeMs(suite, int64(t0))

		subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
		colId := buildSubV2Collection(suite, bob, charlie, false, true)

		suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
			Creator:      alice,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				},
			}},
		}))

		// Advance exactly 15 days -> remaining = 15 days = 50% of 30d
		setBlockTimeMs(suite, int64(t0+15*subV2DayMs))
		bobBefore := subV2BankBal(suite, bob, subV2Denom)
		charlieBefore := subV2BankBal(suite, charlie, subV2Denom)

		suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
			Creator:      alice,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-upgrade-1-to-2-linear",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				OnlyCheckPrioritizedCollectionApprovals: true,
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-upgrade-1-to-2-linear",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				},
			}},
		}))

		suite.Require().Equal(sdkmath.NewInt(6_750), subV2BankBal(suite, bob, subV2Denom).Sub(bobBefore))
		suite.Require().Equal(sdkmath.NewInt(750), subV2BankBal(suite, charlie, subV2Denom).Sub(charlieBefore))
	})

	// Subcase B: 100ms before expiry -> raw linear ceil < floor, so minCoinAmount floors (900 + 100) apply!
	suite.Run("near_expiry_min_coin_floor", func() {
		suite.SetupTest()
		t0 := uint64(1_700_000_000_000)
		setBlockTimeMs(suite, int64(t0))

		subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
		colId := buildSubV2Collection(suite, bob, charlie, false, true)

		suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
			Creator:      alice,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				},
			}},
		}))

		// 100ms left -> ceil(13500*100 / 2.592e9) = 1 < 900 floor, ceil(1500*100 / 2.592e9) = 1 < 100 floor
		setBlockTimeMs(suite, int64(t0+subV2PeriodMs-100))
		bobBefore := subV2BankBal(suite, bob, subV2Denom)
		charlieBefore := subV2BankBal(suite, charlie, subV2Denom)

		suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
			Creator:      alice,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-upgrade-1-to-2-linear",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				OnlyCheckPrioritizedCollectionApprovals: true,
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-upgrade-1-to-2-linear",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				},
			}},
		}))

		suite.Require().Equal(sdkmath.NewInt(900), subV2BankBal(suite, bob, subV2Denom).Sub(bobBefore))
		suite.Require().Equal(sdkmath.NewInt(100), subV2BankBal(suite, charlie, subV2Denom).Sub(charlieBefore))
	})
}

// ---------------------------------------------------------------------------
// Case 3: mustExhaustFutureOwnership rejects partial surrender & leftover prepaid period
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_03_MustExhaustFutureOwnershipRejectsPartialAndPrepaidLeftover() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
	colId := buildSubV2Collection(suite, bob, charlie, false, true)

	// Alice buys period 1 [t0, t0+30d-1] AND prepays period 2 [t0+30d, t0+60d-1]
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				},
			},
			{
				From:        "Mint",
				ToAddresses: []string{alice},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
				PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
					ApprovalId:    "subscription-tier-1",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
					PrecalculationOptions: &types.PrecalculationOptions{
						OverrideTimestamp: sdkmath.NewUint(t0 + subV2PeriodMs),
					},
				},
			},
		},
	}))

	// Day 10: Alice tries to upgrade ONLY period 1 (leaving prepaid period 2 on Tier 1) -> MUST REJECT!
	upgradeAt := t0 + 10*subV2DayMs
	setBlockTimeMs(suite, int64(upgradeAt))
	err := TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.OneUint(),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(upgradeAt), End: sdkmath.NewUint(t0 + subV2PeriodMs - 1)}},
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "mustExhaustFutureOwnership")

	// Full surrender via allowPrecalcFromSurrender covers remaining 50 days -> ceil(50/30) = 2 periods => 30_000 uusdc!
	bobBefore := subV2BankBal(suite, bob, subV2Denom)
	err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.NewInt(30_000), subV2BankBal(suite, bob, subV2Denom).Sub(bobBefore))
	suite.Require().True(subV2TokenBalAt(suite, colId, alice, 1, t0+subV2PeriodMs+1000).IsZero())
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 2, t0+2*subV2PeriodMs-1))
}

// ---------------------------------------------------------------------------
// Case 4: expectedMaxEndTime CAS race guard + maxCoinPayment slippage protection
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_04_ExpectedMaxEndTimeCASAndMaxCoinPaymentSlippage() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
	colId := buildSubV2Collection(suite, bob, charlie, false, true)

	// Alice subscribes for period 1 [t0, t1]
	t1 := t0 + subV2PeriodMs - 1
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	}))

	// Slippage cap test: Alice caps payment at 14_999 uusdc when CEIL_PERIODS requires 15_000 -> MUST REVERT!
	setBlockTimeMs(suite, int64(t0+5*subV2DayMs))
	capCoin := sdk.NewInt64Coin(subV2Denom, 14_999)
	err := TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ExpectedMaxEndTime: sdkmath.NewUint(t1),
					MaxCoinPayment:     []*sdk.Coin{&capCoin},
				},
			},
		}},
	})
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "maxCoinPayment")

	// Renewal races ahead and extends Tier 1 to [t1+1, t1+30d]
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					OverrideTimestamp: sdkmath.NewUint(t1 + 1),
				},
			},
		}},
	}))

	// Alice's in-flight upgrade carrying expectedMaxEndTime == t1 MUST BE REJECTED by CAS guard!
	err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ExpectedMaxEndTime: sdkmath.NewUint(t1),
				},
			},
		}},
	})
	suite.Require().Error(err)
	suite.Require().ErrorIs(err, types.ErrExpectedMaxEndTimeExceeded)
}

// ---------------------------------------------------------------------------
// Case 5: Rollback on coin underflow restores surrendered tokens atomically
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_05_RollbackOnCoinUnderflowRestoresSurrenderedTokens() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	// Fund Alice with just enough for Tier 1 (10_010) + 5_000 extra (NOT enough for 15_000 upgrade!)
	subV2FundDenom(suite, alice, subV2Denom, 15_010)
	colId := buildSubV2Collection(suite, bob, charlie, false, true)

	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	}))

	upgradeAt := t0 + 5*subV2DayMs
	setBlockTimeMs(suite, int64(upgradeAt))
	aliceCoinsBefore := subV2BankBal(suite, alice, subV2Denom)

	err := TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	})
	suite.Require().Error(err)

	// Atomic rollback: Alice still owns Tier 1, burn address has 0, Tier 2 has 0, coins untouched!
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 1, upgradeAt))
	suite.Require().True(subV2TokenBalAt(suite, colId, subV2BurnAddress(), 1, upgradeAt).IsZero())
	suite.Require().True(subV2TokenBalAt(suite, colId, alice, 2, upgradeAt).IsZero())
	suite.Require().Equal(aliceCoinsBefore, subV2BankBal(suite, alice, subV2Denom))
}

// ---------------------------------------------------------------------------
// Case 6: allowAmountScaling + durationFromTimestamp B2B seats & mid-cycle prorated seat add
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_06_B2BSeatScalingAndMidCycleProratedSeatAdd() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
	colId := buildSubV2Collection(suite, bob, charlie, true, true)

	bobBefore := subV2BankBal(suite, bob, subV2Denom)

	// Org (Alice) buys 5 seats for 30 days in 1 transfer via allowAmountScaling + durationFromTimestamp!
	err := TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(5),
				},
			},
		}},
	})
	suite.Require().NoError(err)
	// Cost = 5 * 10_000 = 50_000 uusdc
	suite.Require().Equal(sdkmath.NewInt(50_000), subV2BankBal(suite, bob, subV2Denom).Sub(bobBefore))
	suite.Require().Equal(sdkmath.NewUint(5), subV2TokenBalAt(suite, colId, alice, 1, t0+1000))

	// Mid-cycle at Day 15 (exact 50% remaining): add 3 more seats co-termed to [t0+15d, t0+30d-1]
	day15 := t0 + 15*subV2DayMs
	periodEnd := t0 + subV2PeriodMs - 1
	setBlockTimeMs(suite, int64(day15))
	bobBeforeAdd := subV2BankBal(suite, bob, subV2Denom)

	err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(3),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(day15), End: sdkmath.NewUint(periodEnd)}},
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-seats-topup-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().NoError(err)

	// Cost = ceil(3 * 10_000 * 15d / 30d) = 15_000 uusdc
	suite.Require().Equal(sdkmath.NewInt(15_000), subV2BankBal(suite, bob, subV2Denom).Sub(bobBeforeAdd))
	// Auto-merged balance: 5 seats in first half, 8 seats in second half!
	suite.Require().Equal(sdkmath.NewUint(5), subV2TokenBalAt(suite, colId, alice, 1, day15-1))
	suite.Require().Equal(sdkmath.NewUint(8), subV2TokenBalAt(suite, colId, alice, 1, day15))
	suite.Require().Equal(sdkmath.NewUint(8), subV2TokenBalAt(suite, colId, alice, 1, periodEnd))
}

// ---------------------------------------------------------------------------
// Case 7: CoinPullAllowance zero-float direct debit + 1x protocol fee + Queries
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_07_CoinPullAllowanceZeroFloatDirectDebitAndSingleFee() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 100_000)
	// Keeper (charlie) has ZERO uusdc float!
	suite.Require().True(subV2BankBal(suite, charlie, subV2Denom).IsZero())

	colId := buildSubV2Collection(suite, bob, signer, false, true)
	wctx := sdk.WrapSDKContext(suite.ctx)

	// Alice grants CoinPullAllowance for Tier 1 starting at t0 + 30d (renewal cycle 0)
	periodStart := t0 + subV2PeriodMs
	grantRes, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "pull-tier-1",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.NewUint(t0 + 12*subV2PeriodMs),
		MaxExecutorFee:       sdkmath.NewUint(200),
	})
	suite.Require().NoError(err)
	suite.Require().Len(grantRes.Allowance.TermsHash, 32)
	suite.Require().Equal(alice, grantRes.Allowance.Beneficiary)

	// Verify duplicate allowanceId grant is rejected
	_, dupErr := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "pull-tier-1",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.NewUint(200),
	})
	suite.Require().ErrorIs(dupErr, types.ErrPullAllowanceExists)

	// Advance into pre-expiry charge window (periodStart - 1 day)
	setBlockTimeMs(suite, int64(periodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)

	aliceBefore := subV2BankBal(suite, alice, subV2Denom)
	bobBefore := subV2BankBal(suite, bob, subV2Denom)
	charlieBefore := subV2BankBal(suite, charlie, subV2Denom)

	// Zero-float keeper charlie executes pull renewal!
	execRes, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:             charlie,
		Subscriber:           alice,
		CollectionId:         colId,
		AllowanceId:          "pull-tier-1",
		RequestedExecutorFee: sdkmath.NewUint(50),
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, execRes.Outcome)
	suite.Require().Equal(sdkmath.NewUint(10_000), execRes.ChargedAmount)
	suite.Require().Equal(sdkmath.NewUint(10), execRes.ProtocolFee) // Single 0.1% fee (10 uusdc, NOT 20!)
	suite.Require().Equal(sdkmath.NewUint(50), execRes.ExecutorFee)
	suite.Require().Equal(sdkmath.NewUint(periodStart), execRes.MintedOwnershipTime.Start)
	suite.Require().Equal(sdkmath.NewUint(periodStart+subV2PeriodMs-1), execRes.MintedOwnershipTime.End)

	// Exact conservation checks:
	// - Merchant (bob) received 10_000 directly
	// - Keeper (charlie) received +50 with ZERO upfront float
	// - Subscriber (alice) paid 10_000 + 10 (1x fee) + 50 (keeper fee) = 10_060
	suite.Require().Equal(sdkmath.NewInt(10_000), subV2BankBal(suite, bob, subV2Denom).Sub(bobBefore))
	suite.Require().Equal(sdkmath.NewInt(50), subV2BankBal(suite, charlie, subV2Denom).Sub(charlieBefore))
	suite.Require().Equal(sdkmath.NewInt(10_060), aliceBefore.Sub(subV2BankBal(suite, alice, subV2Denom)))
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 1, periodStart))

	// Query endpoints: GetCoinPullAllowance + CoinPullAllowances
	getQ, err := suite.app.TokenizationKeeper.GetCoinPullAllowance(wctx, &types.QueryGetCoinPullAllowanceRequest{
		Subscriber:   alice,
		CollectionId: colId.String(),
		AllowanceId:  "pull-tier-1",
	})
	suite.Require().NoError(err)
	suite.Require().True(getQ.Allowance.HasPulledOnce)
	suite.Require().Equal(sdkmath.NewUint(10_060), getQ.Allowance.SpentInLastPeriod)

	listQ, err := suite.app.TokenizationKeeper.CoinPullAllowances(wctx, &types.QueryCoinPullAllowancesRequest{
		Subscriber:   alice,
		CollectionId: colId.String(),
	})
	suite.Require().NoError(err)
	suite.Require().Len(listQ.Allowances, 1)
}

// ---------------------------------------------------------------------------
// Case 8: ErrTermsMutated protects subscriber against silent price/payout/version hikes
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_08_ErrTermsMutatedPriceHikeProtection() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 1_000_000)
	// Unfrozen collection so merchant can attempt a silent price hike!
	colId := buildSubV2Collection(suite, bob, charlie, false, false)
	wctx := sdk.WrapSDKContext(suite.ctx)

	periodStart := t0 + subV2PeriodMs
	_, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "pull-hike-test",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(50_000), // High cap — mutation immunity must STILL catch price hike!
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// Merchant silently raises Tier 1 price from 10_000 to 20_000 uusdc
	col, err := GetCollection(suite, wctx, colId)
	suite.Require().NoError(err)
	hikedCoin := sdk.NewInt64Coin(subV2Denom, 20_000)
	col.CollectionApprovals[0].ApprovalCriteria.CoinTransfers[0].Coins = []*sdk.Coin{&hikedCoin}
	suite.Require().NoError(UpdateCollection(suite, wctx, &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              colId,
		UpdateCollectionApprovals: true,
		CollectionApprovals:       col.CollectionApprovals,
	}))

	// Advance into charge window and attempt pull -> MUST REJECT with ErrTermsMutated!
	setBlockTimeMs(suite, int64(periodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	aliceBefore := subV2BankBal(suite, alice, subV2Denom)

	_, err = suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-hike-test",
	})
	suite.Require().ErrorIs(err, types.ErrTermsMutated)
	suite.Require().Equal(aliceBefore, subV2BankBal(suite, alice, subV2Denom))
}

// ---------------------------------------------------------------------------
// Case 9: PULL_OUTCOME_INSUFFICIENT_BALANCE non-bricking + post-expiry graceWindowAfterMs retry
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_09_InsufficientBalanceNonBrickingAndGraceWindowRetry() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	// Alice starts with 0 uusdc!
	colId := buildSubV2Collection(suite, bob, charlie, false, true)
	wctx := sdk.WrapSDKContext(suite.ctx)

	periodStart := t0 + subV2PeriodMs
	_, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "pull-dunning",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// Attempt 1 (pre-expiry, broke): returns PULL_OUTCOME_INSUFFICIENT_BALANCE, NO error, allowance NOT bricked!
	setBlockTimeMs(suite, int64(periodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	res1, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-dunning",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_INSUFFICIENT_BALANCE, res1.Outcome)
	suite.Require().True(res1.ChargedAmount.IsZero())

	// Confirm allowance state was NOT consumed
	aState, found := suite.app.TokenizationKeeper.GetCoinPullAllowanceFromStore(suite.ctx, alice, colId, "pull-dunning")
	suite.Require().True(found)
	suite.Require().False(aState.HasPulledOnce)

	// Time passes expiry by 1 day (inside 3-day graceWindowAfterMs); Alice tops up wallet!
	graceRetryAt := periodStart + subV2DayMs
	setBlockTimeMs(suite, int64(graceRetryAt))
	subV2FundDenom(suite, alice, subV2Denom, 50_000)
	wctx = sdk.WrapSDKContext(suite.ctx)

	res2, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-dunning",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, res2.Outcome)
	// Re-anchored to payment time [graceRetryAt, graceRetryAt + 30d - 1]
	suite.Require().Equal(sdkmath.NewUint(graceRetryAt), res2.MintedOwnershipTime.Start)
	suite.Require().Equal(sdkmath.NewUint(graceRetryAt+subV2PeriodMs-1), res2.MintedOwnershipTime.End)

	// Next renewal (period 1) aligns seamlessly to graceRetryAt + 30d with ZERO gap!
	nextPeriodStart := graceRetryAt + subV2PeriodMs
	setBlockTimeMs(suite, int64(nextPeriodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	res3, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-dunning",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, res3.Outcome)
	suite.Require().Equal(sdkmath.OneUint(), res3.PeriodIdx)
	suite.Require().Equal(sdkmath.NewUint(nextPeriodStart), res3.MintedOwnershipTime.Start)
}

// ---------------------------------------------------------------------------
// Case 10: subscriber != beneficiary B2B sponsored seat renewal
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_10_SponsoredSeatsSubscriberNotEqualBeneficiary() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	// Org treasury (signer) pays for employee (alice); merchant is bob; keeper is charlie
	subV2FundDenom(suite, signer, subV2Denom, 100_000)
	colId := buildSubV2Collection(suite, bob, charlie, true, true)
	wctx := sdk.WrapSDKContext(suite.ctx)

	periodStart := t0 + subV2PeriodMs
	_, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           signer,
		Beneficiary:          alice,
		AllowanceId:          "sponsored-seat-alice",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(25_000),
		Quantity:             sdkmath.NewUint(2), // 2 sponsored seats for alice
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.NewUint(100),
	})
	suite.Require().NoError(err)

	setBlockTimeMs(suite, int64(periodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	signerBefore := subV2BankBal(suite, signer, subV2Denom)
	aliceCoinsBefore := subV2BankBal(suite, alice, subV2Denom)

	res, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:             charlie,
		Subscriber:           signer,
		CollectionId:         colId,
		AllowanceId:          "sponsored-seat-alice",
		RequestedExecutorFee: sdkmath.NewUint(25),
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, res.Outcome)
	suite.Require().Equal(sdkmath.NewUint(20_000), res.ChargedAmount)
	suite.Require().Equal(sdkmath.NewUint(20), res.ProtocolFee)

	// Org treasury debited 20_045; employee paid 0 coins and received 2 seats!
	suite.Require().Equal(sdkmath.NewInt(20_045), signerBefore.Sub(subV2BankBal(suite, signer, subV2Denom)))
	suite.Require().Equal(aliceCoinsBefore, subV2BankBal(suite, alice, subV2Denom))
	suite.Require().Equal(sdkmath.NewUint(2), subV2TokenBalAt(suite, colId, alice, 1, periodStart))
	suite.Require().True(subV2TokenBalAt(suite, colId, signer, 1, periodStart).IsZero())

	// Query filtered by beneficiary == alice finds the sponsored allowance
	qRes, err := suite.app.TokenizationKeeper.CoinPullAllowances(wctx, &types.QueryCoinPullAllowancesRequest{
		Beneficiary: alice,
	})
	suite.Require().NoError(err)
	suite.Require().Len(qRes.Allowances, 1)
	suite.Require().Equal(signer, qRes.Allowances[0].Subscriber)
}

// ---------------------------------------------------------------------------
// Case 11: Instant 1-tx revocation preserves paid access
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_11_InstantRevocationPreservesPaidAccess() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 100_000)
	colId := buildSubV2Collection(suite, bob, charlie, false, true)
	wctx := sdk.WrapSDKContext(suite.ctx)

	// Alice subscribes for period 0 [t0, t0+30d-1]
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	}))

	periodStart := t0 + subV2PeriodMs
	_, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "pull-revoke-me",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(periodStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// 1-tx revoke
	_, err = suite.msgServer.RevokeCoinPullAllowance(wctx, &types.MsgRevokeCoinPullAllowance{
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-revoke-me",
	})
	suite.Require().NoError(err)

	// Paid access [t0, t0+30d-1] is untouched!
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 1, t0+subV2PeriodMs-1))

	// Renewal execution MUST FAIL with ErrPullAllowanceRevoked
	setBlockTimeMs(suite, int64(periodStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	_, err = suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "pull-revoke-me",
	})
	suite.Require().ErrorIs(err, types.ErrPullAllowanceRevoked)

	// Query excludes revoked by default and includes when IncludeRevoked == true
	qActive, err := suite.app.TokenizationKeeper.CoinPullAllowances(wctx, &types.QueryCoinPullAllowancesRequest{
		Subscriber:     alice,
		IncludeRevoked: false,
	})
	suite.Require().NoError(err)
	suite.Require().Empty(qActive.Allowances)

	qAll, err := suite.app.TokenizationKeeper.CoinPullAllowances(wctx, &types.QueryCoinPullAllowancesRequest{
		Subscriber:     alice,
		IncludeRevoked: true,
	})
	suite.Require().NoError(err)
	suite.Require().Len(qAll.Allowances, 1)
	suite.Require().True(qAll.Allowances[0].Revoked)
}

// ---------------------------------------------------------------------------
// Case 12: Atomic upgrade + revoke old pull allowance + grant new pull allowance
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_12_AtomicUpgradeWithAllowanceSwapAndRaceProtection() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 200_000)
	colId := buildSubV2Collection(suite, bob, charlie, false, true)
	wctx := sdk.WrapSDKContext(suite.ctx)

	// Initial Tier 1 subscription + active Tier 1 auto-renewal pull allowance A1
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	}))
	periodEnd := t0 + subV2PeriodMs - 1
	nextStart := periodEnd + 1
	_, err := suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "A1-tier-1",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(10_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(nextStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// Day 15: Alice executes 3-message atomic upgrade bundle:
	// (1) Upgrade Tier 1 -> Tier 2 (expectedMaxEndTime = periodEnd)
	// (2) Revoke A1-tier-1
	// (3) Grant A2-tier-2 anchored at nextStart
	day15 := t0 + 15*subV2DayMs
	setBlockTimeMs(suite, int64(day15))
	wctx = sdk.WrapSDKContext(suite.ctx)

	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "subscription-upgrade-1-to-2-ceil",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ExpectedMaxEndTime: sdkmath.NewUint(periodEnd),
				},
			},
		}},
	}))
	_, err = suite.msgServer.RevokeCoinPullAllowance(wctx, &types.MsgRevokeCoinPullAllowance{
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "A1-tier-1",
	})
	suite.Require().NoError(err)
	_, err = suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "A2-tier-2",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-2",
		MaxAmountPerPeriod:   sdkmath.NewUint(25_500),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(nextStart),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.ZeroUint(),
	})
	suite.Require().NoError(err)

	// At renewal window: stale keeper trying A1 fails with ErrPullAllowanceRevoked; A2 seamlessly renews Tier 2!
	setBlockTimeMs(suite, int64(nextStart-subV2DayMs))
	wctx = sdk.WrapSDKContext(suite.ctx)
	_, err = suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "A1-tier-1",
	})
	suite.Require().ErrorIs(err, types.ErrPullAllowanceRevoked)

	res, err := suite.msgServer.ExecuteCoinPullAllowance(wctx, &types.MsgExecuteCoinPullAllowance{
		Executor:     charlie,
		Subscriber:   alice,
		CollectionId: colId,
		AllowanceId:  "A2-tier-2",
	})
	suite.Require().NoError(err)
	suite.Require().Equal(types.PullOutcome_PULL_OUTCOME_EXECUTED, res.Outcome)
	suite.Require().Equal(sdkmath.NewUint(25_000), res.ChargedAmount)
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 2, nextStart))
	suite.Require().True(subV2TokenBalAt(suite, colId, alice, 1, nextStart).IsZero())
}

// ---------------------------------------------------------------------------
// Case 13: noForcefulPostMintTransfers enforced when fromParty == "recipient" (fromAddr != initiatedBy)
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_13_NoForcefulPostMintTransfersOnRecipientSurrender() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	subV2FundDenom(suite, alice, subV2Denom, 100_000)
	subV2FundDenom(suite, charlie, subV2Denom, 100_000)

	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()
	basicPrice := sdk.NewInt64Coin(subV2Denom, 10_000)
	deltaFull := sdk.NewInt64Coin(subV2Denom, 15_000)

	// Create collection with an upgrade approval where fromParty = "recipient" (allows sponsored upgrade,
	// but MUST respect recipient's outgoing approvals so nobody can forcefully burn alice's tokens!)
	res, err := UpdateCollectionWithRes(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgUniversalUpdateCollection{
		Creator:                   bob,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
		UpdateManager:             true,
		Manager:                   bob,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				ApprovalId:        "tier-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers:                  []*types.CoinTransfer{{To: bob, Coins: []*sdk.Coin{&basicPrice}, MinCoinAmount: sdkmath.ZeroUint()}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:             []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: full}},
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
				ApprovalId:        "sponsored-upgrade-1-to-2",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					RequiredTokenSurrenders: []*types.RequiredTokenSurrender{{
						CollectionId:                sdkmath.ZeroUint(),
						TokenIds:                    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						Amount:                      sdkmath.OneUint(),
						FromParty:                   "recipient",
						ToAddress:                   burnAddr,
						MatchTransferOwnershipTimes: true,
						MustExhaustFutureOwnership:  true,
					}},
					CoinTransfers: []*types.CoinTransfer{{
						To:            bob,
						Coins:         []*sdk.Coin{&deltaFull},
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
		Invariants: &types.InvariantsAddObject{
			MaxSupplyPerId:              sdkmath.ZeroUint(),
			NoForcefulPostMintTransfers: true,
		},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
	})
	suite.Require().NoError(err)
	colId := res.CollectionId

	// Alice subscribes to Tier 1
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "tier-1",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	}))

	// Charlie (third party) tries to trigger sponsored upgrade burning Alice's Tier 1 WITHOUT Alice's outgoing approval -> MUST REJECT!
	setBlockTimeMs(suite, int64(t0+5*subV2DayMs))
	err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      charlie,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "sponsored-upgrade-1-to-2",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "sponsored-upgrade-1-to-2",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	})
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "noForcefulPostMintTransfers")
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 1, t0+5*subV2DayMs))

	// Once Alice explicitly grants an outgoing approval allowing charlie to burn Tier 1 -> SUCCEEDS!
	_, err = suite.msgServer.SetOutgoingApproval(sdk.WrapSDKContext(suite.ctx), &types.MsgSetOutgoingApproval{
		Creator:      alice,
		CollectionId: colId,
		Approval: &types.UserOutgoingApproval{
			ApprovalId:        "allow-charlie-upgrade-burn",
			ToListId:          burnAddr,
			InitiatedByListId: charlie,
			TransferTimes:     full,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes:    full,
		},
	})
	suite.Require().NoError(err)

	err = TransferTokens(suite, sdk.WrapSDKContext(suite.ctx), &types.MsgTransferTokens{
		Creator:      charlie,
		CollectionId: colId,
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{alice},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:    "sponsored-upgrade-1-to-2",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			}},
			OnlyCheckPrioritizedCollectionApprovals: true,
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "sponsored-upgrade-1-to-2",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
			},
		}},
	})
	suite.Require().NoError(err)
	suite.Require().Equal(sdkmath.OneUint(), subV2TokenBalAt(suite, colId, alice, 2, t0+5*subV2DayMs))
	suite.Require().True(subV2TokenBalAt(suite, colId, alice, 1, t0+5*subV2DayMs).IsZero())
}

// ---------------------------------------------------------------------------
// Case 14: verifySubscriptions v1 + v2 parity, trial-ID anti-laundering & Genesis round-trip
// ---------------------------------------------------------------------------
func (suite *TestSuite) TestSubV2_14_VerifySubscriptionsV1V2ParityAndGenesisRoundTrip() {
	t0 := uint64(1_700_000_000_000)
	setBlockTimeMs(suite, int64(t0))

	// 1. Live Subscriptions v2 collection created via keeper is auto-verified as "Subscriptions"!
	colId := buildSubV2Collection(suite, bob, charlie, true, true)
	wctx := sdk.WrapSDKContext(suite.ctx)
	col, err := GetCollection(suite, wctx, colId)
	suite.Require().NoError(err)
	suite.Require().Contains(col.VerifiedStandards, types.StandardSubscriptions)

	// 2. Full v2 collection with isolated Free Trial (Token ID 1001) + Add-on (Token ID 2001) passes!
	burnAddr := subV2BurnAddress()
	full := GetFullUintRanges()
	price1 := sdk.NewInt64Coin(subV2Denom, 10_000)
	addonPrice := sdk.NewInt64Coin(subV2Denom, 5_000)
	v2Full := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{
			{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)},
			{Start: sdkmath.NewUint(1001), End: sdkmath.NewUint(1001)},
			{Start: sdkmath.NewUint(2001), End: sdkmath.NewUint(2001)},
		},
		Invariants: &types.CollectionInvariants{NoCustomOwnershipTimes: false},
		CollectionApprovals: append(col.CollectionApprovals,
			&types.CollectionApproval{
				ApprovalId:        "subscription-trial-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1001), End: sdkmath.NewUint(1001)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MaxNumTransfers: &types.MaxNumTransfers{
						PerToAddressMaxNumTransfers: sdkmath.OneUint(),
						AmountTrackerId:             "trial-1-tracker",
					},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:         []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1001), End: sdkmath.NewUint(1001)}}, OwnershipTimes: full}},
							DurationFromTimestamp: sdkmath.NewUint(7 * subV2DayMs),
						},
					},
				},
			},
			&types.CollectionApproval{
				ApprovalId:        "subscription-addon-1",
				FromListId:        "Mint",
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     full,
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(2001), End: sdkmath.NewUint(2001)}},
				OwnershipTimes:    full,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustOwnTokens: []*types.MustOwnTokens{{
						CollectionId:            sdkmath.ZeroUint(),
						TokenIds:                []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
						OwnershipTimes:          full,
						AmountRange:             &types.UintRange{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)},
						OverrideWithCurrentTime: true,
					}},
					CoinTransfers: []*types.CoinTransfer{{To: bob, Coins: []*sdk.Coin{&addonPrice}, ProrationMode: types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances: []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2001), End: sdkmath.NewUint(2001)}}, OwnershipTimes: full}},
							TimeWindowBounds: &types.TimeWindowBounds{
								MinDurationMs:            sdkmath.OneUint(),
								ReferenceDurationMs:      sdkmath.NewUint(subV2PeriodMs),
								RequireStartAtOrAfterNow: true,
							},
						},
					},
				},
			},
		),
	}
	suite.Require().Empty(types.VerifyStandard(v2Full, types.StandardSubscriptions))

	// 3. Spoof: Free Trial minting Paid Tier ID 1 (trial-to-pro credit laundering!) -> MUST BE REJECTED!
	spoofTrialOverlap := *v2Full
	spoofTrialAppr := *v2Full.CollectionApprovals[len(v2Full.CollectionApprovals)-2]
	spoofTrialCrit := *spoofTrialAppr.ApprovalCriteria
	spoofTrialCrit.PredeterminedBalances = &types.PredeterminedBalances{
		IncrementedBalances: &types.IncrementedBalances{
			StartBalances:         []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: full}},
			DurationFromTimestamp: sdkmath.NewUint(7 * subV2DayMs),
		},
	}
	spoofTrialAppr.TokenIds = []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	spoofTrialAppr.ApprovalCriteria = &spoofTrialCrit
	spoofTrialOverlap.CollectionApprovals = append(append([]*types.CollectionApproval{}, col.CollectionApprovals...), &spoofTrialAppr)
	vTrial := types.VerifyStandard(&spoofTrialOverlap, types.StandardSubscriptions)
	hasCode := func(vs []types.StandardViolation, code string) bool {
		for _, v := range vs {
			if v.Code == code {
				return true
			}
		}
		return false
	}
	suite.Require().True(hasCode(vTrial, "SUBSCRIPTION_TRIAL_ID_NOT_ISOLATED"), fmt.Sprintf("expected SUBSCRIPTION_TRIAL_ID_NOT_ISOLATED, got %+v", vTrial))

	// 4. Spoof: Upgrade approval surrendering to non-burn address (bob) -> MUST BE REJECTED!
	spoofBadUpgrade := &types.TokenCollection{
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
		CollectionApprovals: []*types.CollectionApproval{
			col.CollectionApprovals[0],
			{
				ApprovalId:        "bad-upgrade",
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
						TokenIds:                    []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						Amount:                      sdkmath.OneUint(),
						ToAddress:                   bob, // NOT an unspendable burn address!
						MatchTransferOwnershipTimes: true,
						MustExhaustFutureOwnership:  true,
					}},
					CoinTransfers: []*types.CoinTransfer{{To: bob, Coins: []*sdk.Coin{&price1}}},
					PredeterminedBalances: &types.PredeterminedBalances{
						IncrementedBalances: &types.IncrementedBalances{
							StartBalances:    []*types.Balance{{Amount: sdkmath.OneUint(), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}, OwnershipTimes: full}},
							TimeWindowBounds: &types.TimeWindowBounds{MinDurationMs: sdkmath.OneUint(), ReferenceDurationMs: sdkmath.NewUint(subV2PeriodMs)},
						},
					},
				},
			},
		},
	}
	vBadUp := types.VerifyStandard(spoofBadUpgrade, types.StandardSubscriptions)
	suite.Require().True(hasCode(vBadUp, "SUBSCRIPTION_INVALID_UPGRADE_APPROVAL"), fmt.Sprintf("expected SUBSCRIPTION_INVALID_UPGRADE_APPROVAL, got %+v", vBadUp))
	_ = burnAddr

	// 5. Genesis export/import round-trip preserves CoinPullAllowances cleanly!
	_, err = suite.msgServer.GrantCoinPullAllowance(wctx, &types.MsgGrantCoinPullAllowance{
		Subscriber:           alice,
		AllowanceId:          "genesis-pull-1",
		CollectionId:         colId,
		ApprovalId:           "subscription-tier-1",
		MaxAmountPerPeriod:   sdkmath.NewUint(12_000),
		Quantity:             sdkmath.OneUint(),
		StartTimeMs:          sdkmath.NewUint(t0 + subV2PeriodMs),
		ChargeWindowBeforeMs: sdkmath.NewUint(subV2ChargeWin),
		GraceWindowAfterMs:   sdkmath.NewUint(subV2GraceWin),
		ValidUntilMs:         sdkmath.ZeroUint(),
		MaxExecutorFee:       sdkmath.NewUint(50),
	})
	suite.Require().NoError(err)

	exported := tokenizationmodule.ExportGenesis(suite.ctx, *suite.app.TokenizationKeeper)
	suite.Require().NoError(exported.Validate())
	suite.Require().Len(exported.CoinPullAllowances, 1)
	suite.Require().Equal("genesis-pull-1", exported.CoinPullAllowances[0].AllowanceId)

	// Re-import into a fresh isolated CacheContext and verify state persisted identically
	suite.SetupTest()
	tokenizationmodule.InitGenesis(suite.ctx, *suite.app.TokenizationKeeper, *exported)
	restored, found := suite.app.TokenizationKeeper.GetCoinPullAllowanceFromStore(suite.ctx, alice, colId, "genesis-pull-1")
	suite.Require().True(found)
	suite.Require().Equal(exported.CoinPullAllowances[0].TermsHash, restored.TermsHash)
	suite.Require().Equal(exported.CoinPullAllowances[0].MaxAmountPerPeriod, restored.MaxAmountPerPeriod)
}
