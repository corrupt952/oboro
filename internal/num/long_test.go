package num

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"
)

func exactNumber(t *testing.T, s string) float64 {
	t.Helper()
	body := strings.TrimLeft(s, "+-")
	hex := strings.HasPrefix(body, "0x")
	mark, base := "e", 10
	if hex {
		mark, base, body = "p", 16, body[2:]
	}
	mant, exp, _ := strings.Cut(body, mark)
	ip, fp, _ := strings.Cut(mant, ".")
	n, ok := new(big.Int).SetString("0"+ip+fp, base)
	e := new(big.Int)
	if exp != "" {
		_, ok2 := e.SetString(strings.TrimPrefix(exp, "+"), 10)
		ok = ok && ok2
	}
	if !ok {
		t.Fatalf("invalid test number: %.60q", s)
	}
	x := e.Int64()
	if hex {
		x -= 4 * int64(len(fp))
	} else {
		x -= int64(len(fp))
	}
	r := new(big.Rat).SetInt(n)
	digits := int64(len(ip) + len(fp))
	var f float64
	switch {
	case n.Sign() == 0:
	case x > 400000 || x > 0 && x > 2000+4*digits:
		f = math.Inf(1)
	case x < -2000-4*digits:
	default:
		b := int64(10)
		if hex {
			b = 2
		}
		p := new(big.Int).Exp(big.NewInt(b), big.NewInt(max(x, -x)), nil)
		if x >= 0 {
			r.Mul(r, new(big.Rat).SetInt(p))
		} else {
			r.Quo(r, new(big.Rat).SetInt(p))
		}
		f, _ = r.Float64()
	}
	if s[0] == '-' {
		f = -f
		if f == 0 {
			f = math.Copysign(0, -1)
		}
	}
	return f
}

func checkLong(t *testing.T, s string) {
	t.Helper()
	want := exactNumber(t, s)
	i, f, kind := ParseNumber(s)
	if kind == 1 {
		f = float64(i)
		if i == 0 {
			want = math.Abs(want)
		}
	}
	if kind == 0 || math.Float64bits(f) != math.Float64bits(want) {
		t.Fatalf("len %d %.40q...%q: got %v (kind %d), want %v", len(s), s, s[max(0, len(s)-30):], f, kind, want)
	}
	if i2, f2, k2 := ParseLong(s, func() {}); i2 != i || k2 != kind || kind == 2 && math.Float64bits(f2) != math.Float64bits(f) {
		t.Fatalf("ParseLong and ParseNumber disagree: %.60q", s)
	}
}

func TestParseLong(t *testing.T) {
	z := func(n int) string { return strings.Repeat("0", n) }
	for _, s := range []string{
		"1" + z(824) + "1e-699",
		"9007199254740993" + z(900) + ".1e-900",
		"9007199254740993" + z(900) + "e-900",
		"9007199254740993" + z(900) + ".0e-900",
		"9007199254740993" + z(900) + "1e-901",
		"9007199254740992" + strings.Repeat("9", 900) + "e-900",
		"1" + z(100000) + "e-100000",
		"1" + z(200000) + ".5e-200000",
		"0." + z(150000) + "1e150001",
		"0." + z(900), "-0." + z(900), "-" + z(900) + ".0e5", "." + z(900) + "e999999999999999999999",
		"1" + z(900) + "e99999999999999999999999", "1" + z(900) + "e-99999999999999999999999",
		z(900) + "9223372036854775807", z(900) + "9223372036854775808",
		"-" + z(900) + "9223372036854775808", "-" + z(900) + "9223372036854775809",
		"0x1" + z(100000) + "p-400000", "0x." + z(100000) + "1p400004",
		"0x1.00000000000008" + z(900), "0x1.00000000000008" + z(900) + "1", "0x1.00000000000018" + z(900),
		"0x1" + z(900) + "p99999999999999999999999", "0x1" + z(900) + "p-99999999999999999999999",
	} {
		checkLong(t, s)
	}
	for _, s := range []string{
		z(900) + "x", z(900) + ".1.2", z(900) + "e", z(900) + "e+", z(900) + "e1x", "0x" + z(900) + "p", "0x" + z(900) + "g",
		z(900) + "_0", strings.Repeat(" ", 900), strings.Repeat(" ", 900) + ".", strings.Repeat(" ", 900) + "0x", "+-" + z(900), z(900) + " 1",
		strings.Repeat(" ", 900) + "inf", strings.Repeat(" ", 900) + "nan", "." + strings.Repeat(" ", 900) + "1",
	} {
		if _, _, k := ParseNumber(s); k != 0 {
			t.Errorf("non-number %.20q...%q parsed as kind %d", s, s[len(s)-4:], k)
		}
	}
	if i, _, k := ParseNumber(" -0x" + strings.Repeat("f", 900) + "\n"); i != 1 || k != 1 {
		t.Error("hex integer", i, k)
	}
}

func TestParseLongRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	n := 6000
	if testing.Short() {
		n = 500
	}
	for range n {
		var d string
		hex := r.IntN(4) == 0
		digit := "0123456789"
		if hex {
			digit = "0123456789abcdef"
		}
		some := func(k int) string {
			b := make([]byte, k)
			for i := range b {
				b[i] = digit[r.IntN(len(digit))]
			}
			return string(b)
		}
		x := 0
		switch r.IntN(4) {
		case 0:
			d = some(1 + r.IntN(1200))
		default:
			f := math.Float64frombits(r.Uint64() & (1<<63 - 1))
			switch r.IntN(3) {
			case 0:
				f = math.Float64frombits(r.Uint64() & (1<<53 - 1))
			case 1:
				f = float64(r.Uint64() >> r.IntN(64))
			}
			g := math.Nextafter(f, math.Inf(1))
			if f != f || math.IsInf(g, 0) {
				continue
			}
			m := new(big.Float).SetPrec(80).Add(big.NewFloat(f), new(big.Float).SetPrec(80).SetFloat64(g))
			m.Quo(m, big.NewFloat(2))
			if hex {
				mant, p := new(big.Float), 0
				p = m.MantExp(mant)
				i, _ := mant.SetMantExp(mant, 80).Int(nil)
				d, x = i.Text(16), p-80
			} else {
				d = m.Text('e', 1100)
				var es string
				d, es, _ = strings.Cut(strings.Replace(d, ".", "", 1), "e")
				d = strings.TrimRight(d, "0")
				e, _ := new(big.Int).SetString(strings.TrimPrefix(es, "+"), 10)
				x = int(e.Int64()) + 1 - len(d)
			}
			if len(d) == 0 {
				d = "0"
			}
		}
		unit := 1
		if hex {
			unit = 4
		}
		tail := func(s string) { d += s; x -= unit * len(s) }
		switch r.IntN(4) {
		case 0:
			tail(strings.Repeat("0", r.IntN(1500)) + digit[1:2])
		case 1:
			if last := d[len(d)-1]; last != '0' {
				d = d[:len(d)-1] + string(digit[strings.IndexByte(digit, last)-1])
				tail(strings.Repeat(digit[len(digit)-1:], 1+r.IntN(1500)))
			}
		case 2:
			tail(strings.Repeat("0", r.IntN(1500)))
		}
		d = strings.Repeat("0", r.IntN(3)*r.IntN(600)) + d
		at := r.IntN(len(d) + 1)
		if r.IntN(3) == 0 {
			at = len(d)
		}
		x += unit * (len(d) - at)
		s := d[:at] + "." + d[at:]
		if r.IntN(4) > 0 && at == len(d) {
			s = d
		}
		if hex {
			s = "0x" + s
		}
		if x != 0 || hex || r.IntN(2) == 0 {
			s += map[bool]string{false: "e", true: "p"}[hex] + big.NewInt(int64(x)).String()
		}
		if r.IntN(3) == 0 {
			s = "-" + s
		}
		checkLong(t, s)
	}
}

func TestParseLongTick(t *testing.T) {
	n := 5 * longTick
	for _, s := range []string{
		strings.Repeat("0", n), strings.Repeat("1", n), strings.Repeat(" ", n) + "1", "1" + strings.Repeat(" ", n),
		"." + strings.Repeat("0", n), "1e" + strings.Repeat("1", n), "0x" + strings.Repeat("f", n), "0x1p" + strings.Repeat("0", n),
	} {
		k := 0
		if _, _, kind := ParseLong(s, func() { k++ }); kind == 0 || k < 4 || k > 6 {
			t.Errorf("%.4q...: ticks=%d kind=%d", s, k, kind)
		}
	}
}
