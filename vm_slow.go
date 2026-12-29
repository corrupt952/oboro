package oboro

import (
	"strings"
	"unsafe"

	"github.com/corrupt952/oboro/internal/num"
)

// hSkip marks already-concatenated slots during retry; never visible to Lua.
var hSkip = hdr{KLight}

func (v Value) isSkip() bool { return v.p == unsafe.Pointer(&hSkip) }

const iterBad = ^uint32(0)

func (t *Table) getStrHint(s *strObj) (Value, uint32) {
	if j := t.findStrNode(s); j >= 0 {
		return *t.valAt(j), uint32(j)
	}
	return Value{}, iterBad
}

func (t *Table) getStrFrom(s *strObj, d uint32) (Value, uint32) {
	if t.lnode&lnShape != 0 {
		if keys := t.shape().keys; d < uint32(len(keys)) && keys[d] == s {
			return *t.slotAt(d), d
		}
	}
	if j := t.findStrNode(s); j >= 0 {
		return *t.valAt(j), uint32(j)
	}
	return Value{}, iterBad
}

func (t *Table) nodeStr(s *strObj) (*Value, uint32) {
	if j := t.findStrNode(s); j >= 0 {
		return t.valAt(j), uint32(j)
	}
	return nil, 0
}

func (t *Table) iterNext(g *State, k Value) (nk, nv Value, ok bool) {
	i, j := 0, uint32(0)
	if k.p != nil {
		if k.p == unsafe.Pointer(&hInt) && k.n-1 < uint64(len(t.arr)) {
			i = int(k.n)
		} else {
			i = len(t.arr)
			if t.node == nil {
				if !t.isShaped() || !k.isStr() {
					return Value{}, Value{}, false
				}
				if keys := t.shape().keys; t.idx < uint32(len(keys)) && keys[t.idx] == k.strObj() {
					j = t.idx + 1
				}
			} else if t.idx <= t.mask {
				if n := nodeAt(t.node, t.idx); n.key == k {
					j = t.idx + 1
				}
			}
			if j == 0 {
				f := t.find(k)
				if f < 0 {
					return Value{}, Value{}, false
				}
				j = uint32(f) + 1
			}
		}
	}
	if i < len(t.arr) {
		if v := t.arr[i]; v.p != nil {
			return mkInt(int64(i) + 1), v, true
		}
		from := i
		for i++; i < len(t.arr) && t.arr[i].p == nil; i++ {
		}
		g.chargeVals(int64(i - from))
		if i < len(t.arr) {
			return mkInt(int64(i) + 1), t.arr[i], true
		}
	}
	if t.node != nil && j <= t.mask {
		if n := nodeAt(t.node, j); n.val.p != nil {
			t.idx = j
			return n.key, n.val, true
		}
		from := j
		for j++; j <= t.mask && nodeAt(t.node, j).val.p == nil; j++ {
		}
		g.chargeVals(int64(j - from))
		if j <= t.mask {
			n := nodeAt(t.node, j)
			t.idx = j
			return n.key, n.val, true
		}
	} else if t.isShaped() {
		if x := t.nextSlot(int32(j)); x >= 0 {
			t.idx = uint32(x)
			return mkStrObj(t.shape().keys[x]), *t.slotAt(uint32(x)), true
		}
	}
	return Value{}, Value{}, true
}

func (L *Thread) strIndex() *Table {
	if mt := L.g.mt[KString]; mt != nil {
		if h := mt.metaIndex(L.g.mmNames[mmIndex]); h.isTable() {
			return h.tab()
		}
	}
	return nil
}

func (L *Thread) curFrame() *frame { return &L.frames[len(L.frames)-1] }

func constInt(i uint32) Value { return mkInt(int64(i)) }

func (L *Thread) slowGet(i instr) {
	f := L.curFrame()
	R := L.stack[f.base:]
	K := f.cl.p.K
	var o, key Value
	switch i.op() {
	case opGetGlobal:
		o, key = *f.cl.up(i.b()).v, K[i.c()]
	case opGetIndex:
		o, key = R[i.b()], R[i.c()]
	case opGetInt:
		o, key = R[i.b()], constInt(i.c())
	default:
		o, key = R[i.b()], K[i.c()]
	}
	if i.op() == opSelf {
		R[i.a()+1] = o
	}
	first := o
	for n := 0; n < maxTagLoop; n++ {
		var h Value
		if o.isTable() {
			t := o.tab()
			L.g.chargeKey(&key)
			if v := t.get(key); v.p != nil {
				R[i.a()] = v
				return
			}
			if h = L.tm(t.meta, mmIndex); h.p == nil {
				R[i.a()] = Value{}
				return
			}
		} else if h = L.metaMethod(o, mmIndex); h.p == nil {
			desc := ""
			if n == 0 {
				if i.op() == opGetGlobal {
					desc = upDesc(f.cl.p, i.b())
				} else if o == first {
					desc = L.regDesc(f, i.b())
				}
			}
			L.vmFail("attempt to index a " + L.objTypeName(o) + " value" + desc)
			return
		}
		if isFunc(h) {
			L.callMetaRet(contStore, f.base+int32(i.a()), false, h, o, key, Value{}, 2)
			return
		}
		o = h
	}
	L.vmFail("'__index' chain too long; possible loop")
}

// pushMeta requires f.pc to be saved and a, b, c not to alias the destination slots.
func (L *Thread) pushMeta(f *frame, cl *closure, cont contKind, dst int32, want bool, a, b, c *Value) bool {
	p := cl.p
	fn := f.base + int32(f.cl.p.MaxStack)
	nf := len(L.frames)
	if p.IsVararg || L.trace || L.g.budget <= 0 || nf >= cap(L.frames) || nf >= frameLimit || L.nGo+L.nC >= cLimit ||
		int(fn)+1+max(int(p.MaxStack), 3)+stackSlack > len(L.stack) {
		return false
	}
	L.g.budget--
	st := unsafe.Pointer(&L.stack[fn])
	at(st, 0).p, at(st, 0).n = unsafe.Pointer(cl), 0
	cp(at(st, 1), a)
	cp(at(st, 2), b)
	cp(at(st, 3), c)
	for n, np := int32(3), int32(p.NumParams); n < np; n++ {
		*at(st, uint32(n)+1) = Value{}
	}
	L.nC++
	L.frames = L.frames[:nf+1]
	nw := (*frame)(unsafe.Add(unsafe.Pointer(f), frameSize))
	if nw.cl != cl {
		nw.cl = cl
	}
	if nw.gf != nil {
		nw.gf = nil
	}
	nw.pc = 0
	nw.base = fn + 1
	nw.fn = fn
	nw.top = fn + 1 + int32(p.MaxStack)
	nw.nret = 1
	nw.cont = cont
	nw.want = want
	nw.prot = 0
	nw.entry = false
	nw.hasTBC = false
	nw.tail = false
	nw.nva = 0
	nw.dst = dst
	return true
}

func (L *Thread) callMeta2(f *frame, cont contKind, dst int32, want bool, h Value, a, b *Value) {
	if (*hdr)(h.p).kind != KLuaFn || !L.push2(f, h.lfn(), cont, dst, want, a, b) {
		L.callMetaRet(cont, dst, want, h, *a, *b, Value{}, 2)
	}
}

const (
	missSlow = iota
	missDone
	missPush
)

func (L *Thread) indexMiss(f *frame, t *Table, k *Value, a uint32) int {
	for n := 0; n < 100; n++ {
		mt := t.meta
		var h Value
		if mt != nil && mt.flags&(1<<mmIndex) == 0 {
			if h = mt.metaIndex(L.g.mmNames[mmIndex]); h.p == nil {
				mt.flags |= 1 << mmIndex
			}
		}
		if h.p == nil {
			L.stack[f.base+int32(a)] = Value{}
			return missDone
		}
		switch (*hdr)(h.p).kind {
		case KLuaFn:
			self := mkTable(t)
			if L.push2(f, (*closure)(h.p), contStore, f.base+int32(a), false, &self, k) {
				return missPush
			}
			return missSlow
		case KTable:
			t = (*Table)(h.p)
			var v Value
			if k.p != nil && (*hdr)(k.p).kind == KString {
				L.g.charge(len((*strObj)(k.p).s))
				v = t.getStr((*strObj)(k.p))
			} else {
				v = t.get(*k)
			}
			if v.p != nil {
				cp(&L.stack[f.base+int32(a)], &v)
				return missDone
			}
		default:
			return missSlow
		}
	}
	return missSlow
}

func (L *Thread) newIndexMiss(f *frame, t *Table, k, v *Value) bool {
	h := L.tm(t.meta, mmNewIndex)
	if h.p == nil || (*hdr)(h.p).kind != KLuaFn {
		return false
	}
	self := mkTable(t)
	return L.pushMeta(f, (*closure)(h.p), contDrop, 0, false, &self, k, v)
}

func (L *Thread) slowSet(i instr) {
	f := L.curFrame()
	R := L.stack[f.base:]
	K := f.cl.p.K
	var o, key, v Value
	switch i.op() {
	case opSetGlobal:
		o, key, v = *f.cl.up(i.b()).v, K[i.c()], R[i.a()]
	case opSetGlobalK:
		o, key, v = *f.cl.up(i.b()).v, K[i.c()], K[i.a()]
	case opSetField:
		o, key, v = R[i.a()], K[i.b()], R[i.c()]
	case opSetFieldK:
		o, key, v = R[i.a()], K[i.b()], K[i.c()]
	case opSetIndex:
		o, key, v = R[i.a()], R[i.b()], R[i.c()]
	case opSetIndexK:
		o, key, v = R[i.a()], R[i.b()], K[i.c()]
	case opSetInt:
		o, key, v = R[i.a()], constInt(i.b()), R[i.c()]
	}
	for n := 0; n < maxTagLoop; n++ {
		var h Value
		if o.isTable() {
			t := o.tab()
			if t.meta != nil {
				L.g.chargeKey(&key)
				if h = L.tm(t.meta, mmNewIndex); h.p != nil && t.get(key).p != nil {
					h = Value{}
				}
			}
			if h.p == nil {
				if key.p == nil {
					L.vmFail("table index is nil")
					return
				}
				if key.isFloat() && key.flt() != key.flt() {
					L.vmFail("table index is NaN")
					return
				}
				t.set(L, key, v)
				return
			}
		} else if h = L.metaMethod(o, mmNewIndex); h.p == nil {
			desc := ""
			if n == 0 {
				if i.op() == opSetGlobal || i.op() == opSetGlobalK {
					desc = upDesc(f.cl.p, i.b())
				} else {
					desc = L.regDesc(f, i.a())
				}
			}
			L.vmFail("attempt to index a " + L.objTypeName(o) + " value" + desc)
			return
		}
		if isFunc(h) {
			L.callMetaRet(contDrop, 0, false, h, o, key, v, 3)
			return
		}
		o = h
	}
	L.vmFail("'__newindex' chain too long; possible loop")
}

func (L *Thread) slowLen(i instr) {
	f := L.curFrame()
	o := L.stack[f.base+int32(i.b())]
	h := L.metaMethod(o, mmLen)
	switch {
	case o.isStr():
		L.stack[f.base+int32(i.a())] = mkInt(int64(len(o.str())))
	case h.p != nil:
		L.callMeta2(f, contStore, f.base+int32(i.a()), false, h, &o, &o)
	case o.isTable():
		L.stack[f.base+int32(i.a())] = mkInt(o.tab().length())
	default:
		L.vmFail("attempt to get length of a " + L.objTypeName(o) + " value" + L.regDesc(f, i.b()))
		return
	}
}

var opMM = [12]mm{mmAdd, mmSub, mmMul, mmDiv, mmMod, mmPow, mmIDiv, mmBAnd, mmBOr, mmBXor, mmShl, mmShr}

func (L *Thread) slowArith(i instr) {
	f := L.curFrame()
	R := L.stack[f.base:]
	K := f.cl.p.K
	var m mm
	var a, b Value
	ar, br := int(i.b()), int(i.c())
	switch op := i.op(); {
	case op >= opAdd && op <= opShr:
		m, a, b = opMM[op-opAdd], R[ar], R[br]
	case op >= opAddK && op <= opShrK:
		m, a, b = opMM[op-opAddK], R[ar], K[br]
		br = -1
	case op == opKArith:
		m, a, b = mm(i.d()), K[ar], R[br]
		ar = -1
	case op == opUnm:
		m, a, b, br = mmUnm, R[ar], R[ar], ar
	default:
		m, a, b, br = mmBNot, R[ar], R[ar], ar
	}
	bit := (m >= mmBAnd && m <= mmShr) || m == mmBNot
	dst := f.base + int32(i.a())
	if a.isTable() || b.isTable() {
		if h := L.binMeta(a, b, m); h.p != nil {
			L.callMeta2(f, contStore, dst, false, h, &a, &b)
			return
		}
	}
	L.g.chargeStrs(a, b)
	x, ok1 := L.toNumber(a)
	y, ok2 := L.toNumber(b)
	nums := a.isNum() && b.isNum()
	// Match PUC-Rio by invoking string's metamethod on integer division/modulo by zero from strings.
	zero := (m == mmMod || m == mmIDiv) && ok1 && ok2 && x.isInt() && y.isInt() && y.n == 0
	if ok1 && ok2 && (nums || !bit && !zero && L.plainStrArith(m, a, b)) {
		if zero {
			msg := "attempt to divide by zero"
			if m == mmMod {
				msg = "attempt to perform 'n%0'"
			}
			L.vmFail(msg)
			return
		}
		if r, ok := L.arithNum(m, x, y); ok {
			L.stack[dst] = r
			return
		}
	}
	if h := L.binMeta(a, b, m); h.p != nil {
		L.callMeta2(f, contStore, dst, false, h, &a, &b)
		return
	}
	desc := func(r int) string {
		if r < 0 {
			return ""
		}
		return L.regDesc(f, uint32(r))
	}
	if bit && a.isNum() && b.isNum() {
		if _, ok := toInteger(a); ok {
			ar = br
		}
		L.vmFail("number" + desc(ar) + " has no integer representation")
		return
	}
	if a.isNum() {
		a, ar = b, br
	}
	what := "perform arithmetic on"
	if bit {
		what = "perform bitwise operation on"
	}
	L.vmFail("attempt to " + what + " a " + L.objTypeName(a) + " value" + desc(ar))
}

func (L *Thread) slowCmp(i instr) {
	f := L.curFrame()
	a := L.stack[f.base+int32(i.a())]
	var b Value
	var want bool
	op := i.op()
	if op >= opEqKJ {
		b, want = f.cl.p.K[i.b()&0x7fff], i.b()>>15 != 0
	} else {
		b, want = L.stack[f.base+int32(i.b()&0xff)], i.b()>>8 != 0
	}
	var r bool
	m := mmLt
	switch op {
	case opEqJ, opEqKJ:
		r = rawEq(a, b)
		if a.isStr() && b.isStr() && len(a.str()) == len(b.str()) {
			L.g.charge(len(a.str()))
		}
		if !r && a.kind() == b.kind() && (a.isTable() || a.kind() == KUserdata) {
			if h := L.binMeta(a, b, mmEq); h.p != nil {
				L.callMeta2(f, contCond, 0, want, h, &a, &b)
				return
			}
		}
		if r == want {
			f.pc += i.sj()
		}
		return
	case opLeJ, opLeKJ:
		m = mmLe
	case opGtKJ:
		a, b = b, a
	case opGeKJ:
		a, b = b, a
		m = mmLe
	}
	switch {
	case a.isNum() && b.isNum():
		if m == mmLt {
			r = numLess(a, b)
		} else {
			r = numLessEq(a, b)
		}
	case a.isStr() && b.isStr():
		L.g.charge(min(len(a.str()), len(b.str())))
		if m == mmLt {
			r = a.str() < b.str()
		} else {
			r = a.str() <= b.str()
		}
	default:
		if h := L.binMeta(a, b, m); h.p != nil {
			L.callMeta2(f, contCond, 0, want, h, &a, &b)
			return
		}
		x, y := L.objTypeName(a), L.objTypeName(b)
		if x == y {
			L.vmFail("attempt to compare two " + x + " values")
			return
		}
		L.vmFail("attempt to compare " + x + " with " + y)
		return
	}
	if r == want {
		f.pc += i.sj()
	}
}

func concatShort(R []Value) *strObj {
	total := 0
	for j := range R {
		v := &R[j]
		if v.p == unsafe.Pointer(&hInt) {
			total += tabIntLen(int64(v.n))
		} else if v.p != nil && (*hdr)(v.p).kind == KString {
			total += len((*strObj)(v.p).s)
		} else {
			return nil
		}
		if total > strInline {
			return nil
		}
	}
	if total == 0 {
		return nil
	}
	s, b := newStrBuf(total)
	e := len(b)
	for j := len(R) - 1; j >= 0; j-- {
		v := &R[j]
		if v.p == unsafe.Pointer(&hInt) {
			u := v.n
			if int64(u) < 0 {
				u = -u
			}
			for ; u >= 10; e-- {
				q := u / 10
				b[e-1] = byte('0' + u - q*10)
				u = q
			}
			e--
			b[e] = byte('0' + u)
			if int64(v.n) < 0 {
				e--
				b[e] = '-'
			}
			continue
		}
		x := (*strObj)(v.p).s
		e -= len(x)
		putShort(b[e:], x)
	}
	return s
}

func putShort(b []byte, s string) { copy(b, s) }

func (L *Thread) concatRange(i instr) bool {
	f := L.curFrame()
	base := f.base
	R := L.stack[base+int32(i.b()) : base+int32(i.c())+1]
	if s := concatShort(R); s != nil {
		L.g.noteAlloc(int64(len(s.s)) + 32)
		L.stack[base+int32(i.a())] = mkStrObj(s)
		return true
	}
	last := len(R) - 1
	if last == 1 && (R[0].isTable() || R[1].isTable()) && L.metaConcat(f, i) {
		return false
	}
	lo := 0
	for lo < last && R[lo].p == unsafe.Pointer(&hSkip) {
		lo++
	}
	for lo < last {
		j, total := last, int64(0)
		var tmp [32]byte
		for ; j >= lo; j-- {
			if v := R[j]; v.isStr() {
				total += int64(len(v.str()))
			} else if v.isInt() {
				total += int64(len(num.AppendInt(tmp[:0], v.int())))
			} else if v.isFloat() {
				total += int64(len(num.AppendFloat(tmp[:0], v.flt())))
			} else {
				break
			}
		}
		j++
		if j < last {
			if total > 1<<16 {
				L.g.charge(int(total))
				L.work(0)
				L.checkAlloc(total)
			}
			L.g.noteAlloc(total + 32)
			var buf []byte
			var sb strings.Builder
			var so *strObj
			if total-1 < strInline && total > 0 {
				so, buf = newStrBuf(int(total))
				buf = buf[:0]
			} else {
				sb.Grow(int(total))
			}
			seen := 0
			for x := j; x <= last; x++ {
				var t []byte
				if v := R[x]; v.isStr() {
					if so != nil {
						buf = append(buf, v.str()...)
					} else {
						sb.WriteString(v.str())
						if sb.Len()-seen >= scanPart {
							L.work(0)
							seen = sb.Len()
						}
					}
					continue
				} else if v.isInt() {
					t = num.AppendInt(tmp[:0], v.int())
				} else {
					t = num.AppendFloat(tmp[:0], v.flt())
				}
				if so != nil {
					buf = append(buf, t...)
				} else {
					sb.Write(t)
				}
			}
			if so != nil {
				R[last] = mkStrObj(so)
			} else {
				R[last] = mkStr(sb.String())
			}
			if j == lo {
				break
			}
			d := last - j
			copy(R[lo+d:last], R[lo:j])
			for x := lo; x < lo+d; x++ {
				R[x] = Value{unsafe.Pointer(&hSkip), 0}
			}
			lo += d
		}
		a, b := R[last-1], R[last]
		h := L.binMeta(a, b, mmConcat)
		if h.p == nil {
			r := i.c() - uint32(lo)
			if concatible(a) {
				a = b
			} else {
				r--
			}
			L.vmFail("attempt to concatenate a " + L.objTypeName(a) + " value" + L.regDesc(f, r))
			return false
		}
		copy(R[lo+1:last], R[lo:last-1])
		R[lo] = Value{unsafe.Pointer(&hSkip), 0}
		f.pc--
		L.callMeta2(f, contStore, base+int32(i.c()), false, h, &a, &b)
		return false
	}
	L.stack[base+int32(i.a())] = R[last]
	return true
}

func (L *Thread) setList(i instr) {
	f := L.curFrame()
	ra := f.base + int32(i.a())
	n := int32(i.b())
	if n == 0 {
		n = L.top - ra - 1
	}
	t := L.stack[ra].tab()
	c := int64(i.c()) + int64(i.d())<<16
	vals := L.stack[ra+1 : ra+1+n]
	if int64(len(t.arr)) == c && t.lnode == 0 {
		if t.raw {
			t.unraw(L)
		}
		if need := len(t.arr) + len(vals); need > cap(t.arr) {
			oldCap := cap(t.arr)
			newCap := max(need, 2*len(t.arr))
			delta := int64(newCap-oldCap) * int64(valueSize)
			if L.g.limits.memory > 0 && delta >= 1<<16 {
				L.checkAlloc(delta)
			}
			a := make([]Value, len(t.arr), newCap)
			copy(a, t.arr)
			clear(t.arr)
			t.arr = a
			L.g.noteAlloc(delta)
		}
		for len(vals) > 0 && vals[len(vals)-1].p == nil {
			vals = vals[:len(vals)-1]
		}
		x := len(t.arr)
		t.arr = t.arr[:x+len(vals)]
		if dst := t.arr[x:]; len(vals) <= 4 {
			for j := range vals { //nolint:staticcheck // avoid copy call overhead for short slices
				dst[j] = vals[j]
			}
		} else {
			copy(dst, vals)
		}
		return
	}
	for x, v := range vals {
		t.setInt(L, c+int64(x)+1, v)
	}
}

type cloN[A any] struct {
	c closure
	u A
}

func makeClosure(p *proto) *closure {
	n := len(p.Upvals)
	var c *closure
	switch {
	case n == 0:
		c = &closure{}
	case n == 1:
		c = &(&cloN[[1]*upval]{}).c
	case n == 2:
		c = &(&cloN[[2]*upval]{}).c
	case n <= 4:
		c = &(&cloN[[4]*upval]{}).c
	case n <= 8:
		c = &(&cloN[[8]*upval]{}).c
	case n <= 32:
		c = &(&cloN[[32]*upval]{}).c
	case n <= 256:
		c = &(&cloN[[256]*upval]{}).c
	default:
		panic("too many upvalues")
	}
	c.kind, c.nup, c.p = KLuaFn, uint8(n), p
	return c
}

func (L *Thread) newClosure(cl *closure, p *proto, base int32) *closure {
	L.g.noteAlloc(closureBytes + int64(len(p.Upvals))*ptrBytes)
	if len(p.Upvals) == 1 && p.Upvals[0].InStack {
		return L.newClosure1(p, base+int32(p.Upvals[0].Idx))
	}
	c := makeClosure(p)
	ups := c.ups()
	for j := range ups {
		if u := &p.Upvals[j]; u.InStack {
			ups[j] = L.findUpval(base + int32(u.Idx))
		} else {
			ups[j] = cl.up(uint32(u.Idx))
		}
	}
	return c
}

// Co-allocates a sole newly opened upvalue with the closure; safe against retention leaks because only that upvalue is referenced.
func (L *Thread) newClosure1(p *proto, idx int32) *closure {
	u, prev := L.openUpval(idx)
	if u != nil {
		x := &cloN[[1]*upval]{}
		x.c.kind, x.c.nup, x.c.p, x.u[0] = KLuaFn, 1, p, u
		return &x.c
	}
	L.g.noteAlloc(upvalBytes)
	x := &struct {
		cloN[[1]*upval]
		o upval
	}{}
	x.c.kind, x.c.nup, x.c.p, x.u[0] = KLuaFn, 1, p, &x.o
	L.linkUpval(&x.o, prev, idx)
	return &x.c
}

func (L *Thread) checkGlobal(i instr) {
	f := L.curFrame()
	var env Value
	if i.b() == 0 {
		env = *f.cl.up(i.a()).v
	} else {
		env = L.stack[f.base+int32(i.a())]
	}
	key := f.cl.p.K[i.sj()]
	if !L.index(env, key).isNil() {
		L.vmError("global '" + key.str() + "' already defined")
	}
}

func (L *Thread) varargPrep(i instr) {
	if i.b() == 0 {
		return
	}
	f := L.curFrame()
	nva := f.nva
	est := int64(80) + int64(nva)*int64(valueSize) + 40
	if L.g.limits.memory > 0 && est >= 1<<16 {
		L.checkAlloc(est)
	}
	t := newTable(int(nva), 1)
	if nva > 0 {
		t.arr = t.arr[:nva]
		copy(t.arr, L.stack[f.base-nva:f.base])
	}
	t.setStr(L, L.g.intern("n"), mkInt(int64(nva)))
	L.g.noteAlloc(est)
	L.stack[f.base+int32(i.a())] = mkTable(t)
}

func (L *Thread) vararg(i instr) {
	f := L.curFrame()
	ra := f.base + int32(i.a())
	n := int32(i.c()) - 1
	if n < 0 {
		n = f.nva
		if need := int(ra) + int(n) + stackSlack; need > len(L.stack) {
			L.grow(need)
		}
		L.top = ra + n
	}
	st := L.stack
	m := min(n, f.nva)
	L.g.charge(16 * int(m))
	moveVals(st, st, ra, f.base-f.nva, m)
	for ; m < n; m++ {
		st[ra+m] = Value{}
	}
}

func (L *Thread) markTBC(idx int32) {
	v := L.stack[idx]
	if v.falsy() {
		return
	}
	f := L.curFrame()
	if L.metaMethod(v, mmClose).p == nil {
		name := "?"
		if n := vmLocalName(f.cl.p, uint32(idx-f.base), f.pc); n != "" {
			name = n
		} else if n := vmLocalName(f.cl.p, uint32(idx-f.base), f.pc-1); n != "" {
			name = n
		}
		L.vmError("variable '" + name + "' got a non-closable value")
	}
	f.hasTBC = true
	L.tbc = append(L.tbc, idx)
}

func (L *Thread) checkCallable(fn int32) {
	if msg := L.callableMsg(fn); msg != "" {
		L.vmError(msg)
	}
}

func (L *Thread) callable(fn int32) bool {
	msg := L.callableMsg(fn)
	if msg != "" {
		L.vmFail(msg)
	}
	return msg == ""
}

func (L *Thread) tailMeta(fn, nargs int32) int32 {
	for try := 0; !isFunc(L.stack[fn]); try++ {
		if try >= 15 {
			L.opErrorf("'__call' chain too long")
		}
		m := L.metaMethod(L.stack[fn], mmCall)
		if m.isNil() {
			break
		}
		L.grow(int(fn+nargs) + 2 + stackSlack)
		copy(L.stack[fn+1:fn+nargs+2], L.stack[fn:fn+nargs+1])
		L.stack[fn] = m
		nargs++
	}
	return nargs
}

func (L *Thread) callableMsg(fn int32) string {
	v := L.stack[fn]
	if isFunc(v) || L.metaMethod(v, mmCall).p != nil {
		return ""
	}
	f := L.curFrame()
	desc := ""
	if i := f.cl.p.Code[f.pc-1]; i.op() == opTForCall {
		desc = " (for iterator 'for iterator')"
	} else {
		desc = L.regDesc(f, uint32(fn-f.base))
	}
	return "attempt to call a " + L.objTypeName(v) + " value" + desc
}

func (L *Thread) forError(what string, v Value) {
	if what == "initial" {
		what = "initial value"
	}
	L.vmError("bad 'for' " + what + " (number expected, got " + L.objTypeName(v) + ")")
}

// vmFail unwinds to an enclosing pcall within the current run without panicking;
// callers must return immediately and reload frame state.
func (L *Thread) vmFail(msg string) {
	L.failVal(L.located(0, msg))
}

func (L *Thread) failVal(v Value) {
	L.failTo(v)
	if L.trace {
		L.leaveLoop()
	}
}

func (L *Thread) vmError(msg string) { L.throw(mkStr(L.where(0) + msg)) }

func vmUpName(p *proto, i uint32) string {
	if int(i) < len(p.Upvals) && p.Upvals[i].Name != "" {
		return p.Upvals[i].Name
	}
	return "?"
}
func upDesc(p *proto, i uint32) string { return " (upvalue '" + vmUpName(p, i) + "')" }

func vmLocalName(p *proto, reg uint32, pc int32) string {
	for j := len(p.Locals) - 1; j >= 0; j-- {
		if v := &p.Locals[j]; uint32(v.Reg) == reg && v.StartPC <= pc && pc < v.EndPC {
			return v.Name
		}
	}
	return ""
}

func (L *Thread) regDesc(f *frame, reg uint32) string {
	L.chargeNames(f.cl.p, int(f.pc))
	kind, name := vmRegName(f.cl.p, reg, f.pc-1)
	if kind == "" {
		return ""
	}
	return " (" + kind + " '" + cStr(name) + "')"
}

func writesReg(i instr, r uint32) bool {
	a := i.a()
	switch op := i.op(); op {
	case opSetUp, opSetGlobal, opSetGlobalK, opSetField, opSetFieldK, opSetIndex, opSetIndexK, opSetInt, opSetList,
		opJmp, opLoop, opTest, opEqJ, opLtJ, opLeJ, opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ,
		opReturn, opReturn0, opReturn1, opClose, opTBC, opTForPrep, opCheckGlobal:
		return false
	case opVarargPrep:
		return i.b() != 0 && r == a
	case opLoadNil:
		return r >= a && r <= a+i.b()
	case opSelf:
		return r == a || r == a+1
	case opCall, opTailCall, opVararg:
		return r >= a
	case opTForCall:
		return r >= a+4
	case opForPrep, opForLoop:
		return r >= a && r <= a+3
	case opTForLoop:
		return r == a+2
	}
	return r == a
}

func isJump(op opcode) bool {
	return op == opJmp || op >= opTest && op <= opGeKJ || op == opForPrep || op == opTForPrep
}

func vmRegName(p *proto, reg uint32, pc int32) (kind, name string) {
	if n := vmLocalName(p, reg, pc); n != "" {
		return "local", n
	}
	last, target := int32(-1), int32(0)
	for j := int32(0); j < pc; j++ {
		i := p.Code[j]
		if isJump(i.op()) {
			if d := j + 1 + i.sj(); d <= pc && d > target {
				target = d
			}
		}
		if writesReg(i, reg) {
			if j < target {
				last = -1
			} else {
				last = j
			}
		}
	}
	if last < 0 {
		return "", ""
	}
	i := p.Code[last]
	field := func(isEnv bool) string {
		if isEnv {
			return "global"
		}
		return "field"
	}
	str := func(v Value) string {
		if v.isStr() {
			return v.str()
		}
		return "?"
	}
	switch i.op() {
	case opMove:
		if i.b() < i.a() {
			return vmRegName(p, i.b(), last)
		}
	case opGetGlobal:
		return field(vmUpName(p, i.b()) == "_ENV"), str(p.K[i.c()])
	case opGetField:
		k, n := vmRegName(p, i.b(), last)
		return field((k == "local" || k == "upvalue") && n == "_ENV"), str(p.K[i.c()])
	case opGetIndex:
		if k, n := vmRegName(p, i.c(), last); k == "constant" {
			return "field", n
		}
		return "field", "?"
	case opGetInt:
		return "field", "integer index"
	case opGetUp:
		return "upvalue", vmUpName(p, i.b())
	case opLoadK:
		if v := p.K[i.sj()]; v.isStr() {
			return "constant", v.str()
		}
	case opSelf:
		if reg == i.a() {
			return "method", str(p.K[i.c()])
		}
	}
	return "", ""
}

func (L *Thread) varSelect(f *frame) bool {
	c := *(*instr)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(f.cl.p.Code)), int(f.pc)<<3))
	r := (*[2]Value)(unsafe.Pointer(&L.stack[f.base+int32(c.a())]))
	if r[0].p == nil || (*hdr)(r[0].p).kind != KGoFn || !(*goFunc)(r[0].p).choose || c.c() != 2 || L.g.budget <= 0 {
		return false
	}
	if r[1].p == unsafe.Pointer(&hInt) {
		if r[1].n-1 >= uint64(f.nva) {
			return false
		}
		cp(&r[0], &L.stack[f.base-f.nva+int32(r[1].n)-1])
	} else if isHash(&r[1]) {
		putI(&r[0], int64(f.nva))
	} else {
		return false
	}
	L.g.budget--
	return true
}
