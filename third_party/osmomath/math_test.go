package osmomath

import (
	"math"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

// bigFloatPow computes base^exp using 256-bit floating point arithmetic for test reference values.
func bigFloatPow(t *testing.T, baseStr, expStr string) *big.Float {
	t.Helper()
	const prec = 256
	b, _, err := big.ParseFloat(baseStr, 10, prec, big.ToNearestEven)
	require.NoError(t, err)
	e, _, err := big.ParseFloat(expStr, 10, prec, big.ToNearestEven)
	require.NoError(t, err)

	// Compute ln(b) by reducing b = m * 2^k with m in [0.75, 1.5] and summing
	// ln(m) = 2 * sum_{n=0}^\infty ((m-1)/(m+1))^(2n+1) / (2n+1).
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

	m := new(big.Float).SetPrec(prec).Set(b)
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
		for n := int64(0); n < 200; n++ {
			denom := new(big.Float).SetPrec(prec).SetInt64(2*n + 1)
			add := new(big.Float).SetPrec(prec).Quo(term, denom)
			sum.Add(sum, add)
			term.Mul(term, u2)
		}
		return sum.Mul(sum, bfTwo)
	}

	ln2 := lnSeries(bfTwo)
	lnM := lnSeries(m)
	lnB := new(big.Float).SetPrec(prec).Mul(ln2, new(big.Float).SetPrec(prec).SetInt64(k))
	lnB.Add(lnB, lnM)

	// exp(e * lnB) via Taylor series after halving |z| < 1/4.
	z := new(big.Float).SetPrec(prec).Mul(e, lnB)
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
	for n := int64(1); n <= 120; n++ {
		expTerm.Mul(expTerm, z)
		expTerm.Quo(expTerm, new(big.Float).SetPrec(prec).SetInt64(n))
		expSum.Add(expSum, expTerm)
	}
	for i := 0; i < halvings; i++ {
		expSum.Mul(expSum, expSum)
	}
	return expSum
}

func decToBigFloat(t *testing.T, d Dec) *big.Float {
	t.Helper()
	f, _, err := big.ParseFloat(d.String(), 10, 256, big.ToNearestEven)
	require.NoError(t, err)
	return f
}

func TestPowApproxSmallBaseAndTinyExponent(t *testing.T) {
	// 1 / 1,048,576 rounded in 18-decimal Dec.
	tinyExp := OneDec().QuoInt64(1048576)

	cases := []struct {
		name string
		base Dec
		exp  Dec
	}{
		{
			name: "base 0.003 with tiny exponent 1/1048576",
			base: MustNewDecFromStr("0.003"),
			exp:  tinyExp,
		},
		{
			name: "base ~1e-6 with tiny exponent 1/1048576",
			base: MustNewDecFromStr("0.0000010028696"),
			exp:  tinyExp,
		},
		{
			name: "smallest positive Dec with tiny exponent",
			base: SmallestDec(),
			exp:  tinyExp,
		},
		{
			name: "smallest positive Dec with exponent 0.25",
			base: SmallestDec(),
			exp:  MustNewDecFromStr("0.25"),
		},
		{
			name: "small base 0.003 with exponent 0.3",
			base: MustNewDecFromStr("0.003"),
			exp:  MustNewDecFromStr("0.3"),
		},
		{
			name: "base near 2 with tiny exponent",
			base: MustNewDecFromStr("1.999999999999999999"),
			exp:  tinyExp,
		},
		{
			name: "base equal to 2 with fractional exponent",
			base: MustNewDecFromStr("2"),
			exp:  MustNewDecFromStr("0.37"),
		},
	}

	tol := new(big.Float).SetPrec(256).SetFloat64(2e-18)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, iters := powApproxWithIters(tc.base, tc.exp, powPrecision)
			require.Less(t, iters, int64(powIterationLimit), "iteration count must stay well below limit")
			require.LessOrEqual(t, iters, int64(60), "reduced series should converge within 60 iterations")

			expected := bigFloatPow(t, tc.base.String(), tc.exp.String())
			actual := decToBigFloat(t, got)
			diff := new(big.Float).SetPrec(256).Sub(actual, expected)
			absDiff := new(big.Float).SetPrec(256).Abs(diff)

			require.True(t, absDiff.Cmp(tol) <= 0,
				"abs error %s exceeded tolerance %s (got=%s expected=%s)",
				absDiff.Text('e', 6), tol.Text('e', 6), got.String(), expected.Text('f', 24))

			// For base < 1, rounding down ensures 1 - base^exp is never underestimated.
			if tc.base.LT(one) {
				require.True(t, actual.Cmp(expected) <= 0,
					"for base < 1, got %s > exact %s", got.String(), expected.Text('f', 24))
			}
		})
	}
}

func TestPowApproxIterationBound(t *testing.T) {
	bases := []Dec{
		SmallestDec(),
		MustNewDecFromStr("0.000000000001"),
		MustNewDecFromStr("0.000001"),
		MustNewDecFromStr("0.003"),
		MustNewDecFromStr("0.1"),
		MustNewDecFromStr("0.5"),
		MustNewDecFromStr("0.666666666666666666"),
		MustNewDecFromStr("0.666666666666666667"),
		MustNewDecFromStr("0.75"),
		MustNewDecFromStr("0.999999"),
		OneDec(),
		MustNewDecFromStr("1.000001"),
		MustNewDecFromStr("1.333333333333333333"),
		MustNewDecFromStr("1.333333333333333334"),
		MustNewDecFromStr("1.5"),
		MustNewDecFromStr("1.999999999999999999"),
		MustNewDecFromStr("2"),
	}
	exps := []Dec{
		ZeroDec(),
		SmallestDec(),
		MustNewDecFromStr("0.000000001"),
		OneDec().QuoInt64(1048576),
		MustNewDecFromStr("0.01"),
		MustNewDecFromStr("0.25"),
		MustNewDecFromStr("0.5"),
		MustNewDecFromStr("0.75"),
		MustNewDecFromStr("0.999999"),
	}

	var maxIters int64
	for _, b := range bases {
		for _, e := range exps {
			res, iters := powApproxWithIters(b, e, powPrecision)
			require.True(t, res.IsPositive(), "result must be positive for %s^%s", b, e)
			require.Less(t, iters, int64(powIterationLimit), "exceeded limit for %s^%s", b, e)
			if iters > maxIters {
				maxIters = iters
			}
		}
	}
	require.LessOrEqual(t, maxIters, int64(60), "max iterations across domain should stay <= 60")
}

func TestPowApproxMonotonicity(t *testing.T) {
	bases := []Dec{
		MustNewDecFromStr("0.000000000001"),
		MustNewDecFromStr("0.000001"),
		MustNewDecFromStr("0.003"),
		MustNewDecFromStr("0.05"),
		MustNewDecFromStr("0.25"),
		MustNewDecFromStr("0.5"),
		MustNewDecFromStr("0.75"),
		MustNewDecFromStr("0.99"),
		OneDec(),
		MustNewDecFromStr("1.01"),
		MustNewDecFromStr("1.35"),
		MustNewDecFromStr("1.75"),
		MustNewDecFromStr("1.999999"),
	}
	exps := []Dec{
		OneDec().QuoInt64(1048576),
		MustNewDecFromStr("0.01"),
		MustNewDecFromStr("0.25"),
		MustNewDecFromStr("0.73"),
		MustNewDecFromStr("0.99"),
	}

	// Monotonically increasing in base for fixed exp > 0.
	for _, e := range exps {
		prev := ZeroDec()
		for _, b := range bases {
			cur := PowApprox(b, e, powPrecision)
			require.True(t, cur.GTE(prev), "expected monotonic increase in base for exp=%s: %s < %s at base=%s", e, cur, prev, b)
			prev = cur
		}
	}

	// Monotonically decreasing in exp for fixed base < 1, increasing for base > 1.
	for _, b := range []Dec{MustNewDecFromStr("0.003"), MustNewDecFromStr("0.5"), MustNewDecFromStr("0.9")} {
		prev := PowApprox(b, ZeroDec(), powPrecision)
		for _, e := range exps {
			cur := PowApprox(b, e, powPrecision)
			require.True(t, cur.LTE(prev), "expected monotonic decrease in exp for base=%s: %s > %s at exp=%s", b, cur, prev, e)
			prev = cur
		}
	}
	for _, b := range []Dec{MustNewDecFromStr("1.1"), MustNewDecFromStr("1.75")} {
		prev := PowApprox(b, ZeroDec(), powPrecision)
		for _, e := range exps {
			cur := PowApprox(b, e, powPrecision)
			require.True(t, cur.GTE(prev), "expected monotonic increase in exp for base=%s: %s < %s at exp=%s", b, cur, prev, e)
			prev = cur
		}
	}
}

func TestPowApproxRoundTripAccuracy(t *testing.T) {
	bases := []Dec{
		MustNewDecFromStr("0.003"),
		MustNewDecFromStr("0.0625"),
		MustNewDecFromStr("0.37"),
		MustNewDecFromStr("0.99"),
		MustNewDecFromStr("1.25"),
		MustNewDecFromStr("1.85"),
	}
	roots := []uint64{2, 4, 5, 10}
	tol := MustNewDecFromStr("0.00000000000001") // 1e-14

	for _, b := range bases {
		for _, n := range roots {
			exp := OneDec().QuoInt64(int64(n))
			root := PowApprox(b, exp, powPrecision)
			reconstructed := root.Power(n)
			diff := reconstructed.Sub(b).Abs()
			require.True(t, diff.LTE(tol),
				"round-trip (%s^(1/%d))^%d = %s differed by %s", b, n, n, reconstructed, diff)
		}
	}

	// Exact power-of-two identity: 0.0625^0.25 = 0.5 exactly.
	require.Equal(t, MustNewDecFromStr("0.5"), PowApprox(MustNewDecFromStr("0.0625"), MustNewDecFromStr("0.25"), powPrecision))

	// Composite Pow with integer + fractional exponent.
	got := Pow(MustNewDecFromStr("1.5"), MustNewDecFromStr("3.25"))
	expectedFloat := math.Pow(1.5, 3.25)
	gotFloat, err := got.Float64()
	require.NoError(t, err)
	require.InDelta(t, expectedFloat, gotFloat, 1e-12)

	// Contract panics.
	require.Panics(t, func() { Pow(ZeroDec(), MustNewDecFromStr("0.5")) })
	require.Panics(t, func() { Pow(MustNewDecFromStr("-0.5"), MustNewDecFromStr("0.5")) })
	require.Panics(t, func() { Pow(MustNewDecFromStr("2"), MustNewDecFromStr("0.5")) })
	require.Panics(t, func() { PowApprox(ZeroDec(), MustNewDecFromStr("0.5"), powPrecision) })
	require.Panics(t, func() { PowApprox(MustNewDecFromStr("0.5"), MustNewDecFromStr("-0.1"), powPrecision) })
}

func bigDecToBigFloat(t *testing.T, d BigDec) *big.Float {
	t.Helper()
	f, _, err := big.ParseFloat(d.String(), 10, 256, big.ToNearestEven)
	require.NoError(t, err)
	return f
}

func TestPowBigDecDirectionalBounds(t *testing.T) {
	bases := []string{
		"0.000000000000000000000000000001",
		"0.000001",
		"0.003",
		"0.0625",
		"0.5",
		"0.75",
		"0.999999999999999999499506000000000001",
		"0.999999999999999999999999999999999999",
		"1",
		"1.000000000000000000000000000000000001",
		"1.000000000000000001490000000000000003",
		"1.25",
		"1.5",
		"1.999999999999999999999999999999999999",
	}
	exps := []string{
		"0",
		"0.000000000000000001",
		"0.00000095367431640625", // 1 / 1,048,576
		"0.2",
		"0.25",
		"0.5",
		"0.73",
		"0.8",
		"1",
		"1.25",
		"2",
		"3.75",
		"4",
	}

	// Tightness bound: RoundUp - RoundDown <= 4 * 10^-36 for fractional powers,
	// or relative 1e-34 for integer powers up to 4.
	absTol := new(big.Float).SetPrec(256).SetFloat64(1e-34)

	for _, bStr := range bases {
		b := MustNewBigDecFromStr(bStr)
		for _, eStr := range exps {
			e := MustNewBigDecFromStr(eStr)

			down, err := PowBigDecChecked(b, e, RoundDown)
			require.NoError(t, err, "RoundDown failed for %s^%s", bStr, eStr)
			up, err := PowBigDecChecked(b, e, RoundUp)
			require.NoError(t, err, "RoundUp failed for %s^%s", bStr, eStr)

			require.True(t, down.LTE(up), "expected RoundDown <= RoundUp for %s^%s: %s > %s", bStr, eStr, down, up)

			exact := bigFloatPow(t, bStr, eStr)
			downF := bigDecToBigFloat(t, down)
			upF := bigDecToBigFloat(t, up)

			// Exact value must lie inside [RoundDown, RoundUp] (allowing 256-bit float precision slack 1e-70).
			slack := new(big.Float).SetPrec(256).SetFloat64(1e-70)
			downErr := new(big.Float).SetPrec(256).Sub(downF, exact)
			upErr := new(big.Float).SetPrec(256).Sub(exact, upF)
			require.True(t, downErr.Cmp(slack) <= 0,
				"RoundDown exceeded exact for %s^%s: down=%s exact=%s", bStr, eStr, down, exact.Text('f', 42))
			require.True(t, upErr.Cmp(slack) <= 0,
				"RoundUp fell below exact for %s^%s: up=%s exact=%s", bStr, eStr, up, exact.Text('f', 42))

			spread := new(big.Float).SetPrec(256).Sub(upF, downF)
			scaledTol := new(big.Float).SetPrec(256).Mul(absTol, new(big.Float).SetPrec(256).Add(exact, new(big.Float).SetPrec(256).SetInt64(1)))
			require.True(t, spread.Cmp(scaledTol) <= 0,
				"directional spread too wide for %s^%s: spread=%s", bStr, eStr, spread.Text('e', 6))
		}
	}

	// Exact power-of-two identity preserves exact equality in both directions.
	require.Equal(t, MustNewBigDecFromStr("0.5"), PowBigDec(MustNewBigDecFromStr("0.0625"), MustNewBigDecFromStr("0.25"), RoundDown))
	require.Equal(t, MustNewBigDecFromStr("0.5"), PowBigDec(MustNewBigDecFromStr("0.0625"), MustNewBigDecFromStr("0.25"), RoundUp))
}

func TestPowBigDecCheckedErrors(t *testing.T) {
	require.NotPanics(t, func() {
		_, err := PowBigDecChecked(BigDec{}, OneBigDec(), RoundUp)
		require.Error(t, err)
		_, err = PowBigDecChecked(ZeroBigDec(), OneBigDec(), RoundUp)
		require.Error(t, err)
		_, err = PowBigDecChecked(MustNewBigDecFromStr("2"), MustNewBigDecFromStr("0.5"), RoundUp)
		require.Error(t, err)
		_, err = PowBigDecChecked(MustNewBigDecFromStr("1.5"), MustNewBigDecFromStr("-0.5"), RoundUp)
		require.Error(t, err)
		// Overflow in integer exponentiation returns error cleanly rather than panicking.
		_, err = PowBigDecChecked(MustNewBigDecFromStr("1.9"), NewBigDec(100000), RoundUp)
		require.Error(t, err)

		// powerIntegerDirectedChecked rejects nil and negative bases cleanly.
		_, err = powerIntegerDirectedChecked(BigDec{}, 2, RoundUp)
		require.Error(t, err)
		_, err = powerIntegerDirectedChecked(BigDec{}, 0, RoundUp)
		require.Error(t, err)
		_, err = powerIntegerDirectedChecked(MustNewBigDecFromStr("-1.5"), 2, RoundUp)
		require.Error(t, err)
		_, err = powerIntegerDirectedChecked(MustNewBigDecFromStr("-1.5"), 0, RoundDown)
		require.Error(t, err)

		// Zero base with non-negative exponents.
		gotZero, err := powerIntegerDirectedChecked(ZeroBigDec(), 3, RoundUp)
		require.NoError(t, err)
		require.Equal(t, ZeroBigDec(), gotZero)
		gotOne, err := powerIntegerDirectedChecked(ZeroBigDec(), 0, RoundUp)
		require.NoError(t, err)
		require.Equal(t, OneBigDec(), gotOne)
	})

	require.Panics(t, func() { _ = (BigDec{}).PowerIntegerDirected(2, RoundUp) })
	require.Panics(t, func() { _ = MustNewBigDecFromStr("-1.5").PowerIntegerDirected(2, RoundUp) })
}
