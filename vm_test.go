package oboro

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestPanicRestoresBare(t *testing.T) {
	for _, src := range []string{
		`string.gsub("aa", "a", function() boom() end)`,
		`table.sort({3, 2, 1}, function() boom() end)`,
		`table.sort(setmetatable({}, {__len = function() return 3 end, __index = function() boom() end}))`,
		`return setmetatable({}, {__index = function() boom() end}).x`,
	} {
		g := New()
		g.Set("boom", func() { panic("x") })
		bare, from := g.main.bare, g.main.from
		if _, err := g.DoString(src); err == nil {
			t.Errorf("%s: expected error", src)
		}
		if g.main.bare != bare || g.main.from != from {
			t.Errorf("%s: bare=%v from=%d", src, g.main.bare, g.main.from)
		}
	}
}

func TestConcatShort(t *testing.T) {
	L := New()
	f, err := L.Load(`
local al = ("abcdefghijklmnopqrstuvwxyz0123456789\0\xff"):rep(4)
for n = 0, 110 do
  for m = 0, 30 do
    local x, y = al:sub(1, n), al:sub(3, 2 + m)
    local z = x .. y
    assert(#z == n + m and z:sub(1, n) == x and z:sub(n + 1) == y)
    assert(({[z] = 1})[table.concat{x, y}] == 1)
    assert(x .. 7 .. y .. -12 == table.concat{x, 7, y, -12})
  end
end
local p = 1
for _ = 0, 63 do
  for d = -1, 1 do
    for _, v in ipairs{p + d, -(p + d)} do
      local s = string.format("%d", v)
      assert(v .. "" == s and "a" .. v .. v == "a" .. s .. s)
    end
  end
  p = p * 2
end
assert(1.5 .. "x" .. 2 == "1.5x2")
`, "=concat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(); err != nil {
		t.Fatal(err)
	}
}

func TestTailCallInMetamethod(t *testing.T) {
	f, err := New().Load(`
		local function va(...) local a = ... return a end
		local function tv(x) return va(x, 1, 2) end
		local m = setmetatable({}, {__add = function(_, b) return tv(b) end, __index = function(_, k) return tv(k) end})
		local a, b = m + 7, m[3]
		return a * 100 + b * 10 + tv(5)`, "=x")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := f.Call(); err != nil || len(r) != 1 || r[0] != mkInt(735) {
		t.Fatalf("%v %v", r, err)
	}
}

func TestCallBounds(t *testing.T) {
	L := New()
	checks := 0
	check := func(th *Thread, where string) {
		checks++
		end := uintptr(unsafe.Pointer(unsafe.SliceData(th.stack))) + uintptr(len(th.stack))*valueSize
		last := uintptr(unsafe.Pointer(unsafe.SliceData(th.frames))) + uintptr(min(cap(th.frames), frameLimit)-1)*frameSize
		if th.stack == nil {
			end, last = 0, 0
		}
		if th.stackEnd != end || th.lastFrame != last {
			t.Fatalf("%s: stackEnd %x (want %x) lastFrame %x (want %x)", where, th.stackEnd, end, th.lastFrame, last)
		}
	}
	L.main.setGlobal("check", mkGoFn("check", func(l *Thread) int {
		check(l, "cur "+l.checkStr(1))
		check(l.g.main, "main "+l.checkStr(1))
		if l.nargs() > 1 {
			check(l.arg(2).thr(), "other "+l.checkStr(1))
		}
		return 0
	}))
	_, err := L.DoString(`
		local function deep(n) if n == 0 then return 0 end return 1 + deep(n - 1) end
		local function at(n, f) if n == 0 then return f() end local r = at(n - 1, f) return r end
		check("start")
		for i = 1, 3 do
			deep(50000) check("grown") collectgarbage() check("shrunk")
			assert(deep(5000) == 5000) check("regrown")
			at(100, function() deep(50000) collectgarbage() check("shrunk mid-call") assert(deep(3000) == 3000) return 1 end)
		end
		for i = 1, 100 do
			local co = coroutine.create(function(n)
				check("created") assert(deep(n) == n) check("grown in co")
				coroutine.yield() check("resumed") assert(deep(200) == 200) end)
			check("before start", co)
			assert(coroutine.resume(co, i % 7 == 0 and 40000 or i)) check("yielded", co)
			if i % 7 == 0 then collectgarbage() check("shrunk while yielded", co) end
			if i % 3 == 0 then coroutine.close(co) else assert(coroutine.resume(co)) end
			check("finished", co)
		end`)
	if err != nil {
		t.Fatal(err)
	}
	if checks < 1000 {
		t.Fatal(checks)
	}
}

func TestCallResultAsArgs(t *testing.T) {
	f, err := New().Load(`
		local gs = {function() end, function(x) return x end, function(x) return x, x + 1 end, function(...) return ... end}
		local fs = {function(...) return select("#", ...) end, function(a) return a end,
			function(a, b) return (a or 0) * 10 + (b or 0) end, function(a, b, c) return c == nil and b or 0 end}
		local s = ""
		for _, g in ipairs(gs) do
			for _, f in ipairs(fs) do
				local function tail(x) return f(g(x)) end
				local function call(x) local r = f(g(x)) return r end
				local function second(x) return f(4, g(x)) end
				for i = 1, 2 do s = s .. tostring(tail(i)) .. tostring(call(i)) .. tostring(second(i)) .. " " end
			end
		end
		local function ack(m, n)
			if m == 0 then return n + 1 end
			if n == 0 then return ack(m - 1, 1) end
			return ack(m - 1, ack(m, n - 1))
		end
		return s .. ack(2, 7)`, "=x")
	if err != nil {
		t.Fatal(err)
	}
	const want = "001 001 nilnil4 nilnil4 0040 0040 000 000 " +
		"112 112 114 224 101041 202042 001 002 " +
		"223 223 114 224 121241 232342 220 330 " +
		"112 112 114 224 101041 202042 001 002 17"
	if r, err := f.Call(); err != nil || len(r) != 1 || r[0].String() != want {
		t.Fatalf("%v %v", r, err)
	}
}

func nanRun(t *testing.T, src string) string {
	t.Helper()
	r, err := New().DoString(src)
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return r[0].String()
}

func TestInvalidNaNSign(t *testing.T) {
	want := "nan"
	if runtime.GOARCH == "amd64" || runtime.GOARCH == "386" {
		want = "-nan"
	}
	for _, e := range []string{
		"z/z", "0.0/0.0", "inf-inf", "z*inf", "inf//inf", "z//z",
		"1%z", "inf%2", "z%z", "(-8.0)^0.5", "(-8)^(1/3)", "(-1)^-2.5",
		"math.sqrt(-1)", "math.sin(inf)", "math.cos(inf)", "math.tan(-inf)",
		"math.log(-1)", "math.log(-1, 2)", "math.log(-1, 3)", "math.log(1, 1)", "math.log(-1, nan)", "math.log(2, -3)",
		"math.fmod(1, z)", "math.fmod(inf, 2)",
	} {
		src := fmt.Sprintf(`local z, inf = 0.0, math.huge
local nan = z/z
local a = %[1]s
local b for i = 1, 100 do b = %[1]s end
return tostring(a) .. " " .. tostring(b) .. " " .. tostring(z/z)`, e)
		if got := nanRun(t, src); got != want+" "+want+" "+want {
			t.Errorf("%s: %s, want %s three times", e, got, want)
		}
	}
	for _, e := range []string{"x+1", "1-x", "x*2", "x/3", "x//1", "x%2", "2%x", "x^2", "2^x",
		"math.sqrt(x)", "math.sin(x)", "math.log(x)", "math.log(x, 2)", "math.fmod(x, 2)", "math.fmod(2, x)", "math.exp(x)"} {
		src := fmt.Sprintf(`local z = 0.0
local p = z/z if tostring(p) == "-nan" then p = -p end
local function f(x) return %s end
return tostring(f(p)) .. " " .. tostring(f(-p))`, e)
		if got := nanRun(t, src); got != "nan -nan" {
			t.Errorf("%s: %s, want nan -nan", e, got)
		}
	}
}

func TestLongNumbers(t *testing.T) {
	g := New()
	defer g.Close()
	z := strings.Repeat("0", 900)
	for s, want := range map[string]float64{
		"9007199254740993" + z + ".1e-900": 9007199254740994,
		"9007199254740993" + z + "e-900":   9007199254740992,
		"1" + z + z + ".5e-1800":           1,
		"0x1" + z + ".8p-3600":             1,
	} {
		r, err := g.DoString(`local s = ... return tonumber(s), s + 0, s * 1, -(-s), load("return " .. s)(), math.floor(s) + 0.0`, s)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range r {
			if f, ok := v.Float(); !ok || f != want {
				t.Errorf("%.20s... result %d = %v, want %v", s, i+1, v, want)
			}
		}
	}
}

func TestLongNumberStops(t *testing.T) {
	const n = 200 << 20
	digits := strings.Repeat("0", n)
	for _, expr := range []string{"tonumber(s)", "s + 1", "-s", "1 // s", "math.floor(s)", "math.sin(s)", `getmetatable("").__add(s, 1)`} {
		src := "local s = ...\ndone = false\nlocal x = " + expr + "\ndone = true"
		for _, how := range []string{"steps", "timeout", "interrupt"} {
			var opts []Option
			if how == "steps" {
				opts = append(opts, WithStepLimit(1000))
			}
			g := New(opts...)
			fn, err := g.LoadNamed(src, "x")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			start := time.Now()
			switch how {
			case "timeout":
				time.AfterFunc(time.Millisecond, cancel)
				_, err = g.CallContext(ctx, fn, digits)
			case "interrupt":
				time.AfterFunc(time.Millisecond, func() { g.Interrupt("INT") })
				_, err = g.Call(fn, digits)
			default:
				_, err = g.Call(fn, digits)
			}
			took := time.Since(start)
			cancel()
			ok := false
			switch how {
			case "steps":
				ok = errors.Is(err, ErrStepLimit) && strings.HasPrefix(err.Error(), "x:3: ")
			case "timeout":
				ok = errors.Is(err, context.Canceled)
			case "interrupt":
				ok = err != nil && strings.HasSuffix(err.Error(), "x:3: INT")
			}
			if !ok {
				t.Errorf("%s (%s): %.100v", expr, how, err)
			}
			if g.Get("done").Truthy() {
				t.Errorf("%s (%s): did not stop before finishing (%v)", expr, how, took)
			}
			g.Interrupt("")
			if err := idle(g); err != nil {
				t.Errorf("%s (%s): %v", expr, how, err)
			}
			g.limits = limits{}
			if r, err := g.DoString(`return ("12" + 1) .. tonumber("0x10")`); err != nil || r[0].String() != "1316" {
				t.Errorf("after %s (%s): %v %v", expr, how, r, err)
			}
			g.Close()
		}
	}
}

func TestLongLiteralStops(t *testing.T) {
	src := "return " + strings.Repeat("1", 100<<20)
	g := New()
	defer g.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := g.CallContext(ctx, "load", src)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%.100v(%v)", err, time.Since(start))
	}
}

func BenchmarkVMFastCall(b *testing.B) {
	benchLua(b, `
		local abs, max = math.abs, math.max
		local s = 0.0
		for i = 1, 2000 do
			s = s + max(abs(i - 1000.5), 0)
		end
		return s`)
}

func BenchmarkVMReturn0(b *testing.B) {
	benchLua(b, `
		local n = 0
		local function inc() n = n + 1 end
		for i = 1, 2000 do inc() end
		return n`)
}

func BenchmarkShapedFieldAccess(b *testing.B) {
	type row struct {
		ID    int
		Score float64
		Name  string
		On    bool
	}
	g := New(WithLibs(LibSafe))
	defer g.Close()
	rows := make([]row, 200)
	for i := range rows {
		rows[i] = row{ID: i, Score: float64(i) * 1.5, Name: "item", On: i%2 == 0}
	}
	if err := g.Set("rows", rows); err != nil {
		b.Fatal(err)
	}
	fn, err := g.Load(`
		local s = 0
		for i = 1, #rows do
			local r = rows[i]
			if r.on then
				r.score = r.score + 1
				s = s + r.id + r.score
			end
		end
		return s`, "=shaped")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := fn.Call(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStringGsubPlain(b *testing.B) {
	benchLua(b, `
		local s = ("the quick brown fox jumps over the lazy dog; "):rep(50)
		local out, n = string.gsub(s, "the", "THE")
		return #out, n`)
}

func BenchmarkStringCaseRep80(b *testing.B) {
	benchLua(b, `
		local s = "abcdefghij"
		local n = 0
		for i = 1, 500 do
			local r = string.rep(s, 8)
			local u = string.upper(r)
			n = n + #u
		end
		return n`)
}

func TestFuseTForAndNextLarge(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	res, err := g.DoString(`
		local t = {}
		for i = 1, 200 do
			t["k" .. i] = i
		end
		for i = 2, 198 do
			t["k" .. i] = nil
		end
		local sum, cnt = 0, 0
		for k, v in pairs(t) do
			sum = sum + v
			cnt = cnt + 1
			if k == "k1" then t[k] = nil end
		end
		local k, v = next(t)
		local ncnt = 0
		while k ~= nil do
			ncnt = ncnt + 1
			k, v = next(t, k)
		end
		local arr = {10, 20, 30, 40}
		local isum = 0
		for i, x in ipairs(arr) do
			isum = isum + i * x
		end
		return sum, cnt, ncnt, isum
	`)
	if err != nil {
		t.Fatal(err)
	}
	if sum, _ := res[0].Int(); sum != 1+199+200 {
		t.Fatalf("sum: want 400, got %d", sum)
	}
	if cnt, _ := res[1].Int(); cnt != 3 {
		t.Fatalf("cnt: want 3, got %d", cnt)
	}
	if ncnt, _ := res[2].Int(); ncnt != 2 {
		t.Fatalf("ncnt: want 2, got %d", ncnt)
	}
	if isum, _ := res[3].Int(); isum != 10+40+90+160 {
		t.Fatalf("isum: want 300, got %d", isum)
	}
}
