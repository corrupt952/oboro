package num

import "math"

func Pow(a, b float64) float64 {
	if b == 2 {
		return float64(a * a)
	}
	if b == 0.5 && a > 0 {
		return math.Sqrt(a)
	}
	return pow(a, b)
}

const (
	powOff   = 0x3fe6000000000000
	expBits  = 0x7ff << 52
	invLn2N  = 128 / math.Ln2
	expShift = 3 << 51
)

func pow(a, b float64) float64 {
	ix := math.Float64bits(a)
	neg := false
	if ix-1<<52 >= expBits-1<<52 || math.Float64bits(b)&expBits == expBits {
		if a != a || b != b || a == 0 || b == 0 || a-a != 0 || b-b != 0 {
			return powEdge(a, b)
		}
		if a < 0 {
			t := math.Trunc(b)
			if t != b {
				return Invalid()
			}
			neg = math.Abs(b) < 1<<53 && int64(b)&1 != 0
			ix &^= 1 << 63
		}
		if ix < 1<<52 {
			ix = math.Float64bits(float64(math.Float64frombits(ix)*(1<<52))) - 52<<52
		}
	}

	tmp := ix - powOff
	k := float64(int64(tmp) >> 52)
	z := math.Float64frombits(ix - tmp&(0xfff<<52))
	t := &logTab[tmp>>45&127]
	p := float64(z * t[0])
	pe := math.FMA(z, t[0], -p)
	p -= 1
	r := p + pe
	re := p - r + pe
	base := float64(k*ln2Hi) + t[1]
	s := base + r
	lo := base - s + r
	half := float64(0.5 * r)
	sq := float64(r * half)
	sqe := math.FMA(r, half, -sq)
	hi := s - sq
	lo += s - hi - sq
	r2 := float64(r * r)
	q := 1.0/3 - float64(r*0.25) + float64(r2*(0.2-float64(r*(1.0/6))+float64(r2*(1.0/7-float64(r*0.125)+float64(r2*(1.0/9-float64(r*0.1)))))))
	lo += float64(k*ln2Lo) + t[2] + (re - float64(r*re) - sqe) + float64(float64(r*r2)*q)
	s = hi + lo
	lo = hi - s + lo

	e := float64(b * s)
	el := math.FMA(b, s, -e) + float64(b*lo)
	if !(math.Abs(e) < 708) {
		if e > 710 {
			return signed(math.Inf(1), neg)
		}
		if e < -746 {
			return signed(0, neg)
		}
	}
	kd := float64(e*invLn2N) + expShift
	kd -= expShift
	ki := int64(kd)
	r = math.FMA(kd, -ln2nHi, e)
	r = math.FMA(kd, -ln2nLo, r) + el
	r2 = float64(r * r)
	x := &expTab[ki&127]
	m := r + float64(r2*(0.5+float64(r*(1.0/6))+float64(r2*(1.0/24+float64(r*(1.0/120))+float64(r2*(1.0/720))))))
	d := x[1] + float64(x[0]*m)
	n := ki >> 7
	if n > -1022 && n < 1023 {
		v := math.Float64frombits(math.Float64bits(x[0]+d) + uint64(n)<<52)
		if neg {
			v = -v
		}
		return v
	}
	return signed(expEnd(x[0], d, n), neg)
}

func Exp(x float64) float64 {
	// math.Exp overflows to Inf past 709.74 even for representable results.
	if !(math.Abs(x) < 708) {
		if x > 710 || x < -746 || x != x {
			return math.Exp(x)
		}
	}
	kd := float64(x*invLn2N) + expShift
	kd -= expShift
	ki := int64(kd)
	r := math.FMA(kd, -ln2nLo, math.FMA(kd, -ln2nHi, x))
	r2 := float64(r * r)
	t := &expTab[ki&127]
	m := r + float64(r2*(0.5+float64(r*(1.0/6))+float64(r2*(1.0/24+float64(r*(1.0/120))+float64(r2*(1.0/720))))))
	d := t[1] + float64(t[0]*m)
	n := ki >> 7
	if n > -1022 && n < 1023 {
		return math.Float64frombits(math.Float64bits(t[0]+d) + uint64(n)<<52)
	}
	return expEnd(t[0], d, n)
}

func expEnd(a, d float64, n int64) float64 {
	v := a + d
	if n < -1022 || n == -1022 && v < 1 { // subnormal; avoid double rounding
		c := math.Ldexp(1, 52-1074-int(n))
		w := c + v
		v = w + (c - w + v + (a - v + d)) - c
	}
	return math.Ldexp(v, int(n))
}

func signed(v float64, neg bool) float64 {
	if neg {
		return -v
	}
	return v
}

func logDD(x float64) (hi, lo float64) {
	ix := math.Float64bits(x)
	if ix < 1<<52 {
		ix = math.Float64bits(float64(x*(1<<52))) - 52<<52
	}
	tmp := ix - powOff
	k := float64(int64(tmp) >> 52)
	z := math.Float64frombits(ix - tmp&(0xfff<<52))
	t := &logTab[tmp>>45&127]
	p := float64(z * t[0])
	pe := math.FMA(z, t[0], -p)
	p -= 1
	r := p + pe
	re := p - r + pe
	base := float64(k*ln2Hi) + t[1]
	s := base + r
	lo = base - s + r
	half := float64(0.5 * r)
	sq := float64(r * half)
	sqe := math.FMA(r, half, -sq)
	hi = s - sq
	lo += s - hi - sq
	r2 := float64(r * r)
	q := 1.0/3 - float64(r*0.25) + float64(r2*(0.2-float64(r*(1.0/6))+float64(r2*(1.0/7-float64(r*0.125)+float64(r2*(1.0/9-float64(r*0.1)))))))
	lo += float64(k*ln2Lo) + t[2] + (re - float64(r*re) - sqe) + float64(float64(r*r2)*q)
	s = hi + lo
	return s, hi - s + lo
}

func Log(x float64) float64 {
	if !(x > 0 && x <= math.MaxFloat64) {
		return math.Log(x)
	}
	hi, _ := logDD(x)
	return hi
}

const (
	invLn2Hi = 1 / math.Ln2
	invLn2Lo = 0x1.777d0ffda0d24p-56
)

func Log2(x float64) float64 {
	// math.Log2 loses precision just above 1.
	if !(x > 0 && x <= math.MaxFloat64) {
		return math.Log2(x)
	}
	if m, e := math.Frexp(x); m == 0.5 {
		return float64(e - 1)
	}
	hi, lo := logDD(x)
	p := float64(hi * invLn2Hi)
	return p + (math.FMA(hi, invLn2Hi, -p) + (float64(hi*invLn2Lo) + float64(lo*invLn2Hi)))
}

func powEdge(a, b float64) float64 {
	r := math.Pow(a, b)
	if r != r {
		switch {
		case a != a:
			if math.Signbit(a) && b-b == 0 && math.Mod(b, 2) != 0 && math.Trunc(b) == b { // C pow flips NaN sign for odd integer exponents
				return -a
			}
			return a
		case b != b:
			return b
		}
		return Invalid()
	}
	return r
}
