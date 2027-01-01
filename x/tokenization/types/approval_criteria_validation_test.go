package types_test

import (
	"math"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func baseCollectionApproval(criteria *types.ApprovalCriteria) []*types.CollectionApproval {
	return []*types.CollectionApproval{
		{
			FromListId:        "All",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}},
			TokenIds:          []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
			OwnershipTimes:    []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}},
			ApprovalId:        "approval-1",
			ApprovalCriteria:  criteria,
		},
	}
}

func TestIncrementBalances_NormalizesOverlappingRewrittenBalancesAndDeepCopiesOverride(t *testing.T) {
	t.Run("durationFromTimestamp merges overlapping entries sharing tokenIds", func(t *testing.T) {
		ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(10_000))
		inc := &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(3),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
				},
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(11), End: sdkmath.NewUint(20)}},
				},
			},
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.NewUint(500),
		}

		got, err := types.IncrementBalances(ctx, inc, sdkmath.ZeroUint(), nil, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)

		expected := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(8),
				TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(10_000), End: sdkmath.NewUint(10_499)}},
			},
		}
		require.True(t, types.AreBalancesEqual(ctx, expected, got, false))
	})

	t.Run("recurringOwnershipTimes merges overlapping entries sharing tokenIds", func(t *testing.T) {
		ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(950))
		inc := &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(2),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(5)}},
				},
				{
					Amount:         sdkmath.NewUint(7),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(6), End: sdkmath.NewUint(10)}},
				},
			},
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			RecurringOwnershipTimes: &types.RecurringOwnershipTimes{
				StartTime:          sdkmath.NewUint(1000),
				IntervalLength:     sdkmath.NewUint(500),
				ChargePeriodLength: sdkmath.NewUint(100),
			},
		}

		got, err := types.IncrementBalances(ctx, inc, sdkmath.ZeroUint(), nil, nil)
		require.NoError(t, err)
		require.Len(t, got, 1)

		expected := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(9),
				TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(1499)}},
			},
		}
		require.True(t, types.AreBalancesEqual(ctx, expected, got, false))
	})

	t.Run("allowOverrideWithAnyValidToken normalizes overlapping time ranges and deep-copies override", func(t *testing.T) {
		ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
		collection := &types.TokenCollection{
			CollectionId:  sdkmath.OneUint(),
			ValidTokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
		}
		overrideSlice := []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}}
		opts := &types.PrecalculationOptions{
			OverrideTimestamp: sdkmath.ZeroUint(),
			TokenIdsOverride:  overrideSlice,
		}
		inc := &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(2),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(100)}},
				},
				{
					Amount:         sdkmath.NewUint(4),
					TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(150)}},
				},
			},
			IncrementTokenIdsBy:            sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy:      sdkmath.ZeroUint(),
			DurationFromTimestamp:          sdkmath.ZeroUint(),
			AllowOverrideWithAnyValidToken: true,
		}

		got, err := types.IncrementBalances(ctx, inc, sdkmath.ZeroUint(), opts, collection)
		require.NoError(t, err)

		expected := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(49)}},
			},
			{
				Amount:         sdkmath.NewUint(6),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(100)}},
			},
			{
				Amount:         sdkmath.NewUint(4),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(101), End: sdkmath.NewUint(150)}},
			},
		}
		require.True(t, types.AreBalancesEqual(ctx, expected, got, false))

		// Mutating returned TokenIds must not mutate caller's TokenIdsOverride slice.
		got[0].TokenIds[0].Start = sdkmath.NewUint(99)
		require.Equal(t, sdkmath.NewUint(5), opts.TokenIdsOverride[0].Start)

		// Single-entry StartBalances must also deep-copy TokenIdsOverride.
		singleInc := &types.IncrementedBalances{
			StartBalances: []*types.Balance{
				{
					Amount:         sdkmath.OneUint(),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
				},
			},
			IncrementTokenIdsBy:            sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy:      sdkmath.ZeroUint(),
			DurationFromTimestamp:          sdkmath.ZeroUint(),
			AllowOverrideWithAnyValidToken: true,
		}
		singleGot, err := types.IncrementBalances(ctx, singleInc, sdkmath.ZeroUint(), opts, collection)
		require.NoError(t, err)
		require.Len(t, singleGot, 1)
		singleGot[0].TokenIds[0].Start = sdkmath.NewUint(42)
		require.Equal(t, sdkmath.NewUint(5), opts.TokenIdsOverride[0].Start)
	})
}

func TestValidateCollectionApprovals_AltTimeChecksNilTimezoneInit(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
	approvals := baseCollectionApproval(&types.ApprovalCriteria{
		AltTimeChecks: &types.AltTimeChecks{
			OfflineHours: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
			// TimezoneOffsetMinutes intentionally nil
		},
	})

	require.NoError(t, types.ValidateCollectionApprovals(ctx, approvals, true))
	require.False(t, approvals[0].ApprovalCriteria.AltTimeChecks.TimezoneOffsetMinutes.IsNil())
	require.True(t, approvals[0].ApprovalCriteria.AltTimeChecks.TimezoneOffsetMinutes.IsZero())
}

func TestValidateCollectionApprovals_ResetTimeIntervalsAndOverrideFromGuardrail(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
	recipient := sdk.AccAddress("recipient1----------").String()
	validCoins := []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(100)}}

	t.Run("overrideFromWithApproverAddress rejected when only ResetTimeIntervals is set", func(t *testing.T) {
		approvals := baseCollectionApproval(&types.ApprovalCriteria{
			CoinTransfers: []*types.CoinTransfer{
				{
					To:                              recipient,
					Coins:                           validCoins,
					OverrideFromWithApproverAddress: true,
				},
			},
			MaxNumTransfers: &types.MaxNumTransfers{
				AmountTrackerId: "tracker-1",
				ResetTimeIntervals: &types.ResetTimeIntervals{
					StartTime:      sdkmath.NewUint(1000),
					IntervalLength: sdkmath.NewUint(60_000),
				},
			},
		})
		err := types.ValidateCollectionApprovals(ctx, approvals, true)
		require.Error(t, err)
		require.Contains(t, err.Error(), "overrideFromWithApproverAddress")
	})

	t.Run("overrideFromWithApproverAddress allowed when a MaxNumTransfers limit is positive", func(t *testing.T) {
		limitCases := []struct {
			name string
			mnt  *types.MaxNumTransfers
		}{
			{
				name: "overall",
				mnt:  &types.MaxNumTransfers{OverallMaxNumTransfers: sdkmath.OneUint(), AmountTrackerId: "t1"},
			},
			{
				name: "perTo",
				mnt:  &types.MaxNumTransfers{PerToAddressMaxNumTransfers: sdkmath.OneUint(), AmountTrackerId: "t2"},
			},
			{
				name: "perFrom",
				mnt:  &types.MaxNumTransfers{PerFromAddressMaxNumTransfers: sdkmath.OneUint(), AmountTrackerId: "t3"},
			},
			{
				name: "perInitiatedBy",
				mnt:  &types.MaxNumTransfers{PerInitiatedByAddressMaxNumTransfers: sdkmath.OneUint(), AmountTrackerId: "t4"},
			},
		}
		for _, tc := range limitCases {
			t.Run(tc.name, func(t *testing.T) {
				approvals := baseCollectionApproval(&types.ApprovalCriteria{
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              recipient,
							Coins:                           validCoins,
							OverrideFromWithApproverAddress: true,
						},
					},
					MaxNumTransfers: tc.mnt,
				})
				require.NoError(t, types.ValidateCollectionApprovals(ctx, approvals, true))
			})
		}
	})

	t.Run("half-configured ResetTimeIntervals rejected on ApprovalAmounts and MaxNumTransfers", func(t *testing.T) {
		halfIntervals := []*types.ResetTimeIntervals{
			{StartTime: sdkmath.NewUint(1000), IntervalLength: sdkmath.ZeroUint()},
			{StartTime: sdkmath.ZeroUint(), IntervalLength: sdkmath.NewUint(1000)},
			{StartTime: sdkmath.NewUint(1000)},
			{IntervalLength: sdkmath.NewUint(1000)},
		}

		for _, rti := range halfIntervals {
			aaApprovals := baseCollectionApproval(&types.ApprovalCriteria{
				ApprovalAmounts: &types.ApprovalAmounts{
					OverallApprovalAmount: sdkmath.NewUint(10),
					AmountTrackerId:       "aa-tracker",
					ResetTimeIntervals:    rti,
				},
			})
			require.Error(t, types.ValidateCollectionApprovals(ctx, aaApprovals, false))

			mntApprovals := baseCollectionApproval(&types.ApprovalCriteria{
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(10),
					AmountTrackerId:        "mnt-tracker",
					ResetTimeIntervals:     rti,
				},
			})
			require.Error(t, types.ValidateCollectionApprovals(ctx, mntApprovals, false))
		}

		// Both fields set is valid.
		validBoth := baseCollectionApproval(&types.ApprovalCriteria{
			ApprovalAmounts: &types.ApprovalAmounts{
				OverallApprovalAmount: sdkmath.NewUint(10),
				AmountTrackerId:       "aa-tracker",
				ResetTimeIntervals: &types.ResetTimeIntervals{
					StartTime:      sdkmath.NewUint(1000),
					IntervalLength: sdkmath.NewUint(5000),
				},
			},
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(10),
				AmountTrackerId:        "mnt-tracker",
				ResetTimeIntervals: &types.ResetTimeIntervals{
					StartTime:      sdkmath.NewUint(1000),
					IntervalLength: sdkmath.NewUint(5000),
				},
			},
		})
		require.NoError(t, types.ValidateCollectionApprovals(ctx, validBoth, true))
	})
}

func TestValidateCollectionApprovals_CoinTransferCoinsAndUserApprovalSettings(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
	validAddr := sdk.AccAddress("payout1-------------").String()

	t.Run("reject empty CoinTransfer.Coins", func(t *testing.T) {
		approvals := baseCollectionApproval(&types.ApprovalCriteria{
			CoinTransfers: []*types.CoinTransfer{
				{
					To:    validAddr,
					Coins: []*sdk.Coin{},
				},
			},
		})
		err := types.ValidateCollectionApprovals(ctx, approvals, true)
		require.Error(t, err)
		require.Contains(t, err.Error(), "coins cannot be empty")
	})

	t.Run("UserRoyalties percentage and payout address validation", func(t *testing.T) {
		// > 10000 rejected
		require.Error(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(10001),
					PayoutAddress: validAddr,
				},
			},
		}), true))

		// > 0 with empty PayoutAddress rejected
		require.Error(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(500),
					PayoutAddress: "",
				},
			},
		}), true))

		// > 0 with reserved "Mint" rejected
		require.Error(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(500),
					PayoutAddress: types.MintAddress,
				},
			},
		}), true))

		// > 0 with non-canonical uppercase bech32 rejected
		require.Error(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(500),
					PayoutAddress: strings.ToUpper(validAddr),
				},
			},
		}), true))

		// == 10000 with valid bech32 accepted
		require.NoError(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(10000),
					PayoutAddress: validAddr,
				},
			},
		}), true))

		// == 0 with empty PayoutAddress accepted
		require.NoError(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.ZeroUint(),
					PayoutAddress: "",
				},
			},
		}), true))
	})

	t.Run("UserApprovalSettings.AllowedDenoms validated with sdk.ValidateDenom", func(t *testing.T) {
		for _, badDenom := range []string{"", "1invalid", "bad denom", "a"} {
			require.Error(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
				UserApprovalSettings: &types.UserApprovalSettings{
					AllowedDenoms: []string{badDenom},
				},
			}), true), "expected invalid denom %q to fail", badDenom)
		}

		require.NoError(t, types.ValidateCollectionApprovals(ctx, baseCollectionApproval(&types.ApprovalCriteria{
			UserApprovalSettings: &types.UserApprovalSettings{
				AllowedDenoms: []string{"ubadge", "uatom"},
			},
		}), true))
	})
}

func TestValidateCollectionApprovals_OwnershipCheckParty(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
	validAddr := sdk.AccAddress("party1--------------").String()

	validParties := []string{"", "initiator", "sender", "recipient", types.MintAddress, validAddr}
	invalidParties := []string{"recpient", "Total", "All", "0x1234567890abcdef1234567890abcdef12345678", strings.ToUpper(validAddr)}

	for _, party := range validParties {
		approvals := baseCollectionApproval(&types.ApprovalCriteria{
			MustOwnTokens: []*types.MustOwnTokens{
				{
					CollectionId:        sdkmath.OneUint(),
					AmountRange:         &types.UintRange{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)},
					OwnershipTimes:      []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}},
					TokenIds:            []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipCheckParty: party,
				},
			},
			DynamicStoreChallenges: []*types.DynamicStoreChallenge{
				{
					StoreId:             sdkmath.OneUint(),
					OwnershipCheckParty: party,
				},
			},
		})
		require.NoError(t, types.ValidateCollectionApprovals(ctx, approvals, true), "expected party %q to be valid", party)
	}

	for _, party := range invalidParties {
		mustOwnApprovals := baseCollectionApproval(&types.ApprovalCriteria{
			MustOwnTokens: []*types.MustOwnTokens{
				{
					CollectionId:        sdkmath.OneUint(),
					AmountRange:         &types.UintRange{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)},
					OwnershipTimes:      []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}},
					TokenIds:            []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipCheckParty: party,
				},
			},
		})
		require.Error(t, types.ValidateCollectionApprovals(ctx, mustOwnApprovals, true), "expected MustOwnTokens party %q to fail", party)

		dynStoreApprovals := baseCollectionApproval(&types.ApprovalCriteria{
			DynamicStoreChallenges: []*types.DynamicStoreChallenge{
				{
					StoreId:             sdkmath.OneUint(),
					OwnershipCheckParty: party,
				},
			},
		})
		require.Error(t, types.ValidateCollectionApprovals(ctx, dynStoreApprovals, true), "expected DynamicStoreChallenge party %q to fail", party)
	}
}
