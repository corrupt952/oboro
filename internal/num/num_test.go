package num

import (
	"math"
	"testing"
)

func TestNum(t *testing.T) {
	for s, want := range map[string]struct {
		i int64
		f float64
		k int
	}{
		" 10 ": {10, 0, 1}, "-": {0, 0, 0}, "0xffffffffffffffff": {-1, 0, 1}, "0x1.8": {0, 1.5, 2},
		"9223372036854775808": {0, 9223372036854775808.0, 2}, "-9223372036854775808": {math.MinInt64, 0, 1},
		"inf": {0, 0, 0}, "nan": {0, 0, 0}, "1_0": {0, 0, 0}, ".5": {0, .5, 2}, "1e": {0, 0, 0}, "0x": {0, 0, 0},
	} {
		if i, f, k := ParseNumber(s); i != want.i || f != want.f || k != want.k {
			t.Errorf("%q: %d %g %d", s, i, f, k)
		}
	}
	for want, f := range map[string]float64{"1.0": 1, "-0.0": math.Copysign(0, -1), "100000000000000.0": 1e14, "0.1": 0.1,
		"inf": math.Inf(1), "-inf": math.Inf(-1), "3.1415926535897931": math.Pi, "1e+100": 1e100} {
		if got := string(AppendFloat(nil, f)); got != want {
			t.Errorf("float %q != %q", got, want)
		}
	}
	for _, c := range []struct {
		fl   string
		w, p int
		v    byte
		i    int64
		f    float64
		want string
	}{
		{"", -1, -1, 'd', -5, 0, "-5"}, {"0", 6, -1, 'd', -5, 0, "-00005"}, {"#", 0, -1, 'x', 255, 0, "0xff"},
		{"-", 5, -1, 'c', 'a', 0, "a    "}, {"", 0, 0, 'f', 0, 2.5, "2"}, {"", 0, -1, 'g', 0, 1e20, "1e+20"},
		{"#", 0, -1, 'g', 0, 1, "1.00000"}, {"", 0, -1, 'a', 0, 1, "0x1p+0"}, {"", 0, -1, 'A', 0, 0.5, "0X1P-1"},
		{"+", 0, 2, 'e', 0, 12345, "+1.23e+04"}, {"", 0, -1, 'a', 0, 0, "0x0p+0"},
	} {
		if got := string(AppendFormat(nil, c.fl, c.w, c.p, c.v, c.i, c.f)); got != c.want {
			t.Errorf("%c: %q != %q", c.v, got, c.want)
		}
	}
	if IDiv(-7, 2) != -4 || IMod(-7, 2) != 1 || IDiv(math.MinInt64, -1) != math.MinInt64 || Shl(-1, -63) != 1 || Shl(1, 64) != 0 {
		t.Error("int ops")
	}
	if !LtIF(math.MaxInt64, two63) || LeFI(two63, math.MaxInt64) || LtIF(1, math.NaN()) {
		t.Error("compare")
	}
}
