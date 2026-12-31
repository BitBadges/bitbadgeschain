package types

import (
	"fmt"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// FractionalBalances is an ordered list of per-account fractional balances.
type FractionalBalances []FractionalBalance

// NewFractionalBalance constructs a FractionalBalance entry.
func NewFractionalBalance(address string, amount sdkmath.Int) FractionalBalance {
	return FractionalBalance{
		Address: address,
		Amount:  amount,
	}
}

// Validate checks that the entry carries a canonical bech32 address and a
// fractional amount strictly in (0, ConversionFactor()).
func (fb FractionalBalance) Validate() error {
	addr, err := sdk.AccAddressFromBech32(fb.Address)
	if err != nil {
		return fmt.Errorf("invalid address %q: %w", fb.Address, err)
	}
	if addr.String() != fb.Address {
		return fmt.Errorf("non-canonical address %q (expected %q)", fb.Address, addr.String())
	}
	return ValidateFractionalAmount(fb.Amount)
}

// Validate checks every entry and rejects duplicate canonical addresses.
func (fbs FractionalBalances) Validate() error {
	seen := make(map[string]struct{}, len(fbs))
	for i, fb := range fbs {
		if err := fb.Validate(); err != nil {
			return fmt.Errorf("balance[%d]: %w", i, err)
		}
		addr := sdk.MustAccAddressFromBech32(fb.Address)
		key := string(addr.Bytes())
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate fractional balance address %s", fb.Address)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// ValidateBasic performs stateless checks that do not require the EVM coin
// decimals global to be initialized (used during CLI genesis validation).
func (fbs FractionalBalances) ValidateBasic() error {
	seen := make(map[string]struct{}, len(fbs))
	for i, fb := range fbs {
		addr, err := sdk.AccAddressFromBech32(fb.Address)
		if err != nil {
			return fmt.Errorf("balance[%d]: invalid address %q: %w", i, fb.Address, err)
		}
		if addr.String() != fb.Address {
			return fmt.Errorf("balance[%d]: non-canonical address %q (expected %q)", i, fb.Address, addr.String())
		}
		if fb.Amount.IsNil() || !fb.Amount.IsPositive() {
			return fmt.Errorf("balance[%d]: amount must be positive, got %v", i, fb.Amount)
		}
		key := string(addr.Bytes())
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate fractional balance address %s", fb.Address)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// SumAmount returns the sum of all fractional balance amounts.
func (fbs FractionalBalances) SumAmount() sdkmath.Int {
	total := sdkmath.ZeroInt()
	for _, fb := range fbs {
		total = total.Add(fb.Amount)
	}
	return total
}

// NewGenesisState constructs a GenesisState with the given balances and remainder.
func NewGenesisState(balances FractionalBalances, remainder sdkmath.Int) *GenesisState {
	return &GenesisState{
		Balances:  balances,
		Remainder: remainder,
	}
}

// DefaultGenesisState returns an empty, solvent genesis state.
func DefaultGenesisState() *GenesisState {
	return NewGenesisState(FractionalBalances{}, sdkmath.ZeroInt())
}

// ValidateBasic performs stateless genesis checks that do not depend on the
// process-global EVM coin decimals being initialized yet.
func (gs *GenesisState) ValidateBasic() error {
	if gs == nil {
		return fmt.Errorf("nil genesis state")
	}
	if err := gs.Balances.ValidateBasic(); err != nil {
		return fmt.Errorf("invalid balances: %w", err)
	}
	if gs.Remainder.IsNil() {
		return fmt.Errorf("nil remainder amount")
	}
	if gs.Remainder.IsNegative() {
		return fmt.Errorf("negative remainder amount %s", gs.Remainder)
	}
	return nil
}

// Validate performs full genesis validation including bounds against
// ConversionFactor() and the whole-integer backing invariant.
func (gs *GenesisState) Validate() error {
	if gs == nil {
		return fmt.Errorf("nil genesis state")
	}
	if err := gs.Balances.Validate(); err != nil {
		return fmt.Errorf("invalid balances: %w", err)
	}
	if gs.Remainder.IsNil() {
		return fmt.Errorf("nil remainder amount")
	}
	if gs.Remainder.IsNegative() {
		return fmt.Errorf("negative remainder amount %s", gs.Remainder)
	}
	factor := ConversionFactor()
	if gs.Remainder.GTE(factor) {
		return fmt.Errorf("remainder %s exceeds maximum %s", gs.Remainder, factor.SubRaw(1))
	}

	total := gs.TotalAmountWithRemainder()
	if !total.Mod(factor).IsZero() {
		return fmt.Errorf(
			"sum of fractional balances (%s) + remainder (%s) is not a multiple of %s",
			gs.Balances.SumAmount(), gs.Remainder, factor,
		)
	}
	return nil
}

// TotalAmountWithRemainder returns sum(Balances) + Remainder.
func (gs *GenesisState) TotalAmountWithRemainder() sdkmath.Int {
	return gs.Balances.SumAmount().Add(gs.Remainder)
}
