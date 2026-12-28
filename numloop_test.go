package oboro

import (
	"strings"
	"testing"
	"time"
)

func TestNumLoopLimits(t *testing.T) {
	src := "local n = 0 function get() return n end\nwhile true do\nn = n + 1\nfor i = 1, 3 do\nn = n + i end\nend"
	g := New(WithStepLimit(5000))
	_, err := g.DoString(src)
	if err == nil || !strings.Contains(err.Error(), ":4: step limit exceeded") && !strings.Contains(err.Error(), ":2: step limit exceeded") {
		t.Fatal(err)
	}
	r, err := g.DoString("return get()")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := r[0].int(), 0; n != 11666 {
		t.Fatal(n)
	}
	plain := strings.Replace(src, "n = n + i end", "n = n + i local _ = {} end", 1)
	stop := func(src string, timeout bool) (took time.Duration) {
		g, want := New(), "stop!"
		if timeout {
			g, want = New(WithTimeout(30*time.Millisecond)), "deadline"
		}
		sent := make(chan time.Time, 1)
		done := make(chan error, 1)
		if timeout {
			sent <- time.Now().Add(30 * time.Millisecond)
		} else {
			go func() { time.Sleep(20 * time.Millisecond); sent <- time.Now(); g.Interrupt("stop!") }()
		}
		go func() { _, err := g.DoString(src); done <- err }()
		select {
		case err := <-done:
			took = time.Since(<-sent)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("did not stop within 30s")
		}
		return
	}
	for _, timeout := range []bool{true, false} {
		ok := false
		var a, b time.Duration
		for try := 0; try < 3 && !ok; try++ {
			a, b = stop(src, timeout), stop(plain, timeout)
			ok = a < time.Second || a < 3*b
		}
		if !ok {
			t.Errorf("stopped slowly (timeout=%v): %v vs plain %v", timeout, a, b)
		}
	}
	r, err = g.DoString("local s = 0 for i = 1, 1000 do s = s + i end return s")
	if err != nil || r[0].int() != 500500 {
		t.Fatal(r, err)
	}
}

func TestNumLoopNestedFloatForPrep(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	res, err := g.DoString(`
		local total = 0.0
		for i = 1, 60 do
			for f = 0.5, 4.5, 0.5 do
				total = total + f
			end
			for f = 5.0, 1.0, 0.5 do
				total = total + 1000.0
			end
			for f = 1, 3, 0.5 do
				total = total + f
			end
		end
		return total
	`)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := res[0].Float()
	if !ok {
		t.Fatalf("expected float, got %v", res[0])
	}
	if got != 1950.0 {
		t.Fatalf("want 1950.0, got %v", got)
	}
	if _, err := g.DoString(`
		local s = 0.0
		for i = 1, 50 do
			local step = i == 45 and 0.0 or 1.0
			for f = 1.0, 2.0, step do s = s + f end
		end
	`); err == nil || !strings.Contains(err.Error(), "step is zero") {
		t.Fatalf("want step-is-zero error, got %v", err)
	}
}
