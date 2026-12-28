package oboro

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"
	"weak"
)

func mustDo(t *testing.T, g *State, src string) []Value {
	t.Helper()
	r, err := g.DoString(src)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const holdSetup = `W = setmetatable({}, {__mode = 'k'}) V = setmetatable({}, {__mode = 'v'}) closed = 0
local function new() return setmetatable({n = 1, in_ = {}}, {__gc = function(o) o.closed = true closed = closed + 1 end}) end
function make() local o = new() W[o] = 'item' V[1] = o W[o.in_] = 'inner' return o end
function count() local n = 0 for _ in pairs(W) do n = n + 1 end return n, V[1] ~= nil, closed end
function collect() collectgarbage() collectgarbage() collectgarbage() end`

func TestGoHeldValues(t *testing.T) {
	g := New()
	mustDo(t, g, holdSetup)
	check := func(name string, items int64, inV bool, closed int64) {
		t.Helper()
		for i := 0; i < 20; i++ {
			mustDo(t, g, `collect()`)
			runtime.Gosched()
		}
		r := mustDo(t, g, `return count()`)
		if r[0].int() != items || r[1].Truthy() != inV || r[2].int() != closed {
			t.Errorf("%s: weak entries %v, V[1] %v, __gc %v times", name, r[0], r[1], r[2])
		}
	}
	func() {
		o := mustDo(t, g, `return make()`)
		check("while held", 2, true, 0)
		tb, _ := o[0].Table()
		if tb.Get("closed").Truthy() {
			t.Error("__gc called on Go-held table")
		}
		runtime.KeepAlive(o)
	}()
	check("after release", 0, false, 1)

	func() {
		o := mustDo(t, g, `return make()`)
		tb, _ := o[0].Table()
		in := tb.Get("in_")
		o, tb = nil, nil //nolint:ineffassign // drop references before GC
		check("while holding inner only", 1, false, 2)
		runtime.KeepAlive(in)
	}()
	check("after releasing inner", 0, false, 2)
}

func TestGoSetMetatable(t *testing.T) {
	g := New()
	w, m := g.NewTable(), g.NewTable()
	m.Set("__mode", "k")
	w.SetMetatable(m)
	w.Set(g.NewTable(), 1)
	g.Set("V", w)
	mustDo(t, g, `n = 0`)
	o, om := g.NewTable(), g.NewTable()
	g.SetIn(om, "__gc", func() {})
	f := mustDo(t, g, `return function() n = n + 1 end`)
	om.Set("__gc", f[0])
	g.SetMetatable(o, om)
	runtime.KeepAlive(o)
	o = nil //nolint:ineffassign // drop reference before GC
	for i := 0; i < 20; i++ {
		mustDo(t, g, `collectgarbage() collectgarbage()`)
		runtime.Gosched()
	}
	if r := mustDo(t, g, `return next(V), n`); !r[0].IsNil() || r[1].int() != 1 {
		t.Errorf("remaining weak key %v, __gc %v times", r[0], r[1])
	}
}

func TestCloseRunsHeldFinalizers(t *testing.T) {
	g := New()
	mustDo(t, g, holdSetup)
	n := 0
	g.Set("hit", func() { n++ })
	o := mustDo(t, g, `return setmetatable({}, {__gc = hit}), setmetatable({}, {__gc = hit})`)
	mustDo(t, g, `collect() collect()`)
	g.Close()
	runtime.KeepAlive(o)
	if n != 2 {
		t.Errorf("__gc ran %d times", n)
	}
}

func TestFastSetmetatable(t *testing.T) {
	mustDo(t, New(), `
local m={} local a=setmetatable({},m) local n=0
m.__gc=function() n=n+1 end
setmetatable({},m) collectgarbage() collectgarbage() assert(n==1,n)
local w={} setmetatable({},w) w.__mode="k" local t=setmetatable({},w) t[{}]=1 collectgarbage() assert(next(t)==nil)
local p=setmetatable({},{__metatable=1}) assert(not pcall(setmetatable,p,{})) assert(getmetatable(p)==1)
assert(not pcall(setmetatable,{})) assert(getmetatable(setmetatable(setmetatable({},{}),nil))==nil)
local function f(x) return setmetatable(x,m) end local q=f{} assert(getmetatable(q)==m)
local c=setmetatable({}, {__call=function(_, x) return setmetatable({x},m) end}) assert(c(5)[1]==5)
assert(select('#',f{})==1) local co=coroutine.wrap(function() return f{} end) assert(getmetatable(co())==m)
`)
}

func TestSetMetatableModeNul(t *testing.T) {
	g := New()
	for mode, want := range map[string]uint8{"k": 1, "v": 2, "kv": 3, "k\x00v": 1, "\x00k": 0} {
		m, x := newTable(0, 0), newTable(0, 0)
		m.setStr(nil, g.intern("__mode"), mkStr(mode))
		if x.SetMetatable(m); x.weak != want {
			t.Errorf("%q: got %d, want %d", mode, x.weak, want)
		}
	}
}

func TestGCOrderHeldByGo(t *testing.T) {
	for _, drop := range []bool{false, true} {
		for n := range 3 {
			g := New()
			var log string
			if err := g.Set("note", func(s string) { log += s }); err != nil {
				t.Fatal(err)
			}
			r, err := g.DoString(`
local function mk(n) return setmetatable({}, {__gc = function() note(n) end}) end
local a = mk("a") b = mk("b") local c = mk("c") d = mk("d") local e = mk("e") return a, c, e`)
			if err != nil {
				t.Fatal(err)
			}
			for range n {
				mustDo(t, g, `collectgarbage()`)
			}
			if drop && n > 0 {
				clear(r)
				r = nil
				runtime.GC()
				time.Sleep(5 * time.Millisecond)
			}
			g.Close()
			runtime.KeepAlive(r)
			if log != "edcba" {
				t.Errorf("gc=%d, drop=%v: %q", n, drop, log)
			}
		}
	}
}

func TestHeldFromTable(t *testing.T) {
	g := New()
	r := mustDo(t, g, `
W, closed = setmetatable({}, {__mode = "k"}), 0
local function new() local o = setmetatable({}, {__gc = function() closed = closed + 1 end}) W[o] = 1 return o end
local mt = {inner = new()} W[mt] = 1
return setmetatable({list = {new(), new()}, map = {a = new()}, f = {deep = {new()}}}, mt)`)
	root, _ := r[0].Table()
	list, err := As[[]Value](root.Get("list"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := As[map[string]*Table](root.Get("map"))
	if err != nil {
		t.Fatal(err)
	}
	deep, err := As[map[string][]*Table](root.Get("f"))
	if err != nil {
		t.Fatal(err)
	}
	mt := root.Metatable()
	inner := mt.Get("inner")
	mustDo(t, g, `function count() collectgarbage() local n = 0 for _ in pairs(W) do n = n + 1 end return n, closed end`)
	for k := range root.All() {
		if err := root.Set(k, nil); err != nil {
			t.Fatal(err)
		}
	}
	r, root = nil, nil //nolint:ineffassign // drop references before GC
	if v := mustDo(t, g, `return count()`); v[0].int() != 6 || v[1].int() != 0 {
		t.Errorf("while held: remaining %v, __gc %v times", v[0], v[1])
	}
	runtime.KeepAlive([]any{list, m, deep, mt, inner})
	list, m, deep, mt, inner = nil, nil, nil, nil, Nil //nolint:ineffassign,staticcheck // drop references before GC
	for range 5 {
		if v := mustDo(t, g, `return count()`); v[0].int() == 0 && v[1].int() == 5 {
			return
		}
	}
	t.Error("still alive after release:", mustDo(t, g, `return count()`))
}

func TestOwnerNumber(t *testing.T) {
	var x Table
	for _, id := range []uint32{0, 1, 255, 256, 0xffff, 0x10000, 0x7f0000, 0xabcdef, 1<<24 - 1} {
		if x.setOwner(id); x.owner() != id {
			t.Errorf("owner(%#x) = %#x", id, x.owner())
		}
	}
}

func TestOwnerNumberWraps(t *testing.T) {
	a, b, c := &holdList{}, &holdList{}, &holdList{}
	owners.mu.Lock()
	last := owners.last
	if owners.m == nil {
		owners.m = map[uint32]weak.Pointer[holdList]{}
	}
	_, had := owners.m[1]
	if !had {
		owners.m[1] = weak.Make(a)
	}
	owners.last = 1<<24 - 2
	owners.mu.Unlock()
	defer func() {
		owners.mu.Lock()
		owners.last = max(last, owners.last)
		if !had {
			delete(owners.m, 1)
		}
		owners.mu.Unlock()
	}()
	if id := b.number(); id != 1<<24-1 {
		t.Errorf("id before wrap: %d", id)
	}
	if id := c.number(); id < 2 || id == b.number() {
		t.Errorf("id after wrap: %d", id)
	}
	owners.mu.RLock()
	if owners.m[c.id].Value() != c || owners.m[b.id].Value() != b {
		t.Error("owner lookup failed")
	}
	owners.mu.RUnlock()
	runtime.KeepAlive(a)
}

func TestHoldSameObject(t *testing.T) {
	h := &holdList{}
	u := mkUD(&userdata{hdr: hdr{KUserdata}})
	for range 100000 {
		h.note(u)
	}
	if len(h.refs) > 200 || len(h.alive()) != 1 {
		t.Errorf("refs %d, alive %d", len(h.refs), len(h.alive()))
	}
	h.note(mkInt(1))
	h.note(mkStr("x"))
	if len(h.alive()) != 1 {
		t.Error("recorded non-reference value")
	}
	runtime.KeepAlive(u.p)
}

func TestTightenForgetsFinalizer(t *testing.T) {
	type big struct {
		o Table
		_ [64]byte
	}
	for name, make1 := range map[string]func() Value{
		"table":    func() Value { return mkTable(&(&big{o: Table{hdr: hdr{KTable}}}).o) },
		"userdata": func() Value { return mkUD(newUserdataUV(nil, nil, Nil)) },
	} {
		run := func(tight bool) int {
			l := &lostList{}
			func() {
				e := finEntry{v: make1()}
				e.loosen(l)
				if e.v.p != nil || e.get().p == nil {
					t.Errorf("%s: failed to loosen", name)
				}
				if tight {
					if e.tighten(); e.v.p == nil {
						t.Errorf("%s: failed to tighten", name)
					}
				}
			}()
			n := 0
			for range 20 {
				runtime.GC()
				time.Sleep(time.Millisecond)
				n += len(l.take())
			}
			return n
		}
		if n := run(false); n != 1 {
			t.Errorf("%s: loosened released count %d, want 1", name, n)
		}
		if n := run(true); n != 0 {
			t.Errorf("%s: tightened released count %d, want 0", name, n)
		}
	}
}

func TestHeldCycleFreed(t *testing.T) {
	for name, src := range map[string]string{
		"ephemeron":           `E[o] = {o}`,
		"self":                `o.self = o`,
		"parent-child":        `local c = setmetatable({i = i}, getmetatable(o)) o.c, c.p = c, o`,
		"closure":             `o.f = function() return o end`,
		"two-closures":        `local n = 0 o.f = function() n = n + 1 return o end o.g = function() return n, o end`,
		"coroutine":           `o.co = coroutine.wrap(function() coroutine.yield(o) return o end) o.co()`,
		"suspended-coroutine": `o.co = coroutine.create(function() local x = {o} coroutine.yield() return x end) coroutine.resume(o.co)`,
		"metatable":           `local m = getmetatable(o) m.o = o`,
		"weak-value":          `E[o] = {o} V[1], V.k = o, o`,
		"two-ephemerons":      `local E2 = setmetatable({}, {__mode = "k"}) K = E2 local b = {} E[o] = b E2[b] = {o}`,
		"self-key":            `o[o] = o`,
	} {
		t.Run(name, func(t *testing.T) {
			g := New()
			defer g.Close()
			if _, err := g.DoString(`
				E, V = setmetatable({}, {__mode = "k"}), setmetatable({}, {__mode = "v"})
				n = 0
				function make(i)
					local o = setmetatable({i = i}, {__gc = function(o) assert(o.i == i) n = n + 1 end})
					` + src + `
					return o
				end
				function left()
					collectgarbage() collectgarbage() -- weak-key entries clear on the cycle after __gc
					local e = 0
					for k, v in pairs(E) do e = e + 1 end for k, v in pairs(V) do e = e + 1 end
					return n, e
				end`); err != nil {
				t.Fatal(err)
			}
			const N = 5
			var os []Value
			for i := range N {
				r, err := g.Call("make", i)
				if err != nil {
					t.Fatal(err)
				}
				os = append(os, r[0])
			}
			left := func() [2]int64 {
				r, err := g.Call("left")
				if err != nil {
					t.Fatal(err)
				}
				a, _ := r[0].Int()
				b, _ := r[1].Int()
				return [2]int64{a, b}
			}
			if s := left(); s[0] != 0 {
				t.Fatal("finalized while held", s)
			}
			for i, o := range os {
				tb, _ := o.Table()
				if n, _ := tb.Get("i").Int(); n != int64(i) {
					t.Fatal(i, n)
				}
			}
			keep := os[3]
			clear(os)
			want := int64(1)
			if name == "parent-child" {
				want = 2
			}
			if s := left(); s[0] != (N-1)*want {
				t.Error("after releasing all but one", s)
			}
			tb, _ := keep.Table()
			if n, _ := tb.Get("i").Int(); n != 3 {
				t.Error("kept object corrupted", n)
			}
			runtime.KeepAlive(keep)
			keep, tb = Value{}, nil
			if s := left(); s != [2]int64{N * want, 0} {
				t.Error("after releasing all", s)
			}
		})
	}
}

func TestHeldCycleAuto(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`n = 0 mt = {__gc = function() n = n + 1 end}
		function make() local o = setmetatable({}, mt) o.self, o.big = o, ("x"):rep(1 << 16) .. n local s = 0 for i = 1, 100 do s = s + i end return o end`); err != nil {
		t.Fatal(err)
	}
	const N = 5000
	for range N {
		if _, err := g.Call("make"); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := g.Get("n").Int(); n < N/4 {
		t.Errorf("only %d of %d finalized", n, N)
	}
}

func TestHeldCycleBusyGC(t *testing.T) {
	stop := make(chan bool)
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				runtime.GC()
			}
		}
	}()
	g := New()
	defer g.Close()
	if _, err := g.DoString(`E, n = setmetatable({}, {__mode = "k"}), 0
		mt = {__gc = function(o) assert(o.t[1] == o and o.t.s == "v" .. o.i) n = n + 1 end}
		function make(i) local o = setmetatable({i = i}, mt) o.t = {o, s = "v" .. i} E[o] = {o} return o end`); err != nil {
		t.Fatal(err)
	}
	n := 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); n += 20 {
		var a [20]Value
		for i := range a {
			r, err := g.Call("make", n+i)
			if err != nil {
				t.Fatal(err)
			}
			a[i] = r[0]
		}
		if _, err := g.DoString(`collectgarbage()`); err != nil {
			t.Fatal(err)
		}
		for i := range a {
			tb, _ := a[i].Table()
			if s, err := g.Call("tostring", tb.Get("i")); err != nil || s[0].String() != fmt.Sprint(n+i) {
				t.Fatal(s, err)
			}
		}
	}
	if _, err := g.DoString(`collectgarbage() collectgarbage() assert(next(E) == nil and n == ...)`, n); err != nil {
		t.Error(err)
	}
}

const holdManySetup = `W = setmetatable({}, {__mode = 'k'}) gone = 0
function make(i) local o = setmetatable({i = i, sub = {i = i, sub = {i = i}}}, {__gc = function() gone = gone + 1 end}) W[o] = i W[o.sub] = -i W[o.sub.sub] = i + 0.5 return o end
function fn(i) local f = function() return i end W[f] = i return f end
function count() local n = 0 for _ in pairs(W) do n = n + 1 end return n, gone end`

func collectAll(t *testing.T, g *State) {
	t.Helper()
	for i := 0; i < 10; i++ {
		mustDo(t, g, `collectgarbage()`)
		runtime.Gosched()
	}
}

func wantCount(t *testing.T, g *State, name string, items, gone int64) {
	t.Helper()
	if r := mustDo(t, g, `return count()`); r[0].int() != items || r[1].int() != gone {
		t.Errorf("%s: weak entries %v, __gc %v times (want %d, %d)", name, r[0], r[1], items, gone)
	}
}

func TestHeldWithManyStates(t *testing.T) {
	n := 600
	if raceOn {
		n = 270
	}
	states := make([]*State, n)
	for i := range states {
		states[i] = New()
		v := mustDo(t, states[i], `return {}`)
		runtime.KeepAlive(v)
	}
	for i, g := range states {
		if i != 0 && i != 1 && i != 127 && i < n-4 && i%150 != 0 {
			continue
		}
		func() {
			mustDo(t, g, holdManySetup)
			o := mustDo(t, g, `return make(7)`)
			tb, _ := o[0].Table()
			sub, _ := tb.Get("sub").Table()
			in := sub.Get("sub")
			o, tb, sub = nil, nil, nil //nolint:ineffassign // drop references before GC
			collectAll(t, g)
			wantCount(t, g, "while holding inner only", 1, 1)
			it, _ := in.Table()
			if it.Get("i").int() != 7 {
				t.Errorf("state %d: held table value %v", i, it.Get("i"))
			}
			runtime.KeepAlive(in)
		}()
		collectAll(t, g)
		wantCount(t, g, "after release", 0, 1)
	}
	runtime.KeepAlive(states)
}

func TestHeldManyValues(t *testing.T) {
	g := New()
	mustDo(t, g, holdManySetup)
	mk, fn := g.Get("make"), g.Get("fn")
	call := func(f Value, i int) Value {
		r, err := g.Call(f, i)
		if err != nil {
			t.Fatal(err)
		}
		return r[0]
	}
	const n = 300
	var tabs, fns []Value
	for i := 0; i < n; i++ {
		tabs, fns = append(tabs, call(mk, i)), append(fns, call(fn, i))
		for j := 0; j < 5; j++ {
			g.Set("x", fns[i])
			if g.Get("x") != fns[i] {
				t.Fatal("round-tripped function mismatch")
			}
		}
	}
	g.Set("x", nil)
	collectAll(t, g)
	wantCount(t, g, "while holding all", 4*n, 0)
	for i := 0; i < n; i++ {
		if i%3 != 0 {
			tabs[i], fns[i] = Value{}, Value{}
		}
	}
	collectAll(t, g)
	wantCount(t, g, "after releasing two-thirds", 4*n/3, 2*n/3)
	for i := 0; i < n; i += 3 {
		if tb, _ := tabs[i].Table(); tb.Get("i").int() != int64(i) {
			t.Errorf("table %d value %v", i, tb.Get("i"))
		}
		if r := call(fns[i], 0); r.int() != int64(i) {
			t.Errorf("function %d result %v", i, r)
		}
	}
	runtime.KeepAlive(tabs)
	runtime.KeepAlive(fns)
	tabs, fns = nil, nil //nolint:ineffassign // drop references before GC
	collectAll(t, g)
	wantCount(t, g, "after releasing all", 0, n)
}

func TestParallelStates(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			g := New()
			defer g.Close()
			r, err := g.DoString(`n = 0
				return {f = function() n = n + 1; local w = setmetatable({}, {__mode = "k"}); w[{}] = 1; x = {{}, {}}; collectgarbage() end}`)
			if err != nil {
				t.Error(err)
				return
			}
			m, _ := r[0].Table()
			f := m.Get("f")
			for range 20 {
				if _, err := g.Call(f); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

func TestGoHeldUserdata(t *testing.T) {
	g := New()
	mustDo(t, g, `hits = 0
local mt = {__gc = function(f) hits = hits + 1 closedOK = io.type(f) == "file" end, __index = getmetatable(io.stdout).__index}
W = setmetatable({}, {__mode = "k"})
function make() local f = debug.setmetatable(io.tmpfile(), mt) W[f] = 1 return f end
function state() local n = 0 for _ in pairs(W) do n = n + 1 end return hits, n end`)
	check := func(name string, hits, items int64) {
		t.Helper()
		for i := 0; i < 20; i++ {
			mustDo(t, g, `collectgarbage() collectgarbage()`)
			runtime.GC()
			runtime.Gosched()
		}
		r := mustDo(t, g, `return state()`)
		if r[0].int() != hits || r[1].int() != items {
			t.Errorf("%s: __gc %v times, weak entries %v (want %d, %d)", name, r[0], r[1], hits, items)
		}
	}
	func() {
		f := mustDo(t, g, `return make()`)
		check("while held only by Go", 0, 1)
		g.Set("F", f[0])
		runtime.KeepAlive(f)
	}()
	check("while held by Lua", 0, 1)
	if r := mustDo(t, g, `return F.write ~= nil`); !r[0].Truthy() {
		t.Errorf("restored userdata unusable: %v", r)
	}
	mustDo(t, g, `F = nil`)
	check("after Lua release", 1, 0)
	func() {
		f := mustDo(t, g, `return make()`)
		check("while 2nd held only by Go", 1, 1)
		runtime.KeepAlive(f)
	}()
	check("after Go release", 2, 0)
	if r := mustDo(t, g, `return closedOK`); !r[0].Truthy() {
		t.Error("file already closed in __gc")
	}
	func() {
		f := mustDo(t, g, `return make()`)
		check("while 3rd held only by Go", 2, 1)
		g.Close()
		runtime.KeepAlive(f)
	}()
	if r := g.Get("hits"); r.int() != 3 {
		t.Errorf("__gc ran %v times after Close", r)
	}
}

func collectTwice() {
	for range 3 {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
}

func resurrect(t *testing.T, revive bool) {
	g := New()
	g.DoString(`W = setmetatable({}, {__mode="v"}) n=0
	K = setmetatable({}, {__gc=function(o) n=n+1 K = o end})`)
	v := g.Get("K")
	if revive {
		g.DoString(`K=nil collectgarbage()`)
		runtime.KeepAlive(v.p)
		v = Nil
		collectTwice()
		g.DoString(`collectgarbage()`)
		collectTwice()
		g.DoString(`collectgarbage()`)
		if g.Get("n").String() != "1" {
			t.Fatalf("__gc ran %v times", g.Get("n"))
		}
	}
	v = g.Get("K")
	g.DoString(`K.inner = setmetatable({}, {__gc=function() INNER=true end}) W[1]=K K=nil collectgarbage() collectgarbage()`)
	if g.Get("W").tab().Get(1).IsNil() {
		t.Errorf("Go-held table vanished from weak table")
	}
	if g.Get("INNER").Truthy() {
		t.Errorf("__gc called on object inside Go-held table")
	}
	runtime.KeepAlive(v)
}
func TestHeldPlain(t *testing.T)   { resurrect(t, false) }
func TestHeldRevived(t *testing.T) { resurrect(t, true) }
func TestGoFuncField(t *testing.T) {
	g := New()
	g.DoString(`W = setmetatable({}, {__mode="v"})
	do local up = setmetatable({}, {__gc=function() GONE=true end}) W[1]=up
	cfg = {f = function() return up ~= nil and W[1] ~= nil and not GONE end} end`)
	f, err := GetIn[struct {
		F func() bool `lua:"f"`
	}](g, g.Globals(), "cfg")
	if err != nil {
		t.Fatal(err)
	}
	g.DoString(`cfg=nil collectgarbage() collectgarbage()`)
	if !f.F() {
		t.Errorf("upvalue of Go-held func collected")
	}
}
func TestGoFuncArg(t *testing.T) {
	g := New()
	var cb func() bool
	g.Set("reg", func(f func() bool) { cb = f })
	g.DoString(`W = setmetatable({}, {__mode="v"})
	do local up = setmetatable({}, {__gc=function() GONE=true end}) W[1]=up
	reg(function() return up ~= nil and W[1] ~= nil and not GONE end) end`)
	g.DoString(`local a,b,c,d,e,f,g`)
	g.DoString(`collectgarbage() collectgarbage()`)
	if !cb() {
		t.Errorf("upvalue of Go-held func collected")
	}
}

func TestErrorValue(t *testing.T) {
	g := New()
	_, err := g.DoString(`W = setmetatable({}, {__mode="v"})
	local e = setmetatable({inner=setmetatable({}, {__gc=function() INNER=true end})}, {__tostring=function() return "x" end})
	W[1]=e error(e)`)
	v := err.(*Error).Value
	g.DoString(`local a,b,c,d,e,f`)
	g.DoString(`collectgarbage() collectgarbage()`)
	if g.Get("W").tab().Get(1).IsNil() {
		t.Errorf("Go-held error value vanished from weak table")
	}
	if g.Get("INNER").Truthy() {
		t.Errorf("__gc called on object inside Go-held error value")
	}
	runtime.KeepAlive(v)
}

func big(t *testing.T, g *State, mb int) Value {
	t.Helper()
	v, err := g.ToValue(make([][]float64, 0))
	if err != nil {
		t.Fatal(err)
	}
	tab, _ := v.Table()
	for range mb {
		if err := tab.Append(string(make([]byte, 1<<20))); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func liveHeap() int64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

func TestStaleStackIsDropped(t *testing.T) {
	for _, src := range []string{
		`local t = ... local a, b = t, t return #t`,
		`local function f(n, t) if n == 0 then return #t end return (f(n - 1, t)) end return f(5, ...)`,
		`local function f(n, t) if n == 0 then return #t end return (f(n - 1, t)) end return f(3000, ...)`,
		`return select("#", table.unpack(...))`,
		`error(...)`,
		`local t = ... return coroutine.wrap(function(x) return #x end)(t)`,
		`local t = ... return pcall(error, t)`,
	} {
		g := New()
		f, err := g.Load(src, "=x")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.DoString("return 1"); err != nil {
			t.Fatal(err)
		}
		before := liveHeap()
		func() { _, _ = f.Call(big(t, g, 8)) }()
		for range 8 {
			g.DoString("return 1")
		}
		if d := liveHeap() - before; d > 4<<20 {
			t.Errorf("%s: %d bytes retained after call", src, d)
		}
		runtime.KeepAlive(g)
	}
}

func TestHoldListStaysSmall(t *testing.T) {
	g := New()
	base := liveHeap()
	for range 200 {
		for range 1000 {
			g.NewTable()
		}
		if d := liveHeap() - base; d > 2<<20 {
			t.Fatalf("%d bytes retained across empty table batches", d)
		}
	}
	h := g.ext().gc.given
	h.mu.Lock()
	n := len(h.refs)
	h.mu.Unlock()
	if n > 10000 {
		t.Errorf("%d entries remained in hold list", n)
	}
	runtime.KeepAlive(g)
}

func TestStaleCoroutineStackIsDropped(t *testing.T) {
	g := New()
	res, err := g.DoString(`return function(x)
		local keep = {7}
		local function len(t) local a, b = t, t return #a + #b end
		while true do
			local n = len(x)
			x = nil
			x = coroutine.yield(n + keep[1], table.unpack({1, 2, 3}))
		end
	end`)
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(res[0])
	if err != nil {
		t.Fatal(err)
	}
	before := liveHeap()
	for range 3 {
		out, err := co.Resume(big(t, g, 8))
		if err != nil || len(out) != 4 || out[0].int() != 23 || out[3].int() != 3 {
			t.Fatal(out, err)
		}
		if d := liveHeap() - before; d > 4<<20 {
			t.Errorf("%d bytes retained after Resume", d)
		}
	}
	runtime.KeepAlive(g)
}

func TestHoldSweepDuringCheck(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`E, n = setmetatable({}, {__mode = "k"}), 0
		function make() local o = setmetatable({}, {__gc = function() n = n + 1 end}) E[o] = {o} return o end`); err != nil {
		t.Fatal(err)
	}
	type link struct {
		next *link
		_    *link
	}
	var ballast *link
	for range 1 << 18 {
		ballast = &link{next: ballast}
	}
	defer runtime.KeepAlive(ballast)
	stop := make(chan bool)
	done := make(chan bool)
	go func() {
		defer close(done)
		h := g.ext().gc.given
		for {
			select {
			case <-stop:
				return
			default:
				h.mu.Lock()
				h.sweepAfterGC()
				h.mu.Unlock()
				runtime.GC()
			}
		}
	}()
	total := 0
	for range 40 {
		func() {
			for range 100 {
				if _, err := g.Call("make"); err != nil {
					t.Fatal(err)
				}
			}
		}()
		total += 100
		r, err := g.DoString(`collectgarbage() return n`)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := r[0].Int(); int(n) != total {
			t.Errorf("released %d, __gc ran %d times", total, n)
			break
		}
	}
	close(stop)
	<-done
}
