package utf8x

import (
	"math"
	"math/rand"
	"strings"
	"testing"
)

func TestCharPattern(t *testing.T) {
	if len(CharPattern) != 14 || CharPattern[1] != 0 {
		t.Fatalf("%q", CharPattern)
	}
}

func TestEncodeDecode(t *testing.T) {
	for _, c := range []struct {
		code   uint32
		enc    string
		strict bool
	}{
		{0, "\x00", true}, {0x7F, "\x7F", true},
		{0x80, "\xC2\x80", true}, {0x7FF, "\xDF\xBF", true},
		{0x800, "\xE0\xA0\x80", true}, {0xD7FF, "\xED\x9F\xBF", true},
		{0xD800, "\xED\xA0\x80", false}, {0xDFFF, "\xED\xBF\xBF", false},
		{0xE000, "\xEE\x80\x80", true}, {0xFFFF, "\xEF\xBF\xBF", true},
		{0x10000, "\xF0\x90\x80\x80", true}, {0x10FFFF, "\xF4\x8F\xBF\xBF", true},
		{0x110000, "\xF4\x90\x80\x80", false}, {0x1FFFFF, "\xF7\xBF\xBF\xBF", false},
		{0x200000, "\xF8\x88\x80\x80\x80", false}, {0x3FFFFFF, "\xFB\xBF\xBF\xBF\xBF", false},
		{0x4000000, "\xFC\x84\x80\x80\x80\x80", false}, {MaxCode, "\xFD\xBF\xBF\xBF\xBF\xBF", false},
	} {
		if got := string(AppendRune(nil, c.code)); got != c.enc {
			t.Errorf("AppendRune(%#x) = %q, want %q", c.code, got, c.enc)
		}
		if code, size, ok := Decode("x"+c.enc+"y", 1, false); !ok || code != c.code || size != len(c.enc) {
			t.Errorf("Decode(%q) = %#x %d %v", c.enc, code, size, ok)
		}
		if _, _, ok := Decode(c.enc, 0, true); ok != c.strict {
			t.Errorf("strict Decode(%q) ok = %v", c.enc, ok)
		}
		for k := 0; k < len(c.enc); k++ {
			if _, _, ok := Decode(c.enc[:k], 0, false); ok {
				t.Errorf("Decode(%q) accepted", c.enc[:k])
			}
		}
	}
}

func TestDecodeInvalid(t *testing.T) {
	for _, s := range []string{
		"", "\x80", "\xBF", "\xC0\x80", "\xC1\xBF", "\xE0\x9F\xBF", "\xF0\x8F\xBF\xBF",
		"\xF8\x87\xBF\xBF\xBF", "\xFC\x83\xBF\xBF\xBF\xBF",
		"\xFE\xBF\xBF\xBF\xBF\xBF\xBF", "\xFF\xBF\xBF\xBF\xBF\xBF\xBF\xBF", "\xC3\xC3", "\xE2\x82a",
	} {
		if code, size, ok := Decode(s, 0, false); ok || code != 0 || size != 0 {
			t.Errorf("Decode(%q) = %#x %d %v", s, code, size, ok)
		}
	}
	for _, i := range []int{-1, 1, math.MaxInt, math.MinInt} {
		if _, _, ok := Decode("a", i, false); ok {
			t.Errorf("Decode at %d accepted", i)
		}
	}
}

func TestNoAllocs(t *testing.T) {
	s := strings.Repeat("abcdefghé€😀", 20) + "\x80"
	buf := make([]byte, 0, 8)
	if n := testing.AllocsPerRun(100, func() {
		Len(s, 0, len(s), true)
		Offset(s, 100, 0)
		Offset(s, -100, len(s))
		Offset(s, 1, len(s)-1)
		for i, done := -1, false; !done; {
			var err error
			if i, _, done, err = Next(s, i, true); err != nil {
				break
			}
		}
		AppendRune(buf, MaxCode)
	}); n != 0 {
		t.Fatalf("%v allocations", n)
	}
}

func TestRandomNoPanic(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	extreme := []int{math.MinInt, math.MinInt + 1, -2, -1, 0, 1, math.MaxInt - 1, math.MaxInt}
	for range 300000 {
		s := randString(r, 80)
		i := r.Intn(len(s) + 1)
		j := r.Intn(len(s) + 1)
		strict := r.Intn(2) == 0
		wantN, wantBad := 0, -1
		for p := i; p < j; wantN++ {
			_, size, ok := Decode(s, p, strict)
			if !ok {
				wantBad = p
				break
			}
			p += size
		}
		if n, bad := Len(s, i, j, strict); n != wantN || bad != wantBad {
			t.Fatalf("Len(%q, %d, %d, %v) = %d %d, want %d %d", s, i, j, strict, n, bad, wantN, wantBad)
		}
		n := r.Intn(2*len(s)+5) - len(s) - 2
		if r.Intn(10) == 0 {
			n = extreme[r.Intn(len(extreme))]
		}
		pos, ok, err := Offset(s, int64(n), i)
		if err == nil && ok && (pos < 0 || pos > len(s)) {
			t.Fatalf("Offset(%q, %d, %d) = %d", s, n, i, pos)
		}
		AppendRune(nil, r.Uint32())
		for _, i := range append(extreme, i) {
			Next(s, i, strict)
			Decode(s, i, strict)
		}
	}
}

func benchStrings() []struct{ name, s string } {
	return []struct{ name, s string }{
		{"ascii", strings.Repeat("hello, world 012", 256)},
		{"mixed", strings.Repeat("héllo wörld, añb", 228)},
		{"cjk", strings.Repeat("日本語", 455)},
	}
}

func BenchmarkLen(b *testing.B) {
	for _, c := range benchStrings() {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.s)))
			b.ReportAllocs()
			for b.Loop() {
				Len(c.s, 0, len(c.s), true)
			}
		})
	}
}

func BenchmarkOffset(b *testing.B) {
	for _, c := range benchStrings() {
		n, _ := Len(c.s, 0, len(c.s), true)
		b.Run(c.name+"/forward", func(b *testing.B) {
			b.SetBytes(int64(len(c.s)))
			b.ReportAllocs()
			for b.Loop() {
				Offset(c.s, int64(n), 0)
			}
		})
		b.Run(c.name+"/backward", func(b *testing.B) {
			b.SetBytes(int64(len(c.s)))
			b.ReportAllocs()
			for b.Loop() {
				Offset(c.s, int64(-n), len(c.s))
			}
		})
	}
	b.Run("step", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			Offset("añb", 2, 1)
		}
	})
}

func BenchmarkNext(b *testing.B) {
	for _, c := range benchStrings() {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(c.s)))
			b.ReportAllocs()
			for b.Loop() {
				for i, done := -1, false; !done; {
					i, _, done, _ = Next(c.s, i, true)
				}
			}
		})
	}
}

func BenchmarkAppendRune(b *testing.B) {
	buf := make([]byte, 0, 8)
	b.ReportAllocs()
	for b.Loop() {
		AppendRune(buf, 0x20AC)
	}
}
