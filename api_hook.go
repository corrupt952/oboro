package oboro

// HookEvent selects events that trigger a hook callback passed to State.SetHook.
type HookEvent uint8

const (
	HookCall   HookEvent = 1 << iota // function call (including tail calls)
	HookReturn                       // function return
	HookLine                         // line change
	HookCount                        // instruction count interval
)

// HookInfo describes the active function when a hook callback runs.
type HookInfo struct {
	Event  HookEvent // single triggering event
	Source string    // chunk source name, or "[Go]" for Go functions
	Line   int       // current line, or 0 if unknown
	Name   string    // function name, or empty if unknown
}

// SetHook registers fn to be called on the events in on, every count
// instructions for HookCount. Returning a non-nil error raises a Lua error
// catchable by pcall. It replaces any debug.sethook hook and applies to the
// main thread, the current thread, and newly created coroutines; pass 0 or nil
// to remove.
func (g *State) SetHook(on HookEvent, count int, fn func(HookInfo) error) {
	f, mask, n := Nil, 0, int64(0)
	if fn != nil {
		for _, e := range [...]struct {
			ev  HookEvent
			bit int
		}{{HookCall, hookCall}, {HookReturn, hookRet}, {HookLine, hookLine}} {
			if on&e.ev != 0 {
				mask |= e.bit
			}
		}
		if on&HookCount != 0 {
			n = int64(max(count, 1))
		}
		if mask != 0 || n != 0 {
			f = mkGoFn("hook", func(L *Thread) int {
				if err := fn(L.hookInfo()); err != nil {
					L.throwGo(err)
				}
				return 0
			})
			f.gfn().ups = []Value{mkStrObj(goHookMark)}
		}
	}
	g.main.setGoHook(f, mask, n)
	if g.cur != g.main {
		g.cur.setGoHook(f, mask, n)
	}
}

// RemoveHook removes the hook registered with SetHook.
func (g *State) RemoveHook() { g.SetHook(0, 0, nil) }

var goHookMark = &strObj{hdr: hdr{KString}, s: "go hook"}

func init() { goHookMark.share() }

func (L *Thread) setGoHook(f Value, mask int, count int64) {
	dbgHooks(L).set(L, mkThread(L), Nil)
	L.hook = f
	L.setHook(mask, count)
}

func isGoHook(f *goFunc) bool {
	return f != nil && len(f.ups) == 1 && f.ups[0].p == mkStrObj(goHookMark).p
}

func inheritHook(g *State, co *Thread) {
	if f, h := g.main.hook, g.main.hs; f.kind() == KGoFn && isGoHook(f.gfn()) {
		co.hook = f
		co.setHook(h.mask, h.count)
	}
}

func (L *Thread) hookInfo() HookInfo {
	in := HookInfo{Source: "[Go]"}
	switch L.arg(1).str() {
	case "return":
		in.Event = HookReturn
	case "line":
		in.Event = HookLine
	case "count":
		in.Event = HookCount
	default:
		in.Event = HookCall
	}
	i := len(L.frames) - 2
	if i < 1 {
		return in
	}
	if f := &L.frames[i]; f.cl != nil {
		in.Source = chunkID(f.cl.p.Source)
		in.Line = max(f.lineAt(L.framePC(f)), 0)
	}
	if n, ok := L.arg(2).Int(); ok {
		in.Line = int(n)
	}
	_, in.Name = L.funcNameAt(i)
	return in
}

// UsedMemory returns the approximate live Lua memory in bytes, matching
// WithMemoryLimit accounting.
func (g *State) UsedMemory() int64 {
	x := g.ext()
	g.drainHostAlloc(x)
	live := g.liveSize()
	x.lastLive, x.lastLiveAt = live, g.allocated
	if lim := g.limits.memory; lim > 0 && lim == x.memLim && live <= lim {
		g.memNext = max(g.memNext, addSat(g.allocated, max(lim-live, lim/8)))
	}
	return live
}

// SampleInfo describes the active frame when a safepoint sample callback runs.
type SampleInfo struct {
	Source string // chunk source name, or "[Go]" for Go functions
	Line   int    // current line, or 0 if unknown
	Name   string // function name, or empty if unknown
	PC     int    // bytecode PC, or -1 if unknown
}

// SetSampleHook registers fn to be called at intervals of every budgeted steps
// (calls and loop back-edges) at VM safepoints without disabling numeric loop
// optimization. Returning a non-nil error raises a Lua error catchable by
// pcall. Pass every <= 0 or fn == nil to remove.
func (g *State) SetSampleHook(every int64, fn func(SampleInfo) error) {
	x := g.ext()
	if every <= 0 || fn == nil {
		if x.depth > 0 && !x.inSample && !x.finOn && x.limited {
			g.settle(x)
		}
		x.sampleFn, x.sampleEvery, x.sampleLeft, x.sampleSlice = nil, 0, 0, 0
		if x.depth > 0 && !x.inSample && !x.finOn {
			if x.limited {
				g.refill(x)
			} else if x.gc.active {
				g.budget = gcSlice
			} else {
				g.budget = freeBudget
			}
		}
		return
	}
	if x.depth > 0 && !x.inSample && !x.finOn && x.limited {
		g.settle(x)
	}
	x.sampleFn, x.sampleEvery, x.sampleLeft = fn, every, every
	if x.depth > 0 && !x.inSample && !x.finOn {
		if x.limited {
			g.refill(x)
		} else {
			n := int64(freeBudget)
			if x.gc.active {
				n = gcSlice
			}
			n = min(n, sampleBudget(every))
			x.sampleSlice, g.budget = n, n
		}
	}
}

// RemoveSampleHook removes the hook registered with SetSampleHook.
func (g *State) RemoveSampleHook() { g.SetSampleHook(0, nil) }

func (L *Thread) sampleInfo() SampleInfo {
	in := SampleInfo{Source: "[Go]", PC: -1}
	i := len(L.frames) - 1
	if i < 1 {
		return in
	}
	f := &L.frames[i]
	if f.cl != nil {
		p := f.cl.p
		if p.shortSrc == "" {
			p.shortSrc = chunkID(p.Source)
		}
		in.Source = p.shortSrc
		pc := int(f.pc)
		if !L.g.atLoop {
			pc = L.framePC(f)
		}
		if pc < 0 {
			pc = 0
		}
		in.PC = pc
		in.Line = max(f.lineAt(pc), 0)
	}
	if !f.tail && !f.entry && i >= 2 {
		if pf := &L.frames[i-1]; pf.cl != nil {
			_, in.Name = calledName(pf.cl.p, L.framePC(pf))
		}
	}
	return in
}

func (L *Thread) runSample(x *ext) {
	fn := x.sampleFn
	if fn == nil || x.inSample || x.finOn {
		return
	}
	info := L.sampleInfo()
	fi := len(L.frames) - 1
	oldTop, oldLTop, oldAtLoop := L.frames[fi].top, L.top, L.g.atLoop
	L.frames[fi].top = L.freeTop()
	if oldAtLoop {
		L.loopFrame = int32(fi)
	}
	L.g.atLoop = false
	x.inSample = true
	defer func() {
		L.loopFrame = 0
		L.g.atLoop = oldAtLoop
		L.top = oldLTop
		if fi < len(L.frames) {
			L.frames[fi].top = oldTop
		}
		x.inSample = false
		if x.finOn {
			return
		}
		g := L.g
		if x.sampleFn == nil {
			if x.limited {
				g.settle(x)
				g.refill(x)
			} else if x.gc.active {
				g.budget = gcSlice
			} else {
				g.budget = freeBudget
			}
			return
		}
		if want := sampleBudget(x.sampleLeft); want < g.budget {
			if x.limited {
				g.settle(x)
				g.refill(x)
			} else {
				x.sampleSlice, g.budget = want, want
			}
		}
	}()
	err := fn(info)
	L.g.atLoop = oldAtLoop
	if err != nil {
		L.loopLine()
		L.throwGo(err)
	}
}

type Frame struct {
	Source      string
	Name        string
	Op          string
	PC          int
	Line        int
	LineDefined int
	Kind        Kind
	TailCall    bool
}

type Local struct {
	Name  string
	Value Value
}

func frameIndex(L *Thread, level int) int {
	if level < 0 || level >= len(L.frames)-1 {
		return -1
	}
	i := len(L.frames) - 1 - level
	if h := L.hs; h != nil && h.in && i <= h.frame && h.frame < len(L.frames) && isGoHook(L.frames[h.frame].gf) {
		i--
	}
	return i
}

func inspectPC(L *Thread, i int) int {
	if i == int(L.loopFrame) {
		return int(L.frames[i].pc)
	}
	return dbgPC(L, i)
}

func Frames(g *State, dst []Frame) int {
	L := g.cur
	for n := range dst {
		i := frameIndex(L, n)
		if i < 1 {
			return n
		}
		f := &L.frames[i]
		info := Frame{Kind: KGoFn, Source: "[Go]", PC: -1, TailCall: f.tail}
		if f.cl != nil {
			p := f.cl.p
			info.Kind = KLuaFn
			info.Source = "[string]"
			if s := p.Source; len(s) != 0 && (s[0] == '@' || s[0] == '=') {
				info.Source = s[1:]
			}
			info.LineDefined = int(p.LineDef)
			info.PC = inspectPC(L, i)
			info.Line = max(0, f.lineAt(info.PC))
			if info.PC < len(p.Code) {
				info.Op = instructionNames[p.Code[info.PC].op()]
			}
		}
		if caller := &L.frames[i-1]; !f.tail && !f.entry && !L.isHook(i) && caller.cl != nil {
			_, info.Name = calledName(caller.cl.p, inspectPC(L, i-1))
		}
		if info.Name == "" && f.gf != nil {
			info.Name = f.gf.name
		}
		dst[n] = info
	}
	return len(dst)
}

func Locals(g *State, level int, dst []Local) int {
	L := g.cur
	i := frameIndex(L, level)
	if i < 1 || L.frames[i].cl == nil || len(dst) == 0 {
		return 0
	}
	f := &L.frames[i]
	pc := int32(inspectPC(L, i))
	n := 0
	for _, v := range f.cl.p.Locals {
		if v.StartPC > pc || n == len(dst) {
			break
		}
		if pc >= v.EndPC || v.Name == "" || v.Name[0] == '(' {
			continue
		}
		dst[n] = Local{Name: v.Name, Value: g.hold(L.stack[int(f.base)+int(v.Reg)])}
		n++
	}
	return n
}

var instructionNames = [opCount]string{
	opMove: "MOVE", opLoadI: "LOADI", opLoadK: "LOADK", opLoadNil: "LOADNIL",
	opLoadBool: "LOADBOOL", opGetUp: "GETUP", opSetUp: "SETUP", opGetGlobal: "GETGLOBAL",
	opSetGlobal: "SETGLOBAL", opSetGlobalK: "SETGLOBALK", opGetField: "GETFIELD", opSetField: "SETFIELD",
	opSetFieldK: "SETFIELDK", opGetIndex: "GETINDEX", opSetIndex: "SETINDEX", opSetIndexK: "SETINDEXK",
	opGetInt: "GETINT", opSetInt: "SETINT", opSelf: "SELF", opNewTable: "NEWTABLE",
	opSetList: "SETLIST", opClosure: "CLOSURE", opVararg: "VARARG", opAdd: "ADD",
	opSub: "SUB", opMul: "MUL", opDiv: "DIV", opMod: "MOD",
	opPow: "POW", opIDiv: "IDIV", opBAnd: "BAND", opBOr: "BOR",
	opBXor: "BXOR", opShl: "SHL", opShr: "SHR", opAddK: "ADDK",
	opSubK: "SUBK", opMulK: "MULK", opDivK: "DIVK", opModK: "MODK",
	opPowK: "POWK", opIDivK: "IDIVK", opBAndK: "BANDK", opBOrK: "BORK",
	opBXorK: "BXORK", opShlK: "SHLK", opShrK: "SHRK", opKArith: "KARITH",
	opUnm: "UNM", opBNot: "BNOT", opNot: "NOT", opLen: "LEN",
	opConcat: "CONCAT", opJmp: "JMP", opLoop: "LOOP", opTest: "TEST",
	opTestSet: "TESTSET", opEqJ: "EQJ", opLtJ: "LTJ", opLeJ: "LEJ",
	opEqKJ: "EQKJ", opLtKJ: "LTKJ", opLeKJ: "LEKJ", opGtKJ: "GTKJ",
	opGeKJ: "GEKJ", opCall: "CALL", opTailCall: "TAILCALL", opReturn: "RETURN",
	opReturn0: "RETURN0", opReturn1: "RETURN1", opForPrep: "FORPREP", opForLoop: "FORLOOP",
	opTForPrep: "TFORPREP", opTForCall: "TFORCALL", opTForLoop: "TFORLOOP", opClose: "CLOSE",
	opTBC: "TBC", opVarargPrep: "VARARGPREP", opCheckGlobal: "CHECKGLOBAL",
}
