package oboro

const (
	hookCall = 1 << iota
	hookRet
	hookLine
)

type hookState struct {
	mask   int
	count  int64
	left   int64
	oldpc  int
	skipPC int
	in     bool
	frame  int
	first  int
	n      int
}

func (L *Thread) setHook(mask int, count int64) {
	h := L.hs
	if mask == 0 && count == 0 {
		if h != nil && h.in {
			h.mask, h.count = 0, 0
		} else {
			L.hs, L.trace = nil, false
		}
		return
	}
	if h == nil {
		h = &hookState{skipPC: -1}
		L.hs = h
	}
	h.mask, h.count, h.left = mask, count, count
	L.trace = !h.in
}

// Temporarily mark tsSuspended so execute exits and runOnce switches loops.
func (L *Thread) leaveLoop() {
	if L.status == tsRunning {
		L.status, L.leaving = tsSuspended, true
	}
}

func (L *Thread) endLeave() {
	if L.leaving {
		L.status, L.leaving = tsRunning, false
	}
}

func (L *Thread) fireHook(event string, line, first, n int) {
	h := L.hs
	top, at := L.top, L.freeTop()
	L.grow(int(at) + 3 + stackSlack)
	L.stack[at], L.stack[at+1], L.stack[at+2] = L.hook, mkStrObj(L.g.intern(event)), Value{}
	if line >= 0 {
		L.stack[at+2] = mkInt(int64(line))
	}
	h.in, h.frame, h.first, h.n = true, len(L.frames), first, n
	L.trace = false
	L.enter()
	_ = L.run(runCall, at, 2, 0, false)
	L.nGo--
	L.top = top
	L.hookDone()
}

func (L *Thread) hookDone() {
	h := L.hs
	if h == nil || !h.in || len(L.frames) > h.frame {
		return
	}
	h.in = false
	if h.mask == 0 && h.count == 0 {
		L.hs = nil
	}
	L.trace = L.hs != nil
}

func (L *Thread) isHook(i int) bool { return L.hs != nil && L.hs.in && L.hs.frame == i }

func (L *Thread) onCallLua() {
	h, i := L.hs, len(L.frames)-1
	f := &L.frames[i]
	p := f.cl.p
	h.oldpc, h.skipPC = 0, -1
	if p.IsVararg {
		h.oldpc = 1 // treat the instruction after opVarargPrep as a new line
	}
	if h.mask&hookCall == 0 {
		return
	}
	event := "call"
	if f.tail {
		event = "tail call"
	}
	f.pc++ // hooks observe the incremented pc
	L.fireHook(event, -1, 1, int(p.NumParams))
	L.frames[i].pc--
}

func (L *Thread) onReturn(first, n int32) {
	last := len(L.frames) - 1
	if L.hs.mask&hookRet != 0 {
		f := &L.frames[last]
		f.prot = 0 // a returning pcall no longer catches errors from the return hook
		top := L.top
		if f.cl != nil {
			L.top = first + n
		} else if f.top < first+n {
			f.top = first + n
		}
		L.fireHook("return", -1, int(first-f.base)+1, int(n))
		L.top = top
	}
	if h, c := L.hs, &L.frames[last-1]; h != nil && c.cl != nil {
		h.oldpc, h.skipPC = dbgPC(L, last-1), -1
		if f := &L.frames[last]; h.oldpc == int(c.pc) || f.cont == contDrop && f.dst > 0 { // <close> retries the same instruction
			h.skipPC = h.oldpc
		}
	}
}

func (L *Thread) traceExec(p *proto, pc int) {
	h := L.hs
	if h.skipPC == pc {
		h.skipPC = -1
		h.oldpc = pc
		return
	}
	h.skipPC = -1
	if h.count > 0 {
		if h.left--; h.left <= 0 {
			h.left = h.count
			L.fireHook("count", -1, 0, 0)
			if h = L.hs; h == nil {
				return
			}
		}
	}
	if h.mask&hookLine == 0 {
		return
	}
	old := h.oldpc
	if old >= len(p.Code) {
		old = 0
	}
	h.oldpc = pc
	line := func(pc int) int {
		if pc < len(p.Lines) {
			return int(p.Lines[pc])
		}
		return -1
	}
	if l := line(pc); pc <= old || l != line(old) {
		L.fireHook("line", l, 0, 0)
	}
}

func (L *Thread) executeHook(from int) {
	for {
		L.endLeave()
		if len(L.frames) <= from || L.status != tsRunning || !L.trace {
			return
		}
		f := L.curFrame()
		p, pc := f.cl.p, int(f.pc)
		i := p.Code[pc]
		f.pc++
		if i.op() != opVarargPrep && !L.hs.jumped(p, pc) {
			L.traceExec(p, pc)
		}
		L.step(i)
	}
}

func (h *hookState) jumped(p *proto, pc int) bool {
	op := p.Code[pc].op()
	if op == opTForCall {
		return h.oldpc >= 0 && h.oldpc < len(p.Code) && p.Code[h.oldpc].op() == opTForPrep
	}
	if op != opJmp && op != opLoop {
		return false
	}
	old := h.oldpc
	if h.skipPC == pc || old == pc || old == pc-1 || old < 0 || old >= len(p.Code) {
		return false
	}
	switch last := p.Code[old].op(); last {
	case opForPrep, opForLoop, opTForPrep, opTForLoop:
		return false
	default:
		return jumpsBySJ(last)
	}
}

func (L *Thread) spend() {
	if L.g.budget--; L.g.budget < 0 {
		L.checkLimits()
	}
}

func (L *Thread) step(i instr) {
	f := L.curFrame()
	R := L.stack[f.base:]
	K := f.cl.p.K
	a := i.a()
	ra := f.base + int32(a)
	switch op := i.op(); op {
	case opMove:
		R[a] = R[i.b()]
	case opLoadI:
		R[a] = mkInt(int64(i.sj()))
	case opLoadK:
		R[a] = K[i.sj()]
	case opLoadNil:
		clear(R[a : a+i.b()+1])
	case opLoadBool:
		R[a] = mkBool(i.b() != 0)
	case opGetUp:
		R[a] = *f.cl.ups()[i.b()].v
	case opSetUp:
		*f.cl.ups()[i.b()].v = R[a]
	case opGetGlobal, opGetField, opGetIndex, opGetInt, opSelf:
		L.slowGet(i)
	case opSetGlobal, opSetGlobalK, opSetField, opSetFieldK, opSetIndex, opSetIndexK, opSetInt:
		L.slowSet(i)
	case opNewTable:
		if b := i.b(); b&shapeBit != 0 {
			sh := f.cl.p.Shapes[b&^shapeBit]
			L.g.allocated += int64(shapedSize(len(sh.keys)))
			R[a] = mkTable(newShaped(sh))
		} else {
			L.g.allocated += 80 + int64(b)<<4 + int64(i.c())*40
			R[a] = mkTable(newTable(int(b), int(i.c())))
		}
	case opSetList:
		L.setList(i)
	case opClosure:
		R[a] = mkLua(L.newClosure(f.cl, f.cl.p.Protos[i.sj()], f.base))
	case opVararg:
		L.vararg(i)
	case opNot:
		R[a] = mkBool(R[i.b()].falsy())
	case opLen:
		L.slowLen(i)
	case opConcat:
		L.concatRange(i)
	case opJmp:
		f.pc += i.sj()
	case opLoop:
		f.pc += i.sj()
		L.g.atLoop = true
		L.spend()
		L.g.atLoop = false
	case opTest:
		if !R[a].falsy() == (i.b() != 0) {
			f.pc += i.sj()
		}
	case opTestSet:
		if b := R[i.b()&0xff]; !b.falsy() == (i.b()>>8 != 0) {
			R[a] = b
			f.pc += i.sj()
		}
	case opEqJ, opLtJ, opLeJ, opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ:
		L.slowCmp(i)
	case opCall, opTailCall:
		if op == opTailCall && f.hasTBC {
			f.hasTBC = false
			L.postReturn(ra, L.top-ra)
			return
		}
		nargs := int32(i.b()) - 1
		if nargs < 0 {
			nargs = L.top - ra - 1
		}
		if op == opCall {
			L.spend()
			L.checkCallable(ra)
			L.precall(ra, nargs, int16(i.c())-1, contCall)
			return
		}
		L.closeUps(f.base)
		L.spend()
		if L.stack[ra].kind() == KLuaFn {
			L.tailLua(f, ra, nargs)
			L.onCallLua()
			return
		}
		L.checkCallable(ra)
		oldNargs := nargs
		if nargs = L.tailMeta(ra, nargs); L.stack[ra].kind() == KLuaFn {
			L.tailLua(f, ra, nargs)
			L.onCallLua()
			return
		}
		f.pc--
		f.hasTBC = true
		if L.stack[ra].kind() == KGoFn {
			L.callGo(L.stack[ra].gfn(), ra, nargs, -1, contCall, 0, false, nargs-oldNargs)
		} else {
			L.precall(ra, nargs, -1, contCall)
		}
	case opReturn:
		n := int32(i.b()) - 1
		if n < 0 {
			n = L.top - ra
		}
		if i.c() != 0 {
			if f.hasTBC {
				L.top = ra + n
				if L.closeStep(f.base) {
					return
				}
			} else {
				L.closeUps(f.base)
			}
		}
		L.postReturn(ra, n)
	case opReturn0:
		L.postReturn(f.base, 0)
	case opReturn1:
		L.postReturn(ra, 1)
	case opForPrep:
		if !L.forPrep(&R[a]) {
			f.pc += i.sj()
		}
	case opForLoop:
		r := R[a : a+4]
		if r[2].isInt() {
			if r[1].n == 0 {
				return
			}
			r[1].n--
			r[0].n += r[2].n
		} else {
			x, step, lim := r[0].flt()+r[2].flt(), r[2].flt(), r[1].flt()
			if step > 0 && !(x <= lim) || !(step > 0) && !(lim <= x) {
				return
			}
			r[0] = mkFloat(x)
		}
		r[3] = r[0]
		f.pc += i.sj()
		L.spend()
	case opTForPrep:
		if !R[a+3].isNil() {
			L.markTBC(ra + 3)
		}
		f.pc += i.sj()
	case opTForCall:
		copy(R[a+4:a+7], R[a:a+3])
		L.spend()
		L.checkCallable(ra + 4)
		L.precall(ra+4, 2, int16(i.c()), contCall)
	case opTForLoop:
		if v := R[a+4]; !v.isNil() {
			R[a+2] = v
			f.pc += i.sj()
			L.spend()
		}
	case opClose:
		if f.hasTBC {
			L.top = f.base
			L.closeStep(ra)
		} else {
			L.closeUps(ra)
		}
	case opTBC:
		L.markTBC(ra)
	case opVarargPrep:
		if i.b() != 0 {
			L.varargPrep(i)
		}
	case opCheckGlobal:
		L.checkGlobal(i)
	default:
		if op < opAdd || op > opBNot {
			L.vmError("bad opcode")
		}
		L.slowArith(i)
	}
}
