package oboro

import (
	"math"
	"testing"
)

func TestInspectCallback(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var frames [4]Frame
	var locals [4]Local
	if Frames(g, frames[:]) != 0 || Locals(g, 0, locals[:]) != 0 {
		t.Fatal("idle state has active frames")
	}
	calls := 0
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		calls++
		s := L.State()
		before := g.budget
		if Frames(s, nil) != 0 || Frames(s, frames[:1]) != 1 || Frames(s, frames[:]) != 3 {
			t.Fatalf("stack: %+v", frames)
		}
		if got := frames[0]; got.Kind != KGoFn || got.Source != "[Go]" || got.Name != "probe" || got.PC != -1 || got.Op != "" {
			t.Errorf("host: %+v", got)
		}
		if got := frames[1]; got.Kind != KLuaFn || got.LineDefined != 1 || got.Line != 5 || got.Name != "lookup" || got.Op != "CALL" || got.Source != "rule.lua" || got.TailCall {
			t.Errorf("caller: %+v", got)
		}
		if got := frames[2]; got.LineDefined != 0 || got.Line != 9 || got.Source != "rule.lua" || got.Name != "" {
			t.Errorf("chunk: %+v", got)
		}
		for _, level := range []int{math.MinInt, -1, 0, 3, math.MaxInt} {
			if n := Locals(s, level, locals[:]); n != 0 {
				t.Errorf("level %d: %+v", level, locals[:n])
			}
		}
		if Locals(s, 1, nil) != 0 || Locals(s, 1, locals[:1]) != 1 || Locals(s, 1, locals[:]) != 3 ||
			locals[0] != (Local{"n", mkInt(11)}) || locals[1] != (Local{"i", mkInt(1)}) ||
			locals[2] != (Local{"n", mkInt(12)}) {
			t.Errorf("locals: %+v", locals)
		}
		if g.budget != before {
			t.Errorf("budget changed from %d to %d", before, g.budget)
		}
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	fn, err := g.LoadNamed(`local function lookup(n)
		do local gone = 9 end
		for i=1,1 do
			local n = n + i
			probe()
		end
		return n
	end
	local answer = lookup(11)
	return answer, debug`, "rule.lua")
	if err != nil {
		t.Fatal(err)
	}
	v, err := fn.Call()
	if err != nil || len(v) != 2 || v[0] != mkInt(11) || !v[1].IsNil() || calls != 1 || Frames(g, frames[:]) != 0 {
		t.Fatal(v, err, calls)
	}
}

func TestInspectHook(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var saved Value
	var frames [3]Frame
	seen := false
	g.SetHook(HookCount, 1, func(h HookInfo) error {
		n := Frames(g, frames[:])
		if n == 0 || frames[0].Kind != KLuaFn || frames[0].Line != h.Line || frames[0].Op == "" {
			t.Fatalf("hook %+v, stack %+v", h, frames[:n])
		}
		if h.Line == 3 {
			var locals [2]Local
			if n != 1 || !frames[0].TailCall || frames[0].Name != "" || frames[0].Source != "[string]" ||
				Locals(g, 0, locals[:]) != 1 || locals[0].Name != "row" {
				t.Fatalf("stack %+v, locals %+v", frames[:n], locals)
			}
			saved = locals[0].Value
			seen = true
		}
		return nil
	})
	v, err := g.DoString(`local function get()
		local row = {n=42}
		return row.n
	end
	return get()`)
	g.RemoveHook()
	if err != nil || !seen || len(v) != 1 || v[0] != mkInt(42) {
		t.Fatal(v, err, seen)
	}
	if row, ok := saved.Table(); !ok || row.Get("n") != mkInt(42) {
		t.Fatal(saved)
	}
}

func TestInspectLuaHookCaller(t *testing.T) {
	g := New()
	defer g.Close()
	calls := 0
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		calls++
		var stack [4]Frame
		var locals [2]Local
		n := Frames(g, stack[:])
		if n != 3 || stack[0].Name != "probe" || stack[1].Kind != KLuaFn || stack[1].Line != 4 || stack[2].Line != 6 {
			t.Errorf("stack %+v", stack[:n])
		}
		if m := Locals(g, 1, locals[:]); m != 1 || locals[0] != (Local{"marker", mkInt(42)}) {
			t.Errorf("hook locals %+v", locals[:m])
		}
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	v, err := g.DoString(`debug.sethook(function()
		local marker = 42
		debug.sethook()
		probe()
	end, "l")
	return 17`)
	if err != nil || len(v) != 1 || v[0] != mkInt(17) || calls != 1 {
		t.Fatal(v, err, calls)
	}
}

func TestInspectGoCallbackAsLuaHook(t *testing.T) {
	g := New()
	defer g.Close()
	calls := 0
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		calls++
		var stack [3]Frame
		if n := Frames(g, stack[:]); n != 2 || stack[0].Kind != KGoFn || stack[0].Name != "probe" || stack[1].Line != 2 {
			t.Errorf("stack %+v", stack[:n])
		}
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DoString("debug.sethook(probe, 'l')\nreturn 1"); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestInspectReentrantHook(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var frames [4]Frame
	var locals [2]Local
	calls := 0
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		calls++
		if n := Frames(g, frames[:]); n != 3 || frames[1].Source != "inner" || frames[2].Source != "outer" {
			t.Errorf("nested stack %+v", frames[:n])
		}
		if n := Locals(g, 2, locals[:]); n != 1 || locals[0] != (Local{"x", mkInt(41)}) {
			t.Errorf("outer locals %+v", locals[:n])
		}
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	inner, err := g.Load("probe()", "=inner")
	if err != nil {
		t.Fatal(err)
	}
	outer, err := g.Load("local x = 41\nreturn x + 1", "=outer")
	if err != nil {
		t.Fatal(err)
	}
	g.SetHook(HookLine, 0, func(info HookInfo) error {
		if info.Line != 2 {
			return nil
		}
		g.RemoveHook()
		_, err := inner.Call()
		if n := Frames(g, frames[:]); n != 1 || frames[0].Source != "outer" {
			t.Errorf("restored stack %+v", frames[:n])
		}
		return err
	})
	v, err := outer.Call()
	if err != nil || len(v) != 1 || v[0] != mkInt(42) || calls != 1 || Frames(g, frames[:]) != 0 {
		t.Fatal(v, err, calls)
	}
}

func TestInspectSampleLoop(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var sample SampleInfo
	check := func(level int) {
		t.Helper()
		var stack [4]Frame
		n := Frames(g, stack[:])
		if n <= level || stack[level].PC != sample.PC || stack[level].Line != sample.Line {
			t.Fatalf("sample %+v, stack %+v", sample, stack[:n])
		}
		var locals [2]Local
		if n := Locals(g, level, locals[:]); n != 1 || locals[0].Name != "i" {
			t.Fatalf("locals at %+v: %+v", sample, locals[:n])
		}
	}
	if err := g.Set("probe", GoFn(func(*Thread) int {
		check(2)
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	inner, err := g.Load("probe()", "=inner")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	g.SetSampleHook(5, func(in SampleInfo) error {
		sample = in
		count++
		check(0)
		_, err := inner.Call()
		check(0)
		return err
	})
	v, err := g.DoString("local i = 0\nwhile i < 50 do\n i = i + 1\nend\nreturn i")
	if err != nil || count == 0 || len(v) != 1 || v[0] != mkInt(50) {
		t.Fatal(v, err, count)
	}
}

func TestInspectCoroutine(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var frames [4]Frame
	var locals [2]Local
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		if n := Frames(g, frames[:]); n != 2 || frames[1].Op != "TAILCALL" || frames[1].Source != "co" {
			t.Fatalf("stack %+v", frames[:n])
		}
		if n := Locals(g, 1, locals[:]); n != 1 || locals[0] != (Local{"n", mkInt(42)}) {
			t.Fatalf("locals %+v", locals[:n])
		}
		L.Push(locals[0].Value)
		return 1
	})); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("local n = coroutine.yield(1) return probe()", "=co")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := co.Resume(); err != nil || Frames(g, frames[:]) != 0 {
		t.Fatal(err)
	}
	v, err := co.Resume(42)
	if err != nil || len(v) != 1 || v[0] != mkInt(42) || !co.Done() {
		t.Fatal(v, err)
	}
}

func TestInspectStripped(t *testing.T) {
	g := New(WithBinaryChunks())
	defer g.Close()
	var frames [3]Frame
	var locals [1]Local
	if err := g.Set("probe", GoFn(func(L *Thread) int {
		if Frames(g, frames[:]) != 2 || frames[1].Line != 0 || frames[1].PC < 0 || frames[1].Op != "CALL" || Locals(g, 1, locals[:]) != 0 {
			t.Fatal(frames, locals)
		}
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("local n = 42 probe() return n", "=plain")
	if err != nil {
		t.Fatal(err)
	}
	v, err := g.DoString(string(dumpProto(fn.v.lfn().p, true)))
	if err != nil || len(v) != 1 || v[0] != mkInt(42) || frames[0].Kind != KGoFn {
		t.Fatal(v, err)
	}
}

func TestInstructionNames(t *testing.T) {
	seen := make(map[string]bool)
	for op, name := range instructionNames {
		if name == "" || seen[name] {
			t.Fatalf("opcode %d: %q", op, name)
		}
		seen[name] = true
	}
}
