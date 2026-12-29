package keeper

import (
	"context"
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

// queryBalanceForIdAndTime scans balances for a single (tokenId, timeVal) point with zero allocations,
// matching the exact return values and error semantics of types.GetBalancesForIds + single-entry check.
func queryBalanceForIdAndTime(tokenId, timeVal sdkmath.Uint, balances []*types.Balance) (sdkmath.Uint, error) {
	var matchedAmount sdkmath.Uint
	matched := false

	for _, b := range balances {
		if b == nil {
			continue
		}

		tokenMatches := 0
		for _, tr := range b.TokenIds {
			if tr != nil && tr.Start.LTE(tokenId) && tr.End.GTE(tokenId) {
				tokenMatches++
			}
		}
		if tokenMatches == 0 {
			continue
		}

		timeMatches := 0
		for _, tmr := range b.OwnershipTimes {
			if tmr != nil && tmr.Start.LTE(timeVal) && tmr.End.GTE(timeVal) {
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
	if err != nil {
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

	balances := q.getBalancesSliceReadOnly(ctx, collection, req.Address)
	maxWrappableAmount, err := q.calculateMaxWrappableAmountFast(ctx, balances, path)
	if err != nil {
		return nil, sdkerrors.Wrapf(err, "error calculating max wrappable amount")
	}

	return &types.QueryGetWrappableBalancesResponse{
		Amount: maxWrappableAmount,
	}, nil
}

type rect2D struct {
	idStart   sdkmath.Uint
	idEnd     sdkmath.Uint
	timeStart sdkmath.Uint
	timeEnd   sdkmath.Uint
}

func isValidRange(r *types.UintRange) bool {
	return r != nil && !r.Start.IsNil() && !r.End.IsNil() && r.Start.LTE(r.End)
}

func subtractRect(rem []rect2D, c rect2D) []rect2D {
	next := make([]rect2D, 0, len(rem))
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

type userBalanceRect struct {
	idStart   sdkmath.Uint
	idEnd     sdkmath.Uint
	timeStart sdkmath.Uint
	timeEnd   sdkmath.Uint
	amount    sdkmath.Uint
}

type userBalanceIdIndex struct {
	rects     []userBalanceRect
	subMaxEnd []sdkmath.Uint
}

func buildUserBalanceIdIndex(userBalances []*types.Balance, totalRects int) userBalanceIdIndex {
	rects := make([]userBalanceRect, 0, totalRects)
	for _, b := range userBalances {
		for _, bIdRange := range b.TokenIds {
			for _, bTimeRange := range b.OwnershipTimes {
				rects = append(rects, userBalanceRect{
					idStart:   bIdRange.Start,
					idEnd:     bIdRange.End,
					timeStart: bTimeRange.Start,
					timeEnd:   bTimeRange.End,
					amount:    b.Amount,
				})
			}
		}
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

	// Pre-validate userBalances ranges once so the inner loop assumes valid non-inverted ranges.
	totalUserRects := 0
	for _, b := range userBalances {
		if b == nil {
			return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
		}
		for _, tr := range b.TokenIds {
			if !isValidRange(tr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}
		for _, tmr := range b.OwnershipTimes {
			if !isValidRange(tmr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}
		totalUserRects += len(b.TokenIds) * len(b.OwnershipTimes)
	}

	var (
		rectIndex     userBalanceIdIndex
		rectIndexInit bool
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

		for _, tr := range pathBalance.TokenIds {
			if !isValidRange(tr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}
		for _, tmr := range pathBalance.OwnershipTimes {
			if !isValidRange(tmr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}

		useIndex := totalUserRects > 8 && (len(path.Conversion.SideB) > 1 || len(pathBalance.TokenIds)*len(pathBalance.OwnershipTimes) > 1)
		if useIndex && !rectIndexInit {
			rectIndex = buildUserBalanceIdIndex(userBalances, totalUserRects)
			rectIndexInit = true
		}

		hasMinUserAmount := false
		var minUserAmount sdkmath.Uint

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
				var rem []rect2D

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
					}
					if !fullyCovered {
						if r.idStart.LTE(qRect.idStart) && r.idEnd.GTE(qRect.idEnd) &&
							r.timeStart.LTE(qRect.timeStart) && r.timeEnd.GTE(qRect.timeEnd) {
							fullyCovered = true
							rem = nil
						} else {
							if !matchedAny {
								rem = []rect2D{qRect}
							}
							rem = subtractRect(rem, rect2D{
								idStart:   r.idStart,
								idEnd:     r.idEnd,
								timeStart: r.timeStart,
								timeEnd:   r.timeEnd,
							})
							if len(rem) == 0 {
								fullyCovered = true
							}
						}
					}
					matchedAny = true
					return nil
				}

				if useIndex {
					if err := rectIndex.queryOverlapping(0, len(rectIndex.rects)-1, qRect.idStart, qRect.idEnd, visitRect); err != nil {
						return sdkmath.NewUint(0), err
					}
				} else {
					for _, b := range userBalances {
						for _, bIdRange := range b.TokenIds {
							if bIdRange.End.LT(qRect.idStart) || bIdRange.Start.GT(qRect.idEnd) {
								continue
							}
							for _, bTimeRange := range b.OwnershipTimes {
								if err := visitRect(userBalanceRect{
									idStart:   bIdRange.Start,
									idEnd:     bIdRange.End,
									timeStart: bTimeRange.Start,
									timeEnd:   bTimeRange.End,
									amount:    b.Amount,
								}); err != nil {
									return sdkmath.NewUint(0), err
								}
							}
						}
					}
				}

				if !fullyCovered {
					// Part (or all) of qRect is uncovered -> GetBalancesForIds emits amount 0.
					minUserAmount = sdkmath.ZeroUint()
					hasMinUserAmount = true
				}
			}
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
