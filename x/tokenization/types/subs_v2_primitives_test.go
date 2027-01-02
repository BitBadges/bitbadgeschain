package types

import (
	"math"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestValidateCollectionApprovals_RecurringGracePeriodLength(t *testing.T) {
	ctx := sdk.Context{}

	makeRecurringApproval := func(rot *RecurringOwnershipTimes) *CollectionApproval {
		a := makeValidTestCollectionApproval()
		a.ApprovalCriteria.PredeterminedBalances = &PredeterminedBalances{
			OrderCalculationMethod: &PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
			IncrementedBalances: &IncrementedBalances{
				StartBalances: []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
				}},
				IncrementTokenIdsBy:       sdkmath.NewUint(0),
				IncrementOwnershipTimesBy: sdkmath.NewUint(0),
				DurationFromTimestamp:     sdkmath.NewUint(0),
				RecurringOwnershipTimes:   rot,
			},
		}
		return a
	}

	t.Run("accepts_disjoint_charge_and_grace_windows", func(t *testing.T) {
		a := makeRecurringApproval(&RecurringOwnershipTimes{
			StartTime:          sdkmath.NewUint(1000),
			IntervalLength:     sdkmath.NewUint(100),
			ChargePeriodLength: sdkmath.NewUint(40),
			GracePeriodLength:  sdkmath.NewUint(59), // 40 + 59 = 99 < 100
		})
		require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, true))
	})

	t.Run("rejects_overlapping_or_equal_charge_plus_grace_window", func(t *testing.T) {
		cases := []struct {
			name   string
			charge uint64
			grace  uint64
			length uint64
		}{
			{"exact_equality", 40, 60, 100},
			{"strictly_greater", 50, 60, 100},
			{"grace_equals_interval", 1, 100, 100},
			{"uint64_overflow", math.MaxUint64, 1, math.MaxUint64},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				a := makeRecurringApproval(&RecurringOwnershipTimes{
					StartTime:          sdkmath.NewUint(1000),
					IntervalLength:     sdkmath.NewUint(tc.length),
					ChargePeriodLength: sdkmath.NewUint(tc.charge),
					GracePeriodLength:  sdkmath.NewUint(tc.grace),
				})
				err := ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false)
				require.Error(t, err)
			})
		}
	})

	t.Run("preserves_legacy_validation_when_grace_period_is_zero_or_nil", func(t *testing.T) {
		// chargePeriodLength == intervalLength with gracePeriodLength == 0 remains allowed.
		aZero := makeRecurringApproval(&RecurringOwnershipTimes{
			StartTime:          sdkmath.NewUint(1000),
			IntervalLength:     sdkmath.NewUint(1000),
			ChargePeriodLength: sdkmath.NewUint(1000),
			GracePeriodLength:  sdkmath.NewUint(0),
		})
		require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{aZero}, false))

		// Omitted (nil) GracePeriodLength is treated as 0 and normalized when canChangeValues == true.
		aNil := makeRecurringApproval(&RecurringOwnershipTimes{
			StartTime:          sdkmath.NewUint(1000),
			IntervalLength:     sdkmath.NewUint(1000),
			ChargePeriodLength: sdkmath.NewUint(1000),
		})
		require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{aNil}, true))
		require.False(t, aNil.ApprovalCriteria.PredeterminedBalances.IncrementedBalances.RecurringOwnershipTimes.GracePeriodLength.IsNil())
		require.True(t, aNil.ApprovalCriteria.PredeterminedBalances.IncrementedBalances.RecurringOwnershipTimes.GracePeriodLength.IsZero())
	})

	t.Run("rejects_only_grace_period_set_without_start_interval_charge", func(t *testing.T) {
		a := makeRecurringApproval(&RecurringOwnershipTimes{
			StartTime:          sdkmath.NewUint(0),
			IntervalLength:     sdkmath.NewUint(0),
			ChargePeriodLength: sdkmath.NewUint(0),
			GracePeriodLength:  sdkmath.NewUint(10),
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false))
	})

	t.Run("rejects_grace_period_under_noCustomOwnershipTimes_invariant", func(t *testing.T) {
		pb := &PredeterminedBalances{
			IncrementedBalances: &IncrementedBalances{
				RecurringOwnershipTimes: &RecurringOwnershipTimes{
					GracePeriodLength: sdkmath.NewUint(10),
				},
			},
		}
		require.Error(t, ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(pb, true))
	})
}

func TestComputeRecurringInterval_PreChargeAndGraceWindows(t *testing.T) {
	// StartTime = 1000, IntervalLength = 100, ChargePeriodLength = 10, GracePeriodLength = 20.
	// Interval 0: [1000, 1099]
	//   Pre-charge 0: [990, 999]
	//   Grace 0:      [1000, 1020]
	// Interval 1: [1100, 1199]
	//   Pre-charge 1: [1090, 1099]
	//   Grace 1:      [1100, 1120]
	rot := &RecurringOwnershipTimes{
		StartTime:          sdkmath.NewUint(1000),
		IntervalLength:     sdkmath.NewUint(100),
		ChargePeriodLength: sdkmath.NewUint(10),
		GracePeriodLength:  sdkmath.NewUint(20),
	}

	cases := []struct {
		name           string
		now            uint64
		expectErr      bool
		expectInterval uint64
		expectStart    uint64
		expectEnd      uint64
	}{
		{"before_interval0_precharge", 989, true, 0, 0, 0},
		{"interval0_precharge_start", 990, false, 0, 1000, 1099},
		{"interval0_precharge_end", 999, false, 0, 1000, 1099},
		{"interval0_grace_start", 1000, false, 0, 1000, 1099},
		{"interval0_grace_mid", 1010, false, 0, 1000, 1099},
		{"interval0_grace_end", 1020, false, 0, 1000, 1099},
		{"between_grace0_and_precharge1_low", 1021, true, 0, 0, 0},
		{"between_grace0_and_precharge1_high", 1089, true, 0, 0, 0},
		{"interval1_precharge_start", 1090, false, 1, 1100, 1199},
		{"interval1_precharge_end", 1099, false, 1, 1100, 1199},
		{"interval1_grace_start", 1100, false, 1, 1100, 1199},
		{"interval1_grace_end", 1120, false, 1, 1100, 1199},
		{"after_interval1_grace", 1121, true, 0, 0, 0},
		{"skipped_cycle_interval5_grace", 1515, false, 5, 1500, 1599},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			interval, start, end, err := ComputeRecurringInterval(sdkmath.NewUint(tc.now), rot)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, sdkmath.NewUint(tc.expectInterval), interval)
			require.Equal(t, sdkmath.NewUint(tc.expectStart), start)
			require.Equal(t, sdkmath.NewUint(tc.expectEnd), end)

			// Verify IncrementBalances produces identical ownership times.
			ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(int64(tc.now)))
			inc := &IncrementedBalances{
				StartBalances: []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				}},
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.ZeroUint(),
				RecurringOwnershipTimes:   rot,
			}
			bals, err := IncrementBalances(ctx, inc, sdkmath.ZeroUint(), nil, nil)
			require.NoError(t, err)
			require.Len(t, bals, 1)
			require.Equal(t, sdkmath.NewUint(tc.expectStart), bals[0].OwnershipTimes[0].Start)
			require.Equal(t, sdkmath.NewUint(tc.expectEnd), bals[0].OwnershipTimes[0].End)
		})
	}

	t.Run("zero_grace_period_preserves_legacy_boundary_behavior", func(t *testing.T) {
		legacyRot := &RecurringOwnershipTimes{
			StartTime:          sdkmath.NewUint(1000),
			IntervalLength:     sdkmath.NewUint(1000),
			ChargePeriodLength: sdkmath.NewUint(1000),
			GracePeriodLength:  sdkmath.ZeroUint(),
		}
		// At now == startTime (1000), with grace == 0 and charge == interval, pre-charges interval 1 [2000, 2999].
		interval, start, end, err := ComputeRecurringInterval(sdkmath.NewUint(1000), legacyRot)
		require.NoError(t, err)
		require.Equal(t, sdkmath.NewUint(1), interval)
		require.Equal(t, sdkmath.NewUint(2000), start)
		require.Equal(t, sdkmath.NewUint(2999), end)
	})

	t.Run("nil_now_returns_error_without_panic", func(t *testing.T) {
		_, _, _, err := ComputeRecurringInterval(sdkmath.Uint{}, rot)
		require.Error(t, err)
	})
}

func TestValidateCollectionApprovals_AllowAmountScalingWithDuration(t *testing.T) {
	ctx := sdk.Context{}
	baseStart := []*Balance{{
		Amount:         sdkmath.NewUint(1),
		TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
	}}

	makeIncApproval := func(inc *IncrementedBalances) *CollectionApproval {
		a := makeValidTestCollectionApproval()
		a.ApprovalCriteria.PredeterminedBalances = &PredeterminedBalances{
			OrderCalculationMethod: &PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
			IncrementedBalances:    inc,
		}
		return a
	}

	t.Run("accepts_scaling_with_duration_and_optional_override_timestamp", func(t *testing.T) {
		for _, allowOverride := range []bool{false, true} {
			a := makeIncApproval(&IncrementedBalances{
				StartBalances:             baseStart,
				IncrementTokenIdsBy:       sdkmath.ZeroUint(),
				IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
				DurationFromTimestamp:     sdkmath.NewUint(2_592_000_000), // 30d
				AllowOverrideTimestamp:    allowOverride,
				AllowAmountScaling:        true,
				MaxScalingMultiplier:      sdkmath.NewUint(100),
			})
			require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false))
		}
	})

	t.Run("rejects_scaling_with_override_timestamp_when_duration_is_zero", func(t *testing.T) {
		a := makeIncApproval(&IncrementedBalances{
			StartBalances:             baseStart,
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			AllowOverrideTimestamp:    true,
			AllowAmountScaling:        true,
			MaxScalingMultiplier:      sdkmath.NewUint(100),
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false))
	})

	t.Run("rejects_scaling_with_duration_and_conflicting_fields", func(t *testing.T) {
		// IncrementTokenIdsBy > 0
		a1 := makeIncApproval(&IncrementedBalances{
			StartBalances:             baseStart,
			IncrementTokenIdsBy:       sdkmath.NewUint(1),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.NewUint(1000),
			AllowAmountScaling:        true,
			MaxScalingMultiplier:      sdkmath.NewUint(10),
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a1}, false))

		// IncrementOwnershipTimesBy > 0
		a2 := makeIncApproval(&IncrementedBalances{
			StartBalances:             baseStart,
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.NewUint(1000),
			DurationFromTimestamp:     sdkmath.NewUint(1000),
			AllowAmountScaling:        true,
			MaxScalingMultiplier:      sdkmath.NewUint(10),
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a2}, false))

		// RecurringOwnershipTimes active
		a3 := makeIncApproval(&IncrementedBalances{
			StartBalances:             baseStart,
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			RecurringOwnershipTimes: &RecurringOwnershipTimes{
				StartTime:          sdkmath.NewUint(1000),
				IntervalLength:     sdkmath.NewUint(1000),
				ChargePeriodLength: sdkmath.NewUint(100),
			},
			AllowAmountScaling:   true,
			MaxScalingMultiplier: sdkmath.NewUint(10),
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a3}, false))
	})
}

func TestVerifyStandard_SubscriptionsMultiSeatAndLegacy(t *testing.T) {
	full := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	one := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	priceCoin := sdk.NewCoin("uusdc", sdkmath.NewInt(10_000_000))

	makeSubCollection := func(scaling bool, maxMul uint64) *TokenCollection {
		return &TokenCollection{
			ValidTokenIds: one,
			Invariants:    &CollectionInvariants{NoCustomOwnershipTimes: false},
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "plan-monthly",
					FromListId:        MintAddress,
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     full,
					TokenIds:          one,
					OwnershipTimes:    full,
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						CoinTransfers: []*CoinTransfer{
							{To: "bb1merchant", Coins: []*sdk.Coin{&priceCoin}},
						},
						PredeterminedBalances: &PredeterminedBalances{
							IncrementedBalances: &IncrementedBalances{
								StartBalances: []*Balance{{
									Amount:         sdkmath.NewUint(1),
									TokenIds:       one,
									OwnershipTimes: full,
								}},
								DurationFromTimestamp:  sdkmath.NewUint(2_592_000_000),
								AllowOverrideTimestamp: true,
								AllowAmountScaling:     scaling,
								MaxScalingMultiplier:   sdkmath.NewUint(maxMul),
							},
						},
					},
				},
			},
		}
	}

	// Legacy single-seat plan passes.
	require.Empty(t, VerifyStandard(makeSubCollection(false, 0), StandardSubscriptions))
	// Multi-seat plan passes.
	require.Empty(t, VerifyStandard(makeSubCollection(true, 100), StandardSubscriptions))
	// Multi-seat plan with zero maxScalingMultiplier fails.
	v := VerifyStandard(makeSubCollection(true, 0), StandardSubscriptions)
	require.True(t, testHasViolation(v, "SUBSCRIPTION_INVALID_AMOUNT_SCALING"))
}
