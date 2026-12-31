package keeper

import (
	"context"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

var (
	_ types.QueryServer = Keeper{}
	_ types.QueryServer = Querier{}
)

// Querier wraps *Keeper for external gRPC query dispatch.
//
// On-chain EVM precompile calls invoke Keeper query methods directly so their
// KVStore reads and gas-meter charges remain consensus-identical. External gRPC
// queries are served through Querier, which delegates all other RPCs to Keeper
// while providing zero-alloc read-only fast paths for GetBalanceForToken and
// GetWrappableBalances.
type Querier struct {
	*Keeper
}

// NewQuerier creates a gRPC QueryServer wrapper backed by k.
func NewQuerier(k *Keeper) Querier {
	return Querier{Keeper: k}
}

// getBalancesSliceReadOnly retrieves the read-only balance slice for userAddress
// without proto-copying collection.DefaultBalances or reading approval tracker
// versions from the KVStore when falling back to collection defaults.
// Callers MUST NOT mutate the returned slice or its elements.
func (q Querier) getBalancesSliceReadOnly(ctx sdk.Context, collection *types.TokenCollection, userAddress string) []*types.Balance {
	if types.IsMintAddress(userAddress) {
		return nil
	}

	if types.IsTotalAddress(userAddress) {
		balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)
		balance, found := q.GetUserBalanceFromStore(ctx, balanceKey)
		if !found || balance == nil {
			return nil
		}
		return balance.Balances
	}

	if q.IsSpecialBackedAddress(ctx, collection, userAddress) {
		return nil
	}

	balanceKey := ConstructBalanceKey(userAddress, collection.CollectionId)
	balance, found := q.GetUserBalanceFromStore(ctx, balanceKey)
	if found {
		if balance == nil {
			return nil
		}
		return balance.Balances
	}

	if q.IsAddressReservedProtocolInStore(ctx, userAddress) || q.IsBackedOrWrappingPathAddress(ctx, collection, userAddress) {
		return nil
	}

	if collection.DefaultBalances == nil {
		return nil
	}
	return collection.DefaultBalances.Balances
}

// GetBalanceForToken queries the balance amount for a specific token ID at a specific time
// via a direct read-only range scan without UniversalPermission expansion, proto deep-copy,
// or approval-version KVStore lookups.
func (q Querier) GetBalanceForToken(goCtx context.Context, req *types.QueryGetBalanceForTokenRequest) (*types.QueryGetBalanceForTokenResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ctx := sdk.UnwrapSDKContext(goCtx)

	collectionId, err := parseQueryUint(req.CollectionId, "CollectionId")
	if err != nil {
		return nil, err
	}
	tokenId, err := parseQueryUint(req.TokenId, "TokenId")
	if err != nil {
		return nil, err
	}
	var timeVal sdkmath.Uint
	if req.Time == "" || req.Time == "0" {
		timeVal = sdkmath.NewUint(uint64(ctx.BlockTime().UnixMilli()))
	} else {
		timeVal, err = parseQueryUint(req.Time, "Time")
		if err != nil {
			return nil, err
		}
	}

	collection, found := q.GetCollectionFromStore(ctx, collectionId)
	if !found {
		return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "collection %s not found", req.CollectionId)
	}

	address, err := normalizeQueryAddress(req.Address)
	if err != nil {
		return nil, err
	}

	balances := q.getBalancesSliceReadOnly(ctx, collection, address)
	amount, err := queryBalanceForIdAndTime(tokenId, timeVal, balances)
	if err != nil {
		return nil, err
	}

	return &types.QueryGetBalanceForTokenResponse{
		Balance: amount.String(),
	}, nil
}

func rangeContainsPoint(r *types.UintRange, pt sdkmath.Uint, ptIsU64 bool, ptU64 uint64) bool {
	if r == nil {
		return false
	}
	if ptIsU64 && !r.Start.IsNil() {
		if sBI := r.Start.BigIntMut(); sBI.IsUint64() {
			if sBI.Uint64() > ptU64 {
				return false
			}
			if !r.End.IsNil() {
				if eBI := r.End.BigIntMut(); eBI.IsUint64() {
					return eBI.Uint64() >= ptU64
				}
			}
			return r.End.GTE(pt)
		}
	}
	return r.Start.LTE(pt) && r.End.GTE(pt)
}

// queryBalanceForIdAndTime scans balances for a single (tokenId, timeVal) point with zero allocations,
// matching the exact return values and error semantics of types.GetBalancesForIds + single-entry check.
func queryBalanceForIdAndTime(tokenId, timeVal sdkmath.Uint, balances []*types.Balance) (sdkmath.Uint, error) {
	var matchedAmount sdkmath.Uint
	matched := false

	tokIsU64 := !tokenId.IsNil() && tokenId.BigIntMut().IsUint64()
	var tokU64 uint64
	if tokIsU64 {
		tokU64 = tokenId.BigIntMut().Uint64()
	}
	timeIsU64 := !timeVal.IsNil() && timeVal.BigIntMut().IsUint64()
	var timeU64 uint64
	if timeIsU64 {
		timeU64 = timeVal.BigIntMut().Uint64()
	}

	for _, b := range balances {
		if b == nil {
			continue
		}

		tokenMatches := 0
		for _, tr := range b.TokenIds {
			if rangeContainsPoint(tr, tokenId, tokIsU64, tokU64) {
				tokenMatches++
			}
		}
		if tokenMatches == 0 {
			continue
		}

		timeMatches := 0
		for _, tmr := range b.OwnershipTimes {
			if rangeContainsPoint(tmr, timeVal, timeIsU64, timeU64) {
				timeMatches++
			}
		}
		if timeMatches == 0 {
			continue
		}

		if b.Amount.IsNil() {
			return sdkmath.ZeroUint(), sdkerrors.Wrap(types.ErrAmountNilInArbitraryValue, "")
		}
		if matched || tokenMatches > 1 || timeMatches > 1 {
			return sdkmath.ZeroUint(), status.Error(codes.Internal, "unexpected: GetBalancesForIds returned more than one entry for a single tokenId and time")
		}

		matchedAmount = b.Amount
		matched = true
	}

	if !matched {
		return sdkmath.NewUint(0), nil
	}
	return matchedAmount, nil
}

// GetWrappableBalances queries the maximum wrappable amount for a given denom and user address
// via direct default-balance access and exact 2D range intersection/coverage without calling
// types.GetBalancesForIds per SideB entry.
func (q Querier) GetWrappableBalances(goCtx context.Context, req *types.QueryGetWrappableBalancesRequest) (*types.QueryGetWrappableBalancesResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ctx := sdk.UnwrapSDKContext(goCtx)

	if !strings.HasPrefix(req.Denom, WrappedDenomPrefix) && !strings.HasPrefix(req.Denom, AliasDenomPrefix) {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "denom must start with '%s' or '%s'", WrappedDenomPrefix, AliasDenomPrefix)
	}

	parts := strings.Split(req.Denom, ":")
	if len(parts) < 3 {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid denom format, expected '*:COLL_ID:*'")
	}

	collectionIdStr := parts[1]
	collectionId, err := strconv.ParseUint(collectionIdStr, 10, 64)
	if err != nil || strconv.FormatUint(collectionId, 10) != collectionIdStr {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid collection ID: %s", collectionIdStr)
	}

	collection, found := q.GetCollectionFromStore(ctx, sdkmath.NewUint(collectionId))
	if !found {
		return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "collection %s not found", collectionIdStr)
	}

	path, err := GetCorrespondingAliasPath(collection, req.Denom)
	if err != nil {
		return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "wrapper path not found for denom: %s", req.Denom)
	}

	address, err := normalizeQueryAddress(req.Address)
	if err != nil {
		return nil, err
	}

	balances := q.getBalancesSliceReadOnly(ctx, collection, address)
	maxWrappableAmount, err := q.calculateMaxWrappableAmountFast(ctx, balances, path)
	if err != nil {
		return nil, sdkerrors.Wrapf(err, "error calculating max wrappable amount")
	}

	return &types.QueryGetWrappableBalancesResponse{
		Amount: maxWrappableAmount,
	}, nil
}

var errWrappableStopScan = errors.New("stop wrappable scan")

type rect2D struct {
	idStart   sdkmath.Uint
	idEnd     sdkmath.Uint
	timeStart sdkmath.Uint
	timeEnd   sdkmath.Uint
}

type rect2DU64 struct {
	idStart   uint64
	idEnd     uint64
	timeStart uint64
	timeEnd   uint64
}

func isValidRange(r *types.UintRange) bool {
	return r != nil && !r.Start.IsNil() && !r.End.IsNil() && r.Start.LTE(r.End)
}

func isRangeU64(r *types.UintRange) bool {
	return r.Start.BigIntMut().IsUint64() && r.End.BigIntMut().IsUint64()
}

func subtractRectInto(rem []rect2D, c rect2D, next []rect2D) []rect2D {
	next = next[:0]
	for _, r := range rem {
		// Disjoint check
		if c.idEnd.LT(r.idStart) || c.idStart.GT(r.idEnd) || c.timeEnd.LT(r.timeStart) || c.timeStart.GT(r.timeEnd) {
			next = append(next, r)
			continue
		}

		// Left strip: [r.idStart, c.idStart-1] x [r.timeStart, r.timeEnd]
		if c.idStart.GT(r.idStart) {
			next = append(next, rect2D{
				idStart:   r.idStart,
				idEnd:     c.idStart.SubUint64(1),
				timeStart: r.timeStart,
				timeEnd:   r.timeEnd,
			})
		}

		// Right strip: [c.idEnd+1, r.idEnd] x [r.timeStart, r.timeEnd]
		if c.idEnd.LT(r.idEnd) {
			next = append(next, rect2D{
				idStart:   c.idEnd.AddUint64(1),
				idEnd:     r.idEnd,
				timeStart: r.timeStart,
				timeEnd:   r.timeEnd,
			})
		}

		midIdStart := r.idStart
		if c.idStart.GT(midIdStart) {
			midIdStart = c.idStart
		}
		midIdEnd := r.idEnd
		if c.idEnd.LT(midIdEnd) {
			midIdEnd = c.idEnd
		}

		// Bottom strip: [midIdStart, midIdEnd] x [r.timeStart, c.timeStart-1]
		if c.timeStart.GT(r.timeStart) {
			next = append(next, rect2D{
				idStart:   midIdStart,
				idEnd:     midIdEnd,
				timeStart: r.timeStart,
				timeEnd:   c.timeStart.SubUint64(1),
			})
		}

		// Top strip: [midIdStart, midIdEnd] x [c.timeEnd+1, r.timeEnd]
		if c.timeEnd.LT(r.timeEnd) {
			next = append(next, rect2D{
				idStart:   midIdStart,
				idEnd:     midIdEnd,
				timeStart: c.timeEnd.AddUint64(1),
				timeEnd:   r.timeEnd,
			})
		}
	}
	return next
}

func subtractRectU64Into(rem []rect2DU64, c rect2DU64, next []rect2DU64) []rect2DU64 {
	next = next[:0]
	for _, r := range rem {
		if c.idEnd < r.idStart || c.idStart > r.idEnd || c.timeEnd < r.timeStart || c.timeStart > r.timeEnd {
			next = append(next, r)
			continue
		}

		if c.idStart > r.idStart {
			next = append(next, rect2DU64{
				idStart:   r.idStart,
				idEnd:     c.idStart - 1,
				timeStart: r.timeStart,
				timeEnd:   r.timeEnd,
			})
		}

		if c.idEnd < r.idEnd {
			next = append(next, rect2DU64{
				idStart:   c.idEnd + 1,
				idEnd:     r.idEnd,
				timeStart: r.timeStart,
				timeEnd:   r.timeEnd,
			})
		}

		midIdStart := r.idStart
		if c.idStart > midIdStart {
			midIdStart = c.idStart
		}
		midIdEnd := r.idEnd
		if c.idEnd < midIdEnd {
			midIdEnd = c.idEnd
		}

		if c.timeStart > r.timeStart {
			next = append(next, rect2DU64{
				idStart:   midIdStart,
				idEnd:     midIdEnd,
				timeStart: r.timeStart,
				timeEnd:   c.timeStart - 1,
			})
		}

		if c.timeEnd < r.timeEnd {
			next = append(next, rect2DU64{
				idStart:   midIdStart,
				idEnd:     midIdEnd,
				timeStart: c.timeEnd + 1,
				timeEnd:   r.timeEnd,
			})
		}
	}
	return next
}

type userBalanceRect struct {
	idStart   sdkmath.Uint
	idEnd     sdkmath.Uint
	timeStart sdkmath.Uint
	timeEnd   sdkmath.Uint
	amount    sdkmath.Uint
}

type userBalanceRectU64 struct {
	idStart   uint64
	idEnd     uint64
	timeStart uint64
	timeEnd   uint64
	amount    sdkmath.Uint
}

type userBalanceIdIndex struct {
	rects     []userBalanceRect
	subMaxEnd []sdkmath.Uint
}

type userBalanceIdIndexU64 struct {
	rects     []userBalanceRectU64
	subMaxEnd []uint64
}

func appendUserBalanceRects(dst []userBalanceRect, b *types.Balance) []userBalanceRect {
	for _, bIdRange := range b.TokenIds {
		for _, bTimeRange := range b.OwnershipTimes {
			dst = append(dst, userBalanceRect{
				idStart:   bIdRange.Start,
				idEnd:     bIdRange.End,
				timeStart: bTimeRange.Start,
				timeEnd:   bTimeRange.End,
				amount:    b.Amount,
			})
		}
	}
	return dst
}

func appendUserBalanceRectsU64(dst []userBalanceRectU64, b *types.Balance) []userBalanceRectU64 {
	for _, bIdRange := range b.TokenIds {
		idStart := bIdRange.Start.BigIntMut().Uint64()
		idEnd := bIdRange.End.BigIntMut().Uint64()
		for _, bTimeRange := range b.OwnershipTimes {
			dst = append(dst, userBalanceRectU64{
				idStart:   idStart,
				idEnd:     idEnd,
				timeStart: bTimeRange.Start.BigIntMut().Uint64(),
				timeEnd:   bTimeRange.End.BigIntMut().Uint64(),
				amount:    b.Amount,
			})
		}
	}
	return dst
}

func buildUserBalanceIdIndex(userBalances []*types.Balance, totalRects int) userBalanceIdIndex {
	rects := make([]userBalanceRect, 0, totalRects)
	for _, b := range userBalances {
		rects = appendUserBalanceRects(rects, b)
	}
	slices.SortFunc(rects, func(a, b userBalanceRect) int {
		if a.idStart.LT(b.idStart) {
			return -1
		}
		if a.idStart.GT(b.idStart) {
			return 1
		}
		if a.idEnd.LT(b.idEnd) {
			return -1
		}
		if a.idEnd.GT(b.idEnd) {
			return 1
		}
		return 0
	})
	subMaxEnd := make([]sdkmath.Uint, len(rects))
	if len(rects) > 0 {
		fillSubMaxEnd(rects, subMaxEnd, 0, len(rects)-1)
	}
	return userBalanceIdIndex{rects: rects, subMaxEnd: subMaxEnd}
}

func buildUserBalanceIdIndexU64(userBalances []*types.Balance, totalRects int) userBalanceIdIndexU64 {
	rects := make([]userBalanceRectU64, 0, totalRects)
	for _, b := range userBalances {
		rects = appendUserBalanceRectsU64(rects, b)
	}
	slices.SortFunc(rects, func(a, b userBalanceRectU64) int {
		if a.idStart < b.idStart {
			return -1
		}
		if a.idStart > b.idStart {
			return 1
		}
		if a.idEnd < b.idEnd {
			return -1
		}
		if a.idEnd > b.idEnd {
			return 1
		}
		return 0
	})
	subMaxEnd := make([]uint64, len(rects))
	if len(rects) > 0 {
		fillSubMaxEndU64(rects, subMaxEnd, 0, len(rects)-1)
	}
	return userBalanceIdIndexU64{rects: rects, subMaxEnd: subMaxEnd}
}

func fillSubMaxEnd(rects []userBalanceRect, subMaxEnd []sdkmath.Uint, lo, hi int) sdkmath.Uint {
	mid := lo + (hi-lo)/2
	maxEnd := rects[mid].idEnd
	if lo <= mid-1 {
		leftMax := fillSubMaxEnd(rects, subMaxEnd, lo, mid-1)
		if leftMax.GT(maxEnd) {
			maxEnd = leftMax
		}
	}
	if mid+1 <= hi {
		rightMax := fillSubMaxEnd(rects, subMaxEnd, mid+1, hi)
		if rightMax.GT(maxEnd) {
			maxEnd = rightMax
		}
	}
	subMaxEnd[mid] = maxEnd
	return maxEnd
}

func fillSubMaxEndU64(rects []userBalanceRectU64, subMaxEnd []uint64, lo, hi int) uint64 {
	mid := lo + (hi-lo)/2
	maxEnd := rects[mid].idEnd
	if lo <= mid-1 {
		leftMax := fillSubMaxEndU64(rects, subMaxEnd, lo, mid-1)
		if leftMax > maxEnd {
			maxEnd = leftMax
		}
	}
	if mid+1 <= hi {
		rightMax := fillSubMaxEndU64(rects, subMaxEnd, mid+1, hi)
		if rightMax > maxEnd {
			maxEnd = rightMax
		}
	}
	subMaxEnd[mid] = maxEnd
	return maxEnd
}

func (idx *userBalanceIdIndex) queryOverlapping(lo, hi int, qStart, qEnd sdkmath.Uint, fn func(userBalanceRect) error) error {
	if lo > hi {
		return nil
	}
	mid := lo + (hi-lo)/2
	if idx.subMaxEnd[mid].LT(qStart) {
		return nil
	}
	if err := idx.queryOverlapping(lo, mid-1, qStart, qEnd, fn); err != nil {
		return err
	}
	r := idx.rects[mid]
	if r.idStart.GT(qEnd) {
		// Every element in [mid..hi] has idStart >= r.idStart > qEnd.
		return nil
	}
	if !r.idEnd.LT(qStart) {
		if err := fn(r); err != nil {
			return err
		}
	}
	return idx.queryOverlapping(mid+1, hi, qStart, qEnd, fn)
}

func (idx *userBalanceIdIndexU64) queryOverlapping(lo, hi int, qStart, qEnd uint64, fn func(userBalanceRectU64) error) error {
	if lo > hi {
		return nil
	}
	mid := lo + (hi-lo)/2
	if idx.subMaxEnd[mid] < qStart {
		return nil
	}
	if err := idx.queryOverlapping(lo, mid-1, qStart, qEnd, fn); err != nil {
		return err
	}
	r := idx.rects[mid]
	if r.idStart > qEnd {
		// Every element in [mid..hi] has idStart >= r.idStart > qEnd.
		return nil
	}
	if r.idEnd >= qStart {
		if err := fn(r); err != nil {
			return err
		}
	}
	return idx.queryOverlapping(mid+1, hi, qStart, qEnd, fn)
}

func scanUserBalancesForRectU64(userBalances []*types.Balance, qRect rect2DU64, visit func(userBalanceRectU64) error) error {
	for _, b := range userBalances {
		for _, bIdRange := range b.TokenIds {
			bIdStart := bIdRange.Start.BigIntMut().Uint64()
			bIdEnd := bIdRange.End.BigIntMut().Uint64()
			if bIdEnd < qRect.idStart || bIdStart > qRect.idEnd {
				continue
			}
			for _, bTimeRange := range b.OwnershipTimes {
				if err := visit(userBalanceRectU64{
					idStart:   bIdStart,
					idEnd:     bIdEnd,
					timeStart: bTimeRange.Start.BigIntMut().Uint64(),
					timeEnd:   bTimeRange.End.BigIntMut().Uint64(),
					amount:    b.Amount,
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func scanUserBalancesForRect(userBalances []*types.Balance, qRect rect2D, visit func(userBalanceRect) error) error {
	for _, b := range userBalances {
		for _, bIdRange := range b.TokenIds {
			if bIdRange.End.LT(qRect.idStart) || bIdRange.Start.GT(qRect.idEnd) {
				continue
			}
			for _, bTimeRange := range b.OwnershipTimes {
				if err := visit(userBalanceRect{
					idStart:   bIdRange.Start,
					idEnd:     bIdRange.End,
					timeStart: bTimeRange.Start,
					timeEnd:   bTimeRange.End,
					amount:    b.Amount,
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type wrappableU64Scratch struct {
	remBuf  []rect2DU64
	nextBuf []rect2DU64
}

func evalSideBPathBalanceU64(
	pathBalance *types.Balance,
	userBalances []*types.Balance,
	useIndex bool,
	rectIndex *userBalanceIdIndexU64,
	hasNilAmount bool,
	scratch *wrappableU64Scratch,
) (minUserAmount sdkmath.Uint, hasMinUserAmount bool, err error) {
	for _, reqIdRange := range pathBalance.TokenIds {
		qIdStart := reqIdRange.Start.BigIntMut().Uint64()
		qIdEnd := reqIdRange.End.BigIntMut().Uint64()
		for _, reqTimeRange := range pathBalance.OwnershipTimes {
			qRect := rect2DU64{
				idStart:   qIdStart,
				idEnd:     qIdEnd,
				timeStart: reqTimeRange.Start.BigIntMut().Uint64(),
				timeEnd:   reqTimeRange.End.BigIntMut().Uint64(),
			}
			fullyCovered := false
			matchedAny := false
			rem := scratch.remBuf[:0]
			nextRem := scratch.nextBuf[:0]

			visitRect := func(r userBalanceRectU64) error {
				if r.timeEnd < qRect.timeStart || r.timeStart > qRect.timeEnd {
					return nil
				}
				if r.amount.IsNil() {
					return sdkerrors.Wrap(types.ErrAmountNilInArbitraryValue, "")
				}
				if !hasMinUserAmount || r.amount.LT(minUserAmount) {
					minUserAmount = r.amount
					hasMinUserAmount = true
					if !hasNilAmount && minUserAmount.IsZero() {
						return errWrappableStopScan
					}
				}
				if !fullyCovered {
					if r.idStart <= qRect.idStart && r.idEnd >= qRect.idEnd &&
						r.timeStart <= qRect.timeStart && r.timeEnd >= qRect.timeEnd {
						fullyCovered = true
						rem = rem[:0]
					} else {
						if !matchedAny {
							rem = append(rem[:0], qRect)
						}
						nextRem = subtractRectU64Into(rem, rect2DU64{
							idStart:   r.idStart,
							idEnd:     r.idEnd,
							timeStart: r.timeStart,
							timeEnd:   r.timeEnd,
						}, nextRem)
						rem, nextRem = nextRem, rem
						if len(rem) == 0 {
							fullyCovered = true
						}
					}
				}
				matchedAny = true
				return nil
			}

			var scanErr error
			if useIndex {
				scanErr = rectIndex.queryOverlapping(0, len(rectIndex.rects)-1, qRect.idStart, qRect.idEnd, visitRect)
			} else {
				scanErr = scanUserBalancesForRectU64(userBalances, qRect, visitRect)
			}
			scratch.remBuf = rem
			scratch.nextBuf = nextRem

			if scanErr != nil {
				if errors.Is(scanErr, errWrappableStopScan) {
					return sdkmath.ZeroUint(), true, nil
				}
				return sdkmath.NewUint(0), false, scanErr
			}

			if !fullyCovered {
				minUserAmount = sdkmath.ZeroUint()
				hasMinUserAmount = true
				if !hasNilAmount {
					return sdkmath.ZeroUint(), true, nil
				}
			}
		}
	}
	return minUserAmount, hasMinUserAmount, nil
}

type wrappableBigScratch struct {
	remBuf  []rect2D
	nextBuf []rect2D
}

func evalSideBPathBalanceBig(
	pathBalance *types.Balance,
	userBalances []*types.Balance,
	useIndex bool,
	rectIndex *userBalanceIdIndex,
	hasNilAmount bool,
	scratch *wrappableBigScratch,
) (minUserAmount sdkmath.Uint, hasMinUserAmount bool, err error) {
	for _, reqIdRange := range pathBalance.TokenIds {
		for _, reqTimeRange := range pathBalance.OwnershipTimes {
			qRect := rect2D{
				idStart:   reqIdRange.Start,
				idEnd:     reqIdRange.End,
				timeStart: reqTimeRange.Start,
				timeEnd:   reqTimeRange.End,
			}
			fullyCovered := false
			matchedAny := false
			rem := scratch.remBuf[:0]
			nextRem := scratch.nextBuf[:0]

			visitRect := func(r userBalanceRect) error {
				if r.timeEnd.LT(qRect.timeStart) || r.timeStart.GT(qRect.timeEnd) {
					return nil
				}
				if r.amount.IsNil() {
					return sdkerrors.Wrap(types.ErrAmountNilInArbitraryValue, "")
				}
				if !hasMinUserAmount || r.amount.LT(minUserAmount) {
					minUserAmount = r.amount
					hasMinUserAmount = true
					if !hasNilAmount && minUserAmount.IsZero() {
						return errWrappableStopScan
					}
				}
				if !fullyCovered {
					if r.idStart.LTE(qRect.idStart) && r.idEnd.GTE(qRect.idEnd) &&
						r.timeStart.LTE(qRect.timeStart) && r.timeEnd.GTE(qRect.timeEnd) {
						fullyCovered = true
						rem = rem[:0]
					} else {
						if !matchedAny {
							rem = append(rem[:0], qRect)
						}
						nextRem = subtractRectInto(rem, rect2D{
							idStart:   r.idStart,
							idEnd:     r.idEnd,
							timeStart: r.timeStart,
							timeEnd:   r.timeEnd,
						}, nextRem)
						rem, nextRem = nextRem, rem
						if len(rem) == 0 {
							fullyCovered = true
						}
					}
				}
				matchedAny = true
				return nil
			}

			var scanErr error
			if useIndex {
				scanErr = rectIndex.queryOverlapping(0, len(rectIndex.rects)-1, qRect.idStart, qRect.idEnd, visitRect)
			} else {
				scanErr = scanUserBalancesForRect(userBalances, qRect, visitRect)
			}
			scratch.remBuf = rem
			scratch.nextBuf = nextRem

			if scanErr != nil {
				if errors.Is(scanErr, errWrappableStopScan) {
					return sdkmath.ZeroUint(), true, nil
				}
				return sdkmath.NewUint(0), false, scanErr
			}

			if !fullyCovered {
				minUserAmount = sdkmath.ZeroUint()
				hasMinUserAmount = true
				if !hasNilAmount {
					return sdkmath.ZeroUint(), true, nil
				}
			}
		}
	}
	return minUserAmount, hasMinUserAmount, nil
}

// calculateMaxWrappableAmountFast computes the exact same maximum wrappable amount as
// Keeper.calculateMaxWrappableAmount using direct 2D range intersection and coverage
// tracking, falling back to Keeper.calculateMaxWrappableAmount only on malformed/inverted ranges.
func (q Querier) calculateMaxWrappableAmountFast(ctx sdk.Context, userBalances []*types.Balance, path *types.AliasPath) (sdkmath.Uint, error) {
	if path == nil || path.Conversion == nil || path.Conversion.SideA == nil {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "conversion or sideA is nil")
	}

	if len(path.Conversion.SideB) == 0 {
		return sdkmath.NewUint(0), nil
	}

	if path.Conversion.SideA.Amount.IsNil() || path.Conversion.SideA.Amount.IsZero() {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "path amount is zero")
	}

	// Pre-validate userBalances ranges once so the inner loop assumes valid non-inverted ranges,
	// while also checking whether the zero-big.Int uint64 path and zero-amount early exit apply.
	totalUserRects := 0
	allUserU64 := true
	hasNilAmount := false
	for _, b := range userBalances {
		if b == nil {
			return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
		}
		if b.Amount.IsNil() {
			hasNilAmount = true
		}
		for _, tr := range b.TokenIds {
			if !isValidRange(tr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
			if allUserU64 && !isRangeU64(tr) {
				allUserU64 = false
			}
		}
		for _, tmr := range b.OwnershipTimes {
			if !isValidRange(tmr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
			if allUserU64 && !isRangeU64(tmr) {
				allUserU64 = false
			}
		}
		totalUserRects += len(b.TokenIds) * len(b.OwnershipTimes)
	}

	var (
		rectIndexU64     userBalanceIdIndexU64
		rectIndexU64Init bool
		rectIndexBig     userBalanceIdIndex
		rectIndexBigInit bool
		scratchU64       wrappableU64Scratch
		scratchBig       wrappableBigScratch
	)

	var minConversions *sdkmath.Uint

	for _, pathBalance := range path.Conversion.SideB {
		if pathBalance == nil || pathBalance.Amount.IsNil() {
			return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "path balance or amount is nil")
		}
		if pathBalance.Amount.IsZero() {
			return sdkmath.NewUint(0), nil
		}
		if len(pathBalance.TokenIds) == 0 || len(pathBalance.OwnershipTimes) == 0 {
			return sdkmath.NewUint(0), nil
		}

		pathU64 := allUserU64
		for _, tr := range pathBalance.TokenIds {
			if !isValidRange(tr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
			if pathU64 && !isRangeU64(tr) {
				pathU64 = false
			}
		}
		for _, tmr := range pathBalance.OwnershipTimes {
			if !isValidRange(tmr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
			if pathU64 && !isRangeU64(tmr) {
				pathU64 = false
			}
		}

		useIndex := totalUserRects > 8 && (len(path.Conversion.SideB) > 1 || len(pathBalance.TokenIds)*len(pathBalance.OwnershipTimes) > 1)

		var (
			minUserAmount    sdkmath.Uint
			hasMinUserAmount bool
			err              error
		)
		if pathU64 {
			if useIndex && !rectIndexU64Init {
				rectIndexU64 = buildUserBalanceIdIndexU64(userBalances, totalUserRects)
				rectIndexU64Init = true
			}
			minUserAmount, hasMinUserAmount, err = evalSideBPathBalanceU64(
				pathBalance, userBalances, useIndex, &rectIndexU64, hasNilAmount, &scratchU64,
			)
		} else {
			if useIndex && !rectIndexBigInit {
				rectIndexBig = buildUserBalanceIdIndex(userBalances, totalUserRects)
				rectIndexBigInit = true
			}
			minUserAmount, hasMinUserAmount, err = evalSideBPathBalanceBig(
				pathBalance, userBalances, useIndex, &rectIndexBig, hasNilAmount, &scratchBig,
			)
		}
		if err != nil {
			return sdkmath.NewUint(0), err
		}

		if !hasMinUserAmount {
			return sdkmath.NewUint(0), nil
		}

		conversionsForThisBalance := minUserAmount.Quo(pathBalance.Amount)
		if minConversions == nil || conversionsForThisBalance.LT(*minConversions) {
			c := conversionsForThisBalance
			minConversions = &c
		}
	}

	if minConversions == nil {
		return sdkmath.NewUint(0), nil
	}

	prod := new(big.Int).Mul(minConversions.BigInt(), path.Conversion.SideA.Amount.BigInt())
	if prod.BitLen() > sdkmath.MaxBitLen {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrOverflow, "max wrappable amount exceeds 256-bit maximum")
	}
	return sdkmath.NewUintFromBigInt(prod), nil
}
