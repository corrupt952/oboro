package oboro

import (
	"math"
	"unsafe"

	"github.com/corrupt952/oboro/internal/num"
)

const (
	frameSize = unsafe.Sizeof(frame{})
	valueSize = unsafe.Sizeof(Value{})
)

type sliceHeader struct {
	p        unsafe.Pointer
	len, cap int
}

func at(base unsafe.Pointer, i uint32) *Value {
	return (*Value)(unsafe.Add(base, uintptr(i)*valueSize))
}

// plainValue matches Value layout without pointer fields so GC skips write barriers.
type plainValue struct {
	p uintptr
	n uint64
}

func atA(base unsafe.Pointer, i instr) *Value {
	if valueSize == 16 {
		return (*Value)(unsafe.Add(base, uintptr(i>>4)&0xff0))
	}
	return at(base, i.a())
}
func atB(base unsafe.Pointer, i instr) *Value {
	if valueSize == 16 {
		return (*Value)(unsafe.Add(base, uintptr(i>>12)&0xffff0))
	}
	return at(base, i.b())
}
func atC(base unsafe.Pointer, i instr) *Value {
	if valueSize == 16 {
		return (*Value)(unsafe.Add(base, uintptr(i>>28)&0xffff0))
	}
	return at(base, i.c())
}
func atB8(base unsafe.Pointer, i instr) *Value {
	if valueSize == 16 {
		return (*Value)(unsafe.Add(base, uintptr(i>>12)&0xff0))
	}
	return at(base, i.b()&0xff)
}
func atB15(base unsafe.Pointer, i instr) *Value {
	if valueSize == 16 {
		return (*Value)(unsafe.Add(base, uintptr(i>>12)&0x7fff0))
	}
	return at(base, i.b()&0x7fff)
}

// Skip write barrier when both old and new values hold non-heap tags (nil/bool/number).
func setSlot(dst, src *Value) {
	if (*hdr)(src.p).kind <= KFloat && (dst.p == nil || (*hdr)(dst.p).kind <= KFloat) {
		*(*plainValue)(unsafe.Pointer(dst)) = *(*plainValue)(unsafe.Pointer(src))
		return
	}
	*dst = *src
}

func nodeAt(p unsafe.Pointer, i uint32) *node {
	return (*node)(unsafe.Add(p, uintptr(i)*nodeSize))
}

// Reload the current instruction after calls to prevent spills in the shared loop header.
func fetched(code unsafe.Pointer, f *frame) instr {
	return *(*instr)(unsafe.Add(code, int(f.pc-1)<<3))
}

// Write p only when the tag pointer differs to skip the GC write barrier.
func putI(r *Value, x int64) {
	if r.p != unsafe.Pointer(&hInt) {
		r.p = unsafe.Pointer(&hInt)
	}
	r.n = uint64(x)
}
func putF(r *Value, x float64) {
	// Store x before the tag write barrier so x is not spilled across the barrier call.
	*(*float64)(unsafe.Pointer(&r.n)) = x
	if r.p != unsafe.Pointer(&hFloat) {
		r.p = unsafe.Pointer(&hFloat)
	}
}
func cp(d, s *Value) {
	if d.p != s.p {
		d.p = s.p
	}
	d.n = s.n
}
func putStr(r *Value, s *strObj) { r.p, r.n = unsafe.Pointer(s), 0 }
func fastArg(r *Value, i int32) *Value {
	return (*Value)(unsafe.Add(unsafe.Pointer(r), uintptr(i)*valueSize))
}

//go:noinline
func numEq(a, b *Value) bool {
	return (*hdr)(a.p).kind <= KFloat && (*hdr)(b.p).kind <= KFloat && rawEq(*a, *b)
}

func (L *Thread) execute(from int) {
	var (
		// Struct with >=5 fields stays off registers to avoid per-branch spills.
		s struct {
			f    *frame
			cl   *closure
			code unsafe.Pointer
			k    unsafe.Pointer
			base unsafe.Pointer
		}
		pc         int
		base, code unsafe.Pointer
		g          = L.g
		fn, nargs  int32
		nret       int16
	)
	goto resync

resync:
	if len(L.frames) <= from || L.status != tsRunning {
		if L = L.turn(); L == nil {
			return
		}
		from = int(L.from)
	}
reload:
	s.f = &L.frames[len(L.frames)-1]
	s.cl = s.f.cl
	s.code = unsafe.Pointer(unsafe.SliceData(s.cl.p.Code))
	code = s.code
	s.k = unsafe.Pointer(unsafe.SliceData(s.cl.p.K))
	s.base = unsafe.Pointer(&L.stack[s.f.base])
	base = s.base
	pc = int(s.f.pc)

	for {
		i := *(*instr)(unsafe.Add(code, pc<<3))
		pc++
		// Open-coded atA(base, i) to avoid compiler-inserted padding from inlining.
		ra := (*Value)(unsafe.Add(base, uintptr(i>>4)&0xff0/16*valueSize))
		switch opcode(i) {
		case opMove:
			cp(ra, atB(base, i))
		case opLoadI:
			putI(ra, int64(i.sj()))
		case opLoadK:
			cp(ra, at(s.k, uint32(i.sj())))
		case opLoadNil:
			for a, e := i.a(), i.a()+i.b(); a <= e; a++ {
				*at(base, a) = Value{}
			}
		case opLoadBool:
			if i.b() != 0 {
				*ra = Value{unsafe.Pointer(&hTrue), 0}
			} else {
				*ra = Value{unsafe.Pointer(&hFalse), 0}
			}
		case opGetUp:
			cp(ra, s.cl.up(i.b()).v)
		case opSetUp:
			cp(s.cl.up(i.b()).v, ra)

		case opGetGlobal:
			{
				o := s.cl.up(i.b()).v
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					key := atC(s.k, i)
					if d := i.d(); d <= t.mask && t.node != nil {
						if n := nodeAt(t.node, d); n.key.p == key.p && n.val.p != nil {
							cp(ra, &n.val)
							continue
						}
					}
					s.f.pc = int32(pc)
					v, h := t.getStrHint((*strObj)(key.p))
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v.p != nil || t.meta == nil {
						if h < 65536 {
							*(*instr)(unsafe.Add(s.code, (pc-1)<<3)) = i<<16>>16 | instr(h)<<48
						}
						*ra = v
						continue
					}
				}
				s.f.pc = int32(pc)
				L.slowGet(fetched(s.code, s.f))
				goto resync
			}
		case opGetField:
			{
				o := atB(base, i)
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if d := i.d(); t.node != nil {
						if d <= t.mask {
							if n := nodeAt(t.node, d); n.key.p == atC(s.k, i).p && n.val.p != nil {
								cp(ra, &n.val)
								continue
							}
						}
					} else if t.lnode&lnShape != 0 {
						if keys := t.shape().keys; d < uint32(len(keys)) && unsafe.Pointer(keys[d]) == atC(s.k, i).p {
							if v := t.slotAt(d); v.p != nil || t.meta == nil {
								cp(ra, v)
								continue
							}
						}
					}
				}
				goto getField
			}
		case opSelf, fuseSelfCall:
			{
				o := atB(base, i)
				if o.p != nil {
					key := atC(s.k, i)
					var t *Table
					if kd := (*hdr)(o.p).kind; kd == KTable {
						t = (*Table)(o.p)
					} else if kd == KString {
						if m := g.mt[KString]; m != nil && m.node != nil && m.idx <= m.mask {
							if n := nodeAt(m.node, m.idx); n.key.p == unsafe.Pointer(g.mmNames[mmIndex]) && n.val.p != nil && (*hdr)(n.val.p).kind == KTable {
								t = (*Table)(n.val.p)
							}
						}
						if t == nil {
							s.f.pc = int32(pc)
							t = L.strIndex()
							code, base = s.code, s.base
							pc, i = int(s.f.pc), fetched(code, s.f)
							ra = atA(base, i)
						}
					}
					base = s.base
					self := *atB(base, i)
					for n := 0; t != nil && n < 16; n++ {
						if h := (*strObj)(key.p).hash; h != 0 && t.marks&strMark(h) == 0 && t.meta != nil {
							if m := t.meta; m.node != nil && m.idx <= m.mask {
								if n := nodeAt(m.node, m.idx); n.key.p == unsafe.Pointer(g.mmNames[mmIndex]) && n.val.p != nil && (*hdr)(n.val.p).kind == KTable {
									t = (*Table)(n.val.p)
									continue
								}
							}
						}
						if d := i.d(); d <= t.mask && t.node != nil {
							if n := nodeAt(t.node, d); n.key.p == key.p && n.val.p != nil {
								*(*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize)) = self
								cp(ra, &n.val)
								if i.raw() == fuseSelfCall {
									goto thenCall
								}
								goto next
							}
						}
						s.f.pc = int32(pc)
						v, h := t.getStrHint((*strObj)(key.p))
						code, base = s.code, s.base
						pc, i = int(s.f.pc), fetched(code, s.f)
						ra = atA(base, i)
						if v.p != nil {
							if h < 65536 {
								*(*instr)(unsafe.Add(s.code, (pc-1)<<3)) = i<<16>>16 | instr(h)<<48
							}
							*(*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize)) = self
							*ra = v
							goto next
						}
						if t.meta == nil {
							break
						}
						s.f.pc = int32(pc)
						h2 := t.meta.metaIndex(g.mmNames[mmIndex])
						code, base = s.code, s.base
						pc, i = int(s.f.pc), fetched(code, s.f)
						ra = atA(base, i)
						if h2.p == nil || (*hdr)(h2.p).kind != KTable {
							break
						}
						t = (*Table)(h2.p)
					}
				}
				s.f.pc = int32(pc)
				L.slowGet(fetched(s.code, s.f))
				goto resync
			}
		case opSetGlobal, opSetGlobalK:
			{
				o := s.cl.up(i.b()).v
				if i.raw() == opSetGlobalK {
					ra = atA(s.k, i)
				}
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					key := atC(s.k, i)
					if d := i.d(); d <= t.mask && t.node != nil {
						if n := nodeAt(t.node, d); n.key.p == key.p && n.val.p != nil {
							cp(&n.val, ra)
							continue
						}
					}
					s.f.pc = int32(pc)
					n, h := t.nodeStr((*strObj)(key.p))
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					if i.raw() == opSetGlobalK || i.raw() == opSetFieldK {
						ra = atA(s.k, i)
					} else {
						ra = atA(s.base, i)
					}
					if n != nil && (n.p != nil || t.meta == nil && t.lnode&lnShape != 0) {
						if h < 65536 {
							*(*instr)(unsafe.Add(s.code, (pc-1)<<3)) = i<<16>>16 | instr(h)<<48
						}
						*n = *ra
						t.flags = 0
						continue
					}
					if t.meta == nil {
						s.f.pc = int32(pc)
						t.setStr(L, (*strObj)(key.p), *ra)
						goto refresh
					}
				}
				s.f.pc = int32(pc)
				L.slowSet(fetched(s.code, s.f))
				goto resync
			}
		case opSetField, opSetFieldK:
			{
				o := ra
				if i.raw() == opSetField {
					ra = atC(base, i)
				} else {
					ra = atC(s.k, i)
				}
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					key := atB(s.k, i)
					if d := i.d(); t.node != nil {
						if d <= t.mask {
							if n := nodeAt(t.node, d); n.key.p == key.p && n.val.p != nil {
								cp(&n.val, ra)
								continue
							}
							if h := (*strObj)(key.p).hash; h != 0 && ra.p != nil && (t.meta == nil || t.meta.flags&(1<<mmNewIndex) != 0) {
								if n := nodeAt(t.node, h&t.mask); n.key.p == nil {
									n.key.p, n.h = key.p, h
									t.marks |= strMark(h)
									cp(&n.val, ra)
									t.flags = 0
									continue
								}
							}
						}
					} else if t.lnode&lnShape != 0 {
						if keys := t.shape().keys; d < uint32(len(keys)) && unsafe.Pointer(keys[d]) == key.p {
							if v := t.slotAt(d); v.p != nil || t.meta == nil {
								cp(v, ra)
								t.flags = 0
								continue
							}
						}
					}
					if h := (*strObj)(key.p).hash; t.meta != nil && h != 0 && t.marks&strMark(h) == 0 {
						s.f.pc = int32(pc)
						if t.meta.flags&(1<<mmNewIndex) != 0 {
							t.setStr(L, (*strObj)(key.p), *ra)
							goto refresh
						}
						if L.newIndexMiss(s.f, t, key, ra) {
							goto reload
						}
						L.slowSet(fetched(s.code, s.f))
						goto resync
					}
					s.f.pc = int32(pc)
					n, h := t.nodeStr((*strObj)(key.p))
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					if i.raw() == opSetGlobalK || i.raw() == opSetFieldK {
						ra = atC(s.k, i)
					} else {
						ra = atC(s.base, i)
					}
					if n != nil && (n.p != nil || t.meta == nil && t.lnode&lnShape != 0) {
						if h < 65536 {
							*(*instr)(unsafe.Add(s.code, (pc-1)<<3)) = i<<16>>16 | instr(h)<<48
						}
						*n = *ra
						t.flags = 0
						continue
					}
					if t.meta == nil || t.meta.flags&(1<<mmNewIndex) != 0 {
						s.f.pc = int32(pc)
						t.setStr(L, (*strObj)(key.p), *ra)
						goto refresh
					}
				}
				s.f.pc = int32(pc)
				if L.metaSet(fetched(s.code, s.f)) {
					goto reload
				}
				L.slowSet(fetched(s.code, s.f))
				goto resync
			}
		case opGetIndex:
			{
				o := atB(base, i)
				key := atC(base, i)
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if key.p == unsafe.Pointer(&hInt) {
						if x := key.n - 1; x < uint64(len(t.arr)) {
							v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
							if v.p != nil || t.meta == nil {
								cp(ra, v)
								continue
							}
						} else if t.lnode&lnInt != 0 {
							if n := nodeAt(t.node, hashInt(int64(key.n))&t.mask); n.key.n == key.n && n.key.p == key.p && n.val.p != nil {
								cp(ra, &n.val)
								continue
							}
						} else if t.meta == nil {
							*ra = Value{}
							continue
						}
					}
					if key.p != nil && (*hdr)(key.p).kind == KString && t.node != nil {
						if n := nodeAt(t.node, (*strObj)(key.p).hash&t.mask); n.key.p == key.p && (n.val.p != nil || t.meta == nil) {
							cp(ra, &n.val)
							continue
						}
					}
					s.f.pc = int32(pc)
					var v Value
					if key.p != nil && (*hdr)(key.p).kind == KString {
						g.charge(len((*strObj)(key.p).s))
						v = t.getStr((*strObj)(key.p))
					} else if objKey(key) {
						if p := t.getObj(key); p != nil {
							v = *p
						}
					} else {
						v = t.get(*key)
					}
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v.p != nil || t.meta == nil {
						*ra = v
						continue
					}
					switch L.indexMiss(s.f, t, atC(base, i), i.a()) {
					case missDone:
						goto refresh
					case missPush:
						goto reload
					}
				}
				s.f.pc = int32(pc)
				L.slowGet(fetched(s.code, s.f))
				goto resync
			}
		case opGetInt:
			{
				o := atB(base, i)
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if x := uint64(i.c()) - 1; x < uint64(len(t.arr)) {
						v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
						if v.p != nil || t.meta == nil {
							cp(ra, v)
							continue
						}
					}
					s.f.pc = int32(pc)
					v := t.getInt(int64(i.c()))
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v.p != nil || t.meta == nil {
						*ra = v
						continue
					}
				}
				s.f.pc = int32(pc)
				L.slowGet(fetched(s.code, s.f))
				goto resync
			}
		case opSetIndex, opSetIndexK:
			{
				o := ra
				key := atB(base, i)
				if i.raw() == opSetIndex {
					ra = atC(base, i)
				} else {
					ra = atC(s.k, i)
				}
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if key.p == unsafe.Pointer(&hInt) {
						if x := key.n - 1; x < uint64(len(t.arr)) {
							v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
							if t.raw {
								if ra.p != nil && t.meta == nil && (*hdr)(ra.p).kind <= KFloat {
									*(*rawValue)(unsafe.Pointer(v)) = *(*rawValue)(unsafe.Pointer(ra))
									continue
								}
							} else if ra.p != nil && (v.p != nil || t.meta == nil) {
								if v.p == ra.p {
									v.n = ra.n
									continue
								}
								if (*hdr)(ra.p).kind <= KFloat && (v.p == nil || (*hdr)(v.p).kind <= KFloat) {
									*(*plainValue)(unsafe.Pointer(v)) = *(*plainValue)(unsafe.Pointer(ra))
								} else {
									*v = *ra
								}
								continue
							}
						} else if x == uint64(len(t.arr)) && x < uint64(cap(t.arr)) && (x&(x-1) != 0 || x < 32) && t.lnode&lnInt == 0 && t.meta == nil && ra.p != nil && (!t.raw || (*hdr)(ra.p).kind <= KFloat) {
							// At powers of two >= 32, defer growth check to setInt (table.go room).
							t.arr = t.arr[:x+1]
							v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
							if t.raw {
								*(*rawValue)(unsafe.Pointer(v)) = *(*rawValue)(unsafe.Pointer(ra))
								continue
							}
							if (*hdr)(ra.p).kind <= KFloat && (v.p == nil || (*hdr)(v.p).kind <= KFloat) {
								*(*plainValue)(unsafe.Pointer(v)) = *(*plainValue)(unsafe.Pointer(ra))
							} else {
								*v = *ra
							}
							continue
						}
						if t.meta == nil {
							s.f.pc = int32(pc)
							t.setInt(L, int64(key.n), *ra)
							goto refresh
						}
					} else if key.p != nil && (*hdr)(key.p).kind == KString {
						if t.node != nil && ra.p != nil {
							if h := (*strObj)(key.p).hash; h != 0 {
								hit := false
								for n := nodeAt(t.node, h&t.mask); ; n = nodeAt(t.node, uint32(n.next)) {
									if n.key.p == key.p {
										if n.val.p != nil {
											cp(&n.val, ra)
											hit = true
										}
										break
									}
									if n.next < 0 {
										break
									}
								}
								if hit {
									continue
								}
							}
						}
						s.f.pc = int32(pc)
						if t.meta == nil {
							t.setStr(L, (*strObj)(key.p), *ra)
							goto refresh
						}
						ks := (*strObj)(key.p)
						g.charge(len(ks.s))
						if v := t.getStrPtr(ks); v != nil && v.p != nil {
							i = fetched(s.code, s.f)
							if i.raw() == opSetIndexK {
								ra = atC(s.k, i)
							} else {
								ra = atC(s.base, i)
							}
							if ra.p == nil && len(ks.s) >= bigStr {
								t.setStr(L, ks, *ra)
							} else {
								*v = *ra
							}
							goto refresh
						}
						i = fetched(s.code, s.f)
						key = atB(s.base, i)
						if i.raw() == opSetIndexK {
							ra = atC(s.k, i)
						} else {
							ra = atC(s.base, i)
						}
						if L.newIndexMiss(s.f, t, key, ra) {
							goto reload
						}
						pc = int(s.f.pc)
					} else if objKey(key) {
						s.f.pc = int32(pc)
						if L.setObj(t, key, ra) {
							goto refresh
						}
						pc = int(s.f.pc)
					}
				}
				s.f.pc = int32(pc)
				if L.metaSet(fetched(s.code, s.f)) {
					goto reload
				}
				L.slowSet(fetched(s.code, s.f))
				goto resync
			}
		case opSetInt:
			{
				o := ra
				ra = atC(base, i)
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if x := uint64(i.b()) - 1; x < uint64(len(t.arr)) {
						v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
						if ra.p != nil && (v.p != nil || t.meta == nil) && (!t.raw || (*hdr)(ra.p).kind <= KFloat) {
							cp(v, ra)
							continue
						}
					}
					if t.meta == nil {
						s.f.pc = int32(pc)
						t.setInt(L, int64(fetched(s.code, s.f).b()), *ra)
						goto refresh
					}
				}
				s.f.pc = int32(pc)
				L.slowSet(fetched(s.code, s.f))
				goto resync
			}
		case opNewTable:
			s.f.pc = int32(pc)
			t := g.newTableAt((*instr)(unsafe.Add(s.code, (pc-1)<<3)), s.cl.p.Shapes)
			code, base = s.code, s.base
			pc, i = int(s.f.pc), fetched(code, s.f)
			ra = atA(base, i)
			*ra = Value{unsafe.Pointer(t), 0}
		case opSetList:
			s.f.pc = int32(pc)
			L.setList(i)
			goto refresh
		case opClosure:
			s.f.pc = int32(pc)
			c := L.newClosure(s.cl, s.cl.p.Protos[i.sj()], s.f.base)
			code, base = s.code, s.base
			pc, i = int(s.f.pc), fetched(code, s.f)
			ra = atA(base, i)
			*ra = Value{unsafe.Pointer(c), 0}
		case opVararg:
			s.f.pc = int32(pc)
			L.vararg(fetched(s.code, s.f))
			s.base = unsafe.Pointer(&L.stack[s.f.base])
			goto refresh

		case opAdd:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n+c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, b.flt()+c.flt())
						continue
					} else if c.p == unsafe.Pointer(&hInt) {
						putF(ra, b.flt()+float64(int64(c.n)))
						continue
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, float64(int64(b.n))+c.flt())
					continue
				}
				goto arith
			}
		case opSub:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n-c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, b.flt()-c.flt())
						continue
					} else if c.p == unsafe.Pointer(&hInt) {
						putF(ra, b.flt()-float64(int64(c.n)))
						continue
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, float64(int64(b.n))-c.flt())
					continue
				}
				goto arith
			}
		case opMul:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n*c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, float64(b.flt()*c.flt()))
						continue
					} else if c.p == unsafe.Pointer(&hInt) {
						putF(ra, float64(b.flt()*float64(int64(c.n))))
						continue
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, float64(float64(int64(b.n))*c.flt()))
					continue
				}
				goto arith
			}
		case opAddK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n+c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, b.flt()+c.flt())
					} else {
						putF(ra, b.flt()+float64(int64(c.n)))
					}
					continue
				}
				if b.p == unsafe.Pointer(&hInt) {
					putF(ra, float64(int64(b.n))+c.flt())
					continue
				}
				goto arith
			}
		case opSubK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n-c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, b.flt()-c.flt())
					} else {
						putF(ra, b.flt()-float64(int64(c.n))+0) // PUC-Rio rewrites x - K as x + (-K), turning -0.0 - 0 into +0.0
					}
					continue
				}
				if b.p == unsafe.Pointer(&hInt) {
					putF(ra, float64(int64(b.n))-c.flt())
					continue
				}
				goto arith
			}
		case opMulK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n*c.n))
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						putF(ra, float64(b.flt()*c.flt()))
					} else {
						putF(ra, float64(b.flt()*float64(int64(c.n))))
					}
					continue
				}
				if b.p == unsafe.Pointer(&hInt) {
					putF(ra, float64(float64(int64(b.n))*c.flt()))
					continue
				}
				goto arith
			}
		case opDiv, opDivK:
			{
				b, c := atB(base, i), atC(base, i)
				if i.raw() == opDivK {
					c = atC(s.k, i)
				}
				var x, y float64
				if b.p == unsafe.Pointer(&hFloat) {
					x = b.flt()
				} else if b.p == unsafe.Pointer(&hInt) {
					x = float64(int64(b.n))
				} else {
					goto arith
				}
				if c.p == unsafe.Pointer(&hFloat) {
					y = c.flt()
				} else if c.p == unsafe.Pointer(&hInt) {
					y = float64(int64(c.n))
				} else {
					goto arith
				}
				putF(ra, x/y)
			}
		case opMod:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && int64(c.n) > 0 {
					x, y := int64(b.n), int64(c.n)
					if (b.n|c.n)>>32 == 0 {
						putI(ra, int64(uint32(b.n)%uint32(c.n)))
						continue
					}
					x %= y
					if x < 0 {
						x += y
					}
					putI(ra, x)
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					y := float64(int64(c.n))
					if c.p == unsafe.Pointer(&hFloat) {
						y = c.flt()
					} else if c.p != unsafe.Pointer(&hInt) {
						goto arith
					}
					s.f.pc = int32(pc)
					x := num.FMod(b.flt(), y)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					putF(ra, x)
					continue
				}
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					s.f.pc = int32(pc)
					x := num.FMod(float64(int64(b.n)), c.flt())
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					putF(atA(base, i), x)
					continue
				}
				goto arith
			}
		case opModK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && int64(c.n) > 0 {
					x, y := int64(b.n), int64(c.n)
					if (b.n|c.n)>>32 == 0 {
						putI(ra, int64(uint32(b.n)%uint32(c.n)))
						continue
					}
					x %= y
					if x < 0 {
						x += y
					}
					putI(ra, x)
					continue
				}
				if b.p == unsafe.Pointer(&hFloat) {
					y := float64(int64(c.n))
					if c.p == unsafe.Pointer(&hFloat) {
						y = c.flt()
					} else if c.p != unsafe.Pointer(&hInt) {
						goto arith
					}
					s.f.pc = int32(pc)
					x := num.FMod(b.flt(), y)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					putF(ra, x)
					continue
				}
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					s.f.pc = int32(pc)
					x := num.FMod(float64(int64(b.n)), c.flt())
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					putF(atA(base, i), x)
					continue
				}
				goto arith
			}
		case opIDiv:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && int64(c.n) > 0 {
					x, y := int64(b.n), int64(c.n)
					if (b.n|c.n)>>32 == 0 {
						putI(ra, int64(uint32(b.n)/uint32(c.n)))
						continue
					}
					q := x / y
					if x < 0 && q*y != x {
						q--
					}
					putI(ra, q)
					continue
				}
				var x, y float64
				if b.p == unsafe.Pointer(&hFloat) {
					x = b.flt()
					if c.p == unsafe.Pointer(&hFloat) {
						y = c.flt()
					} else if c.p == unsafe.Pointer(&hInt) {
						y = float64(int64(c.n))
					} else {
						goto arith
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					x, y = float64(int64(b.n)), c.flt()
				} else {
					goto arith
				}
				q := x / y
				if q > -(1<<52) && q < 1<<52 && q != 0 {
					t := float64(int64(q))
					if t > q {
						t--
					}
					q = t
				}
				putF(ra, q)
				continue
			}
		case opIDivK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && int64(c.n) > 0 {
					x, y := int64(b.n), int64(c.n)
					if (b.n|c.n)>>32 == 0 {
						putI(ra, int64(uint32(b.n)/uint32(c.n)))
						continue
					}
					q := x / y
					if x < 0 && q*y != x {
						q--
					}
					putI(ra, q)
					continue
				}
				var x, y float64
				if b.p == unsafe.Pointer(&hFloat) {
					x = b.flt()
					if c.p == unsafe.Pointer(&hFloat) {
						y = c.flt()
					} else if c.p == unsafe.Pointer(&hInt) {
						y = float64(int64(c.n))
					} else {
						goto arith
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					x, y = float64(int64(b.n)), c.flt()
				} else {
					goto arith
				}
				q := x / y
				if q > -(1<<52) && q < 1<<52 && q != 0 {
					t := float64(int64(q))
					if t > q {
						t--
					}
					q = t
				}
				putF(ra, q)
				continue
			}
		case opPow, opPowK:
			{
				b, c := atB(base, i), atC(base, i)
				if i.raw() == opPowK {
					c = atC(s.k, i)
				}
				if b.p == unsafe.Pointer(&hFloat) {
					if (c.p == unsafe.Pointer(&hInt) && c.n == 2) || (c.p == unsafe.Pointer(&hFloat) && c.flt() == 2) {
						x := b.flt()
						putF(ra, float64(x*x))
						continue
					}
				}
				goto arith
			}
		case opBAnd:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n&c.n))
					continue
				}
				goto arith
			}
		case opBAndK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n&c.n))
					continue
				}
				goto arith
			}
		case opBOr:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n|c.n))
					continue
				}
				goto arith
			}
		case opBOrK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n|c.n))
					continue
				}
				goto arith
			}
		case opBXor:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n^c.n))
					continue
				}
				goto arith
			}
		case opBXorK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n^c.n))
					continue
				}
				goto arith
			}
		case opShl:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && c.n < 64 {
					putI(ra, int64(b.n<<(c.n&63)))
					continue
				}
				goto arith
			}
		case opShlK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && c.n < 64 {
					putI(ra, int64(b.n<<(c.n&63)))
					continue
				}
				goto arith
			}
		case opShr:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && c.n < 64 {
					putI(ra, int64(b.n>>(c.n&63)))
					continue
				}
				goto arith
			}
		case opShrK:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) && c.n < 64 {
					putI(ra, int64(b.n>>(c.n&63)))
					continue
				}
				goto arith
			}
		case opKArith:
			{
				b, c := atB(s.k, i), atC(base, i)
				if c.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					switch mm(i.d()) {
					case mmAdd:
						putI(ra, int64(b.n+c.n))
						continue
					case mmSub:
						putI(ra, int64(b.n-c.n))
						continue
					case mmMul:
						putI(ra, int64(b.n*c.n))
						continue
					case mmShl:
						if c.n < 64 {
							putI(ra, int64(b.n<<(c.n&63)))
							continue
						}
					}
				}
				var x, y float64
				if c.p == unsafe.Pointer(&hFloat) {
					y = c.flt()
				} else if c.p == unsafe.Pointer(&hInt) {
					y = float64(int64(c.n))
				} else {
					goto arith
				}
				if b.p == unsafe.Pointer(&hFloat) {
					x = b.flt()
				} else {
					x = float64(int64(b.n))
				}
				switch mm(i.d()) {
				case mmAdd:
					putF(ra, x+y)
					continue
				case mmSub:
					putF(ra, x-y)
					continue
				case mmMul:
					putF(ra, float64(x*y))
					continue
				case mmDiv:
					putF(ra, x/y)
					continue
				}
				goto arith
			}
		case opUnm:
			{
				b := atB(base, i)
				if b.p == unsafe.Pointer(&hInt) {
					putI(ra, -int64(b.n))
					continue
				} else if b.p == unsafe.Pointer(&hFloat) {
					putF(ra, -b.flt())
					continue
				}
				goto arith
			}
		case opBNot:
			{
				b := atB(base, i)
				if b.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(^b.n))
					continue
				}
				goto arith
			}
		case opNot:
			{
				b := atB(base, i)
				if b.p == nil || b.p == unsafe.Pointer(&hFalse) {
					*ra = Value{unsafe.Pointer(&hTrue), 0}
				} else {
					*ra = Value{unsafe.Pointer(&hFalse), 0}
				}
			}
		case opLen:
			{
				b := atB(base, i)
				if b.p != nil {
					if kd := (*hdr)(b.p).kind; kd == KTable && (*Table)(b.p).meta == nil {
						s.f.pc = int32(pc)
						n := (*Table)(b.p).length()
						code, base = s.code, s.base
						pc, i = int(s.f.pc), fetched(code, s.f)
						ra = atA(base, i)
						putI(ra, n)
						continue
					} else if kd == KString {
						putI(ra, int64(len((*strObj)(b.p).s)))
						continue
					}
				}
				s.f.pc = int32(pc)
				if L.metaLen(s.f, i) {
					goto reload
				}
				L.slowLen(fetched(s.code, s.f))
				goto resync
			}
		case opConcat:
			s.f.pc = int32(pc)
			if L.concatRange(i) {
				goto refresh
			}
			goto resync

		case opJmp:
			pc += int(i.sj())
		case opLoop:
			pc += int(i.sj())
			g.budget--
			if g.budget < 0 {
				s.f.pc = int32(pc)
				g.atLoop = true
				L.checkLimits()
				g.atLoop = false
				goto reload
			}
		case opTest:
			if (ra.p != nil && ra.p != unsafe.Pointer(&hFalse)) == (i.b() != 0) {
				pc += int(i.sj())
			}
		case opTestSet:
			{
				b := atB8(base, i)
				if (b.p != nil && b.p != unsafe.Pointer(&hFalse)) == (i.b()>>8 != 0) {
					pc += int((*(*instr)(unsafe.Add(s.code, (pc-1)<<3))).sj())
					cp(ra, b)
				}
			}
		case opEqJ:
			{
				b := atB8(base, i)
				var r bool
				if ra.p == b.p {
					if ra.p == unsafe.Pointer(&hFloat) {
						r = ra.flt() == b.flt()
					} else {
						r = ra.n == b.n
					}
				} else if ra.p == nil || b.p == nil {
					r = false
				} else if x, y := (*hdr)(ra.p).kind, (*hdr)(b.p).kind; x == y && x < KTable {
					if n := len((*strObj)(ra.p).s); n >= chargeMin && n == len((*strObj)(b.p).s) {
						goto compare
					}
					s.f.pc = int32(pc)
					r = (*strObj)(ra.p).s == (*strObj)(b.p).s
					code = s.code
					pc, i = int(s.f.pc), fetched(code, s.f)
				} else if x == y && (x == KTable || x == KUserdata) {
					goto compare
				} else {
					s.f.pc = int32(pc)
					r = numEq(ra, b)
					code = s.code
					pc, i = int(s.f.pc), fetched(code, s.f)
				}
				code, base = s.code, s.base
				if r == (i.b()>>8 != 0) {
					pc += int(i.sj())
				}
			}
		case opEqKJ:
			{
				b := atB15(s.k, i)
				var r bool
				if ra.p == b.p {
					if ra.p == unsafe.Pointer(&hFloat) {
						r = ra.flt() == b.flt()
					} else {
						r = ra.n == b.n
					}
				} else if ra.p != nil && b.p != nil {
					s.f.pc = int32(pc)
					r = rawEq(*ra, *b)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
				}
				if r == (i.b()>>15 != 0) {
					pc += int(i.sj())
				}
			}
		case opLtJ:
			{
				b := atB8(base, i)
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) < int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() < b.flt()
				} else {
					goto compare
				}
				if r == (i.b()>>8 != 0) {
					pc += int(i.sj())
				}
			}
		case opLeJ:
			{
				b := atB8(base, i)
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) <= int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() <= b.flt()
				} else {
					goto compare
				}
				if r == (i.b()>>8 != 0) {
					pc += int(i.sj())
				}
			}
		case opLtKJ:
			{
				b := atB15(s.k, i)
				to := pc + int(i.sj())
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) < int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() < b.flt()
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hInt) && b.n+1<<53 <= 1<<54 {
					r = ra.flt() < float64(int64(b.n))
				} else {
					goto compare
				}
				if r == (i.b()>>15 != 0) {
					pc = to
				}
			}
		case opLeKJ:
			{
				b := atB15(s.k, i)
				to := pc + int(i.sj())
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) <= int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() <= b.flt()
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hInt) && b.n+1<<53 <= 1<<54 {
					r = ra.flt() <= float64(int64(b.n))
				} else {
					goto compare
				}
				if r == (i.b()>>15 != 0) {
					pc = to
				}
			}
		case opGtKJ:
			{
				b := atB15(s.k, i)
				to := pc + int(i.sj())
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) > int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() > b.flt()
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hInt) && b.n+1<<53 <= 1<<54 {
					r = ra.flt() > float64(int64(b.n))
				} else {
					goto compare
				}
				if r == (i.b()>>15 != 0) {
					pc = to
				}
			}
		case opGeKJ:
			{
				b := atB15(s.k, i)
				to := pc + int(i.sj())
				var r bool
				if ra.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					r = int64(ra.n) >= int64(b.n)
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					r = ra.flt() >= b.flt()
				} else if ra.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hInt) && b.n+1<<53 <= 1<<54 {
					r = ra.flt() >= float64(int64(b.n))
				} else {
					goto compare
				}
				if r == (i.b()>>15 != 0) {
					pc = to
				}
			}

		case opCall:
			goto fastCall
		case opTailCall:
			if f := s.f; f.dst == quickRet && ra.p != nil && (*hdr)(ra.p).kind == KLuaFn {
				ncl := (*closure)(ra.p)
				p := ncl.p
				nb := uint32(uint16(i >> 16))
				if nb == 0 {
					nb = uint32(L.top - f.base - int32(uint8(i>>8)))
				}
				if np := uint32(p.NumParams); nb == np+1 && !f.hasTBC && g.budget > 0 &&
					int(f.base)+int(p.MaxStack)+stackSlack <= len(L.stack) &&
					(L.openUps == nil || int(L.openUps.closed.n) < int(f.base)) {
					g.budget--
					d := (*Value)(unsafe.Add(base, -int(valueSize)))
					for {
						if q := ra.p; d.p != q {
							d.p = q
						}
						d.n = ra.n
						if np == 0 {
							break
						}
						np--
						d = (*Value)(unsafe.Add(unsafe.Pointer(d), valueSize))
						ra = (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
					}
					if f.cl != ncl {
						f.cl = ncl
						s.cl = ncl
						code = unsafe.Pointer(unsafe.SliceData(p.Code))
						s.code = code
						s.k = unsafe.Pointer(unsafe.SliceData(p.K))
					}
					f.pc = 0
					f.tail = true
					pc = 0
					continue
				}
			}
			{
				if s.f.hasTBC {
					s.f.hasTBC = false
					s.f.pc = int32(pc)
					L.postReturn(s.f.base+int32(i.a()), L.top-s.f.base-int32(i.a()))
					goto resync
				}
				fn = s.f.base + int32(i.a())
				if b := i.b(); b != 0 {
					nargs = int32(b) - 1
				} else {
					nargs = L.top - fn - 1
				}
				if L.openUps != nil && int(L.openUps.closed.n) >= int(s.f.base) {
					s.f.pc = int32(pc)
					L.closeUps(s.f.base)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
				}
				s.f.pc = int32(pc)
				g.budget--
				if g.budget < 0 {
					L.checkLimits()
					s.f = &L.frames[len(L.frames)-1]
					s.base = unsafe.Pointer(&L.stack[s.f.base])
					code, base = s.code, s.base
					i = fetched(code, s.f)
					ra = atA(base, i)
				}
				if ra.p == nil || (*hdr)(ra.p).kind != KLuaFn {
					if L.tailFast(fn, nargs) {
						goto resync
					}
					if !L.callable(fn) {
						goto resync
					}
					oldNargs := nargs
					if nargs = L.tailMeta(fn, nargs); L.stack[fn].kind() == KLuaFn {
						L.tailLua(s.f, fn, nargs)
						goto reload
					}
					extra := nargs - oldNargs
					s.base = unsafe.Pointer(&L.stack[s.f.base])
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					nx := *(*instr)(unsafe.Add(s.code, pc<<3))
					if pc >= len(s.cl.p.Code) || nx.raw() != opReturn || nx.a() != i.a() || nx.b() != 0 {
						s.f.pc = int32(pc - 1)
						s.f.hasTBC = true
					}
					if ra.p != nil && (*hdr)(ra.p).kind == KGoFn {
						if !L.callGo((*goFunc)(ra.p), fn, nargs, -1, contCall, 0, false, extra) {
							f := &L.frames[len(L.frames)-1]
							f.hasTBC = false
							L.postReturn(fn, L.top-fn)
						}
						goto resync
					}
					L.precall(fn, nargs, -1, contCall)
					goto resync
				}
				L.tailLua(s.f, fn, nargs)
				goto reload
			}
		case opReturn:
			{
				first := s.f.base + int32(i.a())
				n := int32(i.b()) - 1
				if n < 0 {
					n = L.top - first
				}
				if i.c() == 0 {
					fn, nargs = first, n
					goto returnN
				}
				s.f.pc = int32(pc)
				if i.c() != 0 {
					if s.f.hasTBC {
						L.top = first + n
						if L.closeStep(s.f.base) {
							goto resync
						}
					} else {
						L.closeUps(s.f.base)
					}
				}
				L.postReturn(first, n)
				goto resync
			}
		case opReturn0:
			{
				n := len(L.frames) - 1
				caller := (*frame)(unsafe.Add(unsafe.Pointer(s.f), -int(frameSize)))
				if n > from && s.f.cont == contDrop && s.f.dst == 0 {
					L.frames = L.frames[:n]
					L.unC()
					goto reload
				}
				if n <= from || s.f.cont != contCall || caller.cl == nil {
					s.f.pc = int32(pc)
					L.postReturn(s.f.base, 0)
					goto resync
				}
				sp := unsafe.Pointer(unsafe.SliceData(L.stack))
				if want := s.f.nret; want != 0 {
					if want < 0 {
						L.top = s.f.fn
					} else {
						d := unsafe.Add(sp, uintptr(s.f.fn)*valueSize)
						for j := uintptr(0); j < uintptr(want); j++ {
							*(*Value)(unsafe.Add(d, uintptr(j)*valueSize)) = Value{}
						}
					}
				}
				L.frames = L.frames[:n]
				s.f = caller
				s.cl = s.f.cl
				p := s.cl.p
				s.code = unsafe.Pointer(unsafe.SliceData(p.Code))
				code = s.code
				s.k = unsafe.Pointer(unsafe.SliceData(p.K))
				base = unsafe.Add(sp, uintptr(s.f.base)*valueSize)
				s.base = base
				pc = int(s.f.pc)
			}
		case opReturn1:
			goto return1

		case opForPrep:
			s.f.pc = int32(pc)
			if !L.forPrep(ra) {
				i = fetched(s.code, s.f)
				s.f.pc += i.sj()
			}
			goto refresh
		case opForLoop:
			{
				step := (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
				lim := (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
				cv := (*Value)(unsafe.Add(unsafe.Pointer(ra), 3*valueSize))
				if step.p == unsafe.Pointer(&hInt) {
					if lim.n == 0 {
						continue
					}
					lim.n--
					x := ra.n + step.n
					ra.n = x
					putI(cv, int64(x))
				} else {
					x := ra.flt() + step.flt()
					if step.flt() > 0 {
						if !(x <= lim.flt()) {
							continue
						}
					} else if !(lim.flt() <= x) {
						continue
					}
					putF(ra, x)
					putF(cv, x)
				}
				pc += int(i.sj())
				g.budget--
				if g.budget < 0 {
					s.f.pc = int32(pc)
					L.checkLimits()
					goto reload
				}
			}
		case opTForPrep:
			s.f.pc = int32(pc)
			if at(base, i.a()+3).p != nil {
				L.markTBC(s.f.base + int32(i.a()) + 3)
				code, base = s.code, s.base
				pc, i = int(s.f.pc), fetched(code, s.f)
			}
			pc += int(i.sj())
		case fuseTFor:
			{
				if ra.p != nil && (*hdr)(ra.p).kind == KGoFn {
					st := (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
					if st.p != nil && (*hdr)(st.p).kind == KTable {
						t := (*Table)(st.p)
						it := (*goFunc)(ra.p)
						ctl := (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
						r1 := (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
						if it == baseNextFn {
							var kv, vv Value
							hit := false
							if k := *ctl; k.p == nil {
								if len(t.arr) > 0 && t.arr[0].p != nil {
									kv, vv, hit = mkInt(1), t.arr[0], true
								} else if len(t.arr) == 0 && t.node != nil {
									end := min(t.mask+1, 64)
									for j := uint32(0); j < end; j++ {
										if n := nodeAt(t.node, j); n.val.p != nil {
											t.idx = j
											kv, vv, hit = n.key, n.val, true
											break
										}
									}
									if !hit && end == t.mask+1 {
										hit = true
									}
								}
							} else if k.p == unsafe.Pointer(&hInt) && k.n-1 < uint64(len(t.arr)) {
								idx := int(k.n)
								if idx < len(t.arr) && t.arr[idx].p != nil {
									kv, vv, hit = mkInt(int64(idx)+1), t.arr[idx], true
								} else if idx == len(t.arr) && t.node == nil && !t.isShaped() {
									hit = true
								}
							} else if t.node != nil && t.idx <= t.mask && nodeAt(t.node, t.idx).key == k {
								j := t.idx + 1
								if j > t.mask {
									hit = true
								} else {
									end := min(t.mask+1, j+64)
									for ; j < end; j++ {
										if n := nodeAt(t.node, j); n.val.p != nil {
											t.idx = j
											kv, vv, hit = n.key, n.val, true
											break
										}
									}
									if !hit && j > t.mask {
										hit = true
									}
								}
							}
							if !hit {
								s.f.pc = int32(pc)
								kv, vv, hit = t.iterNext(g, *ctl)
								code, base = s.code, s.base
								pc, i = int(s.f.pc), fetched(code, s.f)
								ra = atA(base, i)
								ctl = (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
								r1 = (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
							}
							if hit {
								cp(r1, &kv)
								if c := i.c(); c > 1 {
									cp((*Value)(unsafe.Add(unsafe.Pointer(r1), valueSize)), &vv)
									for j := uint32(2); j < c; j++ {
										*(*Value)(unsafe.Add(unsafe.Pointer(r1), uintptr(j)*valueSize)) = Value{}
									}
								}
								loop := *(*instr)(unsafe.Add(code, pc<<3))
								pc++
								if kv.p != nil {
									cp(ctl, &kv)
									pc += int(loop.sj())
									g.budget--
									if g.budget < 0 {
										s.f.pc = int32(pc)
										L.checkLimits()
										goto reload
									}
								}
								continue
							}
						} else if it == baseIpairsFn && ctl.p == unsafe.Pointer(&hInt) {
							x := ctl.n
							var v Value
							if x < uint64(len(t.arr)) {
								v = *(*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
							} else {
								s.f.pc = int32(pc)
								v = t.getInt(int64(x) + 1)
								code, base = s.code, s.base
								pc, i = int(s.f.pc), fetched(code, s.f)
								ra = atA(base, i)
								ctl = (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
								r1 = (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
							}
							if v.p != nil || t.meta == nil {
								if c := i.c(); c > 1 {
									cp((*Value)(unsafe.Add(unsafe.Pointer(r1), valueSize)), &v)
									for j := uint32(2); j < c; j++ {
										*(*Value)(unsafe.Add(unsafe.Pointer(r1), uintptr(j)*valueSize)) = Value{}
									}
								}
								loop := *(*instr)(unsafe.Add(code, pc<<3))
								pc++
								if v.p != nil {
									putI(r1, int64(x)+1)
									putI(ctl, int64(x)+1)
									pc += int(loop.sj())
									g.budget--
									if g.budget < 0 {
										s.f.pc = int32(pc)
										L.checkLimits()
										goto reload
									}
								} else {
									*r1 = Value{}
								}
								continue
							}
						}
					}
				}
				*at(unsafe.Pointer(ra), 4) = *ra
				*at(unsafe.Pointer(ra), 5) = *at(unsafe.Pointer(ra), 1)
				*at(unsafe.Pointer(ra), 6) = *at(unsafe.Pointer(ra), 2)
				ra = (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
				fn = s.f.base + int32(i.a()) + 4
				nargs = 2
				nret = int16(i.c())
				s.f.pc = int32(pc)
				goto call
			}
		case opTForCall:
			{
				if ra.p != nil && (*hdr)(ra.p).kind == KGoFn {
					st := (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
					ctl := (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
					r1 := (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
					if st.p != nil && (*hdr)(st.p).kind == KTable {
						t := (*Table)(st.p)
						it := (*goFunc)(ra.p)
						if it == baseNextFn {
							s.f.pc = int32(pc)
							kv, vv, ok := t.iterNext(g, *ctl)
							code, base = s.code, s.base
							pc, i = int(s.f.pc), fetched(code, s.f)
							ra = atA(base, i)
							r1 := (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
							if ok {
								cp(r1, &kv)
								if c := i.c(); c > 1 {
									cp((*Value)(unsafe.Add(unsafe.Pointer(r1), valueSize)), &vv)
									for j := uint32(2); j < c; j++ {
										*(*Value)(unsafe.Add(unsafe.Pointer(r1), uintptr(j)*valueSize)) = Value{}
									}
								}
								continue
							}
						} else if it == baseIpairsFn && ctl.p == unsafe.Pointer(&hInt) {
							x := ctl.n
							var v Value
							if x < uint64(len(t.arr)) {
								v = *(*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
							} else {
								s.f.pc = int32(pc)
								v = t.getInt(int64(x) + 1)
								code, base = s.code, s.base
								pc, i = int(s.f.pc), fetched(code, s.f)
								ra = atA(base, i)
								r1 = (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
							}
							if v.p != nil || t.meta == nil {
								if v.p != nil {
									putI(r1, int64(x)+1)
								} else {
									*r1 = Value{}
								}
								if c := i.c(); c > 1 {
									cp((*Value)(unsafe.Add(unsafe.Pointer(r1), valueSize)), &v)
									for j := uint32(2); j < c; j++ {
										*(*Value)(unsafe.Add(unsafe.Pointer(r1), uintptr(j)*valueSize)) = Value{}
									}
								}
								continue
							}
						}
					}
				}
				*at(unsafe.Pointer(ra), 4) = *ra
				*at(unsafe.Pointer(ra), 5) = *at(unsafe.Pointer(ra), 1)
				*at(unsafe.Pointer(ra), 6) = *at(unsafe.Pointer(ra), 2)
				ra = (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
				fn = s.f.base + int32(i.a()) + 4
				nargs = 2
				nret = int16(i.c())
				s.f.pc = int32(pc)
				goto call
			}
		case opTForLoop:
			{
				r1 := (*Value)(unsafe.Add(unsafe.Pointer(ra), 4*valueSize))
				if r1.p != nil {
					cp((*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize)), r1)
					pc += int(i.sj())
					g.budget--
					if g.budget < 0 {
						s.f.pc = int32(pc)
						L.checkLimits()
						goto reload
					}
				}
			}
		case opClose:
			s.f.pc = int32(pc)
			if s.f.hasTBC {
				L.top = s.f.base
				L.closeStep(s.f.base + int32(i.a()))
				goto resync
			}
			L.closeUps(s.f.base + int32(i.a()))
			goto refresh
		case opTBC:
			s.f.pc = int32(pc)
			L.markTBC(s.f.base + int32(i.a()))
			goto refresh
		case opVarargPrep:
			if i.b() != 0 {
				s.f.pc = int32(pc)
				L.varargPrep(i)
				goto refresh
			}
		case opCheckGlobal:
			s.f.pc = int32(pc)
			L.checkGlobal(i)
			goto resync
		case fuseModKEqKJ:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				var x int64
				if (b.n|c.n)>>32 == 0 {
					x = int64(uint32(b.n) % uint32(c.n))
				} else {
					x = int64(b.n) % int64(c.n)
					if x < 0 {
						x += int64(c.n)
					}
				}
				putI(ra, x)
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				if (uint64(x) == atB15(s.k, j).n) == (j.b()>>15 != 0) {
					pc += int(j.sj())
				}
			}
		case fuseShlKBXor:
			{
				b := atB(base, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n << (atC(s.k, i).n & 63)
				putI(ra, int64(x))
				code = s.code
				j := *(*instr)(unsafe.Add(code, pc<<3))
				c := at(base, j.b()+j.c()-i.a())
				if c.p == unsafe.Pointer(&hInt) {
					pc++
					putI(atA(base, j), int64(x^c.n))
				}
			}
		case fuseShrKBXor:
			{
				b := atB(base, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n >> (atC(s.k, i).n & 63)
				putI(ra, int64(x))
				code = s.code
				j := *(*instr)(unsafe.Add(code, pc<<3))
				c := at(base, j.b()+j.c()-i.a())
				if c.p == unsafe.Pointer(&hInt) {
					pc++
					putI(atA(base, j), int64(x^c.n))
				}
			}
		case fuseShrKBAndK:
			{
				b := atB(base, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n >> (atC(s.k, i).n & 63)
				putI(ra, int64(x))
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				putI(atA(base, j), int64(x&atC(s.k, j).n))
			}
		case fuseBAndKEqKJ:
			{
				b := atB(base, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n & atC(s.k, i).n
				putI(ra, int64(x))
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				if (x == atB15(s.k, j).n) == (j.b()>>15 != 0) {
					pc += int(j.sj())
				}
			}
		case fuseVarargCall:
			s.f.pc = int32(pc)
			if L.varSelect(s.f) {
				code, base = s.code, s.base
				pc = int(s.f.pc) + 1
				continue
			}
			L.vararg(fetched(s.code, s.f))
			s.base = unsafe.Pointer(&L.stack[s.f.base])
			goto refresh
		case fuseVarargReturn:
			pc++
			fn, nargs = s.f.base-s.f.nva, s.f.nva
			goto returnN
		case fuseMoveCall:
			cp(ra, atB(base, i))
			goto thenCall
		case fuseGetUpCall:
			cp(ra, s.cl.up(i.b()).v)
			goto thenCall
		case fuseLoadICall:
			putI(ra, int64(i.sj()))
			goto thenCall
		case fuseAddKCall:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n+c.n))
				} else {
					goto unfuse
				}
				goto thenCall
			}
		case fuseSubKCall:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n-c.n))
				} else {
					goto unfuse
				}
				goto thenCall
			}
		case fuseGetUpImmCall:
			{
				b := (*Value)(unsafe.Add(base, uintptr(uint8(i>>48))*valueSize))
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n + uint64(int16(i>>32))
				u := s.cl.up(uint32(uint8(i >> 16))).v
				if q := u.p; ra.p != q {
					ra.p = q
				}
				ra.n = u.n
				d := (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
				if d.p != unsafe.Pointer(&hInt) {
					d.p = unsafe.Pointer(&hInt)
				}
				d.n = x
				nret = int16(*(*instr)(unsafe.Add(code, (pc-1)<<3))>>56) - 1
				pc += 2
				nargs = 1
				goto enter
			}
		case fuseGetUpArgCall, fuseMoveArgCall:
			{
				u := (*Value)(unsafe.Add(base, uintptr(uint8(i>>16))*valueSize))
				if opcode(i) == fuseGetUpArgCall {
					u = s.cl.up(uint32(uint8(i >> 16))).v
				}
				nret = int16(i>>56) - 1
				cp(ra, u)
				cp((*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize)), (*Value)(unsafe.Add(base, uintptr(uint8(i>>48))*valueSize)))
				pc += 2
				nargs = 1
				goto enter
			}
		case fuseMoveMoveCall:
			{
				cp(ra, atB(base, i))
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				cp(atA(base, j), atB(base, j))
				goto thenCall
			}
		case fuseAddRet:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := b.n + c.n
					if f := s.f; f.dst == quickRet && f.nret == 1 {
						putI((*Value)(unsafe.Add(base, -int(valueSize))), int64(x))
						goto popFrame
					}
					putI(ra, int64(x))
				} else if b.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, b.flt()+c.flt())
				} else {
					goto unfuse
				}
				pc++
				goto return1
			}
		case fuseSubRet:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := b.n - c.n
					if f := s.f; f.dst == quickRet && f.nret == 1 {
						putI((*Value)(unsafe.Add(base, -int(valueSize))), int64(x))
						goto popFrame
					}
					putI(ra, int64(x))
				} else if b.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, b.flt()-c.flt())
				} else {
					goto unfuse
				}
				pc++
				goto return1
			}
		case fuseMulRet:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := b.n * c.n
					if f := s.f; f.dst == quickRet && f.nret == 1 {
						putI((*Value)(unsafe.Add(base, -int(valueSize))), int64(x))
						goto popFrame
					}
					putI(ra, int64(x))
				} else if b.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					putF(ra, float64(b.flt()*c.flt()))
				} else {
					goto unfuse
				}
				pc++
				goto return1
			}
		case fuseAddKRet:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) {
					x := b.n + c.n
					if f := s.f; f.dst == quickRet && f.nret == 1 {
						putI((*Value)(unsafe.Add(base, -int(valueSize))), int64(x))
						goto popFrame
					}
					putI(ra, int64(x))
				} else {
					goto unfuse
				}
				pc++
				goto return1
			}
		case fuseSubKRet:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p == unsafe.Pointer(&hInt) {
					x := b.n - c.n
					if f := s.f; f.dst == quickRet && f.nret == 1 {
						putI((*Value)(unsafe.Add(base, -int(valueSize))), int64(x))
						goto popFrame
					}
					putI(ra, int64(x))
				} else {
					goto unfuse
				}
				pc++
				goto return1
			}
		case fuseModKRet:
			{
				b, c := atB(base, i), atC(s.k, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				var x int64
				if (b.n|c.n)>>32 == 0 {
					x = int64(uint32(b.n) % uint32(c.n))
				} else {
					x = int64(b.n) % int64(c.n)
					if x < 0 {
						x += int64(c.n)
					}
				}
				putI(ra, x)
				pc++
				goto return1
			}
		case fuseGetUpRet:
			cp(ra, s.cl.up(i.b()).v)
			pc++
			goto return1
		case fuseGetFieldRet:
			{
				o := atB(base, i)
				if o.p != nil && (*hdr)(o.p).kind == KTable {
					t := (*Table)(o.p)
					if d := i.d(); d <= t.mask && t.node != nil {
						if n := nodeAt(t.node, d); n.key.p == atC(s.k, i).p && n.val.p != nil {
							cp(ra, &n.val)
							pc++
							goto return1
						}
					}
				}
				goto getField
			}
		case fuseLtKJRet:
			if ra.p != unsafe.Pointer(&hInt) {
				goto unfuse
			}
			if int64(ra.n) < int64(atB(s.k, i).n) {
				goto thenReturn1
			}
			pc += int(i.sj())
		case fuseEqKJRet:
			{
				b := atB(s.k, i)
				if ra.p != b.p {
					goto unfuse
				}
				if ra.n == b.n {
					goto thenReturn1
				}
				pc += int(i.sj())
			}
		case fuseFieldArith:
			{
				o := atB(base, i)
				if o.p == nil || (*hdr)(o.p).kind != KTable {
					goto unfuse
				}
				t := (*Table)(o.p)
				if i.d() > t.mask || t.node == nil {
					goto getField
				}
				n := nodeAt(t.node, i.d())
				if n.key.p != atC(s.k, i).p {
					goto getField
				}
				v := &n.val
				j := *(*instr)(unsafe.Add(code, pc<<3))
				c := atC(base, j)
				if v.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					if j.raw() == opSub {
						v.n -= c.n
					} else {
						v.n += c.n
					}
				} else if v.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					if j.raw() == opSub {
						*(*float64)(unsafe.Pointer(&v.n)) = v.flt() - c.flt()
					} else {
						*(*float64)(unsafe.Pointer(&v.n)) = v.flt() + c.flt()
					}
				} else {
					goto unfuse
				}
				cp(ra, v)
				pc += 2
			}
		case fuseNumFor:
			{
				step := (*Value)(unsafe.Add(unsafe.Pointer(ra), 2*valueSize))
				lim := (*Value)(unsafe.Add(unsafe.Pointer(ra), valueSize))
				cv := (*Value)(unsafe.Add(unsafe.Pointer(ra), 3*valueSize))
				if step.p == unsafe.Pointer(&hInt) {
					if lim.n == 0 {
						continue
					}
					lim.n--
					x := ra.n + step.n
					ra.n = x
					putI(cv, int64(x))
				} else {
					x := ra.flt() + step.flt()
					if step.flt() > 0 {
						if !(x <= lim.flt()) {
							continue
						}
					} else if !(lim.flt() <= x) {
						continue
					}
					putF(ra, x)
					putF(cv, x)
				}
				pc += int(i.sj())
				g.budget--
				if g.budget < 0 {
					s.f.pc = int32(pc)
					L.checkLimits()
					goto reload
				}
				if step.p == unsafe.Pointer(&hInt) && lim.n < numLoopMin {
					continue
				}
				s.f.pc = int32(pc)
				if n := L.numLoop(s.cl, pc-int(i.sj())-1, i, base); n >= 0 {
					s.f.pc = n
				}
				goto refresh
			}
		case fuseNumLoop:
			pc += int(i.sj())
			g.budget--
			if g.budget < 0 {
				s.f.pc = int32(pc)
				g.atLoop = true
				L.checkLimits()
				g.atLoop = false
				goto reload
			}
			s.f.pc = int32(pc)
			if n := L.numLoop(s.cl, pc-int(i.sj())-1, i, base); n >= 0 {
				s.f.pc = n
			}
			goto refresh
		case fuseFieldArithK:
			{
				o := at(base, i.b())
				if o.p == nil || (*hdr)(o.p).kind != KTable {
					goto unfuse
				}
				t := (*Table)(o.p)
				if i.d() > t.mask || t.node == nil {
					goto getField
				}
				n := nodeAt(t.node, i.d())
				if n.key.p != at(s.k, i.c()).p {
					goto getField
				}
				v := &n.val
				if v.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				j := *(*instr)(unsafe.Add(code, pc<<3))
				if j.raw() == opSubK {
					v.n -= at(s.k, j.c()).n
				} else {
					v.n += at(s.k, j.c()).n
				}
				putI(ra, int64(v.n))
				pc += 2
			}
		case fuseUpAdd:
			{
				u := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				c := at(base, j.c())
				if u.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := u.n + c.n
					u.n = x
					putI(ra, int64(x))
					pc += 2
					continue
				}
				if u.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					x := u.flt() + c.flt()
					putF(u, x)
					putF(ra, x)
					pc += 2
					continue
				}
				cp(ra, u)
			}
		case fuseUpAddK:
			{
				u := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				c := at(s.k, j.c())
				if u.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := u.n + c.n
					u.n = x
					putI(ra, int64(x))
					pc += 2
					continue
				}
				if u.p == unsafe.Pointer(&hFloat) && c.p == unsafe.Pointer(&hFloat) {
					x := u.flt() + c.flt()
					putF(u, x)
					putF(ra, x)
					pc += 2
					continue
				}
				cp(ra, u)
			}
		case fuseUpMul:
			{
				u := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				b := at(base, j.b())
				if u.p == unsafe.Pointer(&hInt) && b.p == unsafe.Pointer(&hInt) {
					putI(ra, int64(b.n*u.n))
					pc++
					continue
				}
				if u.p == unsafe.Pointer(&hFloat) && b.p == unsafe.Pointer(&hFloat) {
					putF(ra, b.flt()*u.flt())
					pc++
					continue
				}
				cp(ra, u)
			}
		case fuseUpIndex:
			{
				o := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				key := atC(base, j)
				if o.p == nil || (*hdr)(o.p).kind != KTable {
					goto getUp
				}
				t := (*Table)(o.p)
				var v *Value
				if x := key.n - 1; key.p == unsafe.Pointer(&hInt) && x < uint64(len(t.arr)) {
					v = (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
					if v.p == nil && t.meta != nil {
						goto getUp
					}
				} else if key.p != nil && (*hdr)(key.p).kind == KString && t.node != nil {
					if n := nodeAt(t.node, (*strObj)(key.p).hash&t.mask); n.key.p == key.p && (n.val.p != nil || t.meta == nil) {
						v = &n.val
					}
				}
				if v == nil {
					s.f.pc = int32(pc)
					v = t.lookup(key)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v == nil {
						goto getUp
					}
				}
				j = *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				if j.a() != i.a() {
					cp(ra, s.cl.up(i.b()).v)
				}
				cp(atA(base, j), v)
			}
		case fuseUpIndexTest:
			{
				o := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				key := atC(base, j)
				if o.p == nil || (*hdr)(o.p).kind != KTable {
					goto getUp
				}
				t := (*Table)(o.p)
				var v *Value
				if x := key.n - 1; key.p == unsafe.Pointer(&hInt) && x < uint64(len(t.arr)) {
					v = (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
					if v.p == nil && t.meta != nil {
						goto getUp
					}
				} else if key.p != nil && (*hdr)(key.p).kind == KString && t.node != nil {
					if n := nodeAt(t.node, (*strObj)(key.p).hash&t.mask); n.key.p == key.p && (n.val.p != nil || t.meta == nil) {
						v = &n.val
					}
				}
				if v == nil {
					s.f.pc = int32(pc)
					v = t.lookup(key)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v == nil {
						goto getUp
					}
				}
				pc++
				j = *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				if j.a() != i.a() {
					cp(ra, s.cl.up(i.b()).v)
				}
				if (v.p != nil && v.p != unsafe.Pointer(&hFalse)) == (j.b() != 0) {
					pc += int(j.sj())
				}
				cp(atA(base, j), v)
			}
		case fuseIndexTest:
			{
				o, key := atB(base, i), atC(base, i)
				if o.p == nil || (*hdr)(o.p).kind != KTable {
					goto unfuse
				}
				t := (*Table)(o.p)
				var v *Value
				if x := key.n - 1; key.p == unsafe.Pointer(&hInt) && x < uint64(len(t.arr)) {
					v = (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
					if v.p == nil && t.meta != nil {
						goto unfuse
					}
				} else if key.p != nil && (*hdr)(key.p).kind == KString && t.node != nil {
					if h := (*strObj)(key.p).hash; h != 0 {
						for n := nodeAt(t.node, h&t.mask); ; n = nodeAt(t.node, uint32(n.next)) {
							if n.key.p == key.p {
								if n.val.p != nil || t.meta == nil {
									v = &n.val
								}
								break
							}
							if n.next < 0 {
								break
							}
						}
					}
				}
				if v == nil {
					s.f.pc = int32(pc)
					v = t.lookup(key)
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v == nil {
						goto unfuse
					}
				}
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				if (v.p != nil && v.p != unsafe.Pointer(&hFalse)) == (j.b() != 0) {
					pc += int(j.sj())
				}
				cp(ra, v)
			}
		case fuseMulAdd:
			{
				b, c := atB(base, i), atC(base, i)
				var x float64
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						x = float64(b.flt() * c.flt())
					} else if c.p == unsafe.Pointer(&hInt) {
						x = float64(b.flt() * float64(int64(c.n)))
					} else {
						goto unfuse
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					x = float64(float64(int64(b.n)) * c.flt())
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := b.n * c.n
					i = *(*instr)(unsafe.Add(s.code, (pc-1)<<3))
					putI(atA(base, i), int64(x))
					code, base = s.code, s.base
					j := *(*instr)(unsafe.Add(code, pc<<3))
					o := at(base, j.b()+j.c()-uint32(uint8(i>>8)))
					if o.p == unsafe.Pointer(&hInt) {
						pc++
						putI(atA(base, j), int64(x+o.n))
					}
					continue
				} else {
					goto unfuse
				}
				i = *(*instr)(unsafe.Add(s.code, (pc-1)<<3))
				putF(atA(base, i), x)
				code, base = s.code, s.base
				j := *(*instr)(unsafe.Add(code, pc<<3))
				o := at(base, j.b()+j.c()-uint32(uint8(i>>8)))
				if o.p == unsafe.Pointer(&hFloat) {
					pc++
					putF(atA(base, j), x+o.flt())
				} else if o.p == unsafe.Pointer(&hInt) {
					pc++
					putF(atA(base, j), x+float64(int64(o.n)))
				}
			}
		case fuseMulKAdd:
			{
				b, c := atB(base, i), atC(s.k, i)
				var x float64
				if b.p == unsafe.Pointer(&hFloat) {
					if c.p == unsafe.Pointer(&hFloat) {
						x = float64(b.flt() * c.flt())
					} else if c.p == unsafe.Pointer(&hInt) {
						x = float64(b.flt() * float64(int64(c.n)))
					} else {
						goto unfuse
					}
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hFloat) {
					x = float64(float64(int64(b.n)) * c.flt())
				} else if b.p == unsafe.Pointer(&hInt) && c.p == unsafe.Pointer(&hInt) {
					x := b.n * c.n
					i = *(*instr)(unsafe.Add(s.code, (pc-1)<<3))
					putI(atA(base, i), int64(x))
					code, base = s.code, s.base
					j := *(*instr)(unsafe.Add(code, pc<<3))
					o := at(base, j.b()+j.c()-uint32(uint8(i>>8)))
					if o.p == unsafe.Pointer(&hInt) {
						pc++
						putI(atA(base, j), int64(x+o.n))
					}
					continue
				} else {
					goto unfuse
				}
				i = *(*instr)(unsafe.Add(s.code, (pc-1)<<3))
				putF(atA(base, i), x)
				code, base = s.code, s.base
				j := *(*instr)(unsafe.Add(code, pc<<3))
				o := at(base, j.b()+j.c()-uint32(uint8(i>>8)))
				if o.p == unsafe.Pointer(&hFloat) {
					pc++
					putF(atA(base, j), x+o.flt())
				} else if o.p == unsafe.Pointer(&hInt) {
					pc++
					putF(atA(base, j), x+float64(int64(o.n)))
				}
			}
		case fuseKDivRet:
			{
				b, c := atB(s.k, i), atC(base, i)
				var x, y float64
				if c.p == unsafe.Pointer(&hFloat) {
					y = c.flt()
				} else if c.p == unsafe.Pointer(&hInt) {
					y = float64(int64(c.n))
				} else {
					goto unfuse
				}
				if b.p == unsafe.Pointer(&hFloat) {
					x = b.flt()
				} else {
					x = float64(int64(b.n))
				}
				putF(ra, x/y)
				goto thenReturn1
			}
		case fuseUpPlus:
			{
				u := s.cl.up(i.b()).v
				j := *(*instr)(unsafe.Add(code, pc<<3))
				o := at(base, j.b()+j.c()-i.a())
				if u.p == unsafe.Pointer(&hInt) && o.p == unsafe.Pointer(&hInt) {
					x := u.n + o.n
					cp(ra, u)
					putI(atA(base, j), int64(x))
					pc++
				} else if u.p == unsafe.Pointer(&hFloat) && o.p == unsafe.Pointer(&hFloat) {
					x := u.flt() + o.flt()
					cp(ra, u)
					putF(atA(base, j), x)
					pc++
				} else {
					goto getUp
				}
			}
		case fuseAddSubK:
			{
				b, c := atB(base, i), atC(base, i)
				if b.p != unsafe.Pointer(&hInt) || c.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n + c.n
				putI(ra, int64(x))
				j := *(*instr)(unsafe.Add(code, pc<<3))
				pc++
				putI(atA(base, j), int64(x-atC(s.k, j).n))
			}
		case fuseSubKMul:
			{
				b := atB(base, i)
				if b.p != unsafe.Pointer(&hInt) {
					goto unfuse
				}
				x := b.n - atC(s.k, i).n
				putI(ra, int64(x))
				j := *(*instr)(unsafe.Add(code, pc<<3))
				o := at(base, j.b()+j.c()-uint32(uint8(i>>8)))
				if o.p == unsafe.Pointer(&hInt) {
					pc++
					putI(atA(base, j), int64(x*o.n))
				}
			}
		default:
			L.vmError("bad opcode")
			return
		}
	next:
		continue

	getUp:
		i = *(*instr)(unsafe.Add(s.code, (pc-1)<<3))
		cp(atA(base, i), s.cl.up(i.b()).v)
		continue

	unfuse:
		pc--
		{
			q := (*instr)(unsafe.Add(s.code, pc<<3))
			s.f.pc = int32(pc)
			*q = q.unfuse()
		}
		goto refresh

	refresh:
		pc = int(s.f.pc)
		code, base = s.code, s.base
		continue

	popFrame:
		{
			f := s.f
			(*sliceHeader)(unsafe.Pointer(&L.frames)).len--
			f = (*frame)(unsafe.Add(unsafe.Pointer(f), -int(frameSize)))
			s.f = f
			ccl := f.cl
			s.cl = ccl
			p := ccl.p
			code = unsafe.Pointer(unsafe.SliceData(p.Code))
			s.code = code
			s.k = unsafe.Pointer(unsafe.SliceData(p.K))
			base = unsafe.Add(unsafe.Pointer(unsafe.SliceData(L.stack)), uintptr(f.base)*valueSize)
			s.base = base
			pc = int(f.pc)
			continue
		}

	thenReturn1:
		i = *(*instr)(unsafe.Add(code, pc<<3))
		pc++
		ra = atA(base, i)
	return1:
		{
			f := s.f
			if f.dst == quickRet && f.nret == 1 {
				d := (*Value)(unsafe.Add(base, -int(valueSize)))
				x := ra.p
				d.n = ra.n
				if d.p != x {
					d.p = x
				}
				goto popFrame
			}
			if f.dst == quickRet && f.nret <= 0 {
				if f.nret != 0 {
					cp((*Value)(unsafe.Add(base, -int(valueSize))), ra)
					L.top = f.base
				}
				goto popFrame
			}
			n := len(L.frames) - 1
			if n <= from || f.cont != contCall {
				if n > from && f.cont <= contCond {
					c := (*frame)(unsafe.Add(unsafe.Pointer(f), -int(frameSize)))
					if f.cont == contStore {
						cp(&L.stack[f.dst], ra)
					} else if !ra.falsy() == f.want {
						c.pc += c.cl.p.Code[c.pc-1].sj()
					}
					L.unC()
					goto popFrame
				}
				if n == from && f.cont == contCall && f.nret == 1 {
					L.stack[f.fn] = *ra
					L.frames = L.frames[:n]
					return
				}
				f.pc = int32(pc)
				L.postReturn(f.base+int32(fetched(s.code, f).a()), 1)
				goto resync
			}
			caller := (*frame)(unsafe.Add(unsafe.Pointer(f), -int(frameSize)))
			if caller.cl == nil {
				f.pc = int32(pc)
				L.postReturn(f.base+int32(fetched(s.code, f).a()), 1)
				goto resync
			}
			sp := unsafe.Pointer(unsafe.SliceData(L.stack))
			d := unsafe.Add(sp, uintptr(f.fn)*valueSize)
			if want := f.nret; want == 1 {
				*(*Value)(d) = *ra
			} else if want != 0 {
				*(*Value)(d) = *ra
				if want < 0 {
					L.top = f.fn + 1
				} else {
					for j := uintptr(1); j < uintptr(want); j++ {
						*(*Value)(unsafe.Add(d, uintptr(j)*valueSize)) = Value{}
					}
				}
			}
			(*sliceHeader)(unsafe.Pointer(&L.frames)).len = n
			s.f = caller
			ccl := caller.cl
			s.cl = ccl
			p := ccl.p
			s.code = unsafe.Pointer(unsafe.SliceData(p.Code))
			code = s.code
			s.k = unsafe.Pointer(unsafe.SliceData(p.K))
			base = unsafe.Add(sp, uintptr(caller.base)*valueSize)
			s.base = base
			pc = int(caller.pc)
		}
		continue

	returnN:
		{
			f := s.f
			nf := len(L.frames) - 1
			caller := (*frame)(unsafe.Add(unsafe.Pointer(f), -int(frameSize)))
			if nf <= from || f.cont != contCall || nargs > 8 || caller.cl == nil {
				f.pc = int32(pc)
				L.postReturn(fn, nargs)
				goto resync
			}
			sp := unsafe.Pointer(unsafe.SliceData(L.stack))
			d, v := unsafe.Add(sp, uintptr(f.fn)*valueSize), unsafe.Add(sp, uintptr(fn)*valueSize)
			want := int32(f.nret)
			if want < 0 {
				want = nargs
				L.top = f.fn + nargs
			}
			j := int32(0)
			for ; j < want && j < nargs; j++ {
				cp((*Value)(unsafe.Add(d, uintptr(j)*valueSize)), (*Value)(unsafe.Add(v, uintptr(j)*valueSize)))
			}
			for ; j < want; j++ {
				*(*Value)(unsafe.Add(d, uintptr(j)*valueSize)) = Value{}
			}
			L.frames = L.frames[:nf]
			goto reload
		}

	thenCall:
		i = *(*instr)(unsafe.Add(code, pc<<3))
		pc++
		ra = atA(base, i)
	fastCall:
		nargs = int32(uint16(i>>16)) - 1
		nret = int16(i>>32) - 1
	enter:
		{
			f := s.f
			f.pc = int32(pc)
			fn = f.base + int32((uintptr(unsafe.Pointer(ra))-uintptr(base))/valueSize)
			if uintptr(unsafe.Pointer(f)) < L.lastFrame {
				f = (*frame)(unsafe.Add(unsafe.Pointer(f), frameSize))
				// Prefer the stale frame.cl pointer when it matches ra.p to break the load-dependency chain.
				ncl := f.cl
				if ncl == nil || unsafe.Pointer(ncl) != ra.p {
					if ra.p == nil || (*hdr)(ra.p).kind != KLuaFn {
						goto notLua
					}
					ncl = (*closure)(ra.p)
				}
				p := ncl.p
				if nargs == int32(p.NumParams) && uintptr(unsafe.Pointer(ra))+uintptr(p.room) <= L.stackEnd && g.budget > 0 {
					g.budget--
					(*sliceHeader)(unsafe.Pointer(&L.frames)).len++
					s.f = f
					if f.cl != ncl {
						f.cl = ncl
					}
					f.pc = 0
					f.base = fn + 1
					f.fn = fn
					f.nret = nret
					f.cont = contCall
					f.want = false
					f.prot = 0
					f.entry = false
					f.hasTBC = false
					f.tail = false
					f.dst = quickRet
					f.nva = 0
					s.cl = ncl
					code = unsafe.Pointer(unsafe.SliceData(p.Code))
					s.code = code
					s.k = unsafe.Pointer(unsafe.SliceData(p.K))
					base = unsafe.Add(unsafe.Pointer(ra), valueSize)
					s.base = base
					pc = 0
					continue
				}
			}
		notLua:
			if nargs < 0 {
				nargs = L.top - fn - 1
			}
			if ra.p != nil && (*hdr)(ra.p).kind == KGoFn && g.budget > 0 {
				g.budget--
				goto callGo
			}
		}

	call:
		g.budget--
		if g.budget < 0 {
			L.checkLimits()
			s.f = &L.frames[len(L.frames)-1]
			s.base = unsafe.Pointer(&L.stack[s.f.base])
			base = s.base
			ra = at(unsafe.Pointer(unsafe.SliceData(L.stack)), uint32(fn))
		}
		if ra.p != nil && (*hdr)(ra.p).kind == KLuaFn {
			ncl := (*closure)(ra.p)
			p := ncl.p
			nb := fn + 1
			np := int32(p.NumParams)
			nva := int32(0)
			if nargs > np && p.IsVararg {
				nva = nargs - np
				nb += nargs
			}
			if int(nb)+int(p.MaxStack)+stackSlack > len(L.stack) {
				L.grow(int(nb) + int(p.MaxStack) + stackSlack)
			}
			base = unsafe.Add(unsafe.Pointer(unsafe.SliceData(L.stack)), uintptr(nb)*valueSize)
			s.base = base
			if nva != 0 {
				src := unsafe.Add(unsafe.Pointer(unsafe.SliceData(L.stack)), uintptr(fn+1)*valueSize)
				for j := uintptr(0); j < uintptr(np); j++ {
					*(*Value)(unsafe.Add(base, uintptr(j)*valueSize)) = *(*Value)(unsafe.Add(src, uintptr(j)*valueSize))
				}
			} else {
				for j := nargs; j < np; j++ {
					*(*Value)(unsafe.Add(base, uintptr(j)*valueSize)) = Value{}
				}
			}
			n := len(L.frames)
			if n < cap(L.frames) && n < frameLimit {
				L.frames = L.frames[:n+1]
			} else {
				L.newFrameSlow()
			}
			f := (*frame)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(L.frames)), uintptr(n)*frameSize))
			s.f = f
			if f.cl != ncl {
				f.cl = ncl
			}
			f.pc = 0
			f.base = nb
			f.fn = fn
			f.nva = nva
			f.dst = 0
			f.nret = nret
			f.cont = contCall
			f.want = false
			f.prot = 0
			f.entry = false
			f.hasTBC = false
			f.tail = false
			s.cl = ncl
			s.code = unsafe.Pointer(unsafe.SliceData(p.Code))
			code = s.code
			s.k = unsafe.Pointer(unsafe.SliceData(p.K))
			pc = 0
			continue
		}
		if ra.p != nil && (*hdr)(ra.p).kind == KGoFn {
			goto callGo
		}
		if L.metaCall(fn, nargs) {
			nargs++
			if t := fn + nargs + 1; L.top < t {
				L.top = t
			}
			ra = at(unsafe.Pointer(unsafe.SliceData(L.stack)), uint32(fn))
			goto call
		}
		if !L.callable(fn) {
			goto resync
		}
		L.precall(fn, nargs, nret, contCall)
		goto resync

	callGo:
		{
			gf := (*goFunc)(ra.p)
			if gf.fast != nil && (nret == 1 || nret == -1) && gf.fast(ra, nargs) {
				if nret < 0 {
					L.top = fn + 1
				}
				goto refresh
			}
			if gf.multi != nil && gf.multi(L, fn, nargs, nret) {
				goto refresh
			}
			if gf.prot != 0 && L.pushProt(gf, fn, nargs, nret) {
				goto reload
			}
			if L.callGo(gf, fn, nargs, nret, contCall, 0, false, 0) {
				goto resync
			}
			s.f = &L.frames[len(L.frames)-1]
			s.base = unsafe.Pointer(&L.stack[s.f.base])
			base = s.base
			continue
		}

	getField:
		{
			i = *(*instr)(unsafe.Add(code, (pc-1)<<3))
			o := atB(base, i)
			s.f.pc = int32(pc)
			if o.p != nil && (*hdr)(o.p).kind == KTable {
				t := (*Table)(o.p)
				key := atC(s.k, i)
				if h := (*strObj)(key.p).hash; t.meta == nil || h == 0 || t.marks&strMark(h) != 0 {
					v, h := t.getStrFrom((*strObj)(key.p), i.d())
					code, base = s.code, s.base
					pc, i = int(s.f.pc), fetched(code, s.f)
					ra = atA(base, i)
					if v.p != nil || t.meta == nil {
						if h < 65536 {
							*(*instr)(unsafe.Add(s.code, (pc-1)<<3)) = i<<16>>16 | instr(h)<<48
						}
						*ra = v
						continue
					}
				}
				switch L.indexMiss(s.f, t, atC(s.k, i), i.a()) {
				case missDone:
					goto refresh
				case missPush:
					goto reload
				}
			}
			s.f.pc = int32(pc)
			L.slowGet(fetched(s.code, s.f))
			goto resync
		}

	arith:
	compare:
		s.f.pc = int32(pc)
		if cl, a, b, c := L.metaPair(s.f, i); cl != nil {
			p, f := cl.p, s.f
			fn = f.base + int32(f.cl.p.MaxStack)
			nf := len(L.frames)
			if p.NumParams <= 2 && !p.IsVararg && !L.trace && g.budget > 0 && nf < cap(L.frames) && nf < frameLimit && L.nGo+L.nC < cLimit &&
				int(fn)+1+max(int(p.MaxStack), 2)+stackSlack <= len(L.stack) {
				g.budget--
				L.nC++
				ra = at(unsafe.Pointer(unsafe.SliceData(L.stack)), uint32(fn))
				if ra.p != unsafe.Pointer(cl) {
					ra.p = unsafe.Pointer(cl)
				}
				ra.n = 0
				base = unsafe.Add(unsafe.Pointer(ra), valueSize)
				s.base = base
				cp(at(base, 0), a)
				cp(at(base, 1), b)
				(*sliceHeader)(unsafe.Pointer(&L.frames)).len = nf + 1
				f = (*frame)(unsafe.Add(unsafe.Pointer(f), frameSize))
				s.f = f
				if f.cl != cl {
					f.cl = cl
				}
				f.pc = 0
				f.base = fn + 1
				f.fn = fn
				f.nret = 1
				f.cont = c.cont
				f.want = c.want
				f.prot = 0
				f.entry = false
				f.hasTBC = false
				f.tail = false
				f.nva = 0
				f.dst = c.dst
				s.cl = cl
				code = unsafe.Pointer(unsafe.SliceData(p.Code))
				s.code = code
				s.k = unsafe.Pointer(unsafe.SliceData(p.K))
				pc = 0
				continue
			}
			if L.push2(f, cl, c.cont, c.dst, c.want, a, b) {
				goto reload
			}
		}
		if i = fetched(s.code, s.f); i.op() >= opEqJ && i.op() <= opGeKJ {
			L.slowCmp(i)
		} else {
			L.slowArith(i)
		}
		goto resync
	}
}

func (L *Thread) tailLua(f *frame, fn, nargs int32) {
	cl := L.stack[fn].lfn()
	p := cl.p
	if np := int32(p.NumParams); nargs == np && np <= 8 && f.base == f.fn+1 {
		if need := int(f.base) + int(p.MaxStack) + stackSlack; need > len(L.stack) {
			L.grow(need)
		}
		sp := unsafe.Pointer(unsafe.SliceData(L.stack))
		d, s := unsafe.Add(sp, uintptr(f.fn)*valueSize), unsafe.Add(sp, uintptr(fn)*valueSize)
		for k := uintptr(0); k <= uintptr(np); k++ {
			cp((*Value)(unsafe.Add(d, uintptr(k)*valueSize)), (*Value)(unsafe.Add(s, uintptr(k)*valueSize)))
		}
		if f.cl != cl {
			f.cl = cl
		}
		f.pc, f.nva, f.tail, f.hasTBC = 0, 0, true, false
		return
	}
	moveVals(L.stack, L.stack, f.fn, fn, nargs+1)
	if f.dst == quickRet {
		f.dst = 0
	}
	fn = f.fn
	nb, np := fn+1, int32(p.NumParams)
	f.nva = 0
	if p.IsVararg && nargs > np {
		f.nva = nargs - np
		nb += nargs
	}
	if need := int(nb) + int(p.MaxStack) + stackSlack; need > len(L.stack) {
		L.grow(need)
	}
	if f.nva != 0 {
		moveVals(L.stack, L.stack, nb, fn+1, np)
	} else {
		for j := nargs; j < np; j++ {
			L.stack[nb+j] = Value{}
		}
	}
	f.cl = cl
	f.base = nb
	f.pc = 0
	f.tail = true
	f.hasTBC = false
}

func (L *Thread) forPrep(ra *Value) bool {
	r := (*[4]Value)(unsafe.Pointer(ra))
	if r[0].isInt() && r[2].isInt() {
		init, step := r[0].int(), r[2].int()
		if step == 0 {
			L.vmError("'for' step is zero")
		}
		var lim int64
		if r[1].isInt() {
			lim = r[1].int()
		} else {
			y, ok := toNumber(r[1])
			if !ok {
				L.forError("limit", r[1])
			}
			x := toFloat(y)
			if step > 0 {
				x = math.Floor(x)
			} else {
				x = math.Ceil(x)
			}
			if y.isInt() {
				lim = y.int()
			} else if n, ok := num.FloatToInt(x); ok {
				lim = n
			} else if x > 0 {
				if step < 0 {
					return false
				}
				lim = math.MaxInt64
			} else { // NaN falls here to match PUC-Rio
				if step > 0 {
					return false
				}
				lim = math.MinInt64
			}
		}
		var n uint64
		if step > 0 {
			if init > lim {
				return false
			}
			n = (uint64(lim) - uint64(init)) / uint64(step)
		} else {
			if init < lim {
				return false
			}
			n = (uint64(init) - uint64(lim)) / (uint64(-(step + 1)) + 1)
		}
		r[1] = mkInt(int64(n))
		r[3] = r[0]
		return true
	}
	fl := func(v Value, what string) float64 {
		if v.isFloat() {
			return v.flt()
		}
		if !v.isInt() {
			n, ok := toNumber(v)
			if !ok {
				L.forError(what, v)
			}
			return toFloat(n)
		}
		return float64(v.int())
	}
	lim := fl(r[1], "limit")
	step := fl(r[2], "step")
	init := fl(r[0], "initial")
	if step == 0 {
		L.vmError("'for' step is zero")
	}
	// Match PUC-Rio comparison orientation so NaN does not skip the loop.
	if step > 0 && lim < init || !(step > 0) && init < lim {
		return false
	}
	r[0], r[1], r[2] = mkFloat(init), mkFloat(lim), mkFloat(step)
	r[3] = r[0]
	return true
}
