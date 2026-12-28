package oboro

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSampleHookNumLoop(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	var infos []SampleInfo
	g.SetSampleHook(512, func(in SampleInfo) error {
		infos = append(infos, in)
		return nil
	})
	if g.main.trace {
		t.Fatal("SetSampleHook must not set trace")
	}
	res, err := g.DoString(`
local sum = 0
for i = 1, 5000 do
	sum = sum + i
end
return sum
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0] != mkInt(12502500) {
		t.Fatalf("unexpected result: %v", res)
	}
	if len(infos) < 5 {
		t.Fatalf("expected multiple samples inside numloop, got %d", len(infos))
	}
	for i, in := range infos {
		if in.PC < 0 || in.Line <= 0 || in.Source == "" {
			t.Fatalf("sample %d invalid: %+v", i, in)
		}
	}
}

func TestSampleHookWhileAndNamedCall(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	fn, err := g.Load(`
local function worker(n)
	local s = 0
	local i = 0
	while i < n do
		i = i + 1
		s = s + i
	end
	return s
end
local r = worker(4000)
return r
`, "=named")
	if err != nil {
		t.Fatal(err)
	}
	var count int
	sawWorker := false
	g.SetSampleHook(256, func(in SampleInfo) error {
		count++
		if in.Source != "named" || in.Line <= 0 || in.PC < 0 {
			t.Errorf("bad sample info: %+v", in)
		}
		if in.Name == "worker" {
			sawWorker = true
		}
		return nil
	})
	res, err := fn.Call()
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0] != mkInt(8002000) {
		t.Fatalf("unexpected result: %v", res)
	}
	if count < 10 {
		t.Fatalf("expected >= 10 samples, got %d", count)
	}
	if !sawWorker {
		t.Fatal("expected at least one sample with Name == worker")
	}
}

func TestSampleHookAllLimitsAndStepParity(t *testing.T) {
	const src = `
local sum = 0
for i = 1, 10000 do
	sum = sum + i
end
return sum
`
	runSteps := func(sample bool) (int64, int, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		g := New(
			WithLibs(LibBase),
			WithStepLimit(4000),
			WithTimeout(5*time.Second),
			WithMemoryLimit(16<<20),
			WithContext(ctx),
		)
		defer g.Close()
		var samples int
		if sample {
			g.SetSampleHook(512, func(in SampleInfo) error {
				samples++
				return nil
			})
		}
		_, err := g.DoString(src)
		return g.ext().stepsUse, samples, err
	}
	baseSteps, _, baseErr := runSteps(false)
	sampSteps, samples, sampErr := runSteps(true)
	if !errors.Is(baseErr, ErrStepLimit) || !errors.Is(sampErr, ErrStepLimit) {
		t.Fatalf("expected ErrStepLimit: base=%v samp=%v", baseErr, sampErr)
	}
	if baseSteps != sampSteps {
		t.Fatalf("step count distorted by sampling: base=%d samp=%d", baseSteps, sampSteps)
	}
	if samples == 0 {
		t.Fatal("expected samples before step limit")
	}
}

func TestSampleHookIntervalAboveStepSlice(t *testing.T) {
	g := New(WithLibs(LibBase), WithStepLimit(50000))
	defer g.Close()
	var count int
	g.SetSampleHook(2500, func(SampleInfo) error {
		count++
		return nil
	})
	_, err := g.DoString(`local s = 0 for i = 1, 10000 do s = s + i end return s`)
	if err != nil {
		t.Fatal(err)
	}
	if count < 3 || count > 5 {
		t.Fatalf("expected ~4 samples at interval 2500 over 10000 steps, got %d", count)
	}
}

func TestSampleHookCoroutine(t *testing.T) {
	g := New(WithLibs(LibBase | LibCoroutine))
	defer g.Close()
	fn, err := g.Load(`
local s = 0
for i = 1, 3000 do
	s = s + i
	if i == 1500 then coroutine.yield(s) end
end
return s
`, "=coro")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	g.SetSampleHook(300, func(in SampleInfo) error {
		count++
		if in.Source != "coro" || in.Line <= 0 || in.PC < 0 {
			t.Errorf("unexpected coroutine sample: %+v", in)
		}
		return nil
	})
	v1, err := co.Resume()
	if err != nil || len(v1) != 1 || v1[0] != mkInt(1125750) {
		t.Fatalf("resume 1: %v %v", v1, err)
	}
	c1 := count
	v2, err := co.Resume()
	if err != nil || !co.Done() || len(v2) != 1 || v2[0] != mkInt(4501500) {
		t.Fatalf("resume 2: %v %v", v2, err)
	}
	if c1 == 0 || count <= c1 {
		t.Fatalf("expected samples in both resumes: c1=%d total=%d", c1, count)
	}
}

func TestSampleHookErrorHandling(t *testing.T) {
	sentinel := errors.New("sample abort")
	g := New(WithLibs(LibBase))
	defer g.Close()
	var count int
	g.SetSampleHook(200, func(SampleInfo) error {
		count++
		if count == 2 {
			return sentinel
		}
		return nil
	})
	res, err := g.DoString(`
local ok, err = pcall(function()
	local s = 0
	for i = 1, 5000 do s = s + i end
	return s
end)
return ok, err
`)
	if err != nil {
		t.Fatalf("pcall should catch sample error, got %v", err)
	}
	if len(res) != 2 || res[0].Truthy() {
		t.Fatalf("expected pcall false, got %v", res)
	}
	if errObj, ok := res[1].UserData(); !ok || !errors.Is(errObj.(error), sentinel) {
		t.Fatalf("expected sentinel error inside pcall, got %v", res[1])
	}

	count = 0
	_, err = g.DoString(`local s = 0 for i = 1, 5000 do s = s + i end return s`)
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected uncaught sentinel error, got %v", err)
	}
}

func TestSampleHookRemoveAndReentrant(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()

	var count int
	g.SetSampleHook(200, func(SampleInfo) error {
		count++
		g.RemoveSampleHook()
		return nil
	})
	if _, err := g.DoString(`local s = 0 for i = 1, 5000 do s = s + i end return s`); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 sample after re-entrant remove, got %d", count)
	}
	if _, err := g.DoString(`local s = 0 for i = 1, 5000 do s = s + i end return s`); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected no more samples after remove, got %d", count)
	}

	var first, second int
	g.SetSampleHook(1000, func(SampleInfo) error {
		first++
		g.SetSampleHook(100, func(SampleInfo) error {
			second++
			return nil
		})
		return nil
	})
	if _, err := g.DoString(`local s = 0 for i = 1, 2000 do s = s + i end return s`); err != nil {
		t.Fatal(err)
	}
	if first != 1 || second < 5 {
		t.Fatalf("re-entrant replace failed: first=%d second=%d", first, second)
	}

	g.SetSampleHook(0, nil)
	g.SetSampleHook(-5, func(SampleInfo) error { return errors.New("should not run") })
	if _, err := g.DoString(`local s = 0 for i = 1, 2000 do s = s + i end return s`); err != nil {
		t.Fatal(err)
	}
}

func TestSampleHookCoexistsWithHookAndFinalizer(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	var hookN, sampleN int
	g.SetHook(HookCall, 0, func(HookInfo) error {
		hookN++
		return nil
	})
	g.SetSampleHook(200, func(SampleInfo) error {
		sampleN++
		return nil
	})
	if _, err := g.DoString(`
local function step(x) return x + 1 end
local s = 0
for i = 1, 1000 do s = step(s) end
return s
`); err != nil {
		t.Fatal(err)
	}
	if hookN < 1000 || sampleN < 3 {
		t.Fatalf("expected both hook and sample to fire: hookN=%d sampleN=%d", hookN, sampleN)
	}

	g.RemoveHook()
	var finSamples int
	g.SetSampleHook(100, func(SampleInfo) error {
		finSamples++
		return nil
	})
	if _, err := g.DoString(`
do
	local t = setmetatable({}, {
		__gc = function()
			local s = 0
			for i = 1, 500 do s = s + i end
		end
	})
end
collectgarbage()
`); err != nil {
		t.Fatal(err)
	}
	if finSamples != 0 {
		t.Fatalf("expected sampler suppressed during __gc finalizer, got %d", finSamples)
	}
}

func TestSampleHookShortCallsAccumulate(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	fn, err := g.Load(`local s = 0 for i = 1, 200 do s = s + i end return s`, "=short")
	if err != nil {
		t.Fatal(err)
	}
	var count int
	g.SetSampleHook(500, func(SampleInfo) error {
		count++
		return nil
	})
	for range 20 {
		if _, err := fn.Call(); err != nil {
			t.Fatal(err)
		}
	}
	if count < 5 {
		t.Fatalf("expected samples to accumulate across short calls, got %d", count)
	}
}

func TestSampleHookInfoAllocs(t *testing.T) {
	const src = `local s = 0
for i = 1, 2000 do
	s = s + i
end
return s`
	for _, tc := range []struct {
		name  string
		chunk string
	}{
		{"named", "=allocs"},
		{"rawSource", src},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := New(WithLibs(LibBase))
			defer g.Close()
			fn, err := g.Load(src, tc.chunk)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fn.Call(); err != nil {
				t.Fatal(err)
			}
			baseAllocs := testing.AllocsPerRun(50, func() {
				if _, err := fn.Call(); err != nil {
					t.Fatal(err)
				}
			})
			for _, every := range []int64{500, 200} {
				var samples int
				var last SampleInfo
				g.SetSampleHook(every, func(in SampleInfo) error {
					samples++
					last = in
					return nil
				})
				if _, err := fn.Call(); err != nil {
					t.Fatal(err)
				}
				if samples == 0 || last.Line <= 0 || last.Source == "" {
					t.Fatalf("every=%d: expected live samples, got samples=%d last=%+v", every, samples, last)
				}
				samples = 0
				sampAllocs := testing.AllocsPerRun(50, func() {
					if _, err := fn.Call(); err != nil {
						t.Fatal(err)
					}
				})
				if samples == 0 {
					t.Fatalf("every=%d: no samples fired during AllocsPerRun", every)
				}
				if sampAllocs > baseAllocs {
					t.Fatalf("every=%d: sampling added allocs: base=%.2f sampled=%.2f", every, baseAllocs, sampAllocs)
				}
			}
		})
	}
}

func TestSampleHookReentrantStackGrowth(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want int64
	}{
		{
			name: "forLoop",
			src:  `local s = 0 for i = 1, 10 do s = s + i end return s`,
			want: 55,
		},
		{
			name: "whileLoop",
			src:  `local s, i = 0, 0 while i < 10 do i = i + 1 s = s + i end return s`,
			want: 55,
		},
		{
			name: "ipairsLoop",
			src:  `local t = {1,2,3,4,5,6,7,8,9,10} local s = 0 for _, v in ipairs(t) do s = s + v end return s`,
			want: 55,
		},
		{
			name: "tailCall",
			src:  `local function sum(n, acc) if n == 0 then return acc end return sum(n - 1, acc + n) end return sum(10, 0)`,
			want: 55,
		},
		{
			name: "recursiveCall",
			src:  `local function sum(n) if n == 0 then return 0 end return n + sum(n - 1) end return sum(10)`,
			want: 55,
		},
		{
			name: "numLoopDeepFrames",
			src:  `local s = 0 for i = 1, 2000 do s = s + i end return s`,
			want: 2001000,
		},
	}
	for _, tc := range cases {
		for _, nargs := range []int{0, 256, 1024} {
			t.Run(fmt.Sprintf("%s/args%d", tc.name, nargs), func(t *testing.T) {
				g := New(WithLibs(LibBase))
				defer g.Close()
				inner, err := g.Load(`local function d(k, ...) if k == 0 then return select("#", ...) end return d(k - 1, ...) end return d(40, ...)`, "=inner")
				if err != nil {
					t.Fatal(err)
				}
				args := make([]any, nargs)
				for i := range args {
					args[i] = i + 1
				}
				every := int64(1)
				if tc.name == "numLoopDeepFrames" {
					every = 500
				}
				var fired int
				g.SetSampleHook(every, func(SampleInfo) error {
					fired++
					out, err := inner.Call(args...)
					if err != nil {
						return err
					}
					if len(out) != 1 || out[0] != mkInt(int64(nargs)) {
						return fmt.Errorf("inner got %v, want %d", out, nargs)
					}
					return nil
				})
				res, err := g.DoString(tc.src)
				if err != nil {
					t.Fatal(err)
				}
				if len(res) != 1 || res[0] != mkInt(tc.want) {
					t.Fatalf("corrupted result: got %v, want %d (fired=%d)", res, tc.want, fired)
				}
				if fired == 0 {
					t.Fatal("expected sample hook to fire")
				}
			})
		}
	}
}

func TestSampleHookShortCallsExact(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stepLimit int64
		every     int64
		want      int
	}{
		{"unlimited/every1", 0, 1, 100},
		{"unlimited/every5", 0, 5, 20},
		{"step100/every1", 100, 1, 100},
		{"step100/every5", 100, 5, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opts []Option
			opts = append(opts, WithLibs(LibBase))
			if tc.stepLimit > 0 {
				opts = append(opts, WithStepLimit(tc.stepLimit))
			}
			g := New(opts...)
			defer g.Close()
			fn, err := g.Load("return 1", "=ret1")
			if err != nil {
				t.Fatal(err)
			}
			var fired int
			g.SetSampleHook(tc.every, func(SampleInfo) error {
				fired++
				return nil
			})
			for range 100 {
				v, err := fn.Call()
				if err != nil || len(v) != 1 || v[0] != mkInt(1) {
					t.Fatalf("unexpected call result: %v %v", v, err)
				}
			}
			if fired != tc.want {
				t.Fatalf("fired=%d, want %d", fired, tc.want)
			}
		})
	}
}

func BenchmarkSampleHook(b *testing.B) {
	code, err := Compile("local sum = 0\nfor i = 1, 1024 do\n\tsum = sum + i\nend\nreturn sum", "=sample")
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"direct", "hookCount512", "sample512", "sample1000", "sampleWithStepLimit"} {
		b.Run(mode, func(b *testing.B) {
			opts := []Option{WithLibs(LibBase)}
			if mode == "sampleWithStepLimit" || mode == "direct" || mode == "hookCount512" {
				opts = append(opts, WithStepLimit(20000))
			}
			g := New(opts...)
			defer g.Close()
			fn, err := g.LoadChunk(code)
			if err != nil {
				b.Fatal(err)
			}
			var samples int64
			switch mode {
			case "hookCount512":
				g.SetHook(HookCount, 512, func(HookInfo) error {
					samples++
					return nil
				})
			case "sample512", "sampleWithStepLimit":
				g.SetSampleHook(512, func(SampleInfo) error {
					samples++
					return nil
				})
			case "sample1000":
				g.SetSampleHook(1000, func(SampleInfo) error {
					samples++
					return nil
				})
			}
			if res, err := fn.Call(); err != nil || len(res) != 1 || res[0] != mkInt(524800) {
				b.Fatal(res, err)
			}
			samples = 0
			b.ReportAllocs()
			for b.Loop() {
				if res, err := fn.Call(); err != nil || len(res) != 1 || res[0] != mkInt(524800) {
					b.Fatal(res, err)
				}
			}
			if samples > 0 {
				b.ReportMetric(float64(samples)/float64(b.N), "samples/op")
			}
		})
	}
}

func newReentrantInner(t *testing.T, g *State) (Function, []any) {
	t.Helper()
	inner, err := g.Load(`local function d(k, ...) if k == 0 then return select("#", ...) end return d(k - 1, ...) end return d(40, ...)`, "=inner")
	if err != nil {
		t.Fatal(err)
	}
	args := make([]any, 1024)
	for i := range args {
		args[i] = i + 1
	}
	return inner, args
}

func TestSampleHookReloadSites(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		every int64
		check func(t *testing.T, res []Value)
	}{
		{
			name:  "forLoopFloat",
			src:   `local s = 0.0 for x = 1.0, 10.0, 1.0 do s = s + x end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 {
					t.Fatalf("len=%d want 1", len(res))
				}
				f, ok := res[0].Float()
				if !ok || f != 55.0 {
					t.Fatalf("got %v want 55.0", res[0])
				}
			},
		},
		{
			name:  "forLoopFloatNegStep",
			src:   `local s = 0.0 for x = 10.0, 1.0, -1.0 do s = s + x end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 {
					t.Fatalf("len=%d want 1", len(res))
				}
				f, ok := res[0].Float()
				if !ok || f != 55.0 {
					t.Fatalf("got %v want 55.0", res[0])
				}
			},
		},
		{
			name:  "forLoopIntNegStep",
			src:   `local s = 0 for i = 10, 1, -1 do s = s + i end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 || res[0] != mkInt(55) {
					t.Fatalf("got %v want 55", res)
				}
			},
		},
		{
			name:  "fuseTForPairsArray",
			src:   `local t = {1,2,3,4,5,6,7,8,9,10} local s = 0 for k, v in pairs(t) do s = s + k + v end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 || res[0] != mkInt(110) {
					t.Fatalf("got %v want 110", res)
				}
			},
		},
		{
			name:  "fuseTForPairsHash",
			src:   `local t = {a=1,b=2,c=3,d=4,e=5,f=6,g=7,h=8,i=9,j=10} local s = 0 for k, v in pairs(t) do s = s + v end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 || res[0] != mkInt(55) {
					t.Fatalf("got %v want 55", res)
				}
			},
		},
		{
			name:  "fuseTForIpairs",
			src:   `local t = {1,2,3,4,5,6,7,8,9,10} local s = 0 for i, v in ipairs(t) do s = s + i * v end return s`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 || res[0] != mkInt(385) {
					t.Fatalf("got %v want 385", res)
				}
			},
		},
		{
			name: "opTForLoopCustomLuaIter",
			src: `
local function iter(s, i)
	i = i + 1
	if i <= s then return i end
end
local sum = 0
for v in iter, 10, 0 do
	sum = sum + v
end
return sum`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 1 || res[0] != mkInt(55) {
					t.Fatalf("got %v want 55", res)
				}
			},
		},
		{
			name: "opCallMultiReturnArgs",
			src: `
local function gen()
	return 1, 2, 3, 4, 5, 6, 7, 8, 9, 10
end
local function sum(...)
	local n = select("#", ...)
	local s = 0
	for i = 1, n do
		s = s + select(i, ...)
	end
	return n, s
end
local total = 0
local lastN = 0
for r = 1, 5 do
	local n, s = sum(gen())
	lastN = n
	total = total + s
end
return lastN, total`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 2 || res[0] != mkInt(10) || res[1] != mkInt(275) {
					t.Fatalf("got %v want [10 275]", res)
				}
			},
		},
		{
			name: "opTailCallMultiReturnArgs",
			src: `
local function gen(base)
	return base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9, base+10
end
local function tail(...)
	local n = select("#", ...)
	local s = 0
	for i = 1, n do
		s = s + select(i, ...)
	end
	return n, s
end
local function wrap(base)
	return tail(gen(base))
end
local total = 0
local lastN = 0
for r = 1, 5 do
	local n, s = wrap(0)
	lastN = n
	total = total + s
end
return lastN, total`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 2 || res[0] != mkInt(10) || res[1] != mkInt(275) {
					t.Fatalf("got %v want [10 275]", res)
				}
			},
		},
		{
			name: "opCallMultiReturnArgsWithPrefix",
			src: `
local function gen()
	return 3, 4, 5, 6, 7, 8, 9, 10
end
local function sum(a, b, ...)
	local s = a + b
	local n = select("#", ...)
	for i = 1, n do
		s = s + select(i, ...)
	end
	return n + 2, s
end
return sum(1, 2, gen())`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 2 || res[0] != mkInt(10) || res[1] != mkInt(55) {
					t.Fatalf("got %v want [10 55]", res)
				}
			},
		},
		{
			name: "opTailCallMultiReturnArgsWithPrefix",
			src: `
local function gen()
	return 3, 4, 5, 6, 7, 8, 9, 10
end
local function tail(a, b, ...)
	local s = a + b
	local n = select("#", ...)
	for i = 1, n do
		s = s + select(i, ...)
	end
	return n + 2, s
end
local function wrap()
	return tail(1, 2, gen())
end
return wrap()`,
			every: 1,
			check: func(t *testing.T, res []Value) {
				if len(res) != 2 || res[0] != mkInt(10) || res[1] != mkInt(55) {
					t.Fatalf("got %v want [10 55]", res)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := New(WithLibs(LibBase))
			defer g.Close()
			inner, args := newReentrantInner(t, g)
			var fired int
			g.SetSampleHook(tc.every, func(in SampleInfo) error {
				fired++
				out, err := inner.Call(args...)
				if err != nil {
					return err
				}
				if len(out) != 1 || out[0] != mkInt(1024) {
					return fmt.Errorf("inner got %v want 1024", out)
				}
				return nil
			})
			res, err := g.DoString(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, res)
			if fired == 0 {
				t.Fatal("expected sample hook to fire")
			}
		})
	}
}

func TestSampleHookReloadWithLineHook(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	inner, args := newReentrantInner(t, g)
	var lineHits, sampleHits int
	g.SetHook(HookLine, 0, func(in HookInfo) error {
		lineHits++
		return nil
	})
	g.SetSampleHook(1, func(in SampleInfo) error {
		sampleHits++
		out, err := inner.Call(args...)
		if err != nil {
			return err
		}
		if len(out) != 1 || out[0] != mkInt(1024) {
			return fmt.Errorf("inner got %v want 1024", out)
		}
		return nil
	})
	res, err := g.DoString(`
local function iter(s, i)
	i = i + 1
	if i <= s then return i end
end
local function gen()
	return 1, 2, 3, 4, 5, 6, 7, 8, 9, 10
end
local function sum(...)
	local s = 0
	for i = 1, select("#", ...) do
		s = s + select(i, ...)
	end
	return s
end
local function tail(...)
	return sum(...)
end
local a = 0
for i = 1, 5 do
	a = a + i
end
local b = 0
for x = 1.0, 5.0, 1.0 do
	b = b + x
end
local c = 0
for v in iter, 5, 0 do
	c = c + v
end
local d = tail(gen())
local e = 0
local t = {1, 2, 3, 4, 5}
for _, v in ipairs(t) do
	e = e + v
end
return a + b + c + d + e
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0] != mkInt(115) {
		f, ok := res[0].Float()
		if !ok || f != 115.0 {
			t.Fatalf("got %v want 115", res)
		}
	}
	if lineHits == 0 || sampleHits == 0 {
		t.Fatalf("expected both hooks to fire: lineHits=%d sampleHits=%d", lineHits, sampleHits)
	}
}

func TestSampleHookXpcallAndTraceback(t *testing.T) {
	sentinel := errors.New("xpcall sample error")
	g := New(WithLibs(LibBase | LibDebug))
	defer g.Close()
	var fired int
	var sampleLine int
	g.SetSampleHook(100, func(in SampleInfo) error {
		fired++
		if fired == 2 {
			sampleLine = in.Line
			return sentinel
		}
		return nil
	})
	res, err := g.DoString(`
local function target()
	local s = 0
	for i = 1, 2000 do
		s = s + i
	end
	return s
end
local function handler(e)
	return {e, debug.traceback("tb", 2)}
end
local ok, info = xpcall(target, handler)
if ok then
	return ok, nil, nil
end
return ok, info[1], info[2]
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("len=%d want 3: %v", len(res), res)
	}
	if res[0].Truthy() {
		t.Fatalf("expected xpcall ok == false, got %v", res)
	}
	ud, ok := res[1].UserData()
	if !ok {
		t.Fatalf("expected error userdata, got %v", res[1])
	}
	gotErr, ok := ud.(error)
	if !ok || !errors.Is(gotErr, sentinel) {
		t.Fatalf("expected sentinel error, got %v", ud)
	}
	tb, ok := res[2].Str()
	wantLine := ":" + strconv.Itoa(sampleLine) + ":"
	if !ok || !strings.Contains(tb, "tb") || !strings.Contains(tb, "stack traceback:") || !strings.Contains(tb, "xpcall") || !strings.Contains(tb, wantLine) {
		t.Fatalf("unexpected traceback (want %q): %q", wantLine, tb)
	}
	if sampleLine <= 0 {
		t.Fatalf("expected positive sampleLine, got %d", sampleLine)
	}
	g.RemoveSampleHook()
	after, err := g.DoString("return 123")
	if err != nil || len(after) != 1 || after[0] != mkInt(123) {
		t.Fatalf("state unusable after xpcall: %v %v", after, err)
	}
}

func TestSampleHookErrorLineNumLoop(t *testing.T) {
	sentinel := errors.New("numloop abort")
	g := New(WithLibs(LibBase | LibDebug))
	defer g.Close()
	src := "local s = 0\nfor i = 1, 5000 do\n\ts = s + i\nend\nreturn s\n"
	fn, err := g.Load(src, "=numloop_err")
	if err != nil {
		t.Fatal(err)
	}
	var sampleIn SampleInfo
	var count int
	g.SetSampleHook(500, func(in SampleInfo) error {
		count++
		if count == 3 {
			sampleIn = in
			return sentinel
		}
		return nil
	})
	_, err = fn.Call()
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if sampleIn.Source != "numloop_err" {
		t.Fatalf("source=%q want numloop_err", sampleIn.Source)
	}
	if sampleIn.Line != 2 && sampleIn.Line != 3 {
		t.Fatalf("sample line=%d want 2 or 3 (in loop)", sampleIn.Line)
	}
	g.RemoveSampleHook()
	count = 0
	g.SetSampleHook(500, func(in SampleInfo) error {
		count++
		if count == 3 {
			sampleIn = in
			return sentinel
		}
		return nil
	})
	tbFn, err := g.Load(`
local function loopfn()
	local s = 0
	for i = 1, 5000 do
		s = s + i
	end
	return s
end
local ok, tb = xpcall(loopfn, function(e)
	return debug.traceback("", 2)
end)
return ok, tb
`, "=numloop_tb")
	if err != nil {
		t.Fatal(err)
	}
	res, err := tbFn.Call()
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Truthy() {
		t.Fatal("expected xpcall failure")
	}
	tb, _ := res[1].Str()
	wantLine := "numloop_tb:" + strconv.Itoa(sampleIn.Line) + ":"
	if !strings.Contains(tb, wantLine) {
		t.Fatalf("traceback %q missing %q (sampleIn=%+v)", tb, wantLine, sampleIn)
	}
}

func TestSampleHookErrorLineWhileLoop(t *testing.T) {
	sentinel := errors.New("while abort")
	g := New(WithLibs(LibBase | LibDebug))
	defer g.Close()
	fn, err := g.Load(`
local function wloop()
	local i = 0
	while i < 5000 do
		i = i + 1
	end
	return i
end
local ok, tb = xpcall(wloop, function(e)
	return debug.traceback("", 2)
end)
return ok, tb
`, "=while_tb")
	if err != nil {
		t.Fatal(err)
	}
	var sampleIn SampleInfo
	var count int
	g.SetSampleHook(300, func(in SampleInfo) error {
		count++
		if count == 2 {
			sampleIn = in
			return sentinel
		}
		return nil
	})
	res, err := fn.Call()
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Truthy() {
		t.Fatal("expected xpcall failure")
	}
	tb, _ := res[1].Str()
	if sampleIn.Line != 4 && sampleIn.Line != 5 {
		t.Fatalf("sample line=%d want 4 or 5", sampleIn.Line)
	}
	wantLine := "while_tb:" + strconv.Itoa(sampleIn.Line) + ":"
	if !strings.Contains(tb, wantLine) {
		t.Fatalf("traceback %q missing %q (sampleIn=%+v)", tb, wantLine, sampleIn)
	}
}

func TestSampleHookReentrantLuaError(t *testing.T) {
	t.Run("caughtInsideHook", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		boom, err := g.Load(`error("inner boom")`, "=boom")
		if err != nil {
			t.Fatal(err)
		}
		var caught int
		g.SetSampleHook(100, func(SampleInfo) error {
			if _, err := boom.Call(); err != nil {
				if strings.Contains(err.Error(), "inner boom") {
					caught++
				} else {
					return err
				}
			}
			return nil
		})
		res, err := g.DoString(`local s = 0 for i = 1, 500 do s = s + i end return s`)
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 1 || res[0] != mkInt(125250) {
			t.Fatalf("got %v want 125250", res)
		}
		if caught == 0 {
			t.Fatal("expected inner lua error to be caught inside hook")
		}
	})

	t.Run("returnedFromHook", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		boom, err := g.Load(`error("inner fatal")`, "=boom2")
		if err != nil {
			t.Fatal(err)
		}
		var fired int
		g.SetSampleHook(100, func(SampleInfo) error {
			fired++
			if fired == 2 {
				_, err := boom.Call()
				return err
			}
			return nil
		})
		_, err = g.DoString(`local s = 0 for i = 1, 500 do s = s + i end return s`)
		if err == nil || !strings.Contains(err.Error(), "inner fatal") {
			t.Fatalf("expected inner fatal error, got %v", err)
		}
		g.RemoveSampleHook()
		after, err := g.DoString("return 7")
		if err != nil || len(after) != 1 || after[0] != mkInt(7) {
			t.Fatalf("state broken after returned lua error: %v %v", after, err)
		}
	})
}

func TestSampleHookGoPanicCleanup(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
	}{
		{"topLevel", `local i = 0 while i < 500 do i = i + 1 end return i`},
		{"insidePcall", `local ok, err = pcall(function() local i = 0 while i < 500 do i = i + 1 end return i end) return ok, err`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := New(WithLibs(LibBase))
			defer g.Close()
			panicked := false
			g.SetSampleHook(100, func(SampleInfo) error {
				if !panicked {
					panicked = true
					panic("hook boom")
				}
				return nil
			})
			_, err := g.DoString(tc.src)
			if !panicked {
				t.Fatal("sample hook did not fire")
			}
			if err == nil || !strings.Contains(err.Error(), "hook boom") {
				t.Fatalf("expected internal panic error containing hook boom, got %v", err)
			}
			if g.ext().inSample {
				t.Fatal("x.inSample stayed true after panic")
			}
			if g.atLoop {
				t.Fatal("g.atLoop stayed true after panic")
			}
			var afterHits int
			g.SetSampleHook(100, func(SampleInfo) error {
				afterHits++
				return nil
			})
			res, err := g.DoString(`local s = 0 for i = 1, 500 do s = s + i end return s`)
			if err != nil {
				t.Fatalf("state unusable after panic: %v", err)
			}
			if len(res) != 1 || res[0] != mkInt(125250) {
				t.Fatalf("got %v want 125250", res)
			}
			if afterHits == 0 {
				t.Fatal("sample hook stopped firing after panic recovery")
			}
		})
	}
}

func TestSampleHookMetadataEdgeCases(t *testing.T) {
	t.Run("tailCall", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		fn, err := g.Load(`
local function target(n)
	if n == 0 then return 42 end
	local s = 0
	for i = 1, n do
		s = s + i
	end
	return s
end
local function launcher(n)
	return target(n)
end
return launcher(500)
`, "=tail_meta")
		if err != nil {
			t.Fatal(err)
		}
		sawTail := false
		g.SetSampleHook(1, func(in SampleInfo) error {
			if in.Source != "tail_meta" || in.PC < 0 || (in.PC > 0 && in.Line <= 0) {
				t.Errorf("invalid tail sample: %+v", in)
			}
			if in.Line >= 3 && in.Line <= 8 && in.Name == "" {
				sawTail = true
			}
			return nil
		})
		res, err := fn.Call()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 1 || res[0] != mkInt(125250) {
			t.Fatalf("got %v want 125250", res)
		}
		if !sawTail {
			t.Fatal("expected at least one tail-call sample with empty Name")
		}
	})

	t.Run("strippedBinaryChunk", func(t *testing.T) {
		g := New(WithLibs(LibBase|LibString), WithBinaryChunks())
		defer g.Close()
		dumpRes, err := g.DoString(`
local function work()
	local s = 0
	for i = 1, 1000 do
		s = s + i
	end
	return s
end
return string.dump(work, true)
`)
		if err != nil {
			t.Fatal(err)
		}
		bin, ok := dumpRes[0].Str()
		if !ok {
			t.Fatalf("expected string dump, got %v", dumpRes[0])
		}
		fn, err := g.Load(bin, "=stripped")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		g.SetSampleHook(200, func(in SampleInfo) error {
			count++
			if in.Line != 0 {
				t.Errorf("expected Line == 0 for stripped chunk, got %+v", in)
			}
			if in.PC < 0 {
				t.Errorf("expected PC >= 0 for stripped chunk, got %+v", in)
			}
			return nil
		})
		res, err := fn.Call()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 1 || res[0] != mkInt(500500) {
			t.Fatalf("got %v want 500500", res)
		}
		if count == 0 {
			t.Fatal("expected samples inside stripped binary chunk")
		}
	})

	t.Run("anonymousClosure", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		fn, err := g.Load(`
return (function()
	local s = 0
	for i = 1, 1000 do
		s = s + i
	end
	return s
end)()
`, "=anon")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		sawUnnamed := false
		g.SetSampleHook(200, func(in SampleInfo) error {
			count++
			if in.Source != "anon" || in.Line <= 0 || in.PC < 0 {
				t.Errorf("bad anon sample: %+v", in)
			}
			if in.Name == "" {
				sawUnnamed = true
			}
			return nil
		})
		res, err := fn.Call()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 1 || res[0] != mkInt(500500) {
			t.Fatalf("got %v want 500500", res)
		}
		if count == 0 || !sawUnnamed {
			t.Fatalf("count=%d sawUnnamed=%v", count, sawUnnamed)
		}
	})

	t.Run("nestedCoroutineResumeAndWrap", func(t *testing.T) {
		g := New(WithLibs(LibBase | LibCoroutine))
		defer g.Close()
		fn, err := g.Load(`
local function innerJob(n)
	local s = 0
	for i = 1, n do
		s = s + i
		if i == 250 then coroutine.yield(s) end
	end
	return s
end
local w = coroutine.wrap(function()
	local s = 0
	for i = 1, 300 do
		s = s + i
	end
	coroutine.yield(s)
	return s * 2
end)
local c = coroutine.create(function()
	local c2 = coroutine.create(innerJob)
	local ok1, a = coroutine.resume(c2, 500)
	assert(ok1)
	local ok2, b = coroutine.resume(c2)
	assert(ok2)
	local w1 = w()
	local w2 = w()
	return a + b + w1 + w2
end)
local ok, out = coroutine.resume(c)
assert(ok)
return out
`, "=nested_coro")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		g.SetSampleHook(100, func(in SampleInfo) error {
			count++
			if in.Source != "nested_coro" || in.PC < 0 || (in.PC > 0 && in.Line <= 0) {
				t.Errorf("bad nested coro sample: %+v", in)
			}
			return nil
		})
		res, err := fn.Call()
		if err != nil {
			t.Fatal(err)
		}
		want := int64(31375 + 125250 + 45150 + 90300)
		if len(res) != 1 || res[0] != mkInt(want) {
			t.Fatalf("got %v want %d", res, want)
		}
		if count < 5 {
			t.Fatalf("expected >= 5 samples, got %d", count)
		}
	})
}

func TestSampleHookConcurrentCompiledChunk(t *testing.T) {
	const src = `
local function work(n)
	local s = 0
	for i = 1, n do
		s = s + i
	end
	return s
end
return work(1000)
`
	for _, tc := range []struct {
		name  string
		chunk string
	}{
		{"named", "=shared_chunk"},
		{"rawSource", src},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cc, err := Compile(src, tc.chunk)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			errCh := make(chan error, 16)
			for id := range 16 {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					g := New(WithLibs(LibBase))
					defer g.Close()
					fn, err := g.LoadChunk(cc)
					if err != nil {
						errCh <- fmt.Errorf("g%d load: %w", id, err)
						return
					}
					var count int
					g.SetSampleHook(100, func(in SampleInfo) error {
						count++
						if in.Source == "" || in.Line <= 0 || in.PC < 0 {
							return fmt.Errorf("g%d bad sample: %+v", id, in)
						}
						if tc.name == "named" && in.Source != "shared_chunk" {
							return fmt.Errorf("g%d source=%q want shared_chunk", id, in.Source)
						}
						return nil
					})
					res, err := fn.Call()
					if err != nil {
						errCh <- fmt.Errorf("g%d call: %w", id, err)
						return
					}
					if len(res) != 1 || res[0] != mkInt(500500) {
						errCh <- fmt.Errorf("g%d result=%v want 500500", id, res)
						return
					}
					if count < 5 {
						errCh <- fmt.Errorf("g%d count=%d want >=5", id, count)
					}
				}(id)
			}
			wg.Wait()
			close(errCh)
			for err := range errCh {
				t.Error(err)
			}
		})
	}
}

func TestSampleHookAutoGCAndHurry(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	fn, err := g.Load(`
local t = setmetatable({a = 1, b = 2}, {
	__gc = function()
		local x = 0
		for i = 1, 200 do x = x + i end
	end
})
local s = 0
for i = 1, 100 do
	s = s + i
end
return s + t.a
`, "=gc_hurry")
	if err != nil {
		t.Fatal(err)
	}
	var samples int
	var positiveLine int
	g.SetSampleHook(200, func(in SampleInfo) error {
		samples++
		if g.ext().finOn {
			t.Errorf("sampler fired during finalizer: %+v", in)
		}
		if in.Source != "gc_hurry" || in.PC < 0 || (in.PC > 0 && in.Line <= 0) {
			t.Errorf("bad sample during gc/hurry: %+v", in)
		}
		if in.Line > 0 {
			positiveLine++
		}
		return nil
	})
	for range 150 {
		res, err := fn.Call()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) != 1 || res[0] != mkInt(5051) {
			t.Fatalf("got %v want 5051", res)
		}
	}
	if _, err := g.DoString("collectgarbage()"); err != nil {
		t.Fatal(err)
	}
	if samples < 50 || positiveLine == 0 {
		t.Fatalf("expected >= 50 samples with positive lines across 150 short calls with GC, got samples=%d positiveLine=%d", samples, positiveLine)
	}
}

func TestSampleHookDynamicToggleFromGoFunc(t *testing.T) {
	for _, stepLim := range []int64{0, 100000} {
		name := "unlimited"
		if stepLim > 0 {
			name = "stepLimited"
		}
		t.Run(name, func(t *testing.T) {
			var opts []Option
			opts = append(opts, WithLibs(LibBase))
			if stepLim > 0 {
				opts = append(opts, WithStepLimit(stepLim))
			}
			g := New(opts...)
			defer g.Close()
			var hits1, hits2 int
			if err := g.Set("enableHook", func() {
				g.SetSampleHook(100, func(SampleInfo) error {
					hits1++
					return nil
				})
			}); err != nil {
				t.Fatal(err)
			}
			if err := g.Set("changeHook", func() {
				g.SetSampleHook(50, func(SampleInfo) error {
					hits2++
					return nil
				})
			}); err != nil {
				t.Fatal(err)
			}
			if err := g.Set("disableHook", func() {
				g.RemoveSampleHook()
			}); err != nil {
				t.Fatal(err)
			}
			res, err := g.DoString(`
local s = 0
for i = 1, 500 do s = s + i end
enableHook()
for i = 1, 500 do s = s + i end
changeHook()
for i = 1, 500 do s = s + i end
disableHook()
for i = 1, 500 do s = s + i end
return s
`)
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 1 || res[0] != mkInt(4*125250) {
				t.Fatalf("got %v want %d", res, 4*125250)
			}
			if hits1 < 3 {
				t.Fatalf("expected hits1 >= 3, got %d", hits1)
			}
			if hits2 < 6 {
				t.Fatalf("expected hits2 >= 6, got %d", hits2)
			}
			prev2 := hits2
			if _, err := g.DoString(`local s = 0 for i = 1, 500 do s = s + i end return s`); err != nil {
				t.Fatal(err)
			}
			if hits2 != prev2 {
				t.Fatalf("hook fired after disable: prev=%d now=%d", prev2, hits2)
			}
		})
	}
}

func TestSampleHookSetInsideFinalizer(t *testing.T) {
	for _, stepLim := range []int64{0, 100000} {
		name := "unlimited"
		if stepLim > 0 {
			name = "stepLimited"
		}
		t.Run(name, func(t *testing.T) {
			var opts []Option
			opts = append(opts, WithLibs(LibBase))
			if stepLim > 0 {
				opts = append(opts, WithStepLimit(stepLim))
			}
			g := New(opts...)
			defer g.Close()
			var finHits, postHits int
			var sawFinOn bool
			if err := g.Set("setInFin", func() {
				if g.ext().finOn {
					sawFinOn = true
				}
				g.SetSampleHook(100, func(SampleInfo) error {
					if g.ext().finOn {
						finHits++
					} else {
						postHits++
					}
					return nil
				})
			}); err != nil {
				t.Fatal(err)
			}
			res, err := g.DoString(`
do
	local t = setmetatable({}, {
		__gc = function()
			setInFin()
			local s = 0
			for i = 1, 500 do s = s + i end
		end
	})
end
collectgarbage()
local s = 0
for i = 1, 2000 do s = s + i end
return s
`)
			if err != nil {
				t.Fatal(err)
			}
			if len(res) != 1 || res[0] != mkInt(2001000) {
				t.Fatalf("got %v want 2001000", res)
			}
			if !sawFinOn {
				t.Fatal("expected setInFin to run with finOn == true")
			}
			if finHits != 0 {
				t.Fatalf("sampler must not fire inside finalizer, got %d", finHits)
			}
			if postHits == 0 {
				t.Fatalf("expected sampler to fire after finalizer returned, got 0")
			}
		})
	}
}

func TestSampleHookMetaCallReentrant(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	inner, err := g.Load(`local function d(k, ...) if k == 0 then return select("#", ...) end return d(k - 1, ...) end return d(32, ...)`, "=inner")
	if err != nil {
		t.Fatal(err)
	}
	args := make([]any, 1024)
	for i := range args {
		args[i] = i + 1
	}
	var fired int
	g.SetSampleHook(1, func(SampleInfo) error {
		fired++
		out, err := inner.Call(args...)
		if err != nil {
			return err
		}
		if len(out) != 1 || out[0] != mkInt(1024) {
			return fmt.Errorf("inner got %v", out)
		}
		return nil
	})
	res, err := g.DoString(`
local callable = setmetatable({base = 100}, {
	__call = function(self, ...)
		local s = self.base
		local n = select("#", ...)
		for i = 1, n do
			s = s + select(i, ...)
		end
		return s
	end
})
local function gen()
	return 1, 2, 3, 4, 5, 6, 7, 8, 9, 10
end
return callable(gen()) + callable()
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0] != mkInt(255) {
		t.Fatalf("metaCall result corrupted: got %v, want 255 (fired=%d)", res, fired)
	}
	if fired == 0 {
		t.Fatal("expected sample hook to fire during metaCall")
	}
}

func TestSampleHookNestedWithContext(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	nested, err := g.Load(`local s = 0 for i = 1, 300 do s = s + i end return s`, "=nested")
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Set("runNested", func() (int64, error) {
		out, err := nested.CallContext(context.Background())
		if err != nil {
			return 0, err
		}
		return out[0].int(), nil
	}); err != nil {
		t.Fatal(err)
	}
	var before, after int
	phase := 0
	g.SetSampleHook(50, func(SampleInfo) error {
		if phase == 0 {
			before++
		} else {
			after++
		}
		return nil
	})
	if err := g.Set("markAfter", func() { phase = 1 }); err != nil {
		t.Fatal(err)
	}
	res, err := g.DoString(`
local a = runNested()
markAfter()
local b = 0
for i = 1, 500 do b = b + i end
return a + b
`)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0] != mkInt(45150+125250) {
		t.Fatalf("unexpected result: %v", res)
	}
	if before < 3 || after < 5 {
		t.Fatalf("expected samples both inside and after CallContext: before=%d after=%d", before, after)
	}
}
