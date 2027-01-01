package oboro

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type point struct {
	X, Y  int
	Label string `lua:"tag,omitempty"`
}

func (p *point) Move(dx, dy int) { p.X += dx; p.Y += dy }
func (p *point) Sum(n ...int) int {
	s := p.X + p.Y
	for _, v := range n {
		s += v
	}
	return s
}
func (p *point) String() string { return "point!" }

func TestConvertRoundTrip(t *testing.T) {
	g := New()
	type doc struct {
		Name   string
		Points []point
		Wait   time.Duration
		Tags   map[string]bool
		Next   any
	}
	in := doc{"a", []point{{1, 2, "p"}, {3, 4, ""}}, 1500 * time.Millisecond, map[string]bool{"x": true}, "n"}
	v, err := g.ToValue(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := As[doc](v)
	if err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := As[int8](mkInt(300)); err == nil {
		t.Error("int8 overflow accepted")
	}
	if _, err := As[string](Nil); err == nil {
		t.Error("nil as string accepted")
	}
	if snake("HTTPServerID") != "http_server_id" {
		t.Error(snake("HTTPServerID"))
	}
}

func TestGoCalls(t *testing.T) {
	g := New()
	f, _ := g.NewFunction("join", func(ctx context.Context, p point, rest ...string) (int, []string) { return p.X, rest })
	res, err := f.Call(point{X: 7}, "a", "b")
	if err != nil || len(res) != 2 || res[0].String() != "7" || res[1].tab().Len() != 2 {
		t.Fatal(res, err)
	}
	_, err = g.Call(func() error { return fs.ErrNotExist })
	var le *Error
	if !errors.Is(err, fs.ErrNotExist) || !errors.As(err, &le) || err.Error() != fs.ErrNotExist.Error() {
		t.Fatal(err)
	}
	if _, err = g.Call(func(int, string) {}, "x"); err == nil {
		t.Fatal("bad argument accepted")
	}
}

func TestLuaAPI(t *testing.T) {
	g := New()
	if err := RegisterType[point](g, Methods{"double": func(p *point) int { return 2 * p.X }, "__len": func(p *point) int { return p.Y }}); err != nil {
		t.Fatal(err)
	}
	p := &point{X: 1, Y: 2}
	g.Set("p", p)
	g.Set("add", func(a, b int) int { return a + b })
	g.Set("fail", func() error { return fs.ErrPermission })
	res, err := g.DoString(`
		p:move(2, 3); p.x = p.x + 1
		function twice(f, n) return f(f(n)) end
		local ok, e = pcall(fail)
		return p.x, p:sum(10), p:double(), #p, tostring(p), add(1, 2), ok, tostring(e), pcall(function() p.nope = 1 end)`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"4", "19", "8", "5", "point!", "3", "false", "permission denied", "false"}
	for i, w := range want {
		if res[i].String() != w {
			t.Errorf("%d: %s, want %s", i, res[i], w)
		}
	}
	if p.X != 4 || p.Y != 5 {
		t.Error(p)
	}
	twice, err := Get[func(func(int) int, int) (int, error)](g, "twice")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := twice(func(i int) int { return i * 3 }, 2); n != 18 || err != nil {
		t.Error(n, err)
	}
	_, err = g.DoString("\nfail()")
	if !errors.Is(err, fs.ErrPermission) {
		t.Error(err)
	}
	f, _ := g.Load("local x\nx.y = 1", "@f.lua")
	_, err = f.Call()
	var le *Error
	if !errors.As(err, &le) || le.Line() != 2 {
		t.Error(err)
	}
	if _, err := g.Load("x = = 1", "=x"); err == nil {
		t.Error("syntax error accepted")
	}
	fn, _ := g.Load("local a = ... ; local b = coroutine.yield(a + 1); return b * 2", "=co")
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	r, err := co.Resume(1)
	if err != nil || r[0].String() != "2" || co.Done() {
		t.Error(r, err)
	}
	r, err = co.Resume(21)
	if err != nil || r[0].String() != "42" || !co.Done() {
		t.Error(r, err)
	}
}

func TestLimits(t *testing.T) {
	loop := "while true do pcall(function() while true do end end) end"
	if _, err := New(WithStepLimit(100000)).DoString(loop); err == nil {
		t.Error("no step error")
	}
	if _, err := New(WithTimeout(30 * time.Millisecond)).DoString(loop); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	g := New()
	f, err := g.Load(loop, "=l")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.CallContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	for _, src := range []string{
		"local t = {} for i = 1, 1e9 do t[i] = {i} end",
		"local s = 'x' while true do s = s .. s end",
		"local t = {} for i = 1, 1e9 do t[i] = ('x'):rep(1000) .. i end",
	} {
		g := New(WithMemoryLimit(8 << 20))
		if _, err := g.DoString(src); err == nil || lineErr(err) != "not enough memory" {
			t.Errorf("%s: %v", src, err)
		}
	}
	if _, err := New(WithMemoryLimit(8 << 20)).DoString("for i = 1, 200000 do local s = ('x'):rep(1000) local t = {i, s} end"); err != nil {
		t.Error(err)
	}
}

func lineErr(err error) string {
	s := err.Error()
	if n := len("not enough memory"); len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func TestCoroutineErrors(t *testing.T) {
	g := New(WithStepLimit(5000))
	g.Set("crash", func() { panic("oops") })
	start := func(src string) *Coroutine {
		f, err := g.Load(src, "=co")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(f)
		if err != nil {
			t.Fatal(err)
		}
		return co
	}
	usable := func() {
		t.Helper()
		if n, err := Eval[int](g, "select('#', coroutine.wrap(function() return 1, 2 end)())"); n != 2 || err != nil {
			t.Error(n, err)
		}
	}
	co := start("\nwhile true do end")
	_, err := co.Resume()
	var le *Error
	if !errors.Is(err, ErrStepLimit) || !errors.As(err, &le) || le.Line() != 2 || !co.Done() {
		t.Error(err)
	}
	usable()
	ctx, cancel := context.WithCancel(context.Background())
	g.Set("cancel", cancel)
	co = start("cancel() while true do end")
	if _, err := co.ResumeContext(ctx); !errors.Is(err, context.Canceled) || !co.Done() {
		t.Error(err)
	}
	usable()
	co = start("coroutine.yield() crash()")
	co.Resume()
	if _, err := co.Resume(); err == nil || !co.Done() {
		t.Error(err, co.Status())
	}
	usable()
	co = start("local x\nx.y = 1")
	if _, err := co.Resume(); !errors.As(err, &le) || le.Line() != 2 || le.Traceback == "" {
		t.Error(err)
	}
	usable()
}

func TestWrappedLuaError(t *testing.T) {
	g := New(WithStepLimit(5000))
	g.Set("bad", func() error { return fs.ErrPermission })
	g.Set("run", func(src string) error {
		if _, err := g.DoString(src); err != nil {
			return fmt.Errorf("run: %w", err)
		}
		return nil
	})
	g.Set("raw", func(src string) error { _, err := g.DoString(src); return err })
	if _, err := g.DoString("run('bad()')"); !errors.Is(err, fs.ErrPermission) || err.Error() != "run: permission denied" {
		t.Error(err)
	}
	if _, err := g.DoString("run('x = = 1')"); !errors.Is(err, ErrSyntax) {
		t.Error(err)
	}
	if _, err := g.DoString("pcall(raw, 'while true do end') return 1"); !errors.Is(err, ErrStepLimit) {
		t.Error(err)
	}
	if s, err := Eval[string](New(), "select(2, pcall(error, 'plain', 0))"); s != "plain" || err != nil {
		t.Error(s, err)
	}
}

func TestMixedTableAsAny(t *testing.T) {
	v, err := Eval[any](New(), "{1, 2, x = 3}")
	if want := (map[any]any{int64(1): int64(1), int64(2): int64(2), "x": int64(3)}); err != nil || !reflect.DeepEqual(v, want) {
		t.Errorf("%#v %v", v, err)
	}
	v, err = Eval[any](New(), "{1, {2}}")
	if want := ([]any{int64(1), []any{int64(2)}}); err != nil || !reflect.DeepEqual(v, want) {
		t.Errorf("%#v %v", v, err)
	}
}

func TestFunctionCallArguments(t *testing.T) {
	g := New()
	defer g.Close()
	fn, err := g.Load("return ...", "=args")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 8, 9, 17} {
		args := make([]any, n)
		for i := range args {
			args[i] = i + 1
		}
		check := func(v []Value, err error) {
			t.Helper()
			if err != nil || len(v) != n {
				t.Fatalf("argc=%d got %v, %v", n, v, err)
			}
			for i := range v {
				if x, ok := v[i].Int(); !ok || x != int64(i+1) {
					t.Fatalf("argc=%d result %d = %v", n, i, v[i])
				}
			}
		}
		check(fn.Call(args...))
		check(fn.CallContext(t.Context(), args...))
		check(g.Call(fn, args...))
		check(g.Call(fn.Value(), args...))
	}
	bad := map[any]int{nil: 1}
	if _, err := fn.Call(1, bad); err == nil || !strings.HasPrefix(err.Error(), "argument 2: ") {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fn.CallContext(ctx, bad); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCallByNameAndNestedField(t *testing.T) {
	type shape struct {
		Pos   point
		Plain struct{ N int }
	}
	g := New()
	s := &shape{}
	RegisterType[point](g)
	g.Set("s", s)
	g.Set("take", func(p *point) int { return p.X })
	if _, err := g.DoString("s.pos.x = 5; s.pos:move(1, 1) m = {f = function(n) return n + 1 end}"); err != nil || s.Pos.X != 6 {
		t.Error(err, s)
	}
	if n, err := Call1[int](g, "m.f", 1); n != 2 || err != nil {
		t.Error(n, err)
	}
	for src, want := range map[string]string{
		"take(s)": "point expected, got shape",
		"take(1)": "point or table expected, got number",
	} {
		if _, err := g.DoString(src); err == nil || !strings.Contains(err.Error(), want) {
			t.Error(err)
		}
	}
	if _, err := g.Call("m.nope"); err == nil || err.Error() != `lua: function "m.nope" is not defined` {
		t.Error(err)
	}
}

func TestMemoryLimitMark(t *testing.T) {
	const eat = `local function eat() local t = {} for i = 1, 1e9 do t[i] = {i} end end `
	for _, c := range []struct {
		src  string
		want bool
	}{
		{`error("not enough memory", 0)`, false},
		{eat + `eat()`, true},
		{eat + `coroutine.wrap(eat)()`, true},
		{eat + `local _, e = pcall(eat) error(e, 0)`, true},
		{`local s = ("x"):rep(1 << 24)`, true},
	} {
		_, err := New(WithMemoryLimit(4 << 20)).DoString(c.src)
		if err == nil || errors.Is(err, ErrMemoryLimit) != c.want {
			t.Errorf("%s: %v", c.src, err)
		}
	}
}

func TestHooks(t *testing.T) {
	g := New()
	n := map[HookEvent]int{}
	names := map[string]int{}
	hook := func(h HookInfo) error {
		n[h.Event]++
		if h.Event == HookCall {
			names[h.Name]++
		}
		return nil
	}
	const src = `local function f() local s = 0 for i = 1, 100 do s = s + i end return s end
f() coroutine.wrap(function() local x = f() end)() x = math.abs(1)`
	f, err := g.LoadNamed(src, "h.lua")
	if err != nil {
		t.Fatal(err)
	}
	g.SetHook(HookCall|HookReturn|HookLine|HookCount, 10, hook)
	if _, err := f.Call(); err != nil {
		t.Fatal(err)
	}
	if n[HookCall] != 7 || n[HookReturn] != 7 || names["f"] != 2 || names["abs"] != 1 || n[HookLine] < 4 || n[HookCount] < 30 {
		t.Error(n, names)
	}
	g.RemoveHook()
	clear(n)
	if _, err := f.Call(); err != nil || len(n) != 0 {
		t.Error(err, n)
	}
	g.Set("on", func() { g.SetHook(HookLine, 0, hook) })
	g.Set("off", g.RemoveHook)
	mustDo(t, g, "coroutine.wrap(function()\non()\nlocal a = 1\noff()\nlocal b = 2\nend)()")
	if n[HookLine] != 2 {
		t.Error(n)
	}
}

func TestUsedMemory(t *testing.T) {
	g := New()
	a := g.UsedMemory()
	mustDo(t, g, `s = ("x"):rep(1000000)`)
	b := g.UsedMemory()
	mustDo(t, g, `s = nil`)
	if c := g.UsedMemory(); b-a < 1000000 || b-a > 1100000 || c > a+10000 {
		t.Error(a, b, c)
	}
}

func TestFileNames(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("rule.lua", []byte("error('x')"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := New()
	if _, err := g.DoFile("rule.lua"); err == nil || err.Error() != "rule.lua:1: x" {
		t.Error(err)
	}
}

type refPoint struct{ X, Y int }

func (p *refPoint) Move(d int) { p.X += d }

func TestRef(t *testing.T) {
	type T struct {
		P    *refPoint
		Any  map[string]any
		M    map[string]refPoint
		L    []refPoint
		A    [2]int
		None map[string]map[string]int
	}
	v := T{P: &refPoint{1, 2}, Any: map[string]any{"list": []any{int64(1)}, "sub": map[string]any{}},
		M: map[string]refPoint{"k": {1, 1}}, L: []refPoint{{1, 1}, {2, 2}}}
	g := New()
	if err := g.SetRef("r", &v); err != nil {
		t.Fatal(err)
	}
	g.Set("sum", func(l []refPoint, p *refPoint) int { p.Y = 50; return len(l) })
	mustDo(t, g, `
		r.p:Move(5) r.p.y = 9
		r.any.list[2] = "two" r.any.sub.deep = {1} r.any.sub.deep[2] = 2
		local a, b = r.m.k, r.m.k
		a.x = 7 b.y = 8
		assert(a.y == 8)
		local first = r.l[1]
		for i = 3, 50 do r.l[i] = {x = i} end
		first.x = 100
		r.l[50] = nil
		assert(sum(r.l, r.l[2]) == 49 and r.l[2].y == 50)
		r.a[2] = 4
		r.none = {q = {}} r.none.q.z = 1
		local n = 0
		for i, p in ipairs(r.l) do n = n + p.x end
		local ks = {} for k, x in pairs(r) do ks[#ks + 1] = k end
		assert(table.concat(ks, ",") == "p,any,m,l,a,none", table.concat(ks, ","))
		assert(r.p == r.p and r.l[1] ~= r.l[2] and r.l[1000] == nil and r.m.zz == nil)
		assert(not pcall(function() r.zz = 1 end) and not pcall(function() r.a[3] = 1 end))
		assert(not pcall(function() r.l[1].x = "a" end) and not pcall(function() r.l[99] = {} end))
		r.m.gone = {} local gone = r.m.gone r.m.gone = nil
		assert(not pcall(function() gone.x = 1 end) and r.m.gone == nil)`)
	if *v.P != (refPoint{6, 9}) || v.M["k"] != (refPoint{7, 8}) || v.L[0].X != 100 || len(v.L) != 49 || v.A[1] != 4 || v.None["q"]["z"] != 1 {
		t.Errorf("%+v %+v", v, *v.P)
	}
	if l := v.Any["list"].([]any); len(l) != 2 || l[1] != "two" {
		t.Error(v.Any)
	}
	if _, err := g.ToRef(3); err == nil {
		t.Error("ToRef(3)")
	}
}

func TestScopeInner(t *testing.T) {
	v := struct{ L []refPoint }{[]refPoint{{1, 1}}}
	g := New()
	g.Set("use", func(p *refPoint) { p.X = -1 })
	func() {
		defer func() { recover() }()
		g.Scope(func(s *Scope) error {
			s.Set("r", &v)
			mustDo(t, g, `inner = r.l[1] move = inner.Move inner.x = 2`)
			panic("x")
		})
	}()
	mustDo(t, g, `for _, f in ipairs{
		function() return inner.x end, function() inner.x = 3 end, function() use(inner) end,
		function() move(inner, 1) end, function() return #r end, function() for _ in pairs(r) do end end,
	} do local ok, e = pcall(f) assert(not ok, _) end tostring(r) local _ = r == inner, collectgarbage()`)
	if v.L[0].X != 2 {
		t.Error(v)
	}
}

type udGC struct{ n int }

func TestUserdataFinalizerHeldByGo(t *testing.T) {
	g := New(WithLibs(LibAll))
	defer g.Close()
	runs := 0
	g.Set("ran", func() { runs++ })
	loop := func() {
		for range 20 {
			mustDo(t, g, `collectgarbage()`)
			runtime.GC()
			time.Sleep(200 * time.Microsecond)
		}
	}
	func() {
		v, err := g.ToRef(&udGC{1})
		if err != nil {
			t.Fatal(err)
		}
		g.Set("u", v)
		mustDo(t, g, `W = setmetatable({}, {__mode = "k"}) W[u] = 1
			debug.setmetatable(u, {__gc = function() ran() end}) u = nil`)
		loop()
		if runs != 0 || !mustDo(t, g, `return next(W) ~= nil`)[0].Truthy() {
			t.Errorf("__gc ran %d times while held by Go", runs)
		}
		if d, ok := v.UserData(); !ok || d.(*udGC).n != 1 {
			t.Error(d, ok)
		}
		runtime.KeepAlive(v)
	}()
	loop()
	if runs != 1 || !mustDo(t, g, `return next(W) == nil`)[0].Truthy() {
		t.Errorf("__gc ran %d times after release", runs)
	}
}

func TestContextOption(t *testing.T) {
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), udGC{}, 7))
	g := New(WithContext(ctx))
	defer g.Close()
	g.Set("get", func(c context.Context) int { return c.Value(udGC{}).(int) })
	g.Set("stop", cancel)
	if r := mustDo(t, g, `return get()`); joinVals(r) != "7" {
		t.Error(r)
	}
	if _, err := g.DoString(`stop() while true do end`); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if err := idle(g); err != nil {
		t.Error(err)
	}
}

func TestSmallAccessors(t *testing.T) {
	g := New()
	defer g.Close()
	g.Set("same", func(L *Thread) int { L.Push(L.State() == g); return 1 })
	if r := mustDo(t, g, `return same()`); !r[0].Truthy() {
		t.Error(r)
	}
	f, err := g.Load(`return 5`, "=x")
	if err != nil || f.Value().Kind() != KLuaFn || Nil.Kind() != KNil {
		t.Error(err)
	}
	for _, src := range []string{"x = = 1", "return 'abc"} {
		if _, err := g.Load(src, "=x"); !errors.Is(err, ErrSyntax) {
			t.Error(err)
		}
	}
	if _, err := g.Call(5); err == nil {
		t.Error("no error")
	}
}
