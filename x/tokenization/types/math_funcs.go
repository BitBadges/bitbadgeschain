package types

import (
	"math/big"
	"math/bits"

	sdkmath "cosmossdk.io/math"
)

// Add adds two sdkmath.Uints. Note: This function does not check for overflow.
// Use SafeAddWithOverflowCheck if overflow protection is needed.
func Add(left sdkmath.Uint, right sdkmath.Uint) sdkmath.Uint {
	return left.Add(right)
}

// SafeAddWithOverflowCheck adds two sdkmath.Uints and returns an error if the result overflows.
// sdkmath.Uint panics once a value needs more than 256 bits, so the bound is checked up front.
func SafeAddWithOverflowCheck(left sdkmath.Uint, right sdkmath.Uint) (sdkmath.Uint, error) {
	lBI := left.BigIntMut()
	rBI := right.BigIntMut()
	if lBI.IsUint64() && rBI.IsUint64() {
		sum, carry := bits.Add64(lBI.Uint64(), rBI.Uint64(), 0)
		if carry == 0 {
			return newUintFromU64(sum), nil
		}
	}
	var sum big.Int
	sum.Add(lBI, rBI)
	if sum.BitLen() > sdkmath.MaxBitLen {
		return zeroBalanceUint, ErrOverflow
	}
	return sdkmath.NewUintFromBigInt(&sum), nil
}

// Safe subtracts two sdkmath.Uints and returns an error if the result underflows sdkmath.Uint.
func SafeSubtract(left sdkmath.Uint, right sdkmath.Uint) (sdkmath.Uint, error) {
	lBI := left.BigIntMut()
	rBI := right.BigIntMut()
	if lBI.IsUint64() && rBI.IsUint64() {
		lv := lBI.Uint64()
		rv := rBI.Uint64()
		if rv > lv {
			return zeroBalanceUint, ErrUnderflow
		}
		return newUintFromU64(lv - rv), nil
	}
	if rBI.Cmp(lBI) > 0 {
		return zeroBalanceUint, ErrUnderflow
	}
	return left.Sub(right), nil
}

// SafeMulBoundedToUint64 multiplies two sdkmath.Uints and returns the product.
// Returns ErrOverflow if the product would exceed MaxUint64 (e.g. for Cosmos SDK coin amounts).
// Use this before converting amounts to bank coins or any uint64-bounded use.
func SafeMulBoundedToUint64(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	bBI := b.BigIntMut()
	if bBI.Sign() == 0 {
		return zeroBalanceUint, nil
	}
	aBI := a.BigIntMut()
	if aBI.Sign() == 0 {
		return zeroBalanceUint, nil
	}
	if !aBI.IsUint64() || !bBI.IsUint64() {
		return zeroBalanceUint, ErrOverflow
	}
	hi, lo := bits.Mul64(aBI.Uint64(), bBI.Uint64())
	if hi != 0 {
		return zeroBalanceUint, ErrOverflow
	}
	return newUintFromU64(lo), nil
}
