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
