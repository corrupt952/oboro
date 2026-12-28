package syntax

// Track register watermarks to match PUC-Rio Lua 5.5's single-pass register limit errors.

const maxRegisters = 255

func (p *parser) setRoom() {
	if p.count {
		p.room = -1 << 30
	} else {
		p.room = maxRegisters - 10 + len(p.scratch) - int(p.fn().declared)
	}
}

func (p *parser) tight() {
	if !p.count {
		panic(errRecount)
	}
	p.level--
	p.enter()
}

func (p *parser) reserve(n int32) {
	p.regs += n
	if p.regs > maxRegisters {
		p.limitError(p.fn(), "registers", maxRegisters)
	}
}

func (p *parser) plain(e NodeID) NodeID {
	for {
		n := &p.t.Nodes[e]
		if n.Kind != KindAnd && n.Kind != KindOr || !p.always(NodeID(n.A), n.Kind == KindAnd) {
			return e
		}
		e = NodeID(n.B)
	}
}

func (p *parser) always(e NodeID, want bool) bool { return p.t.Always(e, want) }

func (t *Tree) Always(e NodeID, want bool) bool {
	n := &t.Nodes[e]
	switch n.Kind {
	case KindNil, KindFalse:
		return !want
	case KindTrue, KindInt, KindFloat, KindString:
		return want
	case KindAnd, KindOr:
		return t.Always(NodeID(n.B), want) && ((n.Kind == KindOr) == want || t.Always(NodeID(n.A), want))
	}
	return false
}

func (p *parser) toNext(free int32) {
	p.regs = free
	p.reserve(1)
}

func (p *parser) toAny(e NodeID, free int32) {
	p.regs = free
	if p.t.Nodes[p.plain(e)].Kind != KindLocal {
		p.reserve(1)
	}
}

func (p *parser) toTable(e NodeID, free int32) {
	if p.t.Nodes[p.plain(e)].Kind == KindUpvalue {
		p.regs = free
		return
	}
	p.toAny(e, free)
}

func (p *parser) toKey(e NodeID, free int32) {
	switch n := &p.t.Nodes[p.plain(e)]; {
	case n.Kind == KindString, n.Kind == KindInt && n.B == 0 && n.A <= 255:
		p.regs = free
	default:
		p.toAny(e, free)
	}
}

func (p *parser) closeKey(e NodeID, free int32) {
	if k := p.t.Nodes[p.plain(e)].Kind; k == KindAnd || k == KindOr {
		p.toNext(free)
	}
}

func (p *parser) toRK(e NodeID, free int32) {
	if isConst(p.t.Nodes[p.plain(e)].Kind) {
		p.regs = free
		return
	}
	p.toAny(e, free)
}

func (p *parser) toStore(e, target NodeID, free int32) {
	switch p.t.Nodes[target].Kind {
	case KindLocal:
	case KindUpvalue:
		p.toAny(e, free)
	default:
		p.toRK(e, free)
	}
}

func (p *parser) isMulti(e NodeID) bool {
	k := p.t.Nodes[e].Kind
	return isCall(k) || k == KindVararg
}

func (p *parser) isJump(e NodeID) bool {
	n := &p.t.Nodes[e]
	return isConst(n.Kind) || n.Kind == KindBinary && n.Op >= OpEq || n.Kind == KindUnary && n.Op == OpNot
}

func (p *parser) inverts(e NodeID) bool {
	n := &p.t.Nodes[e]
	for n.Kind == KindAnd || n.Kind == KindOr {
		n = &p.t.Nodes[n.B]
	}
	return !isConst(n.Kind) && n.Kind != KindLocal && (n.Kind != KindBinary || n.Op < OpEq)
}

func (p *parser) toCond(e NodeID, free int32, want bool) {
	n := &p.t.Nodes[e]
	for n.Kind == KindAnd || n.Kind == KindOr {
		e = NodeID(n.B)
		n = &p.t.Nodes[e]
	}
	if isConst(n.Kind) {
		if truth := n.Kind != KindNil && n.Kind != KindFalse; truth != want {
			p.toNext(free)
		}
	} else if !p.isJump(e) {
		p.toAny(e, free)
	}
}

func (p *parser) toMulti(l ListID) {
	items := p.t.List(l)
	if p.t.Nodes[items[len(items)-1]].Kind == KindVararg {
		p.reserve(1)
	}
}

func (p *parser) inOrder(e NodeID) bool {
	v, ok := p.toInt(p.plain(e))
	return ok && v >= -127 && v <= 128
}

func isNumber(k Kind) bool { return k == KindInt || k == KindFloat }

func (p *parser) toLeft(e NodeID, op Op, free int32) {
	switch {
	case op == OpEq || op == OpNe:
		p.toRK(e, free)
	case op > OpEq && !p.inOrder(e), !isNumber(p.t.Nodes[p.plain(e)].Kind):
		p.toAny(e, free)
	default:
		p.regs = free
	}
}

func (p *parser) toRight(l, r NodeID, op Op, free int32) {
	l, r = p.plain(l), p.plain(r)
	lk, rk := p.t.Nodes[l].Kind, p.t.Nodes[r].Kind
	left := isNumber(lk)
	right := !isNumber(rk)
	switch op {
	case OpEq, OpNe:
		p.toRK(r, free)
		if isConst(lk) && isConst(rk) {
			p.reserve(1)
		}
		return
	case OpLt, OpLe, OpGt, OpGe:
		right = !p.inOrder(r)
		left = !right && p.inOrder(l)
	case OpAdd, OpMul:
		left = left && !right
	case OpBAnd, OpBOr, OpBXor:
		right = rk != KindInt && lk != KindInt
		if lk == KindInt {
			left = isNumber(rk)
			right = !left
		}
	case OpShl:
		if lk == KindInt && p.inOrder(l) {
			left, right = false, true
		} else {
			right = rk != KindInt || !p.inOrder(r)
		}
	case OpShr:
		right = rk != KindInt || !p.inOrder(r)
	}
	p.regs = free
	if right {
		p.toAny(r, free)
	}
	if left {
		p.reserve(1)
	}
}

func (p *parser) adjust(free int32, exprs ListID, want int) {
	l := p.t.List(exprs)
	n := len(l)
	if n > 0 {
		p.toNext(free + int32(n) - 1)
	}
	p.regs = free + int32(min(n, want))
	if want > n {
		p.reserve(int32(want - n))
	}
}
