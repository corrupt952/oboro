package oboro

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"unsafe"

	"github.com/corrupt952/oboro/internal/num"
	"github.com/corrupt952/oboro/internal/syntax"
)

// Sentinel iterators recognized by address in the VM; fn is populated in init
// to avoid an initialization cycle with execute.
var (
	baseNextFn   = &goFunc{hdr: hdr{KGoFn}, name: "next"}
	baseIpairsFn = &goFunc{hdr: hdr{KGoFn}, name: "ipairs_iter"}
	basePcallFn  = &goFunc{hdr: hdr{KGoFn}, name: "pcall"}
)

func init() {
	baseNextFn.fn = baseNext
	baseNextFn.multi = multiNext
	baseIpairsFn.fn = baseIpairsIter
	basePcallFn.fn = goPcall
	basePcallFn.prot = 1
	for m, f := range strArithFn {
		if f != nil {
			f.fn = strArith(mm(m))
		}
	}
}

func openBase(L *Thread) {
	g := L.g
	L.setFns(g.globals, []libFn{
		{"assert", baseAssert}, {"dofile", baseDofile}, {"error", baseError}, {"getmetatable", baseGetmetatable},
		{"ipairs", baseIpairs}, {"load", baseLoad}, {"loadfile", baseLoadfile}, {"print", basePrint},
		{"rawequal", baseRawequal}, {"rawget", baseRawget}, {"rawlen", baseRawlen}, {"rawset", baseRawset},
		{"select", baseSelect}, {"setmetatable", baseSetmetatable}, {"tonumber", baseTonumber},
		{"xpcall", goXpcall},
	})
	L.setGlobal("next", mkGo(baseNextFn))
	L.setGlobal("pcall", mkGo(basePcallFn))
	openBaseFast(L)
	g.globals.getStr(g.intern("setmetatable")).gfn().fast = fastSetmetatable
	openBaseOwn(L)
}

func openBaseOwn(L *Thread) {
	g := L.g
	set := func(f Value) *goFunc { L.setGlobal(f.gfn().name, f); return f.gfn() }
	set(mkGoFn("tostring", baseTostring)).fast = g.fastTostring
	set(mkGoFn("pairs", basePairs, Nil)).multi = multiPairs

	names := make([]Value, KLight+1)
	for k, s := range [KLight + 1]string{"nil", "boolean", "boolean", "number", "number", "string", "table",
		"function", "function", "userdata", "thread", "userdata"} {
		names[k] = mkStrObj(g.intern(s))
	}
	set(mkGoFn("type", baseType, names...)).fast = func(r *Value, n int32) bool {
		if n < 1 {
			return false
		}
		cp(r, &names[fastArg(r, 1).kind()])
		return true
	}
	set(mkGoFn("collectgarbage", baseCollect,
		mkBool(true), mkStrObj(g.intern("generational")), mkInt(250), mkInt(200), mkInt(0), mkInt(0)))
	w := mkGoFn("warn", baseWarn, mkBool(false))
	g.ext().warn = w.gfn()
	set(w)
	L.setGlobal("_VERSION", mkStr("Lua 5.5"))
	L.setGlobal("_G", mkTable(g.globals))
}

func baseType(L *Thread) int {
	if L.nargs() == 0 {
		L.argError(1, "value expected")
	}
	L.push(*L.upval(int(L.arg(1).kind()) + 1))
	return 1
}

func baseTostring(L *Thread) int {
	if L.nargs() == 0 {
		L.argError(1, "value expected")
	}
	v := L.arg(1)
	if v.isNum() && L.metaOf(v) == nil {
		v = numStrValue(v)
		L.g.noteAlloc(int64(len(v.str())) + 32)
	} else if !v.isStr() || L.strToString() {
		if f := L.metaMethod(v, mmToString); f.isNil() {
			s := L.tostring(v)
			L.g.noteAlloc(int64(len(s)) + 32)
			v = mkStr(s)
		} else if v = L.callToString(f, v); v.isNum() {
			v = numStrValue(v)
			L.g.noteAlloc(int64(len(v.str())) + 32)
		}
	}
	L.push(v)
	return 1
}

func baseTonumber(L *Thread) int {
	if L.arg(2).isNil() {
		if L.nargs() == 0 {
			L.argError(1, "value expected")
		}
		v := L.arg(1)
		if !v.isNum() {
			L.g.chargeStrs(v, Nil)
			v, _ = L.toNumber(v)
		}
		L.push(v)
		return 1
	}
	base := L.checkInt(2)
	v := L.arg(1)
	if !v.isStr() {
		L.typeError(1, "string")
	}
	if base < 2 || base > 36 {
		L.argError(2, "base out of range")
	}
	L.g.charge(len(v.str()))
	if len(v.str()) >= chargeMin {
		L.work(0)
	}
	if n, ok := baseParseInt(L, v.str(), base); ok {
		L.push(mkInt(n))
	} else {
		L.push(Nil)
	}
	return 1
}

func isLuaSpace(c byte) bool { return c == ' ' || c-'\t' < 5 }

func baseParseInt(L *Thread, s string, base int64) (n int64, ok bool) {
	if len(s) < 1<<14 {
		s = strings.Trim(s, " \f\n\r\t\v")
	} else {
		lo, hi := 0, len(s)
		for lo < hi && isLuaSpace(s[lo]) {
			lo++
			if lo&(1<<20-1) == 0 {
				L.work(0)
			}
		}
		for hi > lo && isLuaSpace(s[hi-1]) {
			hi--
			if (len(s)-hi)&(1<<20-1) == 0 {
				L.work(0)
			}
		}
		s = s[lo:hi]
	}
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if i > 0 && i&(1<<20-1) == 0 {
			L.work(0)
		}
		var d int64
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			d = int64(c - '0')
		case c|32 >= 'a' && c|32 <= 'z':
			d = int64(c|32-'a') + 10
		default:
			return 0, false
		}
		if d >= base {
			return 0, false
		}
		n = n*base + d
	}
	if neg {
		n = -n
	}
	return n, true
}

func baseRawequal(L *Thread) int {
	a := L.checkAny(1)
	b := L.checkAny(2)
	if a.isStr() && b.isStr() && len(a.str()) == len(b.str()) {
		L.g.charge(len(a.str()))
	}
	L.push(mkBool(rawEq(a, b)))
	return 1
}

func baseRawget(L *Thread) int {
	t := L.checkTable(1)
	k := L.checkAny(2)
	L.g.chargeKey(&k)
	L.push(t.get(k))
	return 1
}

func baseRawset(L *Thread) int {
	t := L.checkTable(1)
	k := L.checkAny(2)
	v := L.checkAny(3)
	if k.isNil() {
		L.throw(mkStr("table index is nil"))
	} else if k.isFloat() && k.flt() != k.flt() {
		L.throw(mkStr("table index is NaN"))
	}
	t.set(L, k, v)
	L.push(mkTable(t))
	return 1
}

func baseRawlen(L *Thread) int {
	switch v := L.arg(1); v.kind() {
	case KTable:
		L.push(mkInt(v.tab().length()))
	case KString:
		L.push(mkInt(int64(len(v.str()))))
	default:
		L.typeError(1, "table or string")
	}
	return 1
}

func baseSelect(L *Thread) int {
	n := L.nargs()
	L.g.charge(16 * n)
	if v := L.arg(1); v.isStr() && strings.HasPrefix(v.str(), "#") {
		L.push(mkInt(int64(n - 1)))
		return 1
	}
	i := L.checkInt(1)
	if i < 0 {
		i += int64(n)
	} else if i > int64(n) {
		return 0
	}
	if i < 1 {
		L.argError(1, "index out of range")
	}
	for j := int(i) + 1; j <= n; j++ {
		L.push(L.arg(j))
	}
	return n - int(i)
}

func baseGetmetatable(L *Thread) int {
	o := L.checkAny(1)
	mt := L.metaOf(o)
	if mt == nil {
		L.push(Nil)
		return 1
	}
	L.g.exposeOf(o)
	v := mt.getStr(L.g.mmNames[mmMetatable])
	if v.isNil() {
		v = mkTable(mt)
	}
	L.push(v)
	return 1
}

func baseSetmetatable(L *Thread) int {
	t := L.checkTable(1)
	m := L.arg(2)
	if !m.isTable() && (!m.isNil() || L.nargs() < 2) {
		L.typeError(2, "nil or table")
	}
	if t.meta != nil && !t.meta.getStr(L.g.mmNames[mmMetatable]).isNil() {
		L.errorf("cannot change a protected metatable")
	}
	L.setMeta(t, m)
	L.push(mkTable(t))
	return 1
}

func (L *Thread) setMeta(t *Table, m Value) {
	t.meta, t.weak = nil, 0
	if m.isTable() {
		t.meta = m.tab()
		if mode := L.tm(t.meta, mmMode); mode.isStr() {
			if strings.IndexByte(cStr(mode.str()), 'k') >= 0 {
				t.weak |= 1
			}
			if strings.IndexByte(cStr(mode.str()), 'v') >= 0 {
				t.weak |= 2
			}
		}
	}
	L.g.gcTrack(mkTable(t), t.meta)
}

var strGC, strMode = hashedStr("__gc"), hashedStr("__mode")

func hashedStr(s string) *strObj {
	p := &strObj{hdr: hdr{KString}, s: s}
	strHash(p)
	return p
}

func fastSetmetatable(r *Value, n int32) bool {
	if n < 2 {
		return false
	}
	tv, mv := fastArg(r, 1), fastArg(r, 2)
	if !tv.isTable() || !mv.isTable() {
		return false
	}
	t, m := tv.tab(), mv.tab()
	if t.meta != nil {
		return false
	}
	const none = 1<<mmGC | 1<<mmMode
	if m.flags&none != none {
		if m.getStr(strGC).p != nil || m.getStr(strMode).p != nil {
			return false
		}
		m.flags |= none
	}
	t.meta, t.weak = m, 0
	*r = *tv
	return true
}

func baseNext(L *Thread) int {
	t, key := L.checkTable(1), L.arg(2)
	L.g.chargeKey(&key)
	k, v, ok, valid, steps := t.nextSteps(key)
	if valid {
		L.g.chargeNextSteps(t, steps)
	}
	if key.isFloat() { // floats equal to integers are not stored as float keys in Lua
		if _, isInt := toInteger(key); isInt {
			valid = false
		}
	}
	if !valid {
		L.throw(mkStr("invalid key to 'next'"))
	}
	if !ok {
		L.push(Nil)
		return 1
	}
	L.push(k)
	L.push(v)
	return 2
}

func basePairs(L *Thread) int {
	v := L.checkAny(1)
	if L.metaOf(v) != nil {
		if h := L.metaMethod(v, mmPairs); !h.isNil() {
			if h.kind() != KGoFn && h.kind() != KLuaFn && L.metaMethod(h, mmCall).isNil() {
				L.throw(mkStr("attempt to call a " + L.objTypeName(h) + " value"))
			}
			if h.kind() == KGoFn && !L.yieldable() {
				L.push(h)
				L.push(v)
				L.callAt(1, 4)
				return 4
			}
			glue := L.upval(1)
			if glue.isNil() {
				c, err := L.loadChunk("local h, t = ...; local a, b, c, d = (h or t)(t); return a, b, c, d", "=[C]", Nil)
				if err != nil {
					L.throw(mkStr(err.Error()))
				}
				c.p.Lines = nil // match Go functions (no line info)
				*glue = mkLua(c)
			}
			return L.baseReplace(*glue, h, v)
		}
	}
	L.push(mkGo(baseNextFn))
	L.push(v)
	L.push(Nil)
	L.push(Nil)
	return 4
}

func (L *Thread) baseReplace(f Value, args ...Value) int {
	last := len(L.frames) - 1
	fr := L.frames[last]
	if fr.cont == contCall && L.nGo+L.nC >= cLimit {
		L.cCheck()
	}
	L.cut(last)
	if fr.cont == contCall {
		fr.cont = contNest // counts as a nested C call like in PUC-Rio Lua
	}
	L.stack[fr.fn] = f
	n := copy(L.stack[fr.fn+1:], args)
	L.precallX(fr.fn, int32(n), fr.nret, fr.cont, fr.dst, fr.want)
	return retYield
}

func baseIpairs(L *Thread) int {
	v := L.checkAny(1)
	L.push(mkGo(baseIpairsFn))
	L.push(v)
	L.push(mkInt(0))
	return 3
}

func baseIpairsIter(L *Thread) int {
	i := L.checkInt(2) + 1
	t := L.arg(1)
	var v Value
	if t.isTable() {
		v = t.tab().getInt(i)
	}
	if v.isNil() && (!t.isTable() || t.tab().meta != nil) {
		v = L.index(t, mkInt(i))
	}
	if v.isNil() {
		L.push(Nil)
		return 1
	}
	L.push(mkInt(i))
	L.push(v)
	return 2
}

func baseAssert(L *Thread) int {
	n := L.nargs()
	if v := L.checkAny(1); v.falsy() {
		if n > 1 {
			return L.raiseAt(L.arg(2), 1)
		}
		return L.raiseAt(mkStr("assertion failed!"), 1)
	}
	for i := 1; i <= n; i++ {
		L.push(L.arg(i))
	}
	return n
}

func baseError(L *Thread) int {
	level := L.optInt(2, 1)
	return L.raiseAt(L.arg(1), level)
}

func (L *Thread) raiseAt(v Value, level int64) int {
	if v.isStr() && level > 0 {
		if i := len(L.frames) - 1 - int(level); level >= int64(len(L.frames)) || i < 1 || L.frames[i].cl == nil ||
			L.frames[i].cl.p.Source == "=[C]" || len(L.frames[i].cl.p.Lines) == 0 {
			return L.raise(v)
		}
		v = L.located(int(level), v.str())
	}
	return L.raise(v)
}

var baseBufs = sync.Pool{New: func() any { b := make([]byte, 0, 256); return &b }}

func (L *Thread) strToString() bool {
	mt := L.g.mt[KString]
	return mt != nil && mt.getStr(L.g.mmNames[mmToString]).p != nil
}

func basePrint(L *Thread) int {
	p := baseBufs.Get().(*[]byte)
	b := (*p)[:0]
	var room growth
	for i, n := 1, L.nargs(); i <= n; i++ {
		v := L.arg(i)
		k := v.kind()
		s := ""
		plain := k == KString && !L.strToString() || (k == KInt || k == KFloat) && L.g.mt[KInt] == nil
		if !plain {
			// Flush buffered output first because __tostring may error or write.
			if len(b) > 0 && !L.metaMethod(v, mmToString).isNil() {
				_, _ = L.g.stdout.Write(b)
				b = b[:0]
			}
			s = L.tostring(v)
		}
		if i > 1 {
			b = append(b, '\t')
		}
		switch {
		case !plain:
			room.want(L, len(b)+len(s))
			b = append(b, s...)
		case k == KString:
			if len(v.str()) >= 256 {
				room.want(L, len(b)+len(v.str()))
			}
			b = append(b, v.str()...)
		case k == KInt:
			b = num.AppendInt(b, v.int())
		default:
			b = num.AppendFloat(b, v.flt())
		}
	}
	b = append(b, '\n')
	L.g.charge(len(b))
	_, _ = L.g.stdout.Write(b)
	if cap(b) <= 1<<16 {
		*p = b
		baseBufs.Put(p)
	}
	return 0
}

func baseWarn(L *Thread) int {
	n := L.nargs()
	msg := L.checkCStr(1)
	if n > 1 {
		var room growth
		b := []byte(msg)
		for i := 2; i <= n; i++ {
			s := L.checkCStr(i)
			room.want(L, len(b)+len(s))
			b = append(b, s...)
		}
		msg = string(b)
	}
	on := L.upval(1)
	if n == 1 && msg != "" && msg[0] == '@' {
		switch msg {
		case "@on":
			*on = mkBool(true)
		case "@off":
			*on = mkBool(false)
		}
		return 0
	}
	if !on.falsy() {
		_, _ = io.WriteString(os.Stderr, "Lua warning: "+msg+"\n")
	}
	return 0
}

func baseHeapBytes(L *Thread) uint64 {
	u := &L.g.ext().gc.use
	if u.still(L) {
		return uint64(max(0, u.live+u.rest))
	}
	heap, _ := heapInUse()
	return u.from(heap)
}

func baseFull(L *Thread) bool {
	ok := L.fullGC()
	u := &L.g.ext().gc.use
	L.g.bill(u.live)
	if u.at = (usePoint{}); ok {
		u.at, _ = L.usePoint()
	}
	*L.upval(5) = mkInt(0)
	*L.upval(6) = mkInt(int64(baseHeapBytes(L)))
	if c := &L.g.ext().gc; c.stopped {
		c.hold()
	}
	return ok
}

func baseCount(L *Thread) uint64 {
	if c := &L.g.ext().gc; c.stopped {
		return c.held()
	}
	n := baseHeapBytes(L)
	if live := L.upval(6).int(); live > 0 && !L.upval(1).falsy() &&
		int64(n)/100 > live/100*max(100, min(L.upval(3).int(), 1000))/100 {
		baseFull(L)
		n = baseHeapBytes(L)
	}
	return n
}

const baseStepUnit = 8 << 10

func baseStep(L *Thread, n int64) bool {
	work := int64(baseStepUnit)
	if n > 0 {
		work = min(n, 1<<40) << 10
	}
	done := L.upval(5)
	sum := done.int() + work*max(1, min(L.upval(4).int(), 1000))/100
	if heap := int64(baseHeapBytes(L)); sum < heap {
		if x := L.g.ext(); x.gc.active {
			L.g.collect(L)
			L.g.bill(heap)
		}
		*done = mkInt(sum)
		return false
	}
	baseFull(L)
	return true
}

func baseCollect(L *Thread) int {
	L.work(0)
	L.g.bill(1 << 12)
	r := mkInt(0)
	switch opt := L.optCStr(1, "collect"); opt {
	case "collect":
		if !baseFull(L) {
			r = Nil
		}
	case "stop":
		*L.upval(1) = mkBool(false)
		if c := &L.g.ext().gc; !c.stopped {
			c.hold()
			c.stopped = true
		}
	case "restart":
		*L.upval(1) = mkBool(true)
		L.g.ext().gc.stopped = false
	case "count":
		r = mkFloat(float64(baseCount(L)) / 1024)
	case "step":
		r = mkBool(baseStep(L, L.optInt(2, 0)))
	case "isrunning":
		r = *L.upval(1)
	case "generational", "incremental":
		r = *L.upval(2)
		*L.upval(2) = mkStrObj(L.g.intern(opt))
	case "param":
		idx := -1
		name := L.checkCStr(2)
		switch name {
		case "minormul":
			idx = 0
		case "majorminor":
			idx = 1
		case "minormajor":
			idx = 2
		case "pause":
			idx = 3
		case "stepmul":
			idx = 4
		case "stepsize":
			idx = 5
		default:
			L.argError(2, "invalid option '"+name+"'")
		}
		ps := L.g.ext().gc.gcParams()
		r = mkInt(ps[idx])
		if L.nargs() >= 3 && !L.arg(3).isNil() {
			if v := L.checkInt(3); v >= 0 {
				if idx == 5 {
					v = min(v, 1<<30)
				} else {
					v = min(v, 396800)
				}
				ps[idx] = v
				if idx == 3 {
					*L.upval(3) = mkInt(v)
				} else if idx == 4 {
					*L.upval(4) = mkInt(v)
				}
			}
		}
	default:
		L.argError(1, "invalid option '"+opt+"'")
	}
	L.push(r)
	return 1
}

func (L *Thread) loadChunk(src, chunkname string, env Value) (*closure, error) {
	L.g.chargeSrc(len(src))
	if src != "" && src[0] == '\x1b' {
		name := chunkname
		if name != "" && (name[0] == '@' || name[0] == '=') {
			name = name[1:]
		} else if name != "" && name[0] == '\x1b' {
			name = "binary string"
		}
		p, err := undump(L.g, src)
		if err != nil {
			return nil, errors.New(name + ": " + err.Error())
		}
		return newMainClosure(p, env), nil
	}
	return L.compileInput(&syntax.Input{Src: src, Done: true}, chunkname, env)
}

func (L *Thread) compileInput(in *syntax.Input, chunkname string, env Value) (*closure, error) {
	in.Tick = func() { L.work(0) }
	g := L.g
	if g.limits.memory > 0 {
		in.MemCheck = func(bytes int64) {
			if bytes >= 1<<16 {
				L.checkAlloc(bytes / 2)
			}
		}
	}
	defer func(old *Thread) { g.loading = old }(g.loading)
	if g.loading = nil; len(in.Src) >= chargeMin || !in.Done {
		g.loading = L
	}
	tr, err := syntax.ParseInput(chunkname, in)
	if err != nil {
		return nil, err
	}
	p, err := compile(L.g, tr, chunkname)
	if err != nil {
		return nil, err
	}
	c := makeClosure(p)
	g.noteAlloc(closureBytes + int64(len(c.ups()))*(ptrBytes+upvalBytes))
	for i := range c.ups() {
		u := &upval{}
		u.v = &u.closed
		c.ups()[i] = u
	}
	if len(c.ups()) > 0 {
		c.ups()[0].closed = env
	}
	if g.limits.memory > 0 && g.allocated > g.memNext {
		L.checkMemory(g.ext())
	}
	return c, nil
}

func baseLoadMode(L *Thread, src, name, mode string, env Value) int {
	kind := "text"
	if src != "" && src[0] == '\x1b' {
		kind = "binary"
	}
	if strings.IndexByte(mode, kind[0]) < 0 {
		return baseFail(L, "attempt to load a "+kind+" chunk (mode is '"+mode+"')")
	}
	L.g.charge(len(name))
	c, err := L.loadChunk(src, cStr(name), env)
	return baseLoaded(L, c, err)
}

func baseLoaded(L *Thread, c *closure, err error) int {
	if err != nil {
		if err.Error() == "C stack overflow" { // treated as a runtime error, not syntax error
			return baseRunFail(L, err.Error())
		}
		return baseFail(L, err.Error())
	}
	L.push(mkLua(c))
	return 1
}

func baseHandler(L *Thread) (h Value, outer bool) {
	for i := len(L.frames) - 1; i >= 0; i-- {
		switch f := &L.frames[i]; f.prot {
		case 1:
			return Nil, false
		case 2:
			return L.stack[f.base], false
		}
	}
	return Nil, L == L.g.main
}

func baseRunFail(L *Thread, msg string) int {
	v := mkStr(msg)
	if h, outer := baseHandler(L); !h.isNil() {
		at, n := L.freeTop(), len(L.tbc)
		v = L.handleErr(h, v)
		L.tbc = L.tbc[:n]
		L.closeUps(at)
	} else if outer {
		s := L.traceback(msg, 0)
		if !strings.HasSuffix(s, "\n\t[C]: in ?") {
			s += "\n\t[C]: in ?"
		}
		v = mkStr(s)
	}
	L.push(Nil)
	L.push(v)
	return 2
}

func baseFail(L *Thread, msg string) int {
	L.push(Nil)
	L.push(mkStr(msg))
	return 2
}

// basePiece calls a load reader protected; lower boundary dst so the reader cannot yield.
func basePiece(L *Thread, f Value) []Value {
	L.nGo, L.frames[0].dst = L.nGo-1, L.frames[0].dst-1
	defer func() { L.nGo, L.frames[0].dst = L.nGo+1, L.frames[0].dst+1 }()
	if h, _ := baseHandler(L); !h.isNil() {
		return L.call(mkGoFn("xpcall", goXpcall), f, h)
	}
	return L.call(mkGo(basePcallFn), f)
}

func baseLoad(L *Thread) int {
	env := mkTable(L.g.globals)
	if L.nargs() >= 4 {
		env = L.arg(4)
	}
	mode := L.optCStr(3, "bt")
	f := L.arg(1)
	if f.isStr() || f.isNum() {
		src := L.checkStr(1)
		return baseLoadMode(L, src, L.optStr(2, src), mode, env)
	}
	name := L.optStr(2, "=(load)")
	if k := f.kind(); k != KLuaFn && k != KGoFn {
		L.typeError(1, "function")
	}
	rd := &pieces{L: L, f: f}
	in := &syntax.Input{More: rd.next}
	fail := rd.guard(func() { in.Src, in.Done = rd.next() })
	if fail != 0 {
		return fail
	}
	if in.Src == "" || in.Src[0] == '\x1b' || strings.IndexByte(mode, 't') < 0 {
		if in.Src != "" && in.Src[0] == '\x1b' && strings.IndexByte(mode, 'b') >= 0 {
			for !in.Done {
				if fail = rd.guard(func() { in.Src, in.Done = rd.next() }); fail != 0 {
					return fail
				}
			}
		}
		return baseLoadMode(L, in.Src, name, mode, env)
	}
	var c *closure
	var err error
	if fail = rd.guard(func() { c, err = L.compileInput(in, cStr(name), env) }); fail != 0 {
		return fail
	}
	return baseLoaded(L, c, err)
}

type pieces struct {
	L    *Thread
	f    Value
	src  []byte
	room growth
}

type pieceFail int

func (r *pieces) guard(run func()) (n int) {
	defer func() {
		if p := recover(); p != nil {
			f, ok := p.(pieceFail)
			if !ok {
				panic(p)
			}
			n = int(f)
		}
	}()
	run()
	return 0
}

func (r *pieces) next() (string, bool) {
	L := r.L
	res := basePiece(L, r.f)
	var v Value
	if len(res) > 1 {
		v = res[1]
	}
	s := ""
	switch {
	case len(res) == 0 || res[0].falsy():
		L.push(Nil)
		L.push(v)
		panic(pieceFail(2))
	case v.isNil():
	case !v.isStr() && !v.isNum():
		panic(pieceFail(baseRunFail(L, L.where(1)+"reader function must return a string")))
	default:
		s = L.tostring(v)
	}
	n := len(r.src) + len(s)
	r.room.want(L, n)
	L.g.chargeSrc(len(s))
	r.src = append(r.src, s...)
	return unsafe.String(unsafe.SliceData(r.src), len(r.src)), s == ""
}

func baseReadFile(L *Thread, i int) (src, name, fail string) {
	var b []byte
	var err error
	if L.arg(i).isNil() {
		name = "=stdin"
		b, err = io.ReadAll(os.Stdin)
	} else {
		name = "@" + L.checkCStr(i)
		b, err = os.ReadFile(name[1:])
	}
	if err != nil {
		what := "open"
		var pe *fs.PathError
		if errors.As(err, &pe) {
			if pe.Op == "read" {
				what = "read"
			}
			err = pe.Err
		}
		msg := err.Error()
		if msg != "" {
			msg = strings.ToUpper(msg[:1]) + msg[1:]
		}
		return "", name, "cannot " + what + " " + name[1:] + ": " + msg
	}
	src = strings.TrimPrefix(string(b), "\xef\xbb\xbf")
	if src != "" && src[0] == '#' {
		if j := strings.IndexByte(src, '\n'); j < 0 {
			src = ""
		} else if src = src[j:]; len(src) > 1 && src[1] == '\x1b' {
			src = src[1:]
		}
	}
	return src, name, ""
}

func baseLoadfile(L *Thread) int {
	if !L.arg(1).isNil() {
		L.checkCStr(1)
	}
	mode := L.optCStr(2, "bt")
	env := mkTable(L.g.globals)
	if L.nargs() >= 3 {
		env = L.arg(3)
	}
	src, name, fail := baseReadFile(L, 1)
	if fail != "" {
		return baseFail(L, fail)
	}
	return baseLoadMode(L, src, name, mode, env)
}

func baseDofile(L *Thread) int {
	src, name, fail := baseReadFile(L, 1)
	if fail != "" {
		L.throw(mkStr(fail))
	}
	c, err := L.loadChunk(src, name, mkTable(L.g.globals))
	if err != nil {
		L.throw(mkStr(err.Error()))
	}
	return L.baseReplace(mkLua(c))
}
