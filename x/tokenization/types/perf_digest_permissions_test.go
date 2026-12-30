package types

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"sort"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Exact Pre-Optimization Legacy References
// =============================================================================

func legacyOwnershipTimesCoverInterval(ranges []*UintRange, start, end sdkmath.Uint) bool {
	idx := sort.Search(len(ranges), func(i int) bool {
		return ranges[i].End.GTE(start)
	})
	if idx >= len(ranges) {
		return false
	}
	return ranges[idx].Start.LTE(start) && ranges[idx].End.GTE(end)
}

func legacyFormatUintRangesKey(ranges []*UintRange) string {
	var b strings.Builder
	for i, r := range ranges {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(r.Start.String())
		b.WriteByte('-')
		b.WriteString(r.End.String())
	}
	return b.String()
}

func legacyCanonicalizeBalancesForDigestWithCtx(ctx sdk.Context, balances []*Balance) ([]*Balance, error) {
	cleaned := make([]*Balance, 0, len(balances))
	for _, b := range balances {
		if b == nil || b.Amount.IsNil() || b.Amount.IsZero() {
			continue
		}
		if len(b.TokenIds) == 0 || len(b.OwnershipTimes) == 0 {
			continue
		}

		tokenIds := make([]*UintRange, 0, len(b.TokenIds))
		for _, r := range b.TokenIds {
			if r == nil || r.Start.IsNil() || r.End.IsNil() || r.Start.GT(r.End) {
				return nil, sdkerrors.Wrap(ErrInvalidRequest, "invalid tokenIds range in transfer balances")
			}
			tokenIds = append(tokenIds, CreateUintRange(r.Start, r.End))
		}

		ownershipTimes := make([]*UintRange, 0, len(b.OwnershipTimes))
		for _, t := range b.OwnershipTimes {
			if t == nil || t.Start.IsNil() || t.End.IsNil() || t.Start.GT(t.End) {
				return nil, sdkerrors.Wrap(ErrInvalidRequest, "invalid ownershipTimes range in transfer balances")
			}
			ownershipTimes = append(ownershipTimes, CreateUintRange(t.Start, t.End))
		}

		cleaned = append(cleaned, &Balance{
			Amount:         b.Amount,
			TokenIds:       SortUintRangesAndMergeAdjacentAndIntersecting(tokenIds),
			OwnershipTimes: SortUintRangesAndMergeAdjacentAndIntersecting(ownershipTimes),
		})
	}

	if len(cleaned) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	reduced, err := AddBalances(ctx, cleaned, []*Balance{})
	if err != nil {
		return nil, sdkerrors.Wrap(err, "failed to canonicalize balances for transfer digest")
	}

	return legacyCanonicalizeReducedBalancesForDigest(ctx, reduced)
}

func legacyCanonicalizeReducedBalancesForDigest(ctx sdk.Context, reduced []*Balance) ([]*Balance, error) {
	entriesByAmount := make(map[string][]*Balance)
	distinctAmounts := make([]sdkmath.Uint, 0)
	for _, b := range reduced {
		if b == nil || b.Amount.IsNil() || b.Amount.IsZero() || len(b.TokenIds) == 0 || len(b.OwnershipTimes) == 0 {
			continue
		}
		norm := &Balance{
			Amount:         b.Amount,
			TokenIds:       SortUintRangesAndMergeAdjacentAndIntersecting(DeepCopyRanges(b.TokenIds)),
			OwnershipTimes: SortUintRangesAndMergeAdjacentAndIntersecting(DeepCopyRanges(b.OwnershipTimes)),
		}
		key := b.Amount.String()
		if _, exists := entriesByAmount[key]; !exists {
			distinctAmounts = append(distinctAmounts, b.Amount)
		}
		entriesByAmount[key] = append(entriesByAmount[key], norm)
	}

	if len(distinctAmounts) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	sort.Slice(distinctAmounts, func(i, j int) bool {
		return distinctAmounts[i].LT(distinctAmounts[j])
	})

	var totalSlabRangeWork uint64
	addSlabRangeWork := func(delta uint64) error {
		if delta > MaxDigestSlabRangeWork || totalSlabRangeWork > MaxDigestSlabRangeWork-delta {
			return sdkerrors.Wrapf(ErrInvalidRequest, "transfer digest slab range work exceeds maximum allowed (%d)", MaxDigestSlabRangeWork)
		}
		totalSlabRangeWork += delta
		return nil
	}

	bigOne := big.NewInt(1)
	canonical := make([]*Balance, 0, len(reduced))

	for _, amount := range distinctAmounts {
		entries := entriesByAmount[amount.String()]

		rawBounds := make([]*big.Int, 0, len(entries)*2)
		for _, e := range entries {
			if err := addSlabRangeWork(uint64(len(e.OwnershipTimes))); err != nil {
				return nil, err
			}
			for _, r := range e.OwnershipTimes {
				rawBounds = append(rawBounds,
					new(big.Int).Set(r.Start.BigInt()),
					new(big.Int).Add(r.End.BigInt(), bigOne),
				)
			}
		}

		consumeTransferDigestGas(ctx, rangeSortGas(len(rawBounds)), "transfer digest boundary sort")
		sort.Slice(rawBounds, func(i, j int) bool {
			return rawBounds[i].Cmp(rawBounds[j]) < 0
		})

		uniqueBounds := rawBounds[:0]
		for _, b := range rawBounds {
			if len(uniqueBounds) == 0 || uniqueBounds[len(uniqueBounds)-1].Cmp(b) != 0 {
				uniqueBounds = append(uniqueBounds, b)
			}
		}

		xByKey := make(map[string][]*UintRange)
		timesByKey := make(map[string][]*UintRange)
		keyOrder := make([]string, 0)

		for i := 0; i+1 < len(uniqueBounds); i++ {
			yStart := sdkmath.NewUintFromBigInt(uniqueBounds[i])
			yEnd := sdkmath.NewUintFromBigInt(new(big.Int).Sub(uniqueBounds[i+1], bigOne))

			var coveringTokenIds []*UintRange
			for _, e := range entries {
				consumeTransferDigestGas(ctx, TransferDigestSlabStepGas, "transfer digest slab scan")
				if legacyOwnershipTimesCoverInterval(e.OwnershipTimes, yStart, yEnd) {
					tokenCount := uint64(len(e.TokenIds))
					if err := addSlabRangeWork(tokenCount); err != nil {
						return nil, err
					}
					consumeTransferDigestGas(
						ctx,
						mulUint64Saturating(tokenCount, TransferDigestRangeCopyGas),
						"transfer digest range copy",
					)
					coveringTokenIds = append(coveringTokenIds, DeepCopyRanges(e.TokenIds)...)
				}
			}

			if len(coveringTokenIds) == 0 {
				continue
			}

			consumeTransferDigestGas(ctx, rangeSortGas(len(coveringTokenIds)), "transfer digest range merge")
			mergedX := SortUintRangesAndMergeAdjacentAndIntersecting(coveringTokenIds)
			xKey := legacyFormatUintRangesKey(mergedX)
			consumeTransferDigestGas(
				ctx,
				mulUint64Saturating(uint64(len(xKey)), TransferDigestKeyFormatPerByteGas),
				"transfer digest key format",
			)
			if _, exists := xByKey[xKey]; !exists {
				xByKey[xKey] = mergedX
				keyOrder = append(keyOrder, xKey)
			}
			timesByKey[xKey] = append(timesByKey[xKey], CreateUintRange(yStart, yEnd))
		}

		for _, xKey := range keyOrder {
			times := timesByKey[xKey]
			if err := addSlabRangeWork(uint64(len(times))); err != nil {
				return nil, err
			}
			consumeTransferDigestGas(ctx, rangeSortGas(len(times)), "transfer digest ownership times merge")
			mergedY := SortUintRangesAndMergeAdjacentAndIntersecting(times)
			canonical = append(canonical, &Balance{
				Amount:         amount,
				TokenIds:       xByKey[xKey],
				OwnershipTimes: mergedY,
			})
		}
	}

	if len(canonical) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	sort.Slice(canonical, func(i, j int) bool {
		return compareCanonicalBalancesForDigest(canonical[i], canonical[j]) < 0
	})

	return canonical, nil
}

func legacyUniversalRemoveOverlaps(ctx sdk.Context, toRemove *UniversalPermissionDetails, base *UniversalPermissionDetails) ([]*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	if !ctx.IsZero() {
		ctx.GasMeter().ConsumeGas(20, "UniversalRemoveOverlaps")
	}

	toRemove = AddDefaultsIfNil(toRemove)
	base = AddDefaultsIfNil(base)
	remaining := []*UniversalPermissionDetails{}

	timelineTimesAfterRemoval, removedTimelineTimes := RemoveUintRangeFromUintRange(toRemove.TimelineTime, base.TimelineTime)
	if len(removedTimelineTimes) == 0 {
		remaining = append(remaining, base)
		return remaining, []*UniversalPermissionDetails{}
	}

	tokensAfterRemoval, removedTokens := RemoveUintRangeFromUintRange(toRemove.TokenId, base.TokenId)
	if len(removedTokens) == 0 {
		remaining = append(remaining, base)
		return remaining, []*UniversalPermissionDetails{}
	}

	transferTimesAfterRemoval, removedTransferTimes := RemoveUintRangeFromUintRange(toRemove.TransferTime, base.TransferTime)
	if len(removedTransferTimes) == 0 {
		remaining = append(remaining, base)
		return remaining, []*UniversalPermissionDetails{}
	}

	ownershipTimesAfterRemoval, removedOwnershipTimes := RemoveUintRangeFromUintRange(toRemove.OwnershipTime, base.OwnershipTime)
	if len(removedOwnershipTimes) == 0 {
		remaining = append(remaining, base)
		return remaining, []*UniversalPermissionDetails{}
	}

	toListAfterRemoval, removedToList := RemoveAddressListFromAddressList(toRemove.ToList, base.ToList)
	fromListAfterRemoval, removedFromList := RemoveAddressListFromAddressList(toRemove.FromList, base.FromList)
	initiatedByListAfterRemoval, removedInitiatedByList := RemoveAddressListFromAddressList(toRemove.InitiatedByList, base.InitiatedByList)
	approvalIdListAfterRemoval, removedApprovalIdList := RemoveAddressListFromAddressList(toRemove.ApprovalIdList, base.ApprovalIdList)

	toListRemoved := !IsAddressListEmpty(removedToList)
	fromListRemoved := !IsAddressListEmpty(removedFromList)
	initiatedByListRemoved := !IsAddressListEmpty(removedInitiatedByList)
	approvalIdListRemoved := !IsAddressListEmpty(removedApprovalIdList)

	if len(removedTimelineTimes) == 0 || len(removedTokens) == 0 || len(removedTransferTimes) == 0 || len(removedOwnershipTimes) == 0 || !toListRemoved || !fromListRemoved || !initiatedByListRemoved || !approvalIdListRemoved {
		remaining = append(remaining, base)
		return remaining, []*UniversalPermissionDetails{}
	}

	for _, timelineTimeAfterRemoval := range timelineTimesAfterRemoval {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    timelineTimeAfterRemoval,
			TokenId:         base.TokenId,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	for _, tokenAfterRemoval := range tokensAfterRemoval {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         tokenAfterRemoval,
			TransferTime:    base.TransferTime,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	for _, transferTimeAfterRemoval := range transferTimesAfterRemoval {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    transferTimeAfterRemoval,
			OwnershipTime:   base.OwnershipTime,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	for _, ownershipTimeAfterRemoval := range ownershipTimesAfterRemoval {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    removedTransferTimes[0],
			OwnershipTime:   ownershipTimeAfterRemoval,
			ToList:          base.ToList,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if !IsAddressListEmpty(toListAfterRemoval) {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    removedTransferTimes[0],
			OwnershipTime:   removedOwnershipTimes[0],
			ToList:          toListAfterRemoval,
			FromList:        base.FromList,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if !IsAddressListEmpty(fromListAfterRemoval) {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    removedTransferTimes[0],
			OwnershipTime:   removedOwnershipTimes[0],
			ToList:          removedToList,
			FromList:        fromListAfterRemoval,
			InitiatedByList: base.InitiatedByList,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if !IsAddressListEmpty(initiatedByListAfterRemoval) {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    removedTransferTimes[0],
			OwnershipTime:   removedOwnershipTimes[0],
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: initiatedByListAfterRemoval,
			ApprovalIdList:  base.ApprovalIdList,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	if !IsAddressListEmpty(approvalIdListAfterRemoval) {
		remaining = append(remaining, &UniversalPermissionDetails{
			TimelineTime:    removedTimelineTimes[0],
			TokenId:         removedTokens[0],
			TransferTime:    removedTransferTimes[0],
			OwnershipTime:   removedOwnershipTimes[0],
			ToList:          removedToList,
			FromList:        removedFromList,
			InitiatedByList: removedInitiatedByList,
			ApprovalIdList:  approvalIdListAfterRemoval,
			ArbitraryValue:  base.ArbitraryValue,
		})
	}

	removedDetails := []*UniversalPermissionDetails{}
	for _, removedTimelineTime := range removedTimelineTimes {
		for _, removedToken := range removedTokens {
			for _, removedTransferTime := range removedTransferTimes {
				for _, removedOwnershipTime := range removedOwnershipTimes {
					removedDetails = append(removedDetails, &UniversalPermissionDetails{
						TimelineTime:    removedTimelineTime,
						TokenId:         removedToken,
						TransferTime:    removedTransferTime,
						OwnershipTime:   removedOwnershipTime,
						ToList:          removedToList,
						FromList:        removedFromList,
						InitiatedByList: removedInitiatedByList,
						ApprovalIdList:  removedApprovalIdList,
						ArbitraryValue:  base.ArbitraryValue,
					})
				}
			}
		}
	}

	return remaining, removedDetails
}

// =============================================================================
// Differential Parity + Exact GasMeter Tests
// =============================================================================

func TestCanonicalizeBalancesForDigest_DifferentialAndGasParity(t *testing.T) {
	rng := rand.New(rand.NewSource(998244353))
	bigBase := new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(100))

	// 1. Seeded randomized differential parity across uint64, MaxUint64, and >uint64 inputs.
	for trial := 0; trial < 400; trial++ {
		n := rng.Intn(14)
		useBig := trial%7 == 0
		useMaxBoundary := trial%5 == 0
		balances := make([]*Balance, 0, n)
		for i := 0; i < n; i++ {
			if rng.Intn(20) == 0 {
				balances = append(balances, nil)
				continue
			}
			amtVal := uint64(rng.Intn(4)) // includes 0
			numTok := rng.Intn(4)
			numTime := rng.Intn(4)

			toks := make([]*UintRange, 0, numTok)
			for j := 0; j < numTok; j++ {
				s := uint64(rng.Intn(30) + 1)
				e := s + uint64(rng.Intn(10))
				toks = append(toks, CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e)))
			}
			times := make([]*UintRange, 0, numTime)
			for j := 0; j < numTime; j++ {
				if useBig {
					s := new(big.Int).Add(bigBase, big.NewInt(int64(rng.Intn(30))))
					e := new(big.Int).Add(s, big.NewInt(int64(rng.Intn(10))))
					times = append(times, CreateUintRange(sdkmath.NewUintFromBigInt(s), sdkmath.NewUintFromBigInt(e)))
				} else if useMaxBoundary && j == 0 {
					s := uint64(math.MaxUint64 - uint64(rng.Intn(20)))
					e := uint64(math.MaxUint64 - uint64(rng.Intn(int(math.MaxUint64-s)+1)))
					if e < s {
						s, e = e, s
					}
					times = append(times, CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e)))
				} else {
					s := uint64(rng.Intn(40) + 1)
					e := s + uint64(rng.Intn(15))
					times = append(times, CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e)))
				}
			}

			balances = append(balances, &Balance{
				Amount:         sdkmath.NewUint(amtVal),
				TokenIds:       toks,
				OwnershipTimes: times,
			})
		}

		ctxOpt := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxRef := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewInfiniteGasMeter())

		got, gotErr := CanonicalizeBalancesForDigestWithCtx(ctxOpt, balances)
		want, wantErr := legacyCanonicalizeBalancesForDigestWithCtx(ctxRef, balances)

		if wantErr != nil {
			require.Error(t, gotErr, "trial %d expected error %v", trial, wantErr)
			require.Equal(t, wantErr.Error(), gotErr.Error(), "trial %d error mismatch", trial)
		} else {
			require.NoError(t, gotErr, "trial %d unexpected error", trial)
			require.Equal(t, want, got, "trial %d canonical balances mismatch", trial)
		}
		require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d GasConsumed mismatch", trial)
	}

	// 2. Work ceiling error parity (both error message and exact GasConsumed on failure).
	for _, tc := range []struct {
		name         string
		numTokenIds  int
		numTimeSlabs int
	}{
		{"WorkCeiling_500x250", 500, 250},
		{"WorkCeiling_300x400", 300, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := makeNonOverlappingSlabInput(tc.numTokenIds, tc.numTimeSlabs)
			ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

			_, gotErr := CanonicalizeBalancesForDigestWithCtx(ctxOpt, in)
			_, wantErr := legacyCanonicalizeBalancesForDigestWithCtx(ctxRef, in)
			require.Error(t, wantErr)
			require.Error(t, gotErr)
			require.Equal(t, wantErr.Error(), gotErr.Error())
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
		})
	}

	// 3. Exact finite-GasMeter OOG panic + GasConsumed parity across step-by-step gas limits.
	t.Run("FiniteGasMeter_OOG_Parity", func(t *testing.T) {
		in := makeNonOverlappingSlabInput(12, 12)
		ctxFull := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := legacyCanonicalizeBalancesForDigestWithCtx(ctxFull, in)
		require.NoError(t, err)
		fullGas := ctxFull.GasMeter().GasConsumed()

		runWithLimit := func(fn func(sdk.Context, []*Balance) ([]*Balance, error), limit uint64) (panicked interface{}, consumed uint64, err error) {
			gm := storetypes.NewGasMeter(limit)
			ctx := sdk.Context{}.WithGasMeter(gm)
			defer func() {
				panicked = recover()
				consumed = gm.GasConsumed()
			}()
			_, err = fn(ctx, in)
			return nil, gm.GasConsumed(), err
		}

		// Sweep every ~17 gas across the entire gas range to hit every slab boundary,
		// range copy, merge, and key-format metering point.
		for limit := uint64(0); limit <= fullGas+50; limit += 17 {
			wantP, wantG, wantErr := runWithLimit(legacyCanonicalizeBalancesForDigestWithCtx, limit)
			gotP, gotG, gotErr := runWithLimit(CanonicalizeBalancesForDigestWithCtx, limit)
			require.Equal(t, wantP, gotP, "limit=%d panic mismatch", limit)
			require.Equal(t, wantG, gotG, "limit=%d GasConsumed mismatch", limit)
			require.Equal(t, wantErr, gotErr, "limit=%d err mismatch", limit)
		}
	})
}

func clonePermDetails(d *UniversalPermissionDetails) *UniversalPermissionDetails {
	if d == nil {
		return nil
	}
	cp := *d
	if d.TokenId != nil {
		cp.TokenId = CreateUintRange(d.TokenId.Start, d.TokenId.End)
	}
	if d.TimelineTime != nil {
		cp.TimelineTime = CreateUintRange(d.TimelineTime.Start, d.TimelineTime.End)
	}
	if d.TransferTime != nil {
		cp.TransferTime = CreateUintRange(d.TransferTime.Start, d.TransferTime.End)
	}
	if d.OwnershipTime != nil {
		cp.OwnershipTime = CreateUintRange(d.OwnershipTime.Start, d.OwnershipTime.End)
	}
	if d.ToList != nil {
		cp.ToList = &AddressList{Whitelist: d.ToList.Whitelist, Addresses: append([]string(nil), d.ToList.Addresses...)}
	}
	if d.FromList != nil {
		cp.FromList = &AddressList{Whitelist: d.FromList.Whitelist, Addresses: append([]string(nil), d.FromList.Addresses...)}
	}
	if d.InitiatedByList != nil {
		cp.InitiatedByList = &AddressList{Whitelist: d.InitiatedByList.Whitelist, Addresses: append([]string(nil), d.InitiatedByList.Addresses...)}
	}
	if d.ApprovalIdList != nil {
		cp.ApprovalIdList = &AddressList{Whitelist: d.ApprovalIdList.Whitelist, Addresses: append([]string(nil), d.ApprovalIdList.Addresses...)}
	}
	return &cp
}

func TestUniversalRemoveOverlaps_DifferentialAndGasParity(t *testing.T) {
	rng := rand.New(rand.NewSource(133742))
	addrPool := []string{"a1", "a2", "a3", "a4", "a5", "a6"}

	randRange := func() *UintRange {
		if rng.Intn(8) == 0 {
			return nil
		}
		if rng.Intn(12) == 0 {
			return CreateUintRange(sdkmath.NewUint(math.MaxUint64), sdkmath.NewUint(math.MaxUint64))
		}
		s := uint64(rng.Intn(20) + 1)
		e := s + uint64(rng.Intn(15))
		return CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(e))
	}
	randAddrList := func() *AddressList {
		if rng.Intn(5) == 0 {
			return nil
		}
		wl := rng.Intn(2) == 0
		k := rng.Intn(4)
		addrs := make([]string, 0, k)
		used := make(map[string]bool, k)
		for len(addrs) < k {
			a := addrPool[rng.Intn(len(addrPool))]
			if !used[a] {
				used[a] = true
				addrs = append(addrs, a)
			}
		}
		return &AddressList{Whitelist: wl, Addresses: addrs}
	}

	for trial := 0; trial < 1500; trial++ {
		a := &UniversalPermissionDetails{
			TokenId:         randRange(),
			TimelineTime:    randRange(),
			TransferTime:    randRange(),
			OwnershipTime:   randRange(),
			ToList:          randAddrList(),
			FromList:        randAddrList(),
			InitiatedByList: randAddrList(),
			ApprovalIdList:  randAddrList(),
			ArbitraryValue:  trial,
		}
		b := &UniversalPermissionDetails{
			TokenId:         randRange(),
			TimelineTime:    randRange(),
			TransferTime:    randRange(),
			OwnershipTime:   randRange(),
			ToList:          randAddrList(),
			FromList:        randAddrList(),
			InitiatedByList: randAddrList(),
			ApprovalIdList:  randAddrList(),
			ArbitraryValue:  trial + 10000,
		}

		ctxOpt := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxRef := sdk.Context{}.WithContext(context.Background()).WithGasMeter(storetypes.NewInfiniteGasMeter())

		gotRem, gotRemoved := UniversalRemoveOverlaps(ctxOpt, clonePermDetails(a), clonePermDetails(b))
		wantRem, wantRemoved := legacyUniversalRemoveOverlaps(ctxRef, clonePermDetails(a), clonePermDetails(b))

		require.Equal(t, wantRem == nil, gotRem == nil, "trial %d rem nil mismatch", trial)
		require.Equal(t, wantRemoved == nil, gotRemoved == nil, "trial %d removed nil mismatch", trial)
		require.Equal(t, wantRem, gotRem, "trial %d remaining mismatch", trial)
		require.Equal(t, wantRemoved, gotRemoved, "trial %d removed mismatch", trial)
		require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d GasConsumed mismatch", trial)
	}
}

// =============================================================================
// Benchmarks
// =============================================================================

func makeDisjointSlabDigestInput(numEntries int) []*Balance {
	balances := make([]*Balance, numEntries)
	for i := 0; i < numEntries; i++ {
		ts := uint64(i*2 + 1)
		balances[i] = &Balance{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(uint64(i+1)), sdkmath.NewUint(uint64(i+1)))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(ts), sdkmath.NewUint(ts))},
		}
	}
	return balances
}

func makeOverlappingSlabDigestInput(numEntries int) []*Balance {
	balances := make([]*Balance, numEntries)
	for i := 0; i < numEntries; i++ {
		// Disjoint TokenIds so AddBalances keeps all entries at Amount=5,
		// while OwnershipTimes overlap in sliding windows of width 10.
		start := uint64(i*2 + 1)
		end := start + 10
		balances[i] = &Balance{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(uint64(i*2+1)), sdkmath.NewUint(uint64(i*2+1)))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(start), sdkmath.NewUint(end))},
		}
	}
	return balances
}

func BenchmarkCanonicalizeBalancesForDigest_SlabPhase500(b *testing.B) {
	in := makeDisjointSlabDigestInput(500)
	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := legacyCanonicalizeReducedBalancesForDigest(ctx, in)
			if err != nil || len(res) != 500 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := canonicalizeReducedBalancesForDigest(ctx, in)
			if err != nil || len(res) != 500 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
}

func BenchmarkCanonicalizeBalancesForDigest_DisjointSlabs200(b *testing.B) {
	in := makeDisjointSlabDigestInput(200)
	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := legacyCanonicalizeBalancesForDigestWithCtx(ctx, in)
			if err != nil || len(res) != 200 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := CanonicalizeBalancesForDigestWithCtx(ctx, in)
			if err != nil || len(res) != 200 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
}

func BenchmarkCanonicalizeBalancesForDigest_OverlappingSlabs100(b *testing.B) {
	in := makeOverlappingSlabDigestInput(100)
	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := legacyCanonicalizeBalancesForDigestWithCtx(ctx, in)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			res, err := CanonicalizeBalancesForDigestWithCtx(ctx, in)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: len=%d err=%v", len(res), err)
			}
		}
	})
}

func BenchmarkUniversalRemoveOverlaps(b *testing.B) {
	makeAddrs := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = fmt.Sprintf("%s_%04d", prefix, i)
		}
		return out
	}

	b.Run("DisjointAddressList_100", func(b *testing.B) {
		a := &UniversalPermissionDetails{
			TokenId:         CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			TimelineTime:    CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			TransferTime:    CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			OwnershipTime:   CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			ToList:          &AddressList{Whitelist: true, Addresses: makeAddrs("toA", 100)},
			FromList:        &AddressList{Whitelist: true, Addresses: makeAddrs("from", 100)},
			InitiatedByList: &AddressList{Whitelist: true, Addresses: makeAddrs("init", 100)},
			ApprovalIdList:  &AddressList{Whitelist: true, Addresses: makeAddrs("app", 100)},
		}
		base := &UniversalPermissionDetails{
			TokenId:         CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			TimelineTime:    CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			TransferTime:    CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			OwnershipTime:   CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
			ToList:          &AddressList{Whitelist: true, Addresses: makeAddrs("toB", 100)},
			FromList:        &AddressList{Whitelist: true, Addresses: makeAddrs("from", 100)},
			InitiatedByList: &AddressList{Whitelist: true, Addresses: makeAddrs("init", 100)},
			ApprovalIdList:  &AddressList{Whitelist: true, Addresses: makeAddrs("app", 100)},
		}
		ctx := sdk.Context{}
		b.Run("Legacy", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = legacyUniversalRemoveOverlaps(ctx, a, base)
			}
		})
		b.Run("Optimized", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = UniversalRemoveOverlaps(ctx, a, base)
			}
		})
	})

	b.Run("DisjointTokenRange", func(b *testing.B) {
		a := AddDefaultsIfNil(&UniversalPermissionDetails{
			TokenId:       CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)),
			OwnershipTime: CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
		})
		base := AddDefaultsIfNil(&UniversalPermissionDetails{
			TokenId:       CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(30)),
			OwnershipTime: CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(100)),
		})
		ctx := sdk.Context{}
		b.Run("Legacy", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = legacyUniversalRemoveOverlaps(ctx, a, base)
			}
		})
		b.Run("Optimized", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = UniversalRemoveOverlaps(ctx, a, base)
			}
		})
	})

	b.Run("PartialOverlap", func(b *testing.B) {
		a := AddDefaultsIfNil(&UniversalPermissionDetails{
			TokenId:       CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(15)),
			OwnershipTime: CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(15)),
		})
		base := AddDefaultsIfNil(&UniversalPermissionDetails{
			TokenId:       CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20)),
			OwnershipTime: CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20)),
		})
		ctx := sdk.Context{}
		b.Run("Legacy", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = legacyUniversalRemoveOverlaps(ctx, a, base)
			}
		})
		b.Run("Optimized", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_, _ = UniversalRemoveOverlaps(ctx, a, base)
			}
		})
	})
}
