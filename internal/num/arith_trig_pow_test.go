package num

import (
	"math"
	"runtime"
	"testing"
)

func ulpDiff(a, b float64) uint64 {
	if a == b {
		return 0
	}
	ia := int64(math.Float64bits(a))
	if ia < 0 {
		ia = math.MinInt64 - ia
	}
	ib := int64(math.Float64bits(b))
	if ib < 0 {
		ib = math.MinInt64 - ib
	}
	if ia > ib {
		return uint64(ia) - uint64(ib)
	}
	return uint64(ib) - uint64(ia)
}

func sameFloat(a, b float64) bool {
	if math.IsNaN(a) && math.IsNaN(b) {
		return true
	}
	return math.Float64bits(a) == math.Float64bits(b)
}

func TestPow(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	posZero := 0.0
	negZero := math.Copysign(0, -1)
	nan := math.NaN()
	negNaN := math.Copysign(math.NaN(), -1)
	sub := math.SmallestNonzeroFloat64

	exactCases := []struct {
		a, b, want float64
	}{
		{0, 0, 1},
		{negZero, 0, 1},
		{0, -1, posInf},
		{negZero, -1, negInf},
		{negZero, -2, posInf},
		{0, 3, posZero},
		{negZero, 3, negZero},
		{negZero, 2, posZero},
		{-1, 2, 1},
		{-1, 3, -1},
		{-2, 2, 4},
		{-2, 3, -8},
		{-2, 4, 16},
		{-2, -2, 0.25},
		{-2, -3, -0.125},
		{4, 0.5, 2},
		{9, 0.5, 3},
		{posInf, 0.5, posInf},
		{1, nan, 1},
		{1, posInf, 1},
		{1, negInf, 1},
		{nan, 0, 1},
		{negNaN, 0, 1},
		{-1, posInf, 1},
		{-1, negInf, 1},
		{-1, float64(1 << 53), 1},
		{posInf, 0, 1},
		{negInf, 0, 1},
		{posInf, 2, posInf},
		{negInf, 2, posInf},
		{negInf, 3, negInf},
		{posInf, -1, posZero},
		{negInf, -1, negZero},
		{2, posInf, posInf},
		{2, negInf, posZero},
		{0.5, posInf, posZero},
		{0.5, negInf, posInf},
		{2, 1023, math.Ldexp(1, 1023)},
		{-2, 1023, -math.Ldexp(1, 1023)},
		{2, 1024, posInf},
		{2, 2000, posInf},
		{-2, 2000, posInf},
		{-2, 2001, negInf},
		{2, -1022, math.Ldexp(1, -1022)},
		{2, -1074, sub},
		{-2, -1073, -math.Ldexp(1, -1073)},
		{2, -1075, posZero},
		{2, -2000, posZero},
		{-2, -2000, posZero},
		{-2, -2001, negZero},
		{sub, 1, sub},
		{-sub, 1, -sub},
		{-sub, -1, negInf},
		{sub, -1, posInf},
	}
	for _, tc := range exactCases {
		got := Pow(tc.a, tc.b)
		if !sameFloat(got, tc.want) {
			t.Errorf("Pow(%g, %g) = %g (0x%x), want %g (0x%x)", tc.a, tc.b, got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
		}
	}

	nanCases := []struct {
		a, b float64
	}{
		{-2, 0.5},
		{-2, 1.5},
		{-2, -0.5},
		{nan, 2},
		{nan, 3},
		{nan, 2.5},
		{2, nan},
		{-2, nan},
		{0, nan},
	}
	for _, tc := range nanCases {
		if got := Pow(tc.a, tc.b); !math.IsNaN(got) {
			t.Errorf("Pow(%g, %g) = %g, want NaN", tc.a, tc.b, got)
		}
	}

	if got := Pow(negNaN, 3); !math.IsNaN(got) || math.Signbit(got) {
		t.Errorf("Pow(-NaN, 3) = %g (0x%x), want positive NaN", got, math.Float64bits(got))
	}
	if got := Pow(negNaN, 2.5); !math.IsNaN(got) || !math.Signbit(got) {
		t.Errorf("Pow(-NaN, 2.5) = %g (0x%x), want negative NaN", got, math.Float64bits(got))
	}
	if got := Pow(-2, 0.5); math.Float64bits(got) != math.Float64bits(Invalid()) {
		t.Errorf("Pow(-2, 0.5) bits = 0x%x, want Invalid 0x%x", math.Float64bits(got), math.Float64bits(Invalid()))
	}

	approxCases := []struct {
		a, b float64
	}{
		{2, 0.5},
		{2, 1.5},
		{2, -0.5},
		{3, 4},
		{3, 0.25},
		{3, -645},
		{10, 3.7},
		{10, -20.5},
		{0.1, 0.2},
		{0.1, -3.5},
		{math.E, math.Pi},
		{math.Pi, math.E},
		{1.5, 1000},
		{1.5, -1000},
		{-1.5, 101},
		{-1.5, -101},
		{1e-310, 0.5},
		{1e100, 3},
		{1e100, -3},
	}
	for _, tc := range approxCases {
		got := Pow(tc.a, tc.b)
		want := math.Pow(tc.a, tc.b)
		if d := ulpDiff(got, want); d > 2 {
			t.Errorf("Pow(%g, %g) = %.17g, math.Pow = %.17g (ulp diff %d)", tc.a, tc.b, got, want, d)
		}
	}

	if got, want := Pow(sub, 0.5), math.Ldexp(1, -537); ulpDiff(got, want) > 1 {
		t.Errorf("Pow(sub, 0.5) = %.17g, want %.17g", got, want)
	}
	if got, want := Pow(sub, 0.25), math.Ldexp(math.Sqrt2, -269); ulpDiff(got, want) > 1 {
		t.Errorf("Pow(sub, 0.25) = %.17g, want %.17g", got, want)
	}
	for _, a := range []float64{1.000001, 0.999999} {
		got := Pow(a, 1e6)
		want := math.Exp(1e6 * math.Log1p(a-1))
		if d := ulpDiff(got, want); d > 2 {
			t.Errorf("Pow(%g, 1e6) = %.17g, want %.17g (ulp diff %d)", a, got, want, d)
		}
	}
}

func TestExp(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	negZero := math.Copysign(0, -1)

	exactCases := []struct {
		x, want float64
	}{
		{0, 1},
		{negZero, 1},
		{posInf, posInf},
		{negInf, 0},
		{710, posInf},
		{1000, posInf},
		{-746, 0},
		{-1000, 0},
	}
	for _, tc := range exactCases {
		got := Exp(tc.x)
		if !sameFloat(got, tc.want) {
			t.Errorf("Exp(%g) = %g (0x%x), want %g (0x%x)", tc.x, got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
		}
	}

	if got := Exp(math.NaN()); !math.IsNaN(got) {
		t.Errorf("Exp(NaN) = %g, want NaN", got)
	}

	if got := Exp(709.78); math.IsInf(got, 0) || got <= 0 {
		t.Errorf("Exp(709.78) = %g, want finite positive float", got)
	}
	if got := Exp(-745.13); got <= 0 || got >= math.Ldexp(1, -1022) {
		t.Errorf("Exp(-745.13) = %g, want positive subnormal", got)
	}

	inputs := []float64{
		1, -1, 0.5, -0.5, 2, -2, 10, -10, 100, -100,
		math.Ln2, -math.Ln2, 700, -700, 709, -708.5, -709, -720, -744,
		math.SmallestNonzeroFloat64, -math.SmallestNonzeroFloat64,
		1e-15, -1e-15, 0.123456789, -0.123456789,
	}
	for _, x := range inputs {
		got := Exp(x)
		want := math.Exp(x)
		if d := ulpDiff(got, want); d > 2 {
			t.Errorf("Exp(%g) = %.17g, math.Exp = %.17g (ulp diff %d)", x, got, want, d)
		}
	}
}

func TestLogAndLog2(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	negZero := math.Copysign(0, -1)
	sub := math.SmallestNonzeroFloat64

	logExact := []struct {
		x, want float64
	}{
		{0, negInf},
		{negZero, negInf},
		{1, 0},
		{posInf, posInf},
	}
	for _, tc := range logExact {
		if got := Log(tc.x); !sameFloat(got, tc.want) {
			t.Errorf("Log(%g) = %g, want %g", tc.x, got, tc.want)
		}
		if got := Log2(tc.x); !sameFloat(got, tc.want) {
			t.Errorf("Log2(%g) = %g, want %g", tc.x, got, tc.want)
		}
	}

	nanInputs := []float64{-1, -0.001, -sub, -math.MaxFloat64, negInf, math.NaN()}
	for _, x := range nanInputs {
		if got := Log(x); !math.IsNaN(got) {
			t.Errorf("Log(%g) = %g, want NaN", x, got)
		}
		if got := Log2(x); !math.IsNaN(got) {
			t.Errorf("Log2(%g) = %g, want NaN", x, got)
		}
	}

	pow2Cases := []struct {
		x, want float64
	}{
		{1, 0},
		{2, 1},
		{0.5, -1},
		{1024, 10},
		{math.Ldexp(1, 1023), 1023},
		{math.Ldexp(1, -1022), -1022},
		{sub, -1074},
	}
	for _, tc := range pow2Cases {
		if got := Log2(tc.x); !sameFloat(got, tc.want) {
			t.Errorf("Log2(%g) = %g, want %g", tc.x, got, tc.want)
		}
	}

	posInputs := []float64{
		math.E, 2, 0.5, 3, 10, 0.1, 0.75, 1.25, 1.5,
		1e-100, 1e100,
		math.MaxFloat64, math.Ldexp(1, -1022),
		sub, 3 * sub, 1e-315,
	}
	minNorm := math.Ldexp(1, -1022)
	for _, x := range posInputs {
		wantLog := math.Log(x)
		if x < minNorm {
			wantLog = math.Log(x*0x1p100) - 100*math.Ln2
		}
		if got := Log(x); ulpDiff(got, wantLog) > 2 {
			t.Errorf("Log(%g) = %.17g, want = %.17g (ulp diff %d)", x, got, wantLog, ulpDiff(got, wantLog))
		}
		if got, want := Log2(x), math.Log2(x); ulpDiff(got, want) > 2 {
			t.Errorf("Log2(%g) = %.17g, math.Log2 = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
	}

	nearOne := []float64{1 + 1e-6, 1 - 1e-6, 1 + 1e-15, math.Nextafter(1, 2), math.Nextafter(1, 0)}
	for _, x := range nearOne {
		if got, want := Log(x), math.Log1p(x-1); ulpDiff(got, want) > 2 {
			t.Errorf("Log(%.17g) = %.17g, math.Log1p = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		if got, want := Log2(x), math.Log1p(x-1)/math.Ln2; ulpDiff(got, want) > 2 {
			t.Errorf("Log2(%.17g) = %.17g, want %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
	}
}

func TestSinCosTan(t *testing.T) {
	posZero := 0.0
	negZero := math.Copysign(0, -1)

	if got := Sin(posZero); !sameFloat(got, posZero) {
		t.Errorf("Sin(+0) = %g (0x%x), want +0", got, math.Float64bits(got))
	}
	if got := Sin(negZero); !sameFloat(got, negZero) {
		t.Errorf("Sin(-0) = %g (0x%x), want -0", got, math.Float64bits(got))
	}
	if got := Cos(posZero); !sameFloat(got, 1) {
		t.Errorf("Cos(+0) = %g, want 1", got)
	}
	if got := Cos(negZero); !sameFloat(got, 1) {
		t.Errorf("Cos(-0) = %g, want 1", got)
	}
	if got := Tan(posZero); !sameFloat(got, posZero) {
		t.Errorf("Tan(+0) = %g (0x%x), want +0", got, math.Float64bits(got))
	}
	if got := Tan(negZero); !sameFloat(got, negZero) {
		t.Errorf("Tan(-0) = %g (0x%x), want -0", got, math.Float64bits(got))
	}

	for _, x := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if !math.IsNaN(Sin(x)) {
			t.Errorf("Sin(%g) = %g, want NaN", x, Sin(x))
		}
		if !math.IsNaN(Cos(x)) {
			t.Errorf("Cos(%g) = %g, want NaN", x, Cos(x))
		}
		if !math.IsNaN(Tan(x)) {
			t.Errorf("Tan(%g) = %g, want NaN", x, Tan(x))
		}
	}

	angles := []float64{
		0x1p-25, -0x1p-25, 1e-10, -1e-10, 0.25, -0.25,
		math.Pi / 6, math.Pi / 4, math.Pi / 3,
		2 * math.Pi / 3, 3 * math.Pi / 4,
		5 * math.Pi / 4, 7 * math.Pi / 4,
		-math.Pi / 6, -math.Pi / 4,
		1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 100.0, -100.0, 1e6, -1e6,
	}
	for _, x := range angles {
		if got, want := Sin(x), math.Sin(x); ulpDiff(got, want) > 2 {
			t.Errorf("Sin(%g) = %.17g, math.Sin = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		if got, want := Cos(x), math.Cos(x); ulpDiff(got, want) > 2 {
			t.Errorf("Cos(%g) = %.17g, math.Cos = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		if got, want := Tan(x), math.Tan(x); ulpDiff(got, want) > 4 {
			t.Errorf("Tan(%g) = %.17g, math.Tan = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
	}

	piMultiples := []float64{
		math.Pi / 2, math.Pi, 3 * math.Pi / 2, 2 * math.Pi,
		-math.Pi / 2, -math.Pi, -3 * math.Pi / 2, -2 * math.Pi,
		3 * math.Pi, 5 * math.Pi / 2, 7 * math.Pi / 2, 10 * math.Pi,
	}
	for _, x := range piMultiples {
		s, c, tn := Sin(x), Cos(x), Tan(x)
		if d := ulpDiff(s, math.Sin(x)); d > 16 {
			t.Errorf("Sin(%g) = %.17g, math.Sin = %.17g (ulp diff %d)", x, s, math.Sin(x), d)
		}
		if d := ulpDiff(c, math.Cos(x)); d > 16 {
			t.Errorf("Cos(%g) = %.17g, math.Cos = %.17g (ulp diff %d)", x, c, math.Cos(x), d)
		}
		if d := ulpDiff(tn, math.Tan(x)); d > 16 {
			t.Errorf("Tan(%g) = %.17g, math.Tan = %.17g (ulp diff %d)", x, tn, math.Tan(x), d)
		}
		if d := ulpDiff(s*s+c*c, 1); d > 2 {
			t.Errorf("Sin^2+Cos^2(%g) = %.17g (ulp diff %d)", x, s*s+c*c, d)
		}
	}
	if s, want := Sin(1000*math.Pi), 1.3333070495890074e-13; ulpDiff(s, want) > 2 {
		t.Errorf("Sin(1000*Pi) = %.17g, want %.17g (ulp diff %d)", s, want, ulpDiff(s, want))
	}
	if c := Cos(1000 * math.Pi); ulpDiff(c, 1) > 2 {
		t.Errorf("Cos(1000*Pi) = %.17g, want 1", c)
	}
	if tn, want := Tan(1000*math.Pi), 1.3333070495890074e-13; ulpDiff(tn, want) > 2 {
		t.Errorf("Tan(1000*Pi) = %.17g, want %.17g (ulp diff %d)", tn, want, ulpDiff(tn, want))
	}

	if got := Sin(math.Pi); got != 1.2246467991473532e-16 {
		t.Errorf("Sin(Pi) = %.17g, want 1.2246467991473532e-16", got)
	}
	if got := Cos(math.Pi / 2); got != 6.123233995736766e-17 {
		t.Errorf("Cos(Pi/2) = %.17g, want 6.123233995736766e-17", got)
	}

	huge := []float64{
		1 << 29, -(1 << 29),
		1e10, -1e10,
		1e20, -1e20,
		1e100, -1e100,
		1e200, -1e200,
		math.Ldexp(1, 60) + 1,
		math.Ldexp(1, 60) + 2,
		math.Ldexp(1, 60) + 3,
		math.Ldexp(1, 60) + 4,
	}
	for _, x := range huge {
		if got, want := Sin(x), math.Sin(x); ulpDiff(got, want) > 2 {
			t.Errorf("Sin(%g) = %.17g, math.Sin = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		if got, want := Cos(x), math.Cos(x); ulpDiff(got, want) > 2 {
			t.Errorf("Cos(%g) = %.17g, math.Cos = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		if got, want := Tan(x), math.Tan(x); ulpDiff(got, want) > 4 {
			t.Errorf("Tan(%g) = %.17g, math.Tan = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
	}

	for _, x := range []float64{math.MaxFloat64, -math.MaxFloat64} {
		s, c, tn := Sin(x), Cos(x), Tan(x)
		if d := ulpDiff(s, math.Sin(x)); d > 32 {
			t.Errorf("Sin(%g) = %.17g, math.Sin = %.17g (ulp diff %d)", x, s, math.Sin(x), d)
		}
		if d := ulpDiff(c, math.Cos(x)); d > 32 {
			t.Errorf("Cos(%g) = %.17g, math.Cos = %.17g (ulp diff %d)", x, c, math.Cos(x), d)
		}
		if d := ulpDiff(tn, math.Tan(x)); d > 32 {
			t.Errorf("Tan(%g) = %.17g, math.Tan = %.17g (ulp diff %d)", x, tn, math.Tan(x), d)
		}
		if d := ulpDiff(s*s+c*c, 1); d > 2 {
			t.Errorf("Sin^2+Cos^2(%g) = %.17g (ulp diff %d)", x, s*s+c*c, d)
		}
		if d := ulpDiff(tn, s/c); d > 2 {
			t.Errorf("Tan(%g) = %.17g, Sin/Cos = %.17g (ulp diff %d)", x, tn, s/c, d)
		}
	}
	if Sin(-math.MaxFloat64) != -Sin(math.MaxFloat64) || Cos(-math.MaxFloat64) != Cos(math.MaxFloat64) || Tan(-math.MaxFloat64) != -Tan(math.MaxFloat64) {
		t.Error("trig symmetry failed for MaxFloat64")
	}
}

func TestAsinAcos(t *testing.T) {
	posZero := 0.0
	negZero := math.Copysign(0, -1)

	if got := Asin(posZero); !sameFloat(got, posZero) {
		t.Errorf("Asin(+0) = %g (0x%x), want +0", got, math.Float64bits(got))
	}
	if got := Asin(negZero); !sameFloat(got, negZero) {
		t.Errorf("Asin(-0) = %g (0x%x), want -0", got, math.Float64bits(got))
	}
	if got := Asin(1); got != math.Pi/2 {
		t.Errorf("Asin(1) = %.17g, want %.17g", got, math.Pi/2)
	}
	if got := Asin(-1); got != -math.Pi/2 {
		t.Errorf("Asin(-1) = %.17g, want %.17g", got, -math.Pi/2)
	}
	if got := Acos(1); !sameFloat(got, posZero) {
		t.Errorf("Acos(1) = %g (0x%x), want +0", got, math.Float64bits(got))
	}
	if got := Acos(-1); got != math.Pi {
		t.Errorf("Acos(-1) = %.17g, want %.17g", got, math.Pi)
	}
	if got := Acos(0); got != math.Pi/2 {
		t.Errorf("Acos(0) = %.17g, want %.17g", got, math.Pi/2)
	}
	if got := Acos(negZero); got != math.Pi/2 {
		t.Errorf("Acos(-0) = %.17g, want %.17g", got, math.Pi/2)
	}

	outOfDomain := []float64{
		math.Nextafter(1, 2), math.Nextafter(-1, -2),
		1.0001, -1.0001, 2, -2, math.Inf(1), math.Inf(-1), math.NaN(),
	}
	for _, x := range outOfDomain {
		if got := Asin(x); !math.IsNaN(got) {
			t.Errorf("Asin(%g) = %g, want NaN", x, got)
		}
		if got := Acos(x); !math.IsNaN(got) {
			t.Errorf("Acos(%g) = %g, want NaN", x, got)
		}
	}

	domain := []float64{
		-0.9999999999, -0.99, -0.95, -0.9, -0.75, -0.5, -0.25, -1e-10,
		1e-10, 0.25, 0.5, 0.6, 0.75, 0.9, 0.95, 0.99, 0.9999999999,
		math.Nextafter(1, 0), math.Nextafter(-1, 0),
	}
	for _, x := range domain {
		if got, want := Asin(x), math.Asin(x); ulpDiff(got, want) > 2 {
			t.Errorf("Asin(%.17g) = %.17g, math.Asin = %.17g (ulp diff %d)", x, got, want, ulpDiff(got, want))
		}
		wantAcos := math.Acos(x)
		if x > 0.5 {
			wantAcos = 2 * math.Asin(math.Sqrt((1-x)/2))
		}
		if got := Acos(x); ulpDiff(got, wantAcos) > 2 {
			t.Errorf("Acos(%.17g) = %.17g, want %.17g (ulp diff %d)", x, got, wantAcos, ulpDiff(got, wantAcos))
		}
	}
}

func TestFModAndFIDiv(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	posZero := 0.0
	negZero := math.Copysign(0, -1)
	sub := math.SmallestNonzeroFloat64
	posNaN := math.Float64frombits(0x7ff8000000000001)
	negNaN := math.Float64frombits(0xfff8000000000002)

	fmodCases := []struct {
		a, b, want float64
	}{
		{7, 3, 1},
		{-7, 3, 2},
		{7, -3, -2},
		{-7, -3, -1},
		{5.5, 2, 1.5},
		{-5.5, 2, 0.5},
		{5.5, -2, -0.5},
		{-5.5, -2, -1.5},
		{6, 3, posZero},
		{-6, 3, negZero},
		{6, -3, posZero},
		{-6, -3, negZero},
		{posZero, 3, posZero},
		{negZero, 3, negZero},
		{posZero, -3, posZero},
		{negZero, -3, negZero},
		{5, posInf, 5},
		{-5, posInf, posInf},
		{5, negInf, negInf},
		{-5, negInf, -5},
		{5 * sub, 2 * sub, sub},
		{-5 * sub, 2 * sub, sub},
		{5 * sub, -2 * sub, -sub},
		{-5 * sub, -2 * sub, -sub},
		{sub, 1, sub},
		{-sub, 1, 1},
	}
	for _, tc := range fmodCases {
		got := FMod(tc.a, tc.b)
		if !sameFloat(got, tc.want) {
			t.Errorf("FMod(%g, %g) = %g (0x%x), want %g (0x%x)", tc.a, tc.b, got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
		}
	}

	fmodInvalid := []struct {
		a, b float64
	}{
		{1, 0},
		{1, negZero},
		{0, 0},
		{posInf, 1},
		{negInf, 1},
		{posInf, posInf},
		{negInf, negInf},
		{posInf, 0},
	}
	for _, tc := range fmodInvalid {
		got := FMod(tc.a, tc.b)
		if math.Float64bits(got) != math.Float64bits(Invalid()) {
			t.Errorf("FMod(%g, %g) bits = 0x%x, want Invalid 0x%x", tc.a, tc.b, math.Float64bits(got), math.Float64bits(Invalid()))
		}
	}

	if got := FMod(negNaN, 1); math.Float64bits(got) != math.Float64bits(negNaN) {
		t.Errorf("FMod(negNaN, 1) bits = 0x%x, want 0x%x", math.Float64bits(got), math.Float64bits(negNaN))
	}
	if got := FMod(1, negNaN); math.Float64bits(got) != math.Float64bits(negNaN) {
		t.Errorf("FMod(1, negNaN) bits = 0x%x, want 0x%x", math.Float64bits(got), math.Float64bits(negNaN))
	}
	if got := FMod(posNaN, negNaN); math.Float64bits(got) != math.Float64bits(posNaN) {
		t.Errorf("FMod(posNaN, negNaN) bits = 0x%x, want 0x%x", math.Float64bits(got), math.Float64bits(posNaN))
	}

	fidivCases := []struct {
		a, b, want float64
	}{
		{7, 2, 3},
		{-7, 2, -4},
		{7, -2, -4},
		{-7, -2, 3},
		{6, 3, 2},
		{-6, 3, -2},
		{6, -3, -2},
		{-6, -3, 2},
		{posZero, 3, posZero},
		{negZero, 3, negZero},
		{posZero, -3, negZero},
		{negZero, -3, posZero},
		{1, 0, posInf},
		{-1, 0, negInf},
		{1, negZero, negInf},
		{-1, negZero, posInf},
		{posInf, 2, posInf},
		{negInf, 2, negInf},
		{posInf, -2, negInf},
		{negInf, -2, posInf},
		{5, posInf, posZero},
		{-5, posInf, negZero},
		{5, negInf, negZero},
		{-5, negInf, posZero},
		{5 * sub, 2 * sub, 2},
		{-5 * sub, 2 * sub, -3},
		{sub, 1, posZero},
		{-sub, 1, -1},
	}
	for _, tc := range fidivCases {
		got := FIDiv(tc.a, tc.b)
		if !sameFloat(got, tc.want) {
			t.Errorf("FIDiv(%g, %g) = %g (0x%x), want %g (0x%x)", tc.a, tc.b, got, math.Float64bits(got), tc.want, math.Float64bits(tc.want))
		}
	}

	for _, tc := range []struct{ a, b float64 }{
		{0, 0},
		{negZero, 0},
		{posInf, posInf},
		{negInf, posInf},
		{math.NaN(), 1},
		{1, math.NaN()},
	} {
		if got := FIDiv(tc.a, tc.b); !math.IsNaN(got) {
			t.Errorf("FIDiv(%g, %g) = %g, want NaN", tc.a, tc.b, got)
		}
	}
}

func TestFloatToInt(t *testing.T) {
	belowTwo63 := math.Nextafter(float64(1<<63), 0)
	belowMinInt64 := math.Nextafter(-float64(1<<63), math.Inf(-1))

	cases := []struct {
		f      float64
		wantI  int64
		wantOK bool
	}{
		{0, 0, true},
		{math.Copysign(0, -1), 0, true},
		{1, 1, true},
		{-1, -1, true},
		{42, 42, true},
		{-42, -42, true},
		{float64(1 << 53), 1 << 53, true},
		{-float64(1 << 53), -1 << 53, true},
		{-float64(1 << 63), math.MinInt64, true},
		{belowTwo63, int64(belowTwo63), true},
		{float64(1 << 63), 0, false},
		{belowMinInt64, 0, false},
		{0.5, 0, false},
		{-0.5, 0, false},
		{1.25, 0, false},
		{-1.25, 0, false},
		{math.SmallestNonzeroFloat64, 0, false},
		{-math.SmallestNonzeroFloat64, 0, false},
		{math.Nextafter(1, 2), 0, false},
		{math.Nextafter(float64(1<<52), 0), 0, false},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
		{math.Inf(-1), 0, false},
	}
	for _, tc := range cases {
		gotI, gotOK := FloatToInt(tc.f)
		if gotOK != tc.wantOK || (tc.wantOK && gotI != tc.wantI) {
			t.Errorf("FloatToInt(%g) = (%d, %v), want (%d, %v)", tc.f, gotI, gotOK, tc.wantI, tc.wantOK)
		}
	}
}

func TestLeIFAndLtFI(t *testing.T) {
	posInf := math.Inf(1)
	negInf := math.Inf(-1)
	nan := math.NaN()
	negZero := math.Copysign(0, -1)
	p63 := float64(1 << 63)
	n63 := -p63
	belowP63 := math.Nextafter(p63, 0)
	belowN63 := math.Nextafter(n63, negInf)

	leIFCases := []struct {
		i    int64
		f    float64
		want bool
	}{
		{0, 0, true},
		{0, negZero, true},
		{1, 1, true},
		{1, 1.5, true},
		{1, 0.5, false},
		{-1, -1, true},
		{-1, -0.5, true},
		{-1, -1.5, false},
		{two53, float64(two53), true},
		{two53 - 1, float64(two53), true},
		{two53 + 1, float64(two53), false},
		{two53 + 1, float64(two53 + 2), true},
		{two53 + 1, 0.5, false},
		{-two53, float64(-two53), true},
		{-two53 - 1, float64(-two53), true},
		{-two53 - 1, float64(-two53 - 2), false},
		{-two53 - 1, -0.5, true},
		{math.MaxInt64, p63, true},
		{math.MaxInt64, belowP63, false},
		{math.MinInt64, n63, true},
		{math.MinInt64, belowN63, false},
		{math.MinInt64 + 1, n63, false},
		{0, posInf, true},
		{0, negInf, false},
		{math.MaxInt64, posInf, true},
		{math.MaxInt64, negInf, false},
		{math.MinInt64, posInf, true},
		{math.MinInt64, negInf, false},
		{0, nan, false},
		{two53 + 1, nan, false},
		{math.MaxInt64, nan, false},
		{math.MinInt64, nan, false},
	}
	for _, tc := range leIFCases {
		if got := LeIF(tc.i, tc.f); got != tc.want {
			t.Errorf("LeIF(%d, %g) = %v, want %v", tc.i, tc.f, got, tc.want)
		}
	}

	ltFICases := []struct {
		f    float64
		i    int64
		want bool
	}{
		{0, 0, false},
		{negZero, 0, false},
		{0.5, 1, true},
		{1, 1, false},
		{1.5, 1, false},
		{-1.5, -1, true},
		{-1, -1, false},
		{-0.5, -1, false},
		{float64(two53), two53, false},
		{float64(two53), two53 + 1, true},
		{float64(two53), two53 - 1, false},
		{float64(two53 + 2), two53 + 1, false},
		{0.5, two53 + 1, true},
		{float64(-two53), -two53, false},
		{float64(-two53), -two53 - 1, false},
		{float64(-two53 - 2), -two53 - 1, true},
		{-0.5, -two53 - 1, false},
		{p63, math.MaxInt64, false},
		{belowP63, math.MaxInt64, true},
		{n63, math.MinInt64, false},
		{belowN63, math.MinInt64, true},
		{n63, math.MinInt64 + 1, true},
		{negInf, 0, true},
		{posInf, 0, false},
		{negInf, math.MaxInt64, true},
		{posInf, math.MaxInt64, false},
		{negInf, math.MinInt64, true},
		{posInf, math.MinInt64, false},
		{nan, 0, false},
		{nan, two53 + 1, false},
		{nan, math.MaxInt64, false},
		{nan, math.MinInt64, false},
	}
	for _, tc := range ltFICases {
		if got := LtFI(tc.f, tc.i); got != tc.want {
			t.Errorf("LtFI(%g, %d) = %v, want %v", tc.f, tc.i, got, tc.want)
		}
	}

	if !LtIF(two53+1, float64(two53+2)) || LtIF(two53+1, float64(two53)) || LtIF(math.MinInt64, n63) {
		t.Error("LtIF non-exact boundary")
	}
	if !LeFI(belowN63, math.MinInt64) || !LeFI(n63, math.MinInt64) || LeFI(float64(two53), two53-1) || LeFI(nan, math.MaxInt64) {
		t.Error("LeFI non-exact boundary")
	}
}

func TestAppendIntAndInvalid(t *testing.T) {
	intCases := []struct {
		prefix string
		i      int64
		want   string
	}{
		{"", 0, "0"},
		{"", 1, "1"},
		{"", -1, "-1"},
		{"", -42, "-42"},
		{"", -1000000000000, "-1000000000000"},
		{"", math.MaxInt64, "9223372036854775807"},
		{"", math.MinInt64, "-9223372036854775808"},
		{"val=", -42, "val=-42"},
	}
	for _, tc := range intCases {
		got := string(AppendInt([]byte(tc.prefix), tc.i))
		if got != tc.want {
			t.Errorf("AppendInt(%q, %d) = %q, want %q", tc.prefix, tc.i, got, tc.want)
		}
	}

	inv := Invalid()
	if !math.IsNaN(inv) {
		t.Fatalf("Invalid() = %g, want NaN", inv)
	}
	wantBits := uint64(0x7ff8 << 48)
	if runtime.GOARCH == "amd64" || runtime.GOARCH == "386" {
		wantBits = 0xfff8 << 48
	}
	if gotBits := math.Float64bits(inv); gotBits != wantBits {
		t.Errorf("Invalid() bits = 0x%x, want 0x%x", gotBits, wantBits)
	}

	if got := string(AppendFormat(nil, "#", 0, 0, 'f', 0, 2.5)); got != "2." {
		t.Errorf("AppendFormat(#.0f, 2.5) = %q, want %q", got, "2.")
	}
	if got := string(AppendFormat(nil, "#", 0, 0, 'e', 0, 2.5)); got != "2.e+00" {
		t.Errorf("AppendFormat(#.0e, 2.5) = %q, want %q", got, "2.e+00")
	}
}
