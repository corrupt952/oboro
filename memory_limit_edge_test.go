package oboro

import (
	"errors"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLimitHostAllocDynamicLowering(t *testing.T) {
	t.Run("depth_zero_after_host_alloc", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(16<<20))
		defer g.Close()
		tb := g.NewTable()
		if err := g.Set("t", tb); err != nil {
			t.Fatal(err)
		}
		for i := int64(1); i <= 4000; i++ {
			tb.RawSetInt(i, mkInt(i))
		}
		if g.ext().gc.given.hostAlloc.Load() <= 0 {
			t.Fatal("expected pending hostAlloc before SetMemoryLimit")
		}
		g.SetMemoryLimit(64 << 10)
		if g.ext().gc.given.hostAlloc.Load() != 0 {
			t.Fatal("expected SetMemoryLimit to drain hostAlloc")
		}
		_, err := g.DoString(`return #t`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("want ErrMemoryLimit, got %v", err)
		}
		g.SetMemoryLimit(16 << 20)
		res, err := g.DoString(`return #t`)
		if err != nil || len(res) != 1 || res[0].int() != 4000 {
			t.Fatalf("recovery failed: %v %v", res, err)
		}
	})

	t.Run("inside_callback_after_host_alloc", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(16<<20))
		defer g.Close()
		tb := g.NewTable()
		if err := g.Set("t", tb); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("grow_and_lower", func() {
			for i := int64(1); i <= 4000; i++ {
				tb.RawSetInt(i, mkInt(i))
			}
			g.SetMemoryLimit(64 << 10)
		}); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`
			grow_and_lower()
			local s = 0
			for i = 1, 5 do s = s + i end
			return s
		`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("want ErrMemoryLimit immediately after callback, got %v", err)
		}
		g.SetMemoryLimit(16 << 20)
		res, err := g.DoString(`return #t`)
		if err != nil || len(res) != 1 || res[0].int() != 4000 {
			t.Fatalf("recovery failed: %v %v", res, err)
		}
	})
}

func TestMemoryLimitBoundariesAndRecovery(t *testing.T) {
	t.Run("negative_and_zero_disable", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(1<<20))
		defer g.Close()
		g.SetMemoryLimit(-100)
		if g.limits.memory != 0 || g.memNext != math.MaxInt64 {
			t.Fatalf("expected disabled limit, got mem=%d memNext=%d", g.limits.memory, g.memNext)
		}
		res, err := g.DoString(`local s = string.rep("a", 2 << 20) return #s`)
		if err != nil || len(res) != 1 || res[0].int() != 2<<20 {
			t.Fatalf("got %v %v", res, err)
		}
	})

	t.Run("exact_live_boundary", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`blob = string.rep("x", 128 * 1024)`); err != nil {
			t.Fatal(err)
		}
		used := g.UsedMemory()
		g.SetMemoryLimit(used - 1)
		if _, err := g.DoString(`return #blob`); !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("used-1: want ErrMemoryLimit, got %v", err)
		}
		g.SetMemoryLimit(used + 64<<10)
		res, err := g.DoString(`return #blob`)
		if err != nil || len(res) != 1 || res[0].int() != 128*1024 {
			t.Fatalf("used+64KiB: got %v %v", res, err)
		}
	})

	t.Run("rehash_unraw_and_compile_recovery", func(t *testing.T) {
		g := New(WithLibs(LibSafe))
		defer g.Close()
		if _, err := g.DoString(`
			t = {}
			for i = 1, 2000 do t[i] = i end
		`); err != nil {
			t.Fatal(err)
		}
		used := g.UsedMemory()
		g.SetMemoryLimit(used + 16<<10)
		if _, err := g.DoString(`
			for i = 1, 50000 do t[i * 100000] = i end
		`); !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("sparse rehash: want ErrMemoryLimit, got %v", err)
		}
		g.SetMemoryLimit(16 << 20)
		res, err := g.DoString(`return t[1], t[2000]`)
		if err != nil || len(res) != 2 || res[0].int() != 1 || res[1].int() != 2000 {
			t.Fatalf("table consistency after rehash limit: %v %v", res, err)
		}
	})

	t.Run("sample_hook_and_all_limits_combined", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(16<<20), WithStepLimit(500000), WithTimeout(5*time.Second))
		defer g.Close()
		var fired atomic.Int64
		g.SetSampleHook(200, func(SampleInfo) error {
			if fired.Add(1) == 3 {
				g.SetMemoryLimit(1)
			}
			return nil
		})
		_, err := g.DoString(`
			local s = 0
			for i = 1, 20000 do s = s + i end
			return s
		`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("lowering inside SampleHook: want ErrMemoryLimit, got %v", err)
		}
		g.RemoveSampleHook()
		g.SetMemoryLimit(16 << 20)
		res, err := g.DoString(`return 40 + 2`)
		if err != nil || len(res) != 1 || res[0].int() != 42 {
			t.Fatalf("recovery failed: %v %v", res, err)
		}
	})

	t.Run("add_sat_overflow", func(t *testing.T) {
		if got := addSat(math.MaxInt64-5, 10); got != math.MaxInt64 {
			t.Fatalf("addSat overflow: got %d", got)
		}
		if got := addSat(100, 250); got != 350 {
			t.Fatalf("addSat normal: got %d", got)
		}
	})
}

func TestMetaPairConstantOperandsComprehensive(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	res, err := g.DoString(`
		local mt = {}
		local function val(x) return type(x) == "table" and x.v or x end
		mt.__add = function(a, b) return val(a) + val(b) end
		mt.__sub = function(a, b) return val(a) - val(b) end
		mt.__mul = function(a, b) return val(a) * val(b) end
		mt.__div = function(a, b) return val(a) / val(b) end
		mt.__idiv = function(a, b) return val(a) // val(b) end
		mt.__mod = function(a, b) return val(a) % val(b) end
		mt.__pow = function(a, b) return val(a) ^ val(b) end
		mt.__band = function(a, b) return val(a) & val(b) end
		mt.__bor = function(a, b) return val(a) | val(b) end
		mt.__bxor = function(a, b) return val(a) ~ val(b) end
		mt.__shl = function(a, b) return val(a) << val(b) end
		mt.__shr = function(a, b) return val(a) >> val(b) end
		local o = setmetatable({v = 12}, mt)
		return o + 3, 3 + o, o - 5, 20 - o, o * 4, 4 * o,
			o // 5, 25 // o, o % 5, 25 % o,
			o & 10, 10 & o, o | 3, 3 | o, o ~ 6, 6 ~ o,
			o << 2, o >> 1
	`)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{15, 15, 7, 8, 48, 48, 2, 2, 2, 1, 8, 8, 15, 15, 10, 10, 48, 6}
	if len(res) != len(want) {
		t.Fatalf("len=%d want %d", len(res), len(want))
	}
	for i, w := range want {
		if res[i].int() != w {
			t.Fatalf("res[%d]=%v want %d", i, res[i], w)
		}
	}
}
