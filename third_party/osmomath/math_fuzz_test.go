package osmomath

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

func bigDecToBigFloat512(d BigDec) *big.Float {
	const prec = 512
	scale := new(big.Float).SetPrec(prec).SetInt(defaultBigDecPrecisionReuse)
	num := new(big.Float).SetPrec(prec).SetInt(d.BigInt())
	return num.Quo(num, scale)
}

func bigFloatPow512(base, exp *big.Float) *big.Float {
	const prec = 512
	bfZero := new(big.Float).SetPrec(prec).SetInt64(0)
	bfOne := new(big.Float).SetPrec(prec).SetInt64(1)
	bfTwo := new(big.Float).SetPrec(prec).SetInt64(2)
	bfThreeQuarters := new(big.Float).SetPrec(prec).Quo(
		new(big.Float).SetPrec(prec).SetInt64(3),
		new(big.Float).SetPrec(prec).SetInt64(4),
	)
	bfThreeHalves := new(big.Float).SetPrec(prec).Quo(
		new(big.Float).SetPrec(prec).SetInt64(3),
		bfTwo,
	)

	m := new(big.Float).SetPrec(prec).Set(base)
	var k int64
	for m.Cmp(bfThreeQuarters) < 0 {
		m.Mul(m, bfTwo)
		k--
	}
	for m.Cmp(bfThreeHalves) > 0 {
		m.Quo(m, bfTwo)
		k++
	}

	lnSeries := func(val *big.Float) *big.Float {
		num := new(big.Float).SetPrec(prec).Sub(val, bfOne)
		den := new(big.Float).SetPrec(prec).Add(val, bfOne)
		u := new(big.Float).SetPrec(prec).Quo(num, den)
		u2 := new(big.Float).SetPrec(prec).Mul(u, u)
		term := new(big.Float).SetPrec(prec).Set(u)
		sum := new(big.Float).SetPrec(prec).Set(bfZero)
		for n := int64(0); n < 300; n++ {
			denom := new(big.Float).SetPrec(prec).SetInt64(2*n + 1)
			sum.Add(sum, new(big.Float).SetPrec(prec).Quo(term, denom))
			term.Mul(term, u2)
		}
		return sum.Mul(sum, bfTwo)
	}

	ln2 := lnSeries(bfTwo)
	lnB := new(big.Float).SetPrec(prec).Mul(ln2, new(big.Float).SetPrec(prec).SetInt64(k))
	lnB.Add(lnB, lnSeries(m))

	z := new(big.Float).SetPrec(prec).Mul(exp, lnB)
	halvings := 0
	quarter := new(big.Float).SetPrec(prec).Quo(bfOne, new(big.Float).SetPrec(prec).SetInt64(4))
	zAbs := new(big.Float).SetPrec(prec).Abs(z)
	for zAbs.Cmp(quarter) > 0 {
		z.Quo(z, bfTwo)
		zAbs.Abs(z)
		halvings++
	}
	expTerm := new(big.Float).SetPrec(prec).Set(bfOne)
	expSum := new(big.Float).SetPrec(prec).Set(bfOne)
	for n := int64(1); n <= 160; n++ {
		expTerm.Mul(expTerm, z)
		expTerm.Quo(expTerm, new(big.Float).SetPrec(prec).SetInt64(n))
		expSum.Add(expSum, expTerm)
	}
	for i := 0; i < halvings; i++ {
		expSum.Mul(expSum, expSum)
	}
	return expSum
}

// TestPowBigDecCheckedInvariants_Randomized verifies directional rounding brackets,
// ULP tightness, monotonicity, and error-return safety (zero panics) across 1,000+
// deterministic randomized (base, exp) pairs spanning the full [1e-36, 2) domain.
func TestPowBigDecCheckedInvariants_Randomized(t *testing.T) {
	rng := rand.New(rand.NewSource(180401))
	twoUlp := NewBigDecFromBigIntWithPrec(big.NewInt(2), BigDecPrecision)

	// Domain boundary / invalid inputs must return errors cleanly without panicking.
	invalidCases := []struct {
		name string
		base BigDec
		exp  BigDec
	}{
		{"nil_base", BigDec{}, OneBigDec()},
		{"nil_exp", OneBigDec(), BigDec{}},
		{"zero_base", ZeroBigDec(), OneBigDec()},
		{"neg_base", OneBigDec().Neg(), OneBigDec()},
		{"base_eq_two", twoBigDec.Clone(), MustNewBigDecFromStr("0.5")},
		{"base_gt_two", NewBigDec(3), MustNewBigDecFromStr("0.5")},
		{"neg_exp", MustNewBigDecFromStr("1.5"), MustNewBigDecFromStr("-0.1")},
		{"overflow_large_int_exp", MustNewBigDecFromStr("1.999999999999999999999999999999999999"), NewBigDec(2000)},
		{"uint64_overflow_exp", MustNewBigDecFromStr("1.1"), NewBigDecFromBigInt(new(big.Int).Lsh(big.NewInt(1), 65))},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, dir := range []RoundingDirection{RoundDown, RoundUp} {
				require.NotPanics(t, func() {
					_, err := PowBigDecChecked(tc.base, tc.exp, dir)
					require.Error(t, err)
				})
			}
		})
	}

	// Randomized fractional and mixed-exponent sweep.
	for i := 0; i < 600; i++ {
		// Sample base across orders of magnitude: tiny (10^-36..10^-12), mid (0.001..1), near 1, (1..2).
		var base BigDec
		switch i % 4 {
		case 0:
			// Tiny positive base: 10^(-36 + expShift)
			shift := rng.Intn(24)
			mant := rng.Int63n(9_000_000) + 1
			v := new(big.Int).Mul(big.NewInt(mant), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(shift)), nil))
			base = NewBigDecFromBigIntWithPrec(v, BigDecPrecision)
		case 1:
			// Base in (0.0001, 0.999999999999)
			num := rng.Int63n(999_999_999_999) + 1
			base = NewBigDec(num).QuoTruncate(NewBigDec(1_000_000_000_000))
		case 2:
			// Near 1 (either 1 - eps or 1 + eps)
			eps := rng.Int63n(1_000_000_000) + 1
			delta := NewBigDecFromBigIntWithPrec(big.NewInt(eps), BigDecPrecision)
			if i%8 == 2 {
				base = OneBigDec().Sub(delta)
			} else {
				base = OneBigDec().Add(delta)
			}
		default:
			// Base in (1, 1.999999999999)
			num := rng.Int63n(999_999_999_999) + 1
			base = OneBigDec().Add(NewBigDec(num).QuoTruncate(NewBigDec(1_000_000_000_000)))
		}

		var exp BigDec
		if i%3 == 0 {
			// Pure fractional exponent in (0, 1)
			num := rng.Int63n(999_999_999_999) + 1
			exp = NewBigDec(num).QuoTruncate(NewBigDec(1_000_000_000_000))
		} else if i%3 == 1 {
			// Mixed exponent in [1, 12)
			intPart := rng.Int63n(11) + 1
			fracNum := rng.Int63n(1_000_000_000)
			exp = NewBigDec(intPart).Add(NewBigDec(fracNum).QuoTruncate(NewBigDec(1_000_000_000)))
		} else {
			// Asymmetric weight-like tiny/large exponent: 1/k or k with k <= 100
			k := rng.Int63n(99) + 2
			if base.LT(OneBigDec()) {
				exp = NewBigDec(k)
			} else {
				exp = OneBigDec().QuoTruncate(NewBigDec(k * 1000))
			}
		}

		lo, errLo := PowBigDecChecked(base, exp, RoundDown)
		hi, errHi := PowBigDecChecked(base, exp, RoundUp)
		require.NoError(t, errLo, "iter=%d base=%s exp=%s RoundDown unexpected error", i, base, exp)
		require.NoError(t, errHi, "iter=%d base=%s exp=%s RoundUp unexpected error", i, base, exp)

		// Directional bracket invariant: RoundDown <= exact <= RoundUp.
		// Allow a 1e-120 tolerance solely for 512-bit big.Float exp(e*ln(b)) evaluation noise
		// on exact integer powers (still 84 orders of magnitude smaller than 1 BigDec ULP = 1e-36).
		require.True(t, lo.LTE(hi), "iter=%d base=%s exp=%s: RoundDown %s > RoundUp %s", i, base, exp, lo, hi)
		exact := bigFloatPow512(bigDecToBigFloat512(base), bigDecToBigFloat512(exp))
		refTol, _, _ := big.ParseFloat("1e-120", 10, 512, big.ToNearestEven)
		refTol.Mul(refTol, exact)
		loF := bigDecToBigFloat512(lo)
		hiF := bigDecToBigFloat512(hi)
		exactUpper := new(big.Float).SetPrec(512).Add(exact, refTol)
		exactLower := new(big.Float).SetPrec(512).Sub(exact, refTol)
		require.True(t, loF.Cmp(exactUpper) <= 0, "iter=%d base=%s exp=%s: RoundDown %s > exact %s", i, base, exp, lo, exact.Text('f', 42))
		require.True(t, hiF.Cmp(exactLower) >= 0, "iter=%d base=%s exp=%s: RoundUp %s < exact %s", i, base, exp, hi, exact.Text('f', 42))

		// For pure fractional exponents, RoundUp - RoundDown <= 2 BigDec ULPs.
		if exp.LT(OneBigDec()) {
			diff := hi.Sub(lo)
			require.True(t, diff.LTE(twoUlp), "iter=%d base=%s exp=%s: bracket too wide (%s)", i, base, exp, diff)
		}

		// Monotonicity in base: slightly larger base yields >= result for same rounding direction.
		bumpedBase := base.Add(NewBigDecFromBigIntWithPrec(big.NewInt(1_000_000), BigDecPrecision))
		if bumpedBase.LT(twoBigDec) {
			lo2, err1 := PowBigDecChecked(bumpedBase, exp, RoundDown)
			hi2, err2 := PowBigDecChecked(bumpedBase, exp, RoundUp)
			if err1 == nil && err2 == nil {
				require.True(t, lo2.GTE(lo), "iter=%d RoundDown not monotone in base", i)
				require.True(t, hi2.GTE(hi), "iter=%d RoundUp not monotone in base", i)
			}
		}
	}
}

func FuzzPowBigDecChecked(f *testing.F) {
	f.Add(uint64(1), uint64(2), uint64(1), uint64(3))
	f.Add(uint64(3), uint64(2), uint64(5), uint64(7))
	f.Add(uint64(1), uint64(1_000_000), uint64(1), uint64(1_000_000))
	f.Add(uint64(999_999), uint64(1_000_000), uint64(100), uint64(1))
	f.Add(uint64(1_999_999), uint64(1_000_000), uint64(1), uint64(2))
	f.Add(uint64(0), uint64(1), uint64(1), uint64(1))
	f.Add(uint64(1), uint64(0x6666666666666666), uint64(1), uint64(0x6666666666666666))

	f.Fuzz(func(t *testing.T, baseNum, baseDen, expNum, expDen uint64) {
		baseDen = baseDen%1_000_000_000_000 + 1
		expDen = expDen%1_000_000_000_000 + 1
		// Keep base in [0, 2.5] to exercise both valid and out-of-domain error paths.
		base := NewBigDecFromBigInt(new(big.Int).SetUint64(baseNum % (baseDen*2 + baseDen/2 + 1))).
			QuoTruncate(NewBigDecFromBigInt(new(big.Int).SetUint64(baseDen)))
		exp := NewBigDecFromBigInt(new(big.Int).SetUint64(expNum % (expDen*20 + 1))).
			QuoTruncate(NewBigDecFromBigInt(new(big.Int).SetUint64(expDen)))

		lo, errLo := PowBigDecChecked(base, exp, RoundDown)
		hi, errHi := PowBigDecChecked(base, exp, RoundUp)
		if !base.IsPositive() || base.GTE(twoBigDec) {
			require.Error(t, errLo)
			require.Error(t, errHi)
			return
		}
		if errLo == nil && errHi == nil {
			require.True(t, lo.LTE(hi), "base=%s exp=%s: RoundDown %s > RoundUp %s", base, exp, lo, hi)
			if exp.IsPositive() && base.LT(OneBigDec()) {
				require.True(t, hi.LTE(OneBigDec()))
			}
			if exp.IsPositive() && base.GT(OneBigDec()) {
				require.True(t, lo.GTE(OneBigDec()))
			}
		}
	})
}
