package oboro

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corrupt952/oboro/internal/txtar"
)

func TestConvertUnhashableKey(t *testing.T) {
	g := New()
	defer g.Close()
	for _, src := range []string{"{[{}]=1}", "{[{1}]=1}", "{x={[{}]=1}}"} {
		if v, err := Eval[any](g, src); err == nil || !strings.Contains(err.Error(), "map key") {
			t.Errorf("%s: %v, %v", src, v, err)
		}
	}
	if err := g.SetRef("m", map[any]int{int64(1): 2}); err != nil {
		t.Fatal(err)
	}
	g.Set("f", func(any) {})
	r, err := g.DoString(`
		local function set(v) return (pcall(function() m[{}] = v end)) end
		return m[1], m[{}], set(1), set(nil), (pcall(f, {[{}] = 1})), #m`)
	if err != nil {
		t.Fatal(err)
	}
	if s := joinVals(r); s != "2 nil false false false 1" {
		t.Error(s)
	}
}

func joinVals(vs []Value) string {
	var out []string
	for _, v := range vs {
		out = append(out, v.String())
	}
	return strings.Join(out, " ")
}

func TestCallTooManyArgs(t *testing.T) {
	g := New()
	defer g.Close()
	args := make([]any, maxStackLen)
	if _, err := g.Call("print", args...); err == nil || !strings.Contains(err.Error(), "stack overflow") {
		t.Errorf("Call: %v", err)
	}
	f, err := g.Load("return select('#', ...)", "=f")
	if err != nil {
		t.Fatal(err)
	}
	c, err := g.NewCoroutine(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resume(args...); err == nil || !strings.Contains(err.Error(), "stack overflow") {
		t.Errorf("Resume: %v", err)
	}
	if n, err := Call1[int](g, f, 1, 2); n != 2 || err != nil {
		t.Errorf("after: %d %v", n, err)
	}
	if r, err := c.Resume(1); err != nil || joinVals(r) != "1" {
		t.Errorf("after: %v %v", r, err)
	}
}

func TestConvertDurationRange(t *testing.T) {
	g := New()
	defer g.Close()
	for _, src := range []string{"1e300", "-1e300", "0/0", "1/0", "2^63/1e9"} {
		if d, err := Eval[time.Duration](g, src); err == nil {
			t.Errorf("%s: %v", src, d)
		}
	}
	if d, err := Eval[time.Duration](g, "-1.5"); d != -1500*time.Millisecond || err != nil {
		t.Error(d, err)
	}
}

func TestNilHandles(t *testing.T) {
	g := New()
	defer g.Close()
	if v, err := g.ToValue((*Coroutine)(nil)); err != nil || !v.IsNil() {
		t.Error(v, err)
	}
	if _, err := (Function{}).Call(); err == nil {
		t.Error("zero Function: no error")
	}
	if _, err := (Function{}).CallContext(t.Context()); err == nil {
		t.Error("zero Function: no error")
	}
}

func TestGoFnBadCount(t *testing.T) {
	g := New()
	defer g.Close()
	for _, n := range []int{-1, -2, -7, retProt, retThrow, 3, 1000, math.MaxInt32} {
		g.Set("f", GoFn(func(L *Thread) int { return n }))
		r, err := g.DoString(`
			local a, b = 1, 2
			local co = coroutine.create(function() local x = f(1) return x end)
			return a, (pcall(f, 7)), (coroutine.resume(co)), coroutine.status(co), b`)
		if err != nil || joinVals(r) != "1 false false dead 2" {
			t.Errorf("%d: %v %v", n, r, err)
		}
	}
	g.Set("f", GoFn(func(L *Thread) int { return L.NumArgs() }))
	if r, err := g.DoString("return f(1, 2)"); err != nil || joinVals(r) != "1 2" {
		t.Error(r, err)
	}
}

func TestCloseRearmsLimits(t *testing.T) {
	src := `x = setmetatable({}, {__gc = function() for i = 1, 5000 do end done() end})`
	run := func(name string, wait time.Duration, burn string, opts ...Option) {
		g := New(opts...)
		n := 0
		g.Set("done", func() { n++ })
		if _, err := g.DoString(src); err != nil {
			t.Fatal(err)
		}
		g.DoString(burn)
		time.Sleep(wait)
		if g.Close(); n != 1 {
			t.Errorf("%s: __gc did not finish", name)
		}
	}
	run("steps", 0, "while true do end", WithStepLimit(20000))
	run("timeout", 150*time.Millisecond, "", WithTimeout(100*time.Millisecond))
}

func TestSharedStringsParallelGC(t *testing.T) {
	type conf struct{ Name, Host string }
	src := `
		keep = select(2, pcall(function() return ("x"):rep(1 << 22) end)) 
		for i = 1, 20 do collectgarbage() end
		return cfg.name`
	errs := make([]error, 4)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			g := New(WithMemoryLimit(1 << 20))
			defer g.Close()
			g.SetHook(HookCount, 1000, func(HookInfo) error { return nil })
			err := g.Set("cfg", conf{"n", "h"})
			_, err2 := g.DoString(src)
			if errs[i] = errors.Join(err, err2); g.Get("keep").p != memLimitErr.p {
				errs[i] = errors.Join(errs[i], errors.New("keep is not the shared memory error"))
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func TestGoPanicInGC(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Skip(err)
	}
	old := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = old }()
	g := New()
	g.Set("boom", func() { panic("PANIC-TEXT") })
	src := `setmetatable({}, {__gc = function() boom() end}) collectgarbage() return 1`
	_, err1 := g.DoString(src)
	io.WriteString(w, "|")
	_, err2 := g.DoString(`warn("@on") ` + src)
	g.Close()
	w.Close()
	out, _ := io.ReadAll(r)
	if err := errors.Join(err1, err2, idle(g)); err != nil {
		t.Error(err)
	}
	if off, on, _ := strings.Cut(string(out), "|"); off != "" || !strings.Contains(on, "error in __gc") || !strings.Contains(on, "PANIC-TEXT") {
		t.Errorf("off %q, on %q", off, on)
	}
}

func TestCloseRegress(t *testing.T) {
	ar, err := txtar.ParseFile("testdata/close.txtar")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range ar.Files {
		if strings.HasSuffix(f.Name, ".lua") {
			names = append(names, f.Name)
		}
	}
	if len(names) != 12 {
		t.Fatalf("files: %d", len(names))
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			src, ok, err := txtar.DecodeFile(ar, name)
			if err != nil || !ok {
				t.Fatalf("missing %s: %v", name, err)
			}
			want, ok, err := txtar.DecodeFile(ar, strings.TrimSuffix(name, ".lua")+".want")
			if err != nil || !ok {
				t.Fatalf("missing want for %s: %v", name, err)
			}
			var out bytes.Buffer
			g := New(WithStdout(&out))
			fn, err := g.Load(string(src), "@"+name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := g.Call(fn); err != nil {
				t.Fatal(err)
			}
			g.Flush()
			if out.String() != string(want) {
				t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
			}
		})
	}
}

func TestCloseAbortRestoresState(t *testing.T) {
	const mk = `local function mk(f) local co=coroutine.create(function()
		local a<close> =setmetatable({},{__close=f}) coroutine.yield() end) coroutine.resume(co) return co end
		local function spin() while true do end end `
	for name, src := range map[string]string{
		"close":          mk + `co=mk(spin) coroutine.close(co)`,
		"close in co":    mk + `co=mk(spin) coroutine.wrap(function() pcall(coroutine.close,co) end)()`,
		"close panic":    mk + `co=mk(boom) coroutine.close(co)`,
		"panic in co":    mk + `co=mk(boom) coroutine.wrap(function() coroutine.close(co) end)()`,
		"handler":        mk + `co=mk(print) coroutine.close(co) xpcall(error,spin)`,
		"handler in co":  mk + `co=coroutine.create(function() xpcall(error,spin) end) coroutine.resume(co)`,
		"handler vm":     mk + `co=mk(print) coroutine.close(co) xpcall(function() local x x.y=1 end,spin)`,
		"handler vm co":  mk + `co=coroutine.create(function() xpcall(function() local x x.y=1 end,spin) end) coroutine.resume(co)`,
		"close vm error": mk + `co=mk(function() xpcall(function() local x x.y=1 end,spin) end) coroutine.wrap(function() coroutine.close(co) end)()`,
		"handler, panic": mk + `co=coroutine.create(function() xpcall(error,boom) end) coroutine.resume(co)`,
	} {
		t.Run(name, func(t *testing.T) {
			g := New(WithStepLimit(20000), WithStdout(&bytes.Buffer{}))
			g.globals.setStr(g.main, g.intern("boom"), mkGoFn("boom", func(*Thread) int { panic("boom") }))
			L := g.main
			ngo, status := L.nGo, L.status
			if _, err := g.DoString(src); err == nil {
				t.Fatal("no error")
			}
			if g.cur != L || L.nGo != ngo || L.status != status || L.parent != nil {
				t.Errorf("cur=main:%v nGo %d->%d status %d->%d", g.cur == L, ngo, L.nGo, status, L.status)
			}
			if co := g.Get("co").thr(); co.status != tsDead || co.parent != nil {
				t.Errorf("co status=%d parent=%v", co.status, co.parent != nil)
			}
			r, err := g.DoString(`return coroutine.wrap(function() return pcall(error,"alive") end)()`)
			if err != nil || len(r) != 2 || r[1].str() != "alive" {
				t.Errorf("after: %v %v", r, err)
			}
		})
	}
}

func TestDepthAfterYield(t *testing.T) {
	_, err := New().DoString(`
		local function depth()
			local n, e = 0
			local function f() n = n + 1 local ok, m = pcall(f) if not ok then e = m end return ok end
			f()
			assert(tostring(e):find("C stack overflow", 1, true))
			return n
		end
		local mt = {__index = function(t, k) if k == 0 then coroutine.yield() return 0 end return t[k - 1] end}
		local ways = {
			function(k) local function nest(i) if i == 0 then coroutine.yield() else pcall(nest, i - 1) end end nest(k) end,
			function(k) local function nest(i) if i == 0 then coroutine.yield() error("x") end pcall(nest, i - 1) error("y") end pcall(nest, k) end,
			function(k) local x = setmetatable({}, mt)[k] end,
			function(k) for i = 1, k do local c <close> = setmetatable({}, {__close = function() coroutine.yield() end}) end end,
		}
		for i, way in ipairs(ways) do
			local base
			for _, k in ipairs{0, 1, 10, 100, 180} do
				local co = coroutine.wrap(function() way(k) return depth() end)
				local n repeat n = co() until n
				base = base or n
				assert(n == base, i .. " " .. k .. ": " .. n .. " ~= " .. base)
			end
		end`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestDepthAfterLimit(t *testing.T) {
	const probe = `
		local n = 0
		local function f() n = n + 1 return pcall(f) end f()
		local function g() return 1 + g() end
		return n .. select(2, pcall(g))`
	ask := func(g *State) string {
		r, err := g.DoString(probe)
		if err != nil {
			return err.Error()
		}
		s, _ := As[string](r[0])
		return s
	}
	open := func() *State {
		g := New(WithStepLimit(3000000))
		if err := g.Set("boom", func() { panic("boom") }); err != nil {
			t.Fatal(err)
		}
		return g
	}
	want := ask(open())
	for _, body := range []string{"while true do end", "boom()"} {
		for _, src := range []string{
			`xpcall(function() error("x") end, function() BODY end)`,
			`xpcall(function() error("x") end, function() xpcall(error, function() BODY end) end)`,
			`load(function() BODY end)`,
			`load(function() load(function() BODY end) end)`,
			`xpcall(load, function(m) return m end, function() BODY end)`,
			`xpcall(load, function() BODY end, function() error("x") end)`,
			`pcall(pcall, pcall, function() BODY end)`,
			`local x = setmetatable({}, {__index = function() BODY end}).x`,
			`local c <close> = setmetatable({}, {__close = function() BODY end})`,
			`local c = coroutine.create(function() local c <close> = setmetatable({}, {__close = function() BODY end}) coroutine.yield() end) coroutine.resume(c) coroutine.close(c)`,
			`coroutine.wrap(function() load(function() BODY end) end)()`,
			`coroutine.wrap(function() xpcall(error, function() BODY end) end)()`,
			`load(function() coroutine.wrap(function() pcall(function() BODY end) end)() end)`,
			`table.sort({3, 2, 1}, function() BODY end)`,
			`string.gsub("x", "x", function() pcall(function() BODY end) end)`,
		} {
			src = strings.Replace(src, "BODY", body, 1)
			g := open()
			L := g.cur
			ngo, dst := L.nGo, L.frames[0].dst
			reps := 3
			if testing.Short() {
				reps = 1
			}
			for i := 0; i < reps; i++ {
				g.DoString(src)
				if L.nC != 0 || L.nGo != ngo || L.frames[0].tail || L.frames[0].dst != dst || g.cur != L || len(L.frames) != 1 {
					t.Fatalf("%s: nC=%d nGo=%d tail=%v dst=%d frames=%d", src, L.nC, L.nGo, L.frames[0].tail, L.frames[0].dst, len(L.frames))
				}
			}
			if got := ask(g); got != want {
				t.Errorf("%s: fresh state %q, reused state %q", src, want, got)
			}
		}
	}
}

func TestIteratorNameHijack(t *testing.T) {
	const src = `local o={} for k,v in it, {7,8}, 0 do o[#o+1]=tostring(k)..'='..tostring(v) end return table.concat(o,' ')`
	for _, name := range []string{"next", "ipairs_iter", "other"} {
		g := New()
		n := 0
		f, err := g.NewFunction(name, func(a, b any) (any, any) {
			if n++; n > 2 {
				return nil, nil
			}
			return n * 100, "mine"
		})
		if err != nil {
			t.Fatal(err)
		}
		g.Set("it", f)
		r, err := g.DoString(src)
		if err != nil || r[0].str() != "100=mine 200=mine" || n != 3 {
			t.Errorf("%s: %v %v calls=%d", name, r, err, n)
		}
	}
}

func TestWarnNameHijack(t *testing.T) {
	g := New()
	w := g.ext().warn
	g.main.setGlobal("warn", mkGoFn("warn", func(*Thread) int { return 0 }, mkBool(true)))
	if g.ext().warn != w || !w.ups[0].falsy() {
		t.Error("built-in warn changed")
	}
}

func TestPowLastDigit(t *testing.T) {
	r, err := New().DoString(`
		local want = {
			{1e15, 3, "9.9999999999999993e+44"}, {0.5, 3, "0.125"}, {4294967296, -7, "3.7092061506874214e-68"},
			{10, 45, "9.9999999999999993e+44"}, {7, -3.5, "0.001101937239093957"}, {-2.5, 7, "-610.3515625"},
		}
		for _, w in ipairs(want) do
			local a, b = w[1], w[2]
			local folded = load(("return (%.17g) ^ (%.17g)"):format(a, b))()
			for _, v in ipairs{a ^ b, folded} do
				local s = ("%.17g"):format(v)
				if s ~= w[3] then return s .. " ~= " .. w[3] end
			end
		end
		return "ok"`)
	if err != nil || r[0].str() != "ok" {
		t.Fatal(r, err)
	}
}

func TestInterrupt(t *testing.T) {
	for _, loop := range []string{"while true do end", "::a:: goto a", "for i=1,math.huge do end",
		"local function f() return f() end f()", "coroutine.wrap(function() while true do end end)()"} {
		g := New()
		tm := time.AfterFunc(20*time.Millisecond, func() { g.Interrupt("interrupted!") })
		end := time.AfterFunc(10*time.Second, func() { panic("did not stop: " + loop) })
		r, err := g.DoString("local ok, e = pcall(function() " + loop + " end) return e, 42")
		end.Stop()
		tm.Stop()
		if err != nil || len(r) != 2 || !strings.HasSuffix(r[0].str(), "interrupted!") {
			t.Errorf("%s: %v %v", loop, r, err)
		}
	}
	g := New()
	g.Interrupt("x")
	g.Interrupt("")
	if _, err := g.DoString("for i = 1, 3000000 do end"); err != nil {
		t.Error("cleared interrupt still fired:", err)
	}
}

func TestYieldErrorPosition(t *testing.T) {
	r, err := New().DoString(`
		local _, a = coroutine.wrap(function() return pcall(table.sort,{3,2,1},function(a,b) coroutine.yield() end) end)()
		local _, b = pcall(coroutine.yield)
		return a, b`)
	if err != nil || r[0].str() != "attempt to yield across a C-call boundary" || r[1].str() != "attempt to yield from outside a coroutine" {
		t.Fatal(r, err)
	}
}

func TestCollectSmallObjects(t *testing.T) {
	if _, err := New().DoString(`local keep={}
		for i=1,300 do
			keep[#keep+1]=function() return i end
			keep[#keep+1]=function() end
			keep[#keep+1]=coroutine.create(print)
			keep[#keep+1]={}
			keep[#keep+1]="s"..i
		end
		keep[#keep+1]=io.stdout
		setmetatable({},{__gc=function() end})
		collectgarbage() collectgarbage()`); err != nil {
		t.Fatal(err)
	}
}

func TestShrinkStack(t *testing.T) {
	g := New()
	r, err := g.DoString(`
		local function deep(n) if n == 0 then return 0 end return 1 + deep(n - 1) end
		local a, b = 1, {}
		local function add(n) a = a + n; b[#b + 1] = a; return a end
		assert(deep(50000) == 50000)
		collectgarbage()
		assert(add(1) == 2 and a == 2)
		a = 10
		assert(add(1) == 11 and #b == 2)

		local function shrink(...) deep(50000); collectgarbage(); return ... end
		local x, y, z = shrink(1, nil, 3)
		assert(x == 1 and y == nil and z == 3)
		assert(select('#', shrink(table.unpack({}, 1, 200))) == 200)
		local ok, e = pcall(function() local v <close> = setmetatable({}, {__close = function() shrink(); a = a + 1 end})
			shrink(); error("x" .. add(1), 0) end)
		assert(not ok and e == "x12" and a == 13)
		local ok, e = xpcall(function() shrink(); local n; n.x = 1 end, function(m) shrink(); return "H" .. #m end)
		assert(not ok and e:sub(1, 1) == "H")
		assert(("abc"):gsub(".", function(c) return shrink(c:upper()) end) == "ABC")
		local s = {3, 1, 2}
		table.sort(s, function(p, q) return shrink(p < q) end)
		assert(table.concat(s) == "123")
		local mt = setmetatable({}, {__add = function(p, q) return shrink(q) end, __index = function(_, k) return shrink(k) end})
		assert(mt + 5 == 5 and mt.k == "k" and mt.k .. mt.j == "kj")
		for i in function(_, i) i = (i or 0) + 1; if i < 4 then return shrink(i) end end do add(i) end
		assert(a == 19)

		local function loop() assert(pcall(loop)) end
		xpcall(loop, loop)
		collectgarbage()
		assert(deep(1000) == 1000 and add(1) == 20)

		local get
		local co = coroutine.wrap(function(p)
			local u = p
			get = function(d) u = u + d; return u end
			deep(50000)
			while true do p = coroutine.yield(u, p); u = u + 1; assert(select(2, pcall(deep, 100)) == 100) end
		end)
		assert(co(5) == 5)
		collectgarbage()
		assert(get(2) == 7)
		local u, p = co("p")
		assert(u == 8 and p == "p" and get(0) == 8)

		local function nest(n)
			if n > 0 then return (nest(n - 1)) end
			return coroutine.wrap(function() deep(50000); coroutine.yield(1); collectgarbage(); return add(1) end)
		end
		local w = nest(3000)
		w()
		assert(w() == 21)
		return a, get`)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := r[0].Int(); n != 21 {
		t.Errorf("a = %v", r[0])
	}
	if _, err := g.DoString("collectgarbage()"); err != nil {
		t.Fatal(err)
	}
	if L := g.main; len(L.stack) >= bigStack || cap(L.frames) >= bigStack {
		t.Errorf("did not shrink: stack=%d frames=%d", len(L.stack), cap(L.frames))
	}
	if n := len(g.ext().gc.big); n != 0 {
		t.Errorf("%d big stack entries remaining", n)
	}
}

func TestCollectFreshCoroutine(t *testing.T) {
	_, err := New().DoString(`
		setmetatable({}, {__gc = function() end})
		local weak = setmetatable({function() return 1 end}, {__mode = "v"})
		local co = coroutine.create(weak[1])
		collectgarbage()
		assert(weak[1])
		assert(select(2, coroutine.resume(co)) == 1)`)
	if err != nil {
		t.Error(err)
	}
}
