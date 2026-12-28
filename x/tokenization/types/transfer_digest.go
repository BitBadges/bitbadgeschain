package types

import (
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"sort"
	"strconv"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	// TransferDigestDomainV1 is the domain separation prefix for canonical transfer digests.
	TransferDigestDomainV1 = "BitBadges Transfer Digest v1\n"

	// TransferDigestHexLength is the exact length of a lowercase hex-encoded SHA-256 digest.
	TransferDigestHexLength = 64

	// TransferDigestSlabStepGas is charged per (slab interval, entry) check during 2D slab canonicalization.
	TransferDigestSlabStepGas uint64 = 20

	// TransferDigestHashBaseGas is the fixed base gas cost for canonical preimage hashing.
	TransferDigestHashBaseGas uint64 = 100

	// TransferDigestHashPerByteGas is charged per preimage byte hashed by SHA-256.
	TransferDigestHashPerByteGas uint64 = 2
)

// ValidateTransferDigest validates that digest is strictly 64 lowercase hexadecimal characters (^[0-9a-f]{64}$).
func ValidateTransferDigest(digest string) error {
	if len(digest) != TransferDigestHexLength {
		return sdkerrors.Wrapf(ErrInvalidRequest, "transferDigest must be %d lowercase hex characters, got length %d", TransferDigestHexLength, len(digest))
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "transferDigest must contain only lowercase hex characters (0-9, a-f)")
		}
	}
	return nil
}

func consumeTransferDigestGas(ctx sdk.Context, amount uint64, descriptor string) {
	if amount == 0 || ctx.GasMeter() == nil {
		return
	}
	ctx.GasMeter().ConsumeGas(amount, descriptor)
}

// CanonicalizeBalancesForDigest algebraically canonicalizes balances for transfer digest computation
// without gas metering (for pure off-chain/CLI callers).
func CanonicalizeBalancesForDigest(balances []*Balance) ([]*Balance, error) {
	return CanonicalizeBalancesForDigestWithCtx(sdk.Context{}, balances)
}

// CanonicalizeBalancesForDigestWithCtx algebraically canonicalizes balances into a mathematically
// unique 2D axis-aligned slab partition, metering gas against ctx when !ctx.IsZero():
//   - Drops nil, zero-amount, and empty-range entries
//   - Validates and merges overlapping/adjacent UintRanges on each entry
//   - Reduces overlaps via BitBadges balance algebra (AddBalances)
//   - Groups non-zero entries by distinct Amount and partitions OwnershipTimes into elementary
//     disjoint intervals Y_k, computing the merged TokenIds set X(Y_k) for each slab and
//     coalescing all slabs sharing the same X(Y_k)
//   - Applies a total deterministic tie-breaking sort:
//     1. Amount ascending
//     2. len(TokenIds) ascending, then element-wise (Start asc, End asc)
//     3. len(OwnershipTimes) ascending, then element-wise (Start asc, End asc)
//
// Rejects an empty canonical balance slice with an error. Does not mutate the caller's input.
func CanonicalizeBalancesForDigestWithCtx(ctx sdk.Context, balances []*Balance) ([]*Balance, error) {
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

	bigOne := big.NewInt(1)
	canonical := make([]*Balance, 0, len(reduced))

	for _, amount := range distinctAmounts {
		entries := entriesByAmount[amount.String()]

		// Collect all OwnershipTimes boundary points using arbitrary-precision big.Int so
		// r.End + 1 (including math.MaxUint64 + 1) never overflows.
		rawBounds := make([]*big.Int, 0, len(entries)*2)
		for _, e := range entries {
			for _, r := range e.OwnershipTimes {
				rawBounds = append(rawBounds,
					new(big.Int).Set(r.Start.BigInt()),
					new(big.Int).Add(r.End.BigInt(), bigOne),
				)
			}
		}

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
				if ownershipTimesCoverInterval(e.OwnershipTimes, yStart, yEnd) {
					coveringTokenIds = append(coveringTokenIds, DeepCopyRanges(e.TokenIds)...)
				}
			}

			if len(coveringTokenIds) == 0 {
				continue
			}

			mergedX := SortUintRangesAndMergeAdjacentAndIntersecting(coveringTokenIds)
			xKey := formatUintRangesKey(mergedX)
			if _, exists := xByKey[xKey]; !exists {
				xByKey[xKey] = mergedX
				keyOrder = append(keyOrder, xKey)
			}
			timesByKey[xKey] = append(timesByKey[xKey], CreateUintRange(yStart, yEnd))
		}

		for _, xKey := range keyOrder {
			mergedY := SortUintRangesAndMergeAdjacentAndIntersecting(timesByKey[xKey])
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

// TransferDigestPreimage returns the exact length-prefixed UTF-8 preimage hashed by ComputeTransferDigest.
func TransferDigestPreimage(from string, to string, balances []*Balance) (string, error) {
	return TransferDigestPreimageWithCtx(sdk.Context{}, from, to, balances)
}

// TransferDigestPreimageWithCtx returns the exact length-prefixed UTF-8 preimage hashed by
// ComputeTransferDigestWithCtx, metering canonicalization gas against ctx when !ctx.IsZero().
func TransferDigestPreimageWithCtx(ctx sdk.Context, from string, to string, balances []*Balance) (string, error) {
	if from == "" {
		return "", sdkerrors.Wrap(ErrInvalidRequest, "from address cannot be empty for transfer digest")
	}
	if to == "" {
		return "", sdkerrors.Wrap(ErrInvalidRequest, "to address cannot be empty for transfer digest")
	}

	canonical, err := CanonicalizeBalancesForDigestWithCtx(ctx, balances)
	if err != nil {
		return "", err
	}

	var out strings.Builder
	out.WriteString(TransferDigestDomainV1)
	writeLP := func(s string) {
		out.WriteString(strconv.Itoa(len(s)))
		out.WriteByte(':')
		out.WriteString(s)
	}

	writeLP(from)
	writeLP(to)
	writeLP(strconv.Itoa(len(canonical)))
	for _, b := range canonical {
		writeLP(b.Amount.String())
		writeLP(strconv.Itoa(len(b.TokenIds)))
		for _, r := range b.TokenIds {
			writeLP(r.Start.String())
			writeLP(r.End.String())
		}
		writeLP(strconv.Itoa(len(b.OwnershipTimes)))
		for _, t := range b.OwnershipTimes {
			writeLP(t.Start.String())
			writeLP(t.End.String())
		}
	}

	return out.String(), nil
}

// ComputeTransferDigest computes the canonical SHA-256 hex digest (64 lowercase hex chars)
// binding a single transfer leg (from, to, balances) without gas metering.
func ComputeTransferDigest(from string, to string, balances []*Balance) (string, error) {
	return ComputeTransferDigestWithCtx(sdk.Context{}, from, to, balances)
}

// ComputeTransferDigestWithCtx computes the canonical SHA-256 hex digest (64 lowercase hex chars)
// binding a single transfer leg (from, to, balances), metering canonicalization and hashing gas
// against ctx when !ctx.IsZero().
func ComputeTransferDigestWithCtx(ctx sdk.Context, from string, to string, balances []*Balance) (string, error) {
	preimage, err := TransferDigestPreimageWithCtx(ctx, from, to, balances)
	if err != nil {
		return "", err
	}
	consumeTransferDigestGas(
		ctx,
		TransferDigestHashBaseGas+uint64(len(preimage))*TransferDigestHashPerByteGas,
		"transfer digest sha256",
	)
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:]), nil
}

func ownershipTimesCoverInterval(ranges []*UintRange, start, end sdkmath.Uint) bool {
	for _, r := range ranges {
		if r.Start.GT(start) {
			return false
		}
		if r.End.GTE(end) {
			return true
		}
	}
	return false
}

func formatUintRangesKey(ranges []*UintRange) string {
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

func compareCanonicalBalancesForDigest(a, b *Balance) int {
	if a.Amount.LT(b.Amount) {
		return -1
	}
	if a.Amount.GT(b.Amount) {
		return 1
	}
	if cmp := compareUintRangesLenFirst(a.TokenIds, b.TokenIds); cmp != 0 {
		return cmp
	}
	return compareUintRangesLenFirst(a.OwnershipTimes, b.OwnershipTimes)
}

func compareUintRangesLenFirst(a, b []*UintRange) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	for i := range a {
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
	return 0
}
