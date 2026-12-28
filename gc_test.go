package oboro

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestStepLimitExcludesGC(t *testing.T) {
	g := New(WithStepLimit(5000))
	defer g.Close()
	if _, err := g.DoString(`n, mt = 0, {__gc = function() for i = 1, 100 do n = n + 1 end end}
		function make() setmetatable({}, mt) local s = ("x"):rep(1 << 14) .. n end`); err != nil {
		t.Fatal(err)
	}
	for i := range 20000 {
		if _, err := g.Call("make"); err != nil {
			t.Fatal(i, err)
		}
	}
	if n, _ := g.Get("n").Int(); n < 100000 || n%100 != 0 {
		t.Error("__gc total", n)
	}
}

func TestEndlessGCStops(t *testing.T) {
	const src = `for i = 1, 50 do setmetatable({}, {__gc = function() n = (n or 0) + 1 while true do BODY end end}) end
		collectgarbage() local i = 0 while true do i = i + 1 end`
	for _, body := range []string{"", `("x"):rep(100):find(("x*"):rep(20) .. "y")`} {
		src := strings.Replace(src, "BODY", body, 1)
		run := func(name string, limit time.Duration, want error, opts ...Option) *State {
			g := New(opts...)
			begin := time.Now()
			_, err := g.DoString(src)
			if !errors.Is(err, want) {
				t.Errorf("%s: %v", name, err)
			}
			if d := time.Since(begin); d > limit {
				t.Errorf("%s: took %v", name, d)
			}
			begin = time.Now()
			g.Close()
			if d := time.Since(begin); d > limit {
				t.Errorf("%s: Close took %v", name, d)
			}
			return g
		}
		run("steps", 5*time.Second, ErrStepLimit, WithStepLimit(1_000_000))
		run("timeout", 5*time.Second, context.DeadlineExceeded, WithTimeout(50*time.Millisecond))
	}
	g := New()
	timer := time.AfterFunc(50*time.Millisecond, func() { g.Interrupt("stopped") })
	defer timer.Stop()
	_, err := g.DoString(`setmetatable({}, {__gc = function() while true do end end}) collectgarbage() while true do end`)
	if err == nil || !strings.HasSuffix(err.Error(), "stopped") {
		t.Error("interrupt", err)
	}
}

func TestStopDuringGC(t *testing.T) {
	g := New()
	type count struct {
		armed       bool
		begun, done int
	}
	var objs []count
	g.Set("made", func() int { objs = append(objs, count{}); return len(objs) - 1 })
	g.Set("armed", func(id int) { objs[id].armed = true })
	g.Set("begun", func(id int) { objs[id].begun++ })
	g.Set("done", func(id int) { objs[id].done++ })
	if _, err := g.DoString(`mt = {__gc = function(o) begun(o.id) for i = 1, 50 do end done(o.id) end}
		function spin() while true do
			local o = setmetatable({id = made()}, mt) armed(o.id) o.s = {("x"):rep(8192)}
		end end`); err != nil {
		t.Fatal(err)
	}
	check := func(when string, closed bool) (called int) {
		t.Helper()
		for id, o := range objs {
			if o.begun > 1 || o.begun != o.done || closed && o.armed && o.done != 1 {
				t.Fatalf("%s: object %d __gc begun %d, done %d (metatable %v)", when, id, o.begun, o.done, o.armed)
			}
			called += o.done
		}
		return called
	}
	for i := range 300 {
		wait := time.Duration(i%30) * 200 * time.Microsecond
		if i%2 == 0 {
			timer := time.AfterFunc(wait, func() { g.Interrupt("stopped") })
			if _, err := g.Call("spin"); err == nil || !strings.HasSuffix(err.Error(), "stopped") {
				t.Fatal(err)
			}
			timer.Stop()
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			if _, err := g.CallContext(ctx, "spin"); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			cancel()
		}
		if i%10 == 9 {
			check(fmt.Sprintf("iter %d", i+1), false)
		}
	}
	if check("before Close", false) == 0 {
		t.Error("auto GC never invoked __gc")
	}
	g.Close()
	check("after Close", true)
}

func TestLostDuringClose(t *testing.T) {
	g := New()
	var log string
	g.Set("note", func(s string) { log += s })
	g.Set("gogc", func() { runtime.GC(); runtime.GC(); time.Sleep(5 * time.Millisecond) })
	r, err := g.DoString(`
local function mk(n, f) return setmetatable({}, {__gc = function() note(n) if f then gogc() end end}) end
local a, b = mk("a"), mk("b")
C = mk("c", true)
return a, b`)
	if err != nil {
		t.Fatal(err)
	}
	mustDo(t, g, `collectgarbage()`)
	if log != "" {
		t.Fatal(log)
	}
	runtime.KeepAlive(r)
	clear(r)
	r = nil //nolint:ineffassign // drop reference before GC
	g.Close()
	if log != "cba" {
		t.Errorf("call order %q, want \"cba\"", log)
	}
}

func TestCloseRightAfterGC(t *testing.T) {
	bad := 0
	for range 300 {
		g := New()
		n := 0
		g.Set("note", func() { n++ })
		r, _ := g.DoString(`local r = {} for i = 1, 20 do r[i] = setmetatable({}, {__gc = note}) end return table.unpack(r)`)
		mustDo(t, g, `collectgarbage()`)
		runtime.KeepAlive(r)
		clear(r)
		r = nil //nolint:ineffassign // drop reference before GC
		runtime.GC()
		g.Close()
		if n != 20 {
			bad++
		}
	}
	if bad > 0 {
		t.Errorf("__gc missed in %d of 300 runs", bad)
	}
}

func TestEveryFinalizerOnce(t *testing.T) {
	for seed := range 40 {
		g := New()
		count := map[int64]int{}
		g.Set("note", func(i int64) { count[i]++ })
		g.Set("gogc", func() { runtime.GC() })
		held := []Value{}
		g.Set("keep", func(v Value) { held = append(held, v) })
		g.Set("drop", func() { held = held[:len(held)/2]; runtime.GC() })
		g.Set("seed", seed)
		if _, err := g.DoString(`
			math.randomseed(seed)
			local r, live, id = math.random, {}, 0
			local mt = {__gc = function(o) note(o.id) if o.other then setmetatable(o.other, getmetatable(o.other)) end end}
			for i = 1, 400 do
				local k = r(10)
				if k <= 6 then
					id = id + 1
					local o = setmetatable({id = id, other = live[r(20)]}, mt)
					if r(3) == 1 then o.me = o end
					if r(3) == 1 then keep(o) end
					if r(2) == 1 then live[r(20)] = o end
				elseif k == 7 then live[r(20)] = nil
				elseif k == 8 then drop()
				elseif k == 9 and r(4) == 1 then collectgarbage()
				elseif r(4) == 1 then gogc() end
			end
			N = id live = nil`); err != nil {
			t.Fatal(err)
		}
		n, _ := g.Get("N").Int()
		held = nil
		start := time.Now()
		g.Close()
		if d := time.Since(start); d > 500*time.Millisecond {
			t.Errorf("seed %d: Close took %v", seed, d)
		}
		for i := int64(1); i <= n; i++ {
			if count[i] != 1 {
				t.Errorf("seed %d: object %d __gc ran %d times", seed, i, count[i])
				break
			}
		}
	}
}

func TestReachThroughEveryPath(t *testing.T) {
	type rec struct {
		A, B, C, D any
	}
	type item struct{ N int }
	for name, src := range map[string]string{
		"shaped table value":              `rec.a = o`,
		"shaped table value (weak value)": `rec.a = {o} keep = rec.a setmetatable(rec, {__mode = "v"})`,
		"shaped table value (weak key)":   `rec.a = o setmetatable(rec, {__mode = "k"})`,
		"shaped table metatable":          `setmetatable(rec, {o})`,
		"array":                           `x = {o}`,
		"table key":                       `x = {[o] = 1}`,
		"hash value":                      `x = {a = {b = o}}`,
		"weak-key table value":            `x = setmetatable({a = o}, {__mode = "k"})`,
		"live key value":                  `k = {} x = setmetatable({[k] = o}, {__mode = "k"})`,
		"ephemeron chain":                 `k = {} local a, b = {}, {} x = setmetatable({[b] = o, [a] = b, [k] = a}, {__mode = "k"})`,
		"weak-value table key":            `v = {} x = setmetatable({[o] = v}, {__mode = "v"})`,
		"metatable":                       `x = setmetatable({}, {o})`,
		"string metatable":                `getmetatable("").o = o`,
		"userdata metatable":              `debug.getmetatable(ud).o = o`,
		"per-userdata metatable":          `x = ud2 debug.setmetatable(ud2, {o}) ud2 = nil`,
		"file metatable":                  `getmetatable(io.stdout).o = o`,
		"upvalue":                         `x = function() return o end`,
		"Go closure value":                `x = coroutine.wrap(function() local p = o coroutine.yield() return p end) x()`,
		"active gmatch":                   `x = ("a"):gmatch("a") y = {x, o}`,
		"coroutine local":                 `x = coroutine.create(function(p) coroutine.yield() return p end) coroutine.resume(x, o)`,
		"unstarted coroutine":             `x = coroutine.create(function() return o end)`,
		"error value":                     `x = coroutine.create(function() error(o) end) coroutine.resume(x)`,
		"coroutine hook":                  `x = coroutine.create(function() end) debug.sethook(x, function() return o end, "c")`,
		"hook":                            `debug.sethook(function() return o end, "", 1 << 30)`,
		"registry":                        `debug.getregistry().o = o`,
	} {
		g := New()
		count := 0
		g.Set("gone", func() { count++ })
		g.Set("rec", rec{"a", "b", "c", "d"})
		if r, _ := g.Get("rec").Table(); !r.isShaped() {
			t.Fatal("rec is not a shaped table")
		}
		if err := RegisterType[item](g); err != nil {
			t.Fatal(err)
		}
		g.Set("ud", &item{1})
		g.Set("ud2", &item{2})
		if _, err := g.DoString(`w = setmetatable({}, {__mode = "v"})
			do local o = setmetatable({}, {__gc = gone}) w[1] = o ` + src + ` end`); err != nil {
			t.Fatal(name, err)
		}
		look := func(when string, calls int, there bool) {
			t.Helper()
			for range 3 {
				if _, err := g.DoString("collectgarbage()"); err != nil {
					t.Fatal(name, err)
				}
			}
			if r, err := g.DoString("return w[1] ~= nil"); err != nil || count != calls || r[0].Truthy() != there {
				t.Errorf("%s: %s: __gc %d times, in weak table %v %v", name, when, count, r, err)
			}
		}
		look("while reachable", 0, true)
		if _, err := g.DoString(`debug.sethook() getmetatable("").o = nil debug.getmetatable(ud).o = nil debug.getmetatable(io.stdout).o = nil
			debug.getregistry().o = nil x, y, rec, keep, k, v = nil`); err != nil {
			t.Fatal(name, err)
		}
		look("after release", 1, false)
		g.Close()
		if count != 1 {
			t.Errorf("%s: after Close %d times", name, count)
		}
	}
}

func TestAutoGCShortCalls(t *testing.T) {
	for name, opt := range map[string][]Option{"unlimited": nil, "step limit": {WithStepLimit(300)}} {
		g := New(opt...)
		if _, err := g.DoString(`n, W, mt = 0, setmetatable({}, {__mode = "k"}), {__gc = function() n = n + 1 end}
			function make() local o = setmetatable({}, mt) W[o] = ("x"):rep(1 << 14) .. n end`); err != nil {
			t.Fatal(err)
		}
		const N = 30000
		runtime.GC()
		for range N {
			if _, err := g.Call("make"); err != nil {
				t.Fatal(name, err)
			}
		}
		r, err := g.DoString(`local c = 0 for i, w in pairs{n} do c = w end return c`)
		if err != nil {
			t.Fatal(name, err)
		}
		if n, _ := r[0].Int(); n < N/4 {
			t.Errorf("%s: only %d of %d finalized", name, n, N)
		}
		g.Close()
	}
}

func TestCountFollowsHeap(t *testing.T) {
	g := New()
	count := func() int64 {
		r, err := g.DoString(`collectgarbage() return collectgarbage("count") * 1024 // 1 | 0`)
		if err != nil {
			t.Fatal(err)
		}
		return r[0].int()
	}
	heap := func() int64 {
		runtime.GC()
		runtime.GC()
		h, _ := heapInUse()
		return int64(h)
	}
	count()
	base := count()
	for _, src := range []string{
		"x = {} for i = 1, 50000 do x[i] = {i, a = i} end",
		"x = {} for i = 1, 50000 do x[i] = 's' .. i end",
		"x = {} for i = 1, 50000 do x[i] = function() return i end end",
		"x = {} for i = 1, 300 do x[i] = coroutine.wrap(function() coroutine.yield() end) x[i]() end",
		"x = string.rep('x', 5000000)",
		"x = {} for i = 1, 200000 do x[i] = i end",
		"x = setmetatable({}, {__mode = 'kv'}) x[string.rep('a', 5000000)] = 1 x[1] = string.rep('b', 5000000)",
		"x = {} for i = 1, 50000 do x['k' .. i] = i + 0.5 end",
	} {
		if _, err := g.DoString(src); err != nil {
			t.Fatal(err)
		}
		c, h := count(), heap()
		if d := c - h; d > 2*useSlack || d < -2*useSlack {
			t.Errorf("%s: count %d, heap %d", src, c, h)
		}
		if _, err := g.DoString("x = nil"); err != nil {
			t.Fatal(err)
		}
		if c := count(); c-base > 4096 || c-base < -4096 {
			t.Errorf("%s: after clear %d, base %d", src, c, base)
		}
	}
}

func TestCountDropsReleasedByGo(t *testing.T) {
	g := New()
	count := func() int64 {
		r, err := g.DoString(`collectgarbage() return collectgarbage("count") * 1024 // 1 | 0`)
		if err != nil {
			t.Fatal(err)
		}
		return r[0].int()
	}
	count()
	base := count()
	r, err := g.DoString(`local t = {} for i = 1, 100000 do t[i] = {i} end return t`)
	if err != nil {
		t.Fatal(err)
	}
	if c := count(); c-base < 5e6 {
		t.Errorf("Go-held table not counted: %d", c-base)
	}
	runtime.KeepAlive(r)
	r = nil //nolint:ineffassign // drop reference before GC
	if c := count(); c-base > 2*useSlack {
		t.Errorf("released table still counted: %d", c-base)
	}
}

var noise []byte

func TestCountRightAfterCollect(t *testing.T) {
	g := New()
	k := 0
	g.SetHook(HookCount, 1, func(HookInfo) error {
		k++
		noise = make([]byte, k*37%5000)
		return nil
	})
	mustDo(t, g, `
collectgarbage() collectgarbage()
local lo, hi = math.huge, 0
for i = 1, 30 do
  collectgarbage()
  local m = collectgarbage("count")
  lo, hi = math.min(lo, m), math.max(hi, m)
end
assert(hi - lo < 1, hi - lo)`)
	g.RemoveHook()
	mustDo(t, g, `
local function f(skip) if not skip then collectgarbage() end return collectgarbage("count") end
local m = f()
local a = {} for i = 1, 4000 do a[i] = {} end
assert(f(true) > m + 200)
collectgarbage() local b = ("x"):rep(100000) local n = collectgarbage("count")
collectgarbage() assert(n > collectgarbage("count") - 1 + 0 * #b)`)
}

func TestStaleGoFrameIsNotRoot(t *testing.T) {
	g := New()
	defer g.Close()
	n := 0
	g.Set("hit", func() { n++ })
	func() {
		var x Value
		g.Set("reg", func(L *Thread) int { x = L.Arg(2); return 0 })
		if _, err := g.DoString(`G = {setmetatable({}, {__gc = function() hit() end})}
		local o = G[1] reg(1, o)`); err != nil {
			t.Fatal(err)
		}
		runtime.KeepAlive(x.p)
	}()
	for range 6 {
		if _, err := g.DoString(`reg = nil G = nil
		local function collect() collectgarbage() end collect()`); err != nil {
			t.Fatal(err)
		}
		collectTwice()
	}
	if n != 1 {
		t.Errorf("released object __gc ran %d times", n)
	}
}

func TestLiveSizeMatchesHeap(t *testing.T) {
	const big = `local t = {} for i = 1, 100000 do t[i] = i end `
	for name, src := range map[string]string{
		"array":                     big + `x = t`,
		"hash":                      `x = {} for i = 1, 50000 do x["key" .. i] = i end`,
		"long string":               `x = ("a"):rep(5000000) y = x z = {x, x, x}`,
		"small tables":              `x = {} for i = 1, 20000 do x[i] = {i, a = i} end`,
		"closure upvalue":           big + `x = function() return t end`,
		"many closures":             `x = {} for i = 1, 30000 do local a, b, c, d = i, i, i, i x[i] = function() return a, b, c, d end end`,
		"in metatable":              big + `x = setmetatable({}, {__index = t})`,
		"in string metatable":       big + `getmetatable("").extra = t`,
		"in table key":              big + `x = {[t] = true}`,
		"suspended coroutine local": `x = coroutine.create(function() ` + big + `coroutine.yield() return t end) coroutine.resume(x)`,
		"many coroutines":           `x = {} for i = 1, 3000 do x[i] = coroutine.create(function() coroutine.yield() end) coroutine.resume(x[i]) end`,
		"deep coroutine":            `x = coroutine.create(function() local function f(n) if n == 0 then coroutine.yield() else f(n - 1) return 1 end end f(100000) end) coroutine.resume(x)`,
		"dead coroutine error":      `x = coroutine.create(function() ` + big + `error(t) end) coroutine.resume(x)`,
		"hook":                      big + `debug.sethook(function() return t end, "", 1 << 30)`,
		"loaded chunk":              `x = load("return function() local x = 1 " .. ("x = x * 3 + 5 "):rep(50000) .. " end")`,
		"nested function constants": `local s = {} for i = 1, 20000 do s[i] = ("x = 'constant%d'"):format(i) end x = load("return function() return function() " .. table.concat(s, " ") .. " end end")`,
	} {
		g := New()
		heap := func() int64 {
			runtime.GC()
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			return int64(m.HeapAlloc)
		}
		h0, l0 := heap(), g.liveSize()
		if _, err := g.DoString(src); err != nil {
			t.Fatal(name, err)
		}
		if _, err := g.DoString("collectgarbage()"); err != nil {
			t.Fatal(name, err)
		}
		live, real := g.liveSize()-l0, heap()-h0
		if r := float64(live) / float64(real); real < 500000 || r < 0.45 || r > 2 {
			t.Errorf("%s: estimated %d, actual %d, ratio %.2f", name, live, real, r)
		}
		runtime.KeepAlive(g)
		g.Close()
	}
}
