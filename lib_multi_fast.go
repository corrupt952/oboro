package oboro

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/corrupt952/oboro/internal/num"
	"github.com/corrupt952/oboro/internal/pattern"
)

func isHash(v *Value) bool {
	if !v.isStr() {
		return false
	}
	s := v.str()
	return len(s) > 0 && s[0] == '#'
}

func (L *Thread) tailFast(fn, nargs int32) bool {
	r := &L.stack[fn]
	if r.kind() != KGoFn {
		return false
	}
	gf := r.gfn()
	if gf.fast != nil && gf.fast(r, nargs) {
		L.top = fn + 1
	} else if gf.multi == nil || !gf.multi(L, fn, nargs, -1) {
		return false
	}
	L.postReturn(fn, L.top-fn)
	return true
}

func openBaseFast(L *Thread) {
	g := L.g
	f := g.globals.getStr(g.intern("select")).gfn()
	f.multi, f.choose = multiSelect, true
	g.globals.getStr(g.intern("xpcall")).gfn().prot = 2
	for name, m := range map[string]multiFn{
		"assert": multiAssert, "ipairs": multiIpairs, "next": multiNext,
		"getmetatable": multiGetmeta, "setmetatable": multiSetmeta,
		"rawset": multiRawset, "rawlen": multiRawlen,
	} {
		g.globals.getStr(g.intern(name)).gfn().multi = m
	}
	tn := g.globals.getStr(g.intern("tonumber")).gfn()
	tn.fast, tn.multi = fastToNumber, multiToNumber
	g.globals.getStr(g.intern("rawget")).gfn().fast = fastRawget
	g.globals.getStr(g.intern("rawequal")).gfn().fast = fastRawequal
}

func openTableFast(L *Thread, t *Table) {
	g := L.g
	n := g.intern("n")
	t.getStr(g.intern("pack")).gfn().multi = func(L *Thread, fn, nargs int32, nret int16) bool {
		return multiPack(L, n, fn, nargs, nret)
	}
	t.getStr(g.intern("unpack")).gfn().multi = multiUnpack
	t.getStr(g.intern("concat")).gfn().multi = multiConcat
	t.getStr(g.intern("insert")).gfn().multi = multiInsert
	t.getStr(g.intern("remove")).gfn().multi = multiRemove
}

func multiSelect(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 {
		return false
	}
	L.g.charge(16 * int(n))
	k := &L.stack[fn+1]
	if !k.isInt() {
		if !isHash(k) {
			return false
		}
		*k = mkInt(int64(n - 1))
		L.deliver(fn, fn+1, 1, nret)
		return true
	}
	i := int64(k.n)
	if i < 1 {
		return false
	}
	if i > int64(n) {
		i = int64(n)
	}
	L.deliver(fn, fn+1+int32(i), n-int32(i), nret)
	return true
}

func multiPack(L *Thread, key *strObj, fn, n int32, nret int16) bool {
	L.g.charge(16 * int(n))
	t := packTable(n)
	t.arr = append(t.arr, L.stack[fn+1:fn+1+n]...)
	L.g.noteAlloc(int64(n)*16 + 128)
	t.setStr(L, key, mkInt(int64(n)))
	L.stack[fn+1] = mkTable(t)
	L.deliver(fn, fn+1, 1, nret)
	return true
}

func packTable(n int32) *Table {
	switch {
	case n <= 4:
		x := &struct {
			t Table
			n [1]node
			a [4]Value
		}{}
		x.t.arr = x.a[:0]
		return x.t.withNodes(x.n[:])
	case n <= 8:
		x := &struct {
			t Table
			n [1]node
			a [8]Value
		}{}
		x.t.arr = x.a[:0]
		return x.t.withNodes(x.n[:])
	}
	return newTable(int(n), 1)
}

func multiUnpack(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 {
		return false
	}
	a := L.stack[fn+1 : fn+1+n]
	if !a[0].isTable() || a[0].tab().meta != nil {
		return false
	}
	t := a[0].tab()
	i, e := int64(1), int64(0)
	if n > 1 && a[1].p != nil {
		if !a[1].isInt() {
			return false
		}
		i = a[1].int()
	}
	if n > 2 && a[2].p != nil {
		if !a[2].isInt() {
			return false
		}
		e = a[2].int()
	} else {
		e = t.length()
	}
	if i < 1 || i > e || e > int64(len(t.arr)) {
		return false
	}
	src := t.arr[i-1 : e]
	L.g.charge(16 * len(src))
	if nret >= 0 {
		dst := L.stack[fn : fn+int32(nret)]
		for k := copy(dst, src); k < len(dst); k++ {
			dst[k] = Value{}
		}
		return true
	}
	if int(fn)+len(src)+stackSlack > len(L.stack) {
		return false
	}
	moveVals(L.stack, src, fn, 0, int32(len(src)))
	L.top = fn + int32(len(src))
	return true
}

func multiAssert(L *Thread, fn, n int32, nret int16) bool {
	L.g.charge(16 * int(n))
	if n < 1 || L.stack[fn+1].falsy() {
		return false
	}
	L.deliver(fn, fn+1, n, nret)
	return true
}

func (L *Thread) triple(fn int32, f *goFunc, ctl Value, nret int16) bool {
	st := L.stack[fn : fn+3]
	st[0], st[2] = mkGo(f), ctl
	if nret < 0 {
		L.top = fn + 3
	}
	for k := int32(3); k < int32(nret); k++ {
		L.stack[fn+k] = Value{}
	}
	return true
}

func multiPairs(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 || uint16(nret) < 4 {
		return false
	}
	if v := L.stack[fn+1]; !v.isTable() || v.tab().meta != nil {
		return false
	}
	t := L.stack[fn+1].tab()
	if L.g.charge(16 * len(t.arr)); t.node != nil {
		L.g.charge(16 * int(t.mask))
	}
	st := L.stack[fn : fn+4]
	st[0], st[2], st[3] = mkGo(baseNextFn), Value{}, Value{}
	if nret < 0 {
		L.top = fn + 4
	}
	for k := int32(4); k < int32(nret); k++ {
		L.stack[fn+k] = Value{}
	}
	return true
}

func multiIpairs(L *Thread, fn, n int32, nret int16) bool {
	return n >= 1 && uint16(nret) >= 3 && L.triple(fn, baseIpairsFn, mkInt(0), nret)
}

func multiNext(L *Thread, fn, n int32, nret int16) bool {
	a := L.stack[fn+1 : fn+3]
	if n < 1 || !a[0].isTable() {
		return false
	}
	var key Value
	if n > 1 {
		key = a[1]
	}
	if key.isFloat() {
		return false
	}
	t := a[0].tab()
	L.g.chargeKey(&key)
	k, v, ok, valid, steps := t.nextSteps(key)
	if !valid {
		return false
	}
	L.g.chargeNextSteps(t, steps)
	if nret >= 0 && nret <= 2 {
		dst := L.stack[fn : fn+int32(nret)]
		if ok {
			if nret >= 1 {
				dst[0] = k
			}
			if nret == 2 {
				dst[1] = v
			}
		} else {
			for i := range dst {
				dst[i] = Value{}
			}
		}
		return true
	}
	c := int32(1)
	if ok {
		a[0], a[1], c = k, v, 2
	} else {
		a[0] = Value{}
	}
	L.deliver(fn, fn+1, c, nret)
	return true
}

func (g *State) chargeNextSteps(t *Table, steps int) {
	if steps > 0 && (len(t.arr) >= chargeMin/16 || t.node != nil && t.mask >= chargeMin/16) {
		g.chargeVals(int64(steps))
	}
}

func multiGetmeta(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 {
		return false
	}
	a := &L.stack[fn+1]
	if a.kind() == KUserdata {
		return false // files may need expose()
	}
	if mt := L.metaOf(*a); mt == nil {
		*a = Value{}
	} else if v := mt.getStr(L.g.mmNames[mmMetatable]); v.p != nil {
		*a = v
	} else {
		*a = mkTable(mt)
	}
	L.deliver(fn, fn+1, 1, nret)
	return true
}

func multiSetmeta(L *Thread, fn, n int32, nret int16) bool {
	if n < 2 {
		return false
	}
	t, m := L.stack[fn+1], L.stack[fn+2]
	if !t.isTable() || m.p != nil && !m.isTable() {
		return false
	}
	tb := t.tab()
	if tb.meta == nil && m.p != nil {
		mt := m.tab()
		const none = 1<<mmGC | 1<<mmMode
		if mt.flags&none == none {
			tb.meta, tb.weak = mt, 0
			L.deliver(fn, fn+1, 1, nret)
			return true
		}
		if mt.getStr(strGC).p == nil && mt.getStr(strMode).p == nil {
			mt.flags |= none
			tb.meta, tb.weak = mt, 0
			L.deliver(fn, fn+1, 1, nret)
			return true
		}
	}
	if mt := tb.meta; mt != nil && mt.getStr(L.g.mmNames[mmMetatable]).p != nil {
		return false
	}
	L.setMeta(tb, m)
	L.deliver(fn, fn+1, 1, nret)
	return true
}

func (g *State) fastTostring(r *Value, n int32) bool {
	if n < 1 {
		return false
	}
	v := fastArg(r, 1)
	switch v.kind() {
	case KString:
	case KInt, KFloat:
		if g.mt[mtSlot(*v)] != nil {
			return false
		}
		*r = numStrValue(*v)
		g.noteAlloc(int64(len(r.str())) + 32)
		return true
	default:
		return false
	}
	if mt := g.mt[KString]; mt != nil && mt.getStr(g.mmNames[mmToString]).p != nil {
		return false
	}
	cp(r, v)
	return true
}

func fastRawget(r *Value, n int32) bool {
	if n < 2 || !fastArg(r, 1).isTable() {
		return false
	}
	if k := fastArg(r, 2); k.isStr() && len(k.str()) >= chargeMin {
		return false
	}
	*r = fastArg(r, 1).tab().get(*fastArg(r, 2))
	return true
}

func fastRawequal(r *Value, n int32) bool {
	if n < 2 {
		return false
	}
	if a := fastArg(r, 1); a.isStr() && len(a.str()) >= chargeMin {
		return false
	}
	*r = mkBool(rawEq(*fastArg(r, 1), *fastArg(r, 2)))
	return true
}

func (L *Thread) one(fn int32, v Value, nret int16) bool {
	L.stack[fn+1] = v
	L.deliver(fn, fn+1, 1, nret)
	return true
}

func multiRawset(L *Thread, fn, n int32, nret int16) bool {
	if n < 3 {
		return false
	}
	t, k := L.stack[fn+1], L.stack[fn+2]
	if !t.isTable() || k.p == nil || k.isFloat() && k.flt() != k.flt() {
		return false
	}
	t.tab().set(L, k, L.stack[fn+3])
	return L.one(fn, t, nret)
}

func multiRawlen(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 {
		return false
	}
	switch v := L.stack[fn+1]; v.kind() {
	case KTable:
		return L.one(fn, mkInt(v.tab().length()), nret)
	case KString:
		return L.one(fn, mkInt(int64(len(v.str()))), nret)
	}
	return false
}

func plainTable(v Value) bool { return v.isTable() && v.tab().meta == nil }

func multiInsert(L *Thread, fn, n int32, nret int16) bool {
	if n < 2 || n > 3 || !plainTable(L.stack[fn+1]) {
		return false
	}
	t := L.stack[fn+1].tab()
	if n == 2 {
		if v := L.stack[fn+2]; v.p != nil && t.lnode&lnInt == 0 {
			if ln := len(t.arr); ln > 0 && t.arr[ln-1].p != nil && ln < cap(t.arr) && (ln&(ln-1) != 0 || ln < 32) {
				t.fit(L, v)
				t.arr = append(t.arr, v)
				L.deliver(fn, fn+1, 0, nret)
				return true
			}
		}
	}
	r := tabRef{t, L.stack[fn+1]}
	e := int64(uint64(r.t.length()) + 1)
	if n == 2 {
		r.set(L, e, L.stack[fn+2])
	} else {
		p := L.stack[fn+2]
		if !p.isInt() || p.n-1 >= uint64(e) || e-p.int() >= workEvery && e-1 > int64(len(r.t.arr)) {
			return false
		}
		r.insertAt(L, e, p.int(), L.stack[fn+3])
	}
	L.deliver(fn, fn+1, 0, nret)
	return true
}

func multiRemove(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 || n > 2 || !plainTable(L.stack[fn+1]) {
		return false
	}
	t := L.stack[fn+1].tab()
	if n == 1 && t.lnode&lnInt == 0 {
		if ln := len(t.arr); ln > 0 && t.arr[ln-1].p != nil && (ln == 1 || t.arr[ln-2].p != nil) {
			v := t.arr[ln-1]
			t.arr[ln-1] = Value{}
			t.arr = t.arr[:ln-1]
			if uint32(ln) > t.top&^topDead {
				t.top = t.top&topDead | uint32(ln)
			}
			return L.one(fn, v, nret)
		}
	}
	r := tabRef{t, L.stack[fn+1]}
	size := r.t.length()
	pos := size
	if n == 2 {
		p := L.stack[fn+2]
		if !p.isInt() || p.int() != size && p.n-1 > uint64(size) {
			return false
		}
		pos = p.int()
		if size-pos >= workEvery && size > int64(len(r.t.arr)) {
			return false
		}
	}
	return L.one(fn, r.removeAt(L, pos, size), nret)
}

func multiByte(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 || n > 3 || !L.stack[fn+1].isStr() {
		return false
	}
	s := L.stack[fn+1].str()
	i := int64(1)
	if n > 1 {
		if !L.stack[fn+2].isInt() {
			return false
		}
		i = L.stack[fn+2].int()
	}
	j := i
	if n > 2 {
		if !L.stack[fn+3].isInt() {
			return false
		}
		j = L.stack[fn+3].int()
	}
	a, b := startPos(i, len(s)), endPos(j, len(s))
	if a > b {
		L.deliver(fn, fn+1, 0, nret)
		return true
	}
	s = s[a-1 : b]
	if len(s) > 64 || int(fn)+len(s)+stackSlack > len(L.stack) {
		return false
	}
	w := int32(nret)
	if nret < 0 {
		w = int32(len(s))
		L.top = fn + w
	}
	d := L.stack[fn : fn+w]
	for k := range d {
		if k < len(s) {
			putI(&d[k], int64(s[k]))
		} else {
			d[k] = Value{}
		}
	}
	return true
}

func openMathMulti(L *Thread, t *Table) {
	g := L.g
	ti, tf := mkStrObj(g.intern("integer")), mkStrObj(g.intern("float"))
	t.getStr(g.intern("type")).gfn().multi = func(L *Thread, fn, n int32, nret int16) bool {
		if n < 1 {
			return false
		}
		var r Value
		if v := L.stack[fn+1]; v.isInt() {
			r = ti
		} else if v.isFloat() {
			r = tf
		}
		return L.one(fn, r, nret)
	}
	t.getStr(g.intern("modf")).gfn().multi = func(L *Thread, fn, n int32, nret int16) bool {
		if n < 1 || !L.stack[fn+1].isFloat() {
			return false
		}
		x := L.stack[fn+1].flt()
		ip := math.Trunc(x)
		if x == ip || !(math.Abs(ip) < 1<<53) {
			return false
		}
		L.stack[fn+1], L.stack[fn+2] = mkInt(int64(ip)), mkFloat(x-ip)
		L.deliver(fn, fn+1, 2, nret)
		return true
	}
	t.getStr(g.intern("ult")).gfn().multi = func(L *Thread, fn, n int32, nret int16) bool {
		if n < 2 || !L.stack[fn+1].isInt() || !L.stack[fn+2].isInt() {
			return false
		}
		return L.one(fn, mkBool(L.stack[fn+1].n < L.stack[fn+2].n), nret)
	}
}

func (sl *strLib) span(m *pattern.Matcher, k int32, a, b int) Value {
	if m.Level == 0 {
		return sl.substr(m.Src, a, b)
	}
	c := m.Cap[k]
	if c.Len == pattern.CapPosition {
		return mkInt(int64(c.Init) + 1)
	}
	return sl.substr(m.Src, c.Init, c.Init+c.Len)
}

func (sl *strLib) spans(L *Thread, m *pattern.Matcher, fn, at int32, nret int16, a, b int) bool {
	n := int32(max(m.Level, 1))
	if at > 0 {
		n = int32(m.Level)
	}
	if n > 8 {
		return false
	}
	for _, c := range m.Cap[:m.Level] {
		if c.Len < 0 && c.Len != pattern.CapPosition {
			return false
		}
	}
	w := int32(nret)
	if nret < 0 {
		w = at + n
		L.top = fn + w
	}
	st := L.stack[fn : fn+max(w, at)]
	for k := at; k < w; k++ {
		if k-at < n {
			st[k] = sl.span(m, k-at, a, b)
		} else {
			st[k] = Value{}
		}
	}
	return true
}

func (sl *strLib) multiFind(L *Thread, fn, n int32, nret int16) bool {
	r := &L.stack[fn]
	s, p, init, ok := fastInit(r, n)
	if !ok {
		return false
	}
	var a, b int
	caps := false
	if len(p) >= longPat || len(s) > scanPart {
		return false
	}
	if n >= 4 && !fastArg(r, 4).falsy() || !pattern.IsSpecial(p) {
		L.g.charge(len(s) - init)
		if a = strings.Index(s[init:], p); a >= 0 {
			a += init
			b = a + len(p)
		}
	} else {
		sc := sl.get()
		m := sl.begin(sc, s, sl.prog(*fastArg(r, 2), p, true))
		a, b = m.Find(init)
		ok = m.Err == ""
		if a >= 0 && m.Level > 0 {
			caps, ok = true, sl.spans(L, m, fn, 2, nret, a, b)
		}
		sl.put(sc)
		if !ok {
			return false
		}
	}
	if a < 0 {
		return L.one(fn, Value{}, nret)
	}
	L.stack[fn], L.stack[fn+1] = mkInt(int64(a)+1), mkInt(int64(b))
	if !caps {
		if nret < 0 {
			L.top = fn + 2
		}
		for k := int32(2); k < int32(nret); k++ {
			L.stack[fn+k] = Value{}
		}
	}
	return true
}

func (sl *strLib) multiMatch(L *Thread, fn, n int32, nret int16) bool {
	r := &L.stack[fn]
	s, p, init, ok := fastInit(r, n)
	if !ok {
		return false
	}
	if len(p) >= longPat {
		return false
	}
	sc := sl.get()
	m := sl.begin(sc, s, sl.prog(*fastArg(r, 2), p, true))
	a, b := m.Find(init)
	if a >= 0 {
		ok = sl.spans(L, m, fn, 0, nret, a, b)
	} else if ok = m.Err == ""; ok {
		L.one(fn, Value{}, nret)
	}
	sl.put(sc)
	return ok
}

func multiGmatch(L *Thread, fn, n int32, nret int16) bool {
	g := asGmatchIter(L.stack[fn])
	sc := g.sl.get()
	m := g.sl.begin(sc, g.src, g.prog)
	ok := true
	for pos := g.pos; ; {
		a, b := -1, 0
		if pos <= len(g.src) {
			a, b = m.Find(pos)
		}
		if a < 0 {
			if ok = m.Err == ""; ok {
				g.pos = len(g.src) + 1
				L.deliver(fn, fn, 0, nret)
			}
			break
		}
		if b == g.last {
			pos = a + 1
			continue
		}
		if ok = g.sl.spans(L, m, fn, 0, nret, a, b); ok {
			g.pos, g.last = b, b
		}
		break
	}
	g.sl.put(sc)
	return ok
}

func multiToNumber(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 || n > 1 && L.stack[fn+2].p != nil {
		return false
	}
	v := L.stack[fn+1]
	if v.isStr() && len(v.str()) >= chargeMin {
		return false
	}
	v, _ = toNumber(v)
	return L.one(fn, v, nret)
}

func multiUtf8Len(L *Thread, fn, n int32, nret int16) bool {
	if n != 1 || !L.stack[fn+1].isStr() || len(L.stack[fn+1].str()) > scanPart {
		return false
	}
	L.g.charge(len(L.stack[fn+1].str()))
	if !utf8.ValidString(L.stack[fn+1].str()) {
		return false
	}
	return L.one(fn, mkInt(int64(utf8.RuneCountInString(L.stack[fn+1].str()))), nret)
}

func multiConcat(L *Thread, fn, n int32, nret int16) bool {
	if n < 1 || n > 2 || !plainTable(L.stack[fn+1]) {
		return false
	}
	sep := ""
	if n == 2 && L.stack[fn+2].p != nil {
		if !L.stack[fn+2].isStr() {
			return false
		}
		sep = L.stack[fn+2].str()
	}
	t := L.stack[fn+1].tab()
	k := t.length()
	if k < 1 || k > strInline || k > int64(len(t.arr)) {
		return false
	}
	vals := t.arr[:k]
	size := len(sep) * (len(vals) - 1)
	for i := range vals {
		if v := &vals[i]; v.isStr() {
			size += len(v.str())
		} else if v.isInt() {
			size += tabIntLen(v.int())
		} else {
			return false
		}
		if size > strInline {
			return false
		}
	}
	if size == 0 {
		return false
	}
	L.g.noteAlloc(int64(size) + 32)
	so, b := newStrBuf(size)
	b = b[:0]
	for i := range vals {
		if i > 0 {
			b = append(b, sep...)
		}
		if v := &vals[i]; v.isStr() {
			b = append(b, v.str()...)
		} else {
			b = num.AppendInt(b, v.int())
		}
	}
	return L.one(fn, mkStrObj(so), nret)
}
