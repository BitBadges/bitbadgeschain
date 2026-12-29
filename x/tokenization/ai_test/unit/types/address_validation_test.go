package types_test

import (
	"bytes"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// TestAddressValidation_ValidAddress tests valid address validation
func TestAddressValidation_ValidAddress(t *testing.T) {
	validAddress := sdk.AccAddress(bytes.Repeat([]byte{0x01}, 20)).String()

	err := types.ValidateAddress(validAddress, false)
	require.NoError(t, err, "canonical bech32 address should pass validation")
}

// TestAddressValidation_InvalidAddress tests invalid address validation
func TestAddressValidation_InvalidAddress(t *testing.T) {
	invalidAddress := "invalid-address"

	err := types.ValidateAddress(invalidAddress, false)
	require.Error(t, err, "invalid address should fail validation")
}

// TestAddressValidation_MintAddress tests Mint address validation
func TestAddressValidation_MintAddress(t *testing.T) {
	mintAddress := "Mint"

	// With allowMint=true, Mint should be valid
	err := types.ValidateAddress(mintAddress, true)
	require.NoError(t, err, "Mint address should be valid when allowMint=true")

	// With allowMint=false, Mint should be invalid
	err = types.ValidateAddress(mintAddress, false)
	require.Error(t, err, "Mint address should be invalid when allowMint=false")
}

// TestAddressValidation_EmptyAddress tests empty address validation
func TestAddressValidation_EmptyAddress(t *testing.T) {
	emptyAddress := ""

	err := types.ValidateAddress(emptyAddress, false)
	require.Error(t, err, "empty address should fail validation")
}

// TestAddressValidation_TotalAddress tests Total address validation
func TestAddressValidation_TotalAddress(t *testing.T) {
	totalAddress := "Total"

	// Total address should be invalid (not explicitly allowed)
	err := types.ValidateAddress(totalAddress, false)
	require.Error(t, err, "Total address should be invalid")
}

