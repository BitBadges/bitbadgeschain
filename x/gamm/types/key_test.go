package types_test

import (
	"math"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

func TestGetPoolShareDenom(t *testing.T) {
	denom := types.GetPoolShareDenom(0)
	require.NoError(t, sdk.ValidateDenom(denom))
	require.Equal(t, "gamm/pool/0", denom)

	denom = types.GetPoolShareDenom(10)
	require.NoError(t, sdk.ValidateDenom(denom))
	require.Equal(t, "gamm/pool/10", denom)

	denom = types.GetPoolShareDenom(math.MaxUint64)
	require.NoError(t, sdk.ValidateDenom(denom))
	require.Equal(t, "gamm/pool/18446744073709551615", denom)
}

func TestGetPoolIdFromShareDenom(t *testing.T) {
	tests := []struct {
		name        string
		denom       string
		expectedId  uint64
		expectError bool
	}{
		{
			name:       "Valid pool id zero",
			denom:      "gamm/pool/0",
			expectedId: 0,
		},
		{
			name:       "Valid pool id one",
			denom:      "gamm/pool/1",
			expectedId: 1,
		},
		{
			name:       "Valid pool id 42",
			denom:      "gamm/pool/42",
			expectedId: 42,
		},
		{
			name:       "Valid pool id 123",
			denom:      "gamm/pool/123",
			expectedId: 123,
		},
		{
			name:       "Valid max uint64 pool id",
			denom:      "gamm/pool/18446744073709551615",
			expectedId: math.MaxUint64,
		},
		{
			name:        "Leading zero",
			denom:       "gamm/pool/01",
			expectError: true,
		},
		{
			name:        "Double zero",
			denom:       "gamm/pool/00",
			expectError: true,
		},
		{
			name:        "Negative pool id",
			denom:       "gamm/pool/-1",
			expectError: true,
		},
		{
			name:        "Plus-prefixed pool id",
			denom:       "gamm/pool/+1",
			expectError: true,
		},
		{
			name:        "Missing gamm prefix (partial pool/1)",
			denom:       "pool/1",
			expectError: true,
		},
		{
			name:        "Truncated prefix (gamm/p/1)",
			denom:       "gamm/p/1",
			expectError: true,
		},
		{
			name:        "Prefix cutset char before digits (gamm/pool/l1)",
			denom:       "gamm/pool/l1",
			expectError: true,
		},
		{
			name:        "Repeated prefix chars (gggamm/pool/1)",
			denom:       "gggamm/pool/1",
			expectError: true,
		},
		{
			name:        "Extra slash after prefix (gamm/pool//1)",
			denom:       "gamm/pool//1",
			expectError: true,
		},
		{
			name:        "Bare number without prefix",
			denom:       "1",
			expectError: true,
		},
		{
			name:        "Empty string",
			denom:       "",
			expectError: true,
		},
		{
			name:        "Empty pool id",
			denom:       "gamm/pool/",
			expectError: true,
		},
		{
			name:        "Non-numeric pool id",
			denom:       "gamm/pool/abc",
			expectError: true,
		},
		{
			name:        "Uint64 overflow",
			denom:       "gamm/pool/18446744073709551616",
			expectError: true,
		},
		{
			name:        "Trailing characters",
			denom:       "gamm/pool/1abc",
			expectError: true,
		},
		{
			name:        "Trailing slash",
			denom:       "gamm/pool/1/",
			expectError: true,
		},
		{
			name:        "Trailing space",
			denom:       "gamm/pool/1 ",
			expectError: true,
		},
		{
			name:        "Leading space",
			denom:       "gamm/pool/ 1",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := types.GetPoolIdFromShareDenom(tt.denom)
			if tt.expectError {
				require.Error(t, err)
				require.Equal(t, uint64(0), id)
				require.Panics(t, func() {
					types.MustGetPoolIdFromShareDenom(tt.denom)
				})
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.expectedId, id)
			require.Equal(t, tt.denom, types.GetPoolShareDenom(id))
			require.Equal(t, tt.expectedId, types.MustGetPoolIdFromShareDenom(tt.denom))
		})
	}
}
