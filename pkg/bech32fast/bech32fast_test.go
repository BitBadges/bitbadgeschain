package bech32fast

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// encodeBech32m builds a valid-checksum Bech32m string (BIP-350 constant 0x2bc830a3)
// for hrp + raw bytes so tests can assert Bech32m addresses are rejected identically
// to sdk.AccAddressFromBech32 (which only accepts Bech32 constant 1).
func encodeBech32m(hrp string, data []byte) string {
	const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	const bech32mConst = uint32(0x2bc830a3)

	// Convert 8-bit bytes to 5-bit groups with zero padding.
	var fiveBit []byte
	var acc uint32
	var bits uint32
	for _, b := range data {
		acc = (acc << 8) | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			fiveBit = append(fiveBit, byte((acc>>bits)&31))
		}
	}
	if bits > 0 {
		fiveBit = append(fiveBit, byte((acc<<(5-bits))&31))
	}

	chk := uint32(1)
	for i := 0; i < len(hrp); i++ {
		chk = bech32PolymodStep(chk) ^ uint32(hrp[i]>>5)
	}
	chk = bech32PolymodStep(chk)
	for i := 0; i < len(hrp); i++ {
		chk = bech32PolymodStep(chk) ^ uint32(hrp[i]&31)
	}
	for _, v := range fiveBit {
		chk = bech32PolymodStep(chk) ^ uint32(v)
	}
	for i := 0; i < 6; i++ {
		chk = bech32PolymodStep(chk)
	}
	polymod := chk ^ bech32mConst

	var b strings.Builder
	b.WriteString(hrp)
	b.WriteByte('1')
	for _, v := range fiveBit {
		b.WriteByte(charset[v])
	}
	for i := 0; i < 6; i++ {
		b.WriteByte(charset[(polymod>>uint(5*(5-i)))&31])
	}
	return b.String()
}

func TestBech32FastParityWithSDK(t *testing.T) {
	prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	addr20 := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	addr32 := sdk.AccAddress(bytes.Repeat([]byte{0x7f}, 32)).String()
	addr1 := sdk.AccAddress([]byte{0x01}).String()
	addr255 := sdk.AccAddress(bytes.Repeat([]byte{0xab}, 255)).String()
	bech32mValid := encodeBech32m(prefix, bytes.Repeat([]byte{0x42}, 20))

	cases := []struct {
		name string
		addr string
	}{
		{"valid_20byte_lower", addr20},
		{"valid_32byte_lower", addr32},
		{"valid_1byte_lower", addr1},
		{"valid_255byte_lower", addr255},
		{"valid_20byte_upper", strings.ToUpper(addr20)},
		{"valid_bech32m_must_reject", bech32mValid},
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

func TestBech32FastCustomAddressVerifierFallback(t *testing.T) {
	addr := sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)).String()
	cfg := sdk.GetConfig()
	prevVerifier := cfg.GetAddressVerifier()
	t.Cleanup(func() {
		cfg.SetAddressVerifier(prevVerifier)
	})

	// Prime the cached defaultSDKConfig pointer first to confirm live visibility
	// of SetAddressVerifier mutations on the cached *sdk.Config.
	require.True(t, IsValidCanonicalLowerAccAddr(addr))

	customErr := errors.New("custom address verifier rejected")
	calls := 0
	cfg.SetAddressVerifier(func(bz []byte) error {
		calls++
		return customErr
	})

	require.False(t, IsValidCanonicalLowerAccAddr(addr))

	err := ValidateAccAddress(addr)
	require.ErrorIs(t, err, customErr)
	require.Equal(t, 1, calls)

	acc, canon, err := AccAddressFromBech32WithCanonical(addr)
	require.ErrorIs(t, err, customErr)
	require.Nil(t, acc)
	require.Empty(t, canon)
	require.Equal(t, 2, calls)

	// Custom verifier that accepts must also be invoked and match SDK output.
	cfg.SetAddressVerifier(func(bz []byte) error {
		calls++
		return nil
	})
	require.NoError(t, ValidateAccAddress(addr))
	require.Equal(t, 3, calls)

	acc, canon, err = AccAddressFromBech32WithCanonical(addr)
	require.NoError(t, err)
	require.Equal(t, sdk.AccAddress(bytes.Repeat([]byte{0x42}, 20)), acc)
	require.Equal(t, addr, canon)
	require.Equal(t, 4, calls)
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
