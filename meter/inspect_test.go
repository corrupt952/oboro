package meter_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"runtime/trace"
	"slices"
	"testing"
	"time"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

const inspectRule = `local function lookup(flag)
	local n
	if flag then n = 11 else n = 22 end
	local value = host(n)
	return value + n
end
local result = lookup(...)
return result`

func inspectSetup(t testing.TB, host oboro.GoFn) (*oboro.State, oboro.Function) {
	t.Helper()
	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	t.Cleanup(g.Close)
	if err := g.Set("host", host); err != nil {
		t.Fatal(err)
	}
	return g, load(t, g, inspectRule)
}

func TestHistoryBranch(t *testing.T) {
	var h meter.History
	var observed []int64
	g, f := inspectSetup(t, func(L *oboro.Thread) int {
		var locals [4]oboro.Local
		for _, l := range locals[:oboro.Locals(L.State(), 1, locals[:])] {
			if l.Name == "n" {
				n, _ := l.Value.Int()
				observed = append(observed, n)
			}
		}
		L.Push(31)
		return 1
	})
	h.Record(g)
	if h.Count() != 0 || len(h.Stack()) != 0 || len(h.Recent()) != 0 {
		t.Fatal("idle capture")
	}
	g.SetHook(oboro.HookCount, 1, func(oboro.HookInfo) error {
		h.Record(g)
		return nil
	})
	defer g.RemoveHook()
	var first []int
	for i, flag := range []bool{true, false, true} {
		h = meter.History{}
		v, err := f.Call(flag)
		if err != nil || len(v) != 1 || v[0].String() != []string{"42", "53", "42"}[i] {
			t.Fatal(v, err)
		}
		var pcs []int
		for _, f := range h.Recent() {
			if f.Line == 3 && f.LineDefined == 1 {
				pcs = append(pcs, f.PC)
			}
		}
		if len(pcs) == 0 || i > 0 && slices.Equal(first, pcs) != flag {
			t.Fatal(flag, pcs, first)
		}
		if i == 0 {
			first = pcs
		}
		t.Logf("flag=%v pcs=%v", flag, pcs)
	}
	if !slices.Equal(observed, []int64{11, 22, 11}) {
		t.Fatal(observed)
	}
}

func TestHistoryDepthChanges(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	var h meter.History
	if err := g.Set("capture", oboro.GoFn(func(L *oboro.Thread) int {
		h.Record(L.State())
		return 0
	})); err != nil {
		t.Fatal(err)
	}
	fn := load(t, g, `local function descend(n)
		if n > 0 then descend(n - 1) else capture() end
	end
	descend(...)`)
	if _, err := fn.Call(12); err != nil {
		t.Fatal(err)
	}
	deep := h.Stack()
	if len(deep) != 8 || deep[0].Name != "capture" || deep[7].LineDefined != 1 {
		t.Fatal(deep)
	}
	if _, err := g.DoString("capture()"); err != nil {
		t.Fatal(err)
	}
	short := h.Stack()
	if len(short) != 2 || short[1].LineDefined != 0 || deep[1].LineDefined != 1 || h.Count() != 2 {
		t.Fatal(short, deep, h.Count())
	}
	h.Record(g)
	if h.Count() != 2 || !slices.Equal(h.Stack(), short) {
		t.Fatal(h.Count(), h.Stack())
	}
}

func TestHistoryLimit(t *testing.T) {
	g := oboro.New(oboro.WithStepLimit(1500))
	defer g.Close()
	fn := load(t, g, `local function spin()
		while true do end
	end
	return pcall(spin)`)
	var h meter.History
	var all []oboro.Frame
	g.SetHook(oboro.HookCount, 1, func(oboro.HookInfo) error {
		var b [1]oboro.Frame
		if oboro.Frames(g, b[:]) == 1 {
			all = append(all, b[0])
		}
		h.Record(g)
		return nil
	})
	var r meter.Recorder
	_, err := meter.Bind(fn, &r)()
	g.RemoveHook()
	if !errors.Is(err, oboro.ErrStepLimit) || r.Stats().Errors != 1 || h.Count() != uint64(len(all)) || len(all) < 512 {
		t.Fatal(err, r.Stats(), h.Count(), len(all))
	}
	stack, recent := h.Stack(), h.Recent()
	if len(stack) < 3 || stack[0].Line != 2 || stack[0].Op != "LOOP" || stack[1].Kind != oboro.KGoFn ||
		!slices.Equal(recent, all[len(all)-256:]) || recent[255] != stack[0] {
		t.Fatalf("stack %+v last %+v", stack, recent[len(recent)-1])
	}
	stack[0], recent[255] = oboro.Frame{}, oboro.Frame{}
	if h.Stack()[0].Line != 2 || h.Recent()[255].Line != 2 {
		t.Fatal("snapshot aliases history")
	}
	if v, err := g.DoString("return 42"); err != nil || len(v) != 1 || v[0].String() != "42" {
		t.Fatal(v, err)
	}
}

func TestBindTraceDisabled(t *testing.T) {
	var r meter.Recorder
	_, f := inspectSetup(t, meter.TraceHost(func(L *oboro.Thread) int {
		L.Push(31)
		return 1
	}, &r))
	if reflect.ValueOf(meter.BindTrace(f, nil)).Pointer() != reflect.ValueOf(f.CallContext).Pointer() {
		t.Fatal("nil recorder changed call target")
	}
	if trace.IsEnabled() {
		t.Skip("tracing already active")
	}
	allocs := func(fn func(context.Context, ...any) ([]oboro.Value, error)) float64 {
		return testing.AllocsPerRun(100, func() {
			v, err := fn(t.Context(), true)
			if err != nil || len(v) != 1 || v[0].String() != "42" {
				t.Fatal(v, err)
			}
		})
	}
	if a, b := allocs(meter.BindContext(f, &r)), allocs(meter.BindTrace(f, &r)); a != b {
		t.Fatalf("context %v trace %v", a, b)
	}
	if r.Stats().Errors != 0 {
		t.Fatal(r.Stats())
	}
	g := oboro.New()
	defer g.Close()
	if n := testing.AllocsPerRun(100, func() { meter.TraceMemory(t.Context(), g) }); n != 0 {
		t.Fatalf("inactive memory tracing allocated %v times", n)
	}
}

func TestTraceHostRecovery(t *testing.T) {
	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	defer g.Close()
	ctx := t.Context()
	r := &meter.Recorder{Emit: meter.Trace}
	if err := g.Set("lookup", meter.TraceHost(func(L *oboro.Thread) int {
		if L.Arg(1).IsNil() {
			L.Errorf("missing key")
		}
		L.Push(42)
		return 1
	}, r)); err != nil {
		t.Fatal(err)
	}
	run := meter.BindTrace(load(t, g, `local catch, key = ...
		if catch then return pcall(lookup, key) end
		return lookup(key)`), r)
	if v, err := run(ctx, true); err != nil || len(v) != 2 || v[0].String() != "false" {
		t.Fatal(v, err)
	}
	var failure *oboro.Error
	if _, err := run(ctx, false); !errors.As(err, &failure) || failure.Traceback == "" {
		t.Fatal(err)
	}
	if v, err := run(ctx, false, "key"); err != nil || len(v) != 1 || v[0].String() != "42" {
		t.Fatal(v, err)
	}
	meter.TraceMemory(ctx, g)
	if events := r.Recent(); len(events) != 3 || events[0].Failed || !events[1].Failed || events[2].Failed {
		t.Fatal(events)
	}
}

func TestTraceReentry(t *testing.T) {
	if trace.IsEnabled() {
		t.Skip("tracing already active")
	}
	fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
	if err := fr.Start(); err != nil {
		t.Fatal(err)
	}
	defer fr.Stop()
	g := oboro.New()
	defer g.Close()
	r := &meter.Recorder{Every: 2}
	host := oboro.GoFn(func(L *oboro.Thread) int { return 0 })
	if reflect.ValueOf(meter.TraceHost(host, nil)).Pointer() != reflect.ValueOf(host).Pointer() {
		t.Fatal("nil recorder changed callback")
	}
	if err := g.Set("host", meter.TraceHost(host, r)); err != nil {
		t.Fatal(err)
	}
	inner := meter.BindTrace(load(t, g, "host()"), r)
	if err := g.Set("nested", func(ctx context.Context) error {
		_, err := inner(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	outer := meter.BindTrace(load(t, g, "nested()\nhost()"), r)
	if _, err := inner(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := outer(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := inner(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := fr.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("seq=2 level=1 def=0 line=2")) ||
		bytes.Contains(buf.Bytes(), []byte("seq=2 level=1 def=0 line=1")) ||
		!bytes.Contains(buf.Bytes(), []byte("seq=4 reason=canceled line=0")) {
		t.Fatal("incorrect nested trace")
	}
}

func TestTraceProtectedMemoryLimit(t *testing.T) {
	if trace.IsEnabled() {
		t.Skip("tracing already active")
	}
	fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
	if err := fr.Start(); err != nil {
		t.Fatal(err)
	}
	defer fr.Stop()
	g := oboro.New(oboro.WithMemoryLimit(1 << 20))
	defer g.Close()
	r := &meter.Recorder{Emit: meter.Trace}
	fn := load(t, g, `local function allocate() return string.rep("x", 1 << 24) end
		if ... then return pcall(allocate) end
		return allocate()`)
	run := meter.BindTrace(fn, r)
	v, err := run(t.Context(), true)
	if err != nil || len(v) != 2 || v[0].String() != "false" {
		t.Fatal(v, err)
	}
	if _, err := run(t.Context(), false); !errors.Is(err, oboro.ErrMemoryLimit) {
		t.Fatal(err)
	}
	expired, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	if _, err := run(expired, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 3, Samples: 3, Errors: 2}) {
		t.Fatal(got)
	}
	var buf bytes.Buffer
	if _, err := fr.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"seq=2 reason=memory", "seq=3 reason=deadline line=0"} {
		if !bytes.Contains(buf.Bytes(), []byte(want)) {
			t.Errorf("missing %q", want)
		}
	}
	if bytes.Contains(buf.Bytes(), []byte("seq=1 reason=")) {
		t.Error("caught error recorded as a failed call")
	}
}

func TestTraceInFlight(t *testing.T) {
	if trace.IsEnabled() {
		t.Skip("tracing already active")
	}
	fr := trace.NewFlightRecorder(trace.FlightRecorderConfig{})
	if err := fr.Start(); err != nil {
		t.Fatal(err)
	}
	defer fr.Stop()
	var live, finished bytes.Buffer
	type key struct{}
	ctx := context.WithValue(t.Context(), key{}, "private-context")
	g := oboro.New(oboro.WithStepLimit(5000))
	defer g.Close()
	calls := 0
	r := &meter.Recorder{Every: 2, Emit: func(ctx context.Context, e meter.Event) {
		meter.Trace(ctx, e)
		if e.Sequence == 4 && e.Failed {
			meter.TraceMemory(ctx, g)
			if _, err := fr.WriteTo(&finished); err != nil {
				t.Fatal(err)
			}
		}
	}}
	if err := g.Set("privateHost", meter.TraceHost(func(L *oboro.Thread) int {
		calls++
		if L.Context().Value(key{}) != "private-context" {
			t.Fatal("context value lost")
		}
		if calls == 2 {
			if _, err := fr.WriteTo(&live); err != nil {
				t.Fatal(err)
			}
		}
		return 0
	}, r)); err != nil {
		t.Fatal(err)
	}
	fn, err := g.LoadNamed(`local function rule(n)
		privateHost("private-argument")
		if n == 2 then error("private-message") end
		if n == 4 then while true do end end
		return "private-result"
	end
	local v = rule(...)
	return v`, "private-source.lua")
	if err != nil {
		t.Fatal(err)
	}
	run := meter.BindTrace(fn, r)
	for i := 1; i <= 4; i++ {
		v, err := run(ctx, i)
		switch i {
		case 2:
			var le *oboro.Error
			if !errors.As(err, &le) || le.Line() != 3 || le.Traceback == "" {
				t.Fatal(err)
			}
		case 4:
			if !errors.Is(err, oboro.ErrStepLimit) {
				t.Fatal(err)
			}
		default:
			if err != nil || len(v) != 1 || v[0].String() != "private-result" {
				t.Fatal(v, err)
			}
		}
	}
	if got := r.Stats(); got != (meter.Stats{Calls: 4, Samples: 2, Errors: 2}) || calls != 4 {
		t.Fatal(got, calls)
	}
	for _, s := range []string{"oboro.lua", "oboro.start", "oboro.host", "oboro.caller", "seq=2 level=1 def=1 line=2 pc=", "seq=2 level=2 def=0 line=7 pc="} {
		if !bytes.Contains(live.Bytes(), []byte(s)) {
			t.Errorf("in-flight trace missing %q", s)
		}
	}
	if bytes.Contains(live.Bytes(), []byte("seq=2 ns=")) {
		t.Fatal("premature completion")
	}
	for _, s := range []string{"seq=2 ns=", "seq=2 reason=error line=3", "seq=4 reason=steps line=4", "oboro.memory", "live_bytes="} {
		if !bytes.Contains(finished.Bytes(), []byte(s)) {
			t.Errorf("finished trace missing %q", s)
		}
	}
	for _, s := range []string{"privateHost", "private-", "seq=1 level=", "seq=3 level="} {
		if bytes.Contains(finished.Bytes(), []byte(s)) || bytes.Contains(live.Bytes(), []byte(s)) {
			t.Errorf("unexpected %q", s)
		}
	}
}
