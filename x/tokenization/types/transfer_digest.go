package types

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	// TransferDigestDomainV1 is the domain separation prefix for canonical transfer digests.
	TransferDigestDomainV1 = "BitBadges Transfer Digest v1\n"

	// TransferDigestHexLength is the exact length of a lowercase hex-encoded SHA-256 digest.
	TransferDigestHexLength = 64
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

// CanonicalizeBalancesForDigest algebraically canonicalizes balances for transfer digest computation:
//   - Drops nil, zero-amount, and empty-range entries
//   - Validates and merges overlapping/adjacent UintRanges on each entry
//   - Reduces via BitBadges balance algebra (AddBalances)
//   - Merges equal-amount entries with identical TokenIds or OwnershipTimes to a fixed point
//   - Applies a total deterministic tie-breaking sort:
//     1. Amount ascending
//     2. len(TokenIds) ascending, then element-wise (Start asc, End asc)
//     3. len(OwnershipTimes) ascending, then element-wise (Start asc, End asc)
//
// Rejects an empty canonical balance slice with an error. Does not mutate the caller's input.
func CanonicalizeBalancesForDigest(balances []*Balance) ([]*Balance, error) {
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

	reduced, err := AddBalances(sdk.Context{}, cleaned, []*Balance{})
	if err != nil {
		return nil, sdkerrors.Wrap(err, "failed to canonicalize balances for transfer digest")
	}

	canonical := make([]*Balance, 0, len(reduced))
	for _, b := range reduced {
		if b == nil || b.Amount.IsNil() || b.Amount.IsZero() || len(b.TokenIds) == 0 || len(b.OwnershipTimes) == 0 {
			continue
		}
		canonical = append(canonical, &Balance{
			Amount:         b.Amount,
			TokenIds:       SortUintRangesAndMergeAdjacentAndIntersecting(DeepCopyRanges(b.TokenIds)),
			OwnershipTimes: SortUintRangesAndMergeAdjacentAndIntersecting(DeepCopyRanges(b.OwnershipTimes)),
		})
	}

	if len(canonical) == 0 {
		return nil, sdkerrors.Wrap(ErrInvalidRequest, "cannot compute transfer digest for empty balances")
	}

	// Cross-balance merge to fixed point for equal-amount entries sharing TokenIds or OwnershipTimes.
	for {
		sort.Slice(canonical, func(i, j int) bool {
			return compareCanonicalBalancesForDigest(canonical[i], canonical[j]) < 0
		})

		mergedAny := false
		next := make([]*Balance, 0, len(canonical))
		for _, curr := range canonical {
			merged := false
			for _, existing := range next {
				if !curr.Amount.Equal(existing.Amount) {
					continue
				}
				if uintRangesSliceEqual(curr.TokenIds, existing.TokenIds) {
					existing.OwnershipTimes = SortUintRangesAndMergeAdjacentAndIntersecting(
						append(existing.OwnershipTimes, curr.OwnershipTimes...),
					)
					merged = true
					mergedAny = true
					break
				}
				if uintRangesSliceEqual(curr.OwnershipTimes, existing.OwnershipTimes) {
					existing.TokenIds = SortUintRangesAndMergeAdjacentAndIntersecting(
						append(existing.TokenIds, curr.TokenIds...),
					)
					merged = true
					mergedAny = true
					break
				}
			}
			if !merged {
				next = append(next, curr)
			}
		}
		canonical = next
		if !mergedAny {
			break
		}
	}

	sort.Slice(canonical, func(i, j int) bool {
		return compareCanonicalBalancesForDigest(canonical[i], canonical[j]) < 0
	})

	return canonical, nil
}

// TransferDigestPreimage returns the exact length-prefixed UTF-8 preimage hashed by ComputeTransferDigest.
func TransferDigestPreimage(from string, to string, balances []*Balance) (string, error) {
	if from == "" {
		return "", sdkerrors.Wrap(ErrInvalidRequest, "from address cannot be empty for transfer digest")
	}
	if to == "" {
		return "", sdkerrors.Wrap(ErrInvalidRequest, "to address cannot be empty for transfer digest")
	}

	canonical, err := CanonicalizeBalancesForDigest(balances)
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
// binding a single transfer leg (from, to, balances).
func ComputeTransferDigest(from string, to string, balances []*Balance) (string, error) {
	preimage, err := TransferDigestPreimage(from, to, balances)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:]), nil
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

func uintRangesSliceEqual(a, b []*UintRange) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Start.Equal(b[i].Start) || !a[i].End.Equal(b[i].End) {
			return false
		}
	}
	return true
}
