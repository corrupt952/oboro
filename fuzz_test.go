package oboro

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/corrupt952/oboro/internal/txtar"
)

func seeds(f *testing.F, max int) {
	f.Add(faultSrc)
	if os.Getenv("SEEDS") == "" {
		return
	}
	matches, _ := filepath.Glob("testdata/diff/*.txtar")
	for _, p := range matches {
		ar, err := txtar.ParseFile(p)
		if err != nil {
			continue
		}
		for _, entry := range ar.Files {
			name := ""
			switch {
			case strings.HasSuffix(entry.Name, ".lua"):
				name = entry.Name
			case strings.HasSuffix(entry.Name, ".lua.hex"):
				name = strings.TrimSuffix(entry.Name, ".hex")
			default:
				continue
			}
			b, ok, err := txtar.DecodeFile(ar, name)
			if err != nil || !ok {
				continue
			}
			if len(b) < max {
				f.Add(string(b))
			}
			for i, c := range strings.Split(string(b), "\n\n") {
				if len(c) > 20 && len(c) < 1500 && i%3 == 0 {
					f.Add(c)
				}
			}
		}
	}
}

func check(t *testing.T, g *State, start time.Time, err error) {
	if err != nil && strings.Contains(err.Error(), "internal error") {
		e, _ := err.(*Error)
		if e != nil {
			t.Fatalf("%v\n%s", err, e.Traceback)
		}
		t.Fatal(err)
	}
	if e := idle(g); e != nil {
		t.Fatal(e)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("slow %v", d)
	}
}

func FuzzExec(f *testing.F) {
	seeds(f, 3000)
	f.Fuzz(func(t *testing.T, src string) {
		if strings.Contains(src, "find") || strings.Contains(src, "match") || strings.Contains(src, "sub") {
			if len(src) > 3000 {
				return
			}
		}
		g := New(WithLibs(LibSafe|LibDebug), WithStepLimit(20000), WithMemoryLimit(32<<20), WithStdout(io.Discard), WithBinaryChunks())
		st := time.Now()
		_, err := g.DoString(src)
		check(t, g, st, err)
		if _, err := g.DoString("local s=0 for i=1,9 do s=s+i end assert(s==45)"); err != nil && !strings.Contains(err.Error(), "assert") && !strings.Contains(err.Error(), "attempt") && !strings.Contains(err.Error(), "limit") && !strings.Contains(err.Error(), "memory") {
			t.Fatal("after: ", err)
		}
		g.Close()
	})
}

func FuzzDump(f *testing.F) {
	seeds(f, 3000)
	f.Fuzz(func(t *testing.T, src string) {
		g := New(WithLibs(LibSafe), WithBinaryChunks())
		st := time.Now()
		fn, err := g.Load(src, "=f")
		if err != nil {
			check(t, g, st, err)
			return
		}
		r, err := g.Call("string.dump", fn)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := r[0].Str()
		if _, err := g.Load(s, "=f"); err != nil {
			t.Fatal("undump: ", err)
		}
		check(t, g, st, nil)
	})
}

func FuzzUndump(f *testing.F) {
	g := New(WithBinaryChunks())
	for _, s := range []string{"return 1", "local a,b=... for i=1,3 do a=a+i end return function() return a..'x' end", faultSrc} {
		fn, _ := g.Load(s, "=s")
		r, _ := g.Call("string.dump", fn)
		x, _ := r[0].Str()
		f.Add([]byte(x))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		g := New(WithBinaryChunks())
		st := time.Now()
		_, err := g.Load("\x1b"+string(b), "=x")
		check(t, g, st, err)
		_, err = g.Load(string(b), "=x")
		check(t, g, st, err)
	})
}

func FuzzLib(f *testing.F) {
	for i, p := range []string{"%d %5.2f %q", "%s|%-10s", "%x%X%o%c%i%u", "%g%e%a", "<i4>I2!8s1z", "b B h H l L j J T f d n s4 x Xi8", "(%w+)%s*=%s*(%b())", "^[%a_][%w_]*$", "%f[%w]%w+", "()a-(b)%1", "[^%]-z]+", "!16 i16 I7 c10", "%c*%d?%S-$"} {
		f.Add(uint8(i), p, "key = (a(b)c) 12abcabc", 3.25, int64(-7))
	}
	f.Fuzz(func(t *testing.T, k uint8, p, s string, x float64, n int64) {
		if len(p) > 24 || len(s) > 60 {
			return
		}
		g := New(WithLibs(LibSafe), WithMemoryLimit(64<<20))
		st := time.Now()
		vals := [][]any{{p, s, x, n, s, x}, {p, n, n, n, n}, {p, x, x, x}, {p, s, s, s}}[k%4]
		for _, fn := range []string{"string.format", "string.pack", "string.packsize"} {
			r, err := g.Call(fn, vals...)
			check(t, g, st, err)
			if fn == "string.pack" && err == nil {
				if _, err := g.Call("string.unpack", p, r[0]); err != nil {
					t.Fatalf("roundtrip %q %v: %v", p, vals, err)
				}
			}
		}
		_, err := g.Call("string.unpack", p, s, n)
		check(t, g, st, err)
		for _, fn := range []string{"string.find", "string.match", "string.gsub"} {
			_, err := g.Call(fn, s, p, p)
			check(t, g, st, err)
			_, err = g.Call(fn, s, p, n)
			check(t, g, st, err)
		}
		_, err = g.Call("string.rep", p, n, s)
		check(t, g, st, err)
		for _, fn := range []string{"utf8.len", "utf8.codepoint", "utf8.offset", "string.sub", "string.byte"} {
			_, err = g.Call(fn, s, n, int64(k))
			check(t, g, st, err)
			_, err = g.Call(fn, s, int64(k)-128, n)
			check(t, g, st, err)
		}
		_, err = g.Call("tonumber", p, int64(k%40))
		check(t, g, st, err)
		_, err = g.Call("math.random", n, int64(k))
		check(t, g, st, err)
	})
}
