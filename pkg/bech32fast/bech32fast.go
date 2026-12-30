package bech32fast

import (
	"os"
	"strings"
	"sync/atomic"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

var bech32LowerCharset = func() [256]uint8 {
	var t [256]uint8
	for i := range t {
		t[i] = 0xFF
	}
	const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	for i := 0; i < len(charset); i++ {
		t[charset[i]] = uint8(i)
	}
	return t
}()

func bech32PolymodStep(chk uint32) uint32 {
	b := chk >> 25
	chk = (chk & 0x1ffffff) << 5
	if b&1 != 0 {
		chk ^= 0x3b6a57b2
	}
	if b&2 != 0 {
		chk ^= 0x26508e6d
	}
	if b&4 != 0 {
		chk ^= 0x1ea119fa
	}
	if b&8 != 0 {
		chk ^= 0x3d4233dd
	}
	if b&16 != 0 {
		chk ^= 0x2a1462b3
	}
	return chk
}

var defaultSDKConfig atomic.Pointer[sdk.Config]

// GetSDKConfigFast returns the process-scoped *sdk.Config without invoking
// os.Executable/os.Hostname syscalls or locking the global registry mutex when
// COSMOS_SDK_CONFIG_SCOPE is unset (the default for all nodes and standard tests).
// Because Cosmos SDK never replaces or deletes configRegistry entries for a process,
// returning the cached pointer preserves live visibility of any unsealed mutations.
func GetSDKConfigFast() *sdk.Config {
	if os.Getenv(sdk.EnvConfigScope) != "" {
		return sdk.GetConfig()
	}
	if cfg := defaultSDKConfig.Load(); cfg != nil {
		return cfg
	}
	cfg := sdk.GetConfig()
	defaultSDKConfig.Store(cfg)
	return cfg
}

// verifyCanonicalLowerBech32AccAddr checks whether address is a canonical lowercase
// Bech32 account address matching sdk.AccAddressFromBech32 + accAddr.String() == address
// when no custom AddressVerifier is configured, returning the data start offset,
// 5-bit data length, decoded byte length, and validity.
func verifyCanonicalLowerBech32AccAddr(address string) (dataStart, dataLen, byteLen int, ok bool) {
	cfg := GetSDKConfigFast()
	if cfg.GetAddressVerifier() != nil {
		return 0, 0, 0, false
	}
	prefix := cfg.GetBech32AccountAddrPrefix()
	pLen := len(prefix)
	// Max length 1023 matches cosmos-sdk/types/bech32.DecodeAndConvert.
	// Minimum: prefix + '1' + at least 2 data chars (1 byte) + 6 checksum chars.
	if pLen == 0 || len(address) > 1023 || len(address) < pLen+9 {
		return 0, 0, 0, false
	}
	if address[pLen] != '1' || !strings.HasPrefix(address, prefix) {
		return 0, 0, 0, false
	}

	chk := uint32(1)
	for i := 0; i < pLen; i++ {
		c := prefix[i]
		if c < 33 || c > 126 || (c >= 'A' && c <= 'Z') {
			return 0, 0, 0, false
		}
		chk = bech32PolymodStep(chk) ^ uint32(c>>5)
	}
	chk = bech32PolymodStep(chk)
	for i := 0; i < pLen; i++ {
		chk = bech32PolymodStep(chk) ^ uint32(prefix[i]&31)
	}

	dataStart = pLen + 1
	dataLen = len(address) - dataStart - 6
	for i := dataStart; i < len(address); i++ {
		v := bech32LowerCharset[address[i]]
		if v == 0xFF {
			return 0, 0, 0, false
		}
		chk = bech32PolymodStep(chk) ^ uint32(v)
	}
	if chk != 1 {
		return 0, 0, 0, false
	}

	totalBits := dataLen * 5
	remBits := totalBits % 8
	if remBits >= 5 {
		return 0, 0, 0, false
	}
	if remBits > 0 {
		lastVal := bech32LowerCharset[address[dataStart+dataLen-1]]
		if lastVal&((uint8(1)<<remBits)-1) != 0 {
			return 0, 0, 0, false
		}
	}
	byteLen = totalBits / 8
	if byteLen < 1 || byteLen > 255 {
		return 0, 0, 0, false
	}
	return dataStart, dataLen, byteLen, true
}

// IsValidCanonicalLowerAccAddr performs a zero-allocation stack verification
// of a canonical lowercase Bech32 account address matching sdk.AccAddressFromBech32
// + accAddr.String() == address when no custom AddressVerifier is configured.
func IsValidCanonicalLowerAccAddr(address string) bool {
	_, _, _, ok := verifyCanonicalLowerBech32AccAddr(address)
	return ok
}

// ValidateAccAddress validates address identically to sdk.AccAddressFromBech32
// with a zero-allocation stack fast path for canonical lowercase addresses.
// Any non-matching case (uppercase Bech32, custom AddressVerifier, invalid input)
// falls back to sdk.AccAddressFromBech32 for 100% error and behavior parity.
func ValidateAccAddress(address string) error {
	if _, _, _, ok := verifyCanonicalLowerBech32AccAddr(address); ok {
		return nil
	}
	_, err := sdk.AccAddressFromBech32(address)
	return err
}

// AccAddressFromBech32 decodes address identically to sdk.AccAddressFromBech32
// with a single-allocation fast path for canonical lowercase addresses.
// Any non-matching case falls back to sdk.AccAddressFromBech32 for 100% parity.
func AccAddressFromBech32(address string) (sdk.AccAddress, error) {
	acc, _, err := AccAddressFromBech32WithCanonical(address)
	return acc, err
}

// AccAddressFromBech32WithCanonical decodes address identically to sdk.AccAddressFromBech32
// and also returns its canonical string spelling (acc.String()) without re-encoding
// Bech32 on the canonical lowercase fast path.
func AccAddressFromBech32WithCanonical(address string) (sdk.AccAddress, string, error) {
	dataStart, dataLen, byteLen, ok := verifyCanonicalLowerBech32AccAddr(address)
	if !ok {
		acc, err := sdk.AccAddressFromBech32(address)
		if err != nil {
			return nil, "", err
		}
		return acc, acc.String(), nil
	}

	out := make(sdk.AccAddress, byteLen)
	var acc uint32
	var bits uint32
	j := 0
	end := dataStart + dataLen
	for i := dataStart; i < end; i++ {
		acc = (acc << 5) | uint32(bech32LowerCharset[address[i]])
		bits += 5
		if bits >= 8 {
			bits -= 8
			out[j] = byte(acc >> bits)
			j++
		}
	}
	return out, address, nil
}
