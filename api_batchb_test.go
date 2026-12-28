package oboro

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestThreadContextTimeoutAndInterrupt(t *testing.T) {
	t.Run("with_timeout_propagates_to_reflectFn_and_GoFn", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithTimeout(60*time.Millisecond))
		defer g.Close()
		var gotDeadlineReflect, gotDeadlineGoFn bool
		if err := g.Set("waitReflect", func(ctx context.Context) error {
			_, gotDeadlineReflect = ctx.Deadline()
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("waitGoFn", GoFn(func(L *Thread) int {
			ctx := L.Context()
			_, gotDeadlineGoFn = ctx.Deadline()
			<-ctx.Done()
			L.Errorf("%s", ctx.Err().Error())
			return 0
		})); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		_, err := g.DoString(`waitReflect()`)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitReflect: want DeadlineExceeded, got %v", err)
		}
		if !gotDeadlineReflect {
			t.Fatalf("reflectFn did not receive WithTimeout deadline")
		}
		if time.Since(start) > 500*time.Millisecond {
			t.Fatalf("waitReflect blocked too long: %v", time.Since(start))
		}
		_, err = g.DoString(`waitGoFn()`)
		if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
			t.Fatalf("waitGoFn: want deadline exceeded, got %v", err)
		}
		if !gotDeadlineGoFn {
			t.Fatalf("GoFn did not receive WithTimeout deadline")
		}
	})

	t.Run("interrupt_cancels_ctx_and_recovers_after_pcall", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		entered := make(chan struct{})
		if err := g.Set("block", func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("checkAlive", func(ctx context.Context) bool {
			return ctx.Err() == nil
		}); err != nil {
			t.Fatal(err)
		}
		go func() {
			<-entered
			g.Interrupt("stopped by host")
		}()
		res, err := g.DoString(`
			local ok, err = pcall(block)
			local after = checkAlive()
			return ok, tostring(err), after
		`)
		if err != nil {
			t.Fatalf("unexpected outer error (possible double-fire): %v", err)
		}
		if res[0].Truthy() {
			t.Fatalf("expected pcall to fail on interrupt")
		}
		if !res[2].Truthy() {
			t.Fatalf("context remained canceled after recovering from Interrupt")
		}
	})

	t.Run("os_execute_interrupt_catchable_by_pcall", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix sleep command")
		}
		g := New()
		defer g.Close()
		go func() {
			time.Sleep(40 * time.Millisecond)
			g.Interrupt("abort shell")
		}()
		start := time.Now()
		res, err := g.DoString(`local ok, err = pcall(os.execute, "sleep 3"); return ok, tostring(err)`)
		if err != nil {
			t.Fatalf("pcall should catch Interrupt in os.execute, got %v", err)
		}
		if res[0].Truthy() {
			t.Fatalf("expected pcall(os.execute) to return false")
		}
		s, _ := res[1].Str()
		if !strings.Contains(s, "abort shell") {
			t.Fatalf("want 'abort shell', got %q", s)
		}
		if d := time.Since(start); d > 1*time.Second {
			t.Fatalf("os.execute did not cancel promptly: %v", d)
		}
	})

	t.Run("context_cached_zero_alloc", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if err := g.Set("ping", GoFn(func(L *Thread) int {
			_ = L.Context()
			return 0
		})); err != nil {
			t.Fatal(err)
		}
		fn, err := g.Load(`for i = 1, 100 do ping() end`, "ping")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fn.Call(); err != nil {
			t.Fatal(err)
		}
		allocs := testing.AllocsPerRun(50, func() {
			if _, err := fn.Call(); err != nil {
				t.Fatal(err)
			}
		})
		if allocs > 2 {
			t.Fatalf("expected near-zero allocs for cached L.Context(), got %v", allocs)
		}
	})
}

func TestCompiledChunkConcurrentAndEnv(t *testing.T) {
	src := `
		local sum = 0
		for i = 1, n do
			sum = sum + i
		end
		local t = {a = sum, b = prefix}
		return t.b .. ":" .. tostring(t.a)
	`
	chunk, err := Compile(src, "=sum.lua")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile("\x1bLua", "bin"); err == nil {
		t.Fatal("Compile must reject binary chunks")
	}
	if _, err := Compile("local = 1", "bad.lua"); !errors.Is(err, ErrSyntax) {
		t.Fatalf("want ErrSyntax, got %v", err)
	} else {
		var le *Error
		if !errors.As(err, &le) || le.Line() != 1 {
			t.Fatalf("want syntax error line 1, got %v", err)
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "rule.lua")
	if err := os.WriteFile(path, []byte("#!/usr/bin/env lua\nreturn 40 + 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileChunk, err := CompileFile(path)
	if err != nil {
		t.Fatal(err)
	}
	g0 := New(WithLibs(LibSafe))
	defer g0.Close()
	fn0, err := g0.LoadChunk(fileChunk)
	if err != nil {
		t.Fatal(err)
	}
	r0, err := fn0.Call()
	if err != nil || len(r0) != 1 {
		t.Fatalf("fileChunk call: %v %v", r0, err)
	}
	if n, _ := r0[0].Int(); n != 42 {
		t.Fatalf("want 42, got %d", n)
	}

	var wg sync.WaitGroup
	for id := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			g := New(WithLibs(LibSafe))
			defer g.Close()
			env := g.NewTable()
			_ = env.Set("tostring", g.Get("tostring"))
			_ = env.Set("n", 100+id)
			_ = env.Set("prefix", "w")
			fn, err := g.LoadChunkEnv(chunk, env)
			if err != nil {
				t.Errorf("worker %d LoadChunkEnv: %v", id, err)
				return
			}
			for range 10 {
				res, err := fn.Call()
				if err != nil {
					t.Errorf("worker %d Call: %v", id, err)
					return
				}
				got, _ := res[0].Str()
				wantSum := (100 + id) * (101 + id) / 2
				want := "w:" + string(itoaBytes(wantSum))
				if got != want {
					t.Errorf("worker %d: want %q, got %q", id, want, got)
					return
				}
			}
		}(id)
	}
	wg.Wait()
}

func itoaBytes(n int) []byte {
	if n == 0 {
		return []byte{'0'}
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return buf[i:]
}

type viewNode struct {
	Kind string
	Line int
}

func (n *viewNode) Tag() string { return n.Kind }

func TestSliceViewLazyAndReadOnly(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if err := RegisterType[viewNode](g); err != nil {
		t.Fatal(err)
	}
	nodes := make([]*viewNode, 50000)
	for i := range nodes {
		nodes[i] = &viewNode{Kind: "ident", Line: i + 1}
	}
	if err := g.Set("getNodes", func() SliceView[*viewNode] {
		return ViewSlice(nodes)
	}); err != nil {
		t.Fatal(err)
	}
	res, err := g.DoString(`
		local v = getNodes()
		assert(#v == 50000)
		assert(v[1]:tag() == "ident")
		assert(v[50000]:tag() == "ident")
		assert(v[0] == nil and v[50001] == nil)
		local ok = pcall(function() v[1] = nil end)
		assert(not ok)
		local c = 0
		for i, n in ipairs(v) do
			c = c + 1
			if i == 5 then break end
		end
		local p = 0
		for i, n in pairs(v) do
			p = p + i
			if i == 4 then break end
		end
		return c, p
	`)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := res[0].Int(); c != 5 {
		t.Fatalf("ipairs count: want 5, got %d", c)
	}
	if p, _ := res[1].Int(); p != 10 {
		t.Fatalf("pairs sum: want 10, got %d", p)
	}

	rows := []viewNode{{Kind: "a", Line: 1}, {Kind: "b", Line: 2}}
	if err := g.Set("rows", ViewSlice(rows)); err != nil {
		t.Fatal(err)
	}
	if err := g.Set("nums", ViewSlice([]int{10, 20, 30})); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DoString(`
		assert(#rows == 2 and rows[2].kind == "b" and rows[2].line == 2)
		assert(table.concat(nums, ",") == "10,20,30")
		local a, b, c = table.unpack(nums)
		assert(a == 10 and b == 20 and c == 30)
	`); err != nil {
		t.Fatal(err)
	}
}

func TestIterSeqAndSeq2DeterministicClose(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()

	closed := 0
	if err := g.Set("countUp", func() iter.Seq[int] {
		return func(yield func(int) bool) {
			defer func() { closed++ }()
			for i := 1; i <= 1000; i++ {
				if !yield(i) {
					return
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}

	closed2 := 0
	if err := g.Set("kvStream", func() iter.Seq2[string, int] {
		return func(yield func(string, int) bool) {
			defer func() { closed2++ }()
			for _, p := range []struct {
				k string
				v int
			}{{"a", 1}, {"b", 2}, {"c", 3}, {"d", 4}} {
				if !yield(p.k, p.v) {
					return
				}
			}
		}
	}); err != nil {
		t.Fatal(err)
	}

	res, err := g.DoString(`
		local sum = 0
		for v in countUp()() do
			sum = sum + v
			if v == 5 then break end
		end
		local ok = pcall(function()
			for v in countUp()() do
				if v == 2 then error("boom") end
			end
		end)
		assert(not ok)

		local keys, total = "", 0
		for k, v in kvStream()() do
			keys = keys .. k
			total = total + v
			if k == "b" then break end
		end
		local pkeys = ""
		for k, v in pairs(kvStream()) do
			pkeys = pkeys .. k
		end
		return sum, keys, total, pkeys
	`)
	if err != nil {
		t.Fatal(err)
	}
	if sum, _ := res[0].Int(); sum != 15 {
		t.Fatalf("sum: want 15, got %d", sum)
	}
	if ks, _ := res[1].Str(); ks != "ab" {
		t.Fatalf("keys: want 'ab', got %q", ks)
	}
	if tot, _ := res[2].Int(); tot != 3 {
		t.Fatalf("total: want 3, got %d", tot)
	}
	if pks, _ := res[3].Str(); pks != "abcd" {
		t.Fatalf("pairs keys: want 'abcd', got %q", pks)
	}
	if closed != 2 {
		t.Fatalf("iter.Seq closer: want 2 deterministic closes, got %d", closed)
	}
	if closed2 != 2 {
		t.Fatalf("iter.Seq2 closer: want 2 closes (1 break + 1 full pairs), got %d", closed2)
	}
}

func TestCompileNamedChunkNameAndExecution(t *testing.T) {
	chunk, err := CompileNamed("local x = 20\nreturn x + 22, debug.getinfo(1, 'S').source", "my.lua")
	if err != nil {
		t.Fatal(err)
	}
	g := New()
	defer g.Close()
	fn, err := g.LoadChunk(chunk)
	if err != nil {
		t.Fatal(err)
	}
	res, err := fn.Call()
	if err != nil || len(res) != 2 {
		t.Fatalf("Call: %v, %v", res, err)
	}
	if n, ok := res[0].Int(); !ok || n != 42 {
		t.Fatalf("want 42, got %v", res[0])
	}
	if src, ok := res[1].Str(); !ok || src != "@my.lua" {
		t.Fatalf("want @my.lua, got %q", src)
	}

	errChunk, err := CompileNamed("local a = 1\nerror('boom')", "my.lua")
	if err != nil {
		t.Fatal(err)
	}
	errFn, err := g.LoadChunk(errChunk)
	if err != nil {
		t.Fatal(err)
	}
	_, err = errFn.Call()
	if err == nil {
		t.Fatal("expected error from chunk")
	}
	var le *Error
	if !errors.As(err, &le) {
		t.Fatalf("want *Error, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "my.lua:2: boom") {
		t.Fatalf("want my.lua:2: boom in error, got %q", err.Error())
	}
	if !strings.Contains(le.Traceback, "my.lua:2") {
		t.Fatalf("want my.lua:2 in traceback, got %q", le.Traceback)
	}

	if _, err := CompileNamed("local = 1", "my.lua"); !errors.Is(err, ErrSyntax) || !strings.Contains(err.Error(), "my.lua:1") {
		t.Fatalf("want syntax error at my.lua:1, got %v", err)
	}
}

func TestSliceViewLen(t *testing.T) {
	var nilSlice []int
	if got := ViewSlice(nilSlice).Len(); got != 0 {
		t.Fatalf("nil slice len: want 0, got %d", got)
	}
	if got := ViewSlice([]int{}).Len(); got != 0 {
		t.Fatalf("empty slice len: want 0, got %d", got)
	}
	if got := ViewSlice([]string{"a", "b", "c"}).Len(); got != 3 {
		t.Fatalf("string slice len: want 3, got %d", got)
	}
	if got := ViewSlice([]*viewNode{{Kind: "a"}, {Kind: "b"}}).Len(); got != 2 {
		t.Fatalf("pointer slice len: want 2, got %d", got)
	}
}

func TestWithoutEnvOption(t *testing.T) {
	t.Setenv("LUA_PATH_5_5", "/custom/lua/?.lua")
	t.Setenv("LUA_CPATH_5_5", "/custom/c/?.so")
	t.Setenv("LUA_INIT_5_5", "env_init_marker = 1")

	gNoEnv := New(WithoutEnv())
	defer gNoEnv.Close()
	if !gNoEnv.registry.getStr(gNoEnv.intern("LUA_NOENV")).Truthy() {
		t.Fatal("WithoutEnv did not set LUA_NOENV")
	}
	res, err := gNoEnv.DoString("return package.path, package.cpath, env_init_marker")
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := res[0].Str(); p != pkgPath {
		t.Fatalf("WithoutEnv package.path: want %q, got %q", pkgPath, p)
	}
	if cp, _ := res[1].Str(); cp != pkgCPath {
		t.Fatalf("WithoutEnv package.cpath: want %q, got %q", pkgCPath, cp)
	}
	if !res[2].IsNil() {
		t.Fatalf("WithoutEnv env_init_marker: want nil, got %v", res[2])
	}

	gDef := New()
	defer gDef.Close()
	if gDef.registry.getStr(gDef.intern("LUA_NOENV")).Truthy() {
		t.Fatal("default New unexpectedly set LUA_NOENV")
	}
	res, err = gDef.DoString("return package.path, package.cpath")
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := res[0].Str(); p != "/custom/lua/?.lua" {
		t.Fatalf("default package.path: want /custom/lua/?.lua, got %q", p)
	}
	if cp, _ := res[1].Str(); cp != "/custom/c/?.so" {
		t.Fatalf("default package.cpath: want /custom/c/?.so, got %q", cp)
	}
}

func TestMathCeilFastAndSlowPaths(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	_, err := g.DoString(`
		local function checkInt(x, want)
			local r = math.ceil(x)
			assert(r == want, "ceil(" .. tostring(x) .. ") = " .. tostring(r) .. ", want " .. tostring(want))
			assert(math.type(r) == "integer", "ceil(" .. tostring(x) .. ") type = " .. tostring(math.type(r)))
		end
		checkInt(0, 0)
		checkInt(1, 1)
		checkInt(-1, -1)
		checkInt(42, 42)
		checkInt(-42, -42)
		checkInt(math.maxinteger, math.maxinteger)
		checkInt(math.mininteger, math.mininteger)

		checkInt(0.0, 0)
		checkInt(0.1, 1)
		checkInt(1.0, 1)
		checkInt(1.5, 2)
		checkInt(2.999999999, 3)
		checkInt(1e-300, 1)

		checkInt(-0.0, 0)
		checkInt(-0.1, 0)
		checkInt(-0.9, 0)
		checkInt(-1.0, -1)
		checkInt(-1.1, -1)
		checkInt(-1.5, -1)
		checkInt(-2.9, -2)
		checkInt(-1e-300, 0)

		checkInt(4611686018427387904.0, 1 << 62)
		checkInt(-4611686018427387904.0, -(1 << 62))
		checkInt(4611686018427387904.0 + 1024.0, (1 << 62) + 1024)
		checkInt(-4611686018427387904.0 - 1024.0, -(1 << 62) - 1024)
		checkInt(-9223372036854775808.0, math.mininteger)

		local big = math.ceil(9223372036854775808.0)
		assert(big == 9223372036854775808.0 and math.type(big) == "float")

		local p30 = math.ceil(1e30)
		assert(p30 == 1e30 and math.type(p30) == "float")
		local n30 = math.ceil(-1e30)
		assert(n30 == -1e30 and math.type(n30) == "float")

		local nan = math.ceil(0 / 0)
		assert(nan ~= nan and math.type(nan) == "float")
		assert(math.ceil(math.huge) == math.huge and math.type(math.ceil(math.huge)) == "float")
		assert(math.ceil(-math.huge) == -math.huge and math.type(math.ceil(-math.huge)) == "float")

		checkInt("2.3", 3)
		checkInt("-2.3", -2)
		local s30 = math.ceil("1e30")
		assert(s30 == 1e30 and math.type(s30) == "float")
		assert(math.ceil(1.2, "extra") == 2)

		assert(not pcall(math.ceil))
		assert(not pcall(math.ceil, "nope"))
		assert(not pcall(math.ceil, {}))
	`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestPackageLoadlibAbsent(t *testing.T) {
	g := New()
	defer g.Close()
	res, err := g.DoString(`return package.loadlib("x", "y")`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("want 3 results, got %d: %v", len(res), res)
	}
	if !res[0].IsNil() {
		t.Fatalf("result 1: want nil, got %v", res[0])
	}
	msg, ok := res[1].Str()
	if !ok || !strings.Contains(msg, "dynamic libraries not enabled") {
		t.Fatalf("result 2: unexpected message %q", msg)
	}
	where, ok := res[2].Str()
	if !ok || where != "absent" {
		t.Fatalf("result 3: want 'absent', got %q", where)
	}
	if _, err := g.DoString(`assert(not pcall(package.loadlib)) assert(not pcall(package.loadlib, "x"))`); err != nil {
		t.Fatal(err)
	}
}

func TestStdlibBatchBEdgeCases(t *testing.T) {
	t.Run("string_char_and_len", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		_, err := g.DoString(`
			assert(string.char() == "")
			assert(string.char(0) == "\0")
			assert(string.char(65, 66, 67) == "ABC")
			assert(string.char(255) == "\255")
			assert(string.char("65") == "A")
			local bytes = {}
			for i = 1, 80 do bytes[i] = 65 + (i % 26) end
			local long = string.char(table.unpack(bytes))
			assert(#long == 80 and string.byte(long, 1) == 66 and string.byte(long, 80) == 67)
			assert(not pcall(string.char, -1))
			assert(not pcall(string.char, 256))
			assert(not pcall(string.char, 1.5))
			assert(not pcall(string.char, "bad"))

			assert(string.len("") == 0)
			assert(string.len("hello") == 5)
			assert(string.len("a\0b\0") == 4)
			assert(string.len(12345) == 5)
			assert(string.len(-0.5) == 4)
			assert(not pcall(string.len))
			assert(not pcall(string.len, {}))
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("table_concat_invalid_element", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		_, err := g.DoString(`
			assert(table.concat({"a", 1, 2.5}, "-") == "a-1-2.5")
			assert(table.concat({"a", "b"}, ",", 3, 2) == "")

			local cases = {
				{{"a", true, "c"}, nil, nil, nil, "invalid value (boolean) at index 2 in table for 'concat'"},
				{{"a", {}, "c"}, nil, nil, nil, "invalid value (table) at index 2 in table for 'concat'"},
				{{"a", nil, "c"}, ",", 1, 3, "invalid value (nil) at index 2 in table for 'concat'"},
			}
			for _, c in ipairs(cases) do
				local ok, msg = pcall(table.concat, c[1], c[2], c[3], c[4])
				assert(not ok and string.find(msg, c[5], 1, true), tostring(msg))
			end

			local proxy = setmetatable({}, {
				__len = function() return 2 end,
				__index = function(_, k) return k == 1 and "ok" or function() end end,
			})
			local ok, msg = pcall(table.concat, proxy, ",")
			assert(not ok and string.find(msg, "invalid value (function) at index 2 in table for 'concat'", 1, true), tostring(msg))
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("io_lines_temp_file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "lines.txt")
		if err := os.WriteFile(path, []byte("alpha\nbeta\n42\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		g := New()
		defer g.Close()
		if err := g.Set("path", path); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("missing", filepath.Join(dir, "missing.txt")); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`
			local got = {}
			for line in io.lines(path) do
				got[#got + 1] = line
			end
			assert(#got == 3 and got[1] == "alpha" and got[2] == "beta" and got[3] == "42")

			local keep = {}
			for line in io.lines(path, "L") do
				keep[#keep + 1] = line
			end
			assert(#keep == 3 and keep[1] == "alpha\n" and keep[2] == "beta\n" and keep[3] == "42\n")

			local pairsOut = {}
			for a, b in io.lines(path, 2, "l") do
				pairsOut[#pairsOut + 1] = a .. ":" .. tostring(b)
			end
			assert(#pairsOut == 3 and pairsOut[1] == "al:pha" and pairsOut[2] == "be:ta" and pairsOut[3] == "42:")

			assert(not pcall(io.lines, missing))
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("debug_gethook_roundtrip", func(t *testing.T) {
		g := New()
		defer g.Close()
		_, err := g.DoString(`
			assert(debug.gethook() == nil)
			local fn = function() end
			debug.sethook(fn, "crl", 5)
			local h, mask, cnt = debug.gethook()
			assert(h == fn and mask == "crl" and cnt == 5)

			debug.sethook(fn, "l")
			h, mask, cnt = debug.gethook()
			assert(h == fn and mask == "l" and cnt == 0)

			debug.sethook()
			assert(debug.gethook() == nil)

			local co = coroutine.create(function() end)
			assert(debug.gethook(co) == nil)
			debug.sethook(co, fn, "cr", 3)
			h, mask, cnt = debug.gethook(co)
			assert(h == fn and mask == "cr" and cnt == 3)
			debug.sethook(co)
			assert(debug.gethook(co) == nil)
		`)
		if err != nil {
			t.Fatal(err)
		}
	})
}
