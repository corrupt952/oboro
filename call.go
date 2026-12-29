package oboro

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"unsafe"
	"weak"
)

// frames[0] is always an empty sentinel frame (cl == nil, gf == nil) reusing:
//   dst  - yieldable only when dst == nGo (-1 on the main thread)
//   tail - true while running an xpcall error handler (relaxes stack limit)
//   want - true on a coroutine that died with an error

const (
	frameLimit  = 200000
	maxStackLen = 1000000
	stackSlack  = 24

	contPcall contKind = 10
	contFail  contKind = 11
	contNest  contKind = 12

	retProt  = -1 << 30
	retThrow = -1<<30 + 1
	retYield = -1
	retTurn  = -2
)

const (
	runCall = iota
	runFail
	runResume
	runProt
	runUnwind

	pickUnwind = -2
)

func (L *Thread) initThread(g *State, stack int) {
	L.kind = KThread
	L.g = g
	if stack < 32 {
		stack = 32
	}
	L.stack = make([]Value, stack)
	L.frames = make([]frame, 1, 4)
	f := &L.frames[0]
	f.base, f.top, f.dst = 1, 1, -1
	L.setBounds()
}

func (L *Thread) setBounds() {
	L.stackEnd = uintptr(unsafe.Pointer(unsafe.SliceData(L.stack))) + uintptr(len(L.stack))*valueSize
	L.lastFrame = uintptr(unsafe.Pointer(unsafe.SliceData(L.frames))) + uintptr(min(cap(L.frames), frameLimit)-1)*frameSize
}

func newCoroutine(g *State, f Value) *Thread {
	co := &Thread{hdr: hdr{KThread}, status: tsSuspended, g: g}
	if n := len(g.coFree); n > 0 {
		b := &g.coFree[n-1]
		co.stack, co.frames = b.stack, b.frames
		*b = coBuf{}
		g.coFree = g.coFree[:n-1]
		g.noteAlloc(threadBytes)
	} else {
		m := new(coMem)
		co.stack, co.frames = m.stack[:], m.frames[:1]
		g.noteAlloc(threadBytes + coMemBytes)
	}
	b := &co.frames[0]
	b.base, b.top, b.dst = 1, 1, -1
	co.stack[1] = f
	co.setBounds()
	if g.main.hs != nil {
		inheritHook(g, co)
	}
	return co
}

type coMem struct {
	stack  [coStack]Value
	frames [4]frame
}

type coBuf struct {
	stack  []Value
	frames []frame
}

const (
	coStack    = 40
	coFreeMax  = 64
	coStackMax = 128
)

func (L *Thread) recycle() {
	g := L.g
	if L.openUps != nil || len(L.tbc) != 0 || len(L.frames) != 1 ||
		len(L.stack) > coStackMax || cap(L.frames) > 16 || len(g.coFree) >= coFreeMax {
		return
	}
	if g.coDead == nil {
		g.coDead = []frame{{base: 1, top: 1, dst: -1}}
	}
	clear(L.stack)
	clear(L.frames[:cap(L.frames)])
	g.coFree = append(g.coFree, coBuf{L.stack, L.frames})
	L.stack, L.frames, L.top = nil, g.coDead[:1:1], 0
	L.stackEnd, L.lastFrame = 0, 0
}

func (L *Thread) nargs() int { return int(L.frames[len(L.frames)-1].nva) }

func (L *Thread) arg(i int) Value {
	f := &L.frames[len(L.frames)-1]
	if uint(i-1) >= uint(f.nva) {
		return Value{}
	}
	return L.stack[int(f.base)+i-1]
}

func (L *Thread) push(v Value) {
	f := &L.frames[len(L.frames)-1]
	t := int(f.top)
	if t >= len(L.stack) {
		L.grow(t + 1)
	}
	L.stack[t] = v
	f.top++
}

func (L *Thread) upval(i int) *Value {
	return &L.frames[len(L.frames)-1].gf.ups[i-1]
}

func (L *Thread) grow(n int) {
	if n <= len(L.stack) {
		return
	}
	lim := maxStackLen
	if len(L.frames) > 0 && L.frames[0].tail {
		lim += 100000
	}
	if n > lim {
		L.overflow()
	}
	sz := 2 * len(L.stack)
	if sz < n+stackSlack {
		sz = n + stackSlack
	}
	if len(L.stack) < bigStack && sz >= bigStack {
		c := &L.g.ext().gc
		c.big = append(c.big, weak.Make(L))
	}
	L.moveStack(sz, len(L.stack))
}

func (L *Thread) moveStack(sz, n int) {
	old := len(L.stack)
	if sz > old {
		delta := int64(sz-old) * int64(valueSize)
		if delta >= 1<<16 {
			L.checkAlloc(delta)
		}
		L.g.noteAlloc(delta)
	}
	ns := make([]Value, sz)
	copy(ns, L.stack[:n])
	L.stack = ns
	L.setBounds()
	for u := L.openUps; u != nil; u = u.next() {
		u.v = &ns[u.closed.n]
	}
}

func (L *Thread) openUpval(idx int32) (u, prev *upval) {
	i := uint64(idx)
	u = L.openUps
	for u != nil && u.closed.n > i {
		prev, u = u, u.next()
	}
	if u != nil && u.closed.n == i {
		return u, prev
	}
	return nil, prev
}

func (L *Thread) linkUpval(u, prev *upval, idx int32) {
	u.v, u.closed.n = &L.stack[idx], uint64(idx)
	if prev == nil {
		u.closed.p = unsafe.Pointer(L.openUps)
		L.openUps = u
	} else {
		u.closed.p = prev.closed.p
		prev.closed.p = unsafe.Pointer(u)
	}
}

func (L *Thread) findUpval(idx int32) *upval {
	u, prev := L.openUpval(idx)
	if u == nil {
		u = &upval{}
		L.g.noteAlloc(upvalBytes)
		L.linkUpval(u, prev, idx)
	}
	return u
}

func (L *Thread) closeUps(idx int32) {
	for u := L.openUps; u != nil && int(u.closed.n) >= int(idx); u = L.openUps {
		L.openUps = u.next()
		u.closed = *u.v
		u.v = &u.closed
	}
}

func (L *Thread) freeTop() int32 {
	f := &L.frames[len(L.frames)-1]
	t := f.top
	if f.cl != nil {
		t = f.base + int32(f.cl.p.MaxStack)
		if L.top > t && int(L.top) <= len(L.stack) {
			t = L.top
		}
	}
	return t
}

func (L *Thread) popTBC(idx, at int32, err Value) bool {
	n := len(L.tbc)
	if n == 0 || L.tbc[n-1] < idx {
		return false
	}
	i := L.tbc[n-1]
	L.tbc = L.tbc[:n-1]
	if at <= i {
		at = i + 1
	}
	L.closeUps(i)
	L.grow(int(at) + 3 + stackSlack)
	v := L.stack[i]
	// Leave nil if __close was removed so invocation raises inside the caller's handler.
	L.stack[at], L.stack[at+1], L.stack[at+2] = L.metaMethod(v, mmClose), v, err
	return true
}

const errInHandler = "error in error handling"

func (L *Thread) overflow() {
	if L.frames[0].tail {
		L.throw(mkStr(errInHandler))
	}
	L.errorf("stack overflow")
}

func (L *Thread) closeStep(idx int32) (again bool) {
	n := len(L.tbc)
	if n == 0 || L.tbc[n-1] < idx {
		L.closeUps(idx)
		if f := &L.frames[len(L.frames)-1]; n == 0 || L.tbc[n-1] < f.base {
			f.hasTBC = false
		}
		return false
	}
	at := L.freeTop()
	if i := L.tbc[n-1]; at <= i {
		at = i + 1
	}
	L.popTBC(idx, at, Value{})
	if m := L.stack[at]; m.kind() != KLuaFn && m.kind() != KGoFn && L.metaMethod(m, mmCall).isNil() {
		L.errorf("attempt to call a %s value (metamethod 'close')", L.objTypeName(m))
	}
	if L.top <= 0 {
		L.top = at
	}
	L.precallX(at, 2, 0, contDrop, L.top, false)
	return true
}

func (L *Thread) precall(fn, nargs int32, nret int16, cont contKind) bool {
	return L.precallX(fn, nargs, nret, cont, 0, false)
}

func (L *Thread) precallX(fn, nargs int32, nret int16, cont contKind, dst int32, want bool) bool {
	if cont != contCall && L.nGo+L.nC >= cLimit {
		L.cCheck()
	}
	v := L.stack[fn]
	for try := 0; ; try++ {
		switch v.kind() {
		case KLuaFn:
			L.pushLua(v.lfn(), fn, nargs, nret, cont, dst, want)
			if L.trace {
				L.onCallLua()
			}
			return true
		case KGoFn:
			return L.callGo(v.gfn(), fn, nargs, nret, cont, dst, want, int32(try))
		}
		if try >= 15 {
			L.opErrorf("'__call' chain too long")
		}
		m := L.metaMethod(v, mmCall)
		if m.isNil() {
			L.callError(v, cont)
		}
		L.grow(int(fn+nargs) + 2 + stackSlack)
		copy(L.stack[fn+1:fn+nargs+2], L.stack[fn:fn+nargs+1])
		L.stack[fn] = m
		nargs++
		v = m
	}
}

func (L *Thread) newFrame() *frame {
	n := len(L.frames)
	if n < cap(L.frames) && n < frameLimit {
		L.frames = L.frames[:n+1]
		return &L.frames[n]
	}
	return L.newFrameSlow()
}

//go:noinline
func (L *Thread) newFrameSlow() *frame {
	n := len(L.frames)
	if n >= frameLimit && (!L.frames[0].tail || n >= frameLimit+10000) {
		L.overflow()
	}
	oldCap := cap(L.frames)
	if oldCap == n {
		est := int64(max(oldCap, 4)) * int64(frameSize)
		if est >= 1<<16 {
			L.checkAlloc(est)
		}
	}
	L.frames = append(L.frames, frame{})
	if newCap := cap(L.frames); newCap > oldCap {
		L.g.noteAlloc(int64(newCap-oldCap) * int64(frameSize))
	}
	L.setBounds()
	return &L.frames[n]
}

func (L *Thread) pushLua(cl *closure, fn, nargs int32, nret int16, cont contKind, dst int32, want bool) {
	p := cl.p
	np := int32(p.NumParams)
	base := fn + 1
	nva := int32(0)
	if p.IsVararg {
		base += nargs
		if nargs > np {
			nva = nargs - np
		}
	}
	top := base + int32(p.MaxStack)
	if int(top)+stackSlack > len(L.stack) {
		L.grow(int(top) + stackSlack)
	}
	if p.IsVararg {
		k := nargs
		if k > np {
			k = np
		}
		copy(L.stack[base:base+k], L.stack[fn+1:fn+1+k])
		for ; k < np; k++ {
			L.stack[base+k] = Value{}
		}
	} else {
		for k := nargs; k < np; k++ {
			L.stack[base+k] = Value{}
		}
	}
	f := L.newFrame()
	f.init(cl, nil, base, fn, top, nret, nva, cont, want, dst)
	if cont != contCall {
		L.nC++
	}
	L.g.budget--
	if L.g.budget < 0 {
		L.checkLimits()
	}
}

// init writes pointers only when changed to avoid unnecessary write barriers.
func (f *frame) init(cl *closure, gf *goFunc, base, fn, top int32, nret int16, nva int32, cont contKind, want bool, dst int32) {
	if f.cl != cl {
		f.cl = cl
	}
	if f.gf != gf {
		f.gf = gf
	}
	f.pc, f.base, f.fn, f.top = 0, base, fn, top
	f.nret, f.nva, f.cont, f.want, f.dst = nret, nva, cont, want, dst
	f.prot, f.entry, f.hasTBC, f.tail = 0, false, false, false
}

func (L *Thread) callGo(gf *goFunc, fn, nargs int32, nret int16, cont contKind, dst int32, want bool, extra int32) bool {
	top := fn + 1 + nargs
	if int(top)+stackSlack > len(L.stack) {
		L.grow(int(top) + stackSlack)
	}
	f := L.newFrame()
	f.init(nil, gf, fn+1, fn, top, nret, nargs, cont, want, dst)
	f.pc = extra // Go frames have no bytecode PC; reuse pc for __call extra-arg count
	if cont != contCall {
		L.nC++
	}
	if L.trace && L.hs.mask&hookCall != 0 {
		L.fireHook("call", -1, 1, int(nargs))
	}
	if L.g.refCursor != nil && !gf.refIdx {
		L.g.refCursor = nil
	}
	if x := L.g.ext(); x.limited && (L.g.limits.deadline != 0 || x.ctx != nil) && !x.finOn && !gf.refIdx {
		x.goCalled = true
		x.ctxCaught = false
	}
	n := int32(gf.fn(L))
	if L.g.refCursor != nil && !gf.refIdx {
		L.g.refCursor = nil
	}
	if n < 0 {
		r := L.goSpecial(int(n))
		if L.trace {
			L.leaveLoop()
		}
		return r
	}
	last := len(L.frames) - 1
	first := L.frames[last].top - n
	if L.trace {
		L.finish(first, n)
		L.leaveLoop()
		return true
	}
	if cont != contCall {
		return L.finish(first, n)
	}
	L.frames = L.frames[:last]
	L.deliver(fn, first, n, nret)
	return false
}

// Forward copy: within one stack, callers must only shift downward.
func moveVals(d, s []Value, to, from, n int32) {
	if n > 8 {
		copy(d[to:to+n], s[from:from+n])
		return
	}
	for k := int32(0); k < n; k++ {
		cp(&d[to+k], &s[from+k])
	}
}

func (L *Thread) deliver(fn, first, n int32, nret int16) {
	st := L.stack
	if nret == 1 {
		if n > 0 {
			st[fn] = st[first]
		} else {
			st[fn] = Value{}
		}
		return
	}
	if nret < 0 {
		moveVals(st, st, fn, first, n)
		L.top = fn + n
		return
	}
	w := int32(nret)
	k := int32(0)
	for ; k < w && k < n; k++ {
		cp(&st[fn+k], &st[first+k])
	}
	for ; k < w; k++ {
		st[fn+k] = Value{}
	}
}

func (L *Thread) goSpecial(n int) bool {
	if n == retYield || n == retTurn {
		return true
	}
	if n == retProt {
		f := &L.frames[len(L.frames)-1]
		if L.bare {
			_ = L.run(runProt, 0, 0, 0, false)
			return true
		}
		pos := f.base + int32(f.prot) - 1
		return L.precallX(pos, f.top-pos-1, -1, contPcall, 0, false)
	}
	if n == retThrow {
		L.failTo(L.stack[L.frames[len(L.frames)-1].top-1])
		return true
	}
	return true
}

func (L *Thread) failTo(v Value) {
	pi := L.findProt(int(L.from))
	if pi < 0 {
		L.throw(v)
	}
	L.caught(v, pi)
	L.failStep()
}

func (L *Thread) raise(v Value) int {
	L.push(v)
	return retThrow
}

func (L *Thread) postReturn(first, n int32) { L.finish(first, n) }

func (L *Thread) finish(first, n int32) bool {
	for {
		if L.trace {
			L.onReturn(first, n)
		}
		last := len(L.frames) - 1
		f := &L.frames[last]
		L.frames = L.frames[:last]
		if f.cont != contCall {
			L.unC()
		}
		switch f.cont {
		case contCall, contNest:
			L.deliver(f.fn, first, n, f.nret)
			return false
		case contStore, contConcat:
			var v Value
			if n > 0 {
				v = L.stack[first]
			}
			L.stack[f.dst] = v
			return false
		case contCond:
			t := n > 0 && !L.stack[first].falsy()
			if t == f.want {
				c := &L.frames[last-1]
				c.pc += c.cl.p.Code[c.pc-1].sj()
			}
			return false
		case contDrop:
			if f.dst > 0 {
				L.top = f.dst
				L.frames[last-1].pc--
			}
			return false
		case contPcall:
			if p := &L.frames[last-1]; p.cont == contCall && !L.trace {
				L.frames = L.frames[:last-1]
				L.stack[p.fn] = Value{unsafe.Pointer(&hTrue), 0}
				if p.nret < 0 {
					L.deliver(p.fn+1, first, n, -1)
				} else if p.nret > 1 {
					L.deliver(p.fn+1, first, n, p.nret-1)
				}
				return false
			}
			if n == 0 {
				first = f.fn
			}
			first--
			n++
			L.stack[first] = mkBool(true)
		case contFail:
			return L.failStep()
		default:
			panic("lua: unknown continuation")
		}
	}
}

func (L *Thread) failStep() bool {
	f := &L.frames[len(L.frames)-1]
	slot := f.base + int32(f.prot) - 1
	if n := len(L.tbc); n > 0 && L.tbc[n-1] >= f.base {
		at := L.tbc[n-1] + 1
		f.top = at
		ev := L.stack[slot]
		if ev.isNil() {
			ev = mkStr("<no error object>")
		}
		L.popTBC(f.base, at, ev)
		return L.precallX(at, 2, 0, contFail, 0, false)
	}
	L.closeUps(f.base)
	L.stack[slot-1] = mkBool(false)
	if int(slot+1) < len(L.stack) {
		clear(L.stack[slot+1:])
	}
	L.top = slot + 1
	return L.finish(slot-1, 2)
}

func (L *Thread) callMetaRet(cont contKind, dst int32, want bool, f, a, b, c Value, n int32) bool {
	fr := &L.frames[len(L.frames)-1]
	at := fr.base + int32(fr.cl.p.MaxStack)
	if e := int(at) + 4 + stackSlack; e > len(L.stack) {
		L.grow(e)
	}
	st := L.stack[at : at+4]
	cp(&st[0], &f)
	cp(&st[1], &a)
	cp(&st[2], &b)
	if n > 2 {
		cp(&st[3], &c)
	}
	if f.p != nil && (*hdr)(f.p).kind == KLuaFn {
		if L.nGo+L.nC >= cLimit {
			L.cCheck()
		}
		L.pushLua(f.lfn(), at, n, 1, cont, dst, want)
		if L.trace {
			L.onCallLua()
		}
		return true
	}
	return L.precallX(at, n, 1, cont, dst, want)
}

func (L *Thread) enter() {
	if L.nGo+L.nC >= cLimit || L.nGo >= cLimit {
		L.cCheck()
	}
	L.nGo++
}

func (L *Thread) callAt(nargs, nret int) {
	fi := len(L.frames) - 1
	fn := L.frames[fi].top - int32(nargs) - 1
	L.enter()
	if nret > 0 {
		L.grow(int(fn) + nret + 1)
	}
	old, bare, from := L.from, L.bare, len(L.frames)
	L.from, L.bare = int32(from), true
	L.precallX(fn, int32(nargs), int16(nret), contCall, 0, false)
	if len(L.frames) > from {
		L.frames[from].entry = true
	}
	for L.endLeave(); len(L.frames) > from && L.status == tsRunning; L.endLeave() {
		if L.trace {
			L.executeHook(from)
		} else {
			L.execute(from)
		}
	}
	L.from, L.bare = old, bare
	L.nGo--
	if nret < 0 {
		L.frames[fi].top = L.top
	} else {
		L.frames[fi].top = fn + int32(nret)
	}
}

type luaCall struct {
	L    *Thread
	cl   *closure
	fn   int32
	from int
	old  int32
	bare bool
}

func (c *luaCall) begin(L *Thread, f Value) bool {
	if f.kind() != KLuaFn {
		return false
	}
	L.enter()
	c.L, c.cl, c.from, c.old, c.bare = L, f.lfn(), len(L.frames), L.from, L.bare
	c.fn = L.frames[c.from-1].top
	L.from, L.bare = int32(c.from), true
	return true
}

func (c *luaCall) end() {
	L := c.L
	L.from, L.bare = c.old, c.bare
	L.nGo--
	L.frames[c.from-1].top = c.fn
}

func (c *luaCall) call2(a, b Value) bool {
	L := c.L
	t := c.fn + 3
	if int(t) > len(L.stack) {
		L.grow(int(t))
	}
	s := L.stack[c.fn:t]
	s[0], s[1], s[2] = mkLua(c.cl), a, b
	L.frames[c.from-1].top = t
	p := c.cl.p
	top := c.fn + 1 + int32(p.MaxStack)
	if L.trace || p.IsVararg || int(p.NumParams) > 2 || int(top)+stackSlack > len(L.stack) || c.from >= cap(L.frames) {
		c.invoke(2)
		return !L.stack[c.fn].falsy()
	}
	L.frames = L.frames[:c.from+1]
	f := &L.frames[c.from]
	if f.cl != c.cl {
		f.cl = c.cl
	}
	if f.gf != nil {
		f.gf = nil
	}
	f.pc, f.base, f.fn, f.top = 0, c.fn+1, c.fn, top
	f.nret, f.nva, f.cont, f.want, f.dst = 1, 0, contCall, false, 0
	f.prot, f.entry, f.hasTBC, f.tail = 0, true, false, false
	L.g.budget--
	if L.g.budget < 0 {
		L.checkLimits()
	}
	L.execute(c.from)
	if L.leaving || len(L.frames) > c.from {
		c.finish()
	}
	return !L.stack[c.fn].falsy()
}

func (c *luaCall) invoke(nargs int32) {
	L := c.L
	L.pushLua(c.cl, c.fn, nargs, 1, contCall, 0, false)
	L.frames[c.from].entry = true
	if L.trace {
		L.onCallLua()
	} else {
		L.execute(c.from)
	}
	c.finish()
}

func (c *luaCall) finish() {
	L := c.L
	for L.endLeave(); len(L.frames) > c.from; L.endLeave() {
		if L.trace {
			L.executeHook(c.from)
		} else {
			L.execute(c.from)
		}
	}
}

func (L *Thread) call(f Value, args ...Value) []Value {
	fi := len(L.frames) - 1
	old, ltop := L.frames[fi].top, L.top
	at := L.freeTop()
	L.frames[fi].top = at
	L.push(f)
	for _, a := range args {
		L.push(a)
	}
	L.callAt(len(args), -1)
	res := append([]Value(nil), L.stack[at:L.frames[fi].top]...)
	L.frames[fi].top, L.top = old, ltop
	return res
}

func (L *Thread) pcallAt(nargs, nret int) (err *Error) {
	fi := len(L.frames) - 1
	fn := L.frames[fi].top - int32(nargs) - 1
	ngo, nc, status, cur, from, bare := L.nGo, L.nC, L.status, L.g.cur, L.from, L.bare
	defer func() {
		if r := recover(); r != nil {
			L.dropResumed()
			L.frames = L.frames[:fi+1]
			L.frames[fi].top = fn
			L.nGo, L.nC, L.status, L.g.cur, L.from, L.bare = ngo, nc, status, cur, from, bare
			L.tbc = trimTBC(L.tbc, fn)
			L.closeUps(fn)
			if e, ok := r.(*Error); ok {
				err = e
				err.msg = errText(err.Value)
				return
			}
			ip, ok := r.(*internalPanic)
			if !ok {
				ip = &internalPanic{r, debug.Stack()}
			}
			m := ip.Error()
			err = &Error{Value: mkStr(m), msg: m, Traceback: string(ip.stack)}
		}
	}()
	L.status = tsRunning
	L.g.cur = L
	if m := L.cFull(); m != "" {
		L.frames[fi].top = fn
		return &Error{Value: mkStr(m), msg: m}
	}
	L.nGo++
	if nret > 0 {
		L.grow(int(fn) + nret + 1)
	}
	err = L.run(runCall, fn, int32(nargs), int16(nret), true)
	if err != nil {
		L.dropResumed()
		L.explain(err)
		L.cut(fi + 1)
		L.hookDone()
		L.frames[fi].top = fn
		err = L.closeAll(fn, err, true)
		err.msg = errText(err.Value)
	} else if nret < 0 {
		L.frames[fi].top = L.top
	} else {
		L.frames[fi].top = fn + int32(nret)
	}
	L.nGo, L.status, L.g.cur = ngo, status, cur
	return err
}

func (L *Thread) dropResumed() {
	for t := L.g.cur; t != nil && t != L; {
		up := t.parent
		t.status, t.parent, t.inline = tsDead, nil, 0
		t = up
	}
	L.g.cur, L.status = L, tsRunning
}

func trimTBC(t []int32, idx int32) []int32 {
	for len(t) > 0 && t[len(t)-1] >= idx {
		t = t[:len(t)-1]
	}
	return t
}

func (L *Thread) closeAll(idx int32, e *Error, explain bool) *Error {
	nf := len(L.frames)
	for len(L.tbc) > 0 && L.tbc[len(L.tbc)-1] >= idx {
		at := L.tbc[len(L.tbc)-1] + 1
		var v Value
		if e != nil {
			v = e.Value
			if v.isNil() {
				v = mkStr("<no error object>")
			}
		}
		L.popTBC(idx, at, v)
		if err := L.run(runCall, at, 2, 0, true); err != nil {
			if explain && err.msg != limitMark {
				L.explain(err)
			}
			L.cut(nf)
			if err.msg == limitMark && L != L.g.main {
				panic(err)
			}
			e = err
		}
	}
	L.closeUps(idx)
	return e
}

// limitMark marks non-catchable step/time limit errors in Error.msg so pcall lets them propagate to Go.
const limitMark = "\x00limit"

func (L *Thread) throwLimit(v Value, cause error) {
	panic(&Error{Value: v, msg: limitMark, cause: cause})
}

type internalPanic struct {
	val   any
	stack []byte
}

func (p *internalPanic) Error() string { return fmt.Sprintf("lua: internal error: %v", p.val) }

func (L *Thread) run(mode int, fn, nargs int32, nret int16, all bool) *Error {
	from := len(L.frames)
	if mode == runResume {
		from = 1
	} else if mode == runProt {
		from--
	}
	ngo, old, bare := L.nGo, L.from, L.bare
	for {
		L.from, L.bare = int32(from), false
		err, pi := L.runOnce(mode, from, fn, nargs, nret, all)
		if err == nil {
			L.from, L.bare = old, bare
			return nil
		}
		L.nGo = ngo
		if pi == pickUnwind {
			mode = runUnwind
			continue
		}
		if pi < 0 {
			L.from, L.bare = old, bare
			return err
		}
		L.caught(err.Value, pi)
		mode = runFail
	}
}

func (L *Thread) runOnce(mode, from int, fn, nargs int32, nret int16, all bool) (err *Error, pi int) {
	done := false
	defer func() {
		L.g.refCursor = nil
		if done {
			return
		}
		inner := L.hasInline()
		pi = L.findProt(from)
		if pi < 0 && !all && !inner {
			return
		}
		r := recover()
		L.g.atLoop = false
		if e, ok := r.(*Error); ok {
			if inner && e.msg != limitMark {
				L.g.cur.err = e.Value
				err, pi = e, pickUnwind
				return
			}
			if e.msg == limitMark {
				if inner {
					L.dropInline()
				}
				if !all {
					panic(e)
				}
				pi = -1
			}
			err = e
			return
		}
		if ip, ok := r.(*internalPanic); ok {
			panic(ip)
		}
		panic(&internalPanic{r, debug.Stack()})
	}()
	switch mode {
	case runCall:
		L.precallX(fn, nargs, nret, contCall, 0, false)
		if len(L.frames) > from {
			L.frames[from].entry = true
		}
	case runProt:
		L.goSpecial(retProt)
	case runFail:
		L.failStep()
	case runResume:
		L.finish(fn, nargs)
	case runUnwind:
		L.g.cur.unwind()
	}
	L.endLeave()
	for len(L.frames) > from && (L.status == tsRunning || L.status == tsNormal) {
		if L.trace && L.status == tsRunning {
			L.executeHook(from)
		} else {
			L.execute(from)
		}
		L.endLeave()
	}
	done = true
	return nil, -1
}

func (L *Thread) findProt(from int) int {
	for i := len(L.frames) - 1; i >= from; i-- {
		if L.frames[i].prot != 0 {
			return i
		}
	}
	return -1
}

func (L *Thread) caught(v Value, pi int) {
	if v.kind() == KUserdata {
		if err, ok := v.ud().data.(error); ok && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
			x := L.g.ext()
			if x.limited && L.g.matchesExpiredErr(x, err) {
				x.ctxCaught = true
			}
		}
	}
	f := L.frames[pi]
	if f.prot == 2 {
		v = L.handleErr(L.stack[f.base], v)
	}
	if v.isNil() {
		v = mkStr("<no error object>")
	}
	L.cut(pi + 1)
	if L.yieldable() { // inside a coroutine, PUC-Rio resets C-call depth upon resume
		L.nC = 0
	}
	L.hookDone()
	L.stack[f.base+int32(f.prot)-1] = v
}

func (L *Thread) handleErr(h, e Value) Value {
	old := L.frames[0].tail
	L.frames[0].tail = true
	nf, ngo := len(L.frames), L.nGo
	defer func() {
		L.nGo = ngo
		L.frames[0].tail = old
	}()
	res := mkStr(errInHandler)
	for full := false; ; {
		if m := L.cFull(); m == errInHandler {
			break
		} else if L.nGo++; m != "" && !full {
			e, full = mkStr(m), true
			continue
		}
		i := L.nGo
		at := L.freeTop()
		L.grow(int(at) + 2 + stackSlack)
		L.stack[at], L.stack[at+1] = h, e
		err := L.run(runCall, at, 1, 1, true)
		if err == nil {
			res = L.stack[at]
			break
		}
		if err.msg == limitMark {
			panic(err)
		}
		L.nGo = i
		e = err.Value
		if e.isStr() && strings.HasSuffix(e.str(), errInHandler) {
			break
		}
	}
	L.cut(nf)
	return res
}

func (L *Thread) pushProt(gf *goFunc, fn, nargs int32, nret int16) bool {
	pr := int32(gf.prot)
	if nargs < pr || L.bare || L.nGo+L.nC >= cLimit {
		return false
	}
	v := L.stack[fn+1]
	if v.p == nil || (*hdr)(v.p).kind != KLuaFn {
		return false
	}
	if pr == 2 {
		h := L.stack[fn+2]
		if !isFunc(h) {
			return false
		}
		L.stack[fn+1], L.stack[fn+2] = h, v
	}
	top := fn + 1 + nargs
	if int(top)+stackSlack > len(L.stack) {
		L.grow(int(top) + stackSlack)
	}
	f := L.newFrame()
	f.init(nil, gf, fn+1, fn, top, nret, nargs, contCall, false, 0)
	f.prot = gf.prot
	L.pushLua(v.lfn(), fn+pr, nargs-pr, -1, contPcall, 0, false)
	return true
}

func goPcall(L *Thread) int {
	if L.nargs() < 1 {
		L.argError(1, "value expected")
	}
	L.frames[len(L.frames)-1].prot = 1
	return retProt
}

func goXpcall(L *Thread) int {
	if k := L.arg(2).kind(); k != KLuaFn && k != KGoFn {
		L.typeError(2, "function")
	}
	f := &L.frames[len(L.frames)-1]
	st := L.stack
	st[f.base], st[f.base+1] = st[f.base+1], st[f.base]
	f.prot = 2
	return retProt
}

func (L *Thread) yieldable() bool {
	if L.status == tsSuspended {
		return L != L.g.main
	}
	return L.frames[0].dst == L.nGo
}

func (L *Thread) yield(n int) int {
	if !L.yieldable() {
		if L == L.g.main {
			L.throw(mkStr("attempt to yield from outside a coroutine"))
		}
		L.throw(mkStr("attempt to yield across a C-call boundary"))
	}
	L.frames[len(L.frames)-1].nva = int32(n)
	L.status = tsSuspended
	return retYield
}

func (L *Thread) resume(co *Thread, nargs int) (ok bool, nres int) {
	fi := len(L.frames) - 1
	first := L.frames[fi].top - int32(nargs)
	fail := func(m string) (bool, int) {
		L.frames[fi].top = first
		L.push(mkStr(m))
		return false, 1
	}
	if co.status == tsDead {
		return fail("cannot resume dead coroutine")
	}
	if co.status != tsSuspended {
		return fail("cannot resume non-suspended coroutine")
	}
	if L.cDepth() >= cLimit {
		return fail("C stack overflow")
	}
	mode, at := runCall, int32(2)
	if len(co.frames) > 1 {
		mode, at = runResume, co.frames[len(co.frames)-1].base
	}
	if e := int(at) + nargs + stackSlack; e > len(co.stack) {
		if e > maxStackLen {
			return fail("too many arguments to resume")
		}
		co.grow(e)
	}
	moveVals(co.stack, L.stack, at, first, int32(nargs))
	L.frames[fi].top = first

	L.status = tsNormal
	co.status = tsRunning
	co.parent = L
	co.nGo, co.nC = L.cDepth()+1, 0
	co.frames[0].dst = co.nGo
	L.g.cur = co
	var err *Error
	if mode == runCall {
		err = co.run(runCall, 1, int32(nargs), -1, true)
	} else {
		err = co.run(runResume, at, int32(nargs), 0, true)
	}
	L.g.cur = L
	L.status = tsRunning
	co.parent = nil
	if err != nil {
		if err.msg == limitMark {
			co.status = tsDead
			panic(err)
		}
		co.status = tsDead
		ev := err.Value
		if ev.isNil() {
			ev = mkStr("<no error object>")
		}
		co.err = ev
		co.frames[0].want = true
		L.push(ev)
		return false, 1
	}
	var a, n int32
	if co.status == tsSuspended {
		f := &co.frames[len(co.frames)-1]
		n = f.nva
		a = f.top - n
	} else {
		co.status = tsDead
		a = 1
		n = co.top - 1
	}
	if e := int(first+n) + stackSlack; e > len(L.stack) {
		L.grow(e)
	}
	moveVals(L.stack, co.stack, first, a, n)
	L.frames[fi].top = first + n
	if co.status == tsDead {
		co.recycle()
	}
	return true, int(n)
}

func (L *Thread) closeThread(co *Thread) (ok bool, err Value) {
	failed := co.frames[0].want
	if len(co.tbc) > 0 && L.cDepth() >= cLimit {
		co.tbc, co.status = co.tbc[:0], tsDead
		return false, mkStr("C stack overflow")
	}
	e := co.err
	co.frames, co.nC = co.frames[:1], 0
	co.frames[0].want = false
	co.frames[0].dst = -1
	co.err = Value{}
	if len(co.tbc) > 0 {
		cur, st, ngo := L.g.cur, L.status, L.nGo
		defer func() {
			L.g.cur, L.status, L.nGo = cur, st, ngo
			co.parent, co.status, co.tbc = nil, tsDead, co.tbc[:0]
		}()
		L.status = tsNormal
		co.status = tsRunning
		co.parent = L
		co.nGo = L.cDepth() + 1
		L.g.cur = co
		var ce *Error
		if failed {
			ce = &Error{Value: e}
		}
		if ce = co.closeAll(1, ce, false); ce != nil {
			e, failed = ce.Value, true
		}
	} else {
		co.closeUps(1)
	}
	co.status = tsDead
	if failed && e.isNil() {
		e = mkStr("<no error object>")
	}
	return !failed, e
}
