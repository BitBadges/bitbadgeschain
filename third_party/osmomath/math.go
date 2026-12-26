package osmomath

import (
	"fmt"
	"math/big"
)

// Don't EVER change after initializing
// TODO: Analyze choice here.
var powPrecision, _ = NewDecFromStr("0.00000001")

const powIterationLimit = 200

var (
	one_half Dec = MustNewDecFromStr("0.5")
	one      Dec = OneDec()
	two      Dec = MustNewDecFromStr("2")
	ten      Dec = MustNewDecFromStr("10")

	// Argument reduction bounds [2/3, 4/3] ensure |m - 1| <= 1/3 so the
	// Maclaurin series converges geometrically with ratio <= 1/3 per term.
	twoThirdsBigDec  = MustNewBigDecFromStr("0.666666666666666666666666666666666667")
	fourThirdsBigDec = MustNewBigDecFromStr("1.333333333333333333333333333333333333")

	// Stopping threshold in BigDec (36 decimals) for the reduced Maclaurin series.
	// With |x| <= 1/3, the remaining tail satisfies |tail| < |term| * |x| / (1 - |x|) <= 0.5 * |term|.
	// Stopping at 1e-26 bounds tail error below 5e-27 (far below Dec's 1e-18 ULP) in <= 55 iterations.
	powApproxSeriesThreshold = MustNewBigDecFromStr("0.00000000000000000000000001")

	// https://www.wolframalpha.com/input?i=2.718281828459045235360287471352662498&assumption=%22ClashPrefs%22+-%3E+%7B%22Math%22%7D
	// nolint: unused
	eulersNumber = MustNewBigDecFromStr("2.718281828459045235360287471352662498")
)

// Returns the internal "power precision".
// All fractional exponentiation in osmosis is expected to be accurate up to
// powPrecision.
func GetPowPrecision() Dec {
	return powPrecision.Clone()
}

/*********************************************************/

// AbsDifferenceWithSign returns | a - b |, (a - b).sign()
// a is mutated and returned.
func AbsDifferenceWithSign(a, b Dec) (Dec, bool) {
	if a.GTE(b) {
		return a.SubMut(b), false
	} else {
		return a.NegMut().AddMut(b), true
	}
}

func absDifferenceWithSignBigDec(a, b BigDec) (BigDec, bool) {
	if a.GTE(b) {
		return a.SubMut(b), false
	}
	return a.NegMut().AddMut(b), true
}

// func largeBasePow(base Dec, exp Dec) Dec {
// 	// pow requires the base to be <= 2
// }

// Pow computes base^(exp)
// However since the exponent is not an integer, we must do an approximation algorithm.
// TODO: In the future, lets add some optimized routines for common exponents, e.g. for common wIn / wOut ratios
// Many simple exponents like 2:1 pools.
func Pow(base Dec, exp Dec) Dec {
	// Exponentiation of a negative base with an arbitrary real exponent is not closed within the reals.
	// You can see this by recalling that `i = (-1)^(.5)`. We have to go to complex numbers to define this.
	// (And would have to implement complex logarithms)
	// We don't have a need for negative bases, so we don't include any such logic.
	if !base.IsPositive() {
		panic(fmt.Errorf("base must be greater than 0"))
	}
	// TODO: Remove this if we want to generalize the function,
	// we can adjust the algorithm in this setting.
	if base.GTE(two) {
		panic(fmt.Errorf("base must be lesser than two"))
	}

	// We will use an approximation algorithm to compute the power.
	// Since computing an integer power is easy, we split up the exponent into
	// an integer component and a fractional component.
	integer := exp.TruncateDec()
	fractional := exp.Sub(integer)

	integerPow := base.Power(uint64(integer.TruncateInt64()))

	if fractional.IsZero() {
		return integerPow
	}

	fractionalPow := PowApprox(base, fractional, powPrecision)

	return integerPow.MulMut(fractionalPow)
}

// Contract: 0 < base <= 2
// 0 <= exp < 1.
func PowApprox(originalBase Dec, exp Dec, precision Dec) Dec {
	res, _ := powApproxWithIters(originalBase, exp, precision)
	return res
}

func powApproxWithIters(originalBase Dec, exp Dec, precision Dec) (Dec, int64) {
	if !originalBase.IsPositive() {
		panic(fmt.Errorf("base must be greater than 0"))
	}
	if exp.IsNegative() {
		panic(fmt.Errorf("exponent must be non-negative"))
	}

	if exp.IsZero() || originalBase.Equal(one) {
		return OneDec(), 0
	}
	if exp.Equal(one) {
		return originalBase.Clone(), 0
	}

	// Common case optimization
	// Optimize for it being equal to one-half
	if exp.Equal(one_half) {
		output, err := originalBase.ApproxSqrt()
		if err != nil {
			panic(err)
		}
		return output, 0
	}

	// Reduce originalBase by exact powers of two into [2/3, 4/3] so that
	// x = m - 1 satisfies |x| <= 1/3:
	//   originalBase = m * 2^(-shiftNeg)  =>  originalBase^exp = m^exp / 2^(shiftNeg * exp)
	//   originalBase = m * 2^(shiftPos)   =>  originalBase^exp = m^exp * 2^(shiftPos * exp)
	// This keeps the Maclaurin series strictly geometrically convergent with
	// ratio <= 1/3 per step, bounding both iteration count (<= 55) and tail error
	// (|tail| <= 0.5 * |term| < 5e-27).
	base := BigDecFromDec(originalBase)
	expBig := BigDecFromDec(exp)

	var shiftNeg int64
	for base.LT(twoThirdsBigDec) {
		base.i.Lsh(base.i, 1)
		shiftNeg++
	}
	var shiftPos int64
	for base.GT(fourThirdsBigDec) {
		base.i.Rsh(base.i, 1)
		shiftPos++
	}

	threshold := powApproxSeriesThreshold
	if precision.IsPositive() {
		precBig := BigDecFromDec(precision)
		if precBig.LT(threshold) {
			threshold = precBig
		}
	}

	x, xneg := absDifferenceWithSignBigDec(base, oneBigDec)
	sum := OneBigDec()
	var iters int64
	if !x.IsZero() {
		term := OneBigDec()
		negative := false
		a := expBig.Clone()
		bigK := ZeroBigDec()
		bigI := new(big.Int)

		for i := int64(1); term.GTE(threshold); i++ {
			iters = i
			// On this line, bigK == i-1.
			c, cneg := absDifferenceWithSignBigDec(a, bigK)
			// Advance bigK to i.
			bigK.AddMut(oneBigDec)
			bigI.SetInt64(i)

			term.MulMut(c).MulMut(x)
			term.i.Quo(term.i, bigI)

			// a is mutated by absDifferenceWithSignBigDec, reset to expBig.
			a.i.Set(expBig.i)

			if term.IsZero() {
				break
			}
			if xneg {
				negative = !negative
			}
			if cneg {
				negative = !negative
			}

			if negative {
				sum.SubMut(term)
			} else {
				sum.AddMut(term)
			}

			if i == powIterationLimit {
				panic(fmt.Errorf("failed to reach precision within %d iterations, best guess: %s for %s^%s", powIterationLimit, sum, originalBase, exp))
			}
		}
	}

	if shiftNeg > 0 {
		scale := Exp2(expBig.MulInt64(shiftNeg))
		sum.QuoTruncateMut(scale)
	} else if shiftPos > 0 {
		scale := Exp2(expBig.MulInt64(shiftPos))
		sum = sum.MulTruncate(scale)
	}

	return sum.Dec(), iters
}

// OrderOfMagnitude calculates the order of magnitude without using logarithms.
// CONTRACT: num must be positive or zero. Panics if not
func OrderOfMagnitude(num Dec) int {
	if num.IsZero() {
		return 0
	}
	if !num.IsPositive() {
		panic(fmt.Errorf("num must be positive or zero, was (%s)", num))
	}

	// Make a copy so we don't mutate the original
	num = num.Clone()

	order := 0
	for num.GTE(ten) {
		num.QuoMut(ten)
		order++
	}

	for num.LT(one) {
		num.MulMut(ten)
		order--
	}

	return order
}
