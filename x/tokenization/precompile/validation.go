package tokenization

import (
	"fmt"
	"math/big"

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
	if len(ranges) <= 1 {
		return nil
	}

	// Using a simple O(n^2) comparison since arrays are typically small
	for i := 0; i < len(ranges); i++ {
		for j := i + 1; j < len(ranges); j++ {
			// Check if ranges[i] and ranges[j] overlap
			// Ranges overlap if: start_i <= end_j AND start_j <= end_i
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
