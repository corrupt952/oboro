package oboro

func newThread(L *Thread, f Value) *Thread { return newCoroutine(L.g, f) }

const (
	inlineResume = 1 + iota
	inlineWrap
)

func goResume(L *Thread) int {
	co := coArg(L)
	if L.enterCo(co, L.frames[len(L.frames)-1].nva-1, inlineResume) {
		return retTurn
	}
	ok, n := L.resume(co, L.nargs()-1)
	f := &L.frames[len(L.frames)-1]
	L.stack[f.base] = mkBool(ok)
	return n + 1
}

func goYield(L *Thread) int { return L.yield(L.nargs()) }

func goWrapCall(L *Thread) int {
	co := L.upval(1).thr()
	if L.enterCo(co, L.frames[len(L.frames)-1].nva, inlineWrap) {
		return retTurn
	}
	ok, n := L.resume(co, L.nargs())
	if !ok {
		L.wrapFail(co)
	}
	return n
}

func (L *Thread) wrapFail(co *Thread) {
	f := &L.frames[len(L.frames)-1]
	err := L.stack[f.top-1]
	if co.status == tsDead && co.frames[0].want {
		if ok, e := L.closeThread(co); !ok {
			err = e
		}
	}
	if err.isStr() && err.p != memLimitErr.p { // preserve memLimitErr pointer identity
		err = mkStr(L.where(1) + err.str())
	}
	L.throw(err)
}

func (L *Thread) enterCo(co *Thread, nargs int32, how uint8) bool {
	if co.status != tsSuspended || L.bare || L.trace || L.cDepth() >= cLimit {
		return false
	}
	at, nf := int32(2), len(co.frames)
	if nf > 1 {
		at = co.frames[nf-1].base
	}
	if e := int(at+nargs) + stackSlack; e > len(co.stack) {
		if e > maxStackLen {
			return false
		}
		co.grow(e)
	}
	f := &L.frames[len(L.frames)-1]
	f.top -= nargs
	first := f.top

	L.status, co.status = tsNormal, tsRunning
	co.parent = L
	co.nGo, co.nC = L.cDepth()+1, 0
	co.frames[0].dst = co.nGo
	co.from, co.bare, co.inline = 1, false, how
	L.g.cur = co
	if nf > 1 {
		co.receive(L.stack, at, first, nargs, false)
		return true
	}
	moveVals(co.stack, L.stack, at, first, nargs)
	co.precallX(1, nargs, -1, contCall, 0, false)
	if len(co.frames) > 1 {
		co.frames[1].entry = true
	}
	return true
}

func (L *Thread) turn() *Thread {
	if L.status == tsNormal {
		L = L.g.cur
	}
	if L.status == tsSuspended && !L.leaving && L.inline != 0 {
		L = L.leaveCo()
	}
	if L.status == tsRunning && !L.trace && len(L.frames) > int(L.from) {
		return L
	}
	for {
		if L.status == tsNormal {
			L = L.g.cur
		}
		ours := L.inline != 0 && L.from == 1
		switch {
		case L.leaving && !ours:
			return nil
		case L.leaving:
			L.endLeave()
		case L.status == tsRunning && len(L.frames) > int(L.from):
			if !L.trace {
				return L
			}
			if !ours {
				L.leaveLoop()
				return nil
			}
			L.executeHook(1)
		case !ours:
			return nil
		default:
			L = L.leaveCo()
		}
	}
}

func (L *Thread) leaveCo() *Thread {
	p, how := L.parent, L.inline
	L.parent, L.inline = nil, 0
	p.status = tsRunning
	L.g.cur = p
	a, n := int32(1), L.top-1
	if L.status == tsSuspended {
		f := &L.frames[len(L.frames)-1]
		n = f.nva
		a = f.top - n
	} else {
		L.status = tsDead
	}
	f := &p.frames[len(p.frames)-1]
	first := f.top
	if e := int(first+n) + stackSlack; e > len(p.stack) {
		p.grow(e)
	}
	if how == inlineResume {
		first--
	}
	p.receive(L.stack, first, a, n, how == inlineResume)
	if L.status == tsDead {
		L.recycle()
	}
	return p
}

func (L *Thread) receive(src []Value, at, a, n int32, ok bool) {
	last := len(L.frames) - 1
	f := &L.frames[last]
	if f.cont != contCall || f.nret < 0 || n > 8 || L.trace {
		if ok {
			L.stack[at] = mkBool(true)
			moveVals(L.stack, src, at+1, a, n)
			n++
		} else {
			moveVals(L.stack, src, at, a, n)
		}
		f.top = at + n
		L.finish(at, n)
		return
	}
	L.frames = L.frames[:last]
	d := L.stack[f.fn : f.fn+int32(f.nret)]
	if ok && len(d) > 0 {
		t := mkBool(true)
		cp(&d[0], &t)
		d = d[1:]
	}
	s := src[a : a+n]
	for i := range d {
		if i < len(s) {
			cp(&d[i], &s[i])
		} else {
			d[i] = Value{}
		}
	}
}

func (L *Thread) hasInline() bool {
	c := L.g.cur
	for c != L && c != nil && c.inline != 0 {
		c = c.parent
	}
	return c == L && L.g.cur != L
}

func (L *Thread) dropInline() {
	for c := L.g.cur; c != L; {
		p := c.parent
		c.status, c.parent, c.inline = tsDead, nil, 0
		p.status = tsRunning
		c = p
	}
	L.g.cur = L
}

func (L *Thread) unwind() {
	v := L.err
	L.nGo, L.from, L.bare = L.frames[0].dst, 1, false
	L.status, L.leaving = tsRunning, false
	if pi := L.findProt(1); pi >= 0 {
		L.err = Value{}
		L.caught(v, pi)
		L.failStep()
		return
	}
	p, how := L.parent, L.inline
	L.status, L.parent, L.inline = tsDead, nil, 0
	if v.isNil() {
		v = mkStr("<no error object>")
	}
	L.err = v
	L.frames[0].want = true
	p.status = tsRunning
	L.g.cur = p
	p.push(v)
	if how == inlineWrap {
		p.wrapFail(L)
	}
	base := p.frames[len(p.frames)-1].base
	p.stack[base] = mkBool(false)
	p.finish(base, 2)
}

func goCoClose(L *Thread) int {
	co := L
	if L.nargs() > 0 {
		co = coArg(L)
	}
	if co == L.g.main {
		L.errorf("cannot close main thread")
	}
	if co == L {
		if !L.yieldable() {
			L.errorf("cannot close a running coroutine")
		}
		L.frames[0].dst = -1
		ce := L.closeAll(1, nil, true)
		L.frames, L.nC = L.frames[:1], 0
		L.top = 1
		L.status = tsDead
		if ce != nil {
			L.err = ce.Value
			L.frames[0].want = true
			panic(ce)
		}
		if L.inline != 0 {
			return retTurn
		}
		return retYield
	}
	if co.status == tsRunning || co.status == tsNormal {
		s := "running"
		if co.status == tsNormal {
			s = "normal"
		}
		L.errorf("cannot close a %s coroutine", s)
	}
	ok, e := L.closeThread(co)
	L.push(mkBool(ok))
	if ok {
		return 1
	}
	L.push(e)
	return 2
}
