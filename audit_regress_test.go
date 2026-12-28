package oboro

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAuditSliceViewAndRefPairsNegativeKeyDoS(t *testing.T) {
	t.Run("SliceView negative and out-of-range key", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithStepLimit(5000))
		defer g.Close()
		if err := g.Set("v", ViewSlice([]int{10, 20, 30})); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`local f, s = pairs(v); f(s, -1000000000000)`)
		if err == nil || !strings.Contains(err.Error(), "invalid key to 'next'") {
			t.Fatalf("expected invalid key error, got %v", err)
		}
		_, err = g.DoString(`local f, s = pairs(v); f(s, 99)`)
		if err == nil || !strings.Contains(err.Error(), "invalid key to 'next'") {
			t.Fatalf("expected invalid key error for > len, got %v", err)
		}
		res, err := g.DoString(`local f, s = pairs(v); return f(s, 3)`)
		if err != nil || len(res) != 1 || !res[0].IsNil() {
			t.Fatalf("expected nil at end, got %v, %v", res, err)
		}
	})

	t.Run("SliceView nil-skipping charges steps", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithStepLimit(200))
		defer g.Close()
		nils := make([]any, 50000)
		if err := g.Set("v", ViewSlice(nils)); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`local f, s = pairs(v); f(s, nil)`)
		if !errors.Is(err, ErrStepLimit) {
			t.Fatalf("expected ErrStepLimit, got %v", err)
		}
	})

	t.Run("ToRef slice negative key and step limit", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithStepLimit(5000))
		defer g.Close()
		xs := []int{1, 2, 3}
		if err := g.SetRef("r", &xs); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`local f, s = pairs(r); f(s, -1000000000000)`)
		if err == nil || !strings.Contains(err.Error(), "invalid key to 'next'") {
			t.Fatalf("expected invalid key error, got %v", err)
		}
		nils := make([]any, 50000)
		g2 := New(WithLibs(LibSafe), WithStepLimit(200))
		defer g2.Close()
		if err := g2.SetRef("r", &nils); err != nil {
			t.Fatal(err)
		}
		_, err = g2.DoString(`local f, s = pairs(r); f(s, nil)`)
		if !errors.Is(err, ErrStepLimit) {
			t.Fatalf("expected ErrStepLimit, got %v", err)
		}
	})
}

func TestAuditHoldKGoFnGCNoUAF(t *testing.T) {
	g := New()
	defer g.Close()

	_, err := g.DoString(`
		weak = setmetatable({}, {__mode = "v"})
		function register(y)
			weak[1] = y
		end
	`)
	if err != nil {
		t.Fatal(err)
	}

	func() {
		y := g.NewTable()
		x := g.NewTable()
		x.RawSetInt(1, y.Value())
		if _, err := g.Call("register", y); err != nil {
			t.Fatal(err)
		}
		fn := mkGoFn("cap", func(L *Thread) int { return 0 })
		fn.gfn().ups = []Value{mkTable(x), mkTable(y)}
		g.hold(fn)
		_ = fn
		_ = y
		_ = x
	}()

	for range 5 {
		runtime.GC()
		if _, err := g.DoString(`collectgarbage("collect")`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAuditCheckGlobalStackGrowth(t *testing.T) {
	g := New()
	defer g.Close()
	res, err := g.DoString(`
		local function grow(n)
			if n <= 0 then return nil end
			local a, b, c, d, e, f, g, h = 1, 2, 3, 4, 5, 6, 7, 8
			return grow(n - 1)
		end
		local env = setmetatable({}, {
			__index = function()
				return grow(200)
			end,
		})
		local _ENV = env
		global x = 42
		return x
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].String() != "42" {
		t.Fatalf("expected 42, got %v", res)
	}
}

func TestAuditRecordShapeNoSpeculativeEval(t *testing.T) {
	g := New()
	defer g.Close()

	res, err := g.DoString(`
		local n = 0
		local function bump() n = n + 1 end
		local t = { [(bump() or true) and "a"] = 1, [1] = 2 }
		return n, t.a, t[1]
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || res[0].String() != "1" || res[1].String() != "1" || res[2].String() != "2" {
		t.Fatalf("expected 1, 1, 2; got %v", res)
	}

	res, err = g.DoString(`
		local log = {}
		local function f(x) log[#log+1] = x; return x end
		local t = { a = f(1), [(f(2) or true) and "b"] = f(3) }
		return table.concat(log, ","), t.a, t.b
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 || res[0].String() != "1,2,3" || res[1].String() != "1" || res[2].String() != "3" {
		t.Fatalf("expected 1,2,3, 1, 3; got %v", res)
	}
}

func TestAuditSelfCoroutineCloseYield(t *testing.T) {
	g := New()
	defer g.Close()

	res, err := g.DoString(`
		local log = {}
		local co = coroutine.create(function()
			local x <close> = setmetatable({}, {__close = function() log[#log+1] = "outer" end})
			local y <close> = setmetatable({}, {__close = function() log[#log+1] = "inner"; coroutine.yield("y") end})
			coroutine.close()
		end)
		local ok, msg = coroutine.resume(co)
		return ok, msg, coroutine.status(co), table.concat(log, ",")
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 4 {
		t.Fatalf("expected 4 results, got %v", res)
	}
	if res[0].Truthy() {
		t.Fatalf("expected resume false, got true")
	}
	if !strings.Contains(res[1].String(), "attempt to yield across a C-call boundary") {
		t.Fatalf("unexpected error: %v", res[1])
	}
	if res[2].String() != "dead" {
		t.Fatalf("expected status dead, got %v", res[2])
	}
	if res[3].String() != "inner,outer" {
		t.Fatalf("expected both close handlers inner,outer, got %v", res[3])
	}
}

func TestAuditLua55GlobalScoping(t *testing.T) {
	g := New()
	defer g.Close()

	res, err := g.DoString(`
		_G.gx = 99
		local gx = 1
		local a
		do
			global *
			a = gx
		end
		local b, c
		do
			global gx
			b = gx
			local gx = 2
			c = gx
		end
		return a, b, c, gx
	`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 4 || res[0].String() != "1" || res[1].String() != "99" || res[2].String() != "2" || res[3].String() != "1" {
		t.Fatalf("unexpected shadowing results: %v", res)
	}

	if _, err := g.Load(`global x; global y = y`, "t"); err == nil || !strings.Contains(err.Error(), "variable 'y' not declared") {
		t.Fatalf("expected undeclared 'y' error, got %v", err)
	}

	_, err = g.DoString(`global <const> gx2 = (function() gx2 = 2; return 3 end)()`)
	if err == nil || !strings.Contains(err.Error(), "global 'gx2' already defined") {
		t.Fatalf("expected already defined error, got %v", err)
	}

	res, err = g.DoString(`global function rec_f() return rec_f end; return rec_f() == rec_f`)
	if err != nil || len(res) != 1 || !res[0].Truthy() {
		t.Fatalf("expected true, got %v, %v", res, err)
	}

	if _, err := g.Load(`local <const> _ENV = "hello"; global <const> x; x = 1`, "t"); err == nil || !strings.Contains(err.Error(), "attempt to assign to const variable 'x'") {
		t.Fatalf("expected const assign error, got %v", err)
	}

	_, err = g.DoString(`local <const> _ENV = "hello"; global byte = 1`)
	if err == nil || !strings.Contains(err.Error(), "global 'byte' already defined") {
		t.Fatalf("expected already defined error on string _ENV, got %v", err)
	}

	_, err = g.DoString(`local <const> _ENV = 1; global x = 1`)
	if err == nil || !strings.Contains(err.Error(), "attempt to index") {
		t.Fatalf("expected attempt to index error, got %v", err)
	}
}

func TestAuditUndumpCorruptedShapes(t *testing.T) {
	g := New(WithBinaryChunks(), WithMemoryLimit(1<<20))
	defer g.Close()

	res, err := g.DoString(`return string.dump(function() return {a = 1, b = 2} end)`)
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(res[0].String())
	for i := len(raw) - 1; i >= 0 && i >= len(raw)-40; i-- {
		mut := append([]byte(nil), raw...)
		mut[i] = 0xff
		_, _ = g.Load(string(mut), "corrupt")
	}

	res2, err := g.DoString(`return string.dump(function() return {a = 1, b = 2} end, true)`)
	if err != nil {
		t.Fatal(err)
	}
	stripped := res2[0].String()
	if idx := strings.LastIndex(stripped, "\x01\x02"); idx >= 0 {
		crafted := stripped[:idx] + "\x80\x01" + strings.Repeat("\x01\x00", 128) + "\x00"
		if _, err := g.Load(crafted, "badshapes"); err == nil {
			t.Fatalf("expected corrupted dump error for nShapes >= shapeBit")
		}
	}
}

type uncomparableCtx struct {
	context.Context
	tag []int
}

func TestAuditSetMemoryLimitAndContext(t *testing.T) {
	t.Run("SetMemoryLimit updates given.mem and active depth", func(t *testing.T) {
		g := New()
		defer g.Close()

		_ = g.NewTable()
		g.SetMemoryLimit(64 << 10)

		if g.ext().gc.given.mem != 64<<10 {
			t.Fatalf("given.mem not updated: got %d", g.ext().gc.given.mem)
		}

		if err := g.Set("tighten", func() { g.SetMemoryLimit(16 << 10) }); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`
			tighten()
			local t = {}
			for i = 1, 5000 do t[i] = string.rep("x", 200) end
		`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("expected ErrMemoryLimit after live SetMemoryLimit, got %v", err)
		}

		g.SetMemoryLimit(0)
		if _, err := g.DoString(`local s = string.rep("a", 100000); return #s`); err != nil {
			t.Fatalf("expected unlimited execution after SetMemoryLimit(0), got %v", err)
		}
	})

	t.Run("CallContext inherits WithContext and handles nil", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		g := New(WithContext(parent))
		defer g.Close()

		fn, err := g.Load(`while true do end`, "loop")
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(15*time.Millisecond, cancel)
		_, err = g.CallContext(context.Background(), fn)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected parent context.Canceled, got %v", err)
		}

		g2 := New()
		defer g2.Close()
		fn2, err := g2.Load(`return 7`, "ok")
		if err != nil {
			t.Fatal(err)
		}
		var nilCtx context.Context
		res, err := g2.CallContext(nilCtx, fn2)
		if err != nil || len(res) != 1 || res[0].String() != "7" {
			t.Fatalf("expected 7 with nil ctx, got %v, %v", res, err)
		}
	})

	t.Run("Thread.Context with uncomparable ctx and interrupt cache", func(t *testing.T) {
		uc := uncomparableCtx{Context: context.Background(), tag: []int{1}}
		g := New(WithContext(uc))
		defer g.Close()

		if err := g.Set("check_ctx", func(L *Thread) bool {
			c1 := L.Context()
			c2 := L.Context()
			return c1.Err() == nil && c2.Err() == nil
		}); err != nil {
			t.Fatal(err)
		}
		res, err := g.DoString(`return check_ctx()`)
		if err != nil || len(res) != 1 || !res[0].Truthy() {
			t.Fatalf("expected true, got %v, %v", res, err)
		}

		g2 := New()
		defer g2.Close()
		if err := g2.Set("ctx_err", func(L *Thread) bool {
			return L.Context().Err() != nil
		}); err != nil {
			t.Fatal(err)
		}
		res, err = g2.DoString(`return ctx_err()`)
		if err != nil || res[0].Truthy() {
			t.Fatalf("expected uncanceled context initially, got %v, %v", res, err)
		}
		g2.Interrupt("stop")
		if err := g2.main.Context().Err(); err == nil {
			t.Fatalf("expected canceled context when interrupt pending")
		}
		g2.Interrupt("")
		if err := g2.main.Context().Err(); err != nil {
			t.Fatalf("expected uncanceled context after clearing interrupt, got %v", err)
		}
	})
}

func TestAuditTableCreateAndNewTableCapOverflow(t *testing.T) {
	g := New()
	defer g.Close()

	_, err := g.DoString(`return table.create(0, (1 << 29) + 1)`)
	if err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("expected out of range error, got %v", err)
	}

	before := g.allocated
	tb := g.NewTableCap(16, 16)
	if tb == nil || g.allocated <= before {
		t.Fatalf("expected NewTableCap to allocate and bill g.allocated")
	}
	if tb2 := g.NewTableCap(-5, -5); tb2 == nil {
		t.Fatalf("expected non-nil table for negative caps")
	}
}

func TestAuditSetIndexMetatableLongStringDelete(t *testing.T) {
	g := New()
	defer g.Close()

	res, err := g.DoString(`
		local k = string.rep("z", 128)
		local t = setmetatable({ [k] = 123 }, { __newindex = function() error("should not run") end })
		t[k] = nil
		return t, k
	`)
	if err != nil {
		t.Fatal(err)
	}
	tb, ok := res[0].Table()
	if !ok {
		t.Fatalf("expected table, got %v", res[0])
	}
	for _, n := range tb.nodes() {
		if n.key.isStr() && len(n.key.str()) >= bigStr {
			t.Fatalf("long string key was not cleared from node after deletion")
		}
	}
}

func TestAuditConvertAndAPIGuards(t *testing.T) {
	t.Run("slice of SliceView", func(t *testing.T) {
		g := New()
		defer g.Close()
		views := []SliceView[int]{ViewSlice([]int{1, 2}), ViewSlice([]int{3, 4, 5})}
		if err := g.Set("vs", views); err != nil {
			t.Fatal(err)
		}
		res, err := g.DoString(`return #vs, #vs[1], vs[1][2], #vs[2], vs[2][3]`)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{res[0].String(), res[1].String(), res[2].String(), res[3].String(), res[4].String()}
		want := []string{"2", "2", "2", "3", "5"}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	})

	t.Run("RegisterType custom method nil receiver does not panic", func(t *testing.T) {
		type box struct{ N int }
		g := New()
		defer g.Close()
		if err := RegisterType[box](g, Methods{
			"val": func(b *box) int { return b.N },
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("b", &box{N: 7}); err != nil {
			t.Fatal(err)
		}
		res, err := g.DoString(`
			local ok1, v1 = pcall(b.val, b)
			local ok2, v2 = pcall(b.val, nil)
			return ok1, v1, ok2, v2
		`)
		if err != nil {
			t.Fatal(err)
		}
		if !res[0].Truthy() || res[1].String() != "7" || res[2].Truthy() {
			t.Fatalf("unexpected pcall results: %v", res)
		}
	})

	t.Run("typed nil functions rejected", func(t *testing.T) {
		type dummy struct{}
		var nilFn func()
		g := New()
		defer g.Close()
		if _, err := g.NewFunction("f", nilFn); err == nil {
			t.Fatalf("expected error for typed nil func in NewFunction")
		}
		if err := RegisterType[dummy](g, Methods{"f": nilFn}); err == nil {
			t.Fatalf("expected error for typed nil func in RegisterType")
		}
		err := g.Scope(func(s *Scope) error {
			return s.Set("f", nilFn)
		})
		if err == nil {
			t.Fatalf("expected error for typed nil func in Scope.Set")
		}
	})

	t.Run("API nil and bounds guards", func(t *testing.T) {
		g := New(WithStdout(nil))
		defer g.Close()
		if _, err := g.LoadEnv("return 1", "t", nil); err == nil {
			t.Fatalf("expected error for LoadEnv with nil env")
		}
		if err := g.SetIn(nil, "a", 1); err == nil {
			t.Fatalf("expected error for SetIn with nil table")
		}
		g.SetMetatable(nil, nil)
		if Kind(99).String() != "unknown" {
			t.Fatalf("expected unknown for out-of-range Kind, got %q", Kind(99).String())
		}
		var nilCo *Coroutine
		if !nilCo.Done() || nilCo.Status() != "dead" {
			t.Fatalf("unexpected nil Coroutine state")
		}
		if _, err := nilCo.Resume(); err == nil {
			t.Fatalf("expected error from nil Coroutine.Resume")
		}
		if _, err := nilCo.ResumeContext(context.Background()); err == nil {
			t.Fatalf("expected error from nil Coroutine.ResumeContext")
		}
	})
}

func TestAuditCloneProtoMemoryLimit(t *testing.T) {
	big := `return "` + strings.Repeat("a", 200_000) + `"`
	chunk, err := Compile(big, "big")
	if err != nil {
		t.Fatal(err)
	}
	g := New(WithMemoryLimit(64 << 10))
	defer g.Close()
	if _, err := g.LoadChunk(chunk); !errors.Is(err, ErrMemoryLimit) {
		t.Fatalf("expected ErrMemoryLimit loading large CompiledChunk, got %v", err)
	}
}

func TestAuditMergedContextValuesAndDeadlines(t *testing.T) {
	type ctxKey string
	parentDead := time.Now().Add(5 * time.Second)
	parentCtx, parentCancel := context.WithDeadline(context.Background(), parentDead)
	defer parentCancel()
	parentCtx = context.WithValue(parentCtx, ctxKey("k1"), "parent")
	parentCtx = context.WithValue(parentCtx, ctxKey("k2"), "parent")

	g := New(WithContext(parentCtx))
	defer g.Close()

	var gotK1, gotK2 any
	var gotDead time.Time
	var gotHasDead bool
	if err := g.Set("inspect", func(L *Thread) {
		ctx := L.Context()
		gotK1 = ctx.Value(ctxKey("k1"))
		gotK2 = ctx.Value(ctxKey("k2"))
		gotDead, gotHasDead = ctx.Deadline()
	}); err != nil {
		t.Fatal(err)
	}

	childDead := time.Now().Add(2 * time.Second)
	childCtx, childCancel := context.WithDeadline(context.Background(), childDead)
	defer childCancel()
	childCtx = context.WithValue(childCtx, ctxKey("k2"), "child")

	if _, err := g.CallContext(childCtx, "inspect"); err != nil {
		t.Fatal(err)
	}
	if gotK1 != "parent" || gotK2 != "child" {
		t.Fatalf("merged values mismatch: k1=%v k2=%v", gotK1, gotK2)
	}
	if !gotHasDead || !gotDead.Equal(childDead) {
		t.Fatalf("expected earlier child deadline %v, got %v (ok=%v)", childDead, gotDead, gotHasDead)
	}

	laterCtx, laterCancel := context.WithDeadline(context.Background(), time.Now().Add(20*time.Second))
	defer laterCancel()
	if _, err := g.CallContext(laterCtx, "inspect"); err != nil {
		t.Fatal(err)
	}
	if !gotHasDead || !gotDead.Equal(parentDead) {
		t.Fatalf("expected earlier parent deadline %v, got %v (ok=%v)", parentDead, gotDead, gotHasDead)
	}
	if _, err := g.Call("inspect"); err != nil {
		t.Fatal(err)
	}
	if gotK1 != "parent" || gotK2 != "parent" {
		t.Fatalf("parent context not restored after CallContext: k1=%v k2=%v", gotK1, gotK2)
	}
}

func TestAuditResumeContextPreCanceled(t *testing.T) {
	g := New()
	defer g.Close()
	fn, err := g.Load(`coroutine.yield(1); return 2`, "co")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	res, err := co.Resume()
	if err != nil || len(res) != 1 || res[0].String() != "1" {
		t.Fatalf("first resume: got %v, %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := co.ResumeContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if co.Status() != "suspended" {
		t.Fatalf("pre-canceled ResumeContext changed status to %q", co.Status())
	}
	res, err = co.Resume()
	if err != nil || len(res) != 1 || res[0].String() != "2" || !co.Done() {
		t.Fatalf("resume after pre-canceled attempt failed: res=%v err=%v done=%v", res, err, co.Done())
	}
}
