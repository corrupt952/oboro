package oboro

import (
	"sync"
	"testing"
)

func TestWorldIsolated(t *testing.T) {
	a, b := New(), New()
	defer a.Close()
	defer b.Close()
	if _, err := a.DoString(`
		for _, lib in pairs(package.loaded) do
			for k in pairs(lib) do if lib ~= _G then lib[k] = "x" end end
			lib.extra = 1
		end
		print, pcall, tostring = nil, nil, nil`); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DoString(`
		assert(extra == nil and string.extra == nil and ("x"):rep(3) == "xxx")
		assert(math.floor(2.5) == 2 and math.random(1, 1) == 1 and os.time() > 0)
		assert(table.concat({1, 2}, ",") == "1,2" and utf8.char(12354) == "あ")
		assert(coroutine.wrap(function() return 7 end)() == 7 and debug.getinfo(1).what == "main")
		assert(pcall(tostring, 1) and type(print) == "function" and package.loaded.math == math)`); err != nil {
		t.Fatal(err)
	}
}

func TestWorldUpvalues(t *testing.T) {
	a, b := New(), New()
	defer a.Close()
	defer b.Close()
	for _, n := range a.globals.nodes() {
		if x := n.val; x.kind() == KGoFn && x == b.globals.get(n.key) && len(x.gfn().ups) > 0 {
			t.Errorf("%v is shared across states", n.key)
		}
	}
	if _, err := a.DoString(`for i = 1, 20 do debug.setupvalue(type, i, "broken") end`); err != nil {
		t.Fatal(err)
	}
	if v, err := Eval[string](b, `type(1)`); err != nil || v != "number" {
		t.Errorf("type(1) = %q, %v", v, err)
	}
}

func TestWorldLibs(t *testing.T) {
	names := map[string]Lib{"print": LibBase, "string": LibString, "table": LibTable, "math": LibMath, "utf8": LibUTF8,
		"coroutine": LibCoroutine, "os": LibOS, "io": LibIO, "debug": LibDebug, "package": LibPackage, "require": LibPackage}
	for i := range 11 {
		libs := LibAll
		if i < 10 {
			libs &^= 1 << i
		}
		g := New(WithLibs(libs))
		for n, l := range names {
			if got := !g.Get(n).IsNil(); got != (libs&l != 0) {
				t.Errorf("libs %#x: has %s = %v", libs, n, got)
			}
		}
		n := 0
		for _, e := range g.globals.nodes() {
			if e.val.p != nil {
				n++
			}
		}
		if libs == LibAll && n != 35 {
			t.Errorf("global count = %d, want 35", n)
		}
		g.Close()
	}
}

func TestWorldParallel(t *testing.T) {
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			g := New()
			defer g.Close()
			if _, err := g.DoString(`
				local w = setmetatable({}, {__mode = "k"})
				for k, v in pairs(_G) do w[v] = k end
				for k, v in pairs(math) do w[v] = k; w[k] = v end
				setmetatable({}, {__gc = function() end})
				for i = 0, 255 do w[string.char(i)] = i; w[("x"):sub(1, 1)] = i end
				collectgarbage() collectgarbage("count")
				for k in pairs(w) do w[k] = nil end
				collectgarbage()
				assert(math.type(1) == "integer" and ("%d"):format(3) == "3")`); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
