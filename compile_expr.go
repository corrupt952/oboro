package oboro

import (
	"math"

	"github.com/corrupt952/oboro/internal/syntax"
)

const (
	// One slot above PUC-Rio's 254 for values it folds without materializing; syntax/regs.go rejects overflows.
	maxRegs = 255
	// Threshold below which comparisons allocate fresh temporaries to avoid pinning values in weak tables.
	scarceRegs = 200
	maxField   = 0xffff
	maxKJ      = 0x7fff
	setBatch   = 50
)

type fnState struct {
	g      *State
	t      *syntax.Tree
	parent *fnState
	id     syntax.FuncID
	p      *proto
	free   int
	regs   []uint8

	kInt   map[int64]int
	kFloat map[uint64]int
	kStr   map[syntax.StrID]int
	kMisc  [3]int

	join int
	ends []int

	tested   int
	moveLine int32

	stat statState

	workspace
}

func (f *fnState) emit(line int32, i instr) int {
	f.p.Code = append(f.p.Code, i)
	f.p.Lines = append(f.p.Lines, line)
	if g := f.g; g != nil && g.loading != nil {
		if g.loaded++; g.loaded%workEvery == 0 {
			g.loading.work(0)
		}
	}
	return len(f.p.Code) - 1
}

func (f *fnState) here() int { return len(f.p.Code) }

func (f *fnState) patch(pcs []int, target int) {
	if len(pcs) > 0 && target > f.join {
		f.join = target
	}
	for _, pc := range pcs {
		j := int32(target - pc - 1)
		f.p.Code[pc] = f.p.Code[pc]&0xffffffff | instr(uint32(j))<<32
	}
}

func (f *fnState) lastLine() int32 {
	if n := len(f.p.Lines); n > 0 {
		return f.p.Lines[n-1]
	}
	return f.t.Funcs[f.id].Line
}

func (f *fnState) alloc(n int) int {
	r := f.free
	if r+n > maxRegs {
		panic(&syntax.Error{Chunk: f.t.Chunk, Line: int(f.lastLine()),
			Msg: "function or expression needs too many registers"})
	}
	f.free = r + n
	if f.free > int(f.p.MaxStack) {
		f.p.MaxStack = uint8(f.free)
	}
	return r
}

func (f *fnState) addK(v Value) int {
	f.p.K = append(f.p.K, v)
	return len(f.p.K) - 1
}

func (f *fnState) constInt(v int64) int {
	k, ok := f.kInt[v]
	if !ok {
		if f.kInt == nil {
			f.kInt = map[int64]int{}
		}
		k = f.addK(mkInt(v))
		f.kInt[v] = k
	}
	return k
}

func (f *fnState) constFloat(v float64) int {
	b := math.Float64bits(v)
	k, ok := f.kFloat[b]
	if !ok {
		if f.kFloat == nil {
			f.kFloat = map[uint64]int{}
		}
		k = f.addK(mkFloat(v))
		f.kFloat[b] = k
	}
	return k
}

func (f *fnState) constStr(s syntax.StrID) int {
	k, ok := f.kStr[s]
	if !ok {
		if f.kStr == nil {
			f.kStr = map[syntax.StrID]int{}
		}
		var so *strObj
		if f.g != nil {
			so = f.g.intern(f.t.Strings[s])
		} else {
			so = internSharedChunk(f.t.Strings[s])
		}
		k = f.addK(mkStrObj(so))
		f.kStr[s] = k
	}
	return k
}

// Long strings bypass immediate field encoding so the normal lookup path charges steps.
func (f *fnState) inField(k, most int) bool {
	return k <= most && len(f.p.K[k].str()) < chargeMin
}

func (f *fnState) constMisc(i int, v Value) int {
	if f.kMisc[i] == 0 {
		f.kMisc[i] = f.addK(v) + 1
	}
	return f.kMisc[i] - 1
}

func (f *fnState) constOf(id syntax.NodeID) (int, bool) {
	n := &f.t.Nodes[id]
	switch n.Kind {
	case syntax.KindNil:
		return f.constMisc(0, Nil), true
	case syntax.KindTrue:
		return f.constMisc(1, mkBool(true)), true
	case syntax.KindFalse:
		return f.constMisc(2, mkBool(false)), true
	case syntax.KindInt:
		return f.constInt(f.t.Int(id)), true
	case syntax.KindFloat:
		return f.constFloat(f.t.Float(id)), true
	case syntax.KindString:
		return f.constStr(syntax.StrID(n.A)), true
	}
	return 0, false
}

func (f *fnState) numConst(id syntax.NodeID, max int) (int, bool) {
	if k := f.t.Nodes[id].Kind; k != syntax.KindInt && k != syntax.KindFloat {
		return 0, false
	}
	k, _ := f.constOf(id)
	return k, k <= max
}

func (f *fnState) smallInt(id syntax.NodeID) (int, bool) {
	if f.t.Nodes[id].Kind != syntax.KindInt {
		return 0, false
	}
	v := f.t.Int(id)
	return int(v), v >= 0 && v <= maxField
}

func (f *fnState) exprTo(id syntax.NodeID, dst int) { f.genTo(id, dst, false) }

func (f *fnState) exprAny(id syntax.NodeID) int { return f.operand(id, -1) }

func (f *fnState) operand(id syntax.NodeID, tmp int) int {
	if n := &f.t.Nodes[id]; n.Kind == syntax.KindLocal {
		return int(f.regs[n.A])
	} else if n.Kind == syntax.KindUpvalue {
		if r := f.justRead(n.A, n.Line); r >= 0 {
			return r
		}
	}
	if tmp < 0 {
		tmp = f.alloc(1)
	}
	f.genTo(id, tmp, true)
	return tmp
}

// Emit opGetUp on the index line to match PUC-Rio line-hook order.
func (f *fnState) fieldObj(n *syntax.Node, tmp int) int {
	if u := &f.t.Nodes[n.A]; u.Kind == syntax.KindUpvalue && u.Line != n.Line {
		if tmp < 0 {
			tmp = f.alloc(1)
		}
		f.emit(n.Line, mkABC(opGetUp, tmp, int(u.A), 0))
		return tmp
	}
	return f.operand(syntax.NodeID(n.A), tmp)
}

// Skip locals because subsequent subexpressions may mutate them.
func (f *fnState) justRead(up uint32, line int32) int {
	last := f.here() - 1
	if last < f.join || last < 0 || f.p.Lines[last] != line {
		return -1
	}
	i := f.p.Code[last]
	r := int(i.a())
	if i.op() != opGetUp || i.b() != up || r >= f.free {
		return -1
	}
	for _, v := range f.stat.vars {
		if v.reg == r {
			return -1
		}
	}
	return r
}

func (f *fnState) loadK(line int32, dst, k int) {
	f.emit(line, mkABJ(opLoadK, dst, 0, int32(k)))
}

func (f *fnState) getField(line int32, dst, obj int, s syntax.StrID) {
	k := f.constStr(s)
	if f.inField(k, maxField) {
		f.emit(line, mkABC(opGetField, dst, obj, k))
		return
	}
	save := f.free
	r := f.alloc(1)
	f.loadK(line, r, k)
	f.emit(line, mkABC(opGetIndex, dst, obj, r))
	f.free = save
}

func placeLine(n *syntax.Node) int32 {
	if n.C != 0 {
		return int32(n.C)
	}
	return n.Line
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (f *fnState) genTo(id syntax.NodeID, dst int, fresh bool) {
	n := f.t.Nodes[id]
	save := f.free
	tmp := -1
	if fresh {
		tmp = dst
	}
	switch n.Kind {
	case syntax.KindNil:
		f.emit(n.Line, mkABC(opLoadNil, dst, 0, 0))
	case syntax.KindTrue:
		f.emit(n.Line, mkABC(opLoadBool, dst, 1, 0))
	case syntax.KindFalse:
		f.emit(n.Line, mkABC(opLoadBool, dst, 0, 0))
	case syntax.KindInt:
		if v := f.t.Int(id); v == int64(int32(v)) {
			f.emit(n.Line, mkABJ(opLoadI, dst, 0, int32(v)))
		} else {
			f.loadK(n.Line, dst, f.constInt(v))
		}
	case syntax.KindFloat, syntax.KindString:
		k, _ := f.constOf(id)
		f.loadK(n.Line, dst, k)
	case syntax.KindVararg:
		f.emit(n.Line, mkABC(opVararg, dst, 0, 2))
	case syntax.KindFunction:
		f.closure(syntax.FuncID(n.A), dst, n.Line)
	case syntax.KindLocal:
		if r := int(f.regs[n.A]); r != dst {
			f.emit(n.Line, mkABC(opMove, dst, r, 0))
		}
	case syntax.KindUpvalue:
		f.emit(n.Line, mkABC(opGetUp, dst, int(n.A), 0))
	case syntax.KindGlobal:
		if n.Op == syntax.EnvLocal {
			f.getField(n.Line, dst, int(f.regs[n.B]), syntax.StrID(n.A))
			break
		}
		k := f.constStr(syntax.StrID(n.A))
		if f.inField(k, maxField) {
			f.emit(n.Line, mkABC(opGetGlobal, dst, int(n.B), k))
		} else {
			r := f.alloc(1)
			f.emit(n.Line, mkABC(opGetUp, r, int(n.B), 0))
			f.getField(n.Line, dst, r, syntax.StrID(n.A))
		}
	case syntax.KindField:
		obj := f.fieldObj(&n, tmp)
		f.getField(n.Line, dst, obj, syntax.StrID(n.B))
	case syntax.KindIndex:
		f.index(&n, dst, tmp)
	case syntax.KindCall, syntax.KindMethod:
		if fresh && dst == f.free-1 {
			f.free = dst
		}
		line := n.Line
		if !fresh {
			line = f.moveLine
		}
		if r := f.call(id, 1); r != dst {
			f.emit(line, mkABC(opMove, dst, r, 0))
		}
	case syntax.KindParen:
		f.genTo(syntax.NodeID(n.A), dst, fresh)
	case syntax.KindUnary:
		if n.Op == syntax.OpNot {
			switch c := &f.t.Nodes[n.A]; {
			case c.Kind == syntax.KindAnd, c.Kind == syntax.KindOr, f.isBool(syntax.NodeID(n.A)):
				f.boolTo(id, dst, placeLine(&n), tmp)
			default:
				f.emit(n.Line, mkABC(opNot, dst, f.operand(syntax.NodeID(n.A), tmp), 0))
			}
			break
		}
		op := opUnm
		switch n.Op {
		case syntax.OpBNot:
			op = opBNot
		case syntax.OpLen:
			op = opLen
		}
		r := f.operand(syntax.NodeID(n.A), tmp)
		f.emit(n.Line, mkABC(op, dst, r, 0))
	case syntax.KindBinary:
		if n.Op >= syntax.OpEq {
			f.boolTo(id, dst, placeLine(&n), tmp)
		} else {
			f.arith(&n, dst, tmp)
		}
	case syntax.KindConcat:
		items := f.t.List(syntax.ListID(n.A))
		base := f.free
		if fresh && dst == base-1 {
			base = dst
			f.free = dst
		}
		for _, e := range items {
			f.genTo(syntax.NodeID(e), f.alloc(1), true)
		}
		f.emit(n.Line, mkABC(opConcat, dst, base, base+len(items)-1))
	case syntax.KindAnd, syntax.KindOr:
		exits := f.valueJump(syntax.NodeID(n.A), n.Kind == syntax.KindOr, dst, fresh, int32(n.C))
		f.testLine(exits, n.Line)
		f.genTo(syntax.NodeID(n.B), dst, fresh)
		f.patch(exits, f.here())
	case syntax.KindTable:
		f.table(&n, dst, fresh)
	default:
		panic("lua: non-expression node")
	}
	f.free = save
}

func (f *fnState) index(n *syntax.Node, dst, tmp int) {
	a, b := syntax.NodeID(n.A), syntax.NodeID(n.B)
	if v, ok := f.smallInt(b); ok {
		f.emit(n.Line, mkABC(opGetInt, dst, f.operand(a, tmp), v))
		return
	}
	if k := &f.t.Nodes[b]; k.Kind == syntax.KindString {
		f.getField(n.Line, dst, f.operand(a, tmp), syntax.StrID(k.A))
		return
	}
	if f.t.Nodes[a].Kind == syntax.KindUpvalue {
		// Match PUC-Rio by reading an upvalue table after evaluating the key.
		key := f.operand(b, tmp)
		if key == tmp {
			tmp = -1
		}
		obj := f.fieldObj(n, tmp)
		f.emit(n.Line, mkABC(opGetIndex, dst, obj, key))
		return
	}
	obj := f.operand(a, tmp)
	if obj == tmp {
		tmp = -1
	}
	key := f.operand(b, tmp)
	f.emit(n.Line, mkABC(opGetIndex, dst, obj, key))
}

var arithOps = [...]struct {
	r, k opcode
	m    mm
}{
	syntax.OpAdd:  {opAdd, opAddK, mmAdd},
	syntax.OpSub:  {opSub, opSubK, mmSub},
	syntax.OpMul:  {opMul, opMulK, mmMul},
	syntax.OpMod:  {opMod, opModK, mmMod},
	syntax.OpPow:  {opPow, opPowK, mmPow},
	syntax.OpDiv:  {opDiv, opDivK, mmDiv},
	syntax.OpIDiv: {opIDiv, opIDivK, mmIDiv},
	syntax.OpBAnd: {opBAnd, opBAndK, mmBAnd},
	syntax.OpBOr:  {opBOr, opBOrK, mmBOr},
	syntax.OpBXor: {opBXor, opBXorK, mmBXor},
	syntax.OpShl:  {opShl, opShlK, mmShl},
	syntax.OpShr:  {opShr, opShrK, mmShr},
}

func (f *fnState) arith(n *syntax.Node, dst, tmp int) {
	a, b := f.skipLeft(syntax.NodeID(n.A)), syntax.NodeID(n.B)
	o := &arithOps[n.Op]
	if k, ok := f.numConst(b, maxField); ok {
		x := 0
		if ka, ok := f.numConst(a, maxField); ok {
			x = f.lateK(f.t.Nodes[b].Line, ka, tmp)
		} else {
			x = f.operand(a, tmp)
			if line := f.t.Nodes[b].Line; line != n.Line && f.loadsRight(n.Op, b) {
				f.emit(n.Line, mkABC(o.r, dst, x, f.lateK(line, k, -1)))
				return
			}
		}
		f.emit(n.Line, mkABC(o.k, dst, x, k))
		return
	}
	if k, ok := f.numConst(a, maxField); ok {
		r := f.operand(b, tmp)
		if line := f.endLine(b); line != 0 && line != n.Line && f.loadsLeft(n.Op, a) {
			f.emit(n.Line, mkABC(o.r, dst, f.lateK(line, k, -1), r))
			return
		}
		f.emit(n.Line, mkABC(opKArith, dst, k, r)|instr(o.m)<<48)
		return
	}
	// Do not copy a local left operand; Lua 5.5 evaluates x + g() using x after g returns.
	x := f.operand(a, tmp)
	if x == tmp {
		tmp = -1
	}
	y := f.operand(b, tmp)
	f.emit(n.Line, mkABC(o.r, dst, x, y))
}

// Match PUC-Rio line-hook order by materializing the left numeric constant after the right operand.
func (f *fnState) lateK(line int32, k, tmp int) int {
	if tmp < 0 {
		tmp = f.alloc(1)
	}
	f.loadK(line, tmp, k)
	return tmp
}

func (f *fnState) loadsLeft(op syntax.Op, a syntax.NodeID) bool {
	switch op {
	case syntax.OpAdd, syntax.OpMul:
		return false
	case syntax.OpBAnd, syntax.OpBOr, syntax.OpBXor:
		return f.t.Nodes[a].Kind != syntax.KindInt
	case syntax.OpShl:
		return !f.inInstr(a)
	}
	return true
}

func (f *fnState) loadsRight(op syntax.Op, b syntax.NodeID) bool {
	switch op {
	case syntax.OpBAnd, syntax.OpBOr, syntax.OpBXor:
		return f.t.Nodes[b].Kind != syntax.KindInt
	case syntax.OpShl: // PUC-Rio negates the shift count to reuse SHR
		return !f.inInstr(b) || f.t.Int(b) == 128
	case syntax.OpShr:
		return !f.inInstr(b)
	}
	return false
}

func (f *fnState) inInstr(id syntax.NodeID) bool {
	return f.t.Nodes[id].Kind == syntax.KindInt && f.t.Int(id) >= -127 && f.t.Int(id) <= 128
}

func (f *fnState) endLine(id syntax.NodeID) int32 {
	for {
		n := &f.t.Nodes[id]
		switch n.Kind {
		case syntax.KindBinary, syntax.KindAnd, syntax.KindOr:
			id = syntax.NodeID(n.B)
		case syntax.KindUnary:
			id = syntax.NodeID(n.A)
		case syntax.KindConcat:
			items := f.t.List(syntax.ListID(n.A))
			id = syntax.NodeID(items[len(items)-1])
		case syntax.KindCall, syntax.KindMethod, syntax.KindTable, syntax.KindIndex, syntax.KindFunction, syntax.KindParen:
			return 0
		default:
			return n.Line
		}
	}
}

func (f *fnState) isBool(id syntax.NodeID) bool {
	n := &f.t.Nodes[id]
	return n.Kind == syntax.KindBinary && n.Op >= syntax.OpEq ||
		n.Kind == syntax.KindUnary && n.Op == syntax.OpNot
}

func (f *fnState) boolTo(id syntax.NodeID, dst int, line int32, tmp int) {
	j := f.condJumpTmp(id, true, tmp)
	f.emit(line, mkABC(opLoadBool, dst, 0, 0))
	f.emit(line, mkABJ(opJmp, 0, 0, 1))
	f.patch(j, f.here())
	f.emit(line, mkABC(opLoadBool, dst, 1, 0))
}

func constTruth(k syntax.Kind) (truth, ok bool) {
	switch k {
	case syntax.KindNil, syntax.KindFalse:
		return false, true
	case syntax.KindTrue, syntax.KindInt, syntax.KindFloat, syntax.KindString:
		return true, true
	}
	return false, false
}

func (f *fnState) condJump(id syntax.NodeID, want bool) []int { return f.condJumpTmp(id, want, -1) }

func (f *fnState) condJumpTmp(id syntax.NodeID, want bool, tmp int) []int {
	if f.free < scarceRegs {
		tmp = -1
	}
	n := f.t.Nodes[id]
	if truth, ok := constTruth(n.Kind); ok {
		if truth != want {
			return nil
		}
		return []int{f.emit(n.Line, mkABJ(opJmp, 0, 0, 0))}
	}
	a, b := syntax.NodeID(n.A), syntax.NodeID(n.B)
	switch n.Kind {
	case syntax.KindAnd, syntax.KindOr:
		short := n.Kind == syntax.KindOr
		if want == short {
			j := f.condJumpTmp(a, short, tmp)
			f.testLine(j, n.Line)
			return append(j, f.condJumpTmp(b, want, tmp)...)
		}
		skip := f.condJumpTmp(a, short, tmp)
		f.testLine(skip, n.Line)
		j := f.condJumpTmp(b, want, tmp)
		f.patch(skip, f.here())
		return j
	case syntax.KindUnary:
		if n.Op == syntax.OpNot {
			return f.condJumpTmp(a, !want, tmp)
		}
	case syntax.KindBinary:
		if n.Op >= syntax.OpEq {
			return []int{f.compare(&n, want, tmp)}
		}
	}
	save := f.free
	r := f.operand(id, tmp)
	f.free = save
	return []int{f.emit(n.Line, mkABJ(opTest, r, b2i(want), 0))}
}

func (f *fnState) compare(n *syntax.Node, want bool, tmp int) int {
	a, b := syntax.NodeID(n.A), syntax.NodeID(n.B)
	line := n.Line
	save := f.free
	defer func() { f.free = save }()
	kj := func(op opcode, r, k int) int {
		return f.emit(line, mkABJ(op, r, k|b2i(want)<<15, 0))
	}
	rj := func(op opcode, x, y int) int {
		return f.emit(line, mkABJ(op, x, y|b2i(want)<<8, 0))
	}
	if n.Op == syntax.OpEq || n.Op == syntax.OpNe {
		want = want == (n.Op == syntax.OpEq)
		if k, ok := f.constOf(b); ok && k <= maxKJ {
			return kj(opEqKJ, f.operand(a, tmp), k)
		}
		if k, ok := f.constOf(a); ok && k <= maxKJ {
			return kj(opEqKJ, f.operand(b, tmp), k)
		}
		x := f.operand(a, tmp)
		if x == tmp {
			tmp = -1
		}
		return rj(opEqJ, x, f.operand(b, tmp))
	}
	var right, left opcode
	switch n.Op {
	case syntax.OpLt:
		right, left = opLtKJ, opGtKJ
	case syntax.OpLe:
		right, left = opLeKJ, opGeKJ
	case syntax.OpGt:
		right, left = opGtKJ, opLtKJ
	default:
		right, left = opGeKJ, opLeKJ
	}
	if k, ok := f.numConst(b, maxKJ); ok {
		return kj(right, f.operand(a, tmp), k)
	}
	if k, ok := f.numConst(a, maxKJ); ok {
		return kj(left, f.operand(b, tmp), k)
	}
	x := f.operand(a, tmp)
	if x == tmp {
		tmp = -1
	}
	y := f.operand(b, tmp)
	switch n.Op {
	case syntax.OpLt:
		return rj(opLtJ, x, y)
	case syntax.OpLe:
		return rj(opLeJ, x, y)
	case syntax.OpGt:
		return rj(opLtJ, y, x)
	}
	return rj(opLeJ, y, x)
}

func (f *fnState) valueJump(id syntax.NodeID, want bool, dst int, fresh bool, line int32) []int {
	n := f.t.Nodes[id]
	if truth, ok := constTruth(n.Kind); ok {
		if truth != want {
			return nil
		}
		f.genTo(id, dst, fresh)
		return []int{f.emit(n.Line, mkABJ(opJmp, 0, 0, 0))}
	}
	if n.Kind == syntax.KindAnd || n.Kind == syntax.KindOr {
		a, b := syntax.NodeID(n.A), syntax.NodeID(n.B)
		short := n.Kind == syntax.KindOr
		if want == short {
			j := f.valueJump(a, want, dst, fresh, line)
			f.testLine(j, n.Line)
			return append(j, f.valueJump(b, want, dst, fresh, line)...)
		}
		t := -1
		if fresh {
			t = dst
		}
		skip := f.condJumpTmp(a, short, t)
		f.testLine(skip, n.Line)
		j := f.valueJump(b, want, dst, fresh, line)
		f.patch(skip, f.here())
		return j
	}
	tmp := -1
	if fresh {
		tmp = dst
	}
	if f.isBool(id) {
		skip := f.condJumpTmp(id, !want, tmp)
		f.emit(line, mkABC(opLoadBool, dst, b2i(want), 0))
		j := f.emit(line, mkABJ(opJmp, 0, 0, 0))
		f.patch(skip, f.here())
		return []int{j}
	}
	save := f.free
	r := f.operand(id, tmp)
	f.free = save
	if r == dst {
		return []int{f.emit(n.Line, mkABJ(opTest, r, b2i(want), 0))}
	}
	return []int{f.emit(n.Line, mkABJ(opTestSet, dst, r|b2i(want)<<8, 0))}
}

func (f *fnState) isMulti(id syntax.NodeID) bool {
	switch f.t.Nodes[id].Kind {
	case syntax.KindCall, syntax.KindMethod, syntax.KindVararg:
		return true
	}
	return false
}

func (f *fnState) multi(id syntax.NodeID, want int) {
	n := &f.t.Nodes[id]
	if n.Kind != syntax.KindVararg {
		f.call(id, want)
		return
	}
	if want == 0 {
		return
	}
	r := f.alloc(max(want, 1))
	f.free = r
	f.emit(n.Line, mkABC(opVararg, r, 0, want+1))
}

func (f *fnState) exprList(list syntax.ListID, base, want int, line int32) {
	items := f.t.List(list)
	for i, e := range items {
		id := syntax.NodeID(e)
		if i == len(items)-1 && f.isMulti(id) {
			if want < 0 {
				f.multi(id, -1)
				return
			}
			need := max(want-i, 0)
			f.multi(id, need)
			f.alloc(need)
			break
		}
		if want >= 0 && i >= want {
			save := f.free
			f.exprAny(id)
			f.free = save
			continue
		}
		f.genTo(id, f.alloc(1), true)
	}
	if k := base + want - f.free; want > 0 && k > 0 {
		f.emit(line, mkABC(opLoadNil, f.alloc(k), k-1, 0))
	}
}

func (f *fnState) callSetup(id syntax.NodeID) (base, b int) {
	n := f.t.Nodes[id]
	base = f.free
	fixed := 0
	if n.Kind == syntax.KindMethod {
		f.alloc(2)
		fixed = 1
		n.Line = f.t.Nodes[id-1].Line
		obj := f.operand(syntax.NodeID(n.A), base)
		if k := f.constStr(syntax.StrID(n.C)); f.inField(k, maxField) {
			f.emit(n.Line, mkABC(opSelf, base, obj, k))
		} else {
			f.emit(n.Line, mkABC(opMove, base+1, obj, 0))
			f.getField(n.Line, base, base+1, syntax.StrID(n.C))
		}
	} else {
		f.genTo(syntax.NodeID(n.A), f.alloc(1), true)
	}
	args := syntax.ListID(n.B)
	items := f.t.List(args)
	f.exprList(args, f.free, -1, n.Line)
	b = fixed + len(items) + 1
	if len(items) > 0 && f.isMulti(syntax.NodeID(items[len(items)-1])) {
		b = 0
	}
	f.free = base
	return base, b
}

func (f *fnState) call(id syntax.NodeID, nret int) int {
	base, b := f.callSetup(id)
	if nret > 0 {
		f.alloc(nret)
		f.free = base
	}
	f.emit(f.t.Nodes[id].Line, mkABC(opCall, base, b, nret+1))
	return base
}

func (f *fnState) tailCall(id syntax.NodeID) {
	base, b := f.callSetup(id)
	f.emit(f.t.Nodes[id].Line, mkABC(opTailCall, base, b, 0))
}

func (f *fnState) closure(id syntax.FuncID, dst int, _ int32) { // matches PUC-Rio by using the 'end' line
	p := compileFunc(f, id)
	f.p.Protos = append(f.p.Protos, p)
	f.emit(f.t.Funcs[id].EndLine, mkABJ(opClosure, dst, 0, int32(len(f.p.Protos)-1)))
}

func (f *fnState) table(n *syntax.Node, dst int, fresh bool) {
	t := dst
	if !fresh || dst != f.free-1 {
		t = f.alloc(1)
	}
	items := f.t.List(syntax.ListID(n.A))
	if n.B == 0 && len(items) > 0 && len(items) <= shapeMax && len(f.p.Shapes) < shapeBit {
		if idx, keyIdx, ok := f.recordShape(items); ok {
			f.emit(n.Line, mkABC(opNewTable, t, shapeBit|idx, 0))
			for j, e := range items {
				it := f.t.Nodes[e]
				save := f.free
				val := f.skipLeft(syntax.NodeID(it.B))
				key := int(keyIdx[j])
				if k, ok := f.constOf(val); ok && k <= maxField {
					f.emit(it.Line, mkABC(opSetFieldK, t, key, k)|instr(j)<<48)
				} else {
					f.emit(it.Line, mkABC(opSetField, t, key, f.exprAny(val))|instr(j)<<48)
				}
				f.free = save
			}
			if t != dst {
				f.emit(f.t.LastLine(syntax.ListID(n.A)), mkABC(opMove, dst, t, 0))
			}
			return
		}
	}
	f.emit(n.Line, mkABC(opNewTable, t, min(int(n.B), shapeBit-1), min(int(n.C), maxField)))
	done, pending := 0, 0
	flush := func(line int32, b int) {
		f.emit(line, mkABC(opSetList, t, b, done&0xffff)|instr(done>>16)<<48)
		done += pending
		pending = 0
		f.free = t + 1
	}
	var line int32
	for i, e := range items {
		id := syntax.NodeID(e)
		it := f.t.Nodes[id]
		line = it.Line
		if it.Kind == syntax.KindPair || it.Kind == syntax.KindNamed {
			save := f.free
			f.tableField(&it, t)
			f.free = save
			continue
		}
		if i == len(items)-1 && f.isMulti(id) {
			f.multi(id, -1)
			flush(f.t.LastLine(syntax.ListID(n.A)), 0)
			break
		}
		f.genTo(id, f.alloc(1), true)
		pending++
		if pending == setBatch {
			flush(line, pending)
		}
	}
	line = f.t.LastLine(syntax.ListID(n.A))
	if pending > 0 {
		flush(line, pending)
	}
	if t != dst {
		f.emit(line, mkABC(opMove, dst, t, 0))
	}
}

func (f *fnState) recordShape(items []uint32) (int, []uint16, bool) {
	var names [shapeMax]syntax.StrID
	for j, e := range items {
		it := f.t.Nodes[e]
		var name syntax.StrID
		switch it.Kind {
		case syntax.KindNamed:
			name = syntax.StrID(it.A)
		case syntax.KindPair:
			k := &f.t.Nodes[it.A]
			if k.Kind != syntax.KindString {
				return 0, nil, false
			}
			name = syntax.StrID(k.A)
		default:
			return 0, nil, false
		}
		if len(f.t.Strings[name]) >= bigStr {
			return 0, nil, false
		}
		for prev := 0; prev < j; prev++ {
			if names[prev] == name {
				return 0, nil, false
			}
		}
		names[j] = name
	}
	keyIdx := make([]uint16, len(items))
	strs := make([]*strObj, len(items))
	for j := range items {
		k := f.constStr(names[j])
		if !f.inField(k, maxField) {
			return 0, nil, false
		}
		keyIdx[j] = uint16(k)
		strs[j] = f.p.K[k].strObj()
	}
	sh := newShape(strs)
	if sh == nil {
		return 0, nil, false
	}
	idx := len(f.p.Shapes)
	f.p.Shapes = append(f.p.Shapes, sh)
	f.p.ShapeKeys = append(f.p.ShapeKeys, keyIdx)
	return idx, keyIdx, true
}

func (f *fnState) skipLeft(e syntax.NodeID) syntax.NodeID {
	for {
		n := f.t.Nodes[e]
		if n.Kind != syntax.KindAnd && n.Kind != syntax.KindOr || !f.t.Always(syntax.NodeID(n.A), n.Kind == syntax.KindAnd) {
			return e
		}
		j := f.condJump(syntax.NodeID(n.A), true)
		f.patch(j, f.here())
		e = syntax.NodeID(n.B)
	}
}

func (f *fnState) tableField(it *syntax.Node, t int) {
	val := syntax.NodeID(it.B)
	name, named := syntax.StrID(it.A), it.Kind == syntax.KindNamed
	var keyNode syntax.NodeID
	if !named {
		keyNode = f.skipLeft(syntax.NodeID(it.A))
		if v, ok := f.smallInt(keyNode); ok {
			f.emit(it.Line, mkABC(opSetInt, t, v, f.exprAny(f.skipLeft(val))))
			return
		}
		if k := &f.t.Nodes[keyNode]; k.Kind == syntax.KindString {
			name, named = syntax.StrID(k.A), true
		}
	}
	key, opR, opK := 0, opSetIndex, opSetIndexK
	if named {
		key = f.constStr(name)
		if f.inField(key, maxField) {
			opR, opK = opSetField, opSetFieldK
		} else {
			r := f.alloc(1)
			f.loadK(it.Line, r, key)
			key = r
		}
	} else {
		key = f.exprAny(keyNode)
	}
	val = f.skipLeft(val)
	if k, ok := f.constOf(val); ok && k <= maxField {
		f.emit(it.Line, mkABC(opK, t, key, k))
		return
	}
	f.emit(it.Line, mkABC(opR, t, key, f.exprAny(val)))
}
