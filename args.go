package oboro

import (
	"fmt"

	"github.com/corrupt952/oboro/internal/num"
)

func (L *Thread) checkAny(i int) Value {
	if i > L.nargs() {
		L.argError(i, "value expected")
	}
	return L.arg(i)
}

func (L *Thread) checkGoInt(i int) int {
	x := L.checkInt(i)
	if int64(int(x)) != x {
		L.argError(i, fmt.Sprintf("%d is out of range for int", x))
	}
	return int(x)
}

func (L *Thread) checkInt(i int) int64 {
	v := L.arg(i)
	if v.isInt() {
		return v.int()
	}
	L.g.chargeKey(&v)
	n, ok := L.toNumber(v)
	if !ok {
		L.typeError(i, "number")
	}
	if n.isInt() {
		return n.int()
	}
	x, ok := num.FloatToInt(n.flt())
	if !ok {
		L.argError(i, "number has no integer representation")
	}
	return x
}

func (L *Thread) checkNum(i int) float64 {
	v := L.arg(i)
	L.g.chargeKey(&v)
	n, ok := L.toNumber(v)
	if !ok {
		L.typeError(i, "number")
	}
	return toFloat(n)
}

func (L *Thread) checkStr(i int) string {
	v := L.arg(i)
	if v.isStr() {
		return v.str()
	}
	if !v.isNum() {
		L.typeError(i, "string")
	}
	return numString(v)
}

func (L *Thread) checkTable(i int) *Table {
	v := L.arg(i)
	if !v.isTable() {
		L.typeError(i, "table")
	}
	return v.tab()
}

func (L *Thread) optInt(i int, d int64) int64 {
	if L.arg(i).isNil() {
		return d
	}
	return L.checkInt(i)
}

func (L *Thread) optNum(i int, d float64) float64 {
	if L.arg(i).isNil() {
		return d
	}
	return L.checkNum(i)
}

func (L *Thread) optStr(i int, d string) string {
	if L.arg(i).isNil() {
		return d
	}
	return L.checkStr(i)
}

func (L *Thread) pushInt(i int64)     { L.push(mkInt(i)) }
func (L *Thread) pushFloat(f float64) { L.push(mkFloat(f)) }
func (L *Thread) pushBool(b bool)     { L.push(mkBool(b)) }
func (L *Thread) pushNil()            { L.push(Nil) }

func (L *Thread) pushStr(s string) {
	L.g.charge(len(s))
	L.g.noteAlloc(int64(len(s)) + 32)
	L.push(mkStr(s))
}

func (L *Thread) newMeta(tname string) *Table {
	k := L.g.intern(tname)
	if m := L.g.registry.getStr(k); m.isTable() {
		return m.tab()
	}
	t := newTable(0, 4)
	t.setStr(L, L.g.mmNames[mmName], mkStrObj(k))
	L.g.registry.setStr(L, k, mkTable(t))
	return t
}
