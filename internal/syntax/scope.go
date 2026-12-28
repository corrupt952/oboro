package syntax

import "strconv"

const (
	maxLocalVars = 200
	maxUpvalues  = 255
)

type globalDecl struct {
	name   StrID
	attr   Attr
	shadow int32
	seq    uint32
}

type scope struct {
	inner   []LocalID
	labelN  []LabelID
	globalN []int32
	seq     uint32

	locals     []localInfo
	labels     []LabelID
	pendingN   []uint32
	labInf     []labelInfo
	globals    []globalDecl
	globalWild int32

	funcs   []funcState
	nfunc   int
	blocks  []blockState
	pending []pendingJump
	jumps   []jump
	arena   []Upvalue
}

type localInfo struct {
	shadow LocalID
	upFunc FuncID
	upIdx  int32
	value  NodeID
	seq    uint32
}

type labelInfo struct {
	shadow LabelID
	top    LocalID
	all    int32
}

type funcState struct {
	id       FuncID
	line     int32
	top      LocalID
	declared int32
	all      int32
	depth    int32
	max      int32
	loop     int32
	block    int
	pending  int
	jumps    int
	ups      []Upvalue
	ks       map[StrID]int
}

type blockState struct {
	top      LocalID
	declared int32
	all      int32
	depth    int32
	loop     int32
	labels   int
	pending  int
	globals  int
}

type pendingJump struct {
	node    NodeID
	name    StrID
	prev    uint32
	line    int32
	from    LocalID
	all     int32
	isBreak bool
}

type jump struct {
	node     NodeID
	from, to LocalID
}

func (p *parser) fn() *funcState { return &p.scope.funcs[p.scope.nfunc-1] }

func (p *parser) openFunc(line int32) FuncID {
	s, t := &p.scope, p.t
	if len(t.Funcs) == 0 {
		s.reset()
		s.arena = t.arena
		if len(t.Locals) == 0 {
			t.Locals = append(t.Locals, Local{Name: strEnv})
		}
		if len(t.Labels) == 0 {
			t.Labels = append(t.Labels, Label{})
		}
		s.locals = append(s.locals, localInfo{})
		s.labInf = append(s.labInf, labelInfo{})
	}
	id := FuncID(len(t.Funcs))
	f := Func{Line: line}
	if s.nfunc > 0 {
		f.Parent = p.fn().id
		t.Funcs[f.Parent].HasFuncs = true
	}
	t.Funcs = append(t.Funcs, f)
	if s.nfunc == len(s.funcs) {
		s.funcs = append(s.funcs, funcState{})
	}
	s.nfunc++
	fs := p.fn()
	*fs = funcState{
		id: id, line: line,
		block: len(s.blocks), pending: len(s.pending), jumps: len(s.jumps),
		ups: fs.ups[:0],
	}
	if id == 0 {
		fs.ups = append(fs.ups, Upvalue{Name: strEnv, FromLocal: true})
		s.locals[0] = localInfo{upIdx: 1}
	}
	p.openBlock(false)
	return id
}

func (s *scope) reset() {
	clear(s.inner)
	clear(s.labelN)
	clear(s.pendingN)
	clear(s.globalN)
	s.locals = s.locals[:0]
	s.labels = s.labels[:0]
	s.labInf = s.labInf[:0]
	s.globals = s.globals[:0]
	s.globalWild = 0
	s.seq = 0
	s.nfunc = 0
	s.blocks = s.blocks[:0]
	s.pending = s.pending[:0]
	s.jumps = s.jumps[:0]
}

func (p *parser) setVararg()     { p.t.Funcs[p.fn().id].IsVararg = true }
func (p *parser) isVararg() bool { return p.t.Funcs[p.fn().id].IsVararg }

// Call after consuming 'end' so error line numbers match PUC-Rio Lua.
func (p *parser) closeFunc(endLine int32, params, body ListID) {
	s, t := &p.scope, p.t
	fs := p.fn()
	for i := fs.pending; i < len(s.pending); i++ {
		g := &s.pending[i]
		if g.node == 0 {
			continue
		}
		at := " at line " + strconv.Itoa(int(g.line))
		if g.isBreak {
			p.failPlain(p.lastLine, "break outside loop"+at)
		}
		p.failPlain(p.lastLine, "no visible label '"+p.lexIn.strings[g.name]+"' for <goto>"+at)
	}
	p.closeBlock()

	for _, j := range s.jumps[fs.jumps:] {
		for id := j.from; id != j.to && id != 0; id = t.Locals[id].Outer {
			if l := &t.Locals[id]; l.Captured || l.Attr == AttrClose {
				t.Nodes[j.node].C = 1
				break
			}
		}
	}
	s.jumps = s.jumps[:fs.jumps]

	f := &t.Funcs[fs.id]
	f.EndLine = endLine
	f.Params = params
	f.Body = body
	f.MaxLocals = fs.max
	if n := len(fs.ups); n > 0 {
		if cap(s.arena)-len(s.arena) < n {
			s.arena = make([]Upvalue, 0, max(n, 16, min(2*cap(s.arena), 1024)))
		}
		b := len(s.arena)
		s.arena = append(s.arena, fs.ups...)
		f.Upvalues = s.arena[b : b+n : b+n]
	}
	s.nfunc--
}

func (p *parser) openBlock(loop bool) {
	s, fs := &p.scope, p.fn()
	s.blocks = append(s.blocks, blockState{
		top: fs.top, declared: fs.declared, all: fs.all, depth: fs.depth, loop: fs.loop,
		labels: len(s.labels), pending: len(s.pending), globals: len(s.globals),
	})
	if loop {
		fs.loop = int32(len(s.blocks))
	}
}

func (p *parser) closeBlock() {
	s, t, fs := &p.scope, p.t, p.fn()
	b := s.blocks[len(s.blocks)-1]
	s.blocks = s.blocks[:len(s.blocks)-1]
	for id := fs.top; id != b.top; id = t.Locals[id].Outer {
		s.inner[t.Locals[id].Name] = s.locals[id].shadow
	}
	for _, id := range s.labels[b.labels:] {
		s.labelN[t.Labels[id].Name] = s.labInf[id].shadow
	}
	s.labels = s.labels[:b.labels]
	for i := len(s.globals) - 1; i >= b.globals; i-- {
		d := s.globals[i]
		if d.name == 0 {
			s.globalWild = d.shadow
		} else {
			s.globalN[d.name] = d.shadow
		}
	}
	s.globals = s.globals[:b.globals]
	for i := b.pending; i < len(s.pending); i++ {
		s.pending[i].all = min(s.pending[i].all, b.all)
	}
	fs.top, fs.declared, fs.all, fs.depth, fs.loop = b.top, b.declared, b.all, b.depth, b.loop
}

func (p *parser) declareGlobal(name StrID, attr Attr) {
	s := &p.scope
	s.seq++
	var sh int32
	if name == 0 {
		sh = s.globalWild
		s.globals = append(s.globals, globalDecl{name: 0, attr: attr, shadow: sh, seq: s.seq})
		s.globalWild = int32(len(s.globals))
		return
	}
	if int(name) >= len(s.globalN) {
		s.globalN = scopeGrow(s.globalN, len(p.lexIn.strings), int(name))
	}
	sh = s.globalN[name]
	s.globals = append(s.globals, globalDecl{name: name, attr: attr, shadow: sh, seq: s.seq})
	s.globalN[name] = int32(len(s.globals))
}

func (s *scope) lookupGlobalNamed(name StrID) (attr Attr, seq uint32, ok bool) {
	if int(name) < len(s.globalN) {
		if idx := s.globalN[name]; idx != 0 {
			d := s.globals[idx-1]
			return d.attr, d.seq, true
		}
	}
	return AttrNone, 0, false
}

func (s *scope) lookupGlobal(name StrID) (attr Attr, ok bool) {
	if len(s.globals) == 0 {
		return AttrNone, true
	}
	if int(name) < len(s.globalN) {
		if idx := s.globalN[name]; idx != 0 {
			return s.globals[idx-1].attr, true
		}
	}
	if s.globalWild != 0 {
		return s.globals[s.globalWild-1].attr, true
	}
	return AttrNone, false
}

func (p *parser) limitError(fs *funcState, what string, n int) {
	where := "main function"
	if fs.id != 0 {
		where = "function at line " + strconv.Itoa(int(fs.line))
	}
	p.fail("too many " + what + " (limit is " + strconv.Itoa(n) + ") in " + where)
}

func (p *parser) hide(n int32) {
	fs := p.fn()
	if fs.declared+n > maxLocalVars {
		p.limitError(fs, "local variables", maxLocalVars)
	}
	fs.declared += n
}

func (p *parser) declare(name StrID, attr Attr) LocalID {
	t := p.t
	id := LocalID(len(t.Locals))
	t.Locals = append(t.Locals, Local{Name: name, Func: p.fn().id, Line: p.lastLine, Attr: attr})
	p.scope.locals = append(p.scope.locals, localInfo{})
	return id
}

func (p *parser) activate(id LocalID) {
	s, fs := &p.scope, p.fn()
	l := &p.t.Locals[id]
	if !l.Inlined {
		if fs.declared+1 > maxLocalVars {
			p.limitError(fs, "local variables", maxLocalVars)
		}
		fs.declared++
	}
	l.Depth = fs.depth
	l.Outer = fs.top
	fs.top = id
	fs.all++
	if !l.Inlined {
		fs.depth++
		fs.max = max(fs.max, fs.depth)
	}
	if l.Attr == AttrClose {
		p.t.Funcs[fs.id].HasClose = true
	}
	if int(l.Name) >= len(s.inner) {
		s.inner = scopeGrow(s.inner, len(p.lexIn.strings), int(l.Name))
	}
	s.seq++
	s.locals[id].seq = s.seq
	s.locals[id].shadow = s.inner[l.Name]
	s.inner[l.Name] = id
}

func scopeGrow[T any](a []T, hint, i int) []T {
	n := max(2*len(a), hint, i+1, 64)
	b := make([]T, n)
	copy(b, a)
	return b
}

func (p *parser) inline(id LocalID, value NodeID) {
	p.t.Locals[id].Inlined = true
	p.scope.locals[id].value = value
}

func (s *scope) lookup(name StrID) LocalID {
	if int(name) < len(s.inner) {
		return s.inner[name]
	}
	return 0
}

// Store the source LocalID in unused C so assignTo can check const/close attributes.
func (p *parser) constant(id LocalID, line int32) NodeID {
	v := p.t.Nodes[p.scope.locals[id].value]
	return p.add(v.Kind, v.Op, line, v.A, v.B, uint32(id))
}

func (p *parser) upvalue(level int, root LocalID) uint32 {
	s := &p.scope
	fs := &s.funcs[level]
	li := &s.locals[root]
	if li.upIdx != 0 && li.upFunc == fs.id {
		return uint32(li.upIdx - 1)
	}
	idx := -1
	for i := range fs.ups {
		if fs.ups[i].Root == root {
			idx = i
			break
		}
	}
	if idx < 0 {
		l := &p.t.Locals[root]
		u := Upvalue{Name: l.Name, Root: root}
		if root != 0 && l.Func == s.funcs[level-1].id {
			l.Captured = true
			u.FromLocal = true
			u.Index = uint32(root)
		} else {
			u.Index = p.upvalue(level-1, root)
		}
		if len(fs.ups) >= maxUpvalues {
			p.limitError(fs, "upvalues", maxUpvalues)
		}
		idx = len(fs.ups)
		fs.ups = append(fs.ups, u)
	}
	li.upFunc, li.upIdx = fs.id, int32(idx+1)
	return uint32(idx)
}

func (p *parser) resolveEnvGlobal(name StrID, line int32, attr Attr) NodeID {
	if p.count {
		fs := p.fn()
		if fs.ks == nil {
			fs.ks = make(map[StrID]int)
		}
		idx, ok := fs.ks[name]
		if !ok {
			idx = len(fs.ks)
			fs.ks[name] = idx
		}
		if idx > 255 {
			p.reserve(1)
			p.regs--
		}
	}
	s, t := &p.scope, p.t
	var flags uint32
	if attr == AttrConst {
		flags |= 2
	}
	env := s.lookup(strEnv)
	if env != 0 {
		l := &t.Locals[env]
		if l.Inlined {
			return p.add(KindField, OpNone, line, uint32(p.constant(env, line)), uint32(name), flags)
		}
		if l.Func == p.fn().id {
			return p.add(KindGlobal, EnvLocal, line, uint32(name), uint32(env), flags)
		}
	}
	if env == 0 {
		flags |= 1
	}
	return p.add(KindGlobal, EnvUpvalue, line, uint32(name), p.upvalue(s.nfunc-1, env), flags)
}

// Call after advancing past the name so 'near' matches PUC-Rio Lua.
func (p *parser) resolve(name StrID, line int32) NodeID {
	s := &p.scope
	t := p.t
	id := s.lookup(name)
	if id != 0 {
		if attr, gseq, ok := s.lookupGlobalNamed(name); ok && gseq > s.locals[id].seq {
			return p.resolveEnvGlobal(name, line, attr)
		}
	}
	if id != 0 || name == strEnv {
		if id != 0 {
			l := &t.Locals[id]
			if l.Inlined {
				return p.constant(id, line)
			}
			if l.Func == p.fn().id {
				return p.add(KindLocal, OpNone, line, uint32(id), 0, 0)
			}
		}
		return p.add(KindUpvalue, OpNone, line, p.upvalue(s.nfunc-1, id), uint32(id), 0)
	}
	attr, ok := s.lookupGlobal(name)
	if !ok {
		p.failPlain(line, "variable '"+p.lexIn.strings[name]+"' not declared")
	}
	return p.resolveEnvGlobal(name, line, attr)
}

func (p *parser) assignTo(target NodeID) {
	n := &p.t.Nodes[target]
	var id LocalID
	switch n.Kind {
	case KindLocal:
		id = LocalID(n.A)
	case KindUpvalue:
		id = LocalID(n.B)
	case KindGlobal:
		if n.C&2 != 0 {
			p.failPlain(p.line, "attempt to assign to const variable '"+p.lexIn.strings[n.A]+"'")
		}
		return
	case KindField:
		if n.C&2 != 0 {
			p.failPlain(p.line, "attempt to assign to const variable '"+p.lexIn.strings[n.B]+"'")
		}
		return
	case KindNil, KindTrue, KindFalse, KindInt, KindFloat, KindString:
		id = LocalID(n.C)
	default:
		return
	}
	l := &p.t.Locals[id]
	if l.Attr != AttrNone {
		p.failPlain(p.line, "attempt to assign to const variable '"+p.lexIn.strings[l.Name]+"'")
	}
	l.Assigned = true
}

func (p *parser) addBreak(line int32) NodeID {
	s, fs := &p.scope, p.fn()
	n := p.add(KindBreak, OpNone, line, 0, 0, 0)
	if fs.loop != 0 {
		s.jumps = append(s.jumps, jump{n, fs.top, s.blocks[fs.loop-1].top})
	} else {
		s.pending = append(s.pending, pendingJump{node: n, line: line, isBreak: true})
	}
	return n
}

func (p *parser) findLabel(name StrID) LabelID {
	if s := &p.scope; int(name) < len(s.labelN) {
		if id := s.labelN[name]; id != 0 && p.t.Labels[id].Func == p.fn().id {
			return id
		}
	}
	return 0
}

func (p *parser) addGoto(name StrID, line int32) NodeID {
	s, fs := &p.scope, p.fn()
	lab := p.findLabel(name)
	n := p.add(KindGoto, OpNone, line, uint32(lab), 0, 0)
	if lab != 0 {
		s.jumps = append(s.jumps, jump{n, fs.top, s.labInf[lab].top})
	} else {
		if int(name) >= len(s.pendingN) {
			s.pendingN = scopeGrow(s.pendingN, len(p.lexIn.strings), int(name))
		}
		s.pending = append(s.pending, pendingJump{node: n, name: name, prev: s.pendingN[name], line: line, from: fs.top, all: fs.all})
		s.pendingN[name] = uint32(len(s.pending))
	}
	return n
}

// Consecutive labels resolve right-to-left to match PUC-Rio error order; last=false before 'until'.
func (p *parser) addLabel(name StrID, line int32, last bool) NodeID {
	s, t, fs := &p.scope, p.t, p.fn()
	if old := p.findLabel(name); old != 0 {
		p.failPlain(p.line, "label '"+p.lexIn.strings[name]+"' already defined on line "+strconv.Itoa(int(t.Labels[old].Line)))
	}
	b := &s.blocks[len(s.blocks)-1]
	inf := labelInfo{top: fs.top, all: fs.all}
	depth := fs.depth
	if last {
		inf.top, inf.all, depth = b.top, b.all, b.depth
	}
	if int(name) >= len(s.labelN) {
		s.labelN = scopeGrow(s.labelN, len(p.lexIn.strings), int(name))
	}
	inf.shadow = s.labelN[name]
	id := LabelID(len(t.Labels))
	t.Labels = append(t.Labels, Label{Name: name, Func: fs.id, Line: line, Depth: depth})
	s.labInf = append(s.labInf, inf)
	s.labels = append(s.labels, id)
	s.labelN[name] = id

	if int(name) < len(s.pendingN) {
		p.resolveGotos(name, id, inf, b.pending)
	}
	return p.add(KindLabel, OpNone, line, uint32(id), 0, 0)
}

func (p *parser) resolveGotos(name StrID, id LabelID, inf labelInfo, base int) {
	s, t := &p.scope, p.t
	var firstInvalid *pendingJump
	for int(s.pendingN[name]) > base {
		g := &s.pending[s.pendingN[name]-1]
		s.pendingN[name] = g.prev
		if g.all < inf.all {
			firstInvalid = g
			continue
		}
		t.Nodes[g.node].A = uint32(id)
		s.jumps = append(s.jumps, jump{g.node, g.from, inf.top})
		g.node = 0
	}
	if g := firstInvalid; g != nil {
		v := inf.top
		for n := inf.all - 1; n > g.all; n-- {
			v = t.Locals[v].Outer
		}
		p.failPlain(p.line, "<goto "+p.lexIn.strings[name]+"> at line "+strconv.Itoa(int(g.line))+
			" jumps into the scope of '"+p.lexIn.strings[t.Locals[v].Name]+"'")
	}
	for len(s.pending) > base && s.pending[len(s.pending)-1].node == 0 {
		s.pending = s.pending[:len(s.pending)-1]
	}
}
