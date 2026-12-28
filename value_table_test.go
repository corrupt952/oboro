package oboro

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func vtThread() *Thread {
	g := &State{}
	L := &Thread{hdr: hdr{KThread}, g: g, stack: make([]Value, 64)}
	g.main, g.cur = L, L
	return L
}

type vtKey struct {
	k Kind
	n uint64
	s string
	p unsafe.Pointer
}

func vtNorm(v Value) vtKey {
	switch v.kind() {
	case KInt:
		return vtKey{k: KInt, n: v.n}
	case KFloat:
		f := v.flt()
		if f == math.Floor(f) && f >= -0x1p63 && f < 0x1p63 {
			return vtKey{k: KInt, n: uint64(int64(f))}
		}
		return vtKey{k: KFloat, n: math.Float64bits(f)}
	case KString:
		return vtKey{k: KString, s: v.str()}
	}
	return vtKey{k: v.kind(), p: v.p}
}

func vtShow(v Value) string {
	switch v.kind() {
	case KNil:
		return "nil"
	case KFalse:
		return "false"
	case KTrue:
		return "true"
	case KInt:
		return fmt.Sprintf("int(%d)", v.int())
	case KFloat:
		return fmt.Sprintf("float(%v)", v.flt())
	case KString:
		return fmt.Sprintf("%q", v.str())
	}
	return fmt.Sprintf("kind%d(%p)", v.kind(), v.p)
}

func vtSame(a, b Value) bool {
	if a.isStr() && b.isStr() {
		return a.str() == b.str()
	}
	return a == b
}

func vtWant(t *testing.T, what string, got, want Value) {
	t.Helper()
	if !vtSame(got, want) {
		t.Fatalf("%s = %s, want %s", what, vtShow(got), vtShow(want))
	}
}

func vtStr(s string) Value { return mkStr(strings.Clone(s)) }

type vtModel struct {
	t    *testing.T
	L    *Thread
	tab  *Table
	m    map[vtKey]Value
	log  []string
	name string
}

func vtNew(t *testing.T, name string, na, nh int) *vtModel {
	return &vtModel{t: t, L: vtThread(), tab: newTable(na, nh), m: map[vtKey]Value{}, name: name}
}

func (m *vtModel) fail(format string, a ...any) {
	m.t.Helper()
	l := m.log
	if len(l) > 40 {
		l = append([]string{fmt.Sprintf("... %d earlier operations", len(l)-40)}, l[len(l)-40:]...)
	}
	m.t.Fatalf("%s: %s\noperations:\n  %s", m.name, fmt.Sprintf(format, a...), strings.Join(l, "\n  "))
}

func (m *vtModel) set(k, v Value, typed bool) {
	op := "set"
	if typed && k.isInt() {
		op = "setInt"
	} else if typed && k.isStr() {
		op = "setStr"
	}
	m.log = append(m.log, fmt.Sprintf("%s %s = %s", op, vtShow(k), vtShow(v)))
	switch op {
	case "setInt":
		m.tab.setInt(m.L, k.int(), v)
	case "setStr":
		m.tab.setStr(m.L, k.strObj(), v)
	default:
		m.tab.set(m.L, k, v)
	}
	if v.isNil() {
		delete(m.m, vtNorm(k))
	} else {
		m.m[vtNorm(k)] = v
	}
	m.check(k)
}

func (m *vtModel) check(k Value) {
	m.t.Helper()
	n := vtNorm(k)
	want := m.m[n]
	if got := m.tab.get(k); !vtSame(got, want) {
		m.fail("get(%s) = %s, want %s", vtShow(k), vtShow(got), vtShow(want))
	}
	switch n.k {
	case KInt:
		if got := m.tab.getInt(int64(n.n)); !vtSame(got, want) {
			m.fail("getInt(%d) = %s, want %s", int64(n.n), vtShow(got), vtShow(want))
		}
	case KString:
		if got := m.tab.getStr(vtStr(n.s).strObj()); !vtSame(got, want) {
			m.fail("getStr(%q) with a new string object = %s, want %s", n.s, vtShow(got), vtShow(want))
		}
	}
}

func (m *vtModel) checkLen() {
	m.t.Helper()
	n := m.tab.length()
	at := func(i int64) bool { _, ok := m.m[vtKey{k: KInt, n: uint64(i)}]; return ok }
	if n < 0 || n > 0 && !at(n) || n < math.MaxInt64 && at(n+1) {
		m.fail("length() = %d is not a border (t[n] there: %v, t[n+1] there: %v)", n, at(n), at(n+1))
	}
}

func (m *vtModel) walk(f func(k Value)) {
	m.t.Helper()
	start := make(map[vtKey]bool, len(m.m))
	for k := range m.m {
		start[k] = true
	}
	seen := map[vtKey]bool{}
	for k := Nil; ; {
		nk, nv, ok, valid := m.tab.next(k)
		if !valid {
			m.fail("next(%s): valid=false in a traversal", vtShow(k))
		}
		if !ok {
			break
		}
		n := vtNorm(nk)
		if seen[n] {
			m.fail("next visits %s twice", vtShow(nk))
		}
		seen[n] = true
		if nk.isFloat() && n.k == KInt {
			m.fail("next returns the key %s, not normalised to an integer", vtShow(nk))
		}
		want, live := m.m[n]
		if !live || !vtSame(nv, want) {
			m.fail("next(%s) = %s, %s; want value %s", vtShow(k), vtShow(nk), vtShow(nv), vtShow(want))
		}
		if f != nil {
			f(nk)
		}
		k = nk
	}
	for k := range start {
		if _, live := m.m[k]; live && !seen[k] {
			m.fail("next never visits %+v", k)
		}
	}
}

func (m *vtModel) checkAll() {
	m.t.Helper()
	for k := range m.m {
		var v Value
		switch k.k {
		case KString:
			v = vtStr(k.s)
		case KInt:
			v = mkInt(int64(k.n))
		case KFloat:
			v = mkFloat(math.Float64frombits(k.n))
		case KTrue, KFalse:
			v = mkBool(k.k == KTrue)
		default:
			v = Value{k.p, 0}
		}
		m.check(v)
	}
	m.checkLen()
	m.walk(nil)
}

func TestVTValueSize(t *testing.T) {
	n, want := unsafe.Sizeof(Value{}), 8+unsafe.Sizeof(uintptr(0))
	if n != want {
		t.Fatalf("Value is %d bytes, want %d", n, want)
	}
}

func TestVTValueRoundTrip(t *testing.T) {
	for _, i := range []int64{0, 1, -1, 255, 256, 1 << 53, math.MaxInt64, math.MinInt64} {
		v := mkInt(i)
		if v.kind() != KInt || !v.isInt() || v.isFloat() || !v.isNum() || v.int() != i {
			t.Errorf("mkInt(%d) gives %s", i, vtShow(v))
		}
	}
	for _, f := range []float64{0, math.Copysign(0, -1), 1, -1.5, math.Inf(1), math.Inf(-1), math.NaN(),
		math.MaxFloat64, math.SmallestNonzeroFloat64, 0x1p63} {
		v := mkFloat(f)
		if v.kind() != KFloat || !v.isFloat() || v.isInt() || !v.isNum() || math.Float64bits(v.flt()) != math.Float64bits(f) {
			t.Errorf("mkFloat(%v) gives %s", f, vtShow(v))
		}
	}
	for _, s := range []string{"", "a", "a\x00b", "\xff\xfe", strings.Repeat("x", 10000)} {
		v := mkStr(s)
		if v.kind() != KString || !v.isStr() || v.isNum() || v.isTable() || v.str() != s || mkStrObj(v.strObj()) != v {
			t.Errorf("mkStr(%.20q) does not survive", s)
		}
	}
	tab, th := &Table{hdr: hdr{KTable}}, vtThread()
	cl, gf, ud := &closure{hdr: hdr{KLuaFn}}, &goFunc{hdr: hdr{KGoFn}}, &userdata{hdr: hdr{KUserdata}}
	if mkTable(tab).tab() != tab || mkThread(th).thr() != th || mkLua(cl).lfn() != cl || mkGo(gf).gfn() != gf || mkUD(ud).ud() != ud {
		t.Error("an object pointer does not survive")
	}
	for _, c := range []struct {
		v     Value
		k     Kind
		falsy bool
	}{{Nil, KNil, true}, {mkBool(false), KFalse, true}, {mkBool(true), KTrue, false}, {mkInt(0), KInt, false},
		{mkFloat(0), KFloat, false}, {mkStr(""), KString, false}, {mkTable(tab), KTable, false},
		{mkLua(cl), KLuaFn, false}, {mkGo(gf), KGoFn, false}, {mkUD(ud), KUserdata, false}, {mkThread(th), KThread, false}} {
		if c.v.kind() != c.k || c.v.falsy() != c.falsy || c.v.isNil() != (c.k == KNil) ||
			c.v.isTable() != (c.k == KTable) || c.v.isStr() != (c.k == KString) {
			t.Errorf("kind %d: kind()=%d falsy()=%v isNil()=%v", c.k, c.v.kind(), c.v.falsy(), c.v.isNil())
		}
	}
	if k := newTable(0, 0).kind; k != KTable {
		t.Errorf("newTable has kind %d", k)
	}
}

var vtSink Value

func TestVTValueNoAlloc(t *testing.T) {
	i, f := int64(1<<40), 1.5
	if n := testing.AllocsPerRun(1000, func() {
		i++
		f += 0.5
		vtSink = mkInt(i)
		vtSink = mkFloat(f)
		vtSink = mkBool(i&1 == 0)
	}); n != 0 {
		t.Errorf("%v allocations for int, float and bool values", n)
	}
}

func TestVTRawEq(t *testing.T) {
	tab := newTable(0, 0)
	nan := mkFloat(math.NaN())
	for _, c := range []struct {
		a, b Value
		want bool
	}{
		{Nil, Nil, true}, {Nil, mkBool(false), false}, {mkBool(true), mkBool(true), true}, {mkBool(true), mkBool(false), false},
		{mkInt(1), mkInt(1), true}, {mkInt(1), mkInt(2), false}, {mkInt(1), mkFloat(1), true}, {mkInt(1), mkFloat(1.5), false},
		{mkInt(0), mkFloat(math.Copysign(0, -1)), true}, {mkFloat(0), mkFloat(math.Copysign(0, -1)), true},
		{nan, nan, false}, {nan, mkInt(0), false}, {mkFloat(math.Inf(1)), mkFloat(math.Inf(1)), true},
		{mkInt(1 << 53), mkFloat(1 << 53), true}, {mkInt(1<<53 + 1), mkFloat(1 << 53), false},
		{mkInt(1<<53 - 1), mkFloat(1<<53 - 1), true}, {mkInt(1<<53 + 1), mkFloat(1<<53 + 2), false},
		{mkInt(-(1 << 53) - 1), mkFloat(-(1 << 53)), false},
		{mkInt(math.MaxInt64), mkFloat(0x1p63), false}, {mkInt(math.MinInt64), mkFloat(-0x1p63), true},
		{mkInt(math.MinInt64), mkFloat(0x1p63), false}, {mkInt(math.MaxInt64), mkFloat(math.Inf(1)), false},
		{vtStr("abc"), vtStr("abc"), true}, {vtStr("abc"), vtStr("abd"), false}, {vtStr(""), vtStr(""), true},
		{vtStr("1"), mkInt(1), false}, {vtStr(strings.Repeat("x", 5000)), vtStr(strings.Repeat("x", 5000)), true},
		{mkTable(tab), mkTable(tab), true}, {mkTable(tab), mkTable(newTable(0, 0)), false}, {mkTable(tab), Nil, false},
	} {
		if rawEq(c.a, c.b) != c.want || rawEq(c.b, c.a) != c.want {
			t.Errorf("rawEq(%s, %s) = %v, swapped %v; want %v", vtShow(c.a), vtShow(c.b), rawEq(c.a, c.b), rawEq(c.b, c.a), c.want)
		}
	}
	a, b := vtStr("hashed"), vtStr("hashed")
	if h := strHash(a.strObj()); h == 0 || !rawEq(a, b) || !rawEq(b, a) || strHash(b.strObj()) != h || strHash(a.strObj()) != h {
		t.Error("equal strings: hash is 0, differs, or breaks rawEq")
	}
}

func TestVTTableKeyNormalised(t *testing.T) {
	m := vtNew(t, "keys", 0, 0)
	m.set(mkFloat(1), mkInt(10), false)
	m.set(mkInt(1), mkInt(11), false)
	m.set(mkFloat(math.Copysign(0, -1)), mkInt(20), false)
	m.check(mkInt(0))
	m.check(mkFloat(0))
	m.set(mkFloat(-0x1p63), mkInt(30), false)
	m.check(mkInt(math.MinInt64))
	m.set(mkFloat(0x1p63), mkInt(40), false)
	m.set(mkInt(math.MaxInt64), mkInt(50), true)
	m.set(mkFloat(1<<53), mkInt(60), false)
	m.set(mkInt(1<<53+1), mkInt(61), false)
	m.set(mkFloat(1.5), mkInt(70), false)
	m.set(mkFloat(math.Inf(1)), mkInt(80), false)
	m.set(mkFloat(math.Inf(-1)), mkInt(81), false)
	m.set(vtStr("1"), mkInt(90), true)
	m.set(vtStr(""), mkInt(91), true)
	m.set(mkBool(true), mkInt(92), false)
	m.set(mkBool(false), mkInt(93), false)
	m.checkAll()
	vtWant(t, "get(nil)", m.tab.get(Nil), Nil)
	vtWant(t, "get(nan)", m.tab.get(mkFloat(math.NaN())), Nil)
	for _, p := range [][2]Value{{mkInt(1), mkFloat(1)}, {vtStr("1"), vtStr("1")}} {
		k1, v1, ok1, valid1 := m.tab.next(p[0])
		k2, v2, ok2, valid2 := m.tab.next(p[1])
		if !valid1 || !valid2 || ok1 != ok2 || !vtSame(k1, k2) || !vtSame(v1, v2) {
			t.Errorf("next(%s) and next(%s) differ", vtShow(p[0]), vtShow(p[1]))
		}
	}
}

func vtCatch(f func()) (r any) {
	defer func() { r = recover() }()
	f()
	return nil
}

func TestVTTableBadKeys(t *testing.T) {
	for _, c := range []struct {
		k   Value
		msg string
	}{{Nil, "index is nil"}, {mkFloat(math.NaN()), "index is NaN"}} {
		for _, full := range []bool{false, true} {
			L, tab := vtThread(), newTable(0, 0)
			if full {
				tab.set(L, vtStr("x"), mkInt(1))
				tab.set(L, mkInt(1), mkInt(1))
			}
			r := vtCatch(func() { tab.set(L, c.k, mkInt(1)) })
			e, ok := r.(*Error)
			if !ok {
				t.Errorf("set(%s): recovered %v (%T), want *Error", vtShow(c.k), r, r)
			} else if !e.Value.isStr() || !strings.HasSuffix(e.Value.str(), c.msg) {
				t.Errorf("set(%s): error value %s, want %q", vtShow(c.k), vtShow(e.Value), c.msg)
			}
		}
	}
}

func TestVTTableNextInvalid(t *testing.T) {
	L := vtThread()
	empty, tab := newTable(0, 0), newTable(0, 0)
	if _, _, ok, valid := empty.next(Nil); ok || !valid {
		t.Errorf("empty table: next(nil) ok=%v valid=%v, want false, true", ok, valid)
	}
	for i := int64(1); i <= 5; i++ {
		tab.setInt(L, i, mkInt(i))
	}
	tab.set(L, vtStr("a"), mkInt(1))
	for _, k := range []Value{mkInt(1000), mkInt(0), mkInt(-1), mkInt(math.MaxInt64), mkInt(math.MinInt64), mkFloat(1.5),
		mkFloat(math.NaN()), vtStr("missing"), mkBool(true), mkTable(tab)} {
		for _, x := range []*Table{empty, tab} {
			if _, _, ok, valid := x.next(k); ok || valid {
				t.Errorf("next(%s), key never present: ok=%v valid=%v, want false, false", vtShow(k), ok, valid)
			}
		}
	}
}

func TestVTTableFills(t *testing.T) {
	const n = 300
	fills := map[string]func(i int64) int64{
		"forward": func(i int64) int64 { return i }, "reverse": func(i int64) int64 { return n + 1 - i },
		"from zero down": func(i int64) int64 { return 1 - i }, "even": func(i int64) int64 { return 2 * i },
		"both ends": func(i int64) int64 {
			if i&1 == 0 {
				return n + 1 - i/2
			}
			return i/2 + 1
		},
		"powers": func(i int64) int64 { return 1 << (i % 63) }, "near maxint": func(i int64) int64 { return math.MaxInt64 - i + 1 },
		"near minint": func(i int64) int64 { return math.MinInt64 + i - 1 }, "stride 2^32": func(i int64) int64 { return i << 32 },
	}
	for name, f := range fills {
		for _, pre := range [][2]int{{0, 0}, {n, 0}, {0, n}, {7, 3}} {
			m := vtNew(t, fmt.Sprintf("%s, newTable(%d,%d)", name, pre[0], pre[1]), pre[0], pre[1])
			for i := int64(1); i <= n; i++ {
				m.set(mkInt(f(i)), mkInt(i), i%3 != 0)
				m.checkLen()
			}
			m.checkAll()
			for i := int64(1); i <= n; i += 2 {
				m.set(mkInt(f(i)), Nil, i%3 != 0)
				m.checkLen()
			}
			m.checkAll()
			for i := int64(n); i >= 1; i-- {
				m.set(mkInt(f(i)), mkInt(-i), true)
			}
			m.checkAll()
			for i := int64(n); i >= 1; i-- {
				m.set(mkInt(f(i)), Nil, true)
				m.checkLen()
			}
			m.checkAll()
		}
	}
}

func TestVTTableSequenceLength(t *testing.T) {
	L, tab := vtThread(), newTable(0, 0)
	for i := int64(1); i <= 5000; i++ {
		tab.setInt(L, i, mkInt(i))
		if n := tab.length(); n != i {
			t.Fatalf("length() = %d after filling 1..%d", n, i)
		}
	}
	for i := int64(5000); i >= 1; i-- {
		tab.setInt(L, i, Nil)
		if n := tab.length(); n != i-1 {
			t.Fatalf("length() = %d after popping down to %d", n, i-1)
		}
	}
}

func TestVTTableSparseMemory(t *testing.T) {
	L, tab := vtThread(), newTable(0, 0)
	for i := int64(0); i < 1000; i++ {
		tab.setInt(L, i*1_000_003+7, mkInt(i))
	}
	if len(tab.arr) > 4096 || cap(tab.arr) > 4096 || tab.mask >= 1<<14 {
		t.Errorf("1000 sparse keys: len(arr)=%d cap(arr)=%d nodes=%d", len(tab.arr), cap(tab.arr), tab.mask+1)
	}
}

func TestVTTableQueue(t *testing.T) {
	L, tab := vtThread(), newTable(0, 0)
	for i := int64(1); i <= 200_000; i++ {
		tab.setInt(L, i, mkInt(i))
		if i > 10 {
			if v := tab.getInt(i - 10); !v.isInt() || v.int() != i-10 {
				t.Fatalf("queue: t[%d] = %s", i-10, vtShow(v))
			}
			tab.setInt(L, i-10, Nil)
		}
	}
	if len(tab.arr) > 1<<12 || tab.mask >= 1<<12 {
		t.Errorf("queue of 10: len(arr)=%d nodes=%d after 200000 steps", len(tab.arr), tab.mask+1)
	}
}

func TestVTTableGC(t *testing.T) {
	L, tab := vtThread(), newTable(0, 0)
	for i := 0; i < 2000; i++ {
		sub := newTable(1, 0)
		sub.setInt(L, 1, vtStr(fmt.Sprint("v", i)))
		tab.set(L, vtStr(fmt.Sprint("k", i)), mkTable(sub))
		if i%500 == 0 {
			runtime.GC()
		}
	}
	runtime.GC()
	for i := 0; i < 2000; i++ {
		v := tab.get(vtStr(fmt.Sprint("k", i)))
		if !v.isTable() {
			t.Fatalf("k%d is lost after a collection: %s", i, vtShow(v))
		}
		vtWant(t, "nested value", v.tab().getInt(1), vtStr(fmt.Sprint("v", i)))
	}
}

func TestVTTableNoAlloc(t *testing.T) {
	L, tab := vtThread(), newTable(0, 0)
	s, s2, obj := vtStr("field"), vtStr("field"), mkTable(newTable(0, 0))
	keys := []Value{mkInt(1), mkInt(50), mkFloat(7), mkInt(1 << 40), mkFloat(2.5), s, mkBool(true), obj}
	for i := int64(1); i <= 100; i++ {
		tab.setInt(L, i, mkInt(i))
	}
	for _, k := range keys {
		tab.set(L, k, mkInt(0))
	}
	check := func(what string, f func()) {
		t.Helper()
		if n := testing.AllocsPerRun(500, f); n != 0 {
			t.Errorf("%s: %v allocations", what, n)
		}
	}
	check("get", func() {
		for _, k := range keys {
			vtSink = tab.get(k)
		}
		vtSink = tab.get(mkInt(12345))
		vtSink = tab.getInt(50)
		vtSink = tab.getStr(s2.strObj())
	})
	i := int64(0)
	check("overwrite", func() {
		i++
		for _, k := range keys {
			tab.set(L, k, mkInt(i))
		}
		tab.setInt(L, 50, mkFloat(0.5))
		tab.setStr(L, s2.strObj(), mkInt(i))
	})
	check("length and next", func() {
		vtSink = mkInt(tab.length())
		for k := Nil; ; {
			nk, _, ok, _ := tab.next(k)
			if !ok {
				break
			}
			k = nk
		}
	})
}

func vtRandKey(r *rand.Rand, objs []Value) Value {
	switch r.Intn(12) {
	case 0, 1, 2:
		return mkInt(int64(r.Intn(40)) + 1)
	case 3:
		return mkInt(int64(r.Intn(600)) - 100)
	case 4:
		return mkFloat(float64(r.Intn(60) - 5))
	case 5:
		return mkFloat(float64(r.Intn(60)) / 4)
	case 6, 7:
		return vtStr(fmt.Sprint("k", r.Intn(60)))
	case 8:
		return vtStr(strings.Repeat("long", 20) + fmt.Sprint(r.Intn(20)))
	case 9:
		return objs[r.Intn(len(objs))]
	case 10:
		edge := []int64{math.MaxInt64, math.MaxInt64 - 1, math.MinInt64, math.MinInt64 + 1, 1 << 53, 1<<53 + 1, 1 << 32, 1 << 31, -1 << 31, 0}
		return mkInt(edge[r.Intn(len(edge))])
	}
	edge := []float64{0x1p63, -0x1p63, 0x1p53, math.Inf(1), math.Inf(-1), 1e300, math.Copysign(0, -1), 0x1p-1074, 0x1p32}
	return mkFloat(edge[r.Intn(len(edge))])
}

func TestVTTableRandom(t *testing.T) {
	for seed := int64(1); seed <= 150; seed++ {
		r := rand.New(rand.NewSource(seed))
		m := vtNew(t, fmt.Sprint("seed ", seed), r.Intn(3)*r.Intn(20), r.Intn(3)*r.Intn(20))
		objs := []Value{mkBool(true), mkBool(false), mkThread(vtThread()), mkGo(&goFunc{hdr: hdr{KGoFn}}),
			mkUD(&userdata{hdr: hdr{KUserdata}}), mkLua(&closure{hdr: hdr{KLuaFn}})}
		for i := 0; i < 20; i++ {
			objs = append(objs, mkTable(newTable(0, 0)))
		}
		del := 1 + r.Intn(7)
		for i := 0; i < 1200; i++ {
			k, v := vtRandKey(r, objs), mkInt(int64(i))
			switch {
			case r.Intn(10) < del:
				v = Nil
			case r.Intn(8) == 0:
				v = mkBool(false)
			case r.Intn(8) == 0:
				v = vtStr(fmt.Sprint("v", i))
			}
			m.set(k, v, r.Intn(2) == 0)
			m.check(vtRandKey(r, objs))
			m.checkLen()
			if r.Intn(100) == 0 {
				m.checkAll()
			}
			if r.Intn(200) == 0 {
				pClear := r.Intn(11)
				m.walk(func(k Value) {
					switch {
					case r.Intn(10) < pClear:
						m.set(k, Nil, r.Intn(2) == 0)
					case r.Intn(2) == 0:
						m.set(k, mkInt(int64(-i)), r.Intn(2) == 0)
					}
					if r.Intn(4) == 0 && len(m.m) > 0 {
						for {
							nk := vtRandKey(r, objs)
							if _, live := m.m[vtNorm(nk)]; live {
								m.set(nk, Nil, true)
								break
							}
							if r.Intn(50) == 0 {
								break
							}
						}
					}
				})
				m.checkAll()
			}
		}
		m.checkAll()
	}
}

func TestVTTableAssignWhileWalking(t *testing.T) {
	m := vtNew(t, "assign while walking", 0, 0)
	for _, k := range []int64{2, 3, 5, 10, 4} {
		m.set(mkInt(k), mkInt(1), true)
	}
	m.walk(func(k Value) { m.set(k, mkInt(2), true) })
}
