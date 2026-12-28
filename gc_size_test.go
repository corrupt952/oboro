package oboro

import (
	"fmt"
	"runtime"
	"testing"
	"weak"
)

func makeTablesState(tb testing.TB, n int) *State {
	tb.Helper()
	g := New(WithLibs(LibSafe))
	tb.Cleanup(g.Close)
	if _, err := g.DoString(fmt.Sprintf(`
t = {}
for i = 1, %d do
	t[i] = { a = i, b = "v" .. i }
end
`, n)); err != nil {
		tb.Fatal(err)
	}
	return g
}

func TestUsedMemoryParityAndAllocs(t *testing.T) {
	for _, n := range []int{0, 1024, 4096, 8192} {
		t.Run(fmt.Sprintf("tables%d", n), func(t *testing.T) {
			g := makeTablesState(t, n)
			u1 := g.UsedMemory()
			u2 := g.UsedMemory()
			if u1 <= 0 || u1 != u2 {
				t.Fatalf("inconsistent UsedMemory: %d vs %d", u1, u2)
			}
			allocs := testing.AllocsPerRun(20, func() {
				if got := g.UsedMemory(); got != u1 {
					t.Fatalf("UsedMemory drifted: want %d, got %d", u1, got)
				}
			})
			if allocs != 0 {
				t.Fatalf("expected 0 steady-state allocs at %d tables, got %v", n, allocs)
			}
		})
	}
}

func TestUsedMemoryWrapAroundAndGC(t *testing.T) {
	g := makeTablesState(t, 256)
	detached := g.NewTable()
	_ = detached.Set("k", "detached")
	want := g.UsedMemory()
	iters := 70000
	if testing.Short() {
		iters = 2000
	}
	for i := range iters {
		got := g.UsedMemory()
		if got != want {
			t.Fatalf("call %d: UsedMemory changed from %d to %d", i, want, got)
		}
		if i == iters/2 {
			if _, err := g.DoString(`collectgarbage()`); err != nil {
				t.Fatal(err)
			}
			want = g.UsedMemory()
		}
	}
	if _, err := g.DoString(`collectgarbage()`); err != nil {
		t.Fatal(err)
	}
	beforeAttach := g.UsedMemory()
	_ = g.Globals().Set("reattached", detached)
	afterAttach := g.UsedMemory()
	if afterAttach < beforeAttach {
		t.Fatalf("reattached table not counted properly: before=%d after=%d", beforeAttach, afterAttach)
	}
	runtime.KeepAlive(detached)
}

func BenchmarkUsedMemory(b *testing.B) {
	for _, n := range []int{0, 1024, 4096} {
		b.Run(fmt.Sprintf("tables%d", n), func(b *testing.B) {
			g := makeTablesState(b, n)
			want := g.UsedMemory()
			b.ReportAllocs()
			for b.Loop() {
				if got := g.UsedMemory(); got != want {
					b.Fatalf("want %d, got %d", want, got)
				}
			}
		})
	}
}

func TestUsedMemoryCapEvictWorkAndTrail(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping >65536 table graph in short mode")
	}
	g := makeTablesState(t, 70000)
	u1 := g.UsedMemory()
	u2 := g.UsedMemory()
	if u1 <= 0 || u1 != u2 {
		t.Fatalf("inconsistent UsedMemory on 70k tables: %d vs %d", u1, u2)
	}
	x := g.ext()
	if x.sizeTrail != nil {
		t.Fatalf("expected sizeTrail evicted to nil, got cap=%d", cap(x.sizeTrail))
	}
	if x.sizeWork != nil {
		t.Fatalf("expected sizeWork evicted to nil, got cap=%d", cap(x.sizeWork))
	}
	if _, err := g.DoString("t = nil; collectgarbage()"); err != nil {
		t.Fatal(err)
	}
	small := g.UsedMemory()
	if small >= u1 {
		t.Fatalf("expected UsedMemory to decrease after drop: before=%d after=%d", u1, small)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if got := g.UsedMemory(); got != small {
			t.Fatalf("UsedMemory drifted after eviction: want %d, got %d", small, got)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 steady-state allocs after eviction, got %v", allocs)
	}
}

func TestUsedMemoryCapEvictSeen(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping >16384 seen entries in short mode")
	}
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if _, err := g.DoString(`
fns = {}
for i = 1, 17000 do
	local x = i
	fns[i] = function() return x end
end
`); err != nil {
		t.Fatal(err)
	}
	u1 := g.UsedMemory()
	u2 := g.UsedMemory()
	if u1 <= 0 || u1 != u2 {
		t.Fatalf("inconsistent UsedMemory on 17k closures: %d vs %d", u1, u2)
	}
	x := g.ext()
	if x.sizeSeen != nil {
		t.Fatal("expected sizeSeen evicted to nil after exceeding sizeSeenMax")
	}
	if _, err := g.DoString("fns = nil; collectgarbage()"); err != nil {
		t.Fatal(err)
	}
	small := g.UsedMemory()
	if small >= u1 {
		t.Fatalf("expected UsedMemory to decrease after dropping 17k closures: before=%d after=%d", u1, small)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if got := g.UsedMemory(); got != small {
			t.Fatalf("UsedMemory drifted after sizeSeen eviction: want %d, got %d", small, got)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 steady-state allocs after sizeSeen eviction, got %v", allocs)
	}
}

func TestUsedMemoryProtosAndGoFns(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	tbl := g.NewTable()
	for i := range 256 {
		val := i
		if err := g.SetIn(tbl, i+1, func() int { return val }); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.Globals().Set("gofns", tbl); err != nil {
		t.Fatal(err)
	}
	if _, err := g.DoString(`
local function mk(d)
	if d == 0 then return function(x) return x + 1 end end
	local child = mk(d - 1)
	return function(x) return child(x) + d end
end
nested = mk(64)
`); err != nil {
		t.Fatal(err)
	}
	u1 := g.UsedMemory()
	u2 := g.UsedMemory()
	if u1 <= 0 || u1 != u2 {
		t.Fatalf("inconsistent UsedMemory: %d vs %d", u1, u2)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if got := g.UsedMemory(); got != u1 {
			t.Fatalf("UsedMemory drifted: want %d, got %d", u1, got)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 steady-state allocs for protos/gofns, got %v", allocs)
	}
}

func TestUsedMemoryComplexGraphs(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	base := g.UsedMemory()
	if _, err := g.DoString(`
wk = setmetatable({}, { __mode = "k" })
wv = setmetatable({}, { __mode = "v" })
wkv = setmetatable({}, { __mode = "kv" })
for i = 1, 50 do
	local k = { i }
	local v = { i * 2 }
	wk[k] = v
	wv[i] = v
	wkv[k] = v
end
cycA = {}
cycB = {}
cycA.b = cycB
cycB.a = cycA
co = coroutine.create(function()
	local a = { 1, 2, 3 }
	coroutine.yield(a)
	return a
end)
coroutine.resume(co)
deep = (function()
	return function()
		return function()
			return function()
				local x = 99
				return function() return x end
			end
		end
	end
end)()
`); err != nil {
		t.Fatal(err)
	}
	uvTab := newTable(4, 2)
	uvTab.setInt(nil, 1, mkStr("uservalue-payload"))
	ud := newUserdataUV(nil, 12345, mkTable(uvTab), mkInt(77))
	g.globals.setStr(g.main, g.intern("ud"), mkUD(ud))

	grown := g.UsedMemory()
	if grown <= base {
		t.Fatalf("expected monotonic growth: base=%d grown=%d", base, grown)
	}
	if got := g.UsedMemory(); got != grown {
		t.Fatalf("UsedMemory non-deterministic on complex graph: %d vs %d", grown, got)
	}
	allocs := testing.AllocsPerRun(20, func() {
		if got := g.UsedMemory(); got != grown {
			t.Fatalf("UsedMemory drifted on complex graph: want %d, got %d", grown, got)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 steady-state allocs on complex graph, got %v", allocs)
	}
	if _, err := g.DoString(`
wk, wv, wkv = nil, nil, nil
cycA, cycB = nil, nil
co = nil
deep = nil
ud = nil
collectgarbage()
`); err != nil {
		t.Fatal(err)
	}
	dropped := g.UsedMemory()
	if dropped >= grown {
		t.Fatalf("expected UsedMemory to decrease after drop + gc: grown=%d dropped=%d", grown, dropped)
	}
}

func TestUsedMemoryNoScratchRetention(t *testing.T) {
	type payload struct {
		buf [4096]byte
	}
	g := New(WithLibs(LibSafe))
	defer g.Close()
	var wp weak.Pointer[payload]
	var wpFn weak.Pointer[payload]
	func() {
		obj := &payload{}
		obj.buf[0] = 7
		wp = weak.Make(obj)
		fnObj := &payload{}
		fnObj.buf[0] = 9
		wpFn = weak.Make(fnObj)
		tObj := g.NewTable()
		for i := range 200 {
			_ = tObj.Set(fmt.Sprintf("k%d", i), i)
		}
		ud := newUserdataUV(nil, obj)
		tObj.setStr(g.main, g.intern("ud"), mkUD(ud))
		_ = g.SetIn(tObj, "fn", func() byte { return fnObj.buf[0] })
		_ = g.Globals().Set("temp", tObj)
	}()
	_ = g.UsedMemory()
	if _, err := g.DoString("temp = nil; collectgarbage()"); err != nil {
		t.Fatal(err)
	}
	_ = g.UsedMemory()
	for range 5 {
		runtime.GC()
		if wp.Value() == nil && wpFn.Value() == nil {
			break
		}
	}
	if wp.Value() != nil {
		t.Fatal("dropped userdata payload remained reachable via UsedMemory scratch buffers")
	}
	if wpFn.Value() != nil {
		t.Fatal("dropped GoFn closure payload remained reachable via UsedMemory scratch buffers")
	}
}
