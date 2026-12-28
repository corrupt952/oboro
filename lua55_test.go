package oboro

import (
	"strings"
	"testing"
)

func TestLua55Features(t *testing.T) {
	g := New()
	defer g.Close()

	res, err := g.DoString(`return _VERSION`)
	if err != nil || len(res) != 1 || res[0].String() != "Lua 5.5" {
		t.Fatalf("_VERSION = %v, %v", res, err)
	}

	mustInt := func(v Value) int64 {
		t.Helper()
		n, ok := v.Int()
		if !ok {
			t.Fatalf("expected int, got %v", v)
		}
		return n
	}

	res, err = g.DoString(`
		local env = {}
		local f = assert(load([[
			global x = 10
			global <const> y, z = 20, 30
			global function add(a) return x + y + z + a end
			return add(5)
		]], "=g", "t", env))
		return f(), env.x, env.y, env.z
	`)
	if err != nil || len(res) != 4 || mustInt(res[0]) != 65 || mustInt(res[1]) != 10 || mustInt(res[2]) != 20 || mustInt(res[3]) != 30 {
		t.Fatalf("global decl = %v, %v", res, err)
	}

	_, err = g.DoString(`
		local env = {x = 1}
		assert(load("global x = 2", "=g", "t", env))()
	`)
	if err == nil || !strings.Contains(err.Error(), "global 'x' already defined") {
		t.Fatalf("expected redef error, got %v", err)
	}

	chunk, err := Compile(`global input; global answer = input * 2; return answer`, "=chunk")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	for _, tc := range []struct{ in, want int64 }{{21, 42}, {10, 20}} {
		env := g.NewTable()
		env.Set("input", tc.in)
		fn, err := g.LoadChunkEnv(chunk, env)
		if err != nil {
			t.Fatalf("LoadChunkEnv: %v", err)
		}
		out, err := g.Call(fn)
		if err != nil || len(out) != 1 || mustInt(out[0]) != tc.want {
			t.Fatalf("in=%d: got %v, %v", tc.in, out, err)
		}
		if _, err := g.Call(fn); err == nil || !strings.Contains(err.Error(), "global 'answer' already defined") {
			t.Fatalf("expected redef on reuse of same env, got %v", err)
		}
	}

	res, err = g.DoString(`
		local function va(a, ...args)
			return a, args.n, args[1], args[2], args[3]
		end
		local a, n, v1, v2, v3 = va("h", 1, nil, 3)
		assert(a == "h" and n == 3 and v1 == 1 and v2 == nil and v3 == 3)

		assert(load("for i = 1, 3 do i = 2 end") == nil)
		assert(load("for k, v in pairs({}) do k = 2 end") == nil)

		local t = table.create(8, 2)
		assert(type(t) == "table" and #t == 0)

		local s, e = utf8.offset("a\u{3042}b", 2, 1)
		assert(s == 2 and e == 4)

		local old = collectgarbage("param", "pause", 260)
		assert(type(old) == "number" and collectgarbage("param", "pause") == 260)
		assert(not pcall(collectgarbage, "setpause", 200))

		assert(select("#", pairs({})) == 4)

		local mt = {__lt = function(x, y) return x[1] < y[1] end}
		local x, y = setmetatable({1}, mt), setmetatable({2}, mt)
		assert(x < y and not pcall(function() return x <= y end))

		local ok, msg = pcall(error, nil)
		assert(not ok and msg == "<no error object>")

		local closed = false
		local co = coroutine.create(function()
			local _ <close> = setmetatable({}, {__close = function() closed = true end})
			coroutine.close()
			error("unreachable")
		end)
		local rok = coroutine.resume(co)
		assert(rok and closed and coroutine.status(co) == "dead")
		assert(not pcall(coroutine.close))

		return "ok"
	`)
	if err != nil || len(res) != 1 || res[0].String() != "ok" {
		t.Fatalf("Lua 5.5 features check failed: %v, %v", res, err)
	}
}

func TestShapedRecordLiteralsAndEviction(t *testing.T) {
	g := New(WithBinaryChunks())
	defer g.Close()

	res, err := g.DoString(`
		local function mk(a, b)
			return { text = a, start = b, finish = b + #a, comment = false }
		end
		local tok = mk("Color", 10)
		assert(tok.text == "Color" and tok.start == 10 and tok.finish == 15 and tok.comment == false)
		tok.start = 20
		assert(tok.start == 20)
		-- nil field stays absent for pairs/next
		local opt = { a = 1, b = nil, c = 3 }
		local seen = {}
		for k, v in pairs(opt) do seen[k] = v end
		assert(seen.a == 1 and seen.b == nil and seen.c == 3)
		-- dump/undump round-trip of shaped record literal
		local d = string.dump(mk)
		local mk2 = assert(load(d))
		local tok2 = mk2("View", 4)
		assert(tok2.text == "View" and tok2.finish == 8)
		-- growing site demotes cleanly without losing fields
		local function grow(i)
			local r = { a = i, b = i + 1 }
			r.extra = i * 2
			return r
		end
		local last
		for i = 1, 30 do last = grow(i) end
		assert(last.a == 30 and last.b == 31 and last.extra == 60)
		return tok, tok2, last
	`)
	if err != nil || len(res) != 3 {
		t.Fatalf("shaped literals failed: %v, %v", res, err)
	}
	if tb, ok := res[0].Table(); !ok || !tb.isShaped() {
		t.Fatalf("expected literal record table to be shaped")
	}
	if tb, ok := res[1].Table(); !ok || !tb.isShaped() {
		t.Fatalf("expected undumped literal record table to be shaped")
	}
	if tb, ok := res[2].Table(); !ok || tb.isShaped() {
		t.Fatalf("expected grown record table to demote to plain nodes")
	}

	chunk, err := Compile(`return { kind = "ref", name = "Color", start = 1 }`, "=sh")
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	for range 3 {
		g2 := New()
		fn, err := g2.LoadChunk(chunk)
		if err != nil {
			g2.Close()
			t.Fatalf("LoadChunk: %v", err)
		}
		out, err := fn.Call()
		if err != nil || len(out) != 1 {
			g2.Close()
			t.Fatalf("Call: %v, %v", out, err)
		}
		tb, ok := out[0].Table()
		if !ok || !tb.isShaped() || tb.Get("name").String() != "Color" {
			g2.Close()
			t.Fatalf("expected shaped table from CompiledChunk, got %v", out[0])
		}
		g2.Close()
	}

	res, err = g.DoString(`
		local t = table.create(0, 2000)
		local keys = {}
		for i = 1, 2000 do
			local k = "key_" .. i
			keys[i] = k
			t[k] = i
		end
		for i = 1, 2000, 3 do t[keys[i]] = nil end
		for i = 1, 2000, 3 do t[keys[i]] = i * 10 end
		for i = 2001, 2500 do t["extra_" .. i] = i end
		local n, sum = 0, 0
		for k, v in pairs(t) do n = n + 1; sum = sum + v end
		return n, sum
	`)
	if err != nil || len(res) != 2 {
		t.Fatalf("eviction stress failed: %v, %v", res, err)
	}
	n, _ := res[0].Int()
	if n != 2500 {
		t.Fatalf("expected 2500 keys, got %d", n)
	}
}

func TestHostRawTableAndMemoryLimitAPIs(t *testing.T) {
	g := New()
	defer g.Close()

	kText, _ := g.ToValue("text")
	kStart, _ := g.ToValue("start")
	vText, _ := g.ToValue("Color")
	vStart, _ := g.ToValue(int64(42))

	list := g.NewTableCap(10, 0)
	for i := int64(1); i <= 10; i++ {
		tok := g.NewTableCap(0, 4)
		if err := tok.RawSet(kText, vText); err != nil {
			t.Fatalf("RawSet text: %v", err)
		}
		if err := tok.RawSet(kStart, vStart); err != nil {
			t.Fatalf("RawSet start: %v", err)
		}
		list.RawSetInt(i, tok.Value())
	}
	if list.Len() != 10 {
		t.Fatalf("list.Len() = %d, want 10", list.Len())
	}
	first, ok := list.RawGetInt(1).Table()
	if !ok {
		t.Fatalf("expected table at index 1")
	}
	if first.RawGet(kText).String() != "Color" {
		t.Fatalf("RawGet text = %q", first.RawGet(kText).String())
	}
	if s, ok := first.RawGet(kStart).Int(); !ok || s != 42 {
		t.Fatalf("RawGet start = %v, %v", s, ok)
	}
	if err := first.RawSet(Nil, vText); err == nil {
		t.Fatalf("expected error on nil key RawSet")
	}

	g.SetMemoryLimit(g.UsedMemory() + 256*1024)
	_, err := g.DoString(`local t = {}; for i = 1, 100000 do t[i] = string.rep("x", 64) end`)
	if err == nil {
		t.Fatalf("expected memory limit error")
	}
	g.SetMemoryLimit(0)
	res, err := g.DoString(`local t = {}; for i = 1, 5000 do t[i] = string.rep("x", 64) end; return #t`)
	if err != nil || len(res) != 1 {
		t.Fatalf("after clearing limit: %v, %v", res, err)
	}
	if n, _ := res[0].Int(); n != 5000 {
		t.Fatalf("expected 5000, got %d", n)
	}
}
