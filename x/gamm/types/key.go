package types

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

const (
	ModuleName = "gamm"

	StoreKey = ModuleName

	RouterKey = ModuleName

	QuerierRoute = ModuleName

	GAMMTokenPrefix = "gamm/pool/"
)

var (
	// KeyNextGlobalPoolId defines key to store the next Pool ID to be used.
	KeyNextGlobalPoolId = []byte{0x01}
	// KeyPrefixPools defines prefix to store pools.
	KeyPrefixPools = []byte{0x02}
	// KeyTotalLiquidity defines key to store total liquidity.
	KeyTotalLiquidity = []byte{0x03}

	KeyPrefixMigrationInfoBalancerPool = []byte{0x04}
	KeyPrefixMigrationInfoCLPool       = []byte{0x05}
)

func MustGetPoolIdFromShareDenom(denom string) uint64 {
	number, err := GetPoolIdFromShareDenom(denom)
	if err != nil {
		panic(err)
	}
	return number
}

func GetPoolIdFromShareDenom(denom string) (uint64, error) {
	if !strings.HasPrefix(denom, GAMMTokenPrefix) {
		return 0, fmt.Errorf("invalid gamm share denom %q: missing prefix %q", denom, GAMMTokenPrefix)
	}
	numberStr := strings.TrimPrefix(denom, GAMMTokenPrefix)
	number, err := strconv.ParseUint(numberStr, 10, 64)
	if err != nil {
		return 0, err
	}
	if GetPoolShareDenom(number) != denom {
		return 0, fmt.Errorf("non-canonical gamm share denom %q", denom)
	}
	return number, nil
}

func GetDenomPrefix(denom string) []byte {
	key := make([]byte, len(KeyTotalLiquidity)+len(denom))
	copy(key, KeyTotalLiquidity)
	copy(key[len(KeyTotalLiquidity):], denom)
	return key
}

func GetPoolShareDenom(poolId uint64) string {
	var buf [32]byte
	b := append(buf[:0], GAMMTokenPrefix...)
	b = strconv.AppendUint(b, poolId, 10)
	return string(b)
}

func GetKeyPrefixPools(poolId uint64) []byte {
	key := make([]byte, len(KeyPrefixPools)+8)
	copy(key, KeyPrefixPools)
	binary.BigEndian.PutUint64(key[len(KeyPrefixPools):], poolId)
	return key
}

func GetKeyPrefixMigrationInfoBalancerPool(balancerPoolId uint64) []byte {
	key := make([]byte, len(KeyPrefixMigrationInfoBalancerPool)+8)
	copy(key, KeyPrefixMigrationInfoBalancerPool)
	binary.BigEndian.PutUint64(key[len(KeyPrefixMigrationInfoBalancerPool):], balancerPoolId)
	return key
}

func GetKeyPrefixMigrationInfoPoolCLPool(concentratedPoolId uint64) []byte {
	key := make([]byte, len(KeyPrefixMigrationInfoCLPool)+8)
	copy(key, KeyPrefixMigrationInfoCLPool)
	binary.BigEndian.PutUint64(key[len(KeyPrefixMigrationInfoCLPool):], concentratedPoolId)
	return key
}
