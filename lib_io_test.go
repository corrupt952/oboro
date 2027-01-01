package oboro

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestFileGCReplaced(t *testing.T) {
	for name, get := range map[string]string{
		"getmetatable": `getmetatable(io.stdout)`, "local": `(function(f) return getmetatable(f) end)(io.stdin)`,
		"pcall": `select(2, pcall(getmetatable, io.stderr))`, "debug": `debug.getmetatable(io.stdout)`,
		"registry": `debug.getregistry()["FILE*"]`,
	} {
		var out strings.Builder
		g := New(WithStdout(&out))
		_, err := g.DoString(`
			local early, old, n, stdout = io.tmpfile(), nil, 0, io.stdout
			local first = setmetatable({}, {__gc = function() print("first") end})
			mt = ` + get + `
			old = mt.__gc
			mt.__gc = function(f) n = n + 1 old(f) assert(io.type(f) == "closed file") end
			do local a = io.tmpfile() end
			io.tmpfile() early = nil
			collectgarbage() collectgarbage()
			print(n)
			local k = io.tmpfile()
			setmetatable({}, {__gc = function() print("tbl") end})
			KEEP = {first, io.tmpfile(), io.tmpfile()}
			mt.__gc = function(f)
				print(f == stdout and "out" or f == io.stdin and "in" or f == io.stderr and "err" or f == KEEP[2] and "k1" or f == KEEP[3] and "k2" or "k")
			end`)
		if err != nil {
			t.Fatal(name, err)
		}
		g.Close()
		if got := strings.Join(strings.Fields(out.String()), " "); got != "3 k2 k1 tbl k first err out in" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestFileGCReplacedNoLeak(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`getmetatable(io.stdout).__gc = function() end for i = 1, 40 do io.tmpfile() end collectgarbage()`); err != nil {
		t.Fatal(err)
	}
	s := ioGet(g.main)
	open := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.open) }
	for range 200 {
		if runtime.GC(); open() == 0 {
			break
		}
	}
	if n := open(); n != 0 {
		t.Errorf("%d files still open", n)
	}
	if _, err := g.DoString(`local n = ... for i = 1, n do assert(io.open("/dev/null")) end`, 5000); err != nil {
		t.Error(err)
	}
}

func TestFileGCDefault(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
		n = 0
		local mt = getmetatable(io.stdout)
		mt.__gc = function(f) n = n + 1 end
		local name = os.tmpname()
		io.output(name) io.input(name) os.remove(name)
		collectgarbage() collectgarbage()
		assert(n == 0 and io.type(io.output()) == "file" and io.type(io.input()) == "file")
		io.write("x"):close()
		io.output(io.stdout) io.input(io.stdin)
		collectgarbage() assert(n == 2, n)`); err != nil {
		t.Error(err)
	}
}

func TestReopenAfterReclaim(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`for i = 1, 50 do io.tmpfile() end`); err != nil {
		t.Fatal(err)
	}
	s := ioGet(g.main)
	tries := 0
	full := func() (*os.File, error) {
		tries++
		s.mu.Lock()
		defer s.mu.Unlock()
		if tries == 1 || len(s.open) >= 50 {
			return nil, &os.PathError{Op: "open", Path: "x", Err: syscall.EMFILE}
		}
		return nil, nil
	}
	if _, err := s.retry(g, full); err != nil || tries != 2 {
		t.Errorf("after %d tries: %v", tries, err)
	}
}

func TestReopenCleanupTiming(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     syscall.Errno
		cleaned bool
	}{
		{"pending", syscall.EMFILE, false},
		{"already_closed", syscall.ENFILE, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := New()
			defer g.Close()
			s := ioGet(g.main)
			f, err := os.CreateTemp(t.TempDir(), "reclaim")
			if err != nil {
				t.Fatal(err)
			}
			p := &luaFile{f: f, w: []byte("buffered")}
			s.open[p] = true
			defer s.collect(p)
			tries := 0
			_, err = s.retry(g, func() (*os.File, error) {
				tries++
				if tries == 1 {
					if tc.cleaned {
						s.collect(p)
					}
					return nil, &os.PathError{Op: "open", Path: "x", Err: tc.err}
				}
				if s.open[p] || !p.closed {
					t.Fatal("retry before close")
				}
				return nil, nil
			})
			if err != nil || tries != 2 {
				t.Fatalf("after %d tries: %v", tries, err)
			}
			if data, err := os.ReadFile(f.Name()); err != nil || string(data) != "buffered" {
				t.Fatalf("flushed %q: %v", data, err)
			}
		})
	}
}

func TestReopenRetryCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New()
		defer g.Close()
		s := ioGet(g.main)
		check := func(results ...error) {
			t.Helper()
			tries := 0
			_, err := s.retry(g, func() (*os.File, error) {
				if tries == len(results) {
					t.Fatalf("unexpected retry after %v", results)
				}
				tries++
				return nil, results[tries-1]
			})
			if tries != len(results) || err != results[len(results)-1] {
				t.Fatalf("got %d attempts and %v, want %v", tries, err, results)
			}
		}
		check(syscall.EACCES)
		check(syscall.EMFILE, syscall.EACCES)
		check(syscall.ENFILE, nil)
		check(syscall.ENFILE, syscall.EMFILE)
		time.Sleep(100*time.Millisecond - time.Nanosecond)
		check(syscall.EMFILE)
		time.Sleep(time.Nanosecond)
		check(syscall.EMFILE, nil)
	})
}

func TestReopenAllInUse(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`KEEP = {} for i = 1, 20 do KEEP[i] = io.tmpfile() end collectgarbage()`); err != nil {
		t.Fatal(err)
	}
	s := ioGet(g.main)
	full := func() (*os.File, error) { return nil, syscall.EMFILE }
	s.retry(g, full)
	begin := time.Now()
	for range 1000 {
		if _, err := s.retry(g, full); err != syscall.EMFILE {
			t.Fatal(err)
		}
	}
	if d := time.Since(begin); d > 5*time.Second {
		t.Errorf("1,000 failed retries took %v", d)
	}
	if out, err := g.DoString(`for i = 1, 20 do assert(KEEP[i]:write("x")) end`); err != nil {
		t.Error(out, err)
	}
}
