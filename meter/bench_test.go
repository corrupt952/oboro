package meter_test

import (
	"context"
	"runtime/trace"
	"testing"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

func TestDisabledAllocations(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return 42")
	var bound call
	plain := testing.AllocsPerRun(1000, func() { bound = f.Call })
	off := testing.AllocsPerRun(1000, func() { bound = meter.Bind(f, nil) })
	if plain != off {
		t.Fatalf("binding allocations: method %v, disabled %v", plain, off)
	}
	allocs := func(fn call) float64 {
		return testing.AllocsPerRun(1000, func() {
			if _, err := fn(); err != nil {
				t.Fatal(err)
			}
		})
	}
	if want, got := allocs(f.Call), allocs(bound); got != want {
		t.Fatalf("call allocations: method %v, disabled %v", want, got)
	}
	ctx := t.Context()
	contextAllocs := func(fn func(context.Context, ...any) ([]oboro.Value, error)) float64 {
		return testing.AllocsPerRun(1000, func() {
			if _, err := fn(ctx); err != nil {
				t.Fatal(err)
			}
		})
	}
	if want, got := contextAllocs(f.CallContext), contextAllocs(meter.BindContext(f, nil)); got != want {
		t.Fatalf("context call allocations: method %v, disabled %v", want, got)
	}
}

func TestBoundCallAllocations(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return")
	args := []any{17, 25}
	ctx := t.Context()
	for _, r := range []*meter.Recorder{nil, {Every: 64}} {
		run, runCtx := meter.Bind(f, r), meter.BindContext(f, r)
		n := testing.AllocsPerRun(512, func() {
			if _, err := run(args...); err != nil {
				t.Fatal(err)
			}
			if _, err := runCtx(ctx, args...); err != nil {
				t.Fatal(err)
			}
		})
		if n != 0 {
			t.Fatalf("bound calls with reusable arguments and no results allocated %v times", n)
		}
	}
}

func BenchmarkBoundArgs(b *testing.B) {
	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	defer g.Close()
	fn, err := g.Load("local a, b = ...; return a + b", "=add")
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		r    *meter.Recorder
	}{
		{"disabled", nil},
		{"every64", &meter.Recorder{Every: 64}},
	} {
		b.Run(tc.name+"/variadic", func(b *testing.B) {
			run := meter.Bind(fn, tc.r)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := run(17, 25); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(tc.name+"/reuse", func(b *testing.B) {
			run := meter.Bind(fn, tc.r)
			args := []any{17, 25}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := run(args...); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkCall(b *testing.B) {
	g := oboro.New()
	defer g.Close()
	f := load(b, g, "return 42")
	b.Run("direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := f.Call(); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, tc := range []struct {
		name string
		run  call
	}{
		{"method", f.Call},
		{"disabled", meter.Bind(f, nil)},
		{"every64", meter.Bind(f, &meter.Recorder{Every: 64})},
		{"every63", meter.Bind(f, &meter.Recorder{Every: 63})},
		{"everyCall", meter.Bind(f, &meter.Recorder{})},
		{"every64TraceOff", meter.Bind(f, &meter.Recorder{Every: 64, Emit: meter.Trace})},
		{"everyCallTraceOff", meter.Bind(f, &meter.Recorder{Emit: meter.Trace})},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := tc.run(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("every64FlightRecorder", func(b *testing.B) {
		if trace.IsEnabled() {
			b.Skip("tracing already active")
		}
		fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
		if err := fr.Start(); err != nil {
			b.Fatal(err)
		}
		defer fr.Stop()
		run := meter.Bind(f, &meter.Recorder{Every: 64, Emit: meter.Trace})
		b.ReportAllocs()
		for b.Loop() {
			if _, err := run(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkCallContext(b *testing.B) {
	g := oboro.New()
	defer g.Close()
	f := load(b, g, "return 42")
	ctx := b.Context()
	for _, tc := range []struct {
		name string
		run  func(context.Context, ...any) ([]oboro.Value, error)
	}{
		{"disabled", meter.BindContext(f, nil)},
		{"every64", meter.BindContext(f, &meter.Recorder{Every: 64})},
		{"everyCall", meter.BindContext(f, &meter.Recorder{})},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := tc.run(ctx); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkRecent(b *testing.B) {
	g := oboro.New()
	defer g.Close()
	f := load(b, g, "return 1")
	var empty meter.Recorder
	b.Run("empty", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = empty.Recent()
		}
	})
	var full meter.Recorder
	run := meter.Bind(f, &full)
	for range 256 {
		if _, err := run(); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("full256", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = full.Recent()
		}
	})
}

func BenchmarkInspect(b *testing.B) {
	for _, mode := range []string{"direct", "frames", "locals", "line", "pc", "memory"} {
		b.Run(mode, func(b *testing.B) {
			var frames [4]oboro.Frame
			var locals [4]oboro.Local
			g, f := inspectSetup(b, func(l *oboro.Thread) int {
				switch mode {
				case "frames":
					if oboro.Frames(l.State(), frames[:]) != 3 {
						b.Fatal(frames)
					}
				case "locals":
					if oboro.Locals(l.State(), 1, locals[:]) != 2 {
						b.Fatal(locals)
					}
				}
				l.Push(31)
				return 1
			})
			if mode == "line" || mode == "pc" {
				ev := oboro.HookLine
				if mode == "pc" {
					ev = oboro.HookCount
				}
				var h meter.History
				g.SetHook(ev, 1, func(oboro.HookInfo) error {
					h.Record(g)
					return nil
				})
				defer g.RemoveHook()
			}
			b.ReportAllocs()
			for b.Loop() {
				if v, err := f.Call(true); err != nil || len(v) != 1 {
					b.Fatal(v, err)
				}
				if mode == "memory" {
					g.UsedMemory()
				}
			}
		})
	}
}

func BenchmarkBindTrace(b *testing.B) {
	for _, mode := range []string{"direct", "off", "call64", "every1024", "every64", "every1"} {
		b.Run(mode, func(b *testing.B) {
			host := oboro.GoFn(func(l *oboro.Thread) int {
				l.Push(31)
				return 1
			})
			r := &meter.Recorder{Every: 64, Emit: meter.Trace}
			if mode != "direct" && mode != "call64" {
				host = meter.TraceHost(host, r)
			}
			_, fn := inspectSetup(b, host)
			run := fn.CallContext
			if mode == "call64" {
				run = meter.BindContext(fn, r)
			} else if mode != "direct" {
				run = meter.BindTrace(fn, r)
			}
			switch mode {
			case "every1":
				r.Every = 1
			case "every1024":
				r.Every = 1024
			}
			if mode != "off" {
				if trace.IsEnabled() {
					b.Skip("tracing already active")
				}
				fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
				if err := fr.Start(); err != nil {
					b.Fatal(err)
				}
				defer fr.Stop()
			}
			ctx := b.Context()
			b.ReportAllocs()
			for b.Loop() {
				if v, err := run(ctx, true); err != nil || len(v) != 1 {
					b.Fatal(v, err)
				}
			}
		})
	}
}
