package bech32fast

import (
	"bytes"
	"strings"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestBech32FastParityWithSDK(t *testing.T) {
	addr20 := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	addr32 := sdk.AccAddress(bytes.Repeat([]byte{0x7f}, 32)).String()
	addr1 := sdk.AccAddress([]byte{0x01}).String()
	addr255 := sdk.AccAddress(bytes.Repeat([]byte{0xab}, 255)).String()

	cases := []struct {
		name string
		addr string
	}{
		{"valid_20byte_lower", addr20},
		{"valid_32byte_lower", addr32},
		{"valid_1byte_lower", addr1},
		{"valid_255byte_lower", addr255},
		{"valid_20byte_upper", strings.ToUpper(addr20)},
		{"mixed_case", strings.ToUpper(addr20[:6]) + addr20[6:]},
		{"empty", ""},
		{"whitespace", "   "},
		{"leading_space", " " + addr20},
		{"trailing_space", addr20 + " "},
		{"wrong_prefix", "cosmos1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqnrql8a"},
		{"corrupted_checksum", addr20[:len(addr20)-1] + "q"},
		{"too_short", "bb1qqqqqq"},
		{"invalid_char", addr20[:len(addr20)-2] + "b1"},
		{"non_ascii", addr20[:4] + "\xff" + addr20[5:]},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantAcc, wantErr := sdk.AccAddressFromBech32(tc.addr)
			gotAcc, gotCanon, gotErr := AccAddressFromBech32WithCanonical(tc.addr)
			gotValErr := ValidateAccAddress(tc.addr)

			if wantErr != nil {
				require.Error(t, gotErr)
				require.Equal(t, wantErr.Error(), gotErr.Error())
				require.Error(t, gotValErr)
				require.Equal(t, wantErr.Error(), gotValErr.Error())
				require.Nil(t, gotAcc)
				require.Empty(t, gotCanon)
			} else {
				require.NoError(t, gotErr)
				require.NoError(t, gotValErr)
				require.Equal(t, wantAcc, gotAcc)
				require.Equal(t, wantAcc.String(), gotCanon)
			}
		})
	}
}

func BenchmarkValidateAccAddress_SDK(b *testing.B) {
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := sdk.AccAddressFromBech32(addr); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateAccAddress_Fast(b *testing.B) {
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateAccAddress(addr); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAccAddressFromBech32_Fast(b *testing.B) {
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := AccAddressFromBech32(addr); err != nil {
			b.Fatal(err)
		}
	}
}
