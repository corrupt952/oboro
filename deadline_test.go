package oboro

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestDeadlineExactBoundary(t *testing.T) {
	for _, tc := range []struct {
		name    string
		delay   time.Duration
		wantErr bool
	}{
		{"minus1ns", time.Second - 1, false},
		{"exact", time.Second, true},
		{"plus1ns", time.Second + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithTimeout(time.Second), WithStepLimit(50000))
				defer g.Close()
				if err := g.Set("pause", func() { time.Sleep(tc.delay) }); err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				v, err := g.DoString("pause() local s=0 for i=1,5000 do s=s+i end return s")
				if time.Since(start) != tc.delay {
					t.Fatalf("elapsed=%v want=%v", time.Since(start), tc.delay)
				}
				if tc.wantErr {
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("want DeadlineExceeded, got v=%v err=%v", v, err)
					}
				} else if err != nil || len(v) != 1 || v[0] != mkInt(12502500) {
					t.Fatalf("want 12502500, got v=%v err=%v", v, err)
				}
			})
		})
	}
}

func TestDeadlineCallbackReturnNil(t *testing.T) {
	for _, tc := range []struct {
		name             string
		vm, parent, want time.Duration
	}{
		{"parent", time.Hour, 2 * time.Second, 2 * time.Second},
		{"vm", 3 * time.Second, time.Hour, 3 * time.Second},
		{"same", 5 * time.Second, 5 * time.Second, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithLibs(LibBase), WithTimeout(tc.vm), WithStepLimit(50000))
				defer g.Close()
				start := time.Now()
				ctx, cancel := context.WithTimeout(context.Background(), tc.parent)
				defer cancel()
				var observed error
				if err := g.Set("block", func(ctx context.Context) {
					<-ctx.Done()
					observed = ctx.Err()
				}); err != nil {
					t.Fatal(err)
				}
				fn, err := g.Load("block() return 42", "=deadline")
				if err != nil {
					t.Fatal(err)
				}
				out, err := fn.CallContext(ctx)
				if !errors.Is(observed, context.DeadlineExceeded) || time.Since(start) != tc.want {
					t.Fatalf("observed=%v elapsed=%v want=%v", observed, time.Since(start), tc.want)
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected DeadlineExceeded, got out=%v err=%v", out, err)
				}
				v, err := g.DoString("return 42")
				if err != nil || len(v) != 1 || v[0] != mkInt(42) {
					t.Fatalf("subsequent call failed: %v %v", v, err)
				}
			})
		})
	}
}

func TestDeadlineCoroutineCallbackReturnNil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase|LibCoroutine), WithTimeout(time.Second), WithStepLimit(50000))
		defer g.Close()
		if err := g.Set("block", func(ctx context.Context) {
			<-ctx.Done()
		}); err != nil {
			t.Fatal(err)
		}
		fn, err := g.Load("block() return 42", "=coro-deadline")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(fn)
		if err != nil {
			t.Fatal(err)
		}
		out, err := co.Resume()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded from Resume, got out=%v err=%v", out, err)
		}
	})
}

func TestDeadlineCallbackPcallAndPropagate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase), WithTimeout(time.Second), WithStepLimit(20000))
		defer g.Close()
		if err := g.Set("blockNil", func(ctx context.Context) {
			<-ctx.Done()
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("waitErr", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := g.DoString("local ok = pcall(blockNil) return ok"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("pcall(blockNil): want DeadlineExceeded, got %v", err)
		}
		if _, err := g.DoString("waitErr() return 42"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitErr: want DeadlineExceeded, got %v", err)
		}
		v, err := g.DoString("local ok = pcall(waitErr) return ok")
		if err != nil || len(v) != 1 || v[0] != mkBool(false) {
			t.Fatalf("pcall(waitErr): want false, nil; got %v, %v", v, err)
		}
	})
}

func TestDeadlineSpinStepLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase), WithTimeout(time.Nanosecond), WithStepLimit(10000))
		defer g.Close()
		start := time.Now()
		_, err := g.DoString("return pcall(function() while true do end end)")
		if !errors.Is(err, ErrStepLimit) || time.Since(start) != 0 {
			t.Fatalf("want ErrStepLimit at 0ns, got %v at %v", err, time.Since(start))
		}
	})
}

func TestDeadlineUnrelatedPcallDoesNotMaskExpiry(t *testing.T) {
	for _, childErr := range []struct {
		name string
		err  error
	}{
		{"canceled", context.Canceled},
		{"deadline", context.DeadlineExceeded},
	} {
		t.Run(childErr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithLibs(LibBase), WithTimeout(time.Second), WithStepLimit(50000))
				defer g.Close()
				if err := g.Set("child", func() error { return childErr.err }); err != nil {
					t.Fatal(err)
				}
				if err := g.Set("block", func(ctx context.Context) { <-ctx.Done() }); err != nil {
					t.Fatal(err)
				}
				out, err := g.DoString("pcall(child); block(); return 42")
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("want DeadlineExceeded, got out=%v err=%v", out, err)
				}
			})
		})
	}
}

func TestDeadlineCanceledCoroutineBecomesDead(t *testing.T) {
	g := New(WithLibs(LibBase | LibCoroutine))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancel", func() { cancel() }); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("cancel(); coroutine.yield(1); return 2", "=coro-cancel")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	out, err := co.ResumeContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ResumeContext: want Canceled, got out=%v err=%v", out, err)
	}
	if !co.Done() {
		t.Fatalf("expected Done() == true after cancel, got false")
	}
	if got := co.Status(); got != "dead" {
		t.Fatalf("expected Status() == dead after cancel, got %q", got)
	}
	out2, err2 := co.Resume()
	if err2 == nil {
		t.Fatalf("expected error resuming dead coroutine, got out=%v", out2)
	}
}

func TestDeadlineCallbackCancelAndErrorCaughtByPcall(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("boom", func() error {
		cancel()
		return errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("local ok = pcall(boom) return ok", "=cancel-err")
	if err != nil {
		t.Fatal(err)
	}
	out, err := fn.CallContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled, got out=%v err=%v", out, err)
	}
}

func TestDeadlinePcallChildThenBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase), WithTimeout(time.Second), WithStepLimit(50000))
		defer g.Close()
		if err := g.Set("childCanceled", func() error { return context.Canceled }); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("blockDeadline", func(ctx context.Context) { <-ctx.Done() }); err != nil {
			t.Fatal(err)
		}
		out, err := g.DoString("pcall(childCanceled); blockDeadline(); return 42")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want DeadlineExceeded, got out=%v err=%v", out, err)
		}
	})
}

func TestDeadlinePcallWaitErrThenBlockNil(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase), WithTimeout(time.Second), WithStepLimit(50000))
		defer g.Close()
		if err := g.Set("waitErr", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Set("blockNil", func(ctx context.Context) {
			<-ctx.Done()
		}); err != nil {
			t.Fatal(err)
		}
		out, err := g.DoString("local ok = pcall(waitErr); blockNil(); return 42")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want DeadlineExceeded after reset of ctxCaught, got out=%v err=%v", out, err)
		}
	})
}

func TestDeadlinePcallCancelAndLuaErrorf(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancelAndLuaErrorf", func(L *Thread) int {
		cancel()
		L.Errorf("lua err")
		return 0
	}); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("local ok, err = pcall(cancelAndLuaErrorf); return ok, err", "=cancel-luaerr")
	if err != nil {
		t.Fatal(err)
	}
	out, err := fn.CallContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled, got out=%v err=%v", out, err)
	}
}

func TestDeadlineXpcallCancelAndGoErr(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancelAndGoErr", func() error {
		cancel()
		return errors.New("boom")
	}); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load(`
return xpcall(function()
	local ok = pcall(cancelAndGoErr)
	return ok
end, function(e)
	return e
end)
`, "=xpcall-cancel")
	if err != nil {
		t.Fatal(err)
	}
	out, err := fn.CallContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled inside xpcall, got out=%v err=%v", out, err)
	}
}

func TestDeadlineNestedPcallCancelAndGoErr(t *testing.T) {
	g := New(WithLibs(LibBase))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancelAndReturnErr", func() error {
		cancel()
		return errors.New("inner")
	}); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load(`
local ok1, ok2, err = pcall(function()
	return pcall(cancelAndReturnErr)
end)
return ok1, ok2, err
`, "=nested-pcall-cancel")
	if err != nil {
		t.Fatal(err)
	}
	out, err := fn.CallContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled through nested pcall, got out=%v err=%v", out, err)
	}
}

func TestDeadlineAlreadyCanceledContext(t *testing.T) {
	t.Run("CallContext", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		called := false
		if err := g.Set("cb", func() { called = true }); err != nil {
			t.Fatal(err)
		}
		fn, err := g.Load("cb(); return 42", "=pre-cancel-call")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out, err := g.CallContext(ctx, fn)
		if !errors.Is(err, context.Canceled) || called {
			t.Fatalf("want Canceled without calling cb, got out=%v err=%v called=%v", out, err, called)
		}
	})
	t.Run("FunctionCallContext", func(t *testing.T) {
		g := New(WithLibs(LibBase))
		defer g.Close()
		fn, err := g.Load("return 42", "=pre-cancel-fn")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out, err := fn.CallContext(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want Canceled, got out=%v err=%v", out, err)
		}
	})
	t.Run("ResumeContext", func(t *testing.T) {
		g := New(WithLibs(LibBase | LibCoroutine))
		defer g.Close()
		fn, err := g.Load("coroutine.yield(1); return 2", "=pre-cancel-resume")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(fn)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out, err := co.ResumeContext(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want Canceled, got out=%v err=%v", out, err)
		}
		if co.Status() != "suspended" {
			t.Fatalf("pre-canceled ResumeContext altered status to %q", co.Status())
		}
	})
	t.Run("WithContextDoString", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		g := New(WithLibs(LibBase), WithContext(ctx))
		defer g.Close()
		out, err := g.DoString("return 42")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want Canceled from WithContext DoString, got out=%v err=%v", out, err)
		}
	})
	t.Run("WithContextLoadedCall", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		g := New(WithLibs(LibBase), WithContext(ctx))
		defer g.Close()
		fn, err := g.Load("return 42", "=with-ctx-loaded")
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		out, err := fn.Call()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want Canceled from WithContext loaded fn.Call, got out=%v err=%v", out, err)
		}
	})
	t.Run("WithContextLoadedResume", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		g := New(WithLibs(LibBase|LibCoroutine), WithContext(ctx))
		defer g.Close()
		fn, err := g.Load("coroutine.yield(1); return 2", "=with-ctx-resume")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(fn)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		out, err := co.Resume()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want Canceled from WithContext co.Resume, got out=%v err=%v status=%q", out, err, co.Status())
		}
	})
}

func TestDeadlineWithTimeoutEntryPoints(t *testing.T) {
	cases := []struct {
		name string
		run  func(g *State, fn Function) error
	}{
		{
			name: "Eval",
			run: func(g *State, _ Function) error {
				_, err := Eval[int](g, "block(); return 42")
				return err
			},
		},
		{
			name: "Call1",
			run: func(g *State, fn Function) error {
				_, err := Call1[int](g, fn)
				return err
			},
		},
		{
			name: "DoString",
			run: func(g *State, _ Function) error {
				_, err := g.DoString("block(); return 42")
				return err
			},
		},
		{
			name: "StateCallContext",
			run: func(g *State, fn Function) error {
				_, err := g.CallContext(context.Background(), fn)
				return err
			},
		},
		{
			name: "FunctionCallContext",
			run: func(_ *State, fn Function) error {
				_, err := fn.CallContext(context.Background())
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := New(WithLibs(LibBase), WithTimeout(time.Second), WithStepLimit(50000))
				defer g.Close()
				if err := g.Set("block", func(ctx context.Context) {
					<-ctx.Done()
				}); err != nil {
					t.Fatal(err)
				}
				fn, err := g.Load("block(); return 42", "=timeout-entry")
				if err != nil {
					t.Fatal(err)
				}
				if err := tc.run(g, fn); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("%s: want DeadlineExceeded, got %v", tc.name, err)
				}
			})
		})
	}
}

func TestDeadlineCoroutineTimeoutOnYield(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(WithLibs(LibBase|LibCoroutine), WithTimeout(time.Second), WithStepLimit(50000))
		defer g.Close()
		if err := g.Set("wait", func(ctx context.Context) {
			<-ctx.Done()
		}); err != nil {
			t.Fatal(err)
		}
		fn, err := g.Load("wait(); coroutine.yield(1); return 2", "=coro-timeout-yield")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(fn)
		if err != nil {
			t.Fatal(err)
		}
		out, err := co.Resume()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want DeadlineExceeded, got out=%v err=%v", out, err)
		}
		if !co.Done() {
			t.Fatal("expected Done() == true after timeout")
		}
		if got := co.Status(); got != "dead" {
			t.Fatalf("expected Status() == dead after timeout, got %q", got)
		}
		out2, err2 := co.Resume()
		if err2 == nil {
			t.Fatalf("expected error resuming dead coroutine, got out=%v", out2)
		}
	})
}

func TestDeadlineCoroutineCancelWithOpenUpvalue(t *testing.T) {
	g := New(WithLibs(LibBase | LibCoroutine))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancel", func() { cancel() }); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load(`
local x = 10
local getter = function() return x end
local setter = function(v) x = v end
savedGetter = getter
savedSetter = setter
cancel()
coroutine.yield(getter)
return x
`, "=coro-open-upval")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	out, err := co.ResumeContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled, got out=%v err=%v", out, err)
	}
	if !co.Done() || co.Status() != "dead" {
		t.Fatalf("expected dead coroutine, got done=%v status=%q", co.Done(), co.Status())
	}
	v, err := g.DoString(`
local c2 = coroutine.create(function()
	local a, b, c = 999, 888, 777
	coroutine.yield(a + b + c)
end)
coroutine.resume(c2)
local before = savedGetter()
savedSetter(42)
return before, savedGetter()
`)
	if err != nil || len(v) != 2 || v[0] != mkInt(10) || v[1] != mkInt(42) {
		t.Fatalf("open upvalue corrupted after closeUps(0): v=%v err=%v", v, err)
	}
}

func TestDeadlineCoroutineCancelWithTBC(t *testing.T) {
	g := New(WithLibs(LibBase | LibCoroutine))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancel", func() { cancel() }); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load(`
closed = false
local r <close> = setmetatable({}, {
	__close = function() closed = true end
})
cancel()
coroutine.yield(1)
return r
`, "=coro-tbc-cancel")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	out, err := co.ResumeContext(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled, got out=%v err=%v", out, err)
	}
	if !co.Done() || co.Status() != "dead" {
		t.Fatalf("expected dead coroutine, got done=%v status=%q", co.Done(), co.Status())
	}
	v, err := g.DoString("local s = 0 for i = 1, 10 do s = s + i end return s")
	if err != nil || len(v) != 1 || v[0] != mkInt(55) {
		t.Fatalf("state corrupted after TBC cancel: v=%v err=%v", v, err)
	}
}

func TestDeadlineCoroutinePcallWaitErr(t *testing.T) {
	t.Run("returnAfterPcallWaitErr", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := New(WithLibs(LibBase|LibCoroutine), WithTimeout(time.Second), WithStepLimit(50000))
			defer g.Close()
			if err := g.Set("waitErr", func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}); err != nil {
				t.Fatal(err)
			}
			fn, err := g.Load("local ok = pcall(waitErr); return ok", "=coro-pcall-ret")
			if err != nil {
				t.Fatal(err)
			}
			co, err := g.NewCoroutine(fn)
			if err != nil {
				t.Fatal(err)
			}
			out, err := co.Resume()
			if err != nil || len(out) != 1 || out[0] != mkBool(false) {
				t.Fatalf("want false, nil; got out=%v err=%v", out, err)
			}
			if !co.Done() {
				t.Fatal("expected coroutine dead after return")
			}
		})
	})
	t.Run("yieldAfterPcallWaitErr", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := New(WithLibs(LibBase|LibCoroutine), WithTimeout(time.Second), WithStepLimit(50000))
			defer g.Close()
			if err := g.Set("waitErr", func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}); err != nil {
				t.Fatal(err)
			}
			fn, err := g.Load("local ok = pcall(waitErr); coroutine.yield(ok); return 2", "=coro-pcall-yield")
			if err != nil {
				t.Fatal(err)
			}
			co, err := g.NewCoroutine(fn)
			if err != nil {
				t.Fatal(err)
			}
			out, err := co.Resume()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("want DeadlineExceeded after yield resets ctxCaught, got out=%v err=%v", out, err)
			}
			if !co.Done() || co.Status() != "dead" {
				t.Fatalf("expected dead coroutine, got done=%v status=%q", co.Done(), co.Status())
			}
		})
	})
}

func TestDeadlineNestedLuaCoroutineCancel(t *testing.T) {
	g := New(WithLibs(LibBase | LibCoroutine))
	defer g.Close()
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.Set("cancel", func() { cancel() }); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load(`
local co = coroutine.create(function()
	cancel()
	coroutine.yield(1)
	return 2
end)
return coroutine.resume(co)
`, "=nested-co-cancel")
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.CallContext(ctx, fn)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want Canceled from nested Lua coroutine, got out=%v err=%v", out, err)
	}
}
