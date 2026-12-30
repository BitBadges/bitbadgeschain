package tokenization

import (
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
)

// ValidateAddress validates that an address is not zero
func ValidateAddress(addr common.Address, fieldName string) error {
	if addr == (common.Address{}) {
		return ErrInvalidInput(fmt.Sprintf("%s cannot be zero address", fieldName))
	}
	return nil
}

// ValidateAddresses validates that an address array is not empty and contains no zero addresses
func ValidateAddresses(addrs []common.Address, fieldName string) error {
	if len(addrs) == 0 {
		return ErrInvalidInput(fmt.Sprintf("%s cannot be empty", fieldName))
	}
	if len(addrs) > MaxRecipients {
		return ErrInvalidInput(fmt.Sprintf("%s size (%d) exceeds maximum allowed size (%d)", fieldName, len(addrs), MaxRecipients))
	}
	for i, addr := range addrs {
		if addr == (common.Address{}) {
			return ErrInvalidInput(fmt.Sprintf("%s[%d] cannot be zero address", fieldName, i))
		}
	}
	return nil
}

// ValidateBigIntRange validates that a big.Int range is valid:
// - Both start and end are non-nil
// - Both are non-negative
// - Both are within uint256 bounds (for EVM compatibility)
// - start <= end
func ValidateBigIntRange(start, end *big.Int, fieldName string) error {
	// Check for nil
	if start == nil {
		return ErrInvalidInput(fmt.Sprintf("%s.start cannot be nil", fieldName))
	}
	if end == nil {
		return ErrInvalidInput(fmt.Sprintf("%s.end cannot be nil", fieldName))
	}
	// Check overflow (includes negative check)
	if err := CheckOverflow(start, fmt.Sprintf("%s.start", fieldName)); err != nil {
		return err
	}
	if err := CheckOverflow(end, fmt.Sprintf("%s.end", fieldName)); err != nil {
		return err
	}
	// Check start <= end
	if start.Cmp(end) > 0 {
		return ErrInvalidInput(fmt.Sprintf("%s: start (%s) cannot be greater than end (%s)", fieldName, start.String(), end.String()))
	}
	return nil
}

// ValidateBigIntRanges validates that all big.Int ranges in a slice are valid
func ValidateBigIntRanges(ranges []struct {
	Start *big.Int `json:"start"`
	End   *big.Int `json:"end"`
}, fieldName string,
) error {
	if len(ranges) == 0 {
		return ErrInvalidInput(fmt.Sprintf("%s cannot be empty", fieldName))
	}
	for i, r := range ranges {
		if err := ValidateBigIntRange(r.Start, r.End, fmt.Sprintf("%s[%d]", fieldName, i)); err != nil {
			return err
		}
	}
	return nil
}

// ValidateAmount validates that an amount is valid:
// - Non-nil
// - Greater than zero
// - Within uint256 bounds (for EVM compatibility)
func ValidateAmount(amount *big.Int, fieldName string) error {
	if amount == nil {
		return ErrInvalidInput(fmt.Sprintf("%s cannot be nil", fieldName))
	}
	if amount.Sign() <= 0 {
		return ErrInvalidInput(fmt.Sprintf("%s must be greater than zero, got %s", fieldName, amount.String()))
	}
	// Check uint256 overflow
	if err := CheckOverflow(amount, fieldName); err != nil {
		return err
	}
	return nil
}

// ValidateNonOverlappingRanges checks if any ranges in the array overlap
func ValidateNonOverlappingRanges(ranges []struct {
	Start *big.Int `json:"start"`
	End   *big.Int `json:"end"`
}, fieldName string) error {
	n := len(ranges)
	if n <= 1 {
		return nil
	}

	// Single-pass validation and O(n) zero-allocation fast path when ranges are
	// already strictly sorted and non-overlapping. Nil bounds are rejected upfront;
	// inverted ranges fall back to the legacy nested loop so edge-case behavior stays identical.
	strictlyDisjoint := true
	for i, r := range ranges {
		if r.Start == nil {
			return ErrInvalidInput(fmt.Sprintf("%s[%d].start cannot be nil", fieldName, i))
		}
		if r.End == nil {
			return ErrInvalidInput(fmt.Sprintf("%s[%d].end cannot be nil", fieldName, i))
		}
		if r.Start.Cmp(r.End) > 0 {
			return validateNonOverlappingRangesSlow(ranges, fieldName)
		}
		if i > 0 && strictlyDisjoint && ranges[i-1].End.Cmp(r.Start) >= 0 {
			strictlyDisjoint = false
		}
	}
	if strictlyDisjoint {
		return nil
	}

	type indexedBigRange struct {
		idx   int
		start *big.Int
		end   *big.Int
	}
	indexed := make([]indexedBigRange, n)
	for i, r := range ranges {
		indexed[i] = indexedBigRange{idx: i, start: r.Start, end: r.End}
	}
	slices.SortFunc(indexed, func(a, b indexedBigRange) int {
		if c := a.start.Cmp(b.start); c != 0 {
			return c
		}
		if a.idx < b.idx {
			return -1
		}
		if a.idx > b.idx {
			return 1
		}
		return 0
	})

	minI := math.MaxInt
	maxEnd := indexed[0].end
	for p := 0; p < n; p++ {
		overlaps := (p > 0 && indexed[p].start.Cmp(maxEnd) <= 0) ||
			(p+1 < n && indexed[p+1].start.Cmp(indexed[p].end) <= 0)
		if overlaps && indexed[p].idx < minI {
			minI = indexed[p].idx
		}
		if indexed[p].end.Cmp(maxEnd) > 0 {
			maxEnd = indexed[p].end
		}
	}
	if minI == math.MaxInt {
		return nil
	}

	ri := ranges[minI]
	for j := minI + 1; j < n; j++ {
		rj := ranges[j]
		if ri.Start.Cmp(rj.End) <= 0 && rj.Start.Cmp(ri.End) <= 0 {
			return ErrInvalidInput(fmt.Sprintf("%s contains overlapping ranges: [%s, %s] and [%s, %s]",
				fieldName,
				ri.Start.String(), ri.End.String(),
				rj.Start.String(), rj.End.String()))
		}
	}

	return nil
}

func validateNonOverlappingRangesSlow(ranges []struct {
	Start *big.Int `json:"start"`
	End   *big.Int `json:"end"`
}, fieldName string) error {
	for i := 0; i < len(ranges); i++ {
		if ranges[i].Start == nil || ranges[i].End == nil {
			return ErrInvalidInput(fmt.Sprintf("%s[%d] start/end cannot be nil", fieldName, i))
		}
		for j := i + 1; j < len(ranges); j++ {
			if ranges[j].Start == nil || ranges[j].End == nil {
				return ErrInvalidInput(fmt.Sprintf("%s[%d] start/end cannot be nil", fieldName, j))
			}
			if ranges[i].Start.Cmp(ranges[j].End) <= 0 && ranges[j].Start.Cmp(ranges[i].End) <= 0 {
				return ErrInvalidInput(fmt.Sprintf("%s contains overlapping ranges: [%s, %s] and [%s, %s]",
					fieldName,
					ranges[i].Start.String(), ranges[i].End.String(),
					ranges[j].Start.String(), ranges[j].End.String()))
			}
		}
	}
	return nil
}

// ValidateCollectionId validates that a collection ID is valid:
// - Non-nil
// - Non-negative
// - Non-zero (except for new collection creation where 0 means "assign new ID")
// - Within uint256 bounds (for EVM compatibility)
func ValidateCollectionId(collectionId *big.Int) error {
	if collectionId == nil {
		return ErrInvalidInput("collectionId cannot be nil")
	}
	// Check uint256 overflow (includes negative check)
	if err := CheckOverflow(collectionId, "collectionId"); err != nil {
		return err
	}
	if collectionId.Sign() == 0 {
		return ErrInvalidInput("collectionId cannot be zero")
	}
	return nil
}

// ValidateString validates that a string is not empty
func ValidateString(s, fieldName string) error {
	if s == "" {
		return ErrInvalidInput(fmt.Sprintf("%s cannot be empty", fieldName))
	}
	return nil
}
