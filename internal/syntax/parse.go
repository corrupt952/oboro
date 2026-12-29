package syntax

import (
	"math"
	"strconv"
	"sync"

	"github.com/corrupt952/oboro/internal/num"
)

// PUC-Rio Lua's C-stack limit is 200; calling load from Lua leaves 197 levels.
const maxLevel = 197

type parser struct {
	lexer
	scope
	t        *Tree
	in       interner
	scratch  []uint32
	level    int
	regs     int32
	hidden   int32
	count    bool
	room     int
	settled  NodeID
	memCheck func(int64)
}

var parserPool = sync.Pool{New: func() any { return new(parser) }}

func Parse(chunkname, src string) (*Tree, error) {
	return ParseInput(chunkname, &Input{Src: src, Done: true})
}

type Input struct {
	Src      string
	Done     bool
	More     func() (src string, done bool)
	Tick     func()
	MemCheck func(bytes int64)
}

func (in *Input) fill(n int) string {
	for want := len(in.Src) + n; !in.Done && len(in.Src) < want; {
		in.Src, in.Done = in.More()
	}
	return in.Src
}

func ParseInput(chunkname string, in *Input) (*Tree, error) {
	tree, err := parse(chunkname, in, false)
	if err == errRecount {
		tree, err = parse(chunkname, in, true)
	}
	if err != nil {
		return nil, err
	}
	return tree, nil
}

var errRecount = &Error{Msg: "recount"}

func parse(chunkname string, in *Input, count bool) (tree *Tree, err *Error) {
	p := parserPool.Get().(*parser)
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			tree, err = nil, e
		}
		p.release()
	}()
	chunk, src := ChunkID(chunkname), in.Src
	t := treePool.Get().(*Tree)
	t.Chunk = chunk
	t.Nodes = append(atLeast(t.Nodes, len(src)/6+16), Node{})
	t.Extra = append(atLeast(t.Extra, len(src)/8+16), 0)
	t.Locals = atLeast(t.Locals, len(src)/64+8)
	t.Funcs = atLeast(t.Funcs, len(src)/256+4)
	p.t = t
	p.count = count
	p.in.strings = t.Strings
	p.in.init(len(src) / 32)
	p.lexer.init(chunk, src, &p.in)
	if !in.Done {
		p.lexMore = in
	}
	if in.Tick != nil {
		p.lexTick, p.lexLook = in.Tick, lexPart
	}
	if in.MemCheck != nil {
		p.memCheck = in.MemCheck
		p.lexMem = func() { p.memCheck(p.memBytes()) }
		if p.lexLook == math.MaxInt {
			p.lexLook = lexPart
		}
		p.memCheck(p.memBytes())
	}
	p.openFunc(0)
	p.setVararg()
	p.next()
	body := p.statList()
	p.check(tEOF)
	p.closeFunc(p.lastLine, 0, body)
	t.Strings, t.arena = p.in.strings, p.scope.arena
	return t, nil
}

func (p *parser) memBytes() int64 {
	t := p.t
	const (
		nodeBytes       = 20
		localBytes      = 24
		funcBytes       = 64
		internSlotBytes = 8
	)
	return int64(cap(t.Nodes))*nodeBytes +
		int64(cap(t.Extra))*4 +
		int64(cap(t.Locals))*localBytes +
		int64(cap(t.Funcs))*funcBytes +
		int64(cap(p.in.table))*internSlotBytes +
		int64(cap(p.in.strings))*16 +
		p.in.stringBytes +
		int64(cap(p.scratch))*4 +
		int64(cap(p.lexBuf))
}

func (p *parser) release() {
	p.lexer = lexer{lexBuf: p.lexBuf[:0]}
	p.scope.arena = nil
	p.t = nil
	p.memCheck = nil
	if p.in.strings = nil; cap(p.in.table) > 1<<13 {
		p.in.table = nil
	}
	p.scratch = p.scratch[:0]
	p.level = 0
	p.settled = 0
	p.regs, p.hidden = 0, 0
	if cap(p.scratch) <= 1<<16 && cap(p.scope.locals) <= 1<<16 && cap(p.lexBuf) <= 1<<20 &&
		len(p.scope.inner) <= 1<<16 && len(p.scope.labelN) <= 1<<16 && len(p.scope.globalN) <= 1<<16 &&
		len(p.scope.pendingN) <= 1<<16 && cap(p.scope.pending) <= 1<<16 &&
		cap(p.scope.labels) <= 1<<16 && cap(p.scope.labInf) <= 1<<16 &&
		cap(p.scope.globals) <= 1<<16 && cap(p.scope.jumps) <= 1<<16 {
		parserPool.Put(p)
	}
}

func (e *Error) Error() string {
	if e.Line == 0 {
		return e.Msg
	}
	return e.Chunk + ":" + strconv.Itoa(e.Line) + ": " + e.Msg
}

func (p *parser) add(kind Kind, op Op, line int32, a, b, c uint32) NodeID {
	id := NodeID(len(p.t.Nodes))
	p.t.Nodes = append(p.t.Nodes, Node{Kind: kind, Op: op, Line: line, A: a, B: b, C: c})
	return id
}

// PUC-Rio Lua advances past the delimiter before discharging some expressions.
func (p *parser) settle(e NodeID) {
	for done := false; ; {
		done = done || e == p.settled
		n := &p.t.Nodes[e]
		switch n.Kind {
		case KindField, KindIndex, KindGlobal, KindUpvalue:
			if !done {
				n.Line = p.lastLine
			}
		case KindLocal, KindNil, KindTrue, KindFalse, KindInt, KindFloat, KindString:
			n.Line = p.lastLine
		case KindBinary:
			if n.Op >= OpEq {
				n.C = uint32(p.lastLine)
			}
		case KindUnary:
			if n.Op == OpNot {
				n.C = uint32(p.lastLine)
			}
		case KindAnd, KindOr:
			n.C = uint32(p.lastLine)
			e, done = NodeID(n.B), true
			continue
		}
		return
	}
}

func (p *parser) push(v uint32) { p.scratch = append(p.scratch, v) }

func (p *parser) stat(kind Kind, line int32, a, b, c uint32) {
	p.push(uint32(p.add(kind, OpNone, line, a, b, c)))
}

func (p *parser) list(base int) ListID {
	items := p.scratch[base:]
	if len(items) == 0 {
		return 0
	}
	id := ListID(len(p.t.Extra))
	p.t.Extra = append(p.t.Extra, uint32(len(items)))
	p.t.Extra = append(p.t.Extra, items...)
	p.scratch = p.scratch[:base]
	return id
}

func (p *parser) lined(base int) ListID {
	id := p.list(base)
	if id == 0 {
		id = ListID(len(p.t.Extra))
		p.t.Extra = append(p.t.Extra, 0)
	}
	p.t.Extra = append(p.t.Extra, uint32(p.lastLine))
	return id
}

func (p *parser) enter() {
	p.level++
	if p.level > maxLevel {
		panic(&Error{Chunk: p.t.Chunk, Msg: "C stack overflow"})
	}
}

func quoted(k token) string {
	if k == tEOF || k == tName {
		return k.text()
	}
	return "'" + k.text() + "'"
}

func (p *parser) check(k token) {
	if p.tok != k {
		p.fail(quoted(k) + " expected")
	}
}

func (p *parser) expect(k token) {
	p.check(k)
	p.next()
}

func (p *parser) accept(k token) bool {
	if p.tok != k {
		return false
	}
	p.next()
	return true
}

func (p *parser) match(k, open token, line int32) {
	if p.tok != k {
		if line == p.line {
			p.fail(quoted(k) + " expected")
		}
		p.fail(quoted(k) + " expected (to close " + quoted(open) + " at line " + strconv.Itoa(int(line)) + ")")
	}
	p.next()
}

func (p *parser) name() StrID {
	p.check(tName)
	s := p.str
	p.next()
	return s
}

func (p *parser) blockEnd() bool {
	switch p.tok {
	case tEOF, tEnd, tElse, tElseif:
		return true
	}
	return false
}

func (p *parser) statList() ListID {
	base := len(p.scratch)
	for !p.blockEnd() && p.tok != tUntil {
		last := p.tok == tReturn
		p.statement()
		if last {
			break
		}
	}
	return p.lined(base)
}

func (p *parser) block() uint32 {
	p.openBlock(false)
	b := p.statList()
	p.closeBlock()
	return uint32(b)
}

func (p *parser) statement() {
	line := p.line
	p.enter()
	p.setRoom()
	switch p.tok {
	case tSemi:
		p.next()
	case tIf:
		p.ifStat(line)
	case tWhile:
		p.next()
		free := p.regs
		cond := p.expr()
		test := p.lastLine
		if p.count {
			p.toCond(cond, free, true)
		}
		p.openBlock(true)
		p.expect(tDo)
		body := p.block()
		p.match(tEnd, tWhile, line)
		p.closeBlock()
		p.stat(KindWhile, line, uint32(cond), body, uint32(test))
	case tDo:
		p.next()
		body := p.block()
		p.match(tEnd, tDo, line)
		p.stat(KindDo, line, body, 0, 0)
	case tFor:
		p.forStat(line)
	case tRepeat:
		p.openBlock(true)
		p.openBlock(false)
		p.next()
		body := p.statList()
		p.match(tUntil, tRepeat, line)
		free := p.regs
		p.setRoom()
		cond := p.expr()
		if p.count {
			p.toCond(cond, free, true)
		}
		p.closeBlock()
		p.closeBlock()
		p.stat(KindRepeat, line, uint32(body), uint32(cond), uint32(p.lastLine))
	case tFunction:
		p.funcStat(line)
	case tLocal:
		p.next()
		if p.accept(tFunction) {
			id := p.declare(p.name(), AttrNone)
			p.activate(id)
			fn := p.funcBody(p.line, false)
			if p.count {
				p.reserve(1)
			}
			p.stat(KindLocalFunc, line, uint32(id), uint32(fn), 0)
		} else {
			p.localStat()
		}
	case tDColon:
		p.next()
		name := p.name()
		p.expect(tDColon)
		for p.tok == tSemi || p.tok == tDColon {
			p.statement()
		}
		p.push(uint32(p.addLabel(name, line, p.blockEnd())))
	case tReturn:
		p.returnStat()
	case tBreak:
		if p.fn().loop == 0 {
			p.fail("break outside loop")
		}
		p.next()
		p.push(uint32(p.addBreak(line)))
	case tGoto:
		p.next()
		at := p.line
		name := p.name()
		p.push(uint32(p.addGoto(name, at)))
	default:
		if p.tok == tName && p.in.strings[p.str] == "global" {
			if nt := p.peek(); nt == tName || nt == tLt || nt == tStar || nt == tFunction {
				p.next()
				p.globalStat(line)
				break
			}
		}
		p.exprStat(line)
	}
	if p.count {
		p.regs = p.hidden + p.fn().depth
	}
	p.level--
}

func (p *parser) ifStat(line int32) {
	base := len(p.scratch)
	var other, hasElse uint32
	for {
		p.next()
		p.regs = p.hidden + p.fn().depth
		free := p.regs
		cond := p.expr()
		p.settle(cond)
		p.expect(tThen)
		then := p.lastLine
		if p.count {
			p.toCond(cond, free, true)
		}
		body := p.block()
		p.push(uint32(cond))
		p.push(body)
		p.push(uint32(then))
		if p.tok != tElseif {
			break
		}
		p.setRoom()
	}
	if p.accept(tElse) {
		other, hasElse = p.block(), 1
	}
	p.match(tEnd, tIf, line)
	p.stat(KindIf, line, uint32(p.list(base)), other, hasElse)
}

func (p *parser) forStat(line int32) {
	p.openBlock(true)
	p.next()
	first := p.name()
	switch p.tok {
	case tAssign:
		id := p.declare(first, AttrConst)
		p.next()
		base := len(p.scratch)
		free := p.regs
		p.push(uint32(p.expr()))
		if p.count {
			p.toNext(free)
		}
		p.expect(tComma)
		p.push(uint32(p.expr()))
		if p.count {
			p.toNext(free + 1)
		}
		var step NodeID
		if p.accept(tComma) {
			step = p.expr()
		}
		if p.count {
			p.toNext(free + 2)
		}
		p.push(uint32(step))
		p.push(uint32(line))
		exprs := p.list(base)
		at := p.line
		p.expect(tDo)
		p.hide(3)
		p.hidden += 3
		p.activate(id)
		if p.count {
			p.reserve(1)
		}
		body := p.block()
		p.match(tEnd, tFor, line)
		p.closeBlock()
		p.hidden -= 3
		p.stat(KindNumFor, at, uint32(id), uint32(exprs), body)
	case tComma, tIn:
		base := len(p.scratch)
		p.push(uint32(p.declare(first, AttrConst)))
		for p.accept(tComma) {
			p.push(uint32(p.declare(p.name(), AttrNone)))
		}
		p.expect(tIn)
		vars := p.list(base)
		at := p.line
		free := p.regs
		exprs := p.exprList()
		last := p.lastLine
		if p.count {
			p.adjust(free, exprs, 4)
		}
		if p.count {
			p.reserve(3)
		}
		p.regs -= 3
		p.hide(3)
		p.expect(tDo)
		do := p.lastLine
		p.hide(1)
		p.hidden += 4
		if p.count {
			p.reserve(int32(len(p.t.List(vars))))
		}
		for _, id := range p.t.List(vars) {
			p.activate(LocalID(id))
		}
		body := p.block()
		p.match(tEnd, tFor, line)
		p.closeBlock()
		p.hidden -= 4
		p.push(body)
		p.push(uint32(last))
		p.push(uint32(do))
		p.push(uint32(p.lastLine))
		p.stat(KindGenFor, at, uint32(vars), uint32(exprs), uint32(p.list(base)))
	default:
		p.fail("'=' or 'in' expected")
	}
}

func (p *parser) funcStat(line int32) {
	p.next()
	at := p.line
	target := p.resolve(p.name(), at)
	free := p.regs
	method := false
	for !method && (p.tok == tDot || p.tok == tColon) {
		method = p.tok == tColon
		p.next()
		if p.count {
			p.toTable(target, free)
		}
		at = p.line
		target = p.add(KindField, OpNone, at, uint32(target), uint32(p.name()), 0)
	}
	fn := p.funcBody(line, method)
	if p.count {
		p.reserve(1)
	}
	p.assignTo(target)
	p.stat(KindFuncStat, line, uint32(target), uint32(fn), 0)
}

func (p *parser) parseAttrib(allowClose bool) (Attr, bool) {
	if !p.accept(tLt) {
		return AttrNone, false
	}
	attr := p.name()
	p.expect(tGt)
	switch s := p.in.strings[attr]; s {
	case "const":
		return AttrConst, true
	case "close":
		if !allowClose {
			p.failPlain(p.line, "global variables cannot be to-be-closed")
		}
		return AttrClose, true
	default:
		p.failPlain(p.line, "unknown attribute '"+s+"'")
		return AttrNone, false
	}
}

func (p *parser) globalStat(line int32) {
	if p.accept(tFunction) {
		at := p.line
		name := p.name()
		p.declareGlobal(name, AttrNone)
		target := p.resolveEnvGlobal(name, at, AttrNone)
		fn := p.funcBody(line, false)
		if p.count {
			p.reserve(1)
		}
		p.stat(KindFuncStat, line, uint32(target), uint32(fn), 1)
		return
	}
	defAttr, _ := p.parseAttrib(false)
	if p.accept(tStar) {
		p.declareGlobal(0, defAttr)
		return
	}
	type gdecl struct {
		at   int32
		name StrID
		attr Attr
	}
	var buf [4]gdecl
	decls := buf[:0]
	for {
		at := p.line
		name := p.name()
		attr, has := p.parseAttrib(false)
		if !has {
			attr = defAttr
		}
		decls = append(decls, gdecl{at, name, attr})
		if !p.accept(tComma) {
			break
		}
	}
	var exprs ListID
	hasInit := false
	if p.accept(tAssign) {
		hasInit = true
		free := p.regs
		exprs = p.exprList()
		if p.count {
			p.adjust(free, exprs, len(decls))
		}
	}
	base := len(p.scratch)
	for _, d := range decls {
		p.declareGlobal(d.name, d.attr)
		if hasInit {
			p.push(uint32(p.resolveEnvGlobal(d.name, d.at, d.attr)))
		}
	}
	if hasInit {
		targets := p.list(base)
		p.stat(KindAssign, line, uint32(targets), uint32(exprs), 1)
	}
}

func (p *parser) localStat() {
	base := len(p.scratch)
	defAttr, _ := p.parseAttrib(true)
	hasClose := false
	for {
		id := p.declare(p.name(), defAttr)
		p.push(uint32(id))
		if attr, has := p.parseAttrib(true); has {
			p.t.Locals[id].Attr = attr
		}
		if p.t.Locals[id].Attr == AttrClose {
			if hasClose {
				p.failPlain(p.line, "multiple to-be-closed variables in local list")
			}
			hasClose = true
		}
		if !p.accept(tComma) {
			break
		}
	}
	vars := p.list(base)
	var exprs ListID
	free := p.regs
	p.setRoom()
	if p.accept(tAssign) {
		exprs = p.exprList()
	}
	ids, vals := p.t.List(vars), p.t.List(exprs)
	inlined := false
	if n := len(ids); n == len(vals) {
		id, v := LocalID(ids[n-1]), NodeID(vals[n-1])
		if p.t.Locals[id].Attr == AttrConst && isConst(p.t.Nodes[v].Kind) {
			p.inline(id, v)
			inlined = true
		}
	}
	if !inlined {
		if !p.count && len(ids) >= maxRegisters-10 {
			panic(errRecount)
		}
		if p.count {
			p.adjust(free, exprs, len(ids))
		}
	}
	for _, id := range ids {
		p.activate(LocalID(id))
	}
	p.stat(KindLocalStat, p.lastLine, uint32(vars), uint32(exprs), 0)
}

func (p *parser) returnStat() {
	p.next()
	var exprs ListID
	var tail uint32
	if !p.blockEnd() && p.tok != tUntil && p.tok != tSemi {
		free := p.regs
		exprs = p.exprList()
		l := p.t.List(exprs)
		if last := NodeID(l[len(l)-1]); isCall(p.t.Nodes[last].Kind) {
			if len(l) == 1 {
				tail = 1
			}
		} else if len(l) == 1 && p.t.Nodes[last].Kind != KindVararg {
			if p.count {
				p.toAny(last, free)
			}
		} else {
			if p.count {
				p.toNext(free + int32(len(l)) - 1)
			}
		}
	}
	line := p.lastLine
	p.accept(tSemi)
	p.stat(KindReturn, line, uint32(exprs), tail, 0)
}

func (p *parser) exprStat(line int32) {
	e, isVar := p.suffixed()
	if p.tok != tAssign && p.tok != tComma {
		if !isCall(p.t.Nodes[e].Kind) {
			p.fail("syntax error")
		}
		p.stat(KindCallStat, line, uint32(e), 0, 0)
		return
	}
	level := p.level
	base := len(p.scratch)
	for {
		if !isVar {
			p.fail("syntax error")
		}
		p.assignTo(e)
		p.push(uint32(e))
		if !p.accept(tComma) {
			break
		}
		e, isVar = p.suffixed()
		p.enter() // PUC-Rio recurses per assignment target
	}
	p.expect(tAssign)
	free := p.regs
	exprs := p.exprList()
	if n := len(p.scratch) - base; n != len(p.t.List(exprs)) {
		if p.count {
			p.adjust(free, exprs, n)
		}
	} else {
		l := p.t.List(exprs)
		if p.count {
			p.toStore(NodeID(l[n-1]), e, free+int32(n)-1)
		}
	}
	p.level = level
	p.stat(KindAssign, p.lastLine, uint32(p.list(base)), uint32(exprs), 0)
}

func isCall(k Kind) bool  { return k == KindCall || k == KindMethod }
func isConst(k Kind) bool { return k >= KindNil && k <= KindString }

func (p *parser) funcBody(line int32, method bool) FuncID {
	fn := p.openFunc(line)
	regs, hidden, room := p.regs, p.hidden, p.room
	p.hidden = 0
	p.expect(tLParen)
	base := len(p.scratch)
	if method {
		p.push(uint32(p.declare(p.in.add("self"), AttrNone)))
	}
	var varargName LocalID
	if p.tok != tRParen {
		for {
			if p.accept(tEllipsis) {
				p.setVararg()
				if p.tok == tName {
					varargName = p.declare(p.name(), AttrConst)
					p.t.Funcs[fn].VarargName = varargName
				}
				break
			}
			if p.tok != tName {
				p.fail("<name> or '...' expected")
			}
			p.push(uint32(p.declare(p.name(), AttrNone)))
			if !p.accept(tComma) {
				break
			}
		}
	}
	params := p.list(base)
	for _, id := range p.t.List(params) {
		p.activate(LocalID(id))
	}
	if varargName != 0 {
		p.activate(varargName)
	}
	p.regs = p.fn().depth
	p.expect(tRParen)
	body := p.statList()
	end := p.line
	p.match(tEnd, tFunction, line)
	p.closeFunc(end, params, body)
	p.regs, p.hidden, p.room = regs, hidden, room
	return fn
}

func (p *parser) exprList() ListID {
	base := len(p.scratch)
	free := p.regs
	e := p.expr()
	p.push(uint32(e))
	for p.accept(tComma) {
		if p.count {
			p.toNext(free)
			free++
		}
		p.settle(e)
		e = p.expr()
		p.push(uint32(e))
	}
	return p.list(base)
}

func (p *parser) suffixed() (e NodeID, isVar bool) {
	line := p.line
	free := p.regs
	switch p.tok {
	case tName:
		if p.lexHasAhead {
			line = p.lexAhead.line // table field name; PUC-Rio uses the lookahead token's line
		}
		e = p.resolve(p.name(), line)
		isVar = true
	case tLParen:
		p.next()
		e = p.expr()
		p.match(tRParen, tLParen, line)
		p.settle(e)
		p.settled = e
		if k := p.t.Nodes[e].Kind; isCall(k) || k == KindVararg {
			e = p.add(KindParen, OpNone, p.lastLine, uint32(e), 0, 0)
		} else if k == KindField || k == KindIndex {
			p.regs = free
		}
	default:
		p.fail("unexpected symbol")
	}
	for {
		switch p.tok {
		case tDot:
			if p.count {
				p.toTable(e, free)
			}
			p.next()
			at := p.line
			e = p.add(KindField, OpNone, at, uint32(e), uint32(p.name()), 0)
			isVar = true
		case tLBracket:
			if p.count {
				p.toTable(e, free)
			}
			p.next()
			held := p.regs
			key := p.expr()
			at := p.line
			if p.count {
				p.closeKey(key, held)
			}
			p.expect(tRBracket)
			if p.count {
				p.toKey(key, held)
			}
			if p.t.Nodes[e].Kind == KindUpvalue && p.t.Nodes[p.plain(key)].Kind != KindString {
				if p.count {
					p.reserve(1)
				}
			}
			if k := &p.t.Nodes[key]; k.Kind == KindString {
				e = p.add(KindField, OpNone, at, uint32(e), k.A, 0)
			} else {
				e = p.add(KindIndex, OpNone, at, uint32(e), uint32(key), 0)
			}
			isVar = true
		case tColon:
			p.next()
			name := p.name()
			p.settle(e)
			self, at := p.lastLine, p.line
			if p.count {
				p.toAny(e, free)
				p.regs = free
				p.reserve(2)
			}
			args := p.args()
			p.add(KindString, OpNone, self, uint32(name), 0, 0)
			e = p.add(KindMethod, OpNone, at, uint32(e), uint32(args), uint32(name))
			p.regs = free + 1
			isVar = false
		case tLParen, tString, tLBrace:
			at := p.line
			if p.count {
				p.toNext(free)
			}
			args := p.args()
			e = p.add(KindCall, OpNone, at, uint32(e), uint32(args), 0)
			p.regs = free + 1
			isVar = false
		default:
			return e, isVar
		}
	}
}

func (p *parser) args() ListID {
	base, line := len(p.scratch), p.line
	switch p.tok {
	case tString:
		p.push(uint32(p.add(KindString, OpNone, p.line, uint32(p.str), 0, 0)))
		p.next()
		if p.count {
			p.reserve(1)
		}
	case tLBrace:
		p.push(uint32(p.table()))
	case tLParen:
		p.next()
		var l ListID
		free := p.regs
		if p.tok != tRParen {
			l = p.exprList()
			if p.count {
				p.toMulti(l)
			}
		}
		p.match(tRParen, tLParen, line)
		if l != 0 {
			items := p.t.List(l)
			last := NodeID(items[len(items)-1])
			p.settle(last)
			if !p.isMulti(last) {
				if p.count {
					p.toNext(free + int32(len(items)) - 1)
				}
			}
		}
		return l
	default:
		p.fail("function arguments expected")
	}
	return p.list(base)
}

func (p *parser) table() NodeID {
	line := p.line
	at := p.lastLine // NEWTABLE reports the previous token's line
	if p.count {
		p.reserve(1)
	}
	free := p.regs
	held := free
	room := p.room
	p.expect(tLBrace)
	base := len(p.scratch)
	var items, keyed uint32
	var item NodeID
	for p.tok != tRBrace {
		if item != 0 { // PUC-Rio advances to next item or '}' before placing previous item
			p.settle(item)
			if p.count {
				p.toNext(held)
			}
			held++
			if held == free+50 {
				held = free
			}
			item = 0
		}
		p.regs = held
		switch {
		case p.tok == tLBracket:
			p.next()
			key := p.expr()
			if p.count {
				p.closeKey(key, held)
			}
			p.expect(tRBracket)
			p.expect(tAssign)
			if p.count {
				p.toKey(key, held)
			}
			at := p.regs
			val := p.expr()
			if p.count {
				p.toRK(val, at)
			}
			p.stat(KindPair, p.lastLine, uint32(key), uint32(val), 0)
			keyed++
			p.room++
		case p.tok == tName && p.peek() == tAssign:
			name := p.name()
			p.next()
			val := p.expr()
			if p.count {
				p.toRK(val, held)
			}
			p.stat(KindNamed, p.lastLine, uint32(name), uint32(val), 0)
			keyed++
			p.room++
		default:
			item = p.expr()
			p.push(uint32(item))
			if items++; items > 50 {
				p.room++
			}
		}
		if !p.accept(tComma) && !p.accept(tSemi) {
			break
		}
	}
	p.match(tRBrace, tLBrace, line)
	p.room = room
	if item != 0 {
		p.settle(item)
		if p.count {
			p.toNext(held)
		}
	}
	p.regs = free
	return p.add(KindTable, OpNone, at, uint32(p.lined(base)), items, keyed)
}

func (p *parser) simple() NodeID {
	line := p.line
	var e NodeID
	switch p.tok {
	case tInt:
		e = p.add(KindInt, OpNone, line, uint32(p.num), uint32(p.num>>32), 0)
	case tFloat:
		e = p.add(KindFloat, OpNone, line, uint32(p.num), uint32(p.num>>32), 0)
	case tString:
		e = p.add(KindString, OpNone, line, uint32(p.str), 0, 0)
	case tNil:
		e = p.add(KindNil, OpNone, line, 0, 0, 0)
	case tTrue:
		e = p.add(KindTrue, OpNone, line, 0, 0, 0)
	case tFalse:
		e = p.add(KindFalse, OpNone, line, 0, 0, 0)
	case tEllipsis:
		if !p.isVararg() {
			p.fail("cannot use '...' outside a vararg function")
		}
		e = p.add(KindVararg, OpNone, p.lastLine, 0, 0, 0)
	case tLBrace:
		return p.table()
	case tFunction:
		p.next()
		fn := p.funcBody(p.line, false)
		if p.count {
			p.reserve(1)
		}
		return p.add(KindFunction, OpNone, line, uint32(fn), 0, 0)
	default:
		e, _ = p.suffixed()
		return e
	}
	p.next()
	return e
}

var binary = [256]struct {
	left, right uint8
	kind        Kind
	op          Op
}{
	tOr:      {1, 1, KindOr, OpNone},
	tAnd:     {2, 2, KindAnd, OpNone},
	tLt:      {3, 3, KindBinary, OpLt},
	tGt:      {3, 3, KindBinary, OpGt},
	tLe:      {3, 3, KindBinary, OpLe},
	tGe:      {3, 3, KindBinary, OpGe},
	tNe:      {3, 3, KindBinary, OpNe},
	tEq:      {3, 3, KindBinary, OpEq},
	tPipe:    {4, 4, KindBinary, OpBOr},
	tTilde:   {5, 5, KindBinary, OpBXor},
	tAmp:     {6, 6, KindBinary, OpBAnd},
	tShl:     {7, 7, KindBinary, OpShl},
	tShr:     {7, 7, KindBinary, OpShr},
	tConcat:  {9, 9, KindConcat, OpNone},
	tPlus:    {10, 10, KindBinary, OpAdd},
	tMinus:   {10, 10, KindBinary, OpSub},
	tStar:    {11, 11, KindBinary, OpMul},
	tSlash:   {11, 11, KindBinary, OpDiv},
	tDSlash:  {11, 11, KindBinary, OpIDiv},
	tPercent: {11, 11, KindBinary, OpMod},
	tCaret:   {14, 13, KindBinary, OpPow},
}

const unaryPriority = 12

func (p *parser) expr() NodeID { return p.subExpr(0) }

func (p *parser) subExpr(limit uint8) NodeID {
	if p.level++; p.level*3+len(p.scratch) > p.room {
		p.tight()
	}
	free := p.regs
	var e NodeID
	op := OpNone
	switch p.tok {
	case tNot:
		op = OpNot
	case tMinus:
		op = OpNeg
	case tTilde:
		op = OpBNot
	case tHash:
		op = OpLen
	}
	if op != OpNone {
		line := p.line
		p.next()
		e = p.subExpr(unaryPriority)
		u := p.unary(op, line, e)
		if p.count && u != e && (op != OpNot || p.inverts(e)) {
			p.toAny(e, free)
		}
		p.regs = free
		e = u
	} else {
		e = p.simple()
	}
	for {
		b := &binary[p.tok]
		if b.left <= limit {
			break
		}
		line := p.line
		if b.kind == KindConcat {
			e = p.concat(e, free)
			p.regs = free + 1
			continue
		}
		p.next()
		p.settle(e)
		if b.kind == KindBinary {
			if p.count {
				p.toLeft(e, b.op, free)
			}
		} else {
			if p.count {
				p.toCond(e, free, b.kind == KindAnd)
				p.regs = free
			}
		}
		at := p.regs
		r := p.subExpr(b.right)
		if b.left == binary[tLt].left {
			line = p.lastLine // comparison errors report at end of right operand
		}
		if b.kind != KindBinary {
			if k := p.t.Nodes[e].Kind; isConst(k) && (k == KindNil || k == KindFalse) == (b.kind == KindOr) {
				e = p.only(r, at)
				continue
			}
			e = p.add(b.kind, b.op, line, uint32(e), uint32(r), uint32(p.lastLine))
			continue
		}
		if !p.fold(b.op, e, r) {
			if p.count {
				p.toRight(e, r, b.op, at)
			}
			e = p.add(b.kind, b.op, line, uint32(e), uint32(r), 0)
		}
		p.regs = free
	}
	p.level--
	return e
}

func (p *parser) only(e NodeID, free int32) NodeID {
	switch n := p.t.Nodes[e]; n.Kind {
	case KindCall, KindMethod, KindVararg:
		return p.add(KindParen, OpNone, n.Line, uint32(e), 0, 0)
	case KindField, KindIndex:
		p.regs = free
	}
	p.settled = e
	return e
}

func (p *parser) concat(first NodeID, free int32) NodeID {
	level := p.level
	base := len(p.scratch)
	p.push(uint32(first))
	var line int32
	last := first
	for p.tok == tConcat {
		line = p.line
		p.next()
		p.settle(last)
		if p.count {
			p.toNext(free)
			free++
		}
		last = p.subExpr(binary[tConcat].right)
		p.push(uint32(last))
		p.level++ // match PUC-Rio's recursive limit
	}
	p.level = level
	if p.count {
		p.toNext(free)
	}
	if n := &p.t.Nodes[last]; n.Kind == KindConcat {
		line = n.Line // parenthesized trailing concat merges in PUC-Rio, keeping its inner line
	}
	return p.add(KindConcat, OpNone, line, uint32(p.list(base)), 0, 0)
}

func (p *parser) unary(op Op, line int32, e NodeID) NodeID {
	n := &p.t.Nodes[e]
	switch op {
	case OpNot:
		if isConst(n.Kind) {
			k := KindFalse
			if n.Kind == KindNil || n.Kind == KindFalse {
				k = KindTrue
			}
			*n = Node{Kind: k, Line: line}
			return e
		}
	case OpNeg:
		switch n.Kind {
		case KindInt:
			p.setInt(e, -p.t.Int(e))
			return e
		case KindFloat:
			if p.setFloat(e, -p.t.Float(e)) {
				return e
			}
		}
	case OpBNot:
		if v, ok := p.toInt(e); ok {
			p.setInt(e, ^v)
			return e
		}
	}
	if op == OpNot { // cannot fail at runtime, so PUC-Rio leaves the line unset
		line = p.lastLine
	}
	return p.add(KindUnary, op, line, uint32(e), 0, 0)
}

func (p *parser) setBits(id NodeID, k Kind, v uint64) {
	n := &p.t.Nodes[id]
	*n = Node{Kind: k, Line: n.Line, A: uint32(v), B: uint32(v >> 32)}
}

func (p *parser) setInt(id NodeID, v int64) { p.setBits(id, KindInt, uint64(v)) }

// Match PUC-Rio Lua, which does not constant-fold NaN or 0.
func (p *parser) setFloat(id NodeID, v float64) bool {
	if v != v || v == 0 {
		return false
	}
	p.setBits(id, KindFloat, math.Float64bits(v))
	return true
}

func (p *parser) toInt(id NodeID) (int64, bool) {
	switch p.t.Nodes[id].Kind {
	case KindInt:
		return p.t.Int(id), true
	case KindFloat:
		f := p.t.Float(id)
		if f >= -1<<63 && f < 1<<63 && f == math.Floor(f) {
			return int64(f), true
		}
	}
	return 0, false
}

func (p *parser) toFloat(id NodeID) float64 {
	if p.t.Nodes[id].Kind == KindInt {
		return float64(p.t.Int(id))
	}
	return p.t.Float(id)
}

func shiftLeft(x, n int64) int64 {
	switch {
	case n <= -64 || n >= 64:
		return 0
	case n < 0:
		return int64(uint64(x) >> uint(-n))
	}
	return x << uint(n)
}

func (p *parser) fold(op Op, l, r NodeID) bool {
	lk, rk := p.t.Nodes[l].Kind, p.t.Nodes[r].Kind
	if lk != KindInt && lk != KindFloat || rk != KindInt && rk != KindFloat || op >= OpEq {
		return false
	}
	if !p.foldTo(op, l, r, lk == KindInt && rk == KindInt) {
		return false
	}
	p.t.Nodes[l].Line = p.t.Nodes[r].Line
	if int(r) == len(p.t.Nodes)-1 {
		p.t.Nodes = p.t.Nodes[:r]
	}
	return true
}

func (p *parser) foldTo(op Op, l, r NodeID, ints bool) bool {
	switch op {
	case OpBAnd, OpBOr, OpBXor, OpShl, OpShr:
		a, ok1 := p.toInt(l)
		b, ok2 := p.toInt(r)
		if !ok1 || !ok2 {
			return false
		}
		switch op {
		case OpBAnd:
			a &= b
		case OpBOr:
			a |= b
		case OpBXor:
			a ^= b
		case OpShl:
			a = shiftLeft(a, b)
		case OpShr:
			a = shiftLeft(a, -b)
		}
		p.setInt(l, a)
		return true
	case OpDiv, OpIDiv, OpMod:
		if p.toFloat(r) == 0 {
			return false
		}
	}
	if ints && op != OpDiv && op != OpPow {
		a, b := p.t.Int(l), p.t.Int(r)
		switch op {
		case OpAdd:
			a += b
		case OpSub:
			a -= b
		case OpMul:
			a *= b
		case OpIDiv:
			q := a / b
			if a%b != 0 && a^b < 0 {
				q--
			}
			a = q
		case OpMod:
			if a %= b; a != 0 && a^b < 0 {
				a += b
			}
		}
		p.setInt(l, a)
		return true
	}
	a, b := p.toFloat(l), p.toFloat(r)
	switch op {
	case OpAdd:
		a += b
	case OpSub:
		a -= b
	case OpMul:
		a *= b
	case OpDiv:
		a /= b
	case OpIDiv:
		a = math.Floor(a / b)
	case OpMod:
		a = num.FMod(a, b)
	case OpPow:
		a = num.Pow(a, b)
	}
	return p.setFloat(l, a)
}
