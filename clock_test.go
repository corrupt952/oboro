package oboro

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestCallbackDeadline(t *testing.T) {
	for _, tc := range []struct {
		name       string
		vm, parent time.Duration
	}{
		{"parent", time.Hour, 2 * time.Second},
		{"vm", 3 * time.Second, time.Hour},
		{"same", 5 * time.Second, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithTimeout(tc.vm))
				defer g.Close()
				start := time.Now()
				want := min(tc.vm, tc.parent)
				ctx, cancel := context.WithTimeout(t.Context(), tc.parent)
				defer cancel()
				if err := g.Set("wait", func(ctx context.Context) {
					if d, ok := ctx.Deadline(); !ok || d.Sub(start) != want {
						t.Fatalf("deadline %v, want %v", d, start.Add(want))
					}
					<-ctx.Done()
					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Fatal(ctx.Err())
					}
				}); err != nil {
					t.Fatal(err)
				}
				fn, err := g.Load("wait() return 42", "=deadline")
				if err != nil {
					t.Fatal(err)
				}
				v, err := fn.CallContext(ctx)
				if !errors.Is(err, context.DeadlineExceeded) || len(v) != 0 || time.Since(start) != want {
					t.Fatal(v, err, time.Since(start))
				}
				if _, err := g.DoString("return 1"); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestCallbackDeadlineError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithTimeout(time.Second), WithStepLimit(20000))
		defer g.Close()
		if err := g.Set("wait", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err := g.DoString("wait()"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		v, err := g.DoString("local ok = pcall(wait) return ok")
		if err != nil || len(v) != 1 || v[0] != mkBool(false) || time.Since(start) != 2*time.Second {
			t.Fatal(v, err, time.Since(start))
		}
		_, err = g.DoString("pcall(function() wait() end) while true do end")
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 3*time.Second {
			t.Fatal(err, time.Since(start))
		}
	})
}

func TestTimeoutPollBoundary(t *testing.T) {
	for _, delay := range []time.Duration{time.Second - time.Nanosecond, time.Second, time.Second + time.Nanosecond, 5 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithTimeout(time.Second), WithStepLimit(50000))
				defer g.Close()
				if err := g.Set("pause", func() { time.Sleep(delay) }); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				v, err := g.DoString("return pcall(function() pause() local s=0 for i=1,5000 do s=s+i end return s end)")
				if time.Since(start) != delay {
					t.Fatal(time.Since(start))
				}
				if delay >= time.Second {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatal(v, err)
					}
				} else if err != nil || len(v) != 2 || v[0] != mkBool(true) || v[1] != mkInt(12502500) {
					t.Fatal(v, err)
				}
			})
		})
	}
}

func TestCoroutineCalendar(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibCoroutine | LibOS))
		defer g.Close()
		fn, err := g.Load(`local start = os.time()
			for i=1,3 do
				coroutine.yield(os.date("!%Y-%m-%d"), os.difftime(os.time(), start))
			end
			return os.date("!%Y-%m-%d")`, "=calendar")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(fn)
		if err != nil {
			t.Fatal(err)
		}
		origin := time.Now()
		for _, tc := range []struct {
			days int
			date string
		}{{0, "2000-01-01"}, {59, "2000-02-29"}, {60, "2000-03-01"}} {
			time.Sleep(time.Duration(tc.days)*24*time.Hour - time.Since(origin))
			v, err := co.Resume()
			if err != nil || len(v) != 2 || v[0].String() != tc.date {
				t.Fatal(tc, v, err)
			}
			if delta, ok := v[1].Float(); !ok || delta != float64(tc.days*86400) {
				t.Fatal(tc, v)
			}
		}
		time.Sleep(306 * 24 * time.Hour)
		v, err := co.Resume()
		if err != nil || !co.Done() || len(v) != 1 || v[0].String() != "2001-01-01" {
			t.Fatal(v, err)
		}
	})
}
