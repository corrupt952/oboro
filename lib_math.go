package oboro

import (
	"math"
	"math/bits"
	"math/rand/v2"
	"time"

	"github.com/corrupt952/oboro/internal/num"
)

type rng struct{ s [4]uint64 }

func (r *rng) next() uint64 {
	s := &r.s
	s0, s1 := s[0], s[1]
	s2, s3 := s[2]^s0, s[3]^s1
	res := bits.RotateLeft64(s1*5, 7) * 9
	s[1], s[0] = s1^s2, s0^s3
	s[2] = s2 ^ (s1 << 17)
	s[3] = bits.RotateLeft64(s3, 45)
	return res
}

func (r *rng) seed(a, b uint64) {
	r.s = [4]uint64{a, 0xff, b, 0}
	for i := 0; i < 16; i++ {
		r.next()
	}
}

func (r *rng) project(ran, n uint64) uint64 {
	lim := n
	lim |= lim >> 1
	lim |= lim >> 2
	lim |= lim >> 4
	lim |= lim >> 8
	lim |= lim >> 16
	lim |= lim >> 32
	if lim == n {
		return ran & n
	}
	if (ran & lim) <= n {
		return ran & lim
	}
	for {
		ran = r.next()
		if ran&lim <= n {
			return ran & lim
		}
	}
}

func pushIntOrFloat(L *Thread, f float64) {
	if i, ok := num.FloatToInt(f); ok {
		L.pushInt(i)
	} else {
		L.pushFloat(f)
	}
}

func mathFn1(f func(float64) float64) GoFn {
	return func(L *Thread) int {
		x := L.checkNum(1)
		L.pushFloat(nanLike(f(x), x, x))
		return 1
	}
}

func nanLike(r, x, y float64) float64 {
	switch {
	case r == r:
		return r
	case x != x:
		return x
	case y != y:
		return y
	}
	return num.Invalid()
}

// arcFn is for asin and acos, whose NaN is positive outside [-1, 1].
func arcFn(f func(float64) float64) GoFn {
	return func(L *Thread) int {
		x := L.checkNum(1)
		if x == x {
			x = f(x)
		}
		L.pushFloat(x)
		return 1
	}
}

func mathMinMax(L *Thread, isMax bool) int {
	n := L.nargs()
	if n < 1 {
		L.argError(1, "value expected")
	}
	best := L.arg(1)
	for i := 2; i <= n; i++ {
		if i&(workEvery-1) == 0 {
			L.work(0)
		}
		v := L.arg(i)
		if isMax && L.lessThan(best, v) || !isMax && L.lessThan(v, best) {
			best = v
		}
	}
	L.push(best)
	return 1
}

func openMath(L *Thread) {
	t := copyLib(shared().math)
	openRandom(L, t)
	L.setGlobal("math", mkTable(t))
}

func mathLib(L *Thread) *Table {
	t := L.newLib([]libFn{
		{"abs", func(L *Thread) int {
			if v := L.arg(1); v.isInt() {
				i := v.int()
				if i < 0 {
					i = -i
				}
				L.pushInt(i)
			} else {
				L.pushFloat(math.Abs(L.checkNum(1)))
			}
			return 1
		}},
		{"ceil", func(L *Thread) int {
			if v := L.arg(1); v.isInt() {
				L.push(v)
			} else {
				pushIntOrFloat(L, math.Ceil(L.checkNum(1)))
			}
			return 1
		}},
		{"floor", func(L *Thread) int {
			if v := L.arg(1); v.isInt() {
				L.push(v)
			} else {
				pushIntOrFloat(L, math.Floor(L.checkNum(1)))
			}
			return 1
		}},
		{"fmod", func(L *Thread) int {
			a, b := L.arg(1), L.arg(2)
			if a.isInt() && b.isInt() {
				x, d := a.int(), b.int()
				if d == 0 {
					L.argError(2, "zero")
				}
				if d == -1 {
					L.pushInt(0)
				} else {
					L.pushInt(x % d)
				}
				return 1
			}
			x := L.checkNum(1)
			y := L.checkNum(2)
			L.pushFloat(nanLike(num.Fmod(x, y), x, y))
			return 1
		}},
		{"modf", func(L *Thread) int {
			if v := L.arg(1); v.isInt() {
				L.push(v)
				L.pushFloat(0)
				return 2
			}
			x := L.checkNum(1)
			ip := math.Trunc(x)
			pushIntOrFloat(L, ip)
			if x == ip {
				L.pushFloat(0)
			} else {
				L.pushFloat(x - ip)
			}
			return 2
		}},
		{"sqrt", mathFn1(math.Sqrt)},
		{"sin", mathFn1(num.Sin)},
		{"cos", mathFn1(num.Cos)},
		{"tan", mathFn1(num.Tan)},
		{"asin", arcFn(num.Asin)},
		{"acos", arcFn(num.Acos)},
		{"exp", mathFn1(num.Exp)},
		{"deg", mathFn1(func(x float64) float64 { return x * (180 / math.Pi) })},
		{"rad", mathFn1(func(x float64) float64 { return x * (math.Pi / 180) })},
		{"atan", func(L *Thread) int {
			y := L.checkNum(1)
			x := L.optNum(2, 1)
			r := math.Atan2(y, x)
			if r != r {
				r = nanLike(r, x, y)
			}
			L.pushFloat(r)
			return 1
		}},
		{"log", func(L *Thread) int {
			x := L.checkNum(1)
			base := 1.0
			var res float64
			if L.arg(2).isNil() {
				res = num.Log(x)
			} else {
				base = L.checkNum(2)
				switch base {
				case 2:
					res = num.Log2(x)
				case 10:
					if res = math.Log10(x); x > 0 && x < 0x1p-1022 {
						res = num.Log(x) / math.Ln10
					} else if res != res && x == x {
						L.pushFloat(math.Copysign(res, 1))
						return 1
					}
				default:
					lx := num.Log(x)
					res = lx / num.Log(base)
					if x < 0 {
						res = nanLike(lx, lx, lx)
						base = 0
					}
				}
			}
			L.pushFloat(nanLike(res, x, base))
			return 1
		}},
		{"max", func(L *Thread) int { return mathMinMax(L, true) }},
		{"min", func(L *Thread) int { return mathMinMax(L, false) }},
		{"tointeger", func(L *Thread) int {
			v := L.checkAny(1)
			L.g.chargeKey(&v)
			if i, ok := L.toInteger(v); ok {
				L.pushInt(i)
			} else {
				L.pushNil()
			}
			return 1
		}},
		{"type", func(L *Thread) int {
			switch v := L.checkAny(1); {
			case v.isInt():
				L.pushStr("integer")
			case v.isFloat():
				L.pushStr("float")
			default:
				L.pushNil()
			}
			return 1
		}},
		{"ult", func(L *Thread) int {
			a := L.checkInt(1)
			L.pushBool(uint64(a) < uint64(L.checkInt(2)))
			return 1
		}},
	})
	openMathFast(L, t)
	t.setStr(L, L.g.intern("pi"), mkFloat(math.Pi))
	t.setStr(L, L.g.intern("huge"), mkFloat(math.Inf(1)))
	t.setStr(L, L.g.intern("maxinteger"), mkInt(math.MaxInt64))
	t.setStr(L, L.g.intern("mininteger"), mkInt(math.MinInt64))
	openRandom(L, t)
	return t
}

func openRandom(L *Thread, t *Table) {
	r := &rng{}
	r.seed(uint64(time.Now().UnixNano()), rand.Uint64())
	L.setFns(t, []libFn{
		{"random", func(L *Thread) int {
			rv := r.next()
			var low, up int64
			switch L.nargs() {
			case 0:
				L.pushFloat(float64(rv>>11) * (1.0 / (1 << 53)))
				return 1
			case 1:
				low, up = 1, L.checkInt(1)
				if up == 0 {
					L.pushInt(int64(rv))
					return 1
				}
			case 2:
				low, up = L.checkInt(1), L.checkInt(2)
			default:
				L.errorf("wrong number of arguments")
			}
			if low > up {
				L.argError(1, "interval is empty")
			}
			L.pushInt(int64(r.project(rv, uint64(up)-uint64(low)) + uint64(low)))
			return 1
		}},
		{"randomseed", func(L *Thread) int {
			var a, b uint64
			if L.nargs() == 0 {
				a, b = uint64(time.Now().UnixNano()), r.next()
			} else {
				a = uint64(L.checkInt(1))
				b = uint64(L.optInt(2, 0))
			}
			r.seed(a, b)
			L.pushInt(int64(a))
			L.pushInt(int64(b))
			return 2
		}},
	})
	t.getStr(L.g.intern("random")).gfn().fast = r.fastRandom
}
