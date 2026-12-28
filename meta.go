package oboro

import (
	"fmt"
	"strings"

	"github.com/corrupt952/oboro/internal/num"
)

var kindNames = [...]string{"nil", "boolean", "boolean", "number", "number", "string", "table", "function", "function", "userdata", "thread", "userdata"}

func typeName(v Value) string { return kindNames[v.kind()] }

func (L *Thread) objTypeName(v Value) string {
	if k := v.kind(); k == KTable || k == KUserdata {
		return L.argTypeName(v)
	}
	return typeName(v)
}

func (L *Thread) argTypeName(v Value) string {
	if mt := L.metaOf(v); mt != nil {
		if n := mt.getStr(L.g.mmNames[mmName]); n.isStr() {
			L.g.chargeKey(&n)
			return cStr(n.str())
		}
	}
	if v.kind() == KLight {
		return "light userdata"
	}
	return typeName(v)
}

func cStr(s string) string {
	if i := strings.IndexByte(s, 0); i >= 0 {
		return s[:i]
	}
	return s
}

func toNumber(v Value) (Value, bool) {
	if v.isNum() {
		return v, true
	}
	if v.isStr() {
		i, f, k := num.ParseNumber(v.str())
		switch k {
		case 1:
			return mkInt(i), true
		case 2:
			return mkFloat(f), true
		}
	}
	return Nil, false
}

func (L *Thread) toNumber(v Value) (Value, bool) {
	if v.isStr() && len(v.str()) >= chargeMin {
		i, f, k := num.ParseLong(v.str(), func() { L.work(0) })
		switch k {
		case 1:
			return mkInt(i), true
		case 2:
			return mkFloat(f), true
		}
		return Nil, false
	}
	return toNumber(v)
}

func (L *Thread) toInteger(v Value) (int64, bool) {
	n, ok := L.toNumber(v)
	if !ok {
		return 0, false
	}
	if n.isInt() {
		return n.int(), true
	}
	return num.FloatToInt(n.flt())
}

func toInteger(v Value) (int64, bool) {
	n, ok := toNumber(v)
	if !ok {
		return 0, false
	}
	if n.isInt() {
		return n.int(), true
	}
	return num.FloatToInt(n.flt())
}

func toFloat(v Value) float64 {
	if v.isInt() {
		return float64(v.int())
	}
	return v.flt()
}

func numStrValue(v Value) Value {
	var t [32]byte
	var b []byte
	if v.isInt() {
		b = num.AppendInt(t[:0], v.int())
	} else {
		b = num.AppendFloat(t[:0], v.flt())
	}
	s, d := newStrBuf(len(b))
	copy(d, b)
	return mkStrObj(s)
}

func numString(v Value) string {
	var b [32]byte
	if v.isInt() {
		return string(num.AppendInt(b[:0], v.int()))
	}
	return string(num.AppendFloat(b[:0], v.flt()))
}

func mtSlot(v Value) Kind {
	switch k := v.kind(); k {
	case KTrue:
		return KFalse
	case KFloat:
		return KInt
	case KGoFn:
		return KLuaFn
	default:
		return k
	}
}

func (L *Thread) metaOf(v Value) *Table {
	switch v.kind() {
	case KTable:
		return v.tab().meta
	case KUserdata:
		return v.ud().meta
	}
	return L.g.mt[mtSlot(v)]
}

func (L *Thread) tm(mt *Table, m mm) Value {
	if mt == nil || (m < 8 && mt.flags&(1<<m) != 0) {
		return Nil
	}
	var v Value
	if m == mmIndex {
		v = mt.metaIndex(L.g.mmNames[m])
	} else {
		v = mt.getStr(L.g.mmNames[m])
	}
	if v.isNil() && m < 8 {
		mt.flags |= 1 << m
	}
	return v
}

func (L *Thread) metaMethod(v Value, m mm) Value { return L.tm(L.metaOf(v), m) }

func (L *Thread) binMeta(a, b Value, m mm) Value {
	f := L.metaMethod(a, m)
	if f.isNil() {
		f = L.metaMethod(b, m)
	}
	return f
}

func (L *Thread) call1(f, a, b Value) Value {
	if f.kind() == KLuaFn {
		return L.callLua1(f, a, b)
	}
	r := L.call(f, a, b)
	if len(r) == 0 {
		return Nil
	}
	return r[0]
}

func (L *Thread) callLua1(f, a, b Value) Value {
	fi := len(L.frames) - 1
	old, ltop := L.frames[fi].top, L.top
	L.frames[fi].top = L.freeTop()
	var lc luaCall
	lc.begin(L, f)
	lc.call2(a, b)
	r := L.stack[lc.fn]
	lc.end()
	L.frames[fi].top, L.top = old, ltop
	return r
}

func isFunc(v Value) bool { k := v.kind(); return k == KLuaFn || k == KGoFn }

const maxTagLoop = 2000

func (L *Thread) index(o, k Value) Value {
	for n := 0; n < maxTagLoop; n++ {
		var h Value
		if o.isTable() {
			t := o.tab()
			L.g.chargeKey(&k)
			if v := t.get(k); !v.isNil() || t.meta == nil {
				return v
			}
			if h = L.tm(t.meta, mmIndex); h.isNil() {
				return Nil
			}
		} else if h = L.metaMethod(o, mmIndex); h.isNil() {
			L.opErrorf("attempt to index a %s value", L.objTypeName(o))
		}
		if isFunc(h) {
			return L.call1(h, o, k)
		}
		o = h
	}
	L.opErrorf("'__index' chain too long; possible loop")
	return Nil
}

func (L *Thread) setIndex(o, k, v Value) {
	for n := 0; n < maxTagLoop; n++ {
		var h Value
		if o.isTable() {
			t := o.tab()
			L.g.chargeKey(&k)
			if t.meta == nil || !t.get(k).isNil() {
				t.set(L, k, v)
				return
			}
			if h = L.tm(t.meta, mmNewIndex); h.isNil() {
				t.set(L, k, v)
				return
			}
		} else if h = L.metaMethod(o, mmNewIndex); h.isNil() {
			L.opErrorf("attempt to index a %s value", L.objTypeName(o))
		}
		if isFunc(h) {
			L.call(h, o, k, v)
			return
		}
		o = h
	}
	L.opErrorf("'__newindex' chain too long; possible loop")
}

func (L *Thread) arithNum(m mm, a, b Value) (Value, bool) {
	switch m {
	case mmBAnd, mmBOr, mmBXor, mmShl, mmShr, mmBNot:
		x, ok1 := toInteger(a)
		y, ok2 := toInteger(b)
		if !ok1 || !ok2 {
			return Nil, false
		}
		switch m {
		case mmBAnd:
			return mkInt(x & y), true
		case mmBOr:
			return mkInt(x | y), true
		case mmBXor:
			return mkInt(x ^ y), true
		case mmShl:
			return mkInt(num.Shl(x, y)), true
		case mmShr:
			return mkInt(num.Shl(x, -y)), true
		}
		return mkInt(^x), true
	}
	if a.isInt() && b.isInt() && m != mmPow && m != mmDiv {
		x, y := a.int(), b.int()
		switch m {
		case mmAdd:
			return mkInt(x + y), true
		case mmSub:
			return mkInt(x - y), true
		case mmMul:
			return mkInt(x * y), true
		case mmMod:
			if y == 0 {
				L.opErrorf("attempt to perform 'n%%0'")
			}
			return mkInt(num.IMod(x, y)), true
		case mmIDiv:
			if y == 0 {
				L.opErrorf("attempt to divide by zero")
			}
			return mkInt(num.IDiv(x, y)), true
		case mmUnm:
			return mkInt(-x), true
		}
	}
	x, y := toFloat(a), toFloat(b)
	var r float64
	switch m {
	case mmAdd:
		r = x + y
	case mmSub:
		r = x - y
	case mmMul:
		r = x * y
	case mmMod:
		r = num.FMod(x, y)
	case mmPow:
		r = num.Pow(x, y)
	case mmDiv:
		r = x / y
	case mmIDiv:
		r = num.FIDiv(x, y)
	case mmUnm:
		r = -x
	}
	return mkFloat(r), true
}

var strArithFn = func() (fns [mmCount]*goFunc) {
	for _, m := range [...]mm{mmAdd, mmSub, mmMul, mmMod, mmPow, mmDiv, mmIDiv, mmUnm} {
		fns[m] = &goFunc{hdr: hdr{KGoFn}, name: mmNameList[m]}
	}
	return
}()

func (L *Thread) plainStrArith(m mm, a, b Value) bool {
	h := L.binMeta(a, b, m)
	return h.kind() == KGoFn && h.gfn() == strArithFn[m]
}

func (L *Thread) arith(m mm, a, b Value) Value {
	bit := (m >= mmBAnd && m <= mmShr) || m == mmBNot
	if a.isNum() && b.isNum() {
		if r, ok := L.arithNum(m, a, b); ok {
			return r
		}
	} else if !bit && L.plainStrArith(m, a, b) {
		L.g.chargeStrs(a, b)
		x, ok1 := L.toNumber(a)
		y, ok2 := L.toNumber(b)
		if ok1 && ok2 {
			r, _ := L.arithNum(m, x, y)
			return r
		}
	}
	if f := L.binMeta(a, b, m); !f.isNil() {
		return L.call1(f, a, b)
	}
	if bit {
		if a.isNum() && b.isNum() {
			L.opErrorf("number has no integer representation")
		}
		if a.isNum() {
			a = b
		}
		L.opErrorf("attempt to perform bitwise operation on a %s value", L.objTypeName(a))
	}
	if a.isNum() {
		a = b
	}
	L.opErrorf("attempt to perform arithmetic on a %s value", L.objTypeName(a))
	return Nil
}

func numLess(a, b Value) bool {
	switch {
	case a.isInt() && b.isInt():
		return a.int() < b.int()
	case a.isInt():
		return num.LtIF(a.int(), b.flt())
	case b.isInt():
		return num.LtFI(a.flt(), b.int())
	}
	return a.flt() < b.flt()
}

func numLessEq(a, b Value) bool {
	switch {
	case a.isInt() && b.isInt():
		return a.int() <= b.int()
	case a.isInt():
		return num.LeIF(a.int(), b.flt())
	case b.isInt():
		return num.LeFI(a.flt(), b.int())
	}
	return a.flt() <= b.flt()
}

func (L *Thread) compareError(a, b Value) {
	x, y := L.objTypeName(a), L.objTypeName(b)
	if x == y {
		L.opErrorf("attempt to compare two %s values", x)
	}
	L.opErrorf("attempt to compare %s with %s", x, y)
}

func (L *Thread) lessThan(a, b Value) bool {
	if a.isNum() && b.isNum() {
		return numLess(a, b)
	}
	if a.isStr() && b.isStr() {
		L.g.charge(min(len(a.str()), len(b.str())))
		return strings.Compare(a.str(), b.str()) < 0
	}
	if f := L.binMeta(a, b, mmLt); !f.isNil() {
		return !L.call1(f, a, b).falsy()
	}
	L.compareError(a, b)
	return false
}

func (L *Thread) equal(a, b Value) bool {
	if rawEq(a, b) {
		return true
	}
	k := a.kind()
	if k != b.kind() || (k != KTable && k != KUserdata) {
		return false
	}
	if f := L.binMeta(a, b, mmEq); !f.isNil() {
		return !L.call1(f, a, b).falsy()
	}
	return false
}

func (L *Thread) length(v Value) Value {
	switch v.kind() {
	case KString:
		return mkInt(int64(len(v.str())))
	case KTable:
		t := v.tab()
		if f := L.tm(t.meta, mmLen); !f.isNil() {
			return L.call1(f, v, v)
		}
		return mkInt(t.length())
	}
	if f := L.metaMethod(v, mmLen); !f.isNil() {
		return L.call1(f, v, v)
	}
	L.opErrorf("attempt to get length of a %s value", L.objTypeName(v))
	return Nil
}

func concatible(v Value) bool { return v.isStr() || v.isNum() }

func (L *Thread) callToString(f, v Value) (r Value) {
	if f.kind() == KLuaFn && !f.lfn().p.IsVararg {
		r = L.callLua1(f, v, Nil)
	} else if rs := L.call(f, v); len(rs) > 0 {
		r = rs[0]
	}
	if !r.isStr() && !r.isNum() {
		L.errorf("'__tostring' must return a string")
	}
	return r
}

func (L *Thread) tostring(v Value) string {
	k := v.kind()
	if mt := L.metaOf(v); mt != nil {
		if f := L.tm(mt, mmToString); !f.isNil() {
			r := L.callToString(f, v)
			if r.isNum() {
				return numString(r)
			}
			return r.str()
		}
		if n := L.tm(mt, mmName); n.isStr() && k > KString {
			L.g.chargeKey(&n)
			return fmt.Sprintf("%s: %p", cStr(n.str()), v.p)
		}
	}
	switch k {
	case KNil:
		return "nil"
	case KFalse:
		return "false"
	case KTrue:
		return "true"
	case KInt, KFloat:
		return numString(v)
	case KString:
		return v.str()
	}
	return fmt.Sprintf("%s: %p", typeName(v), v.p)
}

func (L *Thread) opErrorf(format string, a ...any) {
	if L.frames[len(L.frames)-1].cl != nil {
		L.errorf(format, a...)
	}
	L.throw(mkStr(fmt.Sprintf(format, a...)))
}
