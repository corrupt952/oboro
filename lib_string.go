package oboro

import (
	"math"
	"strconv"
	"strings"
	"unsafe"

	"github.com/corrupt952/oboro/internal/num"
	"github.com/corrupt952/oboro/internal/pattern"
)

var (
	oneByte [256]strObj
	noBytes strObj
)

type strLib struct {
	free  []*strScratch
	pats  *[64]patEntry
	byStr [2]map[string]*pattern.Program
	pairs *[pairSlots]*strObj
	tmp   [128]byte

	toStr  *strObj
	toMark uint32
	mt     *[16]*Table

	g   *State
	out func(int) bool
}

const pairSlots = 512

func (sl *strLib) pair(a, b byte) Value {
	if sl.pairs == nil {
		sl.pairs = new([pairSlots]*strObj)
	}
	e := &sl.pairs[(uint32(a)*37^uint32(b))%pairSlots]
	if o := *e; o != nil && o.s[0] == a && o.s[1] == b {
		return mkStrObj(o)
	}
	o, d := newStrBuf(2)
	d[0], d[1] = a, b
	*e = o
	sl.g.noteAlloc(34)
	return mkStrObj(o)
}

func (sl *strLib) short(b []byte) Value {
	switch len(b) {
	case 0:
		return mkStrObj(&noBytes)
	case 1:
		return sl.char(b[0])
	case 2:
		return sl.pair(b[0], b[1])
	}
	sl.g.noteAlloc(int64(len(b)) + 32)
	return bytesValue(b)
}

type patEntry struct {
	key  *strObj
	prog *pattern.Program
	anch bool
}

type strScratch struct {
	m   pattern.Matcher
	buf []byte
}

const (
	maxKeepBuf = 1 << 20
	fuelStep   = 8
)

func (sl *strLib) get() *strScratch {
	if n := len(sl.free); n > 0 {
		s := sl.free[n-1]
		sl.free = sl.free[:n-1]
		return s
	}
	return &strScratch{m: pattern.Matcher{Fuel: pattern.Chunk, Out: sl.out}}
}

func (sl *strLib) begin(sc *strScratch, s string, p *pattern.Program) *pattern.Matcher {
	m := &sc.m
	m.Src, m.Prog, m.Err = s, p, ""
	return m
}

func (sl *strLib) seek(L *Thread, m *pattern.Matcher, pos int) (int, int) {
	for {
		a, b := m.Find(pos)
		if m.Err == "" {
			return a, b
		}
		if m.Err != pattern.Stopped {
			L.errorf("%s", m.Err)
		}
		L.work(0)
		m.Err, m.Fuel = "", pattern.Chunk
	}
}

func (sl *strLib) put(s *strScratch) {
	if n := pattern.Chunk - s.m.Fuel; n >= 1024 {
		sl.g.budget -= int64(n / fuelStep)
	}
	s.m.Fuel = pattern.Chunk
	s.m.Src, s.m.Prog = "", nil
	if cap(s.buf) > maxKeepBuf {
		s.buf = nil
	}
	sl.free = append(sl.free, s)
}

func (sl *strLib) char(c byte) Value { return mkStrObj(&oneByte[c]) }

// Sized to Go's allocation classes so strObj header and short string bytes share one allocation.
type (
	str8 struct {
		strObj
		b [8]byte
	}
	str24 struct {
		strObj
		b [24]byte
	}
	str40 struct {
		strObj
		b [40]byte
	}
	str56 struct {
		strObj
		b [56]byte
	}
	str72 struct {
		strObj
		b [72]byte
	}
	str104 struct {
		strObj
		b [104]byte
	}
)

const strInline = 104

func newStrBuf(n int) (*strObj, []byte) {
	var s *strObj
	var p *byte
	switch {
	case n <= 8:
		o := new(str8)
		s, p = &o.strObj, &o.b[0]
	case n <= 24:
		o := new(str24)
		s, p = &o.strObj, &o.b[0]
	case n <= 40:
		o := new(str40)
		s, p = &o.strObj, &o.b[0]
	case n <= 56:
		o := new(str56)
		s, p = &o.strObj, &o.b[0]
	case n <= 72:
		o := new(str72)
		s, p = &o.strObj, &o.b[0]
	default:
		o := new(str104)
		s, p = &o.strObj, &o.b[0]
	}
	s.kind = KString
	s.s = unsafe.String(p, n)
	return s, unsafe.Slice(p, n)
}

func bytesValue(b []byte) Value {
	n := len(b)
	switch {
	case n == 0:
		return mkStr("")
	case n <= strInline:
		x, d := newStrBuf(n)
		copy(d, b)
		return mkStrObj(x)
	}
	return mkStr(string(b))
}

func (sl *strLib) fromBytes(L *Thread, b []byte) Value {
	if len(b) >= chargeMin {
		L.g.charge(len(b))
	}
	if len(b) >= 1<<16 {
		L.checkAlloc(int64(len(b)))
	}
	return sl.short(b)
}

func (sl *strLib) substr(s string, i, j int) Value {
	switch j - i {
	case 0:
		return mkStrObj(&noBytes)
	case 1:
		return sl.char(s[i])
	case 2:
		return sl.pair(s[i], s[i+1])
	}
	t := s[i:j]
	sl.g.noteAlloc(int64(len(t)) + 32)
	if len(s) > 4096 && len(t) < len(s)>>4 {
		return mkStr(strings.Clone(t))
	}
	return mkStr(t)
}

func strAlloc(L *Thread, n int) {
	if n > maxAlloc {
		L.throw(mkStr("not enough memory"))
	}
	g := L.g
	if n >= chargeMin {
		g.charge(n)
	}
	if int64(n) >= 1<<16 {
		L.checkAlloc(int64(n))
	}
	g.noteAlloc(int64(n) + 32)
}

// rawBytes returns n uninitialized bytes; callers must fill them all before use.
func rawBytes(n int) []byte {
	if n < 1<<16 {
		return make([]byte, n)
	}
	var sb strings.Builder
	sb.Grow(n)
	sb.WriteByte(0)
	return unsafe.Slice(unsafe.StringData(sb.String()), n)
}

func startPos(i int64, n int) int {
	switch {
	case i > int64(n):
		return n + 1
	case i > 0:
		return int(i)
	case i == 0 || i < -int64(n):
		return 1
	}
	return n + int(i) + 1
}

func endPos(i int64, n int) int {
	switch {
	case i > int64(n):
		return n
	case i >= 0:
		return int(i)
	case i < -int64(n):
		return 0
	}
	return n + int(i) + 1
}

func strArg(L *Thread, i int) string {
	if v := L.arg(i); v.isStr() {
		return v.str()
	}
	return L.checkStr(i)
}

func intArg(L *Thread, i int) int64 {
	if v := L.arg(i); v.isInt() {
		return v.int()
	}
	return L.checkInt(i)
}

func optIntArg(L *Thread, i int, d int64) int64 {
	v := L.arg(i)
	if v.isInt() {
		return v.int()
	}
	if v.isNil() {
		return d
	}
	return L.checkInt(i)
}

// Patterns >= longPat are billed and not cached; must be compiled with a Go frame.
const longPat = 1 << 10

func (sl *strLib) prog(v Value, s string, anchors bool) *pattern.Program {
	if len(s) >= longPat {
		L := sl.g.cur
		L.g.charge(16 * len(s))
		return pattern.CompileTick(s, anchors, func() { L.work(0) })
	}
	var e *patEntry
	if v.isStr() {
		if sl.pats == nil {
			sl.pats = new([64]patEntry)
		}
		o := v.strObj()
		e = &sl.pats[strHash(o)&63]
		if e.key == o && e.anch == anchors {
			return e.prog
		}
	}
	k := 0
	if anchors {
		k = 1
	}
	p := sl.byStr[k][s]
	if p == nil {
		p = pattern.Compile(s, anchors)
		if sl.byStr[k] == nil || len(sl.byStr[k]) >= 256 {
			sl.byStr[k] = make(map[string]*pattern.Program)
		}
		sl.byStr[k][strings.Clone(s)] = p
	}
	if e != nil {
		*e = patEntry{v.strObj(), p, anchors}
	}
	return p
}

func (sl *strLib) capture(L *Thread, m *pattern.Matcher, i, s, e int) Value {
	if i >= m.Level {
		if i != 0 {
			L.errorf("invalid capture index %%%d", i+1)
		}
		return sl.substr(m.Src, s, e)
	}
	c := m.Cap[i]
	if c.Len >= 0 {
		return sl.substr(m.Src, c.Init, c.Init+c.Len)
	}
	if c.Len == pattern.CapUnfinished {
		L.errorf("unfinished capture")
	}
	return mkInt(int64(c.Init) + 1)
}

func (sl *strLib) pushCaptures(L *Thread, m *pattern.Matcher, s, e int) int {
	n := max(m.Level, 1)
	for i := 0; i < n; i++ {
		L.push(sl.capture(L, m, i, s, e))
	}
	return n
}

func (sl *strLib) find(L *Thread) int  { return sl.search(L, true) }
func (sl *strLib) match(L *Thread) int { return sl.search(L, false) }

func (sl *strLib) search(L *Thread, find bool) int {
	s, p := strArg(L, 1), strArg(L, 2)
	init := 0
	if v := L.arg(3); !v.isNil() {
		i := intArg(L, 3)
		if i > int64(len(s))+1 {
			L.push(Nil)
			return 1
		}
		init = startPos(i, len(s)) - 1
	}
	L.g.charge(len(p))
	if find && (!L.arg(4).falsy() || !pattern.IsSpecial(p)) {
		L.g.charge(len(s) - init)
		k := sl.index(L, s[init:], p)
		if k < 0 {
			L.push(Nil)
			return 1
		}
		L.push(mkInt(int64(init + k + 1)))
		L.push(mkInt(int64(init + k + len(p))))
		return 2
	}
	sc := sl.get()
	m := sl.begin(sc, s, sl.prog(L.arg(2), p, true))
	a, b := sl.seek(L, m, init)
	n := 1
	switch {
	case a < 0:
		L.push(Nil)
	case find:
		L.push(mkInt(int64(a) + 1))
		L.push(mkInt(int64(b)))
		n = 2
		if m.Level > 0 {
			n += sl.pushCaptures(L, m, a, b)
		}
	default:
		n = sl.pushCaptures(L, m, a, b)
	}
	sl.put(sc)
	return n
}

func (sl *strLib) index(L *Thread, s, p string) int {
	at := -1
	L.parts(len(s), func(lo, hi int) bool {
		if k := strings.Index(s[lo:min(len(s), hi+max(len(p), 1)-1)], p); k >= 0 {
			at = lo + k
		}
		return at < 0
	})
	return at
}

type gmatchIter struct {
	goFunc
	sl   *strLib
	src  string
	prog *pattern.Program
	pos  int
	last int
	up   [3]Value
}

func asGmatchIter(v Value) *gmatchIter { return (*gmatchIter)(v.p) }

func gmatchStep(L *Thread) int {
	g := (*gmatchIter)(unsafe.Pointer(L.frames[len(L.frames)-1].gf))
	sc := g.sl.get()
	m := g.sl.begin(sc, g.src, g.prog)
	for g.pos <= len(g.src) {
		a, b := g.sl.seek(L, m, g.pos)
		if a < 0 {
			g.pos = len(g.src) + 1
			break
		}
		if b == g.last {
			g.pos = a + 1
			continue
		}
		g.pos, g.last = b, b
		n := g.sl.pushCaptures(L, m, a, b)
		g.sl.put(sc)
		return n
	}
	g.sl.put(sc)
	return 0
}

func (sl *strLib) gmatch(L *Thread) int {
	s, p := strArg(L, 1), strArg(L, 2)
	g := &gmatchIter{sl: sl, src: s, prog: sl.prog(L.arg(2), p, false), last: -1}
	if i := optIntArg(L, 3, 1); i > int64(len(s))+1 {
		g.pos = len(s) + 1
	} else {
		g.pos = startPos(i, len(s)) - 1
	}
	g.kind = KGoFn
	g.name = "for iterator"
	g.fn = gmatchStep
	g.multi = multiGmatch
	g.up = [3]Value{L.arg(1), L.arg(2)} // PUC-Rio Lua exposes 3 upvalues on the gmatch iterator
	g.ups = g.up[:]
	L.g.noteAlloc(gmatchBytes)
	L.push(mkGo(&g.goFunc))
	return 1
}

func popResult(L *Thread) Value {
	f := &L.frames[len(L.frames)-1]
	f.top--
	return L.stack[f.top]
}

func (sl *strLib) gsub(L *Thread) int {
	src, p := strArg(L, 1), strArg(L, 2)
	repl := L.arg(3)
	rk := repl.kind()
	var rs string
	plain := false
	switch rk {
	case KString, KInt, KFloat:
		rs = strArg(L, 3)
		rk = KString
		plain = strings.IndexByte(rs, '%') < 0
	case KTable, KLuaFn, KGoFn:
	default:
		optIntArg(L, 4, 0) // PUC-Rio Lua validates argument 4 first
		L.typeError(3, "string/function/table")
	}
	limit := optIntArg(L, 4, math.MaxInt64)
	if plain && len(p) > 0 && !pattern.IsSpecial(p) {
		return sl.gsubPlain(L, src, p, rs, limit)
	}
	sc := sl.get()
	m := sl.begin(sc, src, sl.prog(L.arg(2), p, true))
	room := maxStrSize
	if lim := L.g.limits.memory; lim > 0 && lim < maxStrSize {
		room = int(lim)
	}
	var grow growth
	var lc luaCall
	lua := lc.begin(L, repl)
	buf := sc.buf[:0]
	pos, copied, last := 0, 0, -1
	n := int64(0)
	changed := false
	for n < limit && pos <= len(src) {
		a, b := sl.seek(L, m, pos)
		if a < 0 {
			break
		}
		if b == last {
			pos = a + 1
			continue
		}
		n++
		if plain {
			buf = append(buf, src[copied:a]...)
			buf = append(buf, rs...)
			m.Fuel -= len(rs) >> 6
			copied = b
			changed = true
		} else if rk == KString {
			buf = append(buf, src[copied:a]...)
			buf = sl.expand(L, buf, m, rs, a, b)
			m.Fuel -= len(rs) >> 3
			copied = b
			changed = true
		} else {
			var v Value
			if rk == KTable {
				k := sl.capture(L, m, 0, a, b)
				if t := repl.tab(); t.meta == nil {
					v = t.get(k)
				} else {
					v = L.index(repl, k)
				}
			} else if lua {
				L.push(repl)
				lc.invoke(int32(sl.pushCaptures(L, m, a, b)))
				v = L.stack[lc.fn]
				L.frames[lc.from-1].top = lc.fn
			} else {
				L.push(repl)
				L.callAt(sl.pushCaptures(L, m, a, b), 1)
				v = popResult(L)
			}
			if !v.falsy() {
				buf = append(buf, src[copied:a]...)
				switch v.kind() {
				case KString:
					buf = append(buf, v.str()...)
				case KInt:
					buf = num.AppendInt(buf, v.int())
				case KFloat:
					buf = num.AppendFloat(buf, v.flt())
				default:
					L.errorf("invalid replacement value (a %s)", typeName(v))
				}
				copied = b
				changed = true
			}
		}
		if len(buf) > room {
			if room < maxStrSize {
				L.throw(memLimitErr)
			}
			L.errorf("resulting string too large")
		}
		grow.want(L, len(buf))
		pos, last = b, b
		if m.Prog.Anchor {
			break
		}
	}
	if lua {
		lc.end()
	}
	if changed {
		buf = append(buf, src[copied:]...)
		L.push(sl.fromBytes(L, buf))
	} else if v := L.arg(1); v.isStr() {
		L.push(v)
	} else {
		L.g.noteAlloc(int64(len(src)) + 32)
		L.push(mkStr(src))
	}
	sc.buf = buf
	sl.put(sc)
	L.push(mkInt(n))
	return 2
}

func (sl *strLib) gsubPlain(L *Thread, src, p, rs string, limit int64) int {
	if limit <= 0 {
		if v := L.arg(1); v.isStr() {
			L.push(v)
		} else {
			L.push(mkStr(src))
		}
		L.push(mkInt(0))
		return 2
	}
	room := maxStrSize
	if lim := L.g.limits.memory; lim > 0 && lim < maxStrSize {
		room = int(lim)
	}
	findAt := func(from int) int {
		for start := from; start+len(p) <= len(src); {
			end := len(src)
			if end-start > scanPart {
				L.work(0)
				end = start + scanPart
				if end+len(p)-1 < len(src) {
					end += len(p) - 1
				} else {
					end = len(src)
				}
			}
			if k := strings.Index(src[start:end], p); k >= 0 {
				return start + k
			}
			if end >= len(src) {
				break
			}
			start = end - len(p) + 1
		}
		return -1
	}
	L.g.charge(len(src))
	idx := findAt(0)
	if idx < 0 {
		if v := L.arg(1); v.isStr() {
			L.push(v)
		} else {
			L.push(mkStr(src))
		}
		L.push(mkInt(0))
		return 2
	}
	sc := sl.get()
	buf := sc.buf[:0]
	var grow growth
	pos, lastWork := 0, 0
	n := int64(0)
	for {
		n++
		buf = append(buf, src[pos:idx]...)
		buf = append(buf, rs...)
		pos = idx + len(p)
		if len(buf) > room {
			sc.buf = buf
			sl.put(sc)
			if room < maxStrSize {
				L.throw(memLimitErr)
			}
			L.errorf("resulting string too large")
		}
		grow.want(L, len(buf))
		if n >= limit || pos >= len(src) {
			break
		}
		if n&(workEvery-1) == 0 || pos-lastWork >= scanPart {
			L.work(0)
			lastWork = pos
		}
		idx = findAt(pos)
		if idx < 0 {
			break
		}
	}
	if len(buf)+len(src)-pos > room {
		sc.buf = buf
		sl.put(sc)
		if room < maxStrSize {
			L.throw(memLimitErr)
		}
		L.errorf("resulting string too large")
	}
	buf = append(buf, src[pos:]...)
	L.g.charge(len(buf))
	L.push(sl.fromBytes(L, buf))
	sc.buf = buf
	sl.put(sc)
	L.push(mkInt(n))
	return 2
}

func (sl *strLib) expand(L *Thread, buf []byte, m *pattern.Matcher, r string, a, b int) []byte {
	for {
		k := strings.IndexByte(r, '%')
		if k < 0 {
			return append(buf, r...)
		}
		buf = append(buf, r[:k]...)
		if k+1 >= len(r) {
			L.errorf("invalid use of '%%' in replacement string")
		}
		c := r[k+1]
		r = r[k+2:]
		switch {
		case c == '%':
			buf = append(buf, '%')
		case c == '0':
			buf = append(buf, m.Src[a:b]...)
		case c-'1' < 9:
			i := int(c - '1')
			if i == 0 && m.Level == 0 {
				buf = append(buf, m.Src[a:b]...)
			} else if i < m.Level && m.Cap[i].Len >= 0 {
				q := m.Cap[i]
				buf = append(buf, m.Src[q.Init:q.Init+q.Len]...)
			} else if i >= m.Level {
				L.errorf("invalid capture index %%%d", i+1)
			} else {
				buf = num.AppendInt(buf, sl.capture(L, m, i, a, b).int())
			}
		default:
			L.errorf("invalid use of '%%' in replacement string")
		}
	}
}

func (sl *strLib) sub(L *Thread) int {
	s := strArg(L, 1)
	i := startPos(intArg(L, 2), len(s))
	j := endPos(optIntArg(L, 3, -1), len(s))
	switch {
	case i > j:
		L.push(mkStrObj(&noBytes))
	case i == j:
		L.push(sl.char(s[i-1]))
	default:
		if j-i+1 == len(s) {
			if v := L.arg(1); v.isStr() {
				L.push(v)
				return 1
			}
		}
		L.push(sl.substr(s, i-1, j))
	}
	return 1
}

func (sl *strLib) byte(L *Thread) int {
	s := strArg(L, 1)
	pi := optIntArg(L, 2, 1)
	i := startPos(pi, len(s))
	j := endPos(optIntArg(L, 3, pi), len(s))
	if i > j {
		return 0
	}
	n := j - i + 1
	L.g.charge(16 * n)
	if n > 1000 {
		L.tabRoom(uint64(n), "stack overflow (string slice too long)")
	}
	f := &L.frames[len(L.frames)-1]
	t := int(f.top)
	if t+n > len(L.stack) {
		L.grow(t + n)
	}
	d := L.stack[t : t+n]
	for k, c := range []byte(s[i-1 : j]) {
		putI(&d[k], int64(c))
	}
	f.top += int32(n)
	return n
}

func (sl *strLib) char_(L *Thread) int {
	n := L.nargs()
	L.g.charge(16 * n)
	code := func(i int) byte {
		c := intArg(L, i)
		if uint64(c) > 255 {
			L.argError(i, "value out of range")
		}
		return byte(c)
	}
	if n == 1 {
		L.push(sl.char(code(1)))
		return 1
	}
	var tmp [64]byte
	b := tmp[:0]
	for i := 1; i <= n; i++ {
		b = append(b, code(i))
	}
	L.push(sl.fromBytes(L, b))
	return 1
}

func strLen(L *Thread) int {
	L.push(mkInt(int64(len(strArg(L, 1)))))
	return 1
}

func (sl *strLib) mapCase(L *Thread, lo byte) int {
	s := strArg(L, 1)
	k := 0
	L.parts(len(s), func(_, hi int) bool {
		i := k // local copy avoids heap-captured loop var overhead per byte
		for i < hi && s[i]-lo >= 26 {
			i++
		}
		k = i
		return i == hi
	})
	if k == len(s) {
		L.g.charge(k)
		if v := L.arg(1); v.isStr() {
			L.push(v)
		} else {
			L.push(mkStr(s))
		}
		return 1
	}
	if len(s) > 40 {
		strAlloc(L, len(s))
		b := rawBytes(len(s))
		L.parts(len(s), func(from, to int) bool {
			copy(b[from:to], s[from:to])
			for i := max(k, from); i < to; i++ {
				if b[i]-lo < 26 {
					b[i] ^= 32
				}
			}
			return true
		})
		L.push(mkStr(unsafe.String(&b[0], len(b))))
		return 1
	}
	var tmp [40]byte
	b := tmp[:copy(tmp[:], s)]
	for ; k < len(b); k++ {
		if b[k]-lo < 26 {
			b[k] ^= 32
		}
	}
	L.push(sl.fromBytes(L, b))
	return 1
}
func (sl *strLib) upper(L *Thread) int { return sl.mapCase(L, 'a') }
func (sl *strLib) lower(L *Thread) int { return sl.mapCase(L, 'A') }

func (sl *strLib) reverse(L *Thread) int {
	s := strArg(L, 1)
	n := len(s)
	if n < 2 {
		L.push(sl.substr(s, 0, n))
		return 1
	}
	strAlloc(L, n)
	b := rawBytes(n)
	L.parts(n, func(lo, hi int) bool {
		for i := lo; i < hi; i++ {
			b[n-1-i] = s[i]
		}
		return true
	})
	L.push(mkStr(unsafe.String(&b[0], n)))
	return 1
}

func (sl *strLib) rep(L *Thread) int {
	s := strArg(L, 1)
	n := intArg(L, 2)
	sep := ""
	if !L.arg(3).isNil() {
		sep = strArg(L, 3)
	}
	unit := len(s) + len(sep)
	if n <= 0 || unit == 0 {
		L.push(mkStrObj(&noBytes))
		return 1
	}
	if int64(unit) > math.MaxInt64/n {
		L.errorf("resulting string too large")
	}
	if n > maxStrSize || int64(unit) >= maxStrSize/n {
		L.errorf("not enough memory")
	}
	total := unit*int(n) - len(sep)
	if total <= 40 {
		var tmp [40]byte
		b := append(tmp[:0], s...)
		for ; n > 1; n-- {
			b = append(b, sep...)
			b = append(b, s...)
		}
		L.push(sl.fromBytes(L, b))
		return 1
	}
	strAlloc(L, total)
	b := rawBytes(total)
	k := copy(b, s)
	k += copy(b[k:], sep)
	for part := max(unit, scanPart/unit*unit); k < total; {
		if k >= part {
			L.work(0)
		}
		k += copy(b[k:], b[:min(k, part)])
	}
	L.push(mkStr(unsafe.String(&b[0], total)))
	return 1
}

func strDump(L *Thread) int {
	if k := L.arg(1).kind(); k != KLuaFn && k != KGoFn {
		L.typeError(1, "function")
	}
	if L.arg(1).kind() != KLuaFn {
		L.errorf("unable to dump given function")
	}
	b := dumpProtoWith(L, L.arg(1).lfn().p, !L.arg(2).falsy())
	strAlloc(L, len(b))
	L.push(mkStr(unsafe.String(&b[0], len(b))))
	return 1
}

func fmtFlags(c byte) (flags string, prec, ok bool) {
	switch c {
	case 'd', 'i':
		return "-+0 ", true, true
	case 'u':
		return "-0", true, true
	case 'x', 'X', 'o':
		return "-#0", true, true
	case 'a', 'A', 'f', 'e', 'E', 'g', 'G':
		return "-+#0 ", true, true
	case 'c', 'p':
		return "-", false, true
	case 's':
		return "-", true, true
	case 'q':
		return "", false, true
	}
	return "", false, false
}

func fmtSpec(s, allowed string, allowPrec bool) (flags string, width, prec int, ok bool) {
	i := 0
	for i < len(s) && strings.IndexByte(allowed, s[i]) >= 0 {
		i++
	}
	flags = s[:i]
	prec = -1
	two := func() int {
		v := 0
		for k := 0; k < 2 && i < len(s) && s[i]-'0' <= 9; k++ {
			v = v*10 + int(s[i]-'0')
			i++
		}
		return v
	}
	if i < len(s) && s[i] != '0' {
		width = two()
		if i < len(s) && s[i] == '.' && allowPrec {
			i++
			prec = two()
		}
	}
	return flags, width, prec, i == len(s)
}

func appendPadded(b []byte, s string, left bool, width int) []byte {
	pad := width - len(s)
	if !left {
		for ; pad > 0; pad-- {
			b = append(b, ' ')
		}
	}
	b = append(b, s...)
	for ; pad > 0; pad-- {
		b = append(b, ' ')
	}
	return b
}

func (sl *strLib) format(L *Thread) int {
	f := strArg(L, 1)
	nargs := L.nargs()
	sc := sl.get()
	b := sc.buf[:0]
	var room growth
	arg := 1
	L.g.charge(16 * len(f))
	for left := len(f); ; {
		if left-len(f) >= workEvery {
			left = len(f)
			L.work(0)
		}
		k := strings.IndexByte(f, '%')
		if k < 0 {
			room.want(L, len(b)+len(f))
			b = append(b, f...)
			break
		}
		room.want(L, len(b)+k)
		b = append(b, f[:k]...)
		f = f[k+1:]
		if len(f) > 0 && f[0] == '%' {
			room.want(L, len(b)+1)
			b = append(b, '%')
			f = f[1:]
			continue
		}
		arg++
		if arg > nargs {
			L.argError(arg, "no value")
		}
		n := 0
		for n < len(f) && (f[n]-'0' <= 9 || f[n] == '.' || f[n] == '-' || f[n] == '+' || f[n] == ' ' || f[n] == '#') {
			n++
		}
		if n > 20 {
			L.errorf("invalid format (too long)")
		}
		spec := f[:n]
		if n >= len(f) {
			L.errorf("invalid conversion '%%%s' to 'format'", spec)
		}
		c := f[n]
		allowed, allowPrec, known := fmtFlags(c)
		if !known {
			if c != 0 { // PUC-Rio Lua treats \0 as C string terminator in %c
				n++
			}
			L.errorf("invalid conversion '%%%s' to 'format'", f[:n])
		}
		full := f[:n+1]
		f = f[n+1:]
		flags, width, prec := "", 0, -1
		if n > 0 {
			if c == 'q' {
				L.errorf("specifier '%%q' cannot have modifiers")
			}
			var ok bool
			if flags, width, prec, ok = fmtSpec(spec, allowed, allowPrec); !ok {
				if strings.IndexByte("diuxXo", c) >= 0 {
					L.checkInt(arg)
				} else if strings.IndexByte("feEgG", c) >= 0 {
					L.checkNum(arg)
				} else if c == 's' && strings.IndexByte(L.tostring(L.arg(arg)), 0) >= 0 {
					L.argError(arg, "string contains zeros")
				}
				L.errorf("invalid conversion specification: '%%%s'", full)
			}
		}
		switch c {
		case 'd', 'i':
			i := intArg(L, arg)
			if n == 0 {
				b = strconv.AppendInt(b, i, 10)
			} else {
				b = num.AppendFormat(b, flags, width, prec, 'd', i, 0)
			}
		case 'u', 'x', 'X', 'o', 'c':
			b = num.AppendFormat(b, flags, width, prec, c, intArg(L, arg), 0)
		case 'a', 'A', 'f', 'e', 'E', 'g', 'G':
			v := L.arg(arg)
			var x float64
			if v.isFloat() {
				x = v.flt()
			} else {
				x = L.checkNum(arg)
			}
			if c == 'f' && flags == "" && width == 0 && x-x == 0 {
				if prec < 0 {
					prec = 6
				}
				b = strconv.AppendFloat(b, x, 'f', prec, 64)
			} else {
				b = num.AppendFormat(b, flags, width, prec, c, 0, x)
			}
		case 's':
			v := L.arg(arg)
			var s string
			if L.g.mt[mtSlot(v)] != nil && (v.isStr() || v.isNum()) && !L.metaMethod(v, mmToString).isNil() {
				s = L.tostring(v)
			} else if v.isStr() {
				s = v.str()
			} else if n == 0 && v.isInt() {
				b = strconv.AppendInt(b, v.int(), 10)
				continue
			} else if n == 0 && v.isFloat() {
				b = num.AppendFloat(b, v.flt())
				continue
			} else {
				s = L.tostring(v)
			}
			room.want(L, len(b)+len(s))
			if n == 0 {
				b = append(b, s...)
				continue
			}
			L.g.charge(len(s))
			if strings.IndexByte(s, 0) >= 0 {
				L.argError(arg, "string contains zeros")
			}
			if prec >= 0 && prec < len(s) {
				s = s[:prec]
			}
			room.want(L, len(b)+max(len(s), width))
			b = appendPadded(b, s, flags != "", width)
		case 'p':
			room.want(L, len(b)+max(20, width))
			b = appendPadded(b, pointerText(L.arg(arg)), flags != "", width)
		case 'q':
			if v := L.arg(arg); v.isStr() {
				room.want(L, len(b)+4*len(v.str())+2)
			}
			b = appendQuoted(L, b, L.arg(arg), arg)
		}
		room.want(L, len(b))
	}
	if len(b) > maxStrSize {
		L.errorf("resulting string too large")
	}
	L.push(sl.fromBytes(L, b))
	sc.buf = b
	sl.put(sc)
	return 1
}

func pointerText(v Value) string {
	var p uint64
	switch v.kind() {
	case KNil, KFalse, KTrue, KInt, KFloat:
		return "(null)"
	case KString:
		p = uint64(uintptr(v.p))
		if s := v.str(); len(s) <= 40 {
			p = 14695981039346656037
			for i := 0; i < len(s); i++ {
				p = (p ^ uint64(s[i])) * 1099511628211
			}
			p = p>>17 | 1
		}
	default:
		p = uint64(uintptr(v.p))
	}
	return "0x" + strconv.FormatUint(p, 16)
}

func appendQuoted(L *Thread, b []byte, v Value, arg int) []byte {
	switch v.kind() {
	case KNil, KTrue, KFalse: // PUC-Rio Lua invokes __tostring on these too
		return append(b, L.tostring(v)...)
	case KInt:
		if v.int() == math.MinInt64 {
			return append(b, "0x8000000000000000"...)
		}
		return num.AppendInt(b, v.int())
	case KFloat:
		x := v.flt()
		switch {
		case x != x:
			return append(b, "(0/0)"...)
		case x > math.MaxFloat64:
			return append(b, "1e9999"...)
		case x < -math.MaxFloat64:
			return append(b, "-1e9999"...)
		}
		return num.AppendFormat(b, "", 0, -1, 'a', 0, x)
	case KString:
		s := v.str()
		b = append(b, '"')
		from := 0
		for i := 0; i < len(s); i++ {
			if i%scanPart == scanPart-1 {
				L.work(0)
			}
			c := s[i]
			if c >= 32 && c != 127 && c != '"' && c != '\\' {
				continue
			}
			b = append(b, s[from:i]...)
			from = i + 1
			b = append(b, '\\')
			if c == '"' || c == '\\' || c == '\n' {
				b = append(b, c)
				continue
			}
			if i+1 < len(s) && s[i+1]-'0' <= 9 {
				b = append(b, '0'+c/100, '0'+c/10%10, '0'+c%10)
			} else {
				b = strconv.AppendUint(b, uint64(c), 10)
			}
		}
		b = append(b, s[from:]...)
		return append(b, '"')
	}
	L.argError(arg, "value has no literal form")
	return b
}

func strArith(op mm) GoFn {
	return func(L *Thread) int {
		a, b := L.arg(1), L.arg(2)
		L.g.chargeStrs(a, b)
		if a.isNum() || a.isStr() {
			x, ok := L.toNumber(a)
			if ok && L.nargs() == 1 { // PUC-Rio Lua pushes the converted arg 1 into slot 2
				b = x
			}
			if ok && (b.isNum() || b.isStr()) {
				if y, ok := L.toNumber(b); ok {
					L.push(L.arith(op, x, y))
					return 1
				}
			}
		}
		if !b.isStr() {
			if h := L.metaMethod(b, op); !h.isNil() {
				L.push(h)
				L.push(a)
				L.push(b)
				L.callAt(2, 1)
				return 1
			}
		}
		L.errorf("attempt to %s a '%s' with a '%s'", mmNameList[op][2:], typeName(a), typeName(b))
		return 0
	}
}

const allBytes = "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f" +
	"\x20\x21\x22\x23\x24\x25\x26\x27\x28\x29\x2a\x2b\x2c\x2d\x2e\x2f\x30\x31\x32\x33\x34\x35\x36\x37\x38\x39\x3a\x3b\x3c\x3d\x3e\x3f" +
	"\x40\x41\x42\x43\x44\x45\x46\x47\x48\x49\x4a\x4b\x4c\x4d\x4e\x4f\x50\x51\x52\x53\x54\x55\x56\x57\x58\x59\x5a\x5b\x5c\x5d\x5e\x5f" +
	"\x60\x61\x62\x63\x64\x65\x66\x67\x68\x69\x6a\x6b\x6c\x6d\x6e\x6f\x70\x71\x72\x73\x74\x75\x76\x77\x78\x79\x7a\x7b\x7c\x7d\x7e\x7f" +
	"\x80\x81\x82\x83\x84\x85\x86\x87\x88\x89\x8a\x8b\x8c\x8d\x8e\x8f\x90\x91\x92\x93\x94\x95\x96\x97\x98\x99\x9a\x9b\x9c\x9d\x9e\x9f" +
	"\xa0\xa1\xa2\xa3\xa4\xa5\xa6\xa7\xa8\xa9\xaa\xab\xac\xad\xae\xaf\xb0\xb1\xb2\xb3\xb4\xb5\xb6\xb7\xb8\xb9\xba\xbb\xbc\xbd\xbe\xbf" +
	"\xc0\xc1\xc2\xc3\xc4\xc5\xc6\xc7\xc8\xc9\xca\xcb\xcc\xcd\xce\xcf\xd0\xd1\xd2\xd3\xd4\xd5\xd6\xd7\xd8\xd9\xda\xdb\xdc\xdd\xde\xdf" +
	"\xe0\xe1\xe2\xe3\xe4\xe5\xe6\xe7\xe8\xe9\xea\xeb\xec\xed\xee\xef\xf0\xf1\xf2\xf3\xf4\xf5\xf6\xf7\xf8\xf9\xfa\xfb\xfc\xfd\xfe\xff"

func openString(L *Thread) {
	g := L.g
	sl := &strLib{mt: &g.mt, toStr: g.mmNames[mmToString], g: g}
	sl.out = func(used int) bool { return g.cur.over(used / fuelStep) }
	sl.toMark = strMark(strHash(sl.toStr))
	lib := L.newLib([]libFn{
		{"byte", sl.byte}, {"char", sl.char_}, {"dump", strDump}, {"find", sl.find}, {"format", sl.format},
		{"gmatch", sl.gmatch}, {"gsub", sl.gsub}, {"len", strLen}, {"lower", sl.lower}, {"match", sl.match},
		{"rep", sl.rep}, {"reverse", sl.reverse}, {"sub", sl.sub}, {"upper", sl.upper},
		{"pack", strPack}, {"packsize", strPackSize}, {"unpack", strUnpack},
	})
	sl.openFast(L, lib)
	L.setGlobal("string", mkTable(lib))
	mt := newTable(0, 12)
	mt.setStr(L, L.g.intern("__index"), mkTable(lib))
	for _, op := range []mm{mmAdd, mmSub, mmMul, mmMod, mmPow, mmDiv, mmIDiv, mmUnm} {
		mt.setStr(L, L.g.intern(mmNameList[op]), mkGo(strArithFn[op]))
	}
	L.g.mt[KString] = mt
}
