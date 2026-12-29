package oboro

import (
	"fmt"
	"os"
	"strings"

	"github.com/corrupt952/oboro/internal/syntax"
)

func openDebug(L *Thread) {
	lib := mkTable(copyLib(shared().debug))
	L.setGlobal("debug", lib)
	pkgLoaded(L).setStr(L, L.g.intern("debug"), lib)
}

func debugLib(L *Thread) *Table {
	return L.newLib([]libFn{
		{"traceback", dbgTracebackFn}, {"getinfo", dbgGetInfo},
		{"getlocal", dbgGetLocal}, {"setlocal", dbgSetLocal},
		{"getupvalue", dbgGetUpvalue}, {"setupvalue", dbgSetUpvalue},
		{"upvalueid", dbgUpvalueID}, {"upvaluejoin", dbgUpvalueJoin},
		{"getmetatable", dbgGetMeta}, {"setmetatable", dbgSetMeta},
		{"getregistry", dbgRegistry}, {"getuservalue", dbgGetUserValue}, {"setuservalue", dbgSetUserValue},
		{"sethook", dbgSetHook}, {"gethook", dbgGetHook}, {"debug", dbgDebug},
	})
}

func dbgThread(L *Thread) (L1 *Thread, off int) {
	if v := L.arg(1); v.kind() == KThread {
		return v.thr(), 1
	}
	return L, 0
}

func dbgIsFn(v Value) bool { k := v.kind(); return k == KLuaFn || k == KGoFn }

// dbgDepth counts visible frames; the sentinel base frame is exposed as "[C]: in ?" only on the main thread.
func dbgDepth(L *Thread) int64 {
	n := int64(len(L.frames))
	if L != L.g.main && n > 0 {
		n--
	}
	return n
}

func dbgLevel(L *Thread, level int64) int {
	if level < 0 || level >= dbgDepth(L) {
		return -1
	}
	return len(L.frames) - 1 - int(level)
}

func dbgFrameFn(f *frame) Value {
	if f.cl != nil {
		return mkLua(f.cl)
	}
	if f.gf != nil {
		return mkGo(f.gf)
	}
	return Nil
}

func dbgPC(L *Thread, i int) int {
	f := &L.frames[i]
	pc := int(f.pc)
	if f.cl == nil || i+1 >= len(L.frames) || pc >= len(f.cl.p.Code) {
		return max(pc-1, 0)
	}
	up, next := &L.frames[i+1], f.cl.p.Code[pc]
	redo := false
	switch up.cont {

	case contStore:
		redo = next.op() == opConcat && L.stack[f.base+int32(next.b())].isSkip()
	case contCall, contNest:
		redo = next.op() == opTailCall && up.nret == -1 && up.fn == f.base+int32(next.a())
	}
	if redo {
		return pc
	}
	return max(pc-1, 0)
}

func dbgLine(L *Thread, i int) int {
	f := &L.frames[i]
	if f.cl == nil {
		return -1
	}
	if pc := dbgPC(L, i); pc < len(f.cl.p.Lines) {
		return int(f.cl.p.Lines[pc])
	}
	return -1
}

func dbgLocal(p *proto, n, pc int) *locVar {
	for i := range p.Locals {
		v := &p.Locals[i]
		if int(v.StartPC) > pc {
			break
		}
		if pc < int(v.EndPC) {
			if n--; n == 0 {
				return v
			}
		}
	}
	return nil
}

func dbgRegName(p *proto, reg, pc int) string {
	for i := range p.Locals {
		v := &p.Locals[i]
		if int(v.StartPC) > pc {
			break
		}
		if pc < int(v.EndPC) && int(v.Reg) == reg {
			return v.Name
		}
	}
	return ""
}

func dbgWrites(i instr, r int) bool {
	a := int(i.a())
	switch op := i.op(); op {
	case opLoadNil:
		return r >= a && r <= a+int(i.b())
	case opSelf:
		return r == a || r == a+1
	case opVararg, opCall, opTailCall:
		return r >= a
	case opForPrep, opForLoop:
		return r >= a && r <= a+3
	case opTForCall:
		return r >= a+4
	case opTForLoop:
		return r == a+2
	case opMove, opLoadI, opLoadK, opLoadBool, opGetUp, opGetGlobal, opGetField, opGetIndex, opGetInt,
		opNewTable, opClosure, opTestSet:
		return r == a
	default:
		return op >= opAdd && op <= opConcat && r == a
	}
}

func dbgIsJump(op opcode) bool {
	switch op {
	case opJmp, opTest, opTestSet, opForPrep, opTForPrep:
		return true
	}
	return op >= opEqJ && op <= opGeKJ
}

func dbgSetter(p *proto, pc, reg int) int {
	found, join := -1, 0
	for j := 0; j < pc && j < len(p.Code); j++ {
		i := p.Code[j]
		if dbgWrites(i, reg) {
			if found = j; j < join {
				found = -1
			}
		}
		if dbgIsJump(i.op()) {
			if to := j + 1 + int(i.sj()); to <= pc && to > join {
				join = to
			}
		}
	}
	return found
}

func dbgK(p *proto, k int) string {
	if k < len(p.K) && p.K[k].isStr() {
		return p.K[k].str()
	}
	return "?"
}

func dbgUpName(p *proto, u int) string {
	if u < len(p.Upvals) && p.Upvals[u].Name != "" {
		return p.Upvals[u].Name
	}
	return "?"
}

func dbgObjName(p *proto, pc, reg int) (name, what string) {
	for {
		if s := dbgRegName(p, reg, pc); s != "" {
			return s, "local"
		}
		if pc = dbgSetter(p, pc, reg); pc < 0 {
			return "", ""
		}
		i := p.Code[pc]
		switch i.op() {
		case opMove:
			if int(i.b()) >= int(i.a()) {
				return "", ""
			}
			reg = int(i.b())
			continue
		case opGetGlobal:
			return dbgK(p, int(i.c())), "global"
		case opGetField:
			if n, w := dbgObjName(p, pc, int(i.b())); n == "_ENV" && (w == "local" || w == "upvalue") {
				return dbgK(p, int(i.c())), "global"
			}
			return dbgK(p, int(i.c())), "field"
		case opGetIndex:
			if n, w := dbgObjName(p, pc, int(i.c())); w == "constant" {
				return n, "field"
			}
			return "?", "field"
		case opGetInt:
			return "integer index", "field"
		case opGetUp:
			return dbgUpName(p, int(i.b())), "upvalue"
		case opLoadK:
			if k := int(i.sj()); k < len(p.K) && p.K[k].isStr() {
				return p.K[k].str(), "constant"
			}
		case opSelf:
			return dbgK(p, int(i.c())), "method"
		}
		return "", ""
	}
}

var dbgArith = [...]string{"add", "sub", "mul", "div", "mod", "pow", "idiv", "band", "bor", "bxor", "shl", "shr"}

func dbgCalledName(L *Thread, i int) (name, what string) {
	if i <= 0 || L.frames[i].tail {
		return "", ""
	}
	if L.isHook(i) {
		return "?", "hook"
	}
	if i == 1 && L.fin {
		return "__gc", "metamethod"
	}
	if L.frames[i-1].cl == nil {
		return "", ""
	}
	f := &L.frames[i-1]
	p, pc := f.cl.p, dbgPC(L, i-1)
	if pc >= len(p.Code) {
		return "", ""
	}
	in := p.Code[pc]
	if dbgByZero(L, f, in) {
		return "", ""
	}
	switch op := in.op(); op {
	case opCall, opTailCall:
		L.chargeNames(p, pc)
		return dbgObjName(p, pc, int(in.a()))
	case opTForCall:
		return "for iterator", "for iterator"
	case opGetGlobal, opGetField, opGetIndex, opGetInt, opSelf, opCheckGlobal:
		name = "index"
	case opSetGlobal, opSetGlobalK, opSetField, opSetFieldK, opSetIndex, opSetIndexK, opSetInt:
		name = "newindex"
	case opKArith:
		if m := in.d(); m < uint32(mmCount) {
			name = mmNameList[m][2:]
		}
	case opUnm:
		name = "unm"
	case opBNot:
		name = "bnot"
	case opLen:
		name = "len"
	case opConcat:
		name = "concat"
	case opEqJ, opEqKJ:
		name = "eq"
	case opLtJ, opLtKJ, opGtKJ:
		name = "lt"
	case opLeJ, opLeKJ, opGeKJ:
		name = "le"
	case opClose, opReturn:
		name = "close"
	default:
		if op >= opAdd && op <= opShr {
			name = dbgArith[op-opAdd]
		} else if op >= opAddK && op <= opShrK {
			name = dbgArith[op-opAddK]
		}
	}
	if name == "" {
		return "", ""
	}
	return name, "metamethod"
}

func dbgByZero(L *Thread, f *frame, in instr) bool {
	b, c := in.b(), in.c()
	switch op := in.op(); op {
	case opMod, opIDiv:
		return L.stack[f.base+int32(b)].isNum() && L.stack[f.base+int32(c)].isNum()
	case opModK, opIDivK:
		return L.stack[f.base+int32(b)].isNum()
	case opKArith:
		return (mm(in.d()) == mmMod || mm(in.d()) == mmIDiv) && L.stack[f.base+int32(c)].isNum()
	}
	return false
}

func dbgGlobalName(L *Thread, fn Value) string {
	find := func(t *Table) string {
		L.g.chargeVals(int64(len(t.arr)) + int64(t.mask))
		for k, v, ok, _ := t.next(Nil); ok; k, v, ok, _ = t.next(k) {
			if k.isStr() && v == fn {
				return k.str()
			}
		}
		return ""
	}
	if s := find(L.g.globals); s != "" {
		return s
	}
	loaded := L.g.registry.getStr(L.g.intern("_LOADED"))
	if !loaded.isTable() {
		return ""
	}
	if s := find(loaded.tab()); s != "" {
		return s
	}
	t := loaded.tab()
	for k, v, ok, _ := t.next(Nil); ok; k, v, ok, _ = t.next(k) {
		if k.isStr() && v.isTable() && v.tab() != L.g.globals {
			if s := find(v.tab()); s != "" {
				return k.str() + "." + s
			}
		}
	}
	return ""
}

func dbgTrace(L *Thread, msg string, hasMsg bool, level int64) string {
	const head, tail = 10, 11
	var b strings.Builder
	if hasMsg {
		b.WriteString(msg)
		b.WriteByte('\n')
	}
	b.WriteString("stack traceback:")
	if level < 0 {
		return b.String()
	}
	last := dbgDepth(L) - 1
	skipAt := int64(-1)
	if last-level > head+tail {
		skipAt = level + head
	}
	for ; level <= last; level++ {
		if level == skipAt {
			// Lua reports one fewer skipped level than actually omitted.
			fmt.Fprintf(&b, "\n\t...\t(skipping %d levels)", last-level-tail)
			level = last - tail
			continue
		}
		i := dbgLevel(L, level)
		f := &L.frames[i]
		if f.cl == nil {
			b.WriteString("\n\t[C]: in ")
		} else {
			fmt.Fprintf(&b, "\n\t%s:", syntax.ChunkID(f.cl.p.Source))
			if n := dbgLine(L, i); n > 0 {
				fmt.Fprintf(&b, "%d:", n)
			}
			b.WriteString(" in ")
		}
		if name, what := dbgCalledName(L, i); what != "" {
			b.WriteString(what + " '" + cStr(name) + "'")
		} else if s := dbgGlobalName(L, dbgFrameFn(f)); s != "" {
			b.WriteString("function '" + cStr(s) + "'")
		} else if f.cl == nil {
			b.WriteByte('?')
		} else if f.cl.p.LineDef == 0 {
			b.WriteString("main chunk")
		} else {
			fmt.Fprintf(&b, "function <%s:%d>", syntax.ChunkID(f.cl.p.Source), f.cl.p.LineDef)
		}
		if i > 0 && f.tail {
			b.WriteString("\n\t(...tail calls...)")
		}
	}
	return b.String()
}

func dbgTracebackFn(L *Thread) int {
	L1, off := dbgThread(L)
	msg := L.arg(off + 1)
	if !msg.isNil() && !msg.isStr() && !msg.isNum() {
		L.push(msg)
		return 1
	}
	def := int64(0)
	if L1 == L {
		def = 1
	}
	level := int64(int32(L.optInt(off+2, def)))
	s := ""
	if !msg.isNil() {
		s = cStr(L.tostring(msg))
	}
	L.pushStr(dbgTrace(L1, s, !msg.isNil(), level))
	return 1
}

func dbgGetInfo(L *Thread) int {
	L1, off := dbgThread(L)
	opts := L.optCStr(off+2, "flnSrut")
	if strings.HasPrefix(opts, ">") {
		L.argError(off+2, "invalid option '>'")
	}
	fn, fi := L.arg(off+1), -1
	if !dbgIsFn(fn) {
		if fi = dbgLevel(L1, int64(int32(L.checkInt(off+1)))); fi < 0 {
			L.pushNil()
			return 1
		}
		fn = dbgFrameFn(&L1.frames[fi])
	}
	if strings.ContainsFunc(opts, func(r rune) bool { return !strings.ContainsRune("SlnrutLf", r) }) {
		L.argError(off+2, "invalid option")
	}
	var p *proto
	if fn.kind() == KLuaFn {
		p = fn.lfn().p
	}
	t := newTable(0, 16)
	L.g.noteAlloc(tableAllocBytes(0, 16))
	set := func(k string, v Value) { t.setStr(L, L.g.intern(k), v) }
	setI := func(k string, n int) { set(k, mkInt(int64(n))) }
	for _, o := range opts {
		switch o {
		case 'S':
			src, short, what, from, to := "=[C]", "[C]", "C", -1, -1
			if p != nil {
				src, short, what, from, to = p.Source, syntax.ChunkID(p.Source), "Lua", int(p.LineDef), int(p.LastLine)
				if from == 0 {
					what, to = "main", 0
				}
			}
			set("source", mkStr(src))
			set("short_src", mkStr(short))
			set("what", mkStr(what))
			setI("linedefined", from)
			setI("lastlinedefined", to)
		case 'l':
			n := -1
			if fi >= 0 {
				n = dbgLine(L1, fi)
			}
			setI("currentline", n)
		case 'u':
			n, np, va := 0, 0, true
			if p != nil {
				n, np, va = len(fn.lfn().ups()), int(p.NumParams), p.IsVararg
			} else if fn.kind() == KGoFn {
				n = len(fn.gfn().ups)
			}
			setI("nups", n)
			setI("nparams", np)
			set("isvararg", mkBool(va))
		case 'n':
			name, what := "", ""
			if fi >= 0 {
				name, what = dbgCalledName(L1, fi)
			}
			if what != "" {
				set("name", mkStr(cStr(name)))
			}
			set("namewhat", mkStr(what))
		case 'r':
			first, cnt := 0, 0
			if h := L1.hs; h != nil && h.in && h.frame == fi+1 {
				first, cnt = h.first, h.n
			}
			setI("ftransfer", first)
			setI("ntransfer", cnt)
		case 't':
			set("istailcall", mkBool(fi > 0 && L1.frames[fi].tail))
		case 'L':
			if p != nil {
				set("activelines", mkTable(dbgActiveLines(L, p)))
			}
		case 'f':
			set("func", fn)
		}
	}
	L.push(mkTable(t))
	return 1
}

func dbgActiveLines(L *Thread, p *proto) *Table {
	L.g.chargeVals(int64(len(p.Lines)))
	t := newTable(0, 0)
	L.g.noteAlloc(tableBytes)
	for pc, n := range p.Lines {
		if pc == 0 && p.IsVararg && len(p.Code) > 0 && p.Code[0].op() == opVarargPrep {
			continue
		}
		t.setInt(L, int64(n), mkBool(true))
	}
	return t
}

func dbgSlot(L *Thread, fi int, n int64) (string, int) {
	f := &L.frames[fi]
	base := int64(f.base)
	if f.cl != nil {
		if n < 0 {
			if -n > int64(f.nva) {
				return "", 0
			}
			return "(vararg)", int(base - int64(f.nva) - n - 1)
		}
		if n <= 255 {
			if v := dbgLocal(f.cl.p, int(n), dbgPC(L, fi)); v != nil {
				return v.Name, int(base) + int(v.Reg)
			}
		}
	}
	limit := int64(f.top)
	if fi+1 < len(L.frames) {
		limit = int64(L.frames[fi+1].fn)
	} else if f.cl != nil {
		limit = int64(L.top)
	}
	if n <= 0 || n > limit-base || base+n > int64(len(L.stack)) {
		return "", 0
	}
	if f.cl != nil {
		return "(temporary)", int(base + n - 1)
	}
	return "(C temporary)", int(base + n - 1)
}

func dbgGetLocal(L *Thread) int {
	L1, off := dbgThread(L)
	n := int64(int32(L.checkInt(off + 2)))
	if f := L.arg(off + 1); dbgIsFn(f) {
		if f.kind() == KLuaFn && n > 0 && n <= int64(f.lfn().p.NumParams) {
			if v := dbgLocal(f.lfn().p, int(n), 0); v != nil {
				L.pushStr(v.Name)
				return 1
			}
		}
		L.pushNil()
		return 1
	}
	fi := dbgLevel(L1, int64(int32(L.checkInt(off+1))))
	if fi < 0 {
		L.argError(off+1, "level out of range")
	}
	name, at := dbgSlot(L1, fi, n)
	if name == "" {
		L.pushNil()
		return 1
	}
	v := L1.stack[at]
	L.pushStr(name)
	L.push(v)
	return 2
}

func dbgSetLocal(L *Thread) int {
	L1, off := dbgThread(L)
	level := int64(int32(L.checkInt(off + 1)))
	n := int64(int32(L.checkInt(off + 2)))
	fi := dbgLevel(L1, level)
	if fi < 0 {
		L.argError(off+1, "level out of range")
	}
	v := L.checkAny(off + 3)
	name, at := dbgSlot(L1, fi, n)
	if name == "" {
		L.pushNil()
		return 1
	}
	L1.stack[at] = v
	L.pushStr(name)
	return 1
}

func dbgCheckFn(L *Thread, i int) Value {
	f := L.arg(i)
	if !dbgIsFn(f) {
		L.typeError(i, "function")
	}
	return f
}

func dbgUp(f Value, n int64) (string, *Value) {
	if f.kind() == KGoFn {
		if ups := f.gfn().ups; n >= 1 && n <= int64(len(ups)) {
			return "", &ups[n-1]
		}
		return "", nil
	}
	c := f.lfn()
	if n < 1 || n > int64(len(c.ups())) {
		return "", nil
	}
	name := "(no name)"
	if int(n) <= len(c.p.Upvals) && c.p.Upvals[n-1].Name != "" {
		name = c.p.Upvals[n-1].Name
	}
	return name, c.ups()[n-1].v
}

func dbgGetUpvalue(L *Thread) int {
	n := L.checkInt(2)
	name, v := dbgUp(dbgCheckFn(L, 1), int64(int32(n)))
	if v == nil {
		return 0
	}
	val := *v
	L.pushStr(name)
	L.push(val)
	return 2
}

func dbgSetUpvalue(L *Thread) int {
	val := L.checkAny(3)
	n := L.checkInt(2)
	name, v := dbgUp(dbgCheckFn(L, 1), int64(int32(n)))
	if v == nil {
		return 0
	}
	*v = val
	L.pushStr(name)
	return 1
}

func dbgCheckUp(L *Thread, fi, ni int) (f Value, n int, v *Value) {
	k := int64(int32(L.checkInt(ni)))
	f = dbgCheckFn(L, fi)
	_, v = dbgUp(f, k)
	return f, int(k), v
}

func dbgUpvalueID(L *Thread) int {
	f, k, v := dbgCheckUp(L, 1, 2)
	L.push(upvalIDValue(f, int64(k), v))
	return 1
}

func dbgUpvalueJoin(L *Thread) int {
	check := func(fi, ni int) (Value, int) {
		f, n, v := dbgCheckUp(L, fi, ni)
		if v == nil {
			L.argError(ni, "invalid upvalue index")
		}
		return f, n
	}
	f1, n1 := check(1, 2)
	f2, n2 := check(3, 4)
	if f1.kind() != KLuaFn {
		L.argError(1, "Lua function expected")
	}
	if f2.kind() != KLuaFn {
		L.argError(3, "Lua function expected")
	}
	f1.lfn().ups()[n1-1] = f2.lfn().ups()[n2-1]
	return 0
}

func dbgGetMeta(L *Thread) int {
	o := L.checkAny(1)
	if m := L.metaOf(o); m != nil {
		L.g.exposeOf(o)
		L.push(mkTable(m))
	} else {
		L.pushNil()
	}
	return 1
}

func dbgSetMeta(L *Thread) int {
	v, mv := L.arg(1), L.arg(2)
	var m *Table
	if mv.isTable() {
		m = mv.tab()
	} else if !mv.isNil() || L.nargs() < 2 {
		L.typeError(2, "nil or table")
	}
	switch k := v.kind(); k {
	case KTable:
		t := v.tab()
		t.meta, t.weak = m, 0
		if m != nil {
			if s := m.getStr(L.g.mmNames[mmMode]); s.isStr() {
				if strings.Contains(cStr(s.str()), "k") {
					t.weak |= 1
				}
				if strings.Contains(cStr(s.str()), "v") {
					t.weak |= 2
				}
			}
		}
		L.g.gcTrack(v, m)
	case KUserdata:
		v.ud().meta = m
		L.g.gcTrack(v, m)
	case KInt, KFloat:
		L.g.mt[KInt], L.g.mt[KFloat] = m, m
	case KTrue, KFalse:
		L.g.mt[KTrue], L.g.mt[KFalse] = m, m
	case KLuaFn, KGoFn:
		L.g.mt[KLuaFn], L.g.mt[KGoFn] = m, m
	default:
		L.g.mt[k] = m
	}
	L.push(v)
	return 1
}

func dbgRegistry(L *Thread) int {
	L.g.expose()
	L.push(mkTable(L.g.registry))
	return 1
}

// userValues hides internal parent/key slots of Go reference userdata (api_ref.go)
// so Lua cannot create cyclic parents and overflow the Go stack.
func userValues(u *userdata) []Value {
	if isRefUD(u) {
		return nil
	}
	return u.uvs()
}

func dbgGetUserValue(L *Thread) int {
	n := int64(int32(L.optInt(2, 1)))
	u := L.arg(1)
	if u.kind() != KUserdata || n < 1 || n > int64(len(userValues(u.ud()))) {
		L.pushNil()
		return 1
	}
	L.push(u.ud().uvs()[n-1])
	L.pushBool(true)
	return 2
}

func dbgSetUserValue(L *Thread) int {
	n := int64(int32(L.optInt(3, 1)))
	u := L.arg(1)
	if u.kind() != KUserdata {
		L.typeError(1, "userdata")
	}
	v := L.checkAny(2)
	if n < 1 || n > int64(len(userValues(u.ud()))) {
		L.pushNil()
		return 1
	}
	u.ud().uvs()[n-1] = v
	L.push(u)
	return 1
}

func dbgHooks(L *Thread) *Table {
	k := L.g.intern("_HOOKKEY")
	if v := L.g.registry.getStr(k); v.isTable() {
		return v.tab()
	}
	t, mt := newTable(0, 1), newTable(0, 1)
	mt.setStr(L, L.g.intern("__mode"), mkStr("k"))
	t.meta, t.weak = mt, 1
	L.g.registry.setStr(L, k, mkTable(t))
	return t
}

func dbgSetHook(L *Thread) int {
	L1, off := dbgThread(L)
	f := L.arg(off + 1)
	mask, bits, count := "", 0, int64(0)
	if !f.isNil() {
		s := L.checkCStr(off + 2)
		dbgCheckFn(L, off+1)
		count = max(int64(int32(L.optInt(off+3, 0))), 0)
		for j, c := range []string{"c", "r", "l"} {
			if strings.Contains(s, c) {
				mask += c
				bits |= 1 << j
			}
		}
	}
	if mask == "" && count == 0 {
		if !L1.hook.isNil() {
			L1.hook = Nil
			L1.setHook(0, 0)
			dbgHooks(L).set(L, mkThread(L1), Nil)
		}
		return 0
	}
	e := newTable(2, 0)
	e.setInt(L, 1, mkStr(mask))
	e.setInt(L, 2, mkInt(count))
	L1.hook = f
	L1.setHook(bits, count)
	dbgHooks(L).set(L, mkThread(L1), mkTable(e))
	return 0
}

func dbgGetHook(L *Thread) int {
	L1, _ := dbgThread(L)
	if L1.hook.isNil() {
		L.pushNil()
		return 1
	}
	L.push(L1.hook)
	if e := dbgHooks(L).get(mkThread(L1)); e.isTable() {
		L.push(e.tab().getInt(1))
		L.push(e.tab().getInt(2))
	} else {
		L.pushStr("")
		L.pushInt(0)
	}
	return 3
}

// dbgReadLine reads one line from stdin without buffering ahead so it does not steal from io.
func dbgReadLine() (string, bool) {
	var line []byte
	var c [1]byte
	for {
		if n, err := os.Stdin.Read(c[:]); n == 0 && err != nil {
			return string(line), len(line) > 0
		} else if n == 0 {
			continue
		}
		if c[0] == '\n' {
			return string(line), true
		}
		line = append(line, c[0])
	}
}

func dbgDebug(L *Thread) int {
	for {
		os.Stderr.WriteString("lua_debug> ")
		line, ok := dbgReadLine()
		if !ok || line == "cont" {
			return 0
		}
		c, err := L.loadChunk(line+"\n", "=(debug command)", mkTable(L.g.globals))
		if err != nil {
			msg := err.Error()
			if e, ok := err.(*Error); ok {
				msg = L.tostring(e.Value)
			}
			fmt.Fprintln(os.Stderr, msg)
			continue
		}
		if r := L.call(mkGoFn("pcall", goPcall), mkLua(c)); len(r) > 1 && r[0].falsy() {
			msg := r[1]
			fmt.Fprintln(os.Stderr, L.tostring(msg))
		}
	}
}
