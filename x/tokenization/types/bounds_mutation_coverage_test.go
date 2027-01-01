package types

import (
	"math"
	"math/big"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

func testFullRange() []*UintRange {
	return []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
}

func testTokenOne() []*UintRange {
	return []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
}

func testTokenTwo() []*UintRange {
	return []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}
}

func testZeroBurnAddress(t *testing.T) string {
	t.Helper()
	prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	if prefix == "" {
		prefix = "bb"
	}
	addr, err := bech32.ConvertAndEncode(prefix, make([]byte, 20))
	require.NoError(t, err)
	return addr
}

func testFrozenPermissions() *CollectionPermissions {
	frozenAction := []*ActionPermission{{
		PermanentlyPermittedTimes: []*UintRange{},
		PermanentlyForbiddenTimes: testFullRange(),
	}}
	frozenTokenIds := []*TokenIdsActionPermission{{
		TokenIds:                  testFullRange(),
		PermanentlyPermittedTimes: []*UintRange{},
		PermanentlyForbiddenTimes: testFullRange(),
	}}
	return &CollectionPermissions{
		CanDeleteCollection:              frozenAction,
		CanArchiveCollection:             frozenAction,
		CanUpdateStandards:               frozenAction,
		CanUpdateCustomData:              frozenAction,
		CanUpdateManager:                 frozenAction,
		CanUpdateCollectionMetadata:      frozenAction,
		CanUpdateValidTokenIds:           frozenTokenIds,
		CanUpdateTokenMetadata:           frozenTokenIds,
		CanAddMoreAliasPaths:             frozenAction,
		CanAddMoreCosmosCoinWrapperPaths: frozenAction,
		CanUpdateCollectionApprovals: []*CollectionApprovalPermission{{
			FromListId:                "All",
			ToListId:                  "All",
			InitiatedByListId:         "All",
			ApprovalId:                "All",
			TransferTimes:             testFullRange(),
			TokenIds:                  testFullRange(),
			OwnershipTimes:            testFullRange(),
			PermanentlyPermittedTimes: []*UintRange{},
			PermanentlyForbiddenTimes: testFullRange(),
		}},
	}
}

func testHasViolation(vs []StandardViolation, code string) bool {
	for _, v := range vs {
		if v.Code == code {
			return true
		}
	}
	return false
}

func TestRangesCoverFullTime_MultiSegmentBoundaries(t *testing.T) {
	maxU64 := sdkmath.NewUint(math.MaxUint64)
	maxMinus1 := sdkmath.NewUint(math.MaxUint64 - 1)

	tests := []struct {
		name   string
		ranges []*UintRange
		want   bool
	}{
		{
			name:   "empty",
			ranges: nil,
			want:   false,
		},
		{
			name:   "single full range",
			ranges: testFullRange(),
			want:   true,
		},
		{
			name: "adjacent three segments cover full time",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)},
				{Start: sdkmath.NewUint(101), End: sdkmath.NewUint(500)},
				{Start: sdkmath.NewUint(501), End: maxU64},
			},
			want: true,
		},
		{
			name: "unsorted adjacent segments cover full time",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(501), End: maxU64},
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)},
				{Start: sdkmath.NewUint(101), End: sdkmath.NewUint(500)},
			},
			want: true,
		},
		{
			name: "nested and overlapping segments cover full time",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(500)},
				{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(200)},
				{Start: sdkmath.NewUint(400), End: maxU64},
			},
			want: true,
		},
		{
			name: "gap of 1 unit rejected",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)},
				{Start: sdkmath.NewUint(102), End: maxU64},
			},
			want: false,
		},
		{
			name: "missing start unit 1 rejected",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(2), End: maxU64},
			},
			want: false,
		},
		{
			name: "missing final unit MaxUint64 rejected",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(1), End: maxMinus1},
			},
			want: false,
		},
		{
			name: "segment starting at 0 clamped cleanly to 1",
			ranges: []*UintRange{
				{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(50)},
				{Start: sdkmath.NewUint(51), End: maxU64},
			},
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, rangesCoverFullTime(tc.ranges))
		})
	}
}

func TestSafeMulBoundedToUint64_Boundaries(t *testing.T) {
	maxU64 := sdkmath.NewUint(math.MaxUint64)
	// math.MaxUint64 = 18446744073709551615 = 3 * 6148914691236517205
	exactThird := sdkmath.NewUint(6148914691236517205)
	overThird := sdkmath.NewUint(6148914691236517206)
	halfFloor := sdkmath.NewUint(math.MaxUint64 / 2)
	overMax := sdkmath.NewUintFromBigInt(new(big.Int).Add(maxU64.BigInt(), big.NewInt(1)))

	// Exact MaxUint64 boundaries
	got, err := SafeMulBoundedToUint64(maxU64, sdkmath.NewUint(1))
	require.NoError(t, err)
	require.Equal(t, maxU64, got)

	got, err = SafeMulBoundedToUint64(exactThird, sdkmath.NewUint(3))
	require.NoError(t, err)
	require.Equal(t, maxU64, got)

	got, err = SafeMulBoundedToUint64(halfFloor, sdkmath.NewUint(2))
	require.NoError(t, err)
	require.Equal(t, sdkmath.NewUint(math.MaxUint64-1), got)

	// Overflow by 1 unit past exact boundary
	_, err = SafeMulBoundedToUint64(overThird, sdkmath.NewUint(3))
	require.ErrorIs(t, err, ErrOverflow)

	_, err = SafeMulBoundedToUint64(halfFloor.AddUint64(1), sdkmath.NewUint(2))
	require.ErrorIs(t, err, ErrOverflow)

	_, err = SafeMulBoundedToUint64(maxU64, sdkmath.NewUint(2))
	require.ErrorIs(t, err, ErrOverflow)

	// Zero multiplier b == 0 and a == 0
	got, err = SafeMulBoundedToUint64(maxU64, sdkmath.NewUint(0))
	require.NoError(t, err)
	require.True(t, got.IsZero())

	got, err = SafeMulBoundedToUint64(overMax, sdkmath.NewUint(0))
	require.NoError(t, err)
	require.True(t, got.IsZero())

	got, err = SafeMulBoundedToUint64(sdkmath.NewUint(0), maxU64)
	require.NoError(t, err)
	require.True(t, got.IsZero())
}

func TestSafeSubtract_Boundaries(t *testing.T) {
	maxU64 := sdkmath.NewUint(math.MaxUint64)

	// Exact x - x == 0
	for _, x := range []sdkmath.Uint{sdkmath.NewUint(0), sdkmath.NewUint(1), sdkmath.NewUint(42), maxU64} {
		got, err := SafeSubtract(x, x)
		require.NoError(t, err)
		require.True(t, got.IsZero())
	}

	got, err := SafeSubtract(sdkmath.NewUint(10), sdkmath.NewUint(3))
	require.NoError(t, err)
	require.Equal(t, sdkmath.NewUint(7), got)

	// Underflow by 1
	_, err = SafeSubtract(sdkmath.NewUint(0), sdkmath.NewUint(1))
	require.ErrorIs(t, err, ErrUnderflow)

	_, err = SafeSubtract(sdkmath.NewUint(41), sdkmath.NewUint(42))
	require.ErrorIs(t, err, ErrUnderflow)

	_, err = SafeSubtract(sdkmath.NewUint(math.MaxUint64-1), maxU64)
	require.ErrorIs(t, err, ErrUnderflow)
}

func TestIncrementBalances_RecurringChargePeriodBoundaries(t *testing.T) {
	baseInc := func(chargePeriod uint64) *IncrementedBalances {
		return &IncrementedBalances{
			StartBalances: []*Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       testTokenOne(),
				OwnershipTimes: testFullRange(),
			}},
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			RecurringOwnershipTimes: &RecurringOwnershipTimes{
				StartTime:          sdkmath.NewUint(1000),
				IntervalLength:     sdkmath.NewUint(500),
				ChargePeriodLength: sdkmath.NewUint(chargePeriod),
			},
		}
	}

	// First charge window for chargePeriod=100 is [900, 999]; second is [1400, 1499].
	tests := []struct {
		name         string
		nowMillis    int64
		chargePeriod uint64
		expectErr    bool
		wantStart    uint64
		wantEnd      uint64
	}{
		{name: "before first charge period (899)", nowMillis: 899, chargePeriod: 100, expectErr: true},
		{name: "at first charge period start (900)", nowMillis: 900, chargePeriod: 100, wantStart: 1000, wantEnd: 1499},
		{name: "at first charge period end (999)", nowMillis: 999, chargePeriod: 100, wantStart: 1000, wantEnd: 1499},
		{name: "exact now == startTime outside narrow charge period (1000)", nowMillis: 1000, chargePeriod: 100, expectErr: true},
		{name: "exact now == startTime with full-interval charge period charges next interval", nowMillis: 1000, chargePeriod: 500, wantStart: 1500, wantEnd: 1999},
		{name: "before second charge period (1399)", nowMillis: 1399, chargePeriod: 100, expectErr: true},
		{name: "at second charge period start (1400)", nowMillis: 1400, chargePeriod: 100, wantStart: 1500, wantEnd: 1999},
		{name: "at second charge period end (1499)", nowMillis: 1499, chargePeriod: 100, wantStart: 1500, wantEnd: 1999},
		{name: "at next interval start outside charge period (1500)", nowMillis: 1500, chargePeriod: 100, expectErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(tc.nowMillis))
			res, err := IncrementBalances(ctx, baseInc(tc.chargePeriod), sdkmath.ZeroUint(), nil, nil)
			if tc.expectErr {
				require.ErrorIs(t, err, ErrOutsideChargePeriod)
				return
			}
			require.NoError(t, err)
			require.Len(t, res, 1)
			require.Len(t, res[0].OwnershipTimes, 1)
			require.Equal(t, sdkmath.NewUint(tc.wantStart), res[0].OwnershipTimes[0].Start)
			require.Equal(t, sdkmath.NewUint(tc.wantEnd), res[0].OwnershipTimes[0].End)
		})
	}
}

func TestSetBalances_CompareSlicesStructuralEquality(t *testing.T) {
	b1 := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
		OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
	}
	b2 := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
		OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(11), End: sdkmath.NewUint(20)}},
	}
	merged, err := SetBalances([]*Balance{b1, b2}, nil)
	require.NoError(t, err)
	require.Len(t, merged, 1)
	require.Equal(t, sdkmath.NewUint(1), merged[0].OwnershipTimes[0].Start)
	require.Equal(t, sdkmath.NewUint(20), merged[0].OwnershipTimes[0].End)

	// Equal OwnershipTimes, adjacent TokenIds
	b3 := &Balance{
		Amount:         sdkmath.NewUint(5),
		TokenIds:       []*UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(4)}},
		OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
	}
	merged, err = SetBalances([]*Balance{b3}, merged)
	require.NoError(t, err)
	require.Len(t, merged, 1)
	require.Equal(t, sdkmath.NewUint(1), merged[0].TokenIds[0].Start)
	require.Equal(t, sdkmath.NewUint(4), merged[0].TokenIds[0].End)
}

func TestVerifyStandard_BountyAndCrowdfundNonConformingEscrowApprovals(t *testing.T) {
	payout := sdk.NewInt64Coin("ubadge", 1000)
	burnAddr := testZeroBurnAddress(t)

	// Valid Bounty baseline
	makeValidBounty := func() *TokenCollection {
		return &TokenCollection{
			ValidTokenIds:         testTokenOne(),
			Invariants:            &CollectionInvariants{MaxSupplyPerId: sdkmath.NewUint(1), NoCustomOwnershipTimes: true},
			CollectionPermissions: testFrozenPermissions(),
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "fulfill",
					FromListId:        MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "judgeList",
					TransferTimes:     testFullRange(),
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)},
						CoinTransfers: []*CoinTransfer{{
							To:                              "bb1winner",
							Coins:                           []*sdk.Coin{&payout},
							OverrideFromWithApproverAddress: true,
						}},
					},
				},
				{
					ApprovalId:        "refund",
					FromListId:        MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "sponsorList",
					TransferTimes:     testFullRange(),
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)},
						CoinTransfers: []*CoinTransfer{{
							To:                              "bb1sponsor",
							Coins:                           []*sdk.Coin{&payout},
							OverrideFromWithApproverAddress: true,
						}},
					},
				},
			},
		}
	}

	require.Empty(t, VerifyStandard(makeValidBounty(), StandardBounty))

	// Bounty with extra post-mint escrow-funded approval must fail
	bountyPostMintEscrow := makeValidBounty()
	bountyPostMintEscrow.CollectionApprovals = append(bountyPostMintEscrow.CollectionApprovals, &CollectionApproval{
		ApprovalId:        "extra-post-mint-escrow",
		FromListId:        "!Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     testFullRange(),
		TokenIds:          testTokenOne(),
		OwnershipTimes:    testFullRange(),
		ApprovalCriteria: &ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:                              "bb1extra",
				Coins:                           []*sdk.Coin{&payout},
				OverrideFromWithApproverAddress: true,
			}},
		},
	})
	v := VerifyStandard(bountyPostMintEscrow, StandardBounty)
	require.True(t, testHasViolation(v, "BOUNTY_NONCONFORMING_ESCROW_APPROVAL"))

	// Bounty with extra unbounded Mint escrow-funded approval must fail
	bountyUnboundedEscrow := makeValidBounty()
	bountyUnboundedEscrow.CollectionApprovals = append(bountyUnboundedEscrow.CollectionApprovals, &CollectionApproval{
		ApprovalId:        "extra-unbounded-mint-escrow",
		FromListId:        MintAddress,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "bb1extra",
		TransferTimes:     testFullRange(),
		TokenIds:          testTokenOne(),
		OwnershipTimes:    testFullRange(),
		ApprovalCriteria: &ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			CoinTransfers: []*CoinTransfer{{
				To:                              "bb1extra",
				Coins:                           []*sdk.Coin{&payout},
				OverrideFromWithApproverAddress: true,
			}},
		},
	})
	v = VerifyStandard(bountyUnboundedEscrow, StandardBounty)
	require.True(t, testHasViolation(v, "BOUNTY_NONCONFORMING_ESCROW_APPROVAL"))

	// Valid Crowdfund baseline
	makeValidCrowdfund := func() *TokenCollection {
		return &TokenCollection{
			ValidTokenIds:         testTokenTwo(),
			CollectionPermissions: testFrozenPermissions(),
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "deposit-refund",
					FromListId:        MintAddress,
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5000)}},
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						CoinTransfers:                  []*CoinTransfer{{To: MintAddress, Coins: []*sdk.Coin{&payout}}},
					},
				},
				{
					ApprovalId:        "deposit-progress",
					FromListId:        MintAddress,
					ToListId:          "bb1crowdfunder",
					InitiatedByListId: "All",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5000)}},
					TokenIds:          []*UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria:  &ApprovalCriteria{OverridesFromOutgoingApprovals: true},
				},
				{
					ApprovalId:        "success",
					FromListId:        MintAddress,
					ToListId:          burnAddr,
					InitiatedByListId: "bb1crowdfunder",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(5001), End: sdkmath.NewUint(math.MaxUint64)}},
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						CoinTransfers: []*CoinTransfer{{
							Coins:                           []*sdk.Coin{&payout},
							OverrideFromWithApproverAddress: true,
							OverrideToWithInitiator:         true,
						}},
					},
				},
				{
					ApprovalId:        "refund",
					FromListId:        "!Mint",
					ToListId:          burnAddr,
					InitiatedByListId: "All",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(5001), End: sdkmath.NewUint(math.MaxUint64)}},
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						CoinTransfers: []*CoinTransfer{{
							Coins:                           []*sdk.Coin{&payout},
							OverrideFromWithApproverAddress: true,
							OverrideToWithInitiator:         true,
						}},
					},
				},
			},
		}
	}

	require.Empty(t, VerifyStandard(makeValidCrowdfund(), StandardCrowdfund))

	// Crowdfund with extra post-mint non-burn escrow-funded approval must fail
	cfNonBurnEscrow := makeValidCrowdfund()
	cfNonBurnEscrow.CollectionApprovals = append(cfNonBurnEscrow.CollectionApprovals, &CollectionApproval{
		ApprovalId:        "non-burn-escrow",
		FromListId:        "!Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(5001), End: sdkmath.NewUint(math.MaxUint64)}},
		TokenIds:          testTokenOne(),
		OwnershipTimes:    testFullRange(),
		ApprovalCriteria: &ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				Coins:                           []*sdk.Coin{&payout},
				OverrideFromWithApproverAddress: true,
				OverrideToWithInitiator:         true,
			}},
		},
	})
	v = VerifyStandard(cfNonBurnEscrow, StandardCrowdfund)
	require.True(t, testHasViolation(v, "CROWDFUND_NONCONFORMING_ESCROW_APPROVAL"))

	// Crowdfund with escrow payout overlapping the contribution window must fail
	cfEarlyEscrow := makeValidCrowdfund()
	cfEarlyEscrow.CollectionApprovals[3].TransferTimes = []*UintRange{{Start: sdkmath.NewUint(5000), End: sdkmath.NewUint(math.MaxUint64)}}
	v = VerifyStandard(cfEarlyEscrow, StandardCrowdfund)
	require.True(t, testHasViolation(v, "CROWDFUND_NONCONFORMING_ESCROW_APPROVAL"))

	// Crowdfund with Mint escrow payout using wildcard initiator must fail
	cfWildcardMintEscrow := makeValidCrowdfund()
	cfWildcardMintEscrow.CollectionApprovals[2].InitiatedByListId = "All"
	v = VerifyStandard(cfWildcardMintEscrow, StandardCrowdfund)
	require.True(t, testHasViolation(v, "CROWDFUND_NONCONFORMING_ESCROW_APPROVAL"))
}

func TestVerifyStandards_NegativeBranchesMutationCoverage(t *testing.T) {
	burnAddr := testZeroBurnAddress(t)
	coinA := sdk.NewInt64Coin("ubadge", 100)
	coinB := sdk.NewInt64Coin("uatom", 50)
	resetInterval := &ResetTimeIntervals{
		StartTime:      sdkmath.NewUint(1),
		IntervalLength: sdkmath.NewUint(60000),
	}

	// --- PaymentRequest (v1) negative branches ---
	makeValidPaymentReqV1 := func() *TokenCollection {
		return &TokenCollection{
			ValidTokenIds:         testTokenOne(),
			Invariants:            &CollectionInvariants{MaxSupplyPerId: sdkmath.NewUint(1), NoCustomOwnershipTimes: true},
			CollectionPermissions: testFrozenPermissions(),
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "pay",
					FromListId:        MintAddress,
					ToListId:          burnAddr,
					InitiatedByListId: "bb1payer",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(9000)}},
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)},
						CoinTransfers:                  []*CoinTransfer{{To: "bb1payee", Coins: []*sdk.Coin{&coinA}}},
					},
				},
				{
					ApprovalId:        "deny",
					FromListId:        MintAddress,
					ToListId:          burnAddr,
					InitiatedByListId: "bb1payer",
					TransferTimes:     []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(9000)}},
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)},
					},
				},
			},
		}
	}
	require.Empty(t, VerifyStandard(makeValidPaymentReqV1(), StandardPaymentRequest))

	t.Run("PaymentRequestV1_negative_branches", func(t *testing.T) {
		c := makeValidPaymentReqV1()
		c.IsArchived = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_ARCHIVED"))

		c = makeValidPaymentReqV1()
		c.CollectionApprovals[0].ApprovalCriteria.VotingChallenges = []*VotingChallenge{{ProposalId: "p1"}}
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_HAS_VOTING_CHALLENGES"))

		c = makeValidPaymentReqV1()
		c.CollectionApprovals[1].InitiatedByListId = "bb1otherpayer"
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_MISMATCHED_PAYER"))

		c = makeValidPaymentReqV1()
		c.CollectionApprovals[1].TransferTimes = []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(9999)}}
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_MISMATCHED_EXPIRATION"))

		c = makeValidPaymentReqV1()
		c.CollectionApprovals[0].ApprovalCriteria.MaxNumTransfers.ResetTimeIntervals = resetInterval
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_RESETTING_MAX_TRANSFERS"))

		c = makeValidPaymentReqV1()
		c.CollectionApprovals[0].ApprovalCriteria.CoinTransfers[0].To = "bb1payer"
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_SELF_PAYMENT"))

		c = makeValidPaymentReqV1()
		c.Invariants.NoCustomOwnershipTimes = false
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequest), "PAYMENT_REQUEST_V1_MISSING_MUTUAL_EXCLUSION"))
	})

	// --- PaymentRequestV2 negative branches ---
	makeValidPaymentReqV2 := func() *TokenCollection {
		return &TokenCollection{
			ValidTokenIds:         testTokenOne(),
			CollectionPermissions: testFrozenPermissions(),
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "pay-v2",
					FromListId:        MintAddress,
					ToListId:          burnAddr,
					InitiatedByListId: "All",
					TransferTimes:     testFullRange(),
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: sdkmath.NewUint(1)},
						CoinTransfers:                  []*CoinTransfer{{To: "bb1payee", Coins: []*sdk.Coin{&coinA}}},
					},
				},
			},
		}
	}
	require.Empty(t, VerifyStandard(makeValidPaymentReqV2(), StandardPaymentRequestV2))

	t.Run("PaymentRequestV2_negative_branches", func(t *testing.T) {
		c := makeValidPaymentReqV2()
		c.IsArchived = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequestV2), "PAYMENT_REQUEST_ARCHIVED"))

		c = makeValidPaymentReqV2()
		c.CollectionApprovals[0].ApprovalCriteria.MaxNumTransfers.ResetTimeIntervals = resetInterval
		vs := VerifyStandard(c, StandardPaymentRequestV2)
		require.True(t, testHasViolation(vs, "PAYMENT_REQUEST_RESETTING_CAP"))
		require.True(t, testHasViolation(vs, "PAYMENT_REQUEST_UNBOUNDED_PAYMENT"))

		c = makeValidPaymentReqV2()
		c.CollectionApprovals[0].ApprovalCriteria.MaxNumTransfers = nil
		c.CollectionApprovals[0].ApprovalCriteria.ApprovalAmounts = &ApprovalAmounts{
			OverallApprovalAmount: sdkmath.NewUint(10),
			ResetTimeIntervals:    resetInterval,
		}
		vs = VerifyStandard(c, StandardPaymentRequestV2)
		require.True(t, testHasViolation(vs, "PAYMENT_REQUEST_RESETTING_CAP"))
		require.True(t, testHasViolation(vs, "PAYMENT_REQUEST_UNBOUNDED_PAYMENT"))

		c = makeValidPaymentReqV2()
		c.CollectionApprovals[0].ApprovalCriteria.CoinTransfers[0].OverrideToWithInitiator = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequestV2), "PAYMENT_REQUEST_ESCROW_COIN_TRANSFER"))

		c = makeValidPaymentReqV2()
		c.AliasPaths = []*AliasPath{{Denom: "alias1"}}
		require.True(t, testHasViolation(VerifyStandard(c, StandardPaymentRequestV2), "PAYMENT_REQUEST_HAS_CONVERSION_PATHS"))
	})

	// --- Subscriptions negative branches ---
	makeValidSubscription := func() *TokenCollection {
		return &TokenCollection{
			ValidTokenIds: testTokenOne(),
			Invariants:    &CollectionInvariants{NoCustomOwnershipTimes: false},
			CollectionApprovals: []*CollectionApproval{
				{
					ApprovalId:        "sub-faucet",
					FromListId:        MintAddress,
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     testFullRange(),
					TokenIds:          testTokenOne(),
					OwnershipTimes:    testFullRange(),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						CoinTransfers:                  []*CoinTransfer{{To: "bb1merchant", Coins: []*sdk.Coin{&coinA}}},
						PredeterminedBalances: &PredeterminedBalances{
							IncrementedBalances: &IncrementedBalances{
								StartBalances: []*Balance{{
									Amount:         sdkmath.NewUint(1),
									TokenIds:       testTokenOne(),
									OwnershipTimes: testFullRange(),
								}},
								DurationFromTimestamp:  sdkmath.NewUint(86400000),
								AllowOverrideTimestamp: true,
							},
						},
					},
				},
			},
		}
	}
	require.Empty(t, VerifyStandard(makeValidSubscription(), StandardSubscriptions))

	t.Run("Subscriptions_negative_branches", func(t *testing.T) {
		// Multi-denom coinTransfers
		c := makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.CoinTransfers = []*CoinTransfer{
			{To: "bb1merchant", Coins: []*sdk.Coin{&coinA, &coinB}},
		}
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_INVALID_COIN_TRANSFERS"))

		// AllowAmountScaling enabled without maxScalingMultiplier
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_INVALID_AMOUNT_SCALING"))

		// AllowAmountScaling enabled with durationFromTimestamp > 0 and maxScalingMultiplier > 0 is valid (multi-seat)
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling = true
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.MaxScalingMultiplier = sdkmath.NewUint(50)
		require.Empty(t, VerifyStandard(c, StandardSubscriptions))

		// AllowAmountScaling enabled with recurringOwnershipTimes (no duration) is invalid
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.DurationFromTimestamp = sdkmath.ZeroUint()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowOverrideTimestamp = false
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.RecurringOwnershipTimes = &RecurringOwnershipTimes{
			StartTime:      sdkmath.NewUint(1000),
			IntervalLength: sdkmath.NewUint(500),
		}
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowAmountScaling = true
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.MaxScalingMultiplier = sdkmath.NewUint(50)
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_INVALID_AMOUNT_SCALING"))

		// Conflicting time methods (DurationFromTimestamp + RecurringOwnershipTimes)
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.RecurringOwnershipTimes = &RecurringOwnershipTimes{
			StartTime:      sdkmath.NewUint(1000),
			IntervalLength: sdkmath.NewUint(500),
		}
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_CONFLICTING_TIME_METHODS"))

		// DurationFromTimestamp without AllowOverrideTimestamp
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.AllowOverrideTimestamp = false
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_MISSING_ALLOW_OVERRIDE_TIMESTAMP"))

		// Non-zero IncrementTokenIdsBy
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.IncrementTokenIdsBy = sdkmath.NewUint(1)
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_NONZERO_INCREMENTS"))

		// Invalid criteria flags (OverridesToIncomingApprovals / MerkleChallenges)
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.OverridesToIncomingApprovals = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_INVALID_CRITERIA"))

		// StartBalances amount != 1
		c = makeValidSubscription()
		c.CollectionApprovals[0].ApprovalCriteria.PredeterminedBalances.IncrementedBalances.StartBalances[0].Amount = sdkmath.NewUint(2)
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_INVALID_START_BALANCES"))

		// NoCustomOwnershipTimes enabled
		c = makeValidSubscription()
		c.Invariants.NoCustomOwnershipTimes = true
		require.True(t, testHasViolation(VerifyStandard(c, StandardSubscriptions), "SUBSCRIPTION_CUSTOM_OWNERSHIP_TIMES_DISABLED"))
	})
}
