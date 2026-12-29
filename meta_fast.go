package oboro

import "unsafe"

func (L *Thread) metaSet(i instr) bool {
	f := &L.frames[len(L.frames)-1]
	base := unsafe.Pointer(&L.stack[f.base])
	o := at(base, i.a())
	if o.p == nil || (*hdr)(o.p).kind != KTable {
		return false
	}
	var key, v *Value
	switch i.op() {
	case opSetField:
		key, v = &f.cl.p.K[i.b()], atC(base, i)
	case opSetFieldK:
		key, v = &f.cl.p.K[i.b()], &f.cl.p.K[i.c()]
	case opSetIndex:
		key, v = atB(base, i), atC(base, i)
	case opSetIndexK:
		key, v = atB(base, i), &f.cl.p.K[i.c()]
	default:
		return false
	}
	t := (*Table)(o.p)
	if t.meta == nil || t.meta.flags&(1<<mmNewIndex) != 0 {
		return false
	}
	h := L.g.metaField(t.meta, mmNewIndex)
	if h == nil || h.p == nil || (*hdr)(h.p).kind != KLuaFn || !key.isStr() && t.get(*key).p != nil {
		return false
	}
	return L.pushMeta(f, (*closure)(h.p), contDrop, 0, false, o, key, v)
}

func (g *State) metaField(mt *Table, m mm) *Value {
	if mt == nil {
		return nil
	}
	name := g.mmNames[m]
	if mt.node == nil {
		return mt.getStrPtr(name)
	}
	if n := nodeAt(mt.node, strHash(name)&mt.mask); n.key.p == unsafe.Pointer(name) {
		return &n.val
	}
	return mt.getStrPtr(name)
}

func (g *State) metaFn(a, b *Value, m mm) *closure {
	if a.p != nil && (*hdr)(a.p).kind == KTable {
		if h := g.metaField((*Table)(a.p).meta, m); h != nil && h.p != nil {
			if (*hdr)(h.p).kind == KLuaFn {
				return (*closure)(h.p)
			}
			return nil
		}
	} else if a.kind() == KUserdata || g.metaField(g.mt[mtSlot(*a)], m) != nil {
		return nil
	}
	if b.p != nil && (*hdr)(b.p).kind == KTable {
		if h := g.metaField((*Table)(b.p).meta, m); h != nil && h.p != nil && (*hdr)(h.p).kind == KLuaFn {
			return (*closure)(h.p)
		}
	}
	return nil
}

var arithMeta = func() (t [opCount]struct {
	m mm
	k uint8
}) {
	for j, m := range opMM {
		t[opAdd+opcode(j)].m = m
		t[opAddK+opcode(j)].m, t[opAddK+opcode(j)].k = m, 1
	}
	t[opKArith].k = 2
	t[opUnm].m, t[opUnm].k = mmUnm, 3
	t[opBNot].m, t[opBNot].k = mmBNot, 3
	return
}()

// leftFn is kept small enough to inline into the VM loop.
func leftFn(a *Value, name *strObj) *closure {
	if a.p != nil && (*hdr)(a.p).kind == KTable {
		if mt := (*Table)(a.p).meta; mt != nil && mt.node != nil {
			if n := nodeAt(mt.node, name.hash&mt.mask); n.key.p == unsafe.Pointer(name) && n.val.p != nil && (*hdr)(n.val.p).kind == KLuaFn {
				return (*closure)(n.val.p)
			}
		}
	}
	return nil
}

func (L *Thread) push2(f *frame, cl *closure, cont contKind, dst int32, want bool, a, b *Value) bool {
	p := cl.p
	fn := f.base + int32(f.cl.p.MaxStack)
	nf := len(L.frames)
	if p.IsVararg || L.trace || L.g.budget <= 0 || nf >= cap(L.frames) || nf >= frameLimit || L.nGo+L.nC >= cLimit ||
		int(fn)+1+max(int(p.MaxStack), 3)+stackSlack > len(L.stack) {
		return false
	}
	L.g.budget--
	st := unsafe.Add(unsafe.Pointer(unsafe.SliceData(L.stack)), uintptr(fn)*valueSize)
	if at(st, 0).p != unsafe.Pointer(cl) {
		at(st, 0).p = unsafe.Pointer(cl)
	}
	at(st, 0).n = 0
	cp(at(st, 1), a)
	cp(at(st, 2), b)
	for n, np := int32(2), int32(p.NumParams); n < np; n++ {
		*at(st, uint32(n)+1) = Value{}
	}
	L.nC++
	(*sliceHeader)(unsafe.Pointer(&L.frames)).len = nf + 1
	nw := (*frame)(unsafe.Add(unsafe.Pointer(f), frameSize))
	if nw.cl != cl {
		nw.cl = cl
	}
	if nw.gf != nil {
		nw.gf = nil
	}
	nw.pc = 0
	nw.base, nw.fn, nw.top = fn+1, fn, fn+1+int32(p.MaxStack)
	nw.nret, nw.cont, nw.want, nw.prot = 1, cont, want, 0
	nw.entry, nw.hasTBC, nw.tail = false, false, false
	nw.nva, nw.dst = 0, dst
	return true
}

type metaRet struct {
	dst  int32
	cont contKind
	want bool
}

func (L *Thread) metaPair(f *frame, i instr) (cl *closure, a, b *Value, c metaRet) {
	base := unsafe.Pointer(&L.stack[f.base])
	var m mm
	switch op := i.op(); op {
	case opEqJ, opLtJ, opLeJ:
		a, b = atA(base, i), atB8(base, i)
		c = metaRet{0, contCond, i.b()>>8 != 0}
		if m = mmLt; op == opLeJ {
			m = mmLe
		} else if op == opEqJ {
			if m = mmEq; a.p == b.p || a.kind() != b.kind() {
				return nil, nil, nil, c
			}
		}
	case opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ:
		return nil, nil, nil, c
	default:
		e := arithMeta[op]
		switch m = e.m; e.k {
		case 1:
			a, b = atB(base, i), &f.cl.p.K[i.c()]
		case 2:
			a, b, m = &f.cl.p.K[i.b()], atC(base, i), mm(i.d())
		case 3:
			a = atB(base, i)
			b = a
		default:
			a, b = atB(base, i), atC(base, i)
		}
		c = metaRet{f.base + int32(i.a()), contStore, false}
	}
	if cl = leftFn(a, L.g.mmNames[m]); cl == nil {
		cl = L.g.metaFn(a, b, m)
	}
	return cl, a, b, c
}

func (L *Thread) metaLen(f *frame, i instr) bool {
	a := atB(unsafe.Pointer(&L.stack[f.base]), i)
	cl := L.g.metaFn(a, a, mmLen)
	return cl != nil && L.push2(f, cl, contStore, f.base+int32(i.a()), false, a, a)
}

func (L *Thread) metaConcat(f *frame, i instr) bool {
	base := unsafe.Pointer(&L.stack[f.base])
	a, b := atB(base, i), atC(base, i)
	if a.p == unsafe.Pointer(&hSkip) {
		return false
	}
	cl := L.g.metaFn(a, b, mmConcat)
	return cl != nil && L.push2(f, cl, contStore, f.base+int32(i.a()), false, a, b)
}

func (L *Thread) metaCall(fn, nargs int32) bool {
	o := &L.stack[fn]
	if o.p == nil || (*hdr)(o.p).kind != KTable || int(fn+nargs)+2+stackSlack > len(L.stack) {
		return false
	}
	h := L.g.metaField((*Table)(o.p).meta, mmCall)
	if h == nil || h.p == nil || (*hdr)(h.p).kind != KLuaFn {
		return false
	}
	for j := fn + nargs; j >= fn; j-- {
		cp(&L.stack[j+1], &L.stack[j])
	}
	L.stack[fn] = *h
	return true
}
