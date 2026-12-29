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

	// 48-decimal (12 guard digits beyond BigDec's 36 decimals) integer-only workspace
	// constants for directional BigDec exponentiation.
	powBigDecGuardFactor     = new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)
	powBigDecWorkScale       = new(big.Int).Exp(big.NewInt(10), big.NewInt(48), nil)
	powBigDecWorkScaleSq     = new(big.Int).Exp(big.NewInt(10), big.NewInt(96), nil)
	powBigDecWorkTwoThirds   = mustBigIntFromStr("666666666666666666666666666666666666666666666667")
	powBigDecWorkFourThirds  = mustBigIntFromStr("1333333333333333333333333333333333333333333333333")
	powBigDecSeriesThreshold = big.NewInt(1000)    // 1e-45 in 10^48 scale (tail < 5e-46)
	powBigDecErrMargin       = big.NewInt(1000000) // 1e-42 in 10^48 scale (>500x worst-case error, 1e-6 of 1 BigDec ULP)
	ln2Scale50               = mustBigIntFromStr("69314718055994530941723212145817656807550013436026")
	fourTimesTen50           = new(big.Int).Mul(big.NewInt(4), new(big.Int).Exp(big.NewInt(10), big.NewInt(50), nil))

	// https://www.wolframalpha.com/input?i=2.718281828459045235360287471352662498&assumption=%22ClashPrefs%22+-%3E+%7B%22Math%22%7D
	// nolint: unused
	eulersNumber = MustNewBigDecFromStr("2.718281828459045235360287471352662498")
)

func mustBigIntFromStr(s string) *big.Int {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		panic(fmt.Sprintf("invalid big.Int constant: %s", s))
	}
	return v
}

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

func mulBigDecDirectedChecked(a, b *big.Int, round RoundingDirection) (*big.Int, error) {
	prod := new(big.Int).Mul(a, b)
	var chopped *big.Int
	switch round {
	case RoundUp:
		chopped = chopPrecisionAndRoundUpMut(prod, defaultBigDecPrecisionReuse)
	case RoundDown:
		chopped = chopPrecisionAndTruncateMut(prod, defaultBigDecPrecisionReuse)
	default:
		chopped = chopPrecisionAndRound(prod)
	}
	if chopped.BitLen() > maxDecBitLen {
		return nil, fmt.Errorf("bigdec multiplication overflow")
	}
	return chopped, nil
}

// PowerIntegerDirected raises a non-negative BigDec d to an integer power with
// directional rounding at each step.
// Contract: d >= 0 (non-nil). Panics if violated or on BigDec overflow.
func (d BigDec) PowerIntegerDirected(power uint64, round RoundingDirection) BigDec {
	res, err := powerIntegerDirectedChecked(d, power, round)
	if err != nil {
		panic(err)
	}
	return res
}

func powerIntegerDirectedChecked(d BigDec, power uint64, round RoundingDirection) (BigDec, error) {
	if d.IsNil() {
		return BigDec{}, fmt.Errorf("base cannot be nil")
	}
	if d.IsNegative() {
		return BigDec{}, fmt.Errorf("base must be non-negative")
	}
	if power == 0 {
		return OneBigDec(), nil
	}
	if power == 1 {
		return d.Clone(), nil
	}
	if d.Equal(oneBigDec) {
		return OneBigDec(), nil
	}
	if d.IsZero() {
		return ZeroBigDec(), nil
	}

	tmp := new(big.Int).Set(defaultBigDecPrecisionReuse)
	cur := new(big.Int).Set(d.i)
	for i := power; i > 0; i >>= 1 {
		if i&1 == 1 {
			var err error
			tmp, err = mulBigDecDirectedChecked(tmp, cur, round)
			if err != nil {
				return BigDec{}, err
			}
		}
		if i > 1 {
			var err error
			cur, err = mulBigDecDirectedChecked(cur, cur, round)
			if err != nil {
				return BigDec{}, err
			}
		}
	}
	return BigDec{tmp}, nil
}

// PowBigDec computes base^exp in 36-decimal BigDec precision with directional rounding.
// Contract: 0 < base < 2, exp >= 0. Panics if violated or on overflow.
func PowBigDec(base BigDec, exp BigDec, round RoundingDirection) BigDec {
	res, err := PowBigDecChecked(base, exp, round)
	if err != nil {
		panic(err)
	}
	return res
}

// PowBigDecChecked computes base^exp in 36-decimal BigDec precision with directional rounding,
// returning an error instead of panicking on domain violations or BigDec overflow.
//   - RoundUp:   returns a BigDec guaranteed >= exact base^exp (within ~1 BigDec ULP).
//   - RoundDown: returns a BigDec guaranteed <= exact base^exp (within ~1 BigDec ULP).
func PowBigDecChecked(base BigDec, exp BigDec, round RoundingDirection) (BigDec, error) {
	if base.IsNil() || exp.IsNil() {
		return BigDec{}, fmt.Errorf("base and exponent cannot be nil")
	}
	if !base.IsPositive() {
		return BigDec{}, fmt.Errorf("base must be greater than 0")
	}
	if base.GTE(twoBigDec) {
		return BigDec{}, fmt.Errorf("base must be lesser than two")
	}
	if exp.IsNegative() {
		return BigDec{}, fmt.Errorf("exponent must be non-negative")
	}

	if exp.IsZero() || base.Equal(oneBigDec) {
		return OneBigDec(), nil
	}
	if exp.Equal(oneBigDec) {
		return base.Clone(), nil
	}

	integer := exp.TruncateDec()
	fractional := exp.Sub(integer)

	integerInt := integer.TruncateInt()
	if !integerInt.IsUint64() {
		return BigDec{}, fmt.Errorf("integer exponent out of range")
	}

	integerPow, err := powerIntegerDirectedChecked(base, integerInt.Uint64(), round)
	if err != nil {
		return BigDec{}, err
	}
	if fractional.IsZero() {
		return integerPow, nil
	}

	fractionalPow := PowApproxBigDec(base, fractional, round)
	if integer.IsZero() {
		return fractionalPow, nil
	}

	combined, err := mulBigDecDirectedChecked(integerPow.i, fractionalPow.i, round)
	if err != nil {
		return BigDec{}, err
	}
	return BigDec{combined}, nil
}

// exp2Work48 computes 2^(zFrac) at scale 10^48 for 0 <= zFrac < 1 (where zFrac48 = zFrac * 10^48).
// Evaluates exp(zFrac * ln(2) / 4) via Taylor series and squares twice, bounding error below 3e-46.
func exp2Work48(zFrac48 *big.Int) *big.Int {
	if zFrac48.Sign() == 0 {
		return new(big.Int).Set(powBigDecWorkScale)
	}

	// u = zFrac * ln(2) / 4, scaled by 10^48 (u < 0.1733).
	u := new(big.Int).Mul(zFrac48, ln2Scale50)
	u.Quo(u, fourTimesTen50)

	expSum := new(big.Int).Set(powBigDecWorkScale)
	expTerm := new(big.Int).Set(powBigDecWorkScale)
	denom := new(big.Int)
	for n := int64(1); n <= 60; n++ {
		expTerm.Mul(expTerm, u)
		denom.Mul(powBigDecWorkScale, big.NewInt(n))
		expTerm.Quo(expTerm, denom)
		if expTerm.Sign() == 0 {
			break
		}
		expSum.Add(expSum, expTerm)
	}

	// Square twice to recover exp(4u) = 2^zFrac.
	expSum.Mul(expSum, expSum)
	expSum.Quo(expSum, powBigDecWorkScale)
	expSum.Mul(expSum, expSum)
	expSum.Quo(expSum, powBigDecWorkScale)
	return expSum
}

// PowApproxBigDec computes originalBase^exp in 36-decimal BigDec precision with directional rounding.
// Contract: 0 < originalBase <= 2, 0 <= exp <= 1.
func PowApproxBigDec(originalBase BigDec, exp BigDec, round RoundingDirection) BigDec {
	if originalBase.IsNil() || exp.IsNil() {
		panic(fmt.Errorf("base and exponent cannot be nil"))
	}
	if !originalBase.IsPositive() {
		panic(fmt.Errorf("base must be greater than 0"))
	}
	if originalBase.GT(twoBigDec) {
		panic(fmt.Errorf("base must be less than or equal to two"))
	}
	if exp.IsNegative() || exp.GT(oneBigDec) {
		panic(fmt.Errorf("exponent must be in [0, 1]"))
	}

	if exp.IsZero() || originalBase.Equal(oneBigDec) {
		return OneBigDec()
	}
	if exp.Equal(oneBigDec) {
		return originalBase.Clone()
	}

	// Exact square root fast path for exp == 0.5.
	if exp.Equal(oneHalfBigDec) {
		scaled := new(big.Int).Mul(originalBase.i, defaultBigDecPrecisionReuse)
		r := new(big.Int).Sqrt(scaled)
		if round == RoundUp {
			if new(big.Int).Mul(r, r).Cmp(scaled) < 0 {
				r.Add(r, oneInt)
			}
		}
		return BigDec{r}
	}

	// Scale base to 48-decimal integer workspace and reduce by exact powers of 2 into [2/3, 4/3].
	// Since originalBase <= 2, shiftPos <= 1 and dividing a multiple of 10^12 by 2 is exact.
	m := new(big.Int).Mul(originalBase.i, powBigDecGuardFactor)
	var shiftNeg uint64
	for m.Cmp(powBigDecWorkTwoThirds) < 0 {
		m.Lsh(m, 1)
		shiftNeg++
	}
	var shiftPos uint64
	for m.Cmp(powBigDecWorkFourThirds) > 0 {
		m.Rsh(m, 1)
		shiftPos++
	}

	// Compute x = |m - 1| at scale 10^48.
	x := new(big.Int)
	xneg := false
	if m.Cmp(powBigDecWorkScale) >= 0 {
		x.Sub(m, powBigDecWorkScale)
	} else {
		x.Sub(powBigDecWorkScale, m)
		xneg = true
	}

	// Exact power-of-two fast path: when originalBase = 2^k and k*exp is an exact integer.
	if x.Sign() == 0 {
		shift := shiftNeg
		if shiftPos > 0 {
			shift = shiftPos
		}
		z36 := new(big.Int).Mul(exp.i, new(big.Int).SetUint64(shift))
		zInt, zRem := new(big.Int).QuoRem(z36, defaultBigDecPrecisionReuse, new(big.Int))
		if zRem.Sign() == 0 {
			if shiftPos > 0 {
				return BigDec{new(big.Int).Lsh(precisionInt(), uint(zInt.Uint64()))}
			}
			denom := new(big.Int).Lsh(big.NewInt(1), uint(zInt.Uint64()))
			quo, rem := new(big.Int).QuoRem(precisionInt(), denom, new(big.Int))
			if round == RoundUp && rem.Sign() > 0 {
				quo.Add(quo, oneInt)
			}
			return BigDec{quo}
		}
	}

	// Evaluate m^exp via Maclaurin series at 48-decimal scale (|x| <= 1/3 => <= 96 iterations,
	// accumulated rounding + tail error strictly < 7e-46).
	exp48 := new(big.Int).Mul(exp.i, powBigDecGuardFactor)
	sum := new(big.Int).Set(powBigDecWorkScale)
	if x.Sign() > 0 {
		term := new(big.Int).Set(powBigDecWorkScale)
		negative := false
		bigK := new(big.Int)
		c := new(big.Int)
		denom := new(big.Int)
		bigI := new(big.Int)

		for i := int64(1); term.Cmp(powBigDecSeriesThreshold) >= 0; i++ {
			cneg := false
			if exp48.Cmp(bigK) >= 0 {
				c.Sub(exp48, bigK)
			} else {
				c.Sub(bigK, exp48)
				cneg = true
			}
			bigK.Add(bigK, powBigDecWorkScale)
			bigI.SetInt64(i)

			term.Mul(term, c)
			term.Mul(term, x)
			denom.Mul(powBigDecWorkScaleSq, bigI)
			term.Quo(term, denom)

			if term.Sign() == 0 {
				break
			}
			if xneg {
				negative = !negative
			}
			if cneg {
				negative = !negative
			}
			if negative {
				sum.Sub(sum, term)
			} else {
				sum.Add(sum, term)
			}

			if i == powIterationLimit {
				panic(fmt.Errorf("failed to reach precision within %d iterations, best guess: %s for %s^%s", powIterationLimit, sum, originalBase, exp))
			}
		}
	}

	// Reconstruct originalBase^exp = m^exp * 2^((shiftPos - shiftNeg) * exp) at 48-decimal scale.
	if shiftNeg > 0 {
		z36 := new(big.Int).Mul(exp.i, new(big.Int).SetUint64(shiftNeg))
		zInt, zFrac36 := new(big.Int).QuoRem(z36, defaultBigDecPrecisionReuse, new(big.Int))
		scale48 := exp2Work48(new(big.Int).Mul(zFrac36, powBigDecGuardFactor))
		denom := new(big.Int).Lsh(scale48, uint(zInt.Uint64()))
		sum.Mul(sum, powBigDecWorkScale)
		sum.Quo(sum, denom)
	} else if shiftPos > 0 {
		z36 := new(big.Int).Mul(exp.i, new(big.Int).SetUint64(shiftPos))
		zInt, zFrac36 := new(big.Int).QuoRem(z36, defaultBigDecPrecisionReuse, new(big.Int))
		scale48 := exp2Work48(new(big.Int).Mul(zFrac36, powBigDecGuardFactor))
		sum.Mul(sum, scale48)
		sum.Quo(sum, powBigDecWorkScale)
		if zInt.Sign() > 0 {
			sum.Lsh(sum, uint(zInt.Uint64()))
		}
	}

	// Convert from 48-decimal workspace (worst-case error < 2e-45 << errMargin = 1e-42)
	// to 36-decimal BigDec with directional rounding guarantees.
	switch round {
	case RoundUp:
		hi := new(big.Int).Add(sum, powBigDecErrMargin)
		quo, rem := new(big.Int).QuoRem(hi, powBigDecGuardFactor, new(big.Int))
		if rem.Sign() > 0 {
			quo.Add(quo, oneInt)
		}
		res := BigDec{quo}
		// For 0 < base < 1 and exp > 0, exact base^exp < 1, so 1 is always a valid upper bound.
		if originalBase.LT(oneBigDec) && res.GT(oneBigDec) {
			return OneBigDec()
		}
		return res
	case RoundDown:
		if sum.Cmp(powBigDecErrMargin) <= 0 {
			return ZeroBigDec()
		}
		lo := new(big.Int).Sub(sum, powBigDecErrMargin)
		quo := new(big.Int).Quo(lo, powBigDecGuardFactor)
		res := BigDec{quo}
		// For base > 1 and exp > 0, exact base^exp > 1, so 1 is always a valid lower bound.
		if originalBase.GT(oneBigDec) && res.LT(oneBigDec) {
			return OneBigDec()
		}
		return res
	default:
		quo := new(big.Int).Quo(sum, powBigDecGuardFactor)
		return BigDec{quo}
	}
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
