package types

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func w18AccAddr(seed byte) string {
	bz := make([]byte, 20)
	for i := range bz {
		bz[i] = seed + byte(i)
	}
	return sdk.AccAddress(bz).String()
}

func w18FullRange() []*UintRange {
	return []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
}

func w18TokenOneRange() []*UintRange {
	return []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
}

func makeValidBountyCollection(rng *rand.Rand) *TokenCollection {
	payout := sdk.NewCoin("ubadge", sdkmath.NewInt(int64(rng.Intn(1_000_000)+1)))
	recipient := w18AccAddr(1)
	submitter := w18AccAddr(2)
	arbiter := w18AccAddr(3)

	frozenPerm := []*ActionPermission{{
		PermanentlyForbiddenTimes: w18FullRange(),
	}}
	frozenTokenPerm := []*TokenIdsActionPermission{{
		TokenIds:                  w18FullRange(),
		PermanentlyForbiddenTimes: w18FullRange(),
	}}
	frozenApprovalsPerm := []*CollectionApprovalPermission{{
		FromListId:                "All",
		ToListId:                  "All",
		InitiatedByListId:         "All",
		ApprovalId:                "All",
		TransferTimes:             w18FullRange(),
		TokenIds:                  w18FullRange(),
		OwnershipTimes:            w18FullRange(),
		PermanentlyForbiddenTimes: w18FullRange(),
	}}

	numOutcomes := 2 + rng.Intn(3) // 2..4 outcomes
	approvals := make([]*CollectionApproval, 0, numOutcomes)
	for i := 0; i < numOutcomes; i++ {
		toAddr := recipient
		if i > 0 {
			toAddr = submitter
		}
		a := &CollectionApproval{
			ApprovalId:        fmt.Sprintf("outcome-%d", i),
			FromListId:        MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: arbiter,
			TransferTimes:     w18FullRange(),
			TokenIds:          w18TokenOneRange(),
			OwnershipTimes:    w18FullRange(),
			ApprovalCriteria: &ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				MaxNumTransfers: &MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(1),
					AmountTrackerId:        fmt.Sprintf("tracker-%d", i),
				},
			},
		}
		if i == 0 || rng.Intn(2) == 0 {
			a.ApprovalCriteria.CoinTransfers = []*CoinTransfer{{
				To:                              toAddr,
				Coins:                           []*sdk.Coin{&payout},
				OverrideFromWithApproverAddress: true,
			}}
		}
		approvals = append(approvals, a)
	}

	return &TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: w18TokenOneRange(),
		IsArchived:    false,
		Invariants: &CollectionInvariants{
			MaxSupplyPerId:         sdkmath.NewUint(1),
			NoCustomOwnershipTimes: true,
		},
		CollectionPermissions: &CollectionPermissions{
			CanArchiveCollection:         frozenPerm,
			CanUpdateValidTokenIds:       frozenTokenPerm,
			CanUpdateCollectionApprovals: frozenApprovalsPerm,
		},
		CollectionApprovals: approvals,
	}
}

func hasViolation(vs []StandardViolation, code string) bool {
	for _, v := range vs {
		if v.Code == code {
			return true
		}
	}
	return false
}

// TestVerifyBountyInvariants_Randomized verifies that:
//  1. Valid randomized bounties always verify cleanly regardless of approval ordering.
//  2. Each structural mutation deterministically triggers its expected violation code.
//  3. Combinations of mutations and nil fields never panic.
func TestVerifyBountyInvariants_Randomized(t *testing.T) {
	rng := rand.New(rand.NewSource(180405))

	for i := 0; i < 300; i++ {
		base := makeValidBountyCollection(rng)
		vs := VerifyStandard(base, StandardBounty)
		require.Empty(t, vs, "iter=%d valid bounty should pass: %+v", i, vs)

		// Permutation invariance: shuffling approvals must yield identical verification result.
		shuffled := make([]*CollectionApproval, len(base.CollectionApprovals))
		copy(shuffled, base.CollectionApprovals)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		base.CollectionApprovals = shuffled
		require.Empty(t, VerifyStandard(base, StandardBounty), "iter=%d shuffled valid bounty should pass", i)

		// Apply a deterministic mutation and check expected violation.
		c := makeValidBountyCollection(rng)
		switch i % 12 {
		case 0:
			c.ValidTokenIds = nil
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_NO_VALID_TOKEN_IDS"))
		case 1:
			c.ValidTokenIds = []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}}
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_MISSING_MUTUAL_EXCLUSION"))
		case 2:
			c.Invariants.MaxSupplyPerId = sdkmath.NewUint(2)
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_MISSING_MUTUAL_EXCLUSION"))
		case 3:
			c.Invariants.NoCustomOwnershipTimes = false
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_MISSING_MUTUAL_EXCLUSION"))
		case 4:
			c.CollectionApprovals[0].TokenIds = []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_OUTCOME_INVALID_TOKEN_IDS"))
		case 5:
			c.CollectionApprovals[0].ApprovalCriteria.MaxNumTransfers.ResetTimeIntervals = &ResetTimeIntervals{
				StartTime:      sdkmath.NewUint(1),
				IntervalLength: sdkmath.NewUint(1000),
			}
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_RESETTING_LATCH"))
		case 6:
			// Extra non-conforming Mint-capable wildcard approval
			c.CollectionApprovals = append(c.CollectionApprovals, &CollectionApproval{
				ApprovalId:        "extra-wildcard",
				FromListId:        "!bb1unrelated",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "All",
				TransferTimes:     w18FullRange(),
				TokenIds:          w18TokenOneRange(),
				OwnershipTimes:    w18FullRange(),
				ApprovalCriteria:  &ApprovalCriteria{OverridesFromOutgoingApprovals: true},
			})
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_NONCONFORMING_MINT_APPROVAL"))
		case 7:
			// Escrow payout with OverrideToWithInitiator == true must be rejected
			c.CollectionApprovals[0].ApprovalCriteria.CoinTransfers[0].OverrideToWithInitiator = true
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_NONCONFORMING_ESCROW_APPROVAL"))
		case 8:
			// Unfrozen CanUpdateValidTokenIds
			c.CollectionPermissions.CanUpdateValidTokenIds = nil
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_UNFROZEN_VALID_TOKEN_IDS"))
		case 9:
			// Unfrozen CanArchiveCollection
			c.CollectionPermissions.CanArchiveCollection = nil
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_UNFROZEN_ARCHIVE_PERMISSION"))
		case 10:
			// Unfrozen CanUpdateCollectionApprovals
			c.CollectionPermissions.CanUpdateCollectionApprovals = nil
			require.True(t, hasViolation(VerifyStandard(c, StandardBounty), "BOUNTY_UNFROZEN_APPROVALS"))
		case 11:
			// Archived collection or missing Mint override
			c.IsArchived = true
			c.CollectionApprovals[0].ApprovalCriteria.OverridesFromOutgoingApprovals = false
			got := VerifyStandard(c, StandardBounty)
			require.True(t, hasViolation(got, "BOUNTY_ARCHIVED"))
			require.True(t, hasViolation(got, "BOUNTY_MINT_MISSING_OVERRIDE"))
		}
	}

	// Nil / degenerate inputs must never panic.
	require.NotPanics(t, func() {
		require.NotEmpty(t, VerifyStandard(nil, StandardBounty))
		require.NotEmpty(t, VerifyStandard(&TokenCollection{}, StandardBounty))
		require.NotEmpty(t, VerifyStandard(&TokenCollection{
			CollectionApprovals: []*CollectionApproval{nil, {FromListId: MintAddress}},
		}, StandardBounty))
	})
}

func makeApprovalWithCriteria(criteria *ApprovalCriteria) *CollectionApproval {
	return &CollectionApproval{
		ApprovalId:        "test-approval-1",
		FromListId:        MintAddress,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "All",
		TransferTimes:     w18FullRange(),
		TokenIds:          w18TokenOneRange(),
		OwnershipTimes:    w18FullRange(),
		Version:           sdkmath.NewUint(0),
		ApprovalCriteria:  criteria,
	}
}

// TestCoinTransfersValidationInvariants exercises boundary amounts (nil, zero, negative,
// max 256-bit Int), invalid denoms, empty slices, and escrow/unlimited-transfer guards
// in ValidateCollectionApprovals.
func TestCoinTransfersValidationInvariants(t *testing.T) {
	ctx := sdk.Context{}
	validTo := w18AccAddr(9)
	maxInt256 := sdkmath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))

	invalidDenoms := []string{
		"",
		"a",
		"ab",
		"1bad",
		"bad denom",
		"bad$denom",
		"bad\ndenom",
		"bad\x00denom",
		string(make([]byte, 129)),
	}
	for _, denom := range invalidDenoms {
		a := makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:    validTo,
				Coins: []*sdk.Coin{{Denom: denom, Amount: sdkmath.NewInt(1)}},
			}},
		})
		require.NotPanics(t, func() {
			err := ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false)
			require.Error(t, err, "invalid denom %q must be rejected", denom)
		})
	}

	validDenoms := []string{
		"ubadge",
		"uatom",
		"ibc/F082B65C88E4B6D5EF1DB243CDA1D331D002759E938A0F5CD3FFDC5D53B3E349",
		"factory/bb1test/subdenom",
		"badgeslp:1",
	}
	for _, denom := range validDenoms {
		a := makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:    validTo,
				Coins: []*sdk.Coin{{Denom: denom, Amount: maxInt256}},
			}},
		})
		require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false),
			"valid denom %q with max 256-bit positive amount should pass", denom)
	}

	// Non-positive and nil amounts must always be rejected without panicking.
	badAmounts := []sdkmath.Int{
		{}, // nil
		sdkmath.ZeroInt(),
		sdkmath.NewInt(-1),
		sdkmath.NewInt(-999_999_999),
	}
	for _, amt := range badAmounts {
		a := makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:    validTo,
				Coins: []*sdk.Coin{{Denom: "ubadge", Amount: amt}},
			}},
		})
		require.NotPanics(t, func() {
			err := ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false)
			require.Error(t, err, "non-positive amount %v must be rejected", amt)
		})
	}

	// Nil CoinTransfer, nil Coin, empty slices.
	require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{
		makeApprovalWithCriteria(&ApprovalCriteria{CoinTransfers: []*CoinTransfer{nil}}),
	}, false))
	require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{
		makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{To: validTo, Coins: []*sdk.Coin{nil}}},
		}),
	}, false))
	require.NoError(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{
		makeApprovalWithCriteria(&ApprovalCriteria{CoinTransfers: []*CoinTransfer{}}),
	}, false))
	// OverrideFromWithApproverAddress without bounded MaxNumTransfers must fail.
	require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{
		makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:                              validTo,
				Coins:                           []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(10)}},
				OverrideFromWithApproverAddress: true,
			}},
		}),
	}, false))
}

// TestRecurringOwnershipTimesInvariants_Randomized verifies:
//  1. Complete presence/mutual-exclusion/AllowAmountScaling truth table in ValidateCollectionApprovals.
//  2. Exact charge-window boundary behavior and arithmetic invariants of IncrementBalances
//     across 500 randomized (startTime, intervalLength, chargePeriodLength, now) tuples
//     including uint64 overflow/underflow boundaries.
func TestRecurringOwnershipTimesInvariants_Randomized(t *testing.T) {
	ctx := sdk.Context{}

	// 1. Exhaustive 8-state truth table for (StartTime > 0, IntervalLength > 0, ChargePeriodLength > 0)
	//    crossed with DurationFromTimestamp, IncrementOwnershipTimesBy, and AllowAmountScaling.
	for mask := 0; mask < 8; mask++ {
		st := sdkmath.ZeroUint()
		iv := sdkmath.ZeroUint()
		cp := sdkmath.ZeroUint()
		if mask&1 != 0 {
			st = sdkmath.NewUint(10_000)
		}
		if mask&2 != 0 {
			iv = sdkmath.NewUint(1_000)
		}
		if mask&4 != 0 {
			cp = sdkmath.NewUint(500)
		}

		makeInc := func(dur, incTime uint64, scaling bool) *CollectionApproval {
			return makeApprovalWithCriteria(&ApprovalCriteria{
				PredeterminedBalances: &PredeterminedBalances{
					OrderCalculationMethod: &PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
					IncrementedBalances: &IncrementedBalances{
						StartBalances: []*Balance{{
							Amount:         sdkmath.NewUint(1),
							TokenIds:       w18TokenOneRange(),
							OwnershipTimes: w18FullRange(),
						}},
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.NewUint(incTime),
						DurationFromTimestamp:     sdkmath.NewUint(dur),
						AllowAmountScaling:        scaling,
						RecurringOwnershipTimes: &RecurringOwnershipTimes{
							StartTime:          st,
							IntervalLength:     iv,
							ChargePeriodLength: cp,
						},
					},
				},
			})
		}

		errBase := ValidateCollectionApprovals(ctx, []*CollectionApproval{makeInc(0, 0, false)}, false)
		if mask == 0 || mask == 7 {
			require.NoError(t, errBase, "mask=%03b should be valid when standalone", mask)
		} else {
			require.Error(t, errBase, "partial RecurringOwnershipTimes mask=%03b must be rejected", mask)
		}

		// Whenever ANY field is non-zero (mask != 0), combining with Duration, IncrementOwnershipTimesBy,
		// or AllowAmountScaling must ALWAYS fail.
		if mask != 0 {
			require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{makeInc(500, 0, false)}, false),
				"mask=%03b + DurationFromTimestamp must fail", mask)
			require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{makeInc(0, 500, false)}, false),
				"mask=%03b + IncrementOwnershipTimesBy must fail", mask)
			require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{makeInc(0, 0, true)}, false),
				"mask=%03b + AllowAmountScaling must fail", mask)
		}
	}

	// Nil fields inside RecurringOwnershipTimes must be rejected cleanly.
	for _, rot := range []*RecurringOwnershipTimes{
		{StartTime: sdkmath.Uint{}, IntervalLength: sdkmath.NewUint(10), ChargePeriodLength: sdkmath.NewUint(5)},
		{StartTime: sdkmath.NewUint(100), IntervalLength: sdkmath.Uint{}, ChargePeriodLength: sdkmath.NewUint(5)},
		{StartTime: sdkmath.NewUint(100), IntervalLength: sdkmath.NewUint(10), ChargePeriodLength: sdkmath.Uint{}},
		{StartTime: sdkmath.NewUint(100), IntervalLength: sdkmath.NewUint(10), ChargePeriodLength: sdkmath.NewUint(11)},
	} {
		a := makeApprovalWithCriteria(&ApprovalCriteria{
			PredeterminedBalances: &PredeterminedBalances{
				OrderCalculationMethod: &PredeterminedOrderCalculationMethod{
					UseOverallNumTransfers: true,
				},
				IncrementedBalances: &IncrementedBalances{
					StartBalances: []*Balance{{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       w18TokenOneRange(),
						OwnershipTimes: w18FullRange(),
					}},
					IncrementTokenIdsBy:       sdkmath.ZeroUint(),
					IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
					DurationFromTimestamp:     sdkmath.ZeroUint(),
					RecurringOwnershipTimes:   rot,
				},
			},
		})
		require.Error(t, ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false))
	}

	// 2. Boundary timestamps in IncrementBalances: exact edges around first & subsequent charge periods
	//    plus uint64 overflow/underflow safety.
	checkAt := func(nowMs int64, st, iv, cp uint64) ([]*Balance, error) {
		c := sdk.Context{}.WithBlockTime(time.UnixMilli(nowMs))
		inc := &IncrementedBalances{
			StartBalances: []*Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       w18TokenOneRange(),
				OwnershipTimes: w18FullRange(),
			}},
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			RecurringOwnershipTimes: &RecurringOwnershipTimes{
				StartTime:          sdkmath.NewUint(st),
				IntervalLength:     sdkmath.NewUint(iv),
				ChargePeriodLength: sdkmath.NewUint(cp),
			},
		}
		return IncrementBalances(c, inc, sdkmath.ZeroUint(), nil, nil)
	}

	// First charge window for startTime=10000, interval=5000, chargePeriod=1000 is [9000, 9999].
	_, err := checkAt(8999, 10_000, 5_000, 1_000)
	require.Error(t, err)
	bals, err := checkAt(9000, 10_000, 5_000, 1_000)
	require.NoError(t, err)
	require.Equal(t, uint64(10_000), bals[0].OwnershipTimes[0].Start.Uint64())
	require.Equal(t, uint64(14_999), bals[0].OwnershipTimes[0].End.Uint64())
	bals, err = checkAt(9999, 10_000, 5_000, 1_000)
	require.NoError(t, err)
	require.Equal(t, uint64(10_000), bals[0].OwnershipTimes[0].Start.Uint64())

	// At now == startTime (10000), next period is [15000, 19999], charge window is [14000, 14999].
	_, err = checkAt(10_000, 10_000, 5_000, 1_000)
	require.Error(t, err)
	_, err = checkAt(13_999, 10_000, 5_000, 1_000)
	require.Error(t, err)
	bals, err = checkAt(14_000, 10_000, 5_000, 1_000)
	require.NoError(t, err)
	require.Equal(t, uint64(15_000), bals[0].OwnershipTimes[0].Start.Uint64())
	require.Equal(t, uint64(19_999), bals[0].OwnershipTimes[0].End.Uint64())

	// Underflow guard: chargePeriodLength > startTime when now < startTime -> error, no panic.
	require.NotPanics(t, func() {
		_, err = checkAt(50, 100, 500, 200)
		require.Error(t, err)
	})
	// Overflow guard: startTime near MaxUint64 -> error, no panic.
	require.NotPanics(t, func() {
		_, err = checkAt(math.MaxInt64/2, math.MaxUint64-10, 100, 50)
		require.Error(t, err)
	})

	// 3. Randomized property check across 500 tuples.
	rng := rand.New(rand.NewSource(180406))
	accepted := 0
	for i := 0; i < 500; i++ {
		iv := uint64(rng.Int63n(100_000) + 1)
		cp := uint64(rng.Int63n(int64(iv)) + 1) // 1 <= cp <= iv
		st := cp + uint64(rng.Int63n(1_000_000)+1)
		// Sample now across pre-start, inside charge windows, and outside charge windows.
		var now uint64
		switch i % 4 {
		case 0:
			// Explicitly inside first charge window [st - cp, st)
			now = st - cp + uint64(rng.Int63n(int64(cp)))
		case 1:
			// Explicitly inside k-th charge window
			k := uint64(rng.Int63n(20) + 1)
			nextStart := st + k*iv
			now = nextStart - cp + uint64(rng.Int63n(int64(cp)))
		case 2:
			// Random time near start
			now = uint64(rng.Int63n(int64(st + 5*iv)))
		default:
			// Boundary timestamps
			k := uint64(rng.Int63n(10) + 1)
			now = st + k*iv - cp
			if i%8 == 7 && now > 0 {
				now--
			}
		}

		res, err := checkAt(int64(now), st, iv, cp)
		if err != nil {
			continue
		}
		accepted++
		require.Len(t, res, 1)
		require.Len(t, res[0].OwnershipTimes, 1)
		win := res[0].OwnershipTimes[0]
		winStart := win.Start.Uint64()
		winEnd := win.End.Uint64()

		require.LessOrEqual(t, winStart, winEnd)
		require.Equal(t, iv, winEnd-winStart+1, "iter=%d ownership window length must equal intervalLength", i)
		require.Greater(t, winStart, now, "iter=%d ownership window must start strictly after now", i)
		require.LessOrEqual(t, winStart-now, cp, "iter=%d now must be within chargePeriodLength before winStart", i)
		require.Zero(t, (winStart-st)%iv, "iter=%d winStart must be aligned to startTime + k*intervalLength", i)
	}
	require.Greater(t, accepted, 250)
}

func FuzzVerifyBountyNoPanic(f *testing.F) {
	f.Add("Mint", "AllWithoutMint", uint64(1), uint64(1), uint64(1), true, false)
	f.Add("All", "All", uint64(1), uint64(2), uint64(5), false, true)
	f.Add("", "!Mint", uint64(0), uint64(0), uint64(0), true, true)

	f.Fuzz(func(t *testing.T, fromList, toList string, tokStart, tokEnd, maxTransfers uint64, overrideOut, overrideInit bool) {
		payout := sdk.NewCoin("ubadge", sdkmath.NewInt(100))
		c := &TokenCollection{
			CollectionId:  sdkmath.NewUint(1),
			ValidTokenIds: []*UintRange{{Start: sdkmath.NewUint(tokStart), End: sdkmath.NewUint(tokEnd)}},
			Invariants: &CollectionInvariants{
				MaxSupplyPerId:         sdkmath.NewUint(maxTransfers),
				NoCustomOwnershipTimes: overrideOut,
			},
			CollectionApprovals: []*CollectionApproval{{
				ApprovalId:        "fuzz-approval",
				FromListId:        fromList,
				ToListId:          toList,
				InitiatedByListId: "All",
				TransferTimes:     w18FullRange(),
				TokenIds:          []*UintRange{{Start: sdkmath.NewUint(tokStart), End: sdkmath.NewUint(tokEnd)}},
				OwnershipTimes:    w18FullRange(),
				ApprovalCriteria: &ApprovalCriteria{
					OverridesFromOutgoingApprovals: overrideOut,
					MaxNumTransfers: &MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(maxTransfers),
					},
					CoinTransfers: []*CoinTransfer{{
						To:                              w18AccAddr(5),
						Coins:                           []*sdk.Coin{&payout},
						OverrideFromWithApproverAddress: true,
						OverrideToWithInitiator:         overrideInit,
					}},
				},
			}},
		}
		_ = VerifyStandard(c, StandardBounty)
	})
}

func FuzzCoinTransfersValidation(f *testing.F) {
	f.Add("ubadge", int64(1), false, false)
	f.Add("x", int64(100), false, false)
	f.Add("ubadge", int64(0), false, false)
	f.Add("ubadge", int64(-10), true, true)
	f.Add("bad denom", int64(5), false, true)

	f.Fuzz(func(t *testing.T, denom string, amount int64, overrideFrom, overrideTo bool) {
		ctx := sdk.Context{}
		a := makeApprovalWithCriteria(&ApprovalCriteria{
			CoinTransfers: []*CoinTransfer{{
				To:                              w18AccAddr(7),
				Coins:                           []*sdk.Coin{{Denom: denom, Amount: sdkmath.NewInt(amount)}},
				OverrideFromWithApproverAddress: overrideFrom,
				OverrideToWithInitiator:         overrideTo,
			}},
		})
		err := ValidateCollectionApprovals(ctx, []*CollectionApproval{a}, false)
		if amount <= 0 || sdk.ValidateDenom(denom) != nil || overrideFrom {
			require.Error(t, err)
		}
	})
}

func FuzzRecurringOwnershipTimes(f *testing.F) {
	f.Add(uint64(10_000), uint64(5_000), uint64(1_000), int64(9_500))
	f.Add(uint64(0), uint64(100), uint64(50), int64(10))
	f.Add(uint64(math.MaxUint64), uint64(10), uint64(5), int64(1_000))
	f.Add(uint64(100), uint64(10), uint64(200), int64(50))
	f.Add(uint64(10_000), uint64(5_000), uint64(1_000), int64(math.MinInt64))

	f.Fuzz(func(t *testing.T, startTime, intervalLen, chargePeriod uint64, nowMs int64) {
		nowMs = int64(uint64(nowMs) & math.MaxInt64)
		ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(nowMs))
		inc := &IncrementedBalances{
			StartBalances: []*Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       w18TokenOneRange(),
				OwnershipTimes: w18FullRange(),
			}},
			IncrementTokenIdsBy:       sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
			DurationFromTimestamp:     sdkmath.ZeroUint(),
			RecurringOwnershipTimes: &RecurringOwnershipTimes{
				StartTime:          sdkmath.NewUint(startTime),
				IntervalLength:     sdkmath.NewUint(intervalLen),
				ChargePeriodLength: sdkmath.NewUint(chargePeriod),
			},
		}
		res, err := IncrementBalances(ctx, inc, sdkmath.ZeroUint(), nil, nil)
		if err == nil && intervalLen > 0 {
			require.Len(t, res, 1)
			win := res[0].OwnershipTimes[0]
			require.True(t, win.Start.LTE(win.End))
			require.Equal(t, intervalLen, win.End.Sub(win.Start).Uint64()+1)
			nowU := uint64(nowMs)
			require.True(t, win.Start.GT(sdkmath.NewUint(nowU)))
			require.True(t, win.Start.Sub(sdkmath.NewUint(nowU)).LTE(sdkmath.NewUint(chargePeriod)))
		}
	})
}
