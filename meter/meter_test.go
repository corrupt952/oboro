package meter_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"reflect"
	"runtime/trace"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

type call = func(...any) ([]oboro.Value, error)

func load(t testing.TB, g *oboro.State, source string) oboro.Function {
	t.Helper()
	f, err := g.Load(source, "=meter")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestDisabled(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return ...")
	off, offCtx := meter.Bind(f, nil), meter.BindContext(f, nil)
	if reflect.ValueOf(off).Pointer() != reflect.ValueOf(f.Call).Pointer() ||
		reflect.ValueOf(offCtx).Pointer() != reflect.ValueOf(f.CallContext).Pointer() {
		t.Fatal("disabled binding changed the call target")
	}

	v, err := offCtx(t.Context(), 7, "ctx")
	if err != nil || len(v) != 2 || v[0].String() != "7" || v[1].String() != "ctx" {
		t.Fatal(v, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := offCtx(canceled, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	var r meter.Recorder
	run := meter.Bind(f, &r)
	if _, err := run(1); err != nil {
		t.Fatal(err)
	}
	r.Clock = func() time.Time { panic("detached recorder") }
	run = meter.Bind(f, nil)
	v, err = run(42, "ok")
	if err != nil || len(v) != 2 || v[0].String() != "42" || v[1].String() != "ok" {
		t.Fatal(v, err)
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 1, Samples: 1}) {
		t.Fatal(got)
	}
}

func TestNilAndEmptyRecorder(t *testing.T) {
	var nilRec *meter.Recorder
	if got := nilRec.Stats(); got != (meter.Stats{}) {
		t.Fatalf("nil Stats: %+v", got)
	}
	if got := nilRec.Recent(); got != nil {
		t.Fatalf("nil Recent: %+v", got)
	}
	var empty meter.Recorder
	if got := empty.Stats(); got != (meter.Stats{}) {
		t.Fatalf("empty Stats: %+v", got)
	}
	if got := empty.Recent(); got != nil {
		t.Fatalf("empty Recent: %+v", got)
	}
}

func TestSampling(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "local fail, n = ... if fail then error('fail') end return n, 'ok'")
	var ticks int64
	var emitted []meter.Event
	r := &meter.Recorder{
		Every: 4,
		Clock: func() time.Time {
			ticks++
			return time.Unix(0, ticks*11)
		},
		Emit: func(ctx context.Context, e meter.Event) {
			if ctx == nil {
				t.Fatal("missing context")
			}
			emitted = append(emitted, e)
		},
	}
	run := meter.Bind(f, r)
	for i := 1; i <= 1040; i++ {
		fail := i%5 == 0
		v, err := run(fail, i)
		if fail {
			var luaErr *oboro.Error
			if !errors.As(err, &luaErr) || luaErr.Line() != 1 || len(v) != 0 {
				t.Fatal(i, v, err)
			}
		} else if err != nil || len(v) != 2 || v[0].String() != strconv.Itoa(i) || v[1].String() != "ok" {
			t.Fatal(i, v, err)
		}
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 1040, Samples: 260, Errors: 208}) || ticks != 520 || len(emitted) != 260 {
		t.Fatal(got, ticks, len(emitted))
	}
	for i, e := range emitted {
		seq := uint64((i + 1) * 4)
		if e != (meter.Event{Sequence: seq, Elapsed: 11 * time.Nanosecond, Failed: seq%5 == 0}) {
			t.Fatal(i, e)
		}
	}
	recent := r.Recent()
	if !slices.Equal(recent, emitted[4:]) {
		t.Fatal("unexpected history after wrap")
	}
	recent[0] = meter.Event{}
	if !slices.Equal(r.Recent(), emitted[4:]) {
		t.Fatal("snapshot aliases recorder")
	}
}

func TestNonPowerOfTwoAndMaxEvery(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "if ... then error('boom') end return 1")

	for _, every := range []uint64{0, 1, 2, 3, 5, 7} {
		t.Run(strconv.FormatUint(every, 10), func(t *testing.T) {
			var ticks int64
			r := &meter.Recorder{
				Every: every,
				Clock: func() time.Time {
					ticks++
					return time.Unix(0, ticks*10)
				},
			}
			run := meter.Bind(f, r)
			const total = 42
			var wantSeqs []uint64
			for i := uint64(1); i <= total; i++ {
				fail := i%6 == 0
				_, err := run(fail)
				if (err != nil) != fail {
					t.Fatalf("call %d: err=%v fail=%v", i, err, fail)
				}
				if every <= 1 || i%every == 0 {
					wantSeqs = append(wantSeqs, i)
				}
			}
			wantStats := meter.Stats{Calls: total, Errors: total / 6, Samples: uint64(len(wantSeqs))}
			if got := r.Stats(); got != wantStats {
				t.Fatalf("stats=%+v want %+v", got, wantStats)
			}
			if ticks != int64(len(wantSeqs)*2) {
				t.Fatalf("ticks=%d want %d", ticks, len(wantSeqs)*2)
			}
			recent := r.Recent()
			if len(recent) != len(wantSeqs) {
				t.Fatalf("len(recent)=%d want %d", len(recent), len(wantSeqs))
			}
			for i, e := range recent {
				if e.Sequence != wantSeqs[i] || e.Elapsed != 10*time.Nanosecond || e.Failed != (wantSeqs[i]%6 == 0) {
					t.Fatalf("recent[%d]=%+v want seq=%d", i, e, wantSeqs[i])
				}
			}
		})
	}

	var ticks int64
	rMax := &meter.Recorder{
		Every: math.MaxUint64,
		Clock: func() time.Time {
			ticks++
			return time.Unix(0, ticks)
		},
	}
	runMax := meter.Bind(f, rMax)
	for i := range 10 {
		_, _ = runMax(i%2 == 0)
	}
	if got := rMax.Stats(); got != (meter.Stats{Calls: 10, Errors: 5, Samples: 0}) || ticks != 0 || rMax.Recent() != nil {
		t.Fatalf("MaxUint64: stats=%+v ticks=%d recent=%v", got, ticks, rMax.Recent())
	}
}

func TestDynamicEveryMutation(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return 1")
	r := &meter.Recorder{Every: 3, Clock: func() time.Time { return time.Unix(0, 0) }}
	run := meter.Bind(f, r)
	for range 6 {
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
	}
	r.Every = 4
	for range 6 {
		if _, err := run(); err != nil {
			t.Fatal(err)
		}
	}
	var seqs []uint64
	for _, e := range r.Recent() {
		seqs = append(seqs, e.Sequence)
	}
	want := []uint64{3, 6, 8, 12}
	if !slices.Equal(seqs, want) {
		t.Fatalf("seqs=%v want %v", seqs, want)
	}
}

func TestRingBufferBoundaries(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return 1")
	for _, count := range []uint64{0, 1, 255, 256, 257, 512, 513} {
		t.Run(strconv.FormatUint(count, 10), func(t *testing.T) {
			var ticks int64
			r := &meter.Recorder{
				Clock: func() time.Time {
					ticks++
					return time.Unix(0, ticks*5)
				},
			}
			run := meter.Bind(f, r)
			for range count {
				if _, err := run(); err != nil {
					t.Fatal(err)
				}
			}
			got := r.Recent()
			wantLen := int(min(count, 256))
			if len(got) != wantLen {
				t.Fatalf("len=%d want %d", len(got), wantLen)
			}
			firstSeq := count - uint64(wantLen) + 1
			for i, e := range got {
				if e.Sequence != firstSeq+uint64(i) || e.Elapsed != 5*time.Nanosecond {
					t.Fatalf("got[%d]=%+v want seq=%d", i, e, firstSeq+uint64(i))
				}
			}
		})
	}
}

func TestReentrantAndSharedRecorder(t *testing.T) {
	g := oboro.New()
	defer g.Close()

	var ticks int64
	var emitOrder []uint64
	var r meter.Recorder
	r.Clock = func() time.Time {
		ticks++
		return time.Unix(0, ticks*100)
	}
	r.Emit = func(ctx context.Context, e meter.Event) {
		emitOrder = append(emitOrder, e.Sequence)
		st := r.Stats()
		rec := r.Recent()
		if int(st.Samples) != len(rec) || rec[len(rec)-1] != e {
			t.Fatalf("Emit observed inconsistent state: stats=%+v recent=%+v event=%+v", st, rec, e)
		}
	}

	inner := load(t, g, "return (... or 0) + 1")
	runInner := meter.Bind(inner, &r)
	if err := g.Set("call_inner", func(n int) (int, error) {
		v, err := runInner(n)
		if err != nil {
			return 0, err
		}
		res, _ := v[0].Int()
		return int(res), nil
	}); err != nil {
		t.Fatal(err)
	}
	outer := load(t, g, "return call_inner(...)")
	runOuter := meter.Bind(outer, &r)

	res, err := runOuter(41)
	if err != nil || len(res) != 1 || res[0].String() != "42" {
		t.Fatalf("outer: %v %v", res, err)
	}
	if !slices.Equal(emitOrder, []uint64{2, 1}) {
		t.Fatalf("completion order=%v want [2 1]", emitOrder)
	}
	recent := r.Recent()
	if len(recent) != 2 || recent[0].Sequence != 2 || recent[1].Sequence != 1 {
		t.Fatalf("recent=%+v", recent)
	}
	if recent[0].Elapsed != 100*time.Nanosecond || recent[1].Elapsed != 300*time.Nanosecond {
		t.Fatalf("elapsed=%v,%v want 100ns,300ns", recent[0].Elapsed, recent[1].Elapsed)
	}
}

func TestZeroFunctionAndLimits(t *testing.T) {
	var zero oboro.Function
	if _, err := meter.Bind(zero, nil)(); err == nil {
		t.Fatal("expected error for zero function (nil recorder)")
	}
	if _, err := meter.BindContext(zero, nil)(t.Context()); err == nil {
		t.Fatal("expected error for zero function ctx (nil recorder)")
	}
	var r meter.Recorder
	if _, err := meter.Bind(zero, &r)(); err == nil {
		t.Fatal("expected error for zero function")
	}
	if _, err := meter.BindContext(zero, &r)(t.Context()); err == nil {
		t.Fatal("expected error for zero function ctx")
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 2, Errors: 2, Samples: 2}) {
		t.Fatalf("zero fn stats=%+v", got)
	}

	g := oboro.New(oboro.WithMemoryLimit(1 << 20))
	defer g.Close()
	memFn := load(t, g, `local t = {} for i = 1, 100000 do t[i] = string.rep("x", 64) end`)
	var rm meter.Recorder
	if _, err := meter.Bind(memFn, &rm)(); !errors.Is(err, oboro.ErrMemoryLimit) {
		t.Fatalf("want ErrMemoryLimit, got %v", err)
	}
	if got := rm.Stats(); got != (meter.Stats{Calls: 1, Errors: 1, Samples: 1}) || !rm.Recent()[0].Failed {
		t.Fatalf("mem limit stats=%+v recent=%+v", got, rm.Recent())
	}

	gInt := oboro.New(oboro.WithStepLimit(100000))
	defer gInt.Close()
	ready := make(chan struct{})
	done := make(chan struct{})
	if err := gInt.Set("ready", func() {
		close(ready)
		<-done
	}); err != nil {
		t.Fatal(err)
	}
	loopFn := load(t, gInt, "ready() while true do end")
	var ri meter.Recorder
	go func() {
		<-ready
		gInt.Interrupt("stop")
		close(done)
	}()
	_, err := meter.Bind(loopFn, &ri)()
	if err == nil || errors.Is(err, oboro.ErrStepLimit) {
		t.Fatalf("expected interrupt error, got %v", err)
	}
	if got := ri.Stats(); got != (meter.Stats{Calls: 1, Errors: 1, Samples: 1}) || !ri.Recent()[0].Failed {
		t.Fatalf("interrupt stats=%+v recent=%+v", got, ri.Recent())
	}
}

func TestNegativeClockDelta(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "return 1")
	times := []time.Time{time.Unix(100, 500), time.Unix(100, 200)}
	idx := 0
	r := &meter.Recorder{
		Clock: func() time.Time {
			tm := times[idx]
			idx++
			return tm
		},
	}
	if _, err := meter.Bind(f, r)(); err != nil {
		t.Fatal(err)
	}
	if got := r.Recent(); len(got) != 1 || got[0].Elapsed != -300*time.Nanosecond {
		t.Fatalf("got=%+v want -300ns", got)
	}
}

func TestContext(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	type key struct{}
	if err := g.Set("host", oboro.GoFn(func(l *oboro.Thread) int {
		l.Push(l.Context().Value(key{}))
		return 1
	})); err != nil {
		t.Fatal(err)
	}
	f := load(t, g, "return host(), ...")
	ctx := context.WithValue(t.Context(), key{}, "sentinel")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	var seen []context.Context
	r := &meter.Recorder{Every: 1, Emit: func(ctx context.Context, e meter.Event) {
		seen = append(seen, ctx)
	}}
	run := meter.BindContext(f, r)
	if _, err := run(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	v, err := run(ctx, 42)
	if err != nil || len(v) != 2 || v[0].String() != "sentinel" || v[1].String() != "42" {
		t.Fatal(v, err)
	}
	if len(seen) != 2 || seen[0] != canceled || seen[1] != ctx {
		t.Fatal(seen)
	}
	events := r.Recent()
	if len(events) != 2 || !events[0].Failed || events[1].Failed || r.Stats().Errors != 1 {
		t.Fatal(events, r.Stats())
	}
	var nilCtx context.Context
	if _, err := run(nilCtx, 42); err != nil || len(seen) != 3 || seen[2] == nil {
		t.Fatal(err, seen)
	}

	rSample := &meter.Recorder{Every: 3, Clock: func() time.Time { return time.Unix(0, 0) }}
	runSample := meter.BindContext(f, rSample)
	for range 6 {
		if _, err := runSample(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := rSample.Stats(); got != (meter.Stats{Calls: 6, Samples: 2}) {
		t.Fatalf("BindContext sampling: %+v", got)
	}
}

func TestBoundDeadlineDuringCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := oboro.New(oboro.WithStepLimit(50000))
		defer g.Close()
		entered := false
		if err := g.Set("wait", func(ctx context.Context) {
			entered = true
			<-ctx.Done()
		}); err != nil {
			t.Fatal(err)
		}
		var r meter.Recorder
		run := meter.BindContext(load(t, g, "if ... then wait() while true do end end return 42"), &r)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := run(ctx, true); !entered || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(entered, err)
		}
		if v, err := run(t.Context(), false); err != nil || len(v) != 1 || v[0].String() != "42" {
			t.Fatal(v, err)
		}
		if got := r.Stats(); got != (meter.Stats{Calls: 2, Errors: 1, Samples: 2}) {
			t.Fatal(got)
		}
		if events := r.Recent(); len(events) != 2 || !events[0].Failed || events[0].Elapsed != time.Second || events[1].Failed {
			t.Fatal(events)
		}
	})
}

func TestVirtualClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := oboro.New()
		defer g.Close()
		if err := g.Set("sleep", func() { time.Sleep(24 * time.Hour) }); err != nil {
			t.Fatal(err)
		}
		f := load(t, g, "sleep()")
		var r meter.Recorder
		if _, err := meter.Bind(f, &r)(); err != nil {
			t.Fatal(err)
		}
		if events := r.Recent(); len(events) != 1 || events[0].Elapsed != 24*time.Hour {
			t.Fatal(events)
		}
	})
}

func TestHooks(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	f := load(t, g, "local function add(a,b) return a+b end local s=0 for i=1,18 do s=add(s,i) end return s")
	var want []oboro.HookInfo
	for i, run := range []call{f.Call, meter.Bind(f, nil), meter.Bind(f, &meter.Recorder{})} {
		var got []oboro.HookInfo
		g.SetHook(oboro.HookCall|oboro.HookReturn|oboro.HookLine|oboro.HookCount, 3, func(h oboro.HookInfo) error {
			got = append(got, h)
			return nil
		})
		v, err := run()
		g.RemoveHook()
		if err != nil || len(v) != 1 || v[0].String() != "171" || len(got) == 0 {
			t.Fatal(i, err, v, len(got))
		}
		if i == 0 {
			want = got
		} else if !slices.Equal(got, want) {
			t.Fatal(i, got, want)
		}
	}
}

func TestBoundProtectedError(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	fn := load(t, g, "if ... then return pcall(error, 'caught', 0) end error('uncaught', 0)")
	var r meter.Recorder
	run := meter.BindContext(fn, &r)
	v, err := run(t.Context(), true)
	if err != nil || len(v) != 2 || v[0].String() != "false" || v[1].String() != "caught" {
		t.Fatal(v, err)
	}
	var luaErr *oboro.Error
	if _, err := run(t.Context(), false); !errors.As(err, &luaErr) {
		t.Fatal(err)
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 2, Samples: 2, Errors: 1}) {
		t.Fatal(got)
	}
	if got := r.Recent(); len(got) != 2 || got[0].Failed || !got[1].Failed {
		t.Fatal(got)
	}
}

func TestStepLimit(t *testing.T) {
	g := oboro.New(oboro.WithStepLimit(1100))
	defer g.Close()
	f := load(t, g, "local n = ... local s=0 for i=1,n do s=s+i end return s")
	var r meter.Recorder
	run := meter.Bind(f, &r)
	if _, err := run(20000); !errors.Is(err, oboro.ErrStepLimit) {
		t.Fatal(err)
	}
	v, err := run(32)
	if err != nil || len(v) != 1 || v[0].String() != "528" {
		t.Fatal(v, err)
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 2, Samples: 2, Errors: 1}) {
		t.Fatal(got)
	}
}

func TestFlightRecorderAndTrace(t *testing.T) {
	if trace.IsEnabled() {
		t.Skip("tracing already active")
	}

	var nilCtx context.Context
	meter.Trace(nilCtx, meter.Event{Sequence: 1, Elapsed: 99 * time.Nanosecond})
	if allocs := testing.AllocsPerRun(100, func() {
		meter.Trace(t.Context(), meter.Event{Sequence: 1, Elapsed: 99 * time.Nanosecond})
	}); allocs != 0 {
		t.Fatalf("disabled Trace allocated %v times", allocs)
	}

	g := oboro.New()
	defer g.Close()
	f := load(t, g, "if ... then error('fail') end")
	var ticks int64
	r := &meter.Recorder{
		Every: 64,
		Emit:  meter.Trace,
		Clock: func() time.Time {
			ticks++
			return time.Unix(0, ticks*12345)
		},
	}
	run := meter.Bind(f, r)
	if trace.IsEnabled() {
		t.Fatal("binding enabled process-wide tracing")
	}
	fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
	if err := fr.Start(); err != nil {
		t.Fatal(err)
	}
	defer fr.Stop()
	meter.Trace(nilCtx, meter.Event{Sequence: 7, Elapsed: 555 * time.Nanosecond, Failed: true})
	for i := 1; i <= 128; i++ {
		if _, err := run(i == 128); (err != nil) != (i == 128) {
			t.Fatal(i, err)
		}
	}
	var buf bytes.Buffer
	if _, err := fr.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"oboro.call",
		"seq=7 ns=555 failed=true",
		"seq=64 ns=12345 failed=false",
		"seq=128 ns=12345 failed=true",
	} {
		if !bytes.Contains(buf.Bytes(), []byte(s)) {
			t.Fatalf("trace missing %q", s)
		}
	}
}
