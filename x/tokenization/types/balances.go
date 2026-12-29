package types

import (
	"math/big"
	"math/bits"
	"sort"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func FilterZeroBalances(balances []*Balance) []*Balance {
	newBalances := []*Balance{}
	for _, balance := range balances {
		if balance.Amount.GT(sdkmath.NewUint(0)) {
			newBalances = append(newBalances, balance)
		}
	}

	return newBalances
}

func DoBalancesExceedThreshold(ctx sdk.Context, balances []*Balance, thresholdBalances []*Balance) error {
	thresholdCopy := DeepCopyBalances(thresholdBalances)
	_, err := SubtractBalances(ctx, balances, thresholdCopy) // underflow if exceeds
	return err
}

func AddBalancesAndAssertDoesntExceedThreshold(ctx sdk.Context, currTally []*Balance, toAdd []*Balance, threshold []*Balance) ([]*Balance, error) {
	var err error
	// If we transferAsMuchAsPossible, we need to increment the currTally by all that we can
	// We then need to return the updated toAdd

	currTally, err = AddBalances(ctx, toAdd, currTally)
	if err != nil {
		return []*Balance{}, err
	}

	// Check if we exceed the threshold; will underflow if we do exceed it
	err = DoBalancesExceedThreshold(ctx, currTally, threshold)
	if err != nil {
		return []*Balance{}, errorsmod.Wrapf(err, "curr tally plus added amounts exceeds threshold")
	}

	return currTally, nil
}

func AreBalancesEqual(ctx sdk.Context, expected []*Balance, actual []*Balance, checkZeroBalances bool) bool {
	expected = DeepCopyBalances(expected)
	actual = DeepCopyBalances(actual)

	if !checkZeroBalances {
		expected = FilterZeroBalances(expected)
		actual = FilterZeroBalances(actual)
	}

	actual, err := SubtractBalances(ctx, expected, actual)
	if len(actual) != 0 || err != nil {
		return false
	}

	return true
}

func DeepCopyBalances(balances []*Balance) []*Balance {
	newBalances := []*Balance{}
	for _, approval := range balances {
		balanceToAdd := &Balance{
			Amount: approval.Amount,
		}
		for _, tokenId := range approval.TokenIds {
			balanceToAdd.TokenIds = append(balanceToAdd.TokenIds, &UintRange{
				Start: tokenId.Start,
				End:   tokenId.End,
			})
		}

		for _, time := range approval.OwnershipTimes {
			balanceToAdd.OwnershipTimes = append(balanceToAdd.OwnershipTimes, &UintRange{
				Start: time.Start,
				End:   time.End,
			})
		}

		newBalances = append(newBalances, balanceToAdd)
	}

	return newBalances
}

// We handle the following cases:
// 1) {amount: 1, tokenIds: [1 to 10, 5 to 20]} -> {amount: 1, tokenIds: [1 to 4, 11 to 20]}, {amount: 2: tokenIds: [5 to 10]}
// 2) {amount: 1, tokenIds: [5 to 10]}, {amount: 2: tokenIds: [5 to 10]} -> {amount: 3: tokenIds: [5 to 10]}
func HandleDuplicateTokenIds(ctx sdk.Context, balances []*Balance, canChangeValues bool) ([]*Balance, error) {
	if !canChangeValues {
		return balances, nil
	}

	newBalances := []*Balance{}
	var err error
	newBalances, err = AddBalances(ctx, balances, newBalances)
	if err != nil {
		return []*Balance{}, err
	}

	return newBalances, nil
}

// Updates the balance for a specific ids from what it currently is to newAmount. No add/subtract logic. Just set it.
func UpdateBalance(ctx sdk.Context, newBalance *Balance, balances []*Balance) ([]*Balance, error) {
	// Can maybe optimize this in the future by doing this all in one loop instead of deleting then setting
	// ranges = SortUintRangesAndMerge(ranges)
	var err error
	balances, err = DeleteBalances(ctx, newBalance.TokenIds, newBalance.OwnershipTimes, balances)
	if err != nil {
		return balances, err
	}

	bals := []*Balance{newBalance}
	balances, err = SetBalances(bals, balances)
	if err != nil {
		return balances, err
	}

	return balances, nil
}

// Gets the balances for specified ID ranges. Returns a new []*Balance where only the specified ID ranges and their balances are included. Appends balance == 0 objects so all IDs are accounted for, even if not found.
func chargeBalanceExpansion(ctx sdk.Context, ids, times int) {
	const gasPerDetail = uint64(1000)
	hi, count := bits.Mul64(uint64(ids), uint64(times))
	if hi != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "balance range expansion"})
	}
	hi, gas := bits.Mul64(count, gasPerDetail)
	if hi != 0 {
		panic(storetypes.ErrorGasOverflow{Descriptor: "balance range expansion"})
	}
	if !ctx.IsZero() {
		ctx.GasMeter().ConsumeGas(gas, "balance range expansion")
	}
}

func GetBalancesForIds(ctx sdk.Context, idRanges []*UintRange, times []*UintRange, balances []*Balance) (newBalances []*Balance, err error) {
	fetchedBalances := []*Balance{}

	currPermissionDetails := []*UniversalPermissionDetails{}
	for _, balanceObj := range balances {
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		for _, currRange := range balanceObj.TokenIds {
			for _, currTime := range balanceObj.OwnershipTimes {
				currPermissionDetails = append(currPermissionDetails, &UniversalPermissionDetails{
					TokenId:        currRange,
					OwnershipTime:  currTime,
					ArbitraryValue: balanceObj.Amount,
				})
			}
		}
	}

	toFetchPermissionDetails := []*UniversalPermissionDetails{}
	chargeBalanceExpansion(ctx, len(idRanges), len(times))
	for _, rangeToFetch := range idRanges {
		for _, timeToFetch := range times {
			toFetchPermissionDetails = append(toFetchPermissionDetails, &UniversalPermissionDetails{
				TokenId:       rangeToFetch,
				OwnershipTime: timeToFetch,
			},
			)
		}
	}

	overlaps, _, inNewButNotOld := GetOverlapsAndNonOverlaps(ctx, currPermissionDetails, toFetchPermissionDetails)
	// For all overlaps, we simply return the amount
	for _, overlapObject := range overlaps {
		// Validate overlap object structure
		if overlapObject == nil {
			return nil, errorsmod.Wrap(ErrOverlapObjectNil, "")
		}

		overlap := overlapObject.Overlap
		if overlap == nil {
			return nil, errorsmod.Wrap(ErrOverlapNil, "")
		}

		if overlap.TokenId == nil {
			return nil, errorsmod.Wrap(ErrTokenIDNilInOverlap, "")
		}

		if overlap.OwnershipTime == nil {
			return nil, errorsmod.Wrap(ErrOwnershipTimeNilInOverlap, "")
		}

		// Safe type assertion with comprehensive error handling
		if overlapObject.FirstDetails == nil {
			return nil, errorsmod.Wrap(ErrFirstDetailsNilInOverlap, "")
		}

		if overlapObject.FirstDetails.ArbitraryValue == nil {
			return nil, errorsmod.Wrap(ErrArbitraryValueNilInFirstDetails, "")
		}

		amount, ok := overlapObject.FirstDetails.ArbitraryValue.(sdkmath.Uint)
		if !ok {
			return nil, errorsmod.Wrapf(ErrInvalidArbitraryValueType, "expected sdkmath.Uint, got %T", overlapObject.FirstDetails.ArbitraryValue)
		}

		// Additional validation: check for nil or invalid amount
		if amount.IsNil() {
			return nil, errorsmod.Wrap(ErrAmountNilInArbitraryValue, "")
		}

		fetchedBalances = append(fetchedBalances, &Balance{
			Amount:         amount,
			TokenIds:       []*UintRange{overlap.TokenId},
			OwnershipTimes: []*UintRange{overlap.OwnershipTime},
		})
	}

	// For those that were in toFetch but not currBalances, we return amount == 0
	for _, detail := range inNewButNotOld {
		fetchedBalances = append(fetchedBalances, &Balance{
			Amount:         sdkmath.NewUint(0),
			TokenIds:       []*UintRange{detail.TokenId},
			OwnershipTimes: []*UintRange{detail.OwnershipTime},
		})
	}

	return fetchedBalances, nil
}

func GetOverlappingBalances(ctx sdk.Context, transferBalancesToCheck []*Balance, maxPossible []*Balance) ([]*Balance, error) {
	newBalances := []*Balance{}
	for _, balance := range transferBalancesToCheck {
		prevAmount := balance.Amount

		fetchedBalances, err := GetBalancesForIds(ctx, balance.TokenIds, balance.OwnershipTimes, maxPossible)
		if err != nil {
			return nil, err
		}

		for _, fetchedBalance := range fetchedBalances {
			balanceToAdd := &Balance{
				Amount:         fetchedBalance.Amount,
				TokenIds:       fetchedBalance.TokenIds,
				OwnershipTimes: fetchedBalance.OwnershipTimes,
			}

			// Take min amount
			if balanceToAdd.Amount.GT(prevAmount) {
				balanceToAdd.Amount = prevAmount
			}

			newBalances = append(newBalances, balanceToAdd)
		}
	}
	return newBalances, nil
}

func AddBalances(ctx sdk.Context, balancesToAdd []*Balance, balances []*Balance) ([]*Balance, error) {
	var err error
	for _, balance := range balancesToAdd {
		balances, err = AddBalance(ctx, balances, balance)
		if err != nil {
			return balances, err
		}
	}

	return balances, nil
}

// Adds a balance to all ids specified in []ranges
func AddBalance(ctx sdk.Context, existingBalances []*Balance, balanceToAdd *Balance) ([]*Balance, error) {
	currBalances, err := GetBalancesForIds(ctx, balanceToAdd.TokenIds, balanceToAdd.OwnershipTimes, existingBalances)
	if err != nil {
		return existingBalances, err
	}

	existingBalances, err = DeleteBalances(ctx, balanceToAdd.TokenIds, balanceToAdd.OwnershipTimes, existingBalances)
	if err != nil {
		return existingBalances, err
	}

	for _, balance := range currBalances {
		balance.Amount, err = SafeAddWithOverflowCheck(balance.Amount, balanceToAdd.Amount)
		if err != nil {
			return existingBalances, err
		}
	}

	existingBalances, err = SetBalances(currBalances, existingBalances)
	if err != nil {
		return existingBalances, err
	}

	return existingBalances, nil
}

func SubtractBalances(ctx sdk.Context, balancesToSubtract []*Balance, balances []*Balance) ([]*Balance, error) {
	var err error

	for _, balance := range balancesToSubtract {
		balances, err = SubtractBalance(ctx, balances, balance, false)
		if err != nil {
			return balances, err
		}
	}

	return balances, nil
}

func SubtractBalancesWithZeroForUnderflows(ctx sdk.Context, balancesToSubtract []*Balance, balances []*Balance) ([]*Balance, error) {
	var err error

	for _, balance := range balancesToSubtract {
		balances, err = SubtractBalance(ctx, balances, balance, true)
		if err != nil {
			return balances, err
		}
	}

	return balances, nil
}

// Subtracts a balance to all ids specified in []ranges
func SubtractBalance(ctx sdk.Context, balances []*Balance, balanceToRemove *Balance, setToZeroOnUnderflow bool) ([]*Balance, error) {
	currBalances, err := GetBalancesForIds(ctx, balanceToRemove.TokenIds, balanceToRemove.OwnershipTimes, balances)
	if err != nil {
		return balances, err
	}

	balances, err = DeleteBalances(ctx, balanceToRemove.TokenIds, balanceToRemove.OwnershipTimes, balances)
	if err != nil {
		return balances, err
	}

	for _, currBalanceObj := range currBalances {
		currBalanceObj.Amount, err = SafeSubtract(currBalanceObj.Amount, balanceToRemove.Amount)
		if err != nil {
			if setToZeroOnUnderflow {
				currBalanceObj.Amount = sdkmath.NewUint(0)
			} else {
				return balances, err
			}
		}
	}

	balances, err = SetBalances(currBalances, balances)
	if err != nil {
		return balances, err
	}

	return balances, nil
}

// Deletes the balance for a specific id.
func DeleteBalances(ctx sdk.Context, rangesToDelete []*UintRange, timesToDelete []*UintRange, balances []*Balance) ([]*Balance, error) {
	newBalances := []*Balance{}

	for _, balanceObj := range balances {
		currPermissionDetails := []*UniversalPermissionDetails{}
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		for _, currRange := range balanceObj.TokenIds {
			for _, currTime := range balanceObj.OwnershipTimes {
				currPermissionDetails = append(currPermissionDetails, &UniversalPermissionDetails{
					TokenId:       currRange,
					OwnershipTime: currTime,
				})
			}
		}

		toDeletePermissionDetails := []*UniversalPermissionDetails{}
		chargeBalanceExpansion(ctx, len(rangesToDelete), len(timesToDelete))
		for _, rangeToDelete := range rangesToDelete {
			for _, timeToDelete := range timesToDelete {
				toDeletePermissionDetails = append(toDeletePermissionDetails, &UniversalPermissionDetails{
					TokenId:       rangeToDelete,
					OwnershipTime: timeToDelete,
				})
			}
		}

		_, inOldButNotNew, _ := GetOverlapsAndNonOverlaps(ctx, currPermissionDetails, toDeletePermissionDetails)
		for _, remainingBalance := range inOldButNotNew {
			newBalances = append(newBalances, &Balance{
				Amount:         balanceObj.Amount,
				TokenIds:       []*UintRange{remainingBalance.TokenId},
				OwnershipTimes: []*UintRange{remainingBalance.OwnershipTime},
			})
		}
	}

	return newBalances, nil
}

// Sets the balance for a specific id.
// Important precondition: assumes balance does not exist.
func SetBalances(newBalancesToSet []*Balance, balances []*Balance) ([]*Balance, error) {
	newBalancesWithoutZeroes := []*Balance{}
	for _, balance := range newBalancesToSet {
		if balance.Amount.GT(sdkmath.NewUint(0)) {
			newBalancesWithoutZeroes = append(newBalancesWithoutZeroes, balance)
		}
	}
	if len(newBalancesWithoutZeroes) == 0 {
		return balances, nil
	}

	balances = append(balances, newBalancesWithoutZeroes...)

	var err error

	// Little clean up to start. We sort and if we have adjacent (note not intersecting), we  merge them
	for _, balance := range balances {
		balance.OwnershipTimes, err = SortUintRangesAndMerge(balance.OwnershipTimes, false)
		if err != nil {
			return nil, err
		}

		balance.TokenIds, err = SortUintRangesAndMerge(balance.TokenIds, false)
		if err != nil {
			return nil, err
		}
	}

	// Sort deterministically by (Amount, TokenIds, OwnershipTimes)
	sort.Slice(balances, func(i, j int) bool {
		return compareBalancesOrder(balances[i], balances[j]) < 0
	})

	// See if we can merge on a cross-balance level
	newBalances := []*Balance{}
	for i := 0; i < len(balances); i++ {
		currBalance := balances[i]

		merged := false
		for _, existingBalance := range newBalances {
			if currBalance.Amount.Equal(existingBalance.Amount) {
				if compareSlices(currBalance.TokenIds, existingBalance.TokenIds) {
					existingBalance.OwnershipTimes = append(existingBalance.OwnershipTimes, currBalance.OwnershipTimes...)
					existingBalance.OwnershipTimes = SortUintRangesAndMergeAdjacentAndIntersecting(existingBalance.OwnershipTimes)
					merged = true
					break
				} else if compareSlices(currBalance.OwnershipTimes, existingBalance.OwnershipTimes) {
					existingBalance.TokenIds = append(existingBalance.TokenIds, currBalance.TokenIds...)
					existingBalance.TokenIds = SortUintRangesAndMergeAdjacentAndIntersecting(existingBalance.TokenIds)
					merged = true
					break
				}
			} else if currBalance.Amount.GT(existingBalance.Amount) {
				// We can't merge if the current balance has a greater amount (arr is sorted by amount)
				break
			}
		}

		if !merged {
			newBalances = append(newBalances, currBalance)
		}
	}

	return newBalances, err
}

func compareBalancesOrder(a, b *Balance) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	if a.Amount.LT(b.Amount) {
		return -1
	}
	if a.Amount.GT(b.Amount) {
		return 1
	}
	if cmp := compareUintRangesOrder(a.TokenIds, b.TokenIds); cmp != 0 {
		return cmp
	}
	return compareUintRangesOrder(a.OwnershipTimes, b.OwnershipTimes)
}

func compareUintRangesOrder(a, b []*UintRange) int {
	minLen := len(a)
	if len(b) < minLen {
		minLen = len(b)
	}
	for i := 0; i < minLen; i++ {
		if a[i] == nil && b[i] == nil {
			continue
		}
		if a[i] == nil {
			return -1
		}
		if b[i] == nil {
			return 1
		}
		if a[i].Start.LT(b[i].Start) {
			return -1
		}
		if a[i].Start.GT(b[i].Start) {
			return 1
		}
		if a[i].End.LT(b[i].End) {
			return -1
		}
		if a[i].End.GT(b[i].End) {
			return 1
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

func compareSlices(slice1, slice2 []*UintRange) bool {
	if (slice1 == nil) != (slice2 == nil) {
		return false
	}
	return compareUintRangesOrder(slice1, slice2) == 0
}

func IncrementBalances(
	ctx sdk.Context,
	incrementedBalances *IncrementedBalances,
	numIncrements sdkmath.Uint,
	precalculationOptions *PrecalculationOptions,
	collection *TokenCollection,
) ([]*Balance, error) {
	startBalances := incrementedBalances.StartBalances
	incrementOwnershipTimesBy := incrementedBalances.IncrementOwnershipTimesBy
	incrementTokenIdsBy := incrementedBalances.IncrementTokenIdsBy
	durationFromTimestamp := incrementedBalances.DurationFromTimestamp
	recurringOwnershipTimes := incrementedBalances.RecurringOwnershipTimes
	allowOverrideTimestamp := incrementedBalances.AllowOverrideTimestamp
	allowOverrideTokenIdsWithAnyValidTokenId := incrementedBalances.AllowOverrideWithAnyValidToken
	hasTimeWindowBounds := !IsTimeWindowBoundsBasicallyNil(incrementedBalances.TimeWindowBounds)

	var overrideTimestamp sdkmath.Uint
	var overrideTokenIds []*UintRange
	if precalculationOptions != nil {
		overrideTimestamp = precalculationOptions.OverrideTimestamp
		overrideTokenIds = precalculationOptions.TokenIdsOverride
	}
	balances := DeepCopyBalances(startBalances)
	now := sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))

	for _, startBalance := range balances {
		if recurringOwnershipTimes != nil && (!recurringOwnershipTimes.IntervalLength.IsNil() && !recurringOwnershipTimes.IntervalLength.IsZero()) {
			startTime := recurringOwnershipTimes.StartTime
			intervalLength := recurringOwnershipTimes.IntervalLength
			chargePeriodLength := recurringOwnershipTimes.ChargePeriodLength

			// Pre: Assert outside charge periods
			// Edge case: Handle first charge period (throws with negative interval number if we don't handle this)
			if now.LT(startTime) {
				if chargePeriodLength.GT(startTime) {
					return balances, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
				}

				// Check within first charge period
				firstChargeTime := startTime.Sub(chargePeriodLength)
				if now.GTE(firstChargeTime) && now.LT(startTime) {
					endTime, err := safeUintAddSubOne(startTime, intervalLength)
					if err != nil {
						return balances, err
					}
					startBalance.OwnershipTimes = []*UintRange{
						{
							Start: startTime,
							End:   endTime,
						},
					}
				} else {
					return balances, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
				}
			} else {
				// 1. Calculate what interval we are in
				interval := now.Sub(startTime).Quo(intervalLength)
				nextInterval, err := safeUintAdd(interval, sdkmath.OneUint())
				if err != nil {
					return balances, err
				}

				// 2. Calculate the new intervals
				intervalOffset, err := safeUintMul(intervalLength, nextInterval)
				if err != nil {
					return balances, err
				}
				newStartTime, err := safeUintAdd(startTime, intervalOffset)
				if err != nil {
					return balances, err
				}
				newEndTime, err := safeUintAddSubOne(newStartTime, intervalLength)
				if err != nil {
					return balances, err
				}
				if chargePeriodLength.GT(newStartTime) {
					return balances, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
				}
				chargeAfterTime := newStartTime.Sub(chargePeriodLength)

				// 3. Assert that we are in the charge period
				if now.GTE(chargeAfterTime) && now.LT(newStartTime) {
					startBalance.OwnershipTimes = []*UintRange{
						{
							Start: newStartTime,
							End:   newEndTime,
						},
					}
				} else {
					return balances, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
				}
			}
		} else if hasTimeWindowBounds {
			// TimeWindowBounds allows variable ownershipTimes validated at transfer execution
			// (or resolved via allowPrecalcFromSurrender); preserve startBalance.OwnershipTimes as-is.
		} else if durationFromTimestamp.IsNil() || durationFromTimestamp.IsZero() {
			timeOffset, err := safeUintMul(numIncrements, incrementOwnershipTimesBy)
			if err != nil {
				return balances, err
			}
			for _, time := range startBalance.OwnershipTimes {
				newStart, err := safeUintAdd(time.Start, timeOffset)
				if err != nil {
					return balances, err
				}
				newEnd, err := safeUintAdd(time.End, timeOffset)
				if err != nil {
					return balances, err
				}
				time.Start = newStart
				time.End = newEnd
			}
		} else {
			if allowOverrideTimestamp && !overrideTimestamp.IsNil() && overrideTimestamp.GT(sdkmath.ZeroUint()) {
				if !overrideTimestamp.BigInt().IsUint64() {
					return balances, errorsmod.Wrap(ErrOverflow, "override timestamp exceeds uint64 max")
				}
				now = overrideTimestamp
			}

			endTime, err := safeUintAddSubOne(now, durationFromTimestamp)
			if err != nil {
				return balances, err
			}
			startBalance.OwnershipTimes = []*UintRange{
				{
					Start: now,
					End:   endTime,
				},
			}
		}

		// Handle token IDs override
		if allowOverrideTokenIdsWithAnyValidTokenId {
			// Verify that the token IDs are valid

			// 1. Check size == 1
			if len(overrideTokenIds) != 1 || overrideTokenIds[0] == nil {
				return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (length != 1)")
			}

			if overrideTokenIds[0].Start.IsNil() || overrideTokenIds[0].End.IsNil() {
				return balances, errorsmod.Wrapf(ErrUintUnititialized, "invalid token IDs override (nil start or end)")
			}

			if overrideTokenIds[0].Start.IsZero() || !overrideTokenIds[0].Start.BigInt().IsUint64() || !overrideTokenIds[0].End.BigInt().IsUint64() {
				return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (out of uint64 bounds)")
			}

			// 2. Check that the token IDs are the same
			if !overrideTokenIds[0].Start.Equal(overrideTokenIds[0].End) {
				return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (start != end)")
			}

			// 3. Check that the token IDs are specified as valid in the collection
			if collection == nil {
				return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (nil collection)")
			}
			isValid, err := SearchUintRangesForUint(overrideTokenIds[0].Start, collection.ValidTokenIds)
			if err != nil || !isValid {
				return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (not valid ID in collection)")
			}

			startBalance.TokenIds = overrideTokenIds
		} else {
			tokenIdOffset, err := safeUintMul(numIncrements, incrementTokenIdsBy)
			if err != nil {
				return balances, err
			}
			for _, tokenId := range startBalance.TokenIds {
				newStart, err := safeUintAdd(tokenId.Start, tokenIdOffset)
				if err != nil {
					return balances, err
				}
				newEnd, err := safeUintAdd(tokenId.End, tokenIdOffset)
				if err != nil {
					return balances, err
				}
				tokenId.Start = newStart
				tokenId.End = newEnd
			}
		}
	}

	return balances, nil
}

func safeUintAdd(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Add(a.BigInt(), b.BigInt())
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint addition overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

func safeUintMul(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Mul(a.BigInt(), b.BigInt())
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint multiplication overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

func safeUintAddSubOne(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Add(a.BigInt(), b.BigInt())
	if res.Sign() <= 0 {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUnderflow, "uint subtraction underflow")
	}
	res.Sub(res, big.NewInt(1))
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint range end overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

// ValidateTimeWindowBounds validates transfer ownershipTimes against TimeWindowBounds
// and returns the exact total inclusive duration in milliseconds as a *big.Int.
func ValidateTimeWindowBounds(ctx sdk.Context, bounds *TimeWindowBounds, ownershipTimes []*UintRange) (*big.Int, error) {
	if IsTimeWindowBoundsBasicallyNil(bounds) {
		return nil, errorsmod.Wrap(ErrInvalidRequest, "timeWindowBounds is not configured")
	}
	if len(ownershipTimes) == 0 {
		return nil, errorsmod.Wrap(ErrInvalidTransfers, "transfer ownershipTimes cannot be empty for timeWindowBounds")
	}
	if err := ValidateRangesAreValid(ownershipTimes, false, false); err != nil {
		return nil, errorsmod.Wrapf(err, "invalid ownershipTimes for timeWindowBounds")
	}

	totalMs := new(big.Int)
	one := big.NewInt(1)
	for _, r := range ownershipTimes {
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.End.LT(r.Start) {
			return nil, errorsmod.Wrap(ErrInvalidTransfers, "invalid ownershipTime range")
		}
		span := new(big.Int).Sub(r.End.BigInt(), r.Start.BigInt())
		span.Add(span, one)
		totalMs.Add(totalMs, span)
	}

	if totalMs.Cmp(bounds.MinDurationMs.BigInt()) < 0 {
		return nil, errorsmod.Wrapf(ErrInvalidTransfers,
			"ownership duration %s ms is below timeWindowBounds.minDurationMs %s ms",
			totalMs.String(), bounds.MinDurationMs.String())
	}
	if !bounds.MaxDurationMs.IsNil() && !bounds.MaxDurationMs.IsZero() {
		if totalMs.Cmp(bounds.MaxDurationMs.BigInt()) > 0 {
			return nil, errorsmod.Wrapf(ErrInvalidTransfers,
				"ownership duration %s ms exceeds timeWindowBounds.maxDurationMs %s ms",
				totalMs.String(), bounds.MaxDurationMs.String())
		}
	}

	now := sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))
	earliestStart := ownershipTimes[0].Start
	if bounds.RequireStartAtOrAfterNow && earliestStart.LT(now) {
		return nil, errorsmod.Wrapf(ErrInvalidTransfers,
			"ownership start %s is before current block time %s",
			earliestStart.String(), now.String())
	}

	if !bounds.MaxStartDriftMs.IsNil() && !bounds.MaxStartDriftMs.IsZero() {
		var drift *big.Int
		if earliestStart.GTE(now) {
			drift = new(big.Int).Sub(earliestStart.BigInt(), now.BigInt())
		} else {
			drift = new(big.Int).Sub(now.BigInt(), earliestStart.BigInt())
		}
		if drift.Cmp(bounds.MaxStartDriftMs.BigInt()) > 0 {
			return nil, errorsmod.Wrapf(ErrInvalidTransfers,
				"ownership start drift %s ms exceeds timeWindowBounds.maxStartDriftMs %s ms",
				drift.String(), bounds.MaxStartDriftMs.String())
		}
	}

	return totalMs, nil
}

// DeepCopyUintRanges returns a deep copy of a slice of UintRange pointers.
func DeepCopyUintRanges(ranges []*UintRange) []*UintRange {
	if ranges == nil {
		return nil
	}
	cp := make([]*UintRange, len(ranges))
	for i, r := range ranges {
		if r == nil {
			continue
		}
		cp[i] = &UintRange{
			Start: r.Start,
			End:   r.End,
		}
	}
	return cp
}

// MergeUintRanges sorts and merges overlapping or adjacent UintRange intervals.
func MergeUintRanges(ranges []*UintRange) []*UintRange {
	if len(ranges) == 0 {
		return nil
	}
	cleaned := make([]*UintRange, 0, len(ranges))
	for _, r := range ranges {
		if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) {
			continue
		}
		cleaned = append(cleaned, &UintRange{Start: r.Start, End: r.End})
	}
	if len(cleaned) == 0 {
		return nil
	}
	for i := 1; i < len(cleaned); i++ {
		cur := cleaned[i]
		j := i - 1
		for j >= 0 && (cleaned[j].Start.GT(cur.Start) || (cleaned[j].Start.Equal(cur.Start) && cleaned[j].End.GT(cur.End))) {
			cleaned[j+1] = cleaned[j]
			j--
		}
		cleaned[j+1] = cur
	}
	merged := []*UintRange{cleaned[0]}
	one := big.NewInt(1)
	for _, r := range cleaned[1:] {
		last := merged[len(merged)-1]
		lastEndPlusOne := new(big.Int).Add(last.End.BigInt(), one)
		if r.Start.BigInt().Cmp(lastEndPlusOne) <= 0 {
			if r.End.GT(last.End) {
				last.End = r.End
			}
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}
