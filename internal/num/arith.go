package num

import "math"

func FloatToInt(f float64) (int64, bool) {
	if f >= -two63 && f < two63 {
		i := int64(f)
		return i, float64(i) == f
	}
	return 0, false
}

func IDiv(a, b int64) int64 {
	q := a / b
	if (a^b) < 0 && q*b != a {
		q--
	}
	return q
}

func IMod(a, b int64) int64 {
	m := a % b
	if m != 0 && (m^b) < 0 {
		m += b
	}
	return m
}

func Fmod(a, b float64) float64 {
	x, y := math.Abs(a), math.Abs(b)
	if x < y {
		return a
	}
	q := x / y
	if !(q < 1<<53) {
		return math.Mod(a, b)
	}
	r := math.FMA(-float64(int64(q)), y, x)
	if r < 0 {
		r += y
	}
	return math.Copysign(r, a)
}

func FMod(a, b float64) float64 {
	m := Fmod(a, b)
	if m > 0 && b < 0 || m < 0 && b > 0 {
		m += b
	} else if m != m {
		switch {
		case a != a:
			return a
		case b != b:
			return b
		}
		return Invalid()
	}
	return m
}

func FIDiv(a, b float64) float64 { return math.Floor(a / b) }

func Shl(a, b int64) int64 {
	if b >= 0 {
		return a << uint64(b)
	}
	return int64(uint64(a) >> uint64(-b))
}

func exact(i int64) bool { return uint64(i+two53) <= uint64(2*two53) }

func LtIF(i int64, f float64) bool {
	if exact(i) {
		return float64(i) < f
	}
	if f >= two63 {
		return true
	}
	return f > -two63 && i < int64(math.Ceil(f))
}

func LeIF(i int64, f float64) bool {
	if exact(i) {
		return float64(i) <= f
	}
	if f >= two63 {
		return true
	}
	return f >= -two63 && i <= int64(math.Floor(f))
}

func LtFI(f float64, i int64) bool {
	if exact(i) {
		return f < float64(i)
	}
	if f < -two63 {
		return true
	}
	return f < two63 && int64(math.Floor(f)) < i
}

func LeFI(f float64, i int64) bool {
	if exact(i) {
		return f <= float64(i)
	}
	if f < -two63 {
		return true
	}
	return f < two63 && int64(math.Ceil(f)) <= i
}
