package num

import (
	"math"
	"math/bits"
)

var twoOverPi = [22]uint64{
	0x0000000000000000, 0xa2f9836e4e441529, 0xfc2757d1f534ddc0,
	0xdb6295993c439041, 0xfe5163abdebbc561, 0xb7246e3a424dd2e0,
	0x06492eea09d1921c, 0xfe1deb1cb129a73e, 0xe88235f52ebb4484,
	0xe99c7026b45f7e41, 0x3991d639835339f4, 0x9c845f8bbdf9283b,
	0x1ff897ffde05980f, 0xef2f118b5a0a6d1f, 0x6d367ecf27cb09b7,
	0x4f463f669e5fea2d, 0x7527bac7ebe5f17b, 0x3d0739f78a5292ea,
	0x6bfb5fb11f8d5d08, 0x56033046fc7b6bab, 0xf0cfbc209af4361d,
	0xa9e391615ee61b08,
}

const (
	trigBig = 1 << 29 // above this, math.Sin/Cos/Tan lose precision near multiples of pi/2
	pio2Hi  = 0x1.921fb54442d18p+0
	pio2Lo  = 0x1.1a62633145c07p-54
	pio2Lo2 = -0x1.f1976b7ed8fbcp-110
)

func reduceBig(x float64) (hi, lo float64, n uint64) {
	b := math.Float64bits(x)
	m := b&(1<<52-1) | 1<<52
	pos := uint(b>>52&0x7ff) - 1075 + 62
	w, s := pos/64, pos%64
	var p [4]uint64
	var carry uint64
	for i := 3; i >= 0; i-- {
		j := w + uint(i)
		h, l := bits.Mul64(m, twoOverPi[j]<<s|twoOverPi[j+1]>>(64-s))
		var c uint64
		p[i], c = bits.Add64(l, carry, 0)
		carry = h + c
	}
	n = p[0] >> 62
	neg := p[0]>>61&1 != 0
	p[0] = p[0] << 2 >> 2
	if neg {
		n++
		var c uint64
		p[3], c = bits.Sub64(0, p[3], 0)
		p[2], c = bits.Sub64(0, p[2], c)
		p[1], c = bits.Sub64(0, p[1], c)
		p[0], _ = bits.Sub64(1<<62, p[0], c)
	}
	scale := 0x1p-62
	for p[0] == 0 {
		p[0], p[1], p[2], p[3] = p[1], p[2], p[3], 0
		scale *= 0x1p-64
	}
	if z := uint(bits.LeadingZeros64(p[0])); z > 0 {
		p[0] = p[0]<<z | p[1]>>(64-z)
		p[1] = p[1]<<z | p[2]>>(64-z)
		scale /= float64(uint64(1) << z)
	}
	fh := float64(float64(p[0]&^0x7ff) * scale)
	fl := float64((float64(p[0]&0x7ff) + float64(float64(p[1])*0x1p-64)) * scale)
	hi = float64(fh * pio2Hi)
	lo = math.FMA(fh, pio2Hi, -hi) + (float64(fh*pio2Lo) + float64(fl*pio2Hi))
	hi, lo = hi+lo, hi-(hi+lo)+lo
	if neg != (x < 0) {
		hi, lo = -hi, -lo
	}
	if x < 0 {
		n = -n
	}
	return hi, lo, n & 3
}

func reduce(x float64) (hi, lo float64, n uint64) {
	if math.Abs(x) >= trigBig {
		return reduceBig(x)
	}
	k := math.RoundToEven(float64(x * (2 / math.Pi)))
	r := math.FMA(-k, pio2Hi, x)
	w := float64(k * pio2Lo)
	hi = r - w
	t := r - hi
	lo = (r - (hi + t)) + (t - w) - (math.FMA(k, pio2Lo, -w) + float64(k*pio2Lo2))
	return hi, lo, uint64(int64(k)) & 3
}

func good(x, y float64) bool { return math.Abs(y) >= 0x1p-4 || math.Abs(x) < 0.75 }

func sinQ(hi, lo float64, n uint64) float64 {
	var r float64
	if n&1 == 0 {
		r = math.Sin(hi) + float64(lo*(1-float64(hi*hi*0.5)))
	} else {
		r = math.Cos(hi) - float64(lo*hi)
	}
	if n&2 != 0 {
		return -r
	}
	return r
}

func Sin(x float64) float64 {
	if math.Abs(x) < trigBig {
		if y := math.Sin(x); good(x, y) {
			return y
		}
	}
	if x-x != 0 {
		return math.Sin(x)
	}
	return sinQ(reduce(x))
}

func Cos(x float64) float64 {
	if math.Abs(x) < trigBig {
		if y := math.Cos(x); good(x, y) {
			return y
		}
	}
	if x-x != 0 {
		return math.Cos(x)
	}
	hi, lo, n := reduce(x)
	return sinQ(hi, lo, n+1)
}

func tanKernel(x float64) float64 {
	if math.Abs(x) < 0x1p-20 {
		return x + x*x*x/3
	}
	return math.Tan(x)
}

func Tan(x float64) float64 {
	if math.Abs(x) < trigBig {
		if y := tanKernel(x); good(x, y) && math.Abs(y) < 16 {
			return y
		}
	}
	if x-x != 0 {
		return math.Tan(x)
	}
	hi, lo, n := reduce(x)
	t := tanKernel(hi)
	t += float64(lo * (1 + float64(t*t)))
	if n&1 != 0 {
		return -1 / t
	}
	return t
}

func asinHalf(x float64) float64 {
	z := (1 - x) / 2
	s := math.Sqrt(z)
	e := math.FMA(-s, s, z) / (2 * s)
	return float64(2 * (math.Asin(s) + float64(e*(1+float64(z*0.6)))))
}

func Asin(x float64) float64 {
	if a := math.Abs(x); a > 0.9 && a < 1 {
		return math.Copysign(pio2Hi-(asinHalf(a)-pio2Lo), x)
	}
	return math.Asin(x)
}

func Acos(x float64) float64 {
	if x > 0.5 && x < 1 {
		return asinHalf(x)
	}
	return math.Acos(x)
}
