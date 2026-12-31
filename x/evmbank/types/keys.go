package types

import sdk "github.com/cosmos/cosmos-sdk/types"

const (
	// ModuleName preserves the on-chain module account name, genesis key, and
	// store identity used by existing mainnet state.
	ModuleName = "precisebank"

	// StoreKey is the KVStore key for fractional balances and remainder state.
	StoreKey = ModuleName

	// RouterKey is the module router key.
	RouterKey = ModuleName
)

var (
	// FractionalBalancePrefix prefixes per-address fractional balances in the
	// KVStore: 0x01 || address_bytes -> math.Int (decimal ASCII bytes).
	FractionalBalancePrefix = []byte{0x01}

	// RemainderBalanceKey stores the unassigned reserve remainder directly in
	// the root KVStore: 0x02 -> math.Int (decimal ASCII bytes).
	RemainderBalanceKey = []byte{0x02}
)

// FractionalBalanceKey returns the unprefixed store key for address under
// FractionalBalancePrefix.
func FractionalBalanceKey(address sdk.AccAddress) []byte {
	return address.Bytes()
}
