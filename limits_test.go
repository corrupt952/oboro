package oboro

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc64"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strings"
	"testing"
	"time"
)

var workEscape = []struct{ init, body string }{
	{``, `string.find(("a"):rep(400000), "().-%1")`},
	{``, `string.find(("a"):rep(3000000), "a*b")`},
	{`local s = ("a"):rep(1000000).."c"`, `s:find("%f[b]")`},
	{`local p = "["..("a"):rep(1000000).."]"`, `("x"):find(p)`},
	{`local p = ("a"):rep(1000000)`, `("x"):find(p); ("x"):match(p)`},
	{`local r = ("a"):rep(1000000)`, `("x"):gsub("x", r)`},
	{`local t = {} for i = 1, 300000 do t[i] = i end`, `table.sort(t)`},
	{`local t = {} for i = 1, 300000 do t[i] = 0.5 end`, `table.sort(t)`},
	{`local t = {} for i = 1, 300000 do t[i] = "k" end`, `table.sort(t)`},
	{`local t = setmetatable({}, {__len = function() return 1 << 22 end})`, `pcall(table.sort, t)`},
	{`local f = ("b"):rep(1000000)`, `string.packsize(f)`},
	{`local f = (" "):rep(1000000)`, `string.pack(f)`},
	{`local f = (" "):rep(1000000)`, `string.unpack(f, "")`},
	{`local f = ("%%"):rep(1000000)`, `string.format(f)`},
	{`local s = ("a"):rep(5000000)`, `string.format("%.3s", s)`},
	{`local t = {} for i = 1, 200000 do t["k"..i] = i end for i = 1, 200000 do t["k"..i] = nil end`, `for k in next, t do end`},
	{`local t = {} for i = 1, 200000 do t["k"..i] = i end for i = 1, 200000 do t["k"..i] = nil end`, `next(t)`},
	{`local s = ("a"):rep(5000000) local a, b, t = s.."b", s.."b", {} t[a] = 1`, `local x = t[b]`},
	{`local s = ("a"):rep(5000000) local a, b, t = s.."b", s.."b", {} t[a] = 1`, `t[b] = 2`},
	{`local s = ("a"):rep(5000000) local a, b, t = s.."b", s.."b", {} t[a] = 1`, `rawget(t, b) rawequal(a, b)`},
	{`local s = "\xc3"..("\x80"):rep(5000000) local f = utf8.codes("a")`, `f(s, 1)`},
	{`local s = ("a"):rep(5000000)`, `tonumber(s, 36)`},
	{`local s = (" "):rep(5000000)`, `tonumber(s, 10)`},
	{`local s = ("x = 1 "):rep(100000)`, `load(s)`},
	{`local s = ("a"):rep(5000000)`, `load("x x", s)`},
	{`local s = ("a"):rep(5000000) local t = setmetatable({}, {__name = s})`, `pcall(function() return t + 1 end)`},
	{`local s = ("a"):rep(5000000)`, `pcall(error, s) debug.traceback(s)`},
	{`local f = load("local x = ... if x then goto e end "..("x = x + 1 "):rep(100000).." ::e:: local y; y.z = 1")`, `pcall(f, 1)`},
	{`local s = ("a"):rep(300000)`, `package.searchpath(s, "?;?;?;?")`},
	{`local f = print for i = 1, 100000 do f = setmetatable({}, {__call = f}) end f = setmetatable({}, {__call = f}) local g = select`, `pcall(f)`},
	{`t = {} for i = 1, 200000 do t[i] = {} end`, `collectgarbage()`},
	{`t = {} for i = 1, 200000 do t[i] = {} end`, `collectgarbage("step")`},
}

func TestStepsCountWork(t *testing.T) {
	for _, c := range workEscape {
		t.Run(c.body, func(t *testing.T) {
			t.Parallel()
			g := New()
			g.limits.steps = 2000000 + initSteps(t, c.init)
			tm := time.AfterFunc(time.Minute, func() { g.Interrupt("did not stop") })
			defer tm.Stop()
			if _, err := g.DoString(c.init + " while true do " + c.body + " end"); !errors.Is(err, ErrStepLimit) {
				t.Errorf("%.100v", err)
			}
		})
	}
}

func initSteps(t *testing.T, src string) int64 {
	g := New(WithStepLimit(1 << 40))
	if _, err := g.DoString(src); err != nil {
		t.Fatal(err)
	}
	x := g.ext()
	g.settle(x)
	return x.stepsUse
}

func TestStopInsideOneCall(t *testing.T) {
	for _, c := range []struct{ init, call string }{
		{``, `load(("x = x + 1 "):rep(4000000))`},
		{``, `load(("local a "):rep(150)..("a = {a, 'b'} "):rep(3000000))`},
		{``, `string.packsize((" "):rep(200000000))`},
		{``, `string.find(("a"):rep(100000000), "a*a%d")`},
		{`local t = {} for i = 1, 3000000 do t[i] = "k" end`, `for _ = 1, 100 do table.sort(t) end`},
		{`local t = {} for i = 1, 3000000 do t[i] = i end`, `for _ = 1, 100 do table.sort(t) end`},
	} {
		for _, how := range []string{"interrupt", "timeout"} {
			g := New()
			fn, err := g.Load(c.init+` mark() `+c.call+` done = true`, "=x")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			var at time.Time
			g.Set("mark", func() {
				time.AfterFunc(20*time.Millisecond, func() {
					at = time.Now()
					if how == "interrupt" {
						g.Interrupt("stop")
					} else {
						cancel()
					}
				})
			})
			_, err = g.CallContext(ctx, fn)
			cancel()
			if err == nil || !strings.Contains(err.Error(), "stop") && !errors.Is(err, context.Canceled) {
				t.Errorf("%s: %s: %.100v", how, c.call, err)
			} else if d := time.Since(at); d > 1500*time.Millisecond {
				t.Errorf("%s: %s: took %v to stop", how, c.call, d)
			}
		}
	}
}

func TestInterruptEveryFewSteps(t *testing.T) {
	g := New()
	n := 0
	intr := "stop"
	g.main.setGlobal("tick", mkGoFn("tick", func(*Thread) int {
		if n++; n == 1000 {
			g.ext().intr.Store(&intr)
		}
		return 0
	}))
	_, err := g.DoString(`while true do tick() end`)
	if err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatal(err)
	}
	if n > 1000+freeBudget {
		t.Errorf("ran %d times after interrupt", n-1000)
	}
}

func TestSortStoppedAnywhere(t *testing.T) {
	n := 60000
	more := int64(4)
	if raceOn || testing.Short() {
		n = 12000
		more = 16
	}
	for _, val := range []string{`i`, `n - i`, `n - i + 0.5`, `(i * 7919) % 60013`, `i % 2 == 0 and i or i + 0.5`, `("k%06d"):format(n - i)`, `("k%06d"):format((i * 7919) % 60013)`} {
		for _, cmp := range []string{``, `, function(a, b) return a > b end`} {
			g := New()
			if _, err := g.DoString(fmt.Sprintf(`n = %d function make() local t = {} for i = 1, n do t[i] = %s end return t end
				function check() local c = {} for _, v in ipairs(make()) do c[v] = (c[v] or 0) + 1 end
				local k = 0 for _, v in ipairs(T) do c[v] = (c[v] or 0) - 1 k = k + 1 end
				for _, v in pairs(c) do if v ~= 0 then return false end end return k == n end`, n, val)); err != nil {
				t.Fatal(err)
			}
			stopped := 0
			for steps := int64(1000); steps < 3000000; steps = steps*more/2 + 7 {
				g.limits.steps = 0
				if _, err := g.DoString(`T = make()`); err != nil {
					t.Fatal(err)
				}
				g.limits.steps = steps
				if _, err := g.DoString(`table.sort(T` + cmp + `)`); err != nil {
					stopped++
				}
				g.limits.steps = 0
				if r, err := g.DoString(`return check()`); err != nil || !r[0].Truthy() {
					t.Fatalf("%s%s: values changed after stopping at %d steps: %v", val, cmp, steps, err)
				}
			}
			if stopped == 0 {
				t.Errorf("%s%s: never stopped", val, cmp)
			}
		}
	}
}

func TestStopInsideOneCallInGC(t *testing.T) {
	for _, call := range []string{`load(s)`, `string.packsize(b)`, `s:find(".*x%u")`} {
		g := New(WithTimeout(time.Hour))
		if _, err := g.DoString(`s = ("x = x + 1 "):rep(6000000) b = (" "):rep(200000000)
			setmetatable({}, {__gc = function() ran = true ` + call + ` done = true end})`); err != nil {
			t.Fatal(err)
		}
		g.ext().timeout = 20 * time.Millisecond
		start := time.Now()
		g.DoString(`collectgarbage() while true do end`)
		if d := time.Since(start); d > 1500*time.Millisecond {
			t.Errorf("%s: took %v to stop", call, d)
		}
		if !g.Get("ran").Truthy() {
			t.Errorf("%s: __gc did not run", call)
		}
		if g.Get("done").Truthy() {
			t.Errorf("%s: did not stop mid-call", call)
		}
	}
}

var longCalls = []struct{ name, src string }{
	{"find backtrack", `string.find(("a"):rep(3000), "a*a*a*a*a%d")`},
	{"find lazy repeat", `string.find(("a"):rep(3000), ".-.-.-.-a%d")`},
	{"find optional", `string.find(("a"):rep(40), ("a?"):rep(40)..("a"):rep(40).."b")`},
	{"match", `return string.match(("a"):rep(3000), "(a*)(a*)(a*)(a*)a%d")`},
	{"match two captures", `local a, b = string.match(("a"):rep(3000), "(a*)(a*)(a*)(a*)a%d")`},
	{"gmatch", `for _ in string.gmatch(("a"):rep(3000), "a*a*a*a*a%d") do end`},
	{"gsub", `string.gsub(("a"):rep(3000), "a*a*a*a*a%d", "")`},
	{"unanchored match", `string.find(("a"):rep(3000000), "a*a%d")`},
	{"greedy backtrack", `string.find(("a"):rep(3000000), ".*a%d")`},
	{"%b", `string.find(("("):rep(3000000), "%b()")`},
	{"%1", `string.find(("a"):rep(3000000), "(a*)%1a%d")`},
	{"long pattern", `string.find(("a"):rep(1000000), ("[ab]"):rep(100000).."c")`},
	{"coroutine", `coroutine.wrap(function() string.find(("a"):rep(3000), "a*a*a*a*a%d") end)()`},
	{"move", `table.move({}, 1, 1 << 60, 2)`},
	{"reverse move", `table.move({}, 1, 1 << 60, 0)`},
	{"insert", `table.insert(setmetatable({}, {__len = function() return 1 << 60 end}), 1, 0)`},
	{"remove", `table.remove(setmetatable({}, {__len = function() return 1 << 60 end}), 1)`},
	{"sort", `table.sort(setmetatable({}, {__index = rawlen, __len = function() return 1 << 30 end}))`},
}

func TestLongCallLimits(t *testing.T) {
	for _, c := range longCalls {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			_, err := New(WithStepLimit(50000)).DoString(c.src)
			if !errors.Is(err, ErrStepLimit) {
				t.Errorf("steps: %v", err)
			}
			_, err = New(WithTimeout(20 * time.Millisecond)).DoString(c.src)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("timeout: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			g := New()
			fn, err := g.Load(c.src, "=x")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = g.CallContext(ctx, fn); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("context: %v", err)
			}
			g = New()
			time.AfterFunc(20*time.Millisecond, func() { g.Interrupt("stop") })
			r, err := g.DoString("local ok, e = pcall(function() " + c.src + " end) return ok, e")
			if err != nil || len(r) != 2 || r[0].Truthy() || !strings.HasSuffix(r[1].String(), "stop") {
				t.Errorf("interrupt: %v %v", r, err)
			}
			if r, err := g.DoString(`return ("xaab"):match("a*b"), (("aXbX"):gsub("X", "-"))`); err != nil || r[0].String() != "aab" || r[1].String() != "a-b-" {
				t.Errorf("after stop: %v %v", r, err)
			}
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("took %v to stop", d)
			}
		})
	}
}

func TestSortStoppedKeepsValues(t *testing.T) {
	g := New()
	if _, err := g.DoString(`T = {} for i = 1, 200000 do T[i] = (i * 7919) % 200003 end T[1] = 0.5`); err != nil {
		t.Fatal(err)
	}
	fn, _ := g.Load(`table.sort(T, math.ult)`, "=x")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(2*time.Millisecond, cancel)
	g.CallContext(ctx, fn)
	r, err := g.DoString(`local s, n = 0, 0 for _, v in ipairs(T) do s = s + v n = n + 1 end
		local w = 0.5 for i = 2, 200000 do w = w + (i * 7919) % 200003 end return n == 200000 and s == w`)
	if err != nil || !r[0].Truthy() {
		t.Fatal(r, err)
	}
}

func TestGsubMemoryLimit(t *testing.T) {
	_, err := New(WithMemoryLimit(8 << 20)).DoString(`string.gsub(("a"):rep(100000), "a", ("b"):rep(10000))`)
	if err == nil || !strings.Contains(err.Error(), "not enough memory") {
		t.Fatal(err)
	}
}

func TestDataWorkLimits(t *testing.T) {
	big := `local a, b = ("a"):rep(20000000), ("a"):rep(20000000) `
	long := `local t = {} for i = 1, 300000 do t[i] = i end `
	gone := `local t = {} for i = 1, 100000 do t["k"..i] = i end for i = 1, 100000 do t["k"..i] = nil end `
	stepLim := int64(3000000)
	waitLim := 50 * time.Millisecond
	if testing.Short() {
		big = `local a, b = ("a"):rep(2000000), ("a"):rep(2000000) `
		long = `local t = {} for i = 1, 60000 do t[i] = i end `
		gone = `local t = {} for i = 1, 20000 do t["k"..i] = i end for i = 1, 20000 do t["k"..i] = nil end `
		stepLim = 600000
		waitLim = 20 * time.Millisecond
	}
	for _, src := range []string{
		`while true do local s = ("abc"):rep(10000000) end`,
		big + `while true do local s = a..1 end`,
		big + `while true do local s = a == b end`,
		big + `while true do local s = a < b end`,
		big + `while true do local s = a:upper() end`,
		big + `while true do local s = a:reverse() end`,
		big + `while true do local s = a:find("b", 1, true) end`,
		big + `while true do local s = a:find("b") end`,
		big + `while true do local s = ("%s"):format(a) end`,
		big + `while true do local s = tonumber(a) end`,
		big + `while true do local s = utf8.len(a) end`,
		`local a = ("1"):rep(5000000) while true do local s = a + 1 end`,
		long + `while true do table.insert(t, 1, 0) end`,
		long + `while true do table.remove(t, 1) table.insert(t, 0) end`,
		long + `while true do table.move(t, 1, #t, 1, {}) end`,
		long + `while true do table.concat(t) end`,
		long + `while true do local n = select("#", table.unpack(t)) end`,
		long + `local function g() end local function f(...) while true do g(...) end end f(table.unpack(t))`,
		gone + `while true do next(t) end`,
		gone + `while true do for k in pairs(t) do end end`,
	} {
		start := time.Now()
		_, err := New(WithStepLimit(stepLim)).DoString(src)
		if !errors.Is(err, ErrStepLimit) {
			t.Errorf("steps: %s: %v", src, err)
		}
		g := New()
		fn, err := g.Load(src, "=x")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), waitLim)
		if _, err = g.CallContext(ctx, fn); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("timeout: %s: %v", src, err)
		}
		cancel()
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("took %v to stop: %s", d, src)
		}
	}
}

func TestSmallWorkKeepsSteps(t *testing.T) {
	g := New(WithStepLimit(1500))
	if _, err := g.DoString(`local s, t = ("ab "):rep(100), {}
		for i = 1, 100 do s:find("%a+ %a+$") s:gsub("%a", "x") s:upper() table.concat(t, ",") local x = s..i t[i] = x == s and 1 or 0 end`); err != nil {
		t.Fatal(err)
	}
}

func TestPositionBackrefIsCounted(t *testing.T) {
	g := New(WithStepLimit(2000000), WithTimeout(20*time.Second))
	begin := time.Now()
	if _, err := g.DoString(`string.find(("a"):rep(400000), "().-%1")`); err == nil || time.Since(begin) > 10*time.Second {
		t.Errorf("%v, %v", time.Since(begin), err)
	}
}

func TestMemoryLimitInsideLib(t *testing.T) {
	for _, src := range []string{
		`local s = ("y"):rep(1e6) local t = {} for i = 1, 200 do t[i] = s end return #string.format(("%s"):rep(200), table.unpack(t))`,
		`local s = ("y"):rep(1e6) local t = {} for i = 1, 200 do t[i] = s end return #string.pack(("s4"):rep(200), table.unpack(t))`,
		`return #string.pack("c" .. (1 << 28), "x")`,
		`return #string.pack(("c1000000"):rep(200), table.unpack((function() local t = {} for i = 1, 200 do t[i] = "" end return t end)()))`,
	} {
		g := New(WithMemoryLimit(16<<20), WithTimeout(2*time.Second))
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		_, err := g.DoString(src)
		runtime.ReadMemStats(&b)
		if n := (b.TotalAlloc - a.TotalAlloc) >> 20; n > 150 || err == nil {
			t.Errorf("%d MB, err %v: %s", n, err, src)
		}
		if err := idle(g); err != nil {
			t.Error(err)
		}
	}
}

func TestMemoryLimitInsideLoad(t *testing.T) {
	const mb = 1 << 20
	read := func(name string) int64 {
		s := [1]metrics.Sample{{Name: name}}
		metrics.Read(s[:])
		return int64(s[0].Value.Uint64())
	}
	for _, c := range []struct{ keep, room int64 }{{1, 1000}, {96, 1000}, {96, 20}, {96, 2}} {
		keep := make([]byte, c.keep*mb)
		runtime.GC()
		base := read("/gc/heap/live:bytes")
		for read("/memory/classes/heap/objects:bytes") < read("/gc/heap/goal:bytes")-c.room*mb {
			junk = make([]byte, mb/4)
		}
		junk = nil

		var top int64
		stop, done := make(chan bool), make(chan bool)
		go func() {
			defer close(done)
			for {
				top = max(top, read("/gc/heap/live:bytes"))
				select {
				case <-stop:
					return
				case <-time.After(50 * time.Microsecond):
				}
			}
		}()
		pieces := 0
		g := New(WithMemoryLimit(16*mb), WithTimeout(10*time.Second))
		g.Set("count", func() { pieces++ })
		_, err := g.DoString(`local s = ("x=1 "):rep(1000) return load(function() count() return s end)`)
		close(stop)
		<-done
		if n := (top - base) / mb; n > 64 || pieces < 300 || pieces > 1000 || err == nil {
			t.Errorf("%+v: stopped at %d chunks (4 KB each), live grew %d MB: %v", c, pieces, n, err)
		}
		runtime.KeepAlive(keep)
		g.Close()
	}
}

var junk []byte

func TestInterruptBetweenCalls(t *testing.T) {
	g := New()
	defer g.Close()
	wantN, ctxRounds, intrRounds := "3000000", 50, 300
	if testing.Short() {
		wantN, ctxRounds, intrRounds = "200000", 5, 30
	}
	src := `local n = 0 for i = 1, ` + wantN + ` do n = n + 1 end return n`
	run := func() string {
		r, err := g.DoString(src)
		if err != nil {
			return err.Error()
		}
		return r[0].String()
	}
	g.Interrupt("late")
	if s := run(); !strings.HasSuffix(s, "late") {
		t.Error("next call:", s)
	}
	if s := run(); s != wantN {
		t.Error("subsequent call:", s)
	}
	g.Interrupt("late")
	g.Interrupt("")
	if s := run(); s != wantN {
		t.Error("after cancel:", s)
	}
	for range ctxRounds {
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := g.CallContext(ctx, func() {}); err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(time.Millisecond, cancel)
		if s := run(); s != wantN {
			t.Fatal("after late context cancel:", s)
		}
		cancel()
	}
	for i := range intrRounds {
		sent := make(chan bool, 1)
		tm := time.AfterFunc(time.Duration(i)*time.Microsecond, func() { g.Interrupt("late"); sent <- true })
		g.DoString(`for i = 1, 20000 do end`)
		if !tm.Stop() {
			<-sent
		}
		g.Interrupt("")
		if _, err := g.DoString(`for i = 1, 20000 do end`); err != nil {
			t.Fatal(i, err)
		}
	}

	g.Interrupt("stop")
	if _, err := Eval[int](g, "21*2"); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("Eval expr after Interrupt: got %v, want stop", err)
	}
	if n, err := Eval[int](g, "21*2"); err != nil || n != 42 {
		t.Fatalf("Eval expr after recovery: got %d, %v", n, err)
	}
	g.Interrupt("stop")
	if _, err := Eval[int](g, "ran = true; return 42"); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("Eval stmt after Interrupt: got %v, want stop", err)
	}
	if !g.Get("ran").IsNil() {
		t.Fatalf("Eval stmt executed side effect despite pending Interrupt: ran=%v", g.Get("ran"))
	}
	if n, err := Eval[int](g, "return 42"); err != nil || n != 42 {
		t.Fatalf("Eval stmt after recovery: got %d, %v", n, err)
	}
}

func TestStrictCheckFieldsDAG(t *testing.T) {
	type node struct{ A, B *node }
	g := New(WithMemoryLimit(8 << 20))
	defer g.Close()
	r, err := g.DoString(`local t = {} for i = 1, 25 do t = {a = t, b = t} end return t`)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var dst node
	err = g.ConvertStrict(r[0], &dst)
	if !errors.Is(err, ErrMemoryLimit) {
		t.Fatalf("want ErrMemoryLimit, got %v", err)
	}
	limit := 500 * time.Millisecond
	if raceOn {
		limit = 5 * time.Second
	}
	if d := time.Since(start); d > limit {
		t.Errorf("ConvertStrict on DAG took too long: %v", d)
	}
}

func TestOsDateMemoryLimit(t *testing.T) {
	g := New(WithMemoryLimit(4 << 20))
	defer g.Close()
	if _, err := g.DoString(`return #os.date(("%c"):rep(1000000), 0)`); !errors.Is(err, ErrMemoryLimit) {
		t.Fatalf("want ErrMemoryLimit, got %v", err)
	}
}

func TestMultiUtf8LenLimit(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if _, err := g.DoString(`s = ("あ"):rep(4000000)`); err != nil {
		t.Fatal(err)
	}
	g.limits.steps = 1000
	if _, err := g.DoString(`return utf8.len(s)`); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("utf8.len(s): want ErrStepLimit, got %v", err)
	}
}

func TestMathToIntegerLimit(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if _, err := g.DoString(`s = ("9"):rep(10000000)`); err != nil {
		t.Fatal(err)
	}
	g.limits.steps = 5000
	if _, err := g.DoString(`return math.tointeger(s)`); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("math.tointeger: want ErrStepLimit, got %v", err)
	}
}

func TestMathMaxStringLimit(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if _, err := g.DoString(`a = ("a"):rep(2000000) .. "1" b = ("a"):rep(2000000) .. "2"`); err != nil {
		t.Fatal(err)
	}
	g.limits.steps = 5000
	if _, err := g.DoString(`for i = 1, 100 do local _ = math.max(a, b) end`); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("math.max: want ErrStepLimit, got %v", err)
	}
}

func TestLoadParseLimit(t *testing.T) {
	src := "return 1" + strings.Repeat("+1", 200000)
	g := New(WithLibs(LibSafe), WithStepLimit(5000))
	defer g.Close()
	_, err := g.Load(src, "=big")
	if !errors.Is(err, ErrStepLimit) {
		t.Fatalf("State.Load: want ErrStepLimit, got %v", err)
	}
	if !strings.Contains(err.Error(), "step limit exceeded") {
		t.Errorf("unexpected error text: %q", err.Error())
	}
}

func TestOsExecuteCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix sleep command")
	}
	g := New()
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := g.CallContext(ctx, func() error {
		_, err := g.DoString(`return os.execute("sleep 2")`)
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want DeadlineExceeded, got %v", err)
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("os.execute did not stop promptly: %v", d)
	}
}

func TestBatchARepro_IOReadLimits(t *testing.T) {
	dir := t.TempDir()
	bigPath := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(bigPath, make([]byte, 4<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	wsPath := filepath.Join(dir, "ws.txt")
	ws := make([]byte, 4<<20)
	for i := range ws {
		ws[i] = ' '
	}
	if err := os.WriteFile(wsPath, ws, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path string
		fmt  string
		mem  int64
		step int64
		want error
	}{
		{"read_a_mem", bigPath, `"a"`, 1 << 20, 0, ErrMemoryLimit},
		{"read_l_mem", bigPath, `"l"`, 1 << 20, 0, ErrMemoryLimit},
		{"read_nbytes_mem", bigPath, `4194304`, 1 << 20, 0, ErrMemoryLimit},
		{"read_num_ws_step", wsPath, `"n"`, 0, 1000, ErrStepLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			if tc.mem > 0 {
				opts = append(opts, WithMemoryLimit(tc.mem))
			}
			if tc.step > 0 {
				opts = append(opts, WithStepLimit(tc.step))
			}
			g := New(opts...)
			defer g.Close()
			if err := g.Set("path", tc.path); err != nil {
				t.Fatal(err)
			}
			_, err := g.DoString(`local f = assert(io.open(path, "rb")); local s = f:read(` + tc.fmt + `); f:close(); return s`)
			if !errors.Is(err, tc.want) {
				t.Fatalf("%s: want %v, got %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestBatchARepro_DumpUndumpLimits(t *testing.T) {
	t.Run("dump_mem", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		var sb strings.Builder
		sb.WriteString("f = function() local x = 0 ")
		for range 10000 {
			sb.WriteString("x = x + 1 ")
		}
		sb.WriteString("return x end")
		if _, err := g.DoString(sb.String()); err != nil {
			t.Fatal(err)
		}
		g.limits.memory = 64 << 10
		if _, err := g.DoString(`return string.dump(f)`); !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("string.dump: want ErrMemoryLimit, got %v", err)
		}
	})
	t.Run("undump_amp_mem", func(t *testing.T) {
		var d dumper
		d.b = make([]byte, dumpPrefix)
		d.strip = true
		d.byte(0)
		d.int(0)
		d.int(0)
		d.byte(0, 0, 2)
		d.uint(1)
		d.byte(byte(opReturn0), 0)
		d.uint(0)
		d.int(0)
		const nK = 100000
		d.uint(nK)
		for range nK {
			d.byte(byte(KNil))
		}
		d.uint(0)
		d.uint(0)
		copy(d.b, dumpHeader+dumpMagic)
		at := len(dumpHeader) + len(dumpMagic)
		binary.LittleEndian.PutUint32(d.b[at:], uint32(len(d.b)-dumpPrefix))
		binary.LittleEndian.PutUint64(d.b[at+4:], crc64.Checksum(d.b[dumpPrefix:], dumpCRC()))

		g := New(WithLibs(LibSafe), WithBinaryChunks(), WithMemoryLimit(512<<10))
		defer g.Close()
		if err := g.Set("bin", string(d.b)); err != nil {
			t.Fatal(err)
		}
		if _, err := g.DoString(`return load(bin)`); !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("undump amplification: want ErrMemoryLimit, got %v", err)
		}
	})
}

func TestBatchARepro_SingleCallStepLimits(t *testing.T) {
	t.Run("tonumber_base", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`s = ("0"):rep(8000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`return tonumber(s, 10)`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("tonumber(s, 10): want ErrStepLimit, got %v", err)
		}
	})
	t.Run("utf8_offset", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`s = ("a"):rep(16000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`return utf8.offset(s, 15000000)`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("utf8.offset: want ErrStepLimit, got %v", err)
		}
	})
	t.Run("utf8_codes_cont", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`s = "a" .. ("\x80"):rep(16000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`local f, st, v = utf8.codes(s); return f(st, 1)`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("utf8.codes cont: want ErrStepLimit, got %v", err)
		}
	})
	t.Run("concat_range_step", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`s = ("a"):rep(16000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`return s .. s .. s .. s`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("concatRange: want ErrStepLimit, got %v", err)
		}
	})
	t.Run("pack_pad_step", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`f = ("x"):rep(2000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`return string.pack(f)`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("string.pack pad: want ErrStepLimit, got %v", err)
		}
	})
	t.Run("unpack_pad_step", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`f = ("x"):rep(2000000); s = ("a"):rep(2000000)`); err != nil {
			t.Fatal(err)
		}
		g.limits.steps = 1000
		if _, err := g.DoString(`return string.unpack(f, s)`); !errors.Is(err, ErrStepLimit) {
			t.Fatalf("string.unpack pad: want ErrStepLimit, got %v", err)
		}
	})
}

func TestLiveSizeInPlaceMarkAndGC(t *testing.T) {
	g := New(WithLibs(LibSafe), WithMemoryLimit(4<<20))
	defer g.Close()
	if _, err := g.DoString(`
		t = {}
		for i = 1, 200 do
			t[i] = { s = "item_" .. i, n = i }
		end
	`); err != nil {
		t.Fatal(err)
	}
	u1 := g.UsedMemory()
	u2 := g.UsedMemory()
	if u1 <= 0 || u1 != u2 {
		t.Fatalf("UsedMemory inconsistent across calls: %d vs %d", u1, u2)
	}
	res, err := g.DoString(`
		local fin = 0
		local wk = setmetatable({}, {__mode = "v"})
		do
			local obj = setmetatable({}, {__gc = function() fin = fin + 1 end})
			wk.x = obj
		end
		return wk, function() return fin end
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.UsedMemory()
	if _, err := g.DoString(`collectgarbage()`); err != nil {
		t.Fatal(err)
	}
	_ = g.UsedMemory()
	if wk, ok := res[0].Table(); !ok || !wk.Get("x").IsNil() {
		t.Fatalf("weak value should have been collected after UsedMemory + GC")
	}
	finRes, err := g.Call(res[1])
	if err != nil || finRes[0].int() != 1 {
		t.Fatalf("finalizer count: want 1, got %v %v", finRes, err)
	}
}
