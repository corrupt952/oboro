package oboro

import (
	"math"

	"github.com/corrupt952/oboro/internal/num"
)

func fastNum(v *Value) (float64, bool) {
	if v.isFloat() {
		return v.flt(), true
	}
	return float64(int64(v.n)), v.isInt()
}

func fastMath1(f func(float64) float64) fastFn {
	return func(r *Value, n int32) bool {
		if n < 1 {
			return false
		}
		x, ok := fastNum(fastArg(r, 1))
		if !ok {
			return false
		}
		y := f(x)
		if y != y {
			return false
		}
		putF(r, y)
		return true
	}
}

func fastSqrt(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	x, ok := fastNum(fastArg(r, 1))
	if !ok || !(x >= 0) {
		return false
	}
	putF(r, math.Sqrt(x))
	return true
}

func fastLog(r *Value, n int32) bool {
	if n != 1 {
		return false
	}
	x, ok := fastNum(fastArg(r, 1))
	if !ok || !(x >= 0x1p-1022) {
		return false
	}
	putF(r, num.Log(x))
	return true
}

func fastAbs(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	v := fastArg(r, 1)
	if v.isFloat() {
		putF(r, math.Abs(v.flt()))
		return true
	}
	if v.isInt() {
		i := int64(v.n)
		if i < 0 {
			i = -i
		}
		putI(r, i)
		return true
	}
	return false
}

func fastFloor(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	v := fastArg(r, 1)
	if v.isInt() {
		putI(r, int64(v.n))
		return true
	}
	if !v.isFloat() {
		return false
	}
	x := v.flt()
	i := int64(x)
	if !(x >= -1<<62 && x <= 1<<62) {
		return false
	}
	if float64(i) > x {
		i--
	}
	putI(r, i)
	return true
}

func fastCeil(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	v := fastArg(r, 1)
	if v.isInt() {
		putI(r, int64(v.n))
		return true
	}
	if !v.isFloat() {
		return false
	}
	x := v.flt()
	i := int64(x)
	if !(x >= -1<<62 && x <= 1<<62) {
		return false
	}
	if float64(i) < x {
		i++
	}
	putI(r, i)
	return true
}

func fastFmod(r *Value, n int32) bool {
	if n < 2 {
		return false
	}
	a, b := fastArg(r, 1), fastArg(r, 2)
	if a.isInt() && b.isInt() {
		if int64(b.n) <= 0 {
			return false
		}
		putI(r, int64(a.n)%int64(b.n))
		return true
	}
	x, ok1 := fastNum(a)
	y, ok2 := fastNum(b)
	if !ok1 || !ok2 {
		return false
	}
	if x = num.Fmod(x, y); x != x {
		return false
	}
	putF(r, x)
	return true
}

func fastMinMax(isMax bool) fastFn {
	return func(r *Value, n int32) bool {
		if n < 1 {
			return false
		}
		v := fastArg(r, 1)
		if v.isFloat() {
			best := v.flt()
			for i := int32(2); i <= n; i++ {
				w := fastArg(r, i)
				if !w.isFloat() {
					if !w.isInt() {
						return false
					}
					return fastMinMaxMixed(r, n, i, mkFloat(best), isMax)
				}
				if x := w.flt(); isMax && best < x || !isMax && x < best {
					best = x
				}
			}
			putF(r, best)
			return true
		}
		if !v.isInt() {
			return false
		}
		best := int64(v.n)
		for i := int32(2); i <= n; i++ {
			w := fastArg(r, i)
			if !w.isInt() {
				if !w.isFloat() {
					return false
				}
				return fastMinMaxMixed(r, n, i, mkInt(best), isMax)
			}
			if x := int64(w.n); isMax && best < x || !isMax && x < best {
				best = x
			}
		}
		putI(r, best)
		return true
	}
}

func fastMinMaxMixed(r *Value, n, from int32, best Value, isMax bool) bool {
	for i := from; i <= n; i++ {
		w := fastArg(r, i)
		if !w.isInt() && !w.isFloat() {
			return false
		}
		if isMax && numLess(best, *w) || !isMax && numLess(*w, best) {
			best = *w
		}
	}
	*r = best
	return true
}

func fastToInteger(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	v := fastArg(r, 1)
	if v.isInt() {
		putI(r, int64(v.n))
		return true
	}
	if !v.isFloat() {
		return false
	}
	if i, ok := num.FloatToInt(v.flt()); ok {
		putI(r, i)
	} else {
		*r = Value{}
	}
	return true
}

type fastEntry struct {
	name string
	fn   fastFn
}

func (L *Thread) setFast(t *Table, fs []fastEntry) {
	for i := range fs {
		t.getStr(L.g.intern(fs[i].name)).gfn().fast = fs[i].fn
	}
}

func openMathFast(L *Thread, t *Table) {
	openMathMulti(L, t)
	L.setFast(t, []fastEntry{
		{"abs", fastAbs}, {"floor", fastFloor}, {"ceil", fastCeil}, {"fmod", fastFmod},
		{"max", fastMinMax(true)}, {"min", fastMinMax(false)},
		{"tointeger", fastToInteger}, {"sqrt", fastSqrt}, {"log", fastLog},
		{"sin", fastMath1(num.Sin)}, {"cos", fastMath1(num.Cos)}, {"tan", fastMath1(num.Tan)},
		{"asin", fastMath1(num.Asin)}, {"acos", fastMath1(num.Acos)}, {"exp", fastMath1(num.Exp)},
	})
}

func (r *rng) fastRandom(ret *Value, n int32) bool {
	if n == 0 {
		putF(ret, float64(r.next()>>11)*(1.0/(1<<53)))
		return true
	}
	low, up := int64(1), fastArg(ret, n)
	if n > 2 || !up.isInt() {
		return false
	}
	if n == 2 {
		a := fastArg(ret, 1)
		if !a.isInt() {
			return false
		}
		low = int64(a.n)
	}
	hi := int64(up.n)
	if low > hi {
		return false
	}
	putI(ret, int64(r.project(r.next(), uint64(hi)-uint64(low))+uint64(low)))
	return true
}
