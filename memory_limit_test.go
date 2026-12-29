package oboro

import (
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLimitConcurrentScaling(t *testing.T) {
	const workers = 16
	src := `local s = 0 for i = 1, 50000 do s = s + (i % 7) end return s`
	chunk, err := Compile(src, "=loop")
	if err != nil {
		t.Fatal(err)
	}
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			g := New(WithLibs(LibSafe), WithMemoryLimit(256<<20))
			defer g.Close()
			fn, err := g.LoadChunk(chunk)
			if err != nil {
				errs[i] = err
				return
			}
			res, err := fn.Call()
			if err != nil {
				errs[i] = err
				return
			}
			if len(res) != 1 || res[0].int() != 150003 {
				errs[i] = errors.New("unexpected sum")
				return
			}
			if g.ext().lastLiveAt != 0 {
				errs[i] = errors.New("unexpected liveSize calibration on non-allocating loop")
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("worker %d: %v", i, err)
		}
	}
}

func TestMemoryLimitNoisyNeighborIsolation(t *testing.T) {
	g := New(WithLibs(LibSafe), WithMemoryLimit(1<<20))
	defer g.Close()
	fn, err := g.Load(`local s = 0 for i = 1, 200000 do s = s + (i & 7) end return s`, "=tight")
	if err != nil {
		t.Fatal(err)
	}
	beforeAt := g.ext().lastLiveAt

	done := make(chan struct{})
	var ready sync.WaitGroup
	ready.Add(1)
	go func() {
		ballast := make([][]byte, 100)
		for i := range ballast {
			ballast[i] = make([]byte, 1<<20)
			ballast[i][0] = byte(i)
		}
		ready.Done()
		<-done
		runtime.KeepAlive(ballast)
	}()
	ready.Wait()
	defer close(done)

	res, err := fn.Call()
	if err != nil {
		t.Fatalf("noisy neighbor caused error: %v", err)
	}
	if len(res) != 1 || res[0].int() != 700000 {
		t.Fatalf("unexpected result: %v", res)
	}
	if g.ext().lastLiveAt != beforeAt {
		t.Fatalf("liveSize was spuriously triggered: before=%d after=%d", beforeAt, g.ext().lastLiveAt)
	}
}

func TestMemoryLimitDoSVectors(t *testing.T) {
	cases := []struct {
		name string
		lim  int64
		src  string
	}{
		{
			name: "dense_array_grow",
			lim:  2 << 20,
			src:  `local t = {} for i = 1, 1000000 do t[i] = i end`,
		},
		{
			name: "sparse_hash_rehash",
			lim:  2 << 20,
			src:  `local t = {} for i = 1, 1000000 do t[i * 100000] = i end`,
		},
		{
			name: "short_string_rep",
			lim:  2 << 20,
			src:  `local t = {} for i = 1, 200000 do t[i] = string.rep("x", 64) end`,
		},
		{
			name: "coroutine_flood",
			lim:  2 << 20,
			src:  `local t = {} for i = 1, 50000 do t[i] = coroutine.create(function() end) end`,
		},
		{
			name: "load_compile_flood",
			lim:  2 << 20,
			src:  `local t = {} for i = 1, 50000 do t[i] = load("return " .. i) end`,
		},
		{
			name: "deep_recursion_stack",
			lim:  1 << 20,
			src: `local function f(n)
				if n > 0 then
					local a, b, c, d, e, g, h, k = n, n, n, n, n, n, n, n
					return f(n - 1) + a + b + c + d + e + g + h + k
				end
				return 0
			end
			return f(100000)`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := New(WithLibs(LibSafe), WithMemoryLimit(tc.lim), WithTimeout(5*time.Second))
			defer g.Close()
			_, err := g.DoString(tc.src)
			if !errors.Is(err, ErrMemoryLimit) {
				t.Fatalf("%s: want ErrMemoryLimit, got %v", tc.name, err)
			}
		})
	}

	t.Run("pack_padding_bomb", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithTimeout(5*time.Second))
		defer g.Close()
		if _, err := g.DoString(`f = ("x"):rep(100000)`); err != nil {
			t.Fatal(err)
		}
		g.SetMemoryLimit(g.UsedMemory() + 48<<10)
		_, err := g.DoString(`return string.pack(f)`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("pack_padding_bomb: want ErrMemoryLimit, got %v", err)
		}
	})

	t.Run("pack_padding_inline", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithTimeout(5*time.Second))
		defer g.Close()
		g.SetMemoryLimit(g.UsedMemory() + 140<<10)
		_, err := g.DoString(`return string.pack(("x"):rep(100000))`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("pack_padding_inline: want ErrMemoryLimit, got %v", err)
		}
	})

	t.Run("host_table_rawsetint", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(512<<10))
		defer g.Close()
		tb := g.NewTable()
		if err := g.Set("t", tb); err != nil {
			t.Fatal(err)
		}
		for i := int64(1); i <= 60000; i++ {
			tb.RawSetInt(i, mkInt(i))
		}
		_, err := g.DoString(`return #t`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("host_table_rawsetint: want ErrMemoryLimit, got %v", err)
		}
	})
}

func TestMemoryLimitGarbageChurnAndPcallRetry(t *testing.T) {
	g := New(WithLibs(LibSafe), WithMemoryLimit(2<<20))
	defer g.Close()

	res, err := g.DoString(`
		local n = 0
		for i = 1, 50000 do
			local tmp = { i, string.rep("a", 128) }
			n = n + #tmp[2]
		end
		return n
	`)
	if err != nil {
		t.Fatalf("garbage churn failed: %v", err)
	}
	if len(res) != 1 || res[0].int() != 50000*128 {
		t.Fatalf("unexpected churn result: %v", res)
	}

	res, err = g.DoString(`
		local hold = {}
		local function fill(ch)
			for i = 1, 100000 do
				hold[#hold + 1] = string.rep(ch, 128)
			end
		end
		local ok1, err1 = pcall(fill, "z")
		local ok2, err2 = pcall(fill, "y")
		hold = nil
		local ok3 = pcall(function()
			local s = string.rep("q", 1024)
			return #s
		end)
		return ok1, tostring(err1), ok2, tostring(err2), ok3
	`)
	if err != nil {
		var le *Error
		if errors.As(err, &le) {
			t.Fatalf("pcall retry script failed: %v\n%s", err, le.Traceback)
		}
		t.Fatalf("pcall retry script failed: %v", err)
	}
	if res[0].Truthy() || res[2].Truthy() || !res[4].Truthy() {
		t.Fatalf("unexpected pcall outcomes: %v", res)
	}
	if res[1].String() != "not enough memory" || res[3].String() != "not enough memory" {
		t.Fatalf("unexpected pcall errors: %q, %q", res[1].String(), res[3].String())
	}
}

func TestMemoryLimitArmWithoutMemoryLimit(t *testing.T) {
	g := New(WithLibs(LibSafe), WithTimeout(time.Second))
	defer g.Close()
	if g.memNext != math.MaxInt64 || g.ext().memLim != 0 {
		t.Fatalf("before call: memNext=%d memLim=%d", g.memNext, g.ext().memLim)
	}
	res, err := g.DoString(`local s = 0 for i = 1, 10000 do s = s + i end return s`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].int() != 50005000 {
		t.Fatalf("unexpected sum: %v", res)
	}
	if g.memNext != math.MaxInt64 || g.ext().memLim != 0 {
		t.Fatalf("after call: memNext=%d memLim=%d", g.memNext, g.ext().memLim)
	}
}

func TestMemoryLimitDynamicAndSampleHook(t *testing.T) {
	t.Run("lower_and_raise_in_callback", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(16<<20))
		defer g.Close()
		if err := g.Set("set_lim", func(n int64) { g.SetMemoryLimit(n) }); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`
			local t = {}
			for i = 1, 2000 do t[i] = string.rep("x", 256) end
			set_lim(64 * 1024)
			for i = 1, 100 do end
		`)
		if !errors.Is(err, ErrMemoryLimit) {
			t.Fatalf("lowering limit: want ErrMemoryLimit, got %v", err)
		}

		res, err := g.DoString(`
			set_lim(16 * 1024 * 1024)
			local s = string.rep("a", 512 * 1024)
			return #s
		`)
		if err != nil || len(res) != 1 || res[0].int() != 512*1024 {
			t.Fatalf("raising limit: got %v, %v", res, err)
		}
	})

	t.Run("clear_to_zero_preserves_sample_hook", func(t *testing.T) {
		g := New(WithLibs(LibSafe), WithMemoryLimit(16<<20))
		defer g.Close()
		var samples atomic.Int64
		g.SetSampleHook(100, func(SampleInfo) error {
			samples.Add(1)
			return nil
		})
		if err := g.Set("clear_lim", func() { g.SetMemoryLimit(0) }); err != nil {
			t.Fatal(err)
		}
		res, err := g.DoString(`
			local s = 0
			for i = 1, 5000 do
				if i == 1000 then clear_lim() end
				s = s + i
			end
			return s
		`)
		if err != nil || len(res) != 1 || res[0].int() != 12502500 {
			t.Fatalf("got %v, %v", res, err)
		}
		if g.memNext != math.MaxInt64 || g.ext().memLim != 0 {
			t.Fatalf("expected disabled memory limit, got memNext=%d memLim=%d", g.memNext, g.ext().memLim)
		}
		if got := samples.Load(); got < 30 {
			t.Fatalf("expected sample hook to keep firing after SetMemoryLimit(0), got %d samples", got)
		}
	})
}

func BenchmarkParallelMemoryLimit(b *testing.B) {
	src := `local s = 0 for i = 1, 50000 do s = s + (i % 7) end return s`
	chunk, err := Compile(src, "=bench")
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mem  int64
	}{
		{"mem=0", 0},
		{"mem=256MiB", 256 << 20},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.RunParallel(func(pb *testing.PB) {
				var opts []Option
				opts = append(opts, WithLibs(LibSafe))
				if tc.mem > 0 {
					opts = append(opts, WithMemoryLimit(tc.mem))
				}
				g := New(opts...)
				defer g.Close()
				fn, err := g.LoadChunk(chunk)
				if err != nil {
					b.Error(err)
					return
				}
				for pb.Next() {
					if _, err := fn.Call(); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
