package types

import (
	"fmt"

	sdkmath "cosmossdk.io/math"
	evmtypes "github.com/cosmos/evm/x/vm/types"
)

// ConversionFactor returns 10^(18 - baseDecimals), the number of extended
// (EVM) units per single integer (Cosmos bank) unit. On a 9-decimal chain this
// is 10^9, so valid stored fractional amounts lie in (0, 10^9).
func ConversionFactor() sdkmath.Int {
	return sdkmath.NewIntFromBigInt(evmtypes.GetEVMCoinDecimals().ConversionFactor().BigInt())
}

// IntegerCoinDenom returns the base Cosmos bank denomination (e.g. "ubadge").
func IntegerCoinDenom() string {
	return evmtypes.GetEVMCoinDenom()
}

// ExtendedCoinDenom returns the 18-decimal EVM denomination (e.g. "abadge").
func ExtendedCoinDenom() string {
	return evmtypes.GetEVMCoinExtendedDenom()
}

// IsExtendedDenomSameAsIntegerDenom reports whether the chain already uses an
// 18-decimal base denom so no fractional scaling is required.
func IsExtendedDenomSameAsIntegerDenom() bool {
	return IntegerCoinDenom() == ExtendedCoinDenom()
}

// TryDenomPair returns (integerDenom, extendedDenom, true) when the process
// EVM coin configuration has been initialized, or ("", "", false) if called
// before x/vm InitGenesis / HydrateGlobals has installed it.
func TryDenomPair() (intDenom, extDenom string, ok bool) {
	defer func() {
		if recover() != nil {
			intDenom, extDenom, ok = "", "", false
		}
	}()
	return IntegerCoinDenom(), ExtendedCoinDenom(), true
}

// ValidateFractionalAmount verifies that amt is strictly within (0, ConversionFactor()).
func ValidateFractionalAmount(amt sdkmath.Int) error {
	if amt.IsNil() {
		return fmt.Errorf("nil fractional amount")
	}
	if !amt.IsPositive() {
		return fmt.Errorf("fractional amount must be positive, got %s", amt)
	}
	factor := ConversionFactor()
	if amt.GTE(factor) {
		return fmt.Errorf("fractional amount %s exceeds maximum %s", amt, factor.SubRaw(1))
	}
	return nil
}
