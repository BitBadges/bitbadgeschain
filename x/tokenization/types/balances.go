package types

import (
	"encoding/binary"
	"math"
	"math/big"
	"math/bits"
	"slices"
	"sync"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

var (
	zeroBalanceUint      = sdkmath.NewUint(0)
	oneBalanceUint       = sdkmath.NewUint(1)
	maxUint64BalanceUint = sdkmath.NewUint(math.MaxUint64)
	smallBalanceUints    = func() [256]sdkmath.Uint {
		var t [256]sdkmath.Uint
		t[0] = zeroBalanceUint
		t[1] = oneBalanceUint
		for i := 2; i < len(t); i++ {
			t[i] = sdkmath.NewUint(uint64(i))
		}
		return t
	}()
)

// NewUintFromU64 constructs an sdkmath.Uint from a uint64 with zero allocations
// for small values (0..255) and MaxUint64, and a stack-allocated big.Int scratch
// value otherwise.
//
// WARNING: Returned values for 0..255 and MaxUint64 share global *big.Int backing
// storage and MUST be treated as strictly immutable. Callers MUST NEVER mutate
// them via BigIntMut() or reuse them as targets for Unmarshal / UnmarshalJSON.
func NewUintFromU64(n uint64) sdkmath.Uint {
	if n < uint64(len(smallBalanceUints)) {
		return smallBalanceUints[n]
	}
	if n == math.MaxUint64 {
		return maxUint64BalanceUint
	}
	var bi big.Int
	if bits.UintSize == 64 {
		var w [1]big.Word
		w[0] = big.Word(n)
		bi.SetBits(w[:])
	} else {
		bi.SetUint64(n)
	}
	return sdkmath.NewUintFromBigInt(&bi)
}

func newUintFromU64(n uint64) sdkmath.Uint {
	return NewUintFromU64(n)
}

// isUintZero checks u == 0 without the big.NewInt(0) allocation performed by sdkmath.Uint.IsZero.
func isUintZero(u sdkmath.Uint) bool {
	return u.Equal(zeroBalanceUint)
}

// cmpUint compares two initialized sdkmath.Uints in a single big.Int.Cmp call.
func cmpUint(a, b sdkmath.Uint) int {
	return a.BigIntMut().Cmp(b.BigIntMut())
}

// canBatchGas reports whether charging amount gas in a single ConsumeGas call is
// guaranteed not to panic with ErrorOutOfGas or ErrorGasOverflow.
func canBatchGas(gm storetypes.GasMeter, amount uint64) bool {
	if amount == 0 {
		return true
	}
	return !gm.IsPastLimit() &&
		amount <= gm.GasRemaining() &&
		amount <= math.MaxUint64-gm.GasConsumed()
}

func FilterZeroBalances(balances []*Balance) []*Balance {
	if len(balances) == 0 {
		return []*Balance{}
	}
	newBalances := make([]*Balance, 0, len(balances))
	for _, balance := range balances {
		if !isUintZero(balance.Amount) {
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

type singleBalanceAlloc struct {
	ptr     [1]*Balance
	bal     Balance
	tokPtr  [1]*UintRange
	timePtr [1]*UintRange
}

type singleBalanceRangesAlloc struct {
	ptr     [1]*Balance
	bal     Balance
	tokPtr  [1]*UintRange
	timePtr [1]*UintRange
	ranges  [2]UintRange
}

type singleSetBalanceAlloc struct {
	ranges [2]UintRange
	ptrs   [2]*UintRange
	out    [1]*Balance
}

func DeepCopyBalances(balances []*Balance) []*Balance {
	if len(balances) == 0 {
		return []*Balance{}
	}
	if len(balances) == 1 {
		src := balances[0]
		if len(src.TokenIds) == 1 && len(src.OwnershipTimes) == 1 {
			a := new(singleBalanceRangesAlloc)
			a.ranges[0] = UintRange{Start: src.TokenIds[0].Start, End: src.TokenIds[0].End}
			a.ranges[1] = UintRange{Start: src.OwnershipTimes[0].Start, End: src.OwnershipTimes[0].End}
			a.tokPtr[0] = &a.ranges[0]
			a.timePtr[0] = &a.ranges[1]
			a.bal = Balance{
				Amount:         src.Amount,
				TokenIds:       a.tokPtr[:1:1],
				OwnershipTimes: a.timePtr[:1:1],
			}
			a.ptr[0] = &a.bal
			return a.ptr[:1:1]
		}
	}

	totalRanges := 0
	for _, approval := range balances {
		totalRanges += len(approval.TokenIds) + len(approval.OwnershipTimes)
	}

	balSlab := make([]Balance, len(balances))
	newBalances := make([]*Balance, len(balances))
	var rangeSlab []UintRange
	var ptrSlab []*UintRange
	if totalRanges > 0 {
		rangeSlab = make([]UintRange, totalRanges)
		ptrSlab = make([]*UintRange, totalRanges)
	}
	rOff := 0

	for i, approval := range balances {
		b := &balSlab[i]
		b.Amount = approval.Amount

		if nTok := len(approval.TokenIds); nTok > 0 {
			toks := ptrSlab[rOff : rOff+nTok : rOff+nTok]
			for j, tokenId := range approval.TokenIds {
				rangeSlab[rOff+j] = UintRange{
					Start: tokenId.Start,
					End:   tokenId.End,
				}
				toks[j] = &rangeSlab[rOff+j]
			}
			b.TokenIds = toks
			rOff += nTok
		}

		if nTime := len(approval.OwnershipTimes); nTime > 0 {
			times := ptrSlab[rOff : rOff+nTime : rOff+nTime]
			for j, t := range approval.OwnershipTimes {
				rangeSlab[rOff+j] = UintRange{
					Start: t.Start,
					End:   t.End,
				}
				times[j] = &rangeSlab[rOff+j]
			}
			b.OwnershipTimes = times
			rOff += nTime
		}

		newBalances[i] = b
	}

	return newBalances
}

// DeepCopyNonZeroBalances performs FilterZeroBalances(DeepCopyBalances(balances)) in a
// single pass without allocating an intermediate filtered slice or copying zero entries.
func DeepCopyNonZeroBalances(balances []*Balance) []*Balance {
	if len(balances) == 0 {
		return []*Balance{}
	}
	if len(balances) == 1 {
		src := balances[0]
		if isUintZero(src.Amount) {
			return []*Balance{}
		}
		return DeepCopyBalances(balances)
	}

	nonZeroCount := 0
	totalRanges := 0
	for _, b := range balances {
		if !isUintZero(b.Amount) {
			nonZeroCount++
			totalRanges += len(b.TokenIds) + len(b.OwnershipTimes)
		}
	}
	if nonZeroCount == 0 {
		return []*Balance{}
	}
	if nonZeroCount == len(balances) {
		return DeepCopyBalances(balances)
	}

	balSlab := make([]Balance, nonZeroCount)
	newBalances := make([]*Balance, nonZeroCount)
	var rangeSlab []UintRange
	var ptrSlab []*UintRange
	if totalRanges > 0 {
		rangeSlab = make([]UintRange, totalRanges)
		ptrSlab = make([]*UintRange, totalRanges)
	}
	rOff := 0
	outIdx := 0
	for _, approval := range balances {
		if isUintZero(approval.Amount) {
			continue
		}
		b := &balSlab[outIdx]
		b.Amount = approval.Amount

		if nTok := len(approval.TokenIds); nTok > 0 {
			toks := ptrSlab[rOff : rOff+nTok : rOff+nTok]
			for j, tokenId := range approval.TokenIds {
				rangeSlab[rOff+j] = UintRange{
					Start: tokenId.Start,
					End:   tokenId.End,
				}
				toks[j] = &rangeSlab[rOff+j]
			}
			b.TokenIds = toks
			rOff += nTok
		}

		if nTime := len(approval.OwnershipTimes); nTime > 0 {
			times := ptrSlab[rOff : rOff+nTime : rOff+nTime]
			for j, t := range approval.OwnershipTimes {
				rangeSlab[rOff+j] = UintRange{
					Start: t.Start,
					End:   t.End,
				}
				times[j] = &rangeSlab[rOff+j]
			}
			b.OwnershipTimes = times
			rOff += nTime
		}

		newBalances[outIdx] = b
		outIdx++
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
	if len(balances) == 0 {
		return []*Balance{}, nil
	}
	// Fast path: a single non-zero balance with one valid uint64 tokenId range and one
	// valid uint64 ownershipTime range cannot contain any duplicate/overlapping entries.
	if len(balances) == 1 {
		b := balances[0]
		if b != nil && !b.Amount.IsNil() && !isUintZero(b.Amount) &&
			len(b.TokenIds) == 1 && len(b.OwnershipTimes) == 1 &&
			isValidU64Range(b.TokenIds[0]) && isValidU64Range(b.OwnershipTimes[0]) {
			return balances, nil
		}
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
	const gasPerDetail = uint64(100)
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

type balanceRect2DU64 struct {
	idStart           uint64
	idEnd             uint64
	timeStart         uint64
	timeEnd           uint64
	origTokenId       *UintRange
	origOwnershipTime *UintRange
	amount            sdkmath.Uint
}

func (r *balanceRect2DU64) tokenRange() *UintRange {
	if r.origTokenId != nil {
		return r.origTokenId
	}
	return &UintRange{
		Start: sdkmath.NewUint(r.idStart),
		End:   sdkmath.NewUint(r.idEnd),
	}
}

func (r *balanceRect2DU64) ownershipRange() *UintRange {
	if r.origOwnershipTime != nil {
		return r.origOwnershipTime
	}
	return &UintRange{
		Start: sdkmath.NewUint(r.timeStart),
		End:   sdkmath.NewUint(r.timeEnd),
	}
}

func isValidU64Range(r *UintRange) bool {
	if r == nil || r.Start.IsNil() || r.End.IsNil() {
		return false
	}
	sBI := r.Start.BigIntMut()
	eBI := r.End.BigIntMut()
	return sBI.IsUint64() && eBI.IsUint64() && sBI.Uint64() <= eBI.Uint64()
}

func allValidU64Ranges(ranges []*UintRange) bool {
	for _, r := range ranges {
		if !isValidU64Range(r) {
			return false
		}
	}
	return true
}

func tryCheckU64Balance2DInputs(balances []*Balance, idRanges, times []*UintRange) (totalCurr, totalQuery int, ok bool) {
	if !allValidU64Ranges(idRanges) || !allValidU64Ranges(times) {
		return 0, 0, false
	}
	hi, qCount := bits.Mul64(uint64(len(idRanges)), uint64(len(times)))
	if hi != 0 || qCount > uint64(math.MaxInt) {
		return 0, 0, false
	}
	var cTotal uint64
	for _, b := range balances {
		if b == nil || !allValidU64Ranges(b.TokenIds) || !allValidU64Ranges(b.OwnershipTimes) {
			return 0, 0, false
		}
		hi, cnt := bits.Mul64(uint64(len(b.TokenIds)), uint64(len(b.OwnershipTimes)))
		if hi != 0 {
			return 0, 0, false
		}
		sum, carry := bits.Add64(cTotal, cnt, 0)
		if carry != 0 || sum > uint64(math.MaxInt) {
			return 0, 0, false
		}
		cTotal = sum
	}
	return int(cTotal), int(qCount), true
}

func appendBalanceRectsU64(dst []balanceRect2DU64, tokenIds, ownershipTimes []*UintRange, amount sdkmath.Uint) []balanceRect2DU64 {
	for _, currRange := range tokenIds {
		idStart := currRange.Start.BigIntMut().Uint64()
		idEnd := currRange.End.BigIntMut().Uint64()
		for _, currTime := range ownershipTimes {
			dst = append(dst, balanceRect2DU64{
				idStart:           idStart,
				idEnd:             idEnd,
				timeStart:         currTime.Start.BigIntMut().Uint64(),
				timeEnd:           currTime.End.BigIntMut().Uint64(),
				origTokenId:       currRange,
				origOwnershipTime: currTime,
				amount:            amount,
			})
		}
	}
	return dst
}

func overlapRangeU64(rmStart, rmEnd uint64, rmOrig *UintRange, baseStart, baseEnd uint64, baseOrig *UintRange) (start, end uint64, orig *UintRange, ok bool) {
	if rmEnd < baseStart || rmStart > baseEnd {
		return 0, 0, nil, false
	}
	if rmStart <= baseStart && rmEnd >= baseEnd {
		return baseStart, baseEnd, baseOrig, true
	}
	if rmStart > baseStart && rmEnd < baseEnd {
		return rmStart, rmEnd, rmOrig, true
	}
	if rmStart > baseStart {
		end = rmEnd
		if end > baseEnd {
			end = baseEnd
		}
		return rmStart, end, nil, true
	}
	start = rmStart
	if start < baseStart {
		start = baseStart
	}
	return start, rmEnd, nil, true
}

func removeRangeU64(rmStart, rmEnd uint64, rmOrig *UintRange, baseStart, baseEnd uint64, baseOrig *UintRange) (
	rem0S, rem0E uint64,
	rem1S, rem1E uint64,
	remLen int,
	ovS, ovE uint64,
	ovOrig *UintRange,
	hasOv bool,
) {
	if rmEnd < baseStart || rmStart > baseEnd {
		return baseStart, baseEnd, 0, 0, 1, 0, 0, nil, false
	}
	if rmStart <= baseStart && rmEnd >= baseEnd {
		return 0, 0, 0, 0, 0, baseStart, baseEnd, baseOrig, true
	}
	startGT := rmStart > baseStart
	endLT := rmEnd < baseEnd
	if startGT && endLT {
		return baseStart, rmStart - 1, rmEnd + 1, baseEnd, 2, rmStart, rmEnd, rmOrig, true
	}
	if startGT {
		end := rmEnd
		if end > baseEnd {
			end = baseEnd
		}
		return baseStart, rmStart - 1, 0, 0, 1, rmStart, end, nil, true
	}
	start := rmStart
	if start < baseStart {
		start = baseStart
	}
	return rmEnd + 1, baseEnd, 0, 0, 1, start, rmEnd, nil, true
}

func overlapRect2DU64(toRemove, base *balanceRect2DU64) (balanceRect2DU64, bool) {
	idS, idE, idOrig, ok := overlapRangeU64(toRemove.idStart, toRemove.idEnd, toRemove.origTokenId, base.idStart, base.idEnd, base.origTokenId)
	if !ok {
		return balanceRect2DU64{}, false
	}
	tS, tE, tOrig, ok := overlapRangeU64(toRemove.timeStart, toRemove.timeEnd, toRemove.origOwnershipTime, base.timeStart, base.timeEnd, base.origOwnershipTime)
	if !ok {
		return balanceRect2DU64{}, false
	}
	return balanceRect2DU64{
		idStart:           idS,
		idEnd:             idE,
		timeStart:         tS,
		timeEnd:           tE,
		origTokenId:       idOrig,
		origOwnershipTime: tOrig,
		amount:            base.amount,
	}, true
}

func removeRect2DU64Into(toRemove, base *balanceRect2DU64, dst []balanceRect2DU64) []balanceRect2DU64 {
	tok0S, tok0E, tok1S, tok1E, tokRemLen, ovTokS, ovTokE, ovTokOrig, ok := removeRangeU64(
		toRemove.idStart, toRemove.idEnd, toRemove.origTokenId,
		base.idStart, base.idEnd, base.origTokenId,
	)
	if !ok {
		return append(dst, *base)
	}
	ow0S, ow0E, ow1S, ow1E, owRemLen, _, _, _, ok := removeRangeU64(
		toRemove.timeStart, toRemove.timeEnd, toRemove.origOwnershipTime,
		base.timeStart, base.timeEnd, base.origOwnershipTime,
	)
	if !ok {
		return append(dst, *base)
	}

	if tokRemLen >= 1 {
		dst = append(dst, balanceRect2DU64{
			idStart:           tok0S,
			idEnd:             tok0E,
			timeStart:         base.timeStart,
			timeEnd:           base.timeEnd,
			origOwnershipTime: base.origOwnershipTime,
			amount:            base.amount,
		})
		if tokRemLen == 2 {
			dst = append(dst, balanceRect2DU64{
				idStart:           tok1S,
				idEnd:             tok1E,
				timeStart:         base.timeStart,
				timeEnd:           base.timeEnd,
				origOwnershipTime: base.origOwnershipTime,
				amount:            base.amount,
			})
		}
	}

	if owRemLen >= 1 {
		dst = append(dst, balanceRect2DU64{
			idStart:     ovTokS,
			idEnd:       ovTokE,
			timeStart:   ow0S,
			timeEnd:     ow0E,
			origTokenId: ovTokOrig,
			amount:      base.amount,
		})
		if owRemLen == 2 {
			dst = append(dst, balanceRect2DU64{
				idStart:     ovTokS,
				idEnd:       ovTokE,
				timeStart:   ow1S,
				timeEnd:     ow1E,
				origTokenId: ovTokOrig,
				amount:      base.amount,
			})
		}
	}

	return dst
}

type balance2DScratch struct {
	overlaps []balanceRect2DU64
	inOld    []balanceRect2DU64
	oldNext  []balanceRect2DU64
	inNew    []balanceRect2DU64
	newNext  []balanceRect2DU64

	// High-water marks of written elements per slice so putBalance2DScratch clears
	// only the prefix actually populated instead of zeroing full slice capacity.
	usedOverlaps int
	usedInOld    int
	usedOldNext  int
	usedInNew    int
	usedNewNext  int
}

const maxPooledBalance2DCap = 256

var balance2DScratchPool = sync.Pool{
	New: func() any {
		return &balance2DScratch{
			overlaps: make([]balanceRect2DU64, 0, 16),
			inOld:    make([]balanceRect2DU64, 0, 16),
			oldNext:  make([]balanceRect2DU64, 0, 16),
			inNew:    make([]balanceRect2DU64, 0, 16),
			newNext:  make([]balanceRect2DU64, 0, 16),
		}
	},
}

func getBalance2DScratch() *balance2DScratch {
	return balance2DScratchPool.Get().(*balance2DScratch)
}

func resetScratchSlice(s *[]balanceRect2DU64, used *int) {
	if cap(*s) > maxPooledBalance2DCap {
		*s = make([]balanceRect2DU64, 0, 16)
		*used = 0
		return
	}
	n := *used
	if l := len(*s); l > n {
		n = l
	}
	if n > 0 {
		clear((*s)[:n])
	}
	*s = (*s)[:0]
	*used = 0
}

func putBalance2DScratch(s *balance2DScratch) {
	resetScratchSlice(&s.overlaps, &s.usedOverlaps)
	resetScratchSlice(&s.inOld, &s.usedInOld)
	resetScratchSlice(&s.oldNext, &s.usedOldNext)
	resetScratchSlice(&s.inNew, &s.usedInNew)
	resetScratchSlice(&s.newNext, &s.usedNewNext)
	balance2DScratchPool.Put(s)
}

// overlapsAndNonOverlaps2DU64 runs the exact 2D (TokenId, OwnershipTime) equivalent of
// GetOverlapsAndNonOverlaps when all 6 remaining dimensions are universal defaults,
// preserving exact ConsumeGas(20, "UniversalRemoveOverlaps") count, order, OOG points,
// and output element ordering with zero UniversalPermissionDetails or AddressList allocations.
// Results are stored in s.overlaps, s.inOld, and s.inNew when hasOverlaps is true; when
// hasOverlaps is false, callers use first/second directly. Returning bool instead of slices
// referencing s allows Go escape analysis to keep balance2DScratch on the stack.
// When meterGas is true, both old and new sets are always updated to preserve exact GasConsumed.
func overlapsAndNonOverlaps2DU64(
	ctx sdk.Context,
	first []balanceRect2DU64,
	second []balanceRect2DU64,
	s *balance2DScratch,
	computeOld bool,
	computeNew bool,
) (hasOverlaps bool) {
	meterGas := !ctx.IsZero()
	var gm storetypes.GasMeter
	if meterGas {
		gm = ctx.GasMeter()
		computeOld = true
		computeNew = true
	}

	if len(s.overlaps) > s.usedOverlaps {
		s.usedOverlaps = len(s.overlaps)
	}
	s.overlaps = s.overlaps[:0]

	pairHi, pairCount := bits.Mul64(uint64(len(first)), uint64(len(second)))
	gasHi, pairGas := bits.Mul64(pairCount, 20)
	batchScan := !meterGas || (pairHi == 0 && gasHi == 0 && canBatchGas(gm, pairGas))

	if batchScan {
		if meterGas && pairGas > 0 {
			gm.ConsumeGas(pairGas, "UniversalRemoveOverlaps")
		}
		if len(first) >= 4 && len(second) >= 4 {
			minIdS, maxIdE := second[0].idStart, second[0].idEnd
			minTS, maxTE := second[0].timeStart, second[0].timeEnd
			for j := 1; j < len(second); j++ {
				r := &second[j]
				if r.idStart < minIdS {
					minIdS = r.idStart
				}
				if r.idEnd > maxIdE {
					maxIdE = r.idEnd
				}
				if r.timeStart < minTS {
					minTS = r.timeStart
				}
				if r.timeEnd > maxTE {
					maxTE = r.timeEnd
				}
			}
			for i := range first {
				oldR := &first[i]
				if oldR.idEnd < minIdS || oldR.idStart > maxIdE || oldR.timeEnd < minTS || oldR.timeStart > maxTE {
					continue
				}
				for j := range second {
					if ov, ok := overlapRect2DU64(&second[j], oldR); ok {
						s.overlaps = append(s.overlaps, ov)
					}
				}
			}
		} else {
			for i := range first {
				oldR := &first[i]
				for j := range second {
					if ov, ok := overlapRect2DU64(&second[j], oldR); ok {
						s.overlaps = append(s.overlaps, ov)
					}
				}
			}
		}
	} else {
		for i := range first {
			oldR := &first[i]
			for j := range second {
				gm.ConsumeGas(20, "UniversalRemoveOverlaps")
				if ov, ok := overlapRect2DU64(&second[j], oldR); ok {
					s.overlaps = append(s.overlaps, ov)
				}
			}
		}
	}

	if len(s.overlaps) > s.usedOverlaps {
		s.usedOverlaps = len(s.overlaps)
	}
	if len(s.overlaps) == 0 {
		return false
	}

	if computeOld {
		if len(s.inOld) > s.usedInOld {
			s.usedInOld = len(s.inOld)
		}
		s.inOld = append(s.inOld[:0], first...)
		if len(s.inOld) > s.usedInOld {
			s.usedInOld = len(s.inOld)
		}
	}
	if computeNew {
		if len(s.inNew) > s.usedInNew {
			s.usedInNew = len(s.inNew)
		}
		s.inNew = append(s.inNew[:0], second...)
		if len(s.inNew) > s.usedInNew {
			s.usedInNew = len(s.inNew)
		}
	}

	for k := range s.overlaps {
		ov := &s.overlaps[k]

		if computeOld {
			if len(s.oldNext) > s.usedOldNext {
				s.usedOldNext = len(s.oldNext)
			}
			s.oldNext = s.oldNext[:0]
			oldHi, oldGas := bits.Mul64(uint64(len(s.inOld)), 20)
			if !meterGas || (oldHi == 0 && canBatchGas(gm, oldGas)) {
				if meterGas && oldGas > 0 {
					gm.ConsumeGas(oldGas, "UniversalRemoveOverlaps")
				}
				for m := range s.inOld {
					s.oldNext = removeRect2DU64Into(ov, &s.inOld[m], s.oldNext)
				}
			} else {
				for m := range s.inOld {
					gm.ConsumeGas(20, "UniversalRemoveOverlaps")
					s.oldNext = removeRect2DU64Into(ov, &s.inOld[m], s.oldNext)
				}
			}
			if len(s.oldNext) > s.usedOldNext {
				s.usedOldNext = len(s.oldNext)
			}
			s.inOld, s.oldNext = s.oldNext, s.inOld
			s.usedInOld, s.usedOldNext = s.usedOldNext, s.usedInOld
		}

		if computeNew {
			if len(s.newNext) > s.usedNewNext {
				s.usedNewNext = len(s.newNext)
			}
			s.newNext = s.newNext[:0]
			newHi, newGas := bits.Mul64(uint64(len(s.inNew)), 20)
			if !meterGas || (newHi == 0 && canBatchGas(gm, newGas)) {
				if meterGas && newGas > 0 {
					gm.ConsumeGas(newGas, "UniversalRemoveOverlaps")
				}
				for m := range s.inNew {
					s.newNext = removeRect2DU64Into(ov, &s.inNew[m], s.newNext)
				}
			} else {
				for m := range s.inNew {
					gm.ConsumeGas(20, "UniversalRemoveOverlaps")
					s.newNext = removeRect2DU64Into(ov, &s.inNew[m], s.newNext)
				}
			}
			if len(s.newNext) > s.usedNewNext {
				s.usedNewNext = len(s.newNext)
			}
			s.inNew, s.newNext = s.newNext, s.inNew
			s.usedInNew, s.usedNewNext = s.usedNewNext, s.usedInNew
		}
	}

	return true
}

func materializeSingleBalanceRect(r *balanceRect2DU64, amount sdkmath.Uint) []*Balance {
	if r.origTokenId != nil && r.origOwnershipTime != nil {
		a := new(singleBalanceAlloc)
		a.tokPtr[0] = r.origTokenId
		a.timePtr[0] = r.origOwnershipTime
		a.bal = Balance{
			Amount:         amount,
			TokenIds:       a.tokPtr[:1:1],
			OwnershipTimes: a.timePtr[:1:1],
		}
		a.ptr[0] = &a.bal
		return a.ptr[:1:1]
	}
	a := new(singleBalanceRangesAlloc)
	rOff := 0
	if r.origTokenId != nil {
		a.tokPtr[0] = r.origTokenId
	} else {
		a.ranges[rOff] = UintRange{Start: newUintFromU64(r.idStart), End: newUintFromU64(r.idEnd)}
		a.tokPtr[0] = &a.ranges[rOff]
		rOff++
	}
	if r.origOwnershipTime != nil {
		a.timePtr[0] = r.origOwnershipTime
	} else {
		a.ranges[rOff] = UintRange{Start: newUintFromU64(r.timeStart), End: newUintFromU64(r.timeEnd)}
		a.timePtr[0] = &a.ranges[rOff]
	}
	a.bal = Balance{
		Amount:         amount,
		TokenIds:       a.tokPtr[:1:1],
		OwnershipTimes: a.timePtr[:1:1],
	}
	a.ptr[0] = &a.bal
	return a.ptr[:1:1]
}

func GetBalancesForIds(ctx sdk.Context, idRanges []*UintRange, times []*UintRange, balances []*Balance) (newBalances []*Balance, err error) {
	if _, totalQuery, ok := tryCheckU64Balance2DInputs(balances, idRanges, times); ok {
		return getBalancesForIdsU64(ctx, idRanges, times, balances, totalQuery)
	}
	return getBalancesForIdsSlow(ctx, idRanges, times, balances)
}

func getBalancesForIdsU64(ctx sdk.Context, idRanges []*UintRange, times []*UintRange, balances []*Balance, totalQuery int) ([]*Balance, error) {
	var firstArr [16]balanceRect2DU64
	first := firstArr[:0]
	for _, balanceObj := range balances {
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		n := len(balanceObj.TokenIds) * len(balanceObj.OwnershipTimes)
		if n > 0 {
			first = slices.Grow(first, n)
			first = appendBalanceRectsU64(first, balanceObj.TokenIds, balanceObj.OwnershipTimes, balanceObj.Amount)
		}
	}

	chargeBalanceExpansion(ctx, len(idRanges), len(times))
	var secondArr [16]balanceRect2DU64
	var second []balanceRect2DU64
	if totalQuery <= len(secondArr) {
		second = secondArr[:0]
	} else {
		second = make([]balanceRect2DU64, 0, totalQuery)
	}
	second = appendBalanceRectsU64(second, idRanges, times, sdkmath.Uint{})

	var (
		scratch        *balance2DScratch
		overlaps       []balanceRect2DU64
		inNewButNotOld []balanceRect2DU64
		ov1x1          [1]balanceRect2DU64
		inNew1x1       [4]balanceRect2DU64
	)
	if len(first) == 1 && len(second) == 1 {
		// Fast 1x1 path: avoids sync.Pool Get/Put and scratch slice clearing while
		// preserving exact UniversalRemoveOverlaps gas metering (20 on miss; 20+20+20 on hit).
		meterGas := !ctx.IsZero()
		var gm storetypes.GasMeter
		if meterGas {
			gm = ctx.GasMeter()
			gm.ConsumeGas(20, "UniversalRemoveOverlaps")
		}
		if ov, ok := overlapRect2DU64(&second[0], &first[0]); ok {
			if meterGas {
				gm.ConsumeGas(20, "UniversalRemoveOverlaps")
				gm.ConsumeGas(20, "UniversalRemoveOverlaps")
			}
			ov1x1[0] = ov
			overlaps = ov1x1[:1]
			inNewButNotOld = removeRect2DU64Into(&ov, &second[0], inNew1x1[:0])
		} else {
			inNewButNotOld = second
		}
	} else {
		scratch = getBalance2DScratch()
		if overlapsAndNonOverlaps2DU64(ctx, first, second, scratch, false, true) {
			overlaps = scratch.overlaps
			inNewButNotOld = scratch.inNew
		} else {
			inNewButNotOld = second
		}
	}

	totalOut := len(overlaps) + len(inNewButNotOld)
	if totalOut == 0 {
		if scratch != nil {
			putBalance2DScratch(scratch)
		}
		return []*Balance{}, nil
	}
	if totalOut == 1 {
		if len(overlaps) == 1 {
			if overlaps[0].amount.IsNil() {
				if scratch != nil {
					putBalance2DScratch(scratch)
				}
				return nil, errorsmod.Wrap(ErrAmountNilInArbitraryValue, "")
			}
			out := materializeSingleBalanceRect(&overlaps[0], overlaps[0].amount)
			if scratch != nil {
				putBalance2DScratch(scratch)
			}
			return out, nil
		}
		out := materializeSingleBalanceRect(&inNewButNotOld[0], zeroBalanceUint)
		if scratch != nil {
			putBalance2DScratch(scratch)
		}
		return out, nil
	}

	// Validate non-nil amounts before allocating output slabs to preserve exact error semantics,
	// and count split ranges so we can allocate all new UintRanges in a single contiguous slab.
	splitRanges := 0
	for i := range overlaps {
		if overlaps[i].amount.IsNil() {
			if scratch != nil {
				putBalance2DScratch(scratch)
			}
			return nil, errorsmod.Wrap(ErrAmountNilInArbitraryValue, "")
		}
		if overlaps[i].origTokenId == nil {
			splitRanges++
		}
		if overlaps[i].origOwnershipTime == nil {
			splitRanges++
		}
	}
	for i := range inNewButNotOld {
		if inNewButNotOld[i].origTokenId == nil {
			splitRanges++
		}
		if inNewButNotOld[i].origOwnershipTime == nil {
			splitRanges++
		}
	}

	fetchedBalances := make([]*Balance, totalOut)
	balSlab := make([]Balance, totalOut)
	ptrSlab := make([]*UintRange, totalOut*2)
	var rangeSlab []UintRange
	if splitRanges > 0 {
		rangeSlab = make([]UintRange, splitRanges)
	}
	rOff := 0
	outIdx := 0
	for i := range overlaps {
		ov := &overlaps[i]
		p := outIdx * 2
		if ov.origTokenId != nil {
			ptrSlab[p] = ov.origTokenId
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(ov.idStart), End: newUintFromU64(ov.idEnd)}
			ptrSlab[p] = &rangeSlab[rOff]
			rOff++
		}
		if ov.origOwnershipTime != nil {
			ptrSlab[p+1] = ov.origOwnershipTime
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(ov.timeStart), End: newUintFromU64(ov.timeEnd)}
			ptrSlab[p+1] = &rangeSlab[rOff]
			rOff++
		}
		balSlab[outIdx] = Balance{
			Amount:         ov.amount,
			TokenIds:       ptrSlab[p : p+1 : p+1],
			OwnershipTimes: ptrSlab[p+1 : p+2 : p+2],
		}
		fetchedBalances[outIdx] = &balSlab[outIdx]
		outIdx++
	}
	for i := range inNewButNotOld {
		detail := &inNewButNotOld[i]
		p := outIdx * 2
		if detail.origTokenId != nil {
			ptrSlab[p] = detail.origTokenId
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(detail.idStart), End: newUintFromU64(detail.idEnd)}
			ptrSlab[p] = &rangeSlab[rOff]
			rOff++
		}
		if detail.origOwnershipTime != nil {
			ptrSlab[p+1] = detail.origOwnershipTime
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(detail.timeStart), End: newUintFromU64(detail.timeEnd)}
			ptrSlab[p+1] = &rangeSlab[rOff]
			rOff++
		}
		balSlab[outIdx] = Balance{
			Amount:         zeroBalanceUint,
			TokenIds:       ptrSlab[p : p+1 : p+1],
			OwnershipTimes: ptrSlab[p+1 : p+2 : p+2],
		}
		fetchedBalances[outIdx] = &balSlab[outIdx]
		outIdx++
	}
	if scratch != nil {
		putBalance2DScratch(scratch)
	}
	return fetchedBalances, nil
}

func getBalancesForIdsSlow(ctx sdk.Context, idRanges []*UintRange, times []*UintRange, balances []*Balance) (newBalances []*Balance, err error) {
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
	if len(transferBalancesToCheck) == 0 {
		return []*Balance{}, nil
	}
	if len(transferBalancesToCheck) == 1 {
		balance := transferBalancesToCheck[0]
		prevAmount := balance.Amount
		fetchedBalances, err := GetBalancesForIds(ctx, balance.TokenIds, balance.OwnershipTimes, maxPossible)
		if err != nil {
			return nil, err
		}
		for _, fetchedBalance := range fetchedBalances {
			if fetchedBalance.Amount.GT(prevAmount) {
				fetchedBalance.Amount = prevAmount
			}
		}
		return fetchedBalances, nil
	}

	newBalances := []*Balance{}
	for _, balance := range transferBalancesToCheck {
		prevAmount := balance.Amount

		fetchedBalances, err := GetBalancesForIds(ctx, balance.TokenIds, balance.OwnershipTimes, maxPossible)
		if err != nil {
			return nil, err
		}

		for _, fetchedBalance := range fetchedBalances {
			// Take min amount in place on the freshly allocated Balance from GetBalancesForIds.
			if fetchedBalance.Amount.GT(prevAmount) {
				fetchedBalance.Amount = prevAmount
			}
		}
		newBalances = append(newBalances, fetchedBalances...)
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
	if _, totalDel, ok := tryCheckU64Balance2DInputs(balances, rangesToDelete, timesToDelete); ok {
		return deleteBalancesU64(ctx, rangesToDelete, timesToDelete, balances, totalDel)
	}
	return deleteBalancesSlow(ctx, rangesToDelete, timesToDelete, balances)
}

func deleteBalancesU64(ctx sdk.Context, rangesToDelete []*UintRange, timesToDelete []*UintRange, balances []*Balance, totalDel int) ([]*Balance, error) {
	if len(balances) == 0 {
		return []*Balance{}, nil
	}

	var (
		delArr        [16]balanceRect2DU64
		toDelete      []balanceRect2DU64
		toDeleteReady bool
	)

	var currArr [16]balanceRect2DU64
	currBuf := currArr[:0]
	var scratch *balance2DScratch
	var outArr [16]balanceRect2DU64
	var outRects []balanceRect2DU64
	if len(balances) <= len(outArr) {
		outRects = outArr[:0]
	} else {
		outRects = make([]balanceRect2DU64, 0, len(balances))
	}

	meterGas := !ctx.IsZero()
	var gm storetypes.GasMeter
	if meterGas {
		gm = ctx.GasMeter()
	}

	for _, balanceObj := range balances {
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		n := len(balanceObj.TokenIds) * len(balanceObj.OwnershipTimes)
		currBuf = currBuf[:0]
		if n > 0 {
			currBuf = slices.Grow(currBuf, n)
			currBuf = appendBalanceRectsU64(currBuf, balanceObj.TokenIds, balanceObj.OwnershipTimes, balanceObj.Amount)
		}

		chargeBalanceExpansion(ctx, len(rangesToDelete), len(timesToDelete))
		if !toDeleteReady {
			if totalDel <= len(delArr) {
				toDelete = delArr[:0]
			} else {
				toDelete = make([]balanceRect2DU64, 0, totalDel)
			}
			toDelete = appendBalanceRectsU64(toDelete, rangesToDelete, timesToDelete, sdkmath.Uint{})
			toDeleteReady = true
		}

		if len(currBuf) == 1 && len(toDelete) == 1 {
			if meterGas {
				gm.ConsumeGas(20, "UniversalRemoveOverlaps")
			}
			if ov, ok := overlapRect2DU64(&toDelete[0], &currBuf[0]); ok {
				if meterGas {
					gm.ConsumeGas(20, "UniversalRemoveOverlaps")
					gm.ConsumeGas(20, "UniversalRemoveOverlaps")
				}
				outRects = removeRect2DU64Into(&ov, &currBuf[0], outRects)
			} else {
				outRects = append(outRects, currBuf[0])
			}
			continue
		}

		if scratch == nil {
			scratch = getBalance2DScratch()
		}
		if overlapsAndNonOverlaps2DU64(ctx, currBuf, toDelete, scratch, true, false) {
			outRects = append(outRects, scratch.inOld...)
		} else {
			outRects = append(outRects, currBuf...)
		}
	}
	if scratch != nil {
		putBalance2DScratch(scratch)
	}

	if len(outRects) == 0 {
		return []*Balance{}, nil
	}
	if len(outRects) == 1 {
		return materializeSingleBalanceRect(&outRects[0], outRects[0].amount), nil
	}

	splitRanges := 0
	for i := range outRects {
		if outRects[i].origTokenId == nil {
			splitRanges++
		}
		if outRects[i].origOwnershipTime == nil {
			splitRanges++
		}
	}

	newBalances := make([]*Balance, len(outRects))
	balSlab := make([]Balance, len(outRects))
	ptrSlab := make([]*UintRange, len(outRects)*2)
	var rangeSlab []UintRange
	if splitRanges > 0 {
		rangeSlab = make([]UintRange, splitRanges)
	}
	rOff := 0
	for i := range outRects {
		rem := &outRects[i]
		p := i * 2
		if rem.origTokenId != nil {
			ptrSlab[p] = rem.origTokenId
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(rem.idStart), End: newUintFromU64(rem.idEnd)}
			ptrSlab[p] = &rangeSlab[rOff]
			rOff++
		}
		if rem.origOwnershipTime != nil {
			ptrSlab[p+1] = rem.origOwnershipTime
		} else {
			rangeSlab[rOff] = UintRange{Start: newUintFromU64(rem.timeStart), End: newUintFromU64(rem.timeEnd)}
			ptrSlab[p+1] = &rangeSlab[rOff]
			rOff++
		}
		balSlab[i] = Balance{
			Amount:         rem.amount,
			TokenIds:       ptrSlab[p : p+1 : p+1],
			OwnershipTimes: ptrSlab[p+1 : p+2 : p+2],
		}
		newBalances[i] = &balSlab[i]
	}

	return newBalances, nil
}

func deleteBalancesSlow(ctx sdk.Context, rangesToDelete []*UintRange, timesToDelete []*UintRange, balances []*Balance) ([]*Balance, error) {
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
	nonZeroCount := 0
	for _, balance := range newBalancesToSet {
		if balance.Amount.GT(zeroBalanceUint) {
			nonZeroCount++
		}
	}
	if nonZeroCount == 0 {
		return balances, nil
	}

	if nonZeroCount == len(newBalancesToSet) {
		balances = append(balances, newBalancesToSet...)
	} else {
		balances = slices.Grow(balances, nonZeroCount)
		for _, balance := range newBalancesToSet {
			if balance.Amount.GT(zeroBalanceUint) {
				balances = append(balances, balance)
			}
		}
	}

	if len(balances) == 1 {
		b := balances[0]
		if len(b.OwnershipTimes) == 1 && len(b.TokenIds) == 1 {
			a := new(singleSetBalanceAlloc)
			ot := b.OwnershipTimes[0]
			a.ranges[0] = UintRange{Start: ot.Start, End: ot.End}
			a.ptrs[0] = &a.ranges[0]
			b.OwnershipTimes = a.ptrs[0:1:1]

			tk := b.TokenIds[0]
			a.ranges[1] = UintRange{Start: tk.Start, End: tk.End}
			a.ptrs[1] = &a.ranges[1]
			b.TokenIds = a.ptrs[1:2:2]

			a.out[0] = b
			return a.out[:1:1], nil
		}
	}

	var err error

	// Pre-count single-element range slices so we can allocate all n==1 range copies
	// into two contiguous slabs (with [a:b:b] capacity caps) instead of 4 heap allocs per balance.
	singleRangeCount := 0
	for _, balance := range balances {
		if len(balance.OwnershipTimes) == 1 {
			singleRangeCount++
		}
		if len(balance.TokenIds) == 1 {
			singleRangeCount++
		}
	}
	var rangeSlab []UintRange
	var ptrSlab []*UintRange
	if singleRangeCount > 0 {
		rangeSlab = make([]UintRange, singleRangeCount)
		ptrSlab = make([]*UintRange, singleRangeCount)
	}
	rOff := 0

	// Little clean up to start. We sort and if we have adjacent (note not intersecting), we merge them.
	for _, balance := range balances {
		if len(balance.OwnershipTimes) == 1 {
			r := balance.OwnershipTimes[0]
			rangeSlab[rOff] = UintRange{Start: r.Start, End: r.End}
			ptrSlab[rOff] = &rangeSlab[rOff]
			balance.OwnershipTimes = ptrSlab[rOff : rOff+1 : rOff+1]
			rOff++
		} else {
			balance.OwnershipTimes, err = SortUintRangesAndMerge(balance.OwnershipTimes, false)
			if err != nil {
				return nil, err
			}
		}

		if len(balance.TokenIds) == 1 {
			r := balance.TokenIds[0]
			rangeSlab[rOff] = UintRange{Start: r.Start, End: r.End}
			ptrSlab[rOff] = &rangeSlab[rOff]
			balance.TokenIds = ptrSlab[rOff : rOff+1 : rOff+1]
			rOff++
		} else {
			balance.TokenIds, err = SortUintRangesAndMerge(balance.TokenIds, false)
			if err != nil {
				return nil, err
			}
		}
	}

	// Sort deterministically by (Amount, TokenIds, OwnershipTimes)
	slices.SortFunc(balances, compareBalancesOrder)

	// See if we can merge on a cross-balance level.
	// Because balances is sorted ascending by Amount, newBalances[0].Amount is always
	// the minimum Amount in balances. Any entry with currBalance.Amount > minAmount
	// immediately breaks on newBalances[0] in the canonical loop and is appended as-is.
	// Within the minAmount prefix, maintain deterministic key -> sorted-indices maps so
	// cross-balance lookup is O(R) instead of O(n * R) while picking the exact smallest
	// matching index in newBalances.
	minAmount := balances[0].Amount
	sameAmountEnd := 1
	for sameAmountEnd < len(balances) && balances[sameAmountEnd].Amount.Equal(minAmount) {
		sameAmountEnd++
	}

	newBalances := make([]*Balance, 0, len(balances))
	if sameAmountEnd <= 8 {
		for i := 0; i < sameAmountEnd; i++ {
			currBalance := balances[i]

			merged := false
			for _, existingBalance := range newBalances {
				if compareSlices(currBalance.TokenIds, existingBalance.TokenIds) {
					existingBalance.OwnershipTimes = mergeNormalizedUintRanges(existingBalance.OwnershipTimes, currBalance.OwnershipTimes)
					merged = true
					break
				} else if compareSlices(currBalance.OwnershipTimes, existingBalance.OwnershipTimes) {
					existingBalance.TokenIds = mergeNormalizedUintRanges(existingBalance.TokenIds, currBalance.TokenIds)
					merged = true
					break
				}
			}

			if !merged {
				newBalances = append(newBalances, currBalance)
			}
		}
	} else {
		byTokenIds := newRangeIndex(sameAmountEnd)
		byOwnershipTimes := newRangeIndex(sameAmountEnd)
		tokRefs := make([]rangeKeyRef, 0, sameAmountEnd)
		ownRefs := make([]rangeKeyRef, 0, sameAmountEnd)
		var tokBuf, ownBuf []byte

		for i := 0; i < sameAmountEnd; i++ {
			currBalance := balances[i]

			tokSingle, tokIsSingle := trySingleUint64RangeKey(currBalance.TokenIds)
			var idxT int
			if tokIsSingle {
				idxT = byTokenIds.minSingle(tokSingle)
			} else {
				tokBuf = encodeUintRangesKey(tokBuf[:0], currBalance.TokenIds)
				idxT = byTokenIds.minEncoded(tokBuf)
			}

			ownSingle, ownIsSingle := trySingleUint64RangeKey(currBalance.OwnershipTimes)
			var idxO int
			if ownIsSingle {
				idxO = byOwnershipTimes.minSingle(ownSingle)
			} else {
				ownBuf = encodeUintRangesKey(ownBuf[:0], currBalance.OwnershipTimes)
				idxO = byOwnershipTimes.minEncoded(ownBuf)
			}

			if idxT == math.MaxInt && idxO == math.MaxInt {
				newIdx := len(newBalances)
				newBalances = append(newBalances, currBalance)

				var tRef rangeKeyRef
				if tokIsSingle {
					tRef = rangeKeyRef{isSingle: true, single: tokSingle}
					byTokenIds.addSingle(tokSingle, newIdx)
				} else {
					tk := string(tokBuf)
					tRef = rangeKeyRef{encoded: tk}
					byTokenIds.addEncoded(tk, newIdx)
				}
				tokRefs = append(tokRefs, tRef)

				var oRef rangeKeyRef
				if ownIsSingle {
					oRef = rangeKeyRef{isSingle: true, single: ownSingle}
					byOwnershipTimes.addSingle(ownSingle, newIdx)
				} else {
					ok := string(ownBuf)
					oRef = rangeKeyRef{encoded: ok}
					byOwnershipTimes.addEncoded(ok, newIdx)
				}
				ownRefs = append(ownRefs, oRef)
			} else if idxT <= idxO {
				existingBalance := newBalances[idxT]
				existingBalance.OwnershipTimes = mergeNormalizedUintRanges(existingBalance.OwnershipTimes, currBalance.OwnershipTimes)
				oldRef := ownRefs[idxT]
				if newSingle, ok := trySingleUint64RangeKey(existingBalance.OwnershipTimes); ok {
					if !oldRef.isSingle || oldRef.single != newSingle {
						byOwnershipTimes.removeRef(oldRef, idxT)
						newRef := rangeKeyRef{isSingle: true, single: newSingle}
						ownRefs[idxT] = newRef
						byOwnershipTimes.addSingle(newSingle, idxT)
					}
				} else {
					ownBuf = encodeUintRangesKey(ownBuf[:0], existingBalance.OwnershipTimes)
					if oldRef.isSingle || string(ownBuf) != oldRef.encoded {
						byOwnershipTimes.removeRef(oldRef, idxT)
						newKey := string(ownBuf)
						ownRefs[idxT] = rangeKeyRef{encoded: newKey}
						byOwnershipTimes.addEncoded(newKey, idxT)
					}
				}
			} else {
				existingBalance := newBalances[idxO]
				existingBalance.TokenIds = mergeNormalizedUintRanges(existingBalance.TokenIds, currBalance.TokenIds)
				oldRef := tokRefs[idxO]
				if newSingle, ok := trySingleUint64RangeKey(existingBalance.TokenIds); ok {
					if !oldRef.isSingle || oldRef.single != newSingle {
						byTokenIds.removeRef(oldRef, idxO)
						newRef := rangeKeyRef{isSingle: true, single: newSingle}
						tokRefs[idxO] = newRef
						byTokenIds.addSingle(newSingle, idxO)
					}
				} else {
					tokBuf = encodeUintRangesKey(tokBuf[:0], existingBalance.TokenIds)
					if oldRef.isSingle || string(tokBuf) != oldRef.encoded {
						byTokenIds.removeRef(oldRef, idxO)
						newKey := string(tokBuf)
						tokRefs[idxO] = rangeKeyRef{encoded: newKey}
						byTokenIds.addEncoded(newKey, idxO)
					}
				}
			}
		}
	}

	if sameAmountEnd < len(balances) {
		newBalances = append(newBalances, balances[sameAmountEnd:]...)
	}

	return newBalances, err
}

type singleRangeKey struct {
	start uint64
	end   uint64
}

type rangeKeyRef struct {
	isSingle bool
	single   singleRangeKey
	encoded  string
}

func trySingleUint64RangeKey(ranges []*UintRange) (singleRangeKey, bool) {
	if len(ranges) != 1 || ranges[0] == nil || ranges[0].Start.IsNil() || ranges[0].End.IsNil() {
		return singleRangeKey{}, false
	}
	sBI := ranges[0].Start.BigIntMut()
	eBI := ranges[0].End.BigIntMut()
	if !sBI.IsUint64() || !eBI.IsUint64() {
		return singleRangeKey{}, false
	}
	return singleRangeKey{start: sBI.Uint64(), end: eBI.Uint64()}, true
}

// rangeIndex maps canonical UintRange slice keys to their smallest index in newBalances,
// avoiding string and bucket-slice allocations for the common single-range uint64 case.
type rangeIndex struct {
	singleMin      map[singleRangeKey]int
	singleOverflow map[singleRangeKey][]int
	strMin         map[string]int
	strOverflow    map[string][]int
}

func newRangeIndex(hint int) rangeIndex {
	return rangeIndex{
		singleMin: make(map[singleRangeKey]int, hint),
	}
}

func (ri *rangeIndex) minSingle(k singleRangeKey) int {
	if idx, ok := ri.singleMin[k]; ok {
		return idx
	}
	return math.MaxInt
}

func (ri *rangeIndex) minEncoded(buf []byte) int {
	if ri.strMin == nil {
		return math.MaxInt
	}
	if idx, ok := ri.strMin[string(buf)]; ok {
		return idx
	}
	return math.MaxInt
}

func (ri *rangeIndex) addSingle(k singleRangeKey, idx int) {
	cur, ok := ri.singleMin[k]
	if !ok {
		ri.singleMin[k] = idx
		return
	}
	if ri.singleOverflow == nil {
		ri.singleOverflow = make(map[singleRangeKey][]int)
	}
	if idx < cur {
		ri.singleMin[k] = idx
		ri.singleOverflow[k] = insertSortedIdx(ri.singleOverflow[k], cur)
	} else {
		ri.singleOverflow[k] = insertSortedIdx(ri.singleOverflow[k], idx)
	}
}

func (ri *rangeIndex) addEncoded(k string, idx int) {
	if ri.strMin == nil {
		ri.strMin = make(map[string]int)
	}
	cur, ok := ri.strMin[k]
	if !ok {
		ri.strMin[k] = idx
		return
	}
	if ri.strOverflow == nil {
		ri.strOverflow = make(map[string][]int)
	}
	if idx < cur {
		ri.strMin[k] = idx
		ri.strOverflow[k] = insertSortedIdx(ri.strOverflow[k], cur)
	} else {
		ri.strOverflow[k] = insertSortedIdx(ri.strOverflow[k], idx)
	}
}

func (ri *rangeIndex) removeRef(ref rangeKeyRef, idx int) {
	if ref.isSingle {
		cur, ok := ri.singleMin[ref.single]
		if !ok {
			return
		}
		if cur == idx {
			ov := ri.singleOverflow[ref.single]
			if len(ov) == 0 {
				delete(ri.singleMin, ref.single)
			} else {
				ri.singleMin[ref.single] = ov[0]
				if len(ov) == 1 {
					delete(ri.singleOverflow, ref.single)
				} else {
					ri.singleOverflow[ref.single] = ov[1:]
				}
			}
			return
		}
		if ri.singleOverflow != nil {
			removeIdxFromSingleBucket(ri.singleOverflow, ref.single, idx)
		}
		return
	}
	if ri.strMin == nil {
		return
	}
	cur, ok := ri.strMin[ref.encoded]
	if !ok {
		return
	}
	if cur == idx {
		ov := ri.strOverflow[ref.encoded]
		if len(ov) == 0 {
			delete(ri.strMin, ref.encoded)
		} else {
			ri.strMin[ref.encoded] = ov[0]
			if len(ov) == 1 {
				delete(ri.strOverflow, ref.encoded)
			} else {
				ri.strOverflow[ref.encoded] = ov[1:]
			}
		}
		return
	}
	if ri.strOverflow != nil {
		removeIdxFromBucket(ri.strOverflow, ref.encoded, idx)
	}
}

func insertSortedIdx(bucket []int, idx int) []int {
	pos := len(bucket)
	for pos > 0 && bucket[pos-1] > idx {
		pos--
	}
	bucket = append(bucket, 0)
	copy(bucket[pos+1:], bucket[pos:])
	bucket[pos] = idx
	return bucket
}

func removeIdxFromSingleBucket(index map[singleRangeKey][]int, key singleRangeKey, idx int) {
	bucket := index[key]
	for i, v := range bucket {
		if v == idx {
			copy(bucket[i:], bucket[i+1:])
			bucket = bucket[:len(bucket)-1]
			if len(bucket) == 0 {
				delete(index, key)
			} else {
				index[key] = bucket
			}
			return
		}
	}
}

func removeIdxFromBucket(index map[string][]int, key string, idx int) {
	bucket := index[key]
	for i, v := range bucket {
		if v == idx {
			copy(bucket[i:], bucket[i+1:])
			bucket = bucket[:len(bucket)-1]
			if len(bucket) == 0 {
				delete(index, key)
			} else {
				index[key] = bucket
			}
			return
		}
	}
}

// encodeUintRangesKey writes a canonical, collision-free binary representation of ranges
// into buf, preserving nil-vs-empty slice distinction to match compareSlices exactly.
func encodeUintRangesKey(buf []byte, ranges []*UintRange) []byte {
	if ranges == nil {
		return append(buf, 0)
	}
	buf = append(buf, 1)
	buf = binary.LittleEndian.AppendUint64(buf, uint64(len(ranges)))
	for _, r := range ranges {
		if r == nil {
			buf = append(buf, 0)
			continue
		}
		buf = append(buf, 1)
		buf = encodeUintKey(buf, r.Start)
		buf = encodeUintKey(buf, r.End)
	}
	return buf
}

func encodeUintKey(buf []byte, u sdkmath.Uint) []byte {
	if u.IsNil() {
		return append(buf, 0)
	}
	bi := u.BigIntMut()
	if bi.IsUint64() {
		buf = append(buf, 1)
		return binary.LittleEndian.AppendUint64(buf, bi.Uint64())
	}
	buf = append(buf, 2)
	b := bi.Bytes()
	buf = binary.LittleEndian.AppendUint16(buf, uint16(len(b)))
	return append(buf, b...)
}

// mergeNormalizedUintRanges merges two already-normalized (sorted, non-overlapping,
// non-adjacent) UintRange slices into the exact canonical result produced by
// SortUintRangesAndMergeAdjacentAndIntersecting(append(existing, incoming...)).
// When incoming starts at or after existing's tail (the common case in SetBalances
// after deterministic sorting), it performs an O(len(incoming)) tail-merge in place
// instead of re-sorting and cloning the entire slice on every merge step.
func mergeNormalizedUintRanges(existing, incoming []*UintRange) []*UintRange {
	if len(incoming) == 0 {
		return existing
	}
	if len(existing) == 0 {
		return DeepCopyRanges(incoming)
	}

	tail := existing[len(existing)-1]
	head := incoming[0]
	if tail.Start.GT(tail.End) || head.Start.LT(tail.Start) {
		return SortUintRangesAndMergeAdjacentAndIntersecting(append(existing, incoming...))
	}

	// Verify incoming has no inverted ranges before mutating tail in place.
	for _, r := range incoming {
		if r.Start.GT(r.End) {
			return SortUintRangesAndMergeAdjacentAndIntersecting(append(existing, incoming...))
		}
	}

	for j, curr := range incoming {
		if curr.End.LTE(tail.End) {
			continue
		}
		if hasGapBetweenRanges(tail.End, curr.Start) {
			rem := incoming[j:]
			if len(rem) == 1 {
				existing = append(existing, CreateUintRange(rem[0].Start, rem[0].End))
			} else {
				slab := make([]UintRange, len(rem))
				existing = slices.Grow(existing, len(rem))
				for k, r := range rem {
					slab[k] = UintRange{Start: r.Start, End: r.End}
					existing = append(existing, &slab[k])
				}
			}
			break
		}
		tail.End = curr.End
	}
	return existing
}

// hasGapBetweenRanges reports whether currStart > tailEnd + 1 without ever
// computing tailEnd + 1 (avoiding uint64/uint256 overflow at boundary values).
func hasGapBetweenRanges(tailEnd, currStart sdkmath.Uint) bool {
	if teBI, csBI := tailEnd.BigIntMut(), currStart.BigIntMut(); teBI.IsUint64() && csBI.IsUint64() {
		te := teBI.Uint64()
		cs := csBI.Uint64()
		return cs > te && cs-1 > te
	}
	return currStart.GT(tailEnd) && currStart.Sub(oneBalanceUint).GT(tailEnd)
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
	if cmp := cmpUint(a.Amount, b.Amount); cmp != 0 {
		return cmp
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
		if cmp := cmpUint(a[i].Start, b[i].Start); cmp != 0 {
			return cmp
		}
		if cmp := cmpUint(a[i].End, b[i].End); cmp != 0 {
			return cmp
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

// ComputeRecurringInterval resolves the active recurring ownership interval at timestamp `now`.
//
// Two strictly disjoint windows are supported (enforced by chargePeriodLength + gracePeriodLength < intervalLength
// whenever gracePeriodLength > 0):
//   - Pre-charge window for target interval k: [start_k - chargePeriodLength, start_k)
//     (includes interval 0 when now < startTime and now >= startTime - chargePeriodLength).
//   - Post-expiry grace window for current interval k (only when gracePeriodLength > 0):
//     [start_k, start_k + gracePeriodLength] inclusive.
//
// Returns (targetInterval, intervalStart, intervalEnd, nil) where intervalEnd = intervalStart + intervalLength - 1,
// or ErrOutsideChargePeriod if `now` does not fall inside either window.
func ComputeRecurringInterval(
	now sdkmath.Uint,
	rot *RecurringOwnershipTimes,
) (targetInterval sdkmath.Uint, intervalStart sdkmath.Uint, intervalEnd sdkmath.Uint, err error) {
	if now.IsNil() {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrUintUnititialized, "recurring ownership times current timestamp is nil")
	}
	if rot == nil || rot.IntervalLength.IsNil() || isUintZero(rot.IntervalLength) {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrInvalidRequest, "recurring ownership times interval length must be positive")
	}
	if rot.StartTime.IsNil() || rot.ChargePeriodLength.IsNil() {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrUintUnititialized, "recurring ownership times has nil field")
	}

	startTime := rot.StartTime
	intervalLength := rot.IntervalLength
	chargePeriodLength := rot.ChargePeriodLength
	gracePeriodLength := zeroBalanceUint
	if !rot.GracePeriodLength.IsNil() {
		gracePeriodLength = rot.GracePeriodLength
	}

	if !isUintZero(gracePeriodLength) {
		combinedWindow, addErr := safeUintAdd(chargePeriodLength, gracePeriodLength)
		if addErr != nil || combinedWindow.GTE(intervalLength) {
			return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrInvalidRequest, "chargePeriodLength + gracePeriodLength must be strictly less than intervalLength")
		}
	}

	// Handle pre-charge for interval 0 before startTime.
	if now.LT(startTime) {
		if chargePeriodLength.GT(startTime) {
			return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
		}
		firstChargeTime := startTime.Sub(chargePeriodLength)
		if now.GTE(firstChargeTime) && now.LT(startTime) {
			endTime, endErr := safeUintAddSubOne(startTime, intervalLength)
			if endErr != nil {
				return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, endErr
			}
			return zeroBalanceUint, startTime, endTime, nil
		}
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
	}

	// 1. Determine current interval index: currInterval = (now - startTime) / intervalLength.
	currInterval := now.Sub(startTime).Quo(intervalLength)

	// 2. Check post-expiry grace window for currInterval when gracePeriodLength > 0:
	//    [currStart, currStart + gracePeriodLength] inclusive.
	if !isUintZero(gracePeriodLength) {
		currOffset, mulErr := safeUintMul(intervalLength, currInterval)
		if mulErr != nil {
			return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, mulErr
		}
		currStart, addErr := safeUintAdd(startTime, currOffset)
		if addErr != nil {
			return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, addErr
		}
		graceEnd, addErr := safeUintAdd(currStart, gracePeriodLength)
		if addErr != nil {
			return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, addErr
		}
		if now.GTE(currStart) && now.LTE(graceEnd) {
			currEnd, endErr := safeUintAddSubOne(currStart, intervalLength)
			if endErr != nil {
				return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, endErr
			}
			return currInterval, currStart, currEnd, nil
		}
	}

	// 3. Check pre-charge window for nextInterval = currInterval + 1:
	//    [nextStart - chargePeriodLength, nextStart).
	nextInterval, addErr := safeUintAdd(currInterval, oneBalanceUint)
	if addErr != nil {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, addErr
	}
	intervalOffset, mulErr := safeUintMul(intervalLength, nextInterval)
	if mulErr != nil {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, mulErr
	}
	newStartTime, addErr := safeUintAdd(startTime, intervalOffset)
	if addErr != nil {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, addErr
	}
	newEndTime, endErr := safeUintAddSubOne(newStartTime, intervalLength)
	if endErr != nil {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, endErr
	}
	if chargePeriodLength.GT(newStartTime) {
		return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
	}
	chargeAfterTime := newStartTime.Sub(chargePeriodLength)

	if now.GTE(chargeAfterTime) && now.LT(newStartTime) {
		return nextInterval, newStartTime, newEndTime, nil
	}

	return zeroBalanceUint, zeroBalanceUint, zeroBalanceUint, errorsmod.Wrapf(ErrOutsideChargePeriod, "outside charge period")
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

	var overrideTimestamp sdkmath.Uint
	var overrideTokenIds []*UintRange
	if precalculationOptions != nil {
		overrideTimestamp = precalculationOptions.OverrideTimestamp
		overrideTokenIds = precalculationOptions.TokenIdsOverride
	}
	balances := DeepCopyBalances(startBalances)
	now := sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))

	var (
		recurringReady     bool
		recurringStart     sdkmath.Uint
		recurringEnd       sdkmath.Uint
		timeOffsetReady    bool
		timeOffset         sdkmath.Uint
		tokenIdOffsetReady bool
		tokenIdOffset      sdkmath.Uint
		overrideTokenValid bool
	)

	for _, startBalance := range balances {
		if recurringOwnershipTimes != nil && (!recurringOwnershipTimes.IntervalLength.IsNil() && !isUintZero(recurringOwnershipTimes.IntervalLength)) {
			if !recurringReady {
				var err error
				_, recurringStart, recurringEnd, err = ComputeRecurringInterval(now, recurringOwnershipTimes)
				if err != nil {
					return balances, err
				}
				recurringReady = true
			}
			startBalance.OwnershipTimes = []*UintRange{
				{
					Start: recurringStart,
					End:   recurringEnd,
				},
			}
		} else if durationFromTimestamp.IsNil() || isUintZero(durationFromTimestamp) {
			if !timeOffsetReady {
				var err error
				timeOffset, err = safeUintMul(numIncrements, incrementOwnershipTimesBy)
				if err != nil {
					return balances, err
				}
				timeOffsetReady = true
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
			if allowOverrideTimestamp && !overrideTimestamp.IsNil() && overrideTimestamp.GT(zeroBalanceUint) {
				if !overrideTimestamp.BigIntMut().IsUint64() {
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
			if !overrideTokenValid {
				// Verify that the token IDs are valid

				// 1. Check size == 1
				if len(overrideTokenIds) != 1 || overrideTokenIds[0] == nil {
					return balances, errorsmod.Wrapf(ErrInvalidTokenIds, "invalid token IDs override (length != 1)")
				}

				if overrideTokenIds[0].Start.IsNil() || overrideTokenIds[0].End.IsNil() {
					return balances, errorsmod.Wrapf(ErrUintUnititialized, "invalid token IDs override (nil start or end)")
				}

				if isUintZero(overrideTokenIds[0].Start) || !overrideTokenIds[0].Start.BigIntMut().IsUint64() || !overrideTokenIds[0].End.BigIntMut().IsUint64() {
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
				overrideTokenValid = true
			}

			startBalance.TokenIds = overrideTokenIds
		} else {
			if !tokenIdOffsetReady {
				var err error
				tokenIdOffset, err = safeUintMul(numIncrements, incrementTokenIdsBy)
				if err != nil {
					return balances, err
				}
				tokenIdOffsetReady = true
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
		return zeroBalanceUint, errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	aBI, bBI := a.BigIntMut(), b.BigIntMut()
	if !aBI.IsUint64() || !bBI.IsUint64() {
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint addition overflow")
	}
	sum, carry := bits.Add64(aBI.Uint64(), bBI.Uint64(), 0)
	if carry != 0 {
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint addition overflow")
	}
	return newUintFromU64(sum), nil
}

func safeUintMul(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return zeroBalanceUint, errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	aBI, bBI := a.BigIntMut(), b.BigIntMut()
	if aBI.Sign() == 0 || bBI.Sign() == 0 {
		return zeroBalanceUint, nil
	}
	if !aBI.IsUint64() || !bBI.IsUint64() {
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint multiplication overflow")
	}
	hi, lo := bits.Mul64(aBI.Uint64(), bBI.Uint64())
	if hi != 0 {
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint multiplication overflow")
	}
	return newUintFromU64(lo), nil
}

func safeUintAddSubOne(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return zeroBalanceUint, errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	aBI, bBI := a.BigIntMut(), b.BigIntMut()
	if aBI.IsUint64() && bBI.IsUint64() {
		av, bv := aBI.Uint64(), bBI.Uint64()
		sum, carry := bits.Add64(av, bv, 0)
		if carry == 0 {
			if sum == 0 {
				return zeroBalanceUint, errorsmod.Wrap(ErrUnderflow, "uint subtraction underflow")
			}
			return newUintFromU64(sum - 1), nil
		}
		if carry == 1 && sum == 0 {
			// a + b == 2^64, so (a + b) - 1 == math.MaxUint64!
			return maxUint64DefaultVal, nil
		}
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint range end overflow")
	}
	var res big.Int
	res.Add(aBI, bBI)
	if res.Sign() <= 0 {
		return zeroBalanceUint, errorsmod.Wrap(ErrUnderflow, "uint subtraction underflow")
	}
	res.Sub(&res, big.NewInt(1))
	if !res.IsUint64() {
		return zeroBalanceUint, errorsmod.Wrap(ErrOverflow, "uint range end overflow")
	}
	return sdkmath.NewUintFromBigInt(&res), nil
}
