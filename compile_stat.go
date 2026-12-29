package oboro

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"

	"github.com/corrupt952/oboro/internal/syntax"
)

type activeVar struct {
	reg   int
	loc   int
	close bool
	tbc   bool
}

type loopState struct {
	base   int
	breaks []int
	tbc    bool
}

type gotoRef struct {
	pc    int
	label syntax.LabelID
}

type statState struct {
	vars   []activeVar
	loops  []loopState
	gotos  []gotoRef
	labels map[syntax.LabelID]int
}

func compile(g *State, tr *syntax.Tree, source string) (p *proto, err error) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		p = nil
		switch e := r.(type) {
		case runtime.Error, *Error:
			panic(r)
		case error:
			err = e
		case string:
			err = errors.New(e)
		default:
			err = fmt.Errorf("%v", r)
		}
	}()
	root := rootPool.Get().(*fnState)
	root.g, root.t, root.p = g, tr, &proto{Source: source}
	if n := len(tr.Locals) + 1; cap(root.regs) < n {
		root.regs = make([]uint8, n)
	} else {
		root.regs = root.regs[:n]
		clear(root.regs)
	}
	p = fuse(compileFunc(root, 0))
	tr.Free()
	root.g, root.t, root.p = nil, nil, nil
	if cap(root.regs) <= 1<<12 {
		rootPool.Put(root)
	}
	if g != nil {
		g.noteAlloc(protoSize(p))
	}
	return p, nil
}

func protoSize(p *proto) int64 {
	if p == nil {
		return 0
	}
	n := protoBytes +
		int64(len(p.Code))*12 +
		int64(len(p.K))*int64(valueSize) +
		int64(len(p.Upvals))*upvalDescBytes +
		int64(len(p.Locals))*locVarBytes +
		int64(len(p.Shapes))*128
	for _, ks := range p.ShapeKeys {
		n += int64(len(ks)) * 16
	}
	for _, q := range p.Protos {
		n += protoSize(q)
	}
	return n
}

var rootPool = sync.Pool{New: func() any { return new(fnState) }}

type workspace struct {
	inner  *fnState
	code   []instr
	lines  []int32
	k      []Value
	locals []locVar
}

func (f *fnState) nested() *fnState {
	n := f.inner
	if n == nil {
		n = new(fnState)
		f.inner = n
	}
	s := &n.stat
	*n = fnState{workspace: n.workspace, kInt: n.kInt, kFloat: n.kFloat, kStr: n.kStr, ends: n.ends[:0],
		stat: statState{vars: s.vars[:0], loops: s.loops[:0], gotos: s.gotos[:0], labels: s.labels}}
	clear(n.kInt)
	clear(n.kFloat)
	clear(n.kStr)
	clear(s.labels)
	return n
}

func (f *fnState) finish() {
	p, w := f.p, &f.workspace
	w.code, w.lines, w.k, w.locals = p.Code[:0], p.Lines[:0], p.K[:0], p.Locals[:0]
	p.Code, p.Lines, p.K, p.Locals = exact(p.Code), exact(p.Lines), exact(p.K), exact(p.Locals)
	clear(w.k[:len(p.K)])
	clear(w.locals[:len(p.Locals)])
	if cap(w.code) > 1<<13 || cap(w.k) > 1<<10 || cap(w.locals) > 1<<10 {
		*w = workspace{inner: w.inner}
		f.kInt, f.kFloat, f.kStr = nil, nil, nil
	}
	if cap(f.ends) > 1<<10 {
		f.ends = nil
	}
	if cap(f.stat.gotos) > 1<<10 {
		f.stat.gotos = nil
	}
	if len(f.stat.labels) > 1<<10 {
		f.stat.labels = nil
	}
	f.g, f.t, f.parent, f.p, f.regs = nil, nil, nil, nil, nil
}

func exact[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return append(make([]T, 0, len(s)), s...)
}

func compileFunc(parent *fnState, id syntax.FuncID) *proto {
	t := parent.t
	fn := &t.Funcs[id]
	params := t.List(fn.Params)
	p := &proto{
		Source:    parent.p.Source,
		LineDef:   fn.Line,
		LastLine:  fn.EndLine,
		NumParams: uint8(len(params)),
		IsVararg:  fn.IsVararg || id == 0,
	}
	f := parent.nested()
	f.g, f.t, f.parent, f.id, f.p, f.regs = parent.g, t, parent, id, p, parent.regs
	p.Code, p.Lines, p.K, p.Locals = f.code, f.lines, f.k, f.locals
	if id == 0 {
		f.parent = nil
		p.Upvals = []upvalDesc{{Name: "_ENV", InStack: true, Idx: 0}}
	} else {
		p.Upvals = make([]upvalDesc, len(fn.Upvalues))
		for i := range fn.Upvalues {
			u := &fn.Upvalues[i]
			d := upvalDesc{Name: t.Strings[u.Name], InStack: u.FromLocal, Idx: uint8(u.Index)}
			if u.FromLocal {
				d.Idx = parent.regs[u.Index]
			}
			p.Upvals[i] = d
		}
	}
	if len(params) > 0 {
		base := f.alloc(len(params))
		for i, l := range params {
			f.activate(syntax.LocalID(l), base+i)
		}
	}
	if fn.VarargName != 0 {
		vaReg := f.alloc(1)
		f.activate(fn.VarargName, vaReg)
		f.emit(fn.Line, mkABC(opVarargPrep, vaReg, 1, 0))
	} else if p.IsVararg {
		f.emit(fn.Line, mkABC(opVarargPrep, len(params), 0, 0))
	}
	f.stats(fn.Body)
	if f.needClose() {
		f.emit(fn.EndLine, mkABC(opReturn, 0, 1, 1))
	} else {
		f.emit(fn.EndLine, mkABC(opReturn0, 0, 0, 0))
	}
	f.popVars(0)
	for _, j := range f.stat.gotos {
		target, ok := f.stat.labels[j.label]
		if !ok {
			panic("internal error: unresolved goto")
		}
		f.patch([]int{j.pc}, target)
	}
	if p.MaxStack < 2 {
		p.MaxStack = 2
	}
	f.tighten()
	f.finish()
	return p
}

func jumpsBySJ(op opcode) bool {
	switch op {
	case opJmp, opLoop, opTest, opTestSet, opEqJ, opLtJ, opLeJ, opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ,
		opForPrep, opForLoop, opTForPrep, opTForLoop:
		return true
	}
	return false
}

const maxTail = 3

func (f *fnState) tail(t int) int {
	for n := 0; n < maxTail && t+n < f.here(); n++ {
		switch op := f.p.Code[t+n].op(); {
		case op == opLoop, op == opForLoop, op == opReturn0, op == opReturn1:
			return n + 1
		case op == opSelf, op == opNewTable, op >= opSetList && op <= opVararg, op > opLen:
			return 0
		}
	}
	return 0
}

func (f *fnState) tighten() {
	p := f.p
	if len(f.ends) == 0 {
		return
	}
	size := map[int]int{}
	extra := 0
	slices.Sort(f.ends)
	var live []locVar
	li := 0
	for _, pc := range f.ends {
		for li < len(p.Locals) && int(p.Locals[li].StartPC) <= pc {
			if int(p.Locals[li].EndPC) > pc {
				live = append(live, p.Locals[li])
			}
			li++
		}
		w := 0
		for _, v := range live {
			if int(v.EndPC) > pc {
				live[w] = v
				w++
			}
		}
		live = live[:w]
		t := pc + 1 + int(p.Code[pc].sj())
		n := f.tail(t)
		if l := p.Lines[pc]; p.Code[t].op() != opLoop && (pc == 0 || l != p.Lines[pc-1]) && l != p.Lines[t] {
			n = 0 // jump line is observable by line hooks
		}
		if n == 0 {
			continue
		}
		conflict := false
		endCheck := t + n
		if last := p.Code[t+n-1].op(); last == opForLoop || last == opLoop {
			endCheck--
		}
		for _, v := range live {
			if int(v.EndPC) < endCheck {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		lo, hi := 0, len(p.Locals)
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			if int(p.Locals[mid].StartPC) < t {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
		for i := lo; i < len(p.Locals) && int(p.Locals[i].StartPC) < t+n; i++ {
			if p.Locals[i].EndPC > p.Locals[i].StartPC {
				conflict = true
				break
			}
		}
		if conflict {
			continue
		}
		size[pc] = n
		extra += n
	}
	if extra == 0 {
		return
	}
	at := make([]int, len(p.Code)+1)
	pos := 0
	for pc := range p.Code {
		at[pc] = pos
		pos++
		if n := size[pc]; n > 0 {
			pos += n - 1
			if p.Code[pc+1+int(p.Code[pc].sj())+n-1].op() == opForLoop {
				pos++
			}
		}
	}
	at[len(p.Code)] = pos
	code, lines := make([]instr, 0, pos), make([]int32, 0, pos)
	put := func(pc int) {
		i := p.Code[pc]
		if jumpsBySJ(i.op()) {
			i = i&0xffffffff | instr(uint32(int32(at[pc+1+int(i.sj())]-len(code)-1)))<<32
		}
		code, lines = append(code, i), append(lines, p.Lines[pc])
	}
	for pc := range p.Code {
		n := size[pc]
		if n == 0 {
			put(pc)
			continue
		}
		t := pc + 1 + int(p.Code[pc].sj())
		for x := t; x < t+n; x++ {
			put(x)
		}
		if n == 1 && p.Code[t].op() == opLoop { // matches PUC-Rio jumping directly to loop header
			lines[len(lines)-1] = p.Lines[pc]
		}
		if p.Code[t+n-1].op() == opForLoop {
			code = append(code, mkABJ(opJmp, 0, 0, int32(at[t+n]-len(code)-1)))
			lines = append(lines, p.Lines[t+n-1])
		}
	}
	for i := range p.Locals {
		v := &p.Locals[i]
		v.StartPC, v.EndPC = int32(at[v.StartPC]), int32(at[v.EndPC])
	}
	p.Code, p.Lines = code, lines
}

func (f *fnState) activate(id syntax.LocalID, reg int) {
	l := &f.t.Locals[id]
	f.regs[id] = uint8(reg)
	tbc := l.Attr == syntax.AttrClose
	f.stat.vars = append(f.stat.vars, activeVar{reg: reg, loc: f.addLocVar(f.t.Strings[l.Name], reg), close: l.Captured || tbc, tbc: tbc})
}

func (f *fnState) addLocVar(name string, reg int) int {
	f.p.Locals = append(f.p.Locals, locVar{Name: name, Reg: uint8(reg), StartPC: int32(f.here())})
	return len(f.p.Locals) - 1
}

func (f *fnState) popVars(mark int) {
	for _, v := range f.stat.vars[mark:] {
		f.p.Locals[v.loc].EndPC = int32(f.here())
	}
	f.stat.vars = f.stat.vars[:mark]
}

func (f *fnState) closeFrom(mark int) int {
	for _, v := range f.stat.vars[mark:] {
		if v.close {
			return v.reg
		}
	}
	return -1
}

func (f *fnState) level(depth int) int {
	if depth > len(f.stat.vars) {
		depth = len(f.stat.vars)
	}
	if depth == 0 {
		return 0
	}
	return f.stat.vars[depth-1].reg + 1
}

func (f *fnState) inTBC() bool {
	for i := range f.stat.vars {
		if f.stat.vars[i].tbc {
			return true
		}
	}
	return f.leavesTBC(0)
}

func (f *fnState) needClose() bool {
	return f.closeFrom(0) >= 0 || f.leavesTBC(0)
}

func (f *fnState) leavesTBC(level int) bool {
	for i := range f.stat.loops {
		if f.stat.loops[i].tbc && f.stat.loops[i].base >= level {
			return true
		}
	}
	return false
}

func (f *fnState) block(body syntax.ListID) {
	mark, free := len(f.stat.vars), f.free
	f.stats(body)
	f.endBlock(body, mark, free)
}

func (f *fnState) endBlock(body syntax.ListID, mark, free int) {
	if r := f.closeFrom(mark); r >= 0 && !f.endsInJump(body) {
		f.emit(f.t.LastLine(body), mkABC(opClose, r, 0, 0))
	}
	f.popVars(mark)
	f.free = free
}

func (f *fnState) endsInJump(body syntax.ListID) bool {
	l := f.t.List(body)
	if len(l) == 0 {
		return false
	}
	switch f.t.Nodes[l[len(l)-1]].Kind {
	case syntax.KindReturn, syntax.KindBreak, syntax.KindGoto:
		return true
	}
	return false
}

func (f *fnState) stats(body syntax.ListID) {
	for _, s := range f.t.List(body) {
		f.stmt(syntax.NodeID(s))
	}
}

func (f *fnState) stmt(id syntax.NodeID) {
	n := &f.t.Nodes[id]
	switch n.Kind {
	case syntax.KindLocalStat:
		f.localStat(n)
		return
	case syntax.KindLocalFunc:
		r := f.alloc(1)
		f.activate(syntax.LocalID(n.A), r)
		f.closure(syntax.FuncID(n.B), r, n.Line)
		return
	}
	free := f.free
	switch n.Kind {
	case syntax.KindAssign:
		f.assign(n)
	case syntax.KindFuncStat:
		lv := f.target(syntax.NodeID(n.A), nil)
		if lv.kind == lvLocal {
			f.closure(syntax.FuncID(n.B), lv.a, n.Line)
		} else {
			r := f.alloc(1)
			f.closure(syntax.FuncID(n.B), r, n.Line)
			if n.C != 0 {
				f.emitCheckGlobal(syntax.NodeID(n.A), n.Line)
			}
			f.store(lv, r, n.Line)
		}
	case syntax.KindCallStat:
		f.call(syntax.NodeID(n.A), 0)
	case syntax.KindDo:
		f.block(syntax.ListID(n.A))
	case syntax.KindWhile:
		f.whileStat(n)
	case syntax.KindRepeat:
		f.repeatStat(n)
	case syntax.KindIf:
		f.ifStat(n)
	case syntax.KindNumFor:
		f.numFor(n)
	case syntax.KindGenFor:
		f.genFor(n)
	case syntax.KindReturn:
		f.returnStat(n)
	case syntax.KindBreak:
		lp := &f.stat.loops[len(f.stat.loops)-1]
		if n.C == 1 || lp.tbc {
			f.emit(n.Line, mkABC(opClose, lp.base, 0, 0))
		}
		lp.breaks = append(lp.breaks, f.emit(n.Line, mkABJ(opJmp, 0, 0, 0)))
	case syntax.KindGoto:
		label := syntax.LabelID(n.A)
		level := f.level(int(f.t.Labels[label].Depth))
		if n.C == 1 || f.leavesTBC(level) {
			f.emit(n.Line, mkABC(opClose, level, 0, 0))
		}
		if pc, ok := f.stat.labels[label]; ok {
			f.loopBack(n.Line, pc)
		} else {
			f.stat.gotos = append(f.stat.gotos, gotoRef{f.emit(n.Line, mkABJ(opJmp, 0, 0, 0)), label})
		}
	case syntax.KindLabel:
		if f.stat.labels == nil {
			f.stat.labels = map[syntax.LabelID]int{}
		}
		f.stat.labels[syntax.LabelID(n.A)] = f.here()
	default:
		panic(fmt.Sprintf("internal error: unexpected statement kind %d", n.Kind))
	}
	f.free = free
}

func (f *fnState) loopBack(line int32, target int) {
	pc := f.emit(line, mkABJ(opLoop, 0, 0, 0))
	f.patch([]int{pc}, target)
}

func (f *fnState) openLoop(base int, tbc bool) {
	f.stat.loops = append(f.stat.loops, loopState{base: base, tbc: tbc})
}

func (f *fnState) closeLoop() {
	lp := f.stat.loops[len(f.stat.loops)-1]
	f.stat.loops = f.stat.loops[:len(f.stat.loops)-1]
	f.patch(lp.breaks, f.here())
}

func (f *fnState) push(e syntax.NodeID) int {
	r := f.alloc(1)
	f.genTo(e, r, true)
	return r
}

func (f *fnState) localStat(n *syntax.Node) {
	ids := f.t.List(syntax.ListID(n.A))
	base := f.free
	inlined := false
	for _, l := range ids {
		inlined = inlined || f.t.Locals[l].Inlined
	}
	if !inlined && n.B == 0 {
		f.alloc(len(ids))
		f.emit(n.Line, mkABC(opLoadNil, base, len(ids)-1, 0))
		for i, l := range ids {
			f.activate(syntax.LocalID(l), base+i)
		}
	} else if !inlined {
		f.exprList(syntax.ListID(n.B), base, len(ids), n.Line)
		for i, l := range ids {
			f.activate(syntax.LocalID(l), base+i)
		}
	} else {
		f.localInlined(n, ids)
	}
	for _, l := range ids {
		if f.t.Locals[l].Attr == syntax.AttrClose && !f.t.Locals[l].Inlined {
			f.emit(n.Line, mkABC(opTBC, int(f.regs[l]), 0, 0))
		}
	}
}

func (f *fnState) localInlined(n *syntax.Node, ids []uint32) {
	es := f.t.List(syntax.ListID(n.B))
	regs := make([]int, len(ids))
	for i := 0; i < len(ids); i++ {
		regs[i] = -1
		if f.t.Locals[ids[i]].Inlined {
			continue
		}
		if i >= len(es) {
			regs[i] = f.alloc(1)
			f.emit(n.Line, mkABC(opLoadNil, regs[i], 0, 0))
			continue
		}
		e := syntax.NodeID(es[i])
		if want := len(ids) - i; i == len(es)-1 && want > 1 && f.isMulti(e) {
			base := f.free
			if f.t.Nodes[e].Kind == syntax.KindVararg {
				f.emit(f.t.Nodes[e].Line, mkABC(opVararg, base, 0, want+1))
			} else {
				f.call(e, want)
			}
			f.alloc(want)
			for ; i < len(ids); i++ {
				regs[i] = f.free - len(ids) + i
			}
			break
		}
		regs[i] = f.push(e)
	}
	for i := len(ids); i < len(es); i++ {
		free := f.free
		f.exprAny(syntax.NodeID(es[i]))
		f.free = free
	}
	for i, l := range ids {
		if !f.t.Locals[l].Inlined {
			f.activate(syntax.LocalID(l), regs[i])
		}
	}
}

func (f *fnState) whileStat(n *syntax.Node) {
	start := f.here()
	f.openLoop(f.free, false)
	exit := f.condJump(syntax.NodeID(n.A), false)
	f.block(syntax.ListID(n.B))
	f.loopBack(f.t.LastLine(syntax.ListID(n.B)), start)
	f.patch(exit, f.here())
	f.closeLoop()
}

func (f *fnState) repeatStat(n *syntax.Node) {
	start := f.here()
	f.openLoop(f.free, false)
	mark := len(f.stat.vars)
	f.stats(syntax.ListID(n.A))
	exit := f.condJump(syntax.NodeID(n.B), true)
	line := int32(n.C)
	r := f.closeFrom(mark)
	if r >= 0 {
		f.emit(line, mkABC(opClose, r, 0, 0))
	}
	f.loopBack(line, start)
	f.patch(exit, f.here())
	if r >= 0 {
		f.emit(line, mkABC(opClose, r, 0, 0))
	}
	f.popVars(mark)
	f.closeLoop()
}

func (f *fnState) ifStat(n *syntax.Node) {
	l := f.t.List(syntax.ListID(n.A))
	var ends []int
	for i := 0; i+2 < len(l); i += 3 {
		cond, body, then := syntax.NodeID(l[i]), syntax.ListID(l[i+1]), int32(l[i+2])
		if len(l) == 3 && n.C == 0 && f.condExit(cond, body, then) {
			return
		}
		next := f.condJump(cond, false)
		f.block(body)
		if (i+3 < len(l) || n.C == 1) && !f.endsInJump(body) {
			ends = append(ends, f.emit(f.t.LastLine(body), mkABJ(opJmp, 0, 0, 0)))
		}
		f.patch(next, f.here())
	}
	if n.C == 1 {
		f.block(syntax.ListID(n.B))
	}
	f.patch(ends, f.here())
	f.ends = append(f.ends, ends...)
}

// testLine assigns the line of the token after the condition to match PUC-Rio line hooks.
// Skipped when the rightmost branch of and/or emitted no instruction.
func (f *fnState) testLine(jumps []int, line int32) {
	if f.tested == f.here() {
		return
	}
	f.tested = f.here()
	if last := f.here() - 1; len(jumps) > 0 && jumps[len(jumps)-1] == last {
		if op := f.p.Code[last].op(); op == opTest || op == opTestSet || op == opJmp {
			f.p.Lines[last] = line
		}
	}
}

func (f *fnState) condExit(cond syntax.NodeID, body syntax.ListID, then int32) bool {
	b := f.t.List(body)
	if len(b) != 1 {
		return false
	}
	s := &f.t.Nodes[b[0]]
	if s.C == 1 || s.Kind == syntax.KindBreak && f.stat.loops[len(f.stat.loops)-1].tbc ||
		s.Line != then && s.Kind != syntax.KindBreak { // PUC-Rio fuses break even across different lines
		return false
	}
	switch s.Kind {
	case syntax.KindBreak:
		js := f.condJump(cond, true)
		lp := &f.stat.loops[len(f.stat.loops)-1]
		lp.breaks = append(lp.breaks, js...)
		return true
	case syntax.KindGoto:
		label := syntax.LabelID(s.A)
		if _, back := f.stat.labels[label]; back || f.leavesTBC(f.level(int(f.t.Labels[label].Depth))) {
			return false
		}
		js := f.condJump(cond, true)
		for _, pc := range js {
			f.stat.gotos = append(f.stat.gotos, gotoRef{pc, label})
		}
		return true
	}
	return false
}

func (f *fnState) forState(base, n int) (mark int) {
	mark = len(f.p.Locals)
	for i := 0; i < n; i++ {
		f.addLocVar("(for state)", base+i)
	}
	return mark
}

func (f *fnState) endForState(mark, n int) {
	for i := mark; i < mark+n; i++ {
		f.p.Locals[i].EndPC = int32(f.here())
	}
}

func (f *fnState) numFor(n *syntax.Node) {
	base := f.free
	es := f.t.List(syntax.ListID(n.B))
	f.push(syntax.NodeID(es[0]))
	f.push(syntax.NodeID(es[1]))
	if es[2] != 0 {
		f.push(syntax.NodeID(es[2]))
	} else {
		f.emit(n.Line, mkABJ(opLoadI, f.alloc(1), 0, 1))
	}
	hidden := f.forState(base, 3)
	f.openLoop(base, false)
	prep := f.emit(n.Line, mkABJ(opForPrep, base, 0, 0))
	start := f.here()

	mark, free := len(f.stat.vars), f.free
	f.activate(syntax.LocalID(n.A), f.alloc(1))
	f.stats(syntax.ListID(n.C))
	f.endBlock(syntax.ListID(n.C), mark, free)

	loop := f.emit(int32(es[3]), mkABJ(opForLoop, base, 0, 0))
	f.patch([]int{loop}, start)
	f.patch([]int{prep}, f.here())
	f.endForState(hidden, 3)
	f.closeLoop()
}

func (f *fnState) genFor(n *syntax.Node) {
	base := f.free
	ids := f.t.List(syntax.ListID(n.A))
	body := f.t.List(syntax.ListID(n.C))
	f.exprList(syntax.ListID(n.B), base, 4, int32(body[1]))
	hidden := f.forState(base, 4)
	f.openLoop(base, true)
	prep := f.emit(int32(body[2]), mkABJ(opTForPrep, base, 0, 0))
	start := f.here()

	mark, free := len(f.stat.vars), f.free
	f.alloc(max(len(ids), 3))
	f.free = free + len(ids)
	for i, l := range ids {
		f.activate(syntax.LocalID(l), free+i)
	}
	f.stats(syntax.ListID(body[0]))
	f.endBlock(syntax.ListID(body[0]), mark, free)

	f.patch([]int{prep}, f.here())
	f.emit(n.Line, mkABC(opTForCall, base, 0, len(ids)))
	f.patch([]int{f.emit(n.Line, mkABJ(opTForLoop, base, 0, 0))}, start)
	f.emit(int32(body[3]), mkABC(opClose, base, 0, 0)) // kept so line hooks observe the 'end' line
	f.closeLoop()
	f.endForState(hidden, 4)
}

func (f *fnState) returnStat(n *syntax.Node) {
	es := f.t.List(syntax.ListID(n.A))
	cl := 0
	if f.needClose() {
		cl = 1
	}
	if n.B == 1 && !f.inTBC() {
		f.tailCall(syntax.NodeID(es[0]))
		if last := len(f.p.Code) - 1; cl == 1 && f.p.Code[last].op() == opTailCall {
			f.p.Code[last] |= 1 << 32
		}
		return
	}
	base := f.free
	switch {
	case len(es) == 0:
		if cl == 0 {
			f.emit(n.Line, mkABC(opReturn0, 0, 0, 0))
		} else {
			f.emit(n.Line, mkABC(opReturn, base, 1, 1))
		}
	case f.isMulti(syntax.NodeID(es[len(es)-1])):
		f.exprList(syntax.ListID(n.A), base, -1, n.Line)
		f.emit(n.Line, mkABC(opReturn, base, 0, cl))
	case len(es) == 1:
		if f.inTBC() {
			// Copy before closing so __close cannot mutate the returned value.
			f.exprList(syntax.ListID(n.A), base, 1, n.Line)
			f.emit(n.Line, mkABC(opReturn, base, 2, 1))
			return
		}
		r := f.exprAny(syntax.NodeID(es[0]))
		if cl == 0 {
			f.emit(n.Line, mkABC(opReturn1, r, 0, 0))
		} else {
			f.emit(n.Line, mkABC(opReturn, r, 2, 1))
		}
	default:
		f.exprList(syntax.ListID(n.A), base, len(es), n.Line)
		f.emit(n.Line, mkABC(opReturn, base, len(es)+1, cl))
	}
}

type lvKind uint8

const (
	lvLocal lvKind = iota
	lvUp
	lvGlobal
	lvBigGlobal
	lvField
	lvIndex
	lvInt
)

type lvalue struct {
	kind lvKind
	a, b int
}

const maxC = 0xffff

func (f *fnState) target(id syntax.NodeID, multi []uint32) lvalue {
	n := &f.t.Nodes[id]
	switch n.Kind {
	case syntax.KindLocal:
		return lvalue{lvLocal, int(f.regs[n.A]), 0}
	case syntax.KindUpvalue:
		return lvalue{lvUp, int(n.A), 0}
	case syntax.KindGlobal:
		k := f.strK(syntax.StrID(n.A))
		if n.Op == syntax.EnvLocal {
			env := int(f.regs[n.B])
			if f.assigned(n.B, multi) {
				env = f.alloc(1)
				f.emit(n.Line, mkABC(opMove, env, int(f.regs[n.B]), 0))
			}
			return f.field(env, k, n.Line)
		}
		if !f.inField(k, maxC) {
			return lvalue{lvBigGlobal, int(n.B), k}
		}
		return lvalue{lvGlobal, int(n.B), k}
	case syntax.KindField:
		t := f.lvOperand(syntax.NodeID(n.A), multi)
		return f.field(t, f.strK(syntax.StrID(n.B)), n.Line)
	case syntax.KindIndex:
		t := f.lvOperand(syntax.NodeID(n.A), multi)
		key := syntax.NodeID(n.B)
		if f.t.Nodes[key].Kind == syntax.KindInt {
			if i := f.t.Int(key); i >= 0 && i <= maxC {
				return lvalue{lvInt, t, int(i)}
			}
		}
		return lvalue{lvIndex, t, f.lvOperand(key, multi)}
	}
	panic(fmt.Sprintf("internal error: cannot assign to kind %d", n.Kind))
}

func (f *fnState) strK(s syntax.StrID) int { return f.constStr(s) }

func (f *fnState) field(t, k int, line int32) lvalue {
	if f.inField(k, maxC) {
		return lvalue{lvField, t, k}
	}
	r := f.alloc(1)
	f.emit(line, mkABJ(opLoadK, r, 0, int32(k)))
	return lvalue{lvIndex, t, r}
}

func (f *fnState) lvOperand(id syntax.NodeID, multi []uint32) int {
	n := &f.t.Nodes[id]
	if n.Kind == syntax.KindLocal && f.assigned(n.A, multi) {
		return f.push(id)
	}
	return f.exprAny(id)
}

func (f *fnState) assigned(local uint32, multi []uint32) bool {
	for _, m := range multi {
		if n := &f.t.Nodes[m]; n.Kind == syntax.KindLocal && n.A == local {
			return true
		}
	}
	return false
}

func (f *fnState) store(lv lvalue, r int, line int32) {
	switch lv.kind {
	case lvLocal:
		if lv.a != r {
			f.emit(line, mkABC(opMove, lv.a, r, 0))
		}
	case lvUp:
		f.emit(line, mkABC(opSetUp, r, lv.a, 0))
	case lvGlobal:
		f.emit(line, mkABC(opSetGlobal, r, lv.a, lv.b))
	case lvBigGlobal:
		free := f.free
		t := f.alloc(2)
		f.emit(line, mkABC(opGetUp, t, lv.a, 0))
		f.emit(line, mkABJ(opLoadK, t+1, 0, int32(lv.b)))
		f.emit(line, mkABC(opSetIndex, t, t+1, r))
		f.free = free
	case lvField:
		f.emit(line, mkABC(opSetField, lv.a, lv.b, r))
	case lvIndex:
		f.emit(line, mkABC(opSetIndex, lv.a, lv.b, r))
	case lvInt:
		f.emit(line, mkABC(opSetInt, lv.a, lv.b, r))
	}
}

func (f *fnState) storeExpr(lv lvalue, e syntax.NodeID, line int32) {
	switch lv.kind {
	case lvLocal:
		f.moveLine = line
		f.exprTo(e, lv.a)
		return
	case lvGlobal, lvField, lvIndex:
		if k, ok := f.constOf(e); ok {
			switch {
			case lv.kind == lvGlobal && k < 256:
				f.emit(line, mkABC(opSetGlobalK, k, lv.a, lv.b))
				return
			case lv.kind == lvField && k <= maxC:
				f.emit(line, mkABC(opSetFieldK, lv.a, lv.b, k))
				return
			case lv.kind == lvIndex && k <= maxC:
				f.emit(line, mkABC(opSetIndexK, lv.a, lv.b, k))
				return
			}
		}
	}
	free := f.free
	f.store(lv, f.exprAny(e), line)
	f.free = free
}

func (f *fnState) emitCheckGlobal(id syntax.NodeID, line int32) {
	n := &f.t.Nodes[id]
	switch n.Kind {
	case syntax.KindGlobal:
		k := f.strK(syntax.StrID(n.A))
		if n.Op == syntax.EnvLocal {
			f.emit(line, mkABJ(opCheckGlobal, int(f.regs[n.B]), 1, int32(k)))
		} else {
			f.emit(line, mkABJ(opCheckGlobal, int(n.B), 0, int32(k)))
		}
	case syntax.KindField:
		free := f.free
		r := f.exprAny(syntax.NodeID(n.A))
		k := f.strK(syntax.StrID(n.B))
		f.emit(line, mkABJ(opCheckGlobal, r, 1, int32(k)))
		f.free = free
	}
}

func (f *fnState) assign(n *syntax.Node) {
	ts := f.t.List(syntax.ListID(n.A))
	es := f.t.List(syntax.ListID(n.B))
	if n.C != 0 {
		var buf [8]lvalue
		lvs := buf[:0]
		for _, t := range ts {
			lvs = append(lvs, f.target(syntax.NodeID(t), ts))
		}
		base := f.free
		f.exprList(syntax.ListID(n.B), base, len(ts), n.Line)
		for _, t := range ts {
			f.emitCheckGlobal(syntax.NodeID(t), n.Line)
		}
		for i := len(ts) - 1; i >= 0; i-- {
			f.store(lvs[i], base+i, n.Line)
		}
		return
	}
	if len(ts) == 1 && len(es) == 1 {
		f.storeExpr(f.target(syntax.NodeID(ts[0]), nil), syntax.NodeID(es[0]), n.Line)
		return
	}
	var buf [8]lvalue
	lvs := buf[:0]
	for _, t := range ts {
		lvs = append(lvs, f.target(syntax.NodeID(t), ts))
	}
	base, last := f.free, len(ts)-1
	if len(es) == len(ts) {
		for _, e := range es[:last] {
			f.push(syntax.NodeID(e))
		}
		f.storeExpr(lvs[last], syntax.NodeID(es[last]), n.Line)
		last--
	} else {
		f.exprList(syntax.ListID(n.B), base, len(ts), n.Line)
	}
	for i := last; i >= 0; i-- {
		f.store(lvs[i], base+i, n.Line)
	}
}
