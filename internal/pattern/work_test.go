package pattern

import (
	"strings"
	"testing"
)

func TestFindWork(t *testing.T) {
	for _, tc := range []struct {
		pat, unit, tail string
		match           string
	}{
		{"%s+$", " ", "X", ""},
		{"%w+:", "a", "", ""},
		{"%w+:", "a", "! ok:", "ok:"},
		{"%w+:%d", "a", ":x", ""},
		{"a*b%d", "a", "bX", ""},
		{"(%w+)%s*=", "a", "", ""},
		{"foo.-bar", "foo", "", ""},
	} {
		t.Run(tc.pat+tc.tail, func(t *testing.T) {
			pr := Compile(tc.pat, true)
			prev := 0
			for _, n := range []int{2048, 4096, 8192} {
				s := strings.Repeat(tc.unit, n/len(tc.unit)) + tc.tail
				work := 0
				m := Matcher{Src: s, Prog: pr, Fuel: Chunk, Out: func(used int) bool {
					work += used
					return work > 4*n
				}}
				a, b := m.Find(0)
				work += Chunk - m.Fuel
				if m.Err != "" || work > 4*n || prev != 0 && work*10 > 22*prev+100 {
					t.Fatalf("n=%d: %d fuel (previous %d), error %q", n, work, prev, m.Err)
				}
				lo, hi := -1, -1
				if tc.match != "" {
					lo, hi = len(s)-len(tc.match), len(s)
				}
				if a != lo || b != hi {
					t.Fatalf("n=%d: found [%d,%d), want [%d,%d)", n, a, b, lo, hi)
				}
				prev = work
			}
		})
	}
}

func TestFindStopsDuringPrefilter(t *testing.T) {
	calls := 0
	m := Matcher{Src: strings.Repeat("a", 2*part), Prog: Compile("a+!x", true), Fuel: 1,
		Out: func(used int) bool {
			calls++
			return true
		}}
	if a, b := m.Find(0); a != -1 || b != -1 || m.Err != Stopped || calls != 1 {
		t.Fatal(a, b, m.Err, calls)
	}
}

func TestFindLiteralBoundary(t *testing.T) {
	for _, lit := range []string{"XYZ", "\x00\xff", strings.Repeat("Q", 300)} {
		for _, n := range []int{1023, 1024, part - 1, part, part + 1} {
			s := strings.Repeat("!", n) + "a" + lit + " bb" + lit
			m := Matcher{Src: s, Prog: Compile("([ab]+)"+lit, true)}
			a, b := m.Find(1)
			if a != n || b != n+1+len(lit) || m.Cap[0] != (Capture{n, 1}) {
				t.Fatalf("first at %d: %d %d %v %s", n, a, b, m.Cap[0], m.Err)
			}
			a, b = m.Find(b)
			if a != n+2+len(lit) || b != len(s) || m.Cap[0] != (Capture{a, 2}) {
				t.Fatalf("second at %d: %d %d %v %s", n, a, b, m.Cap[0], m.Err)
			}
		}
	}
}

func TestFindKeepsPatternErrors(t *testing.T) {
	s := strings.Repeat("a", 2048)
	for _, tc := range []struct{ p, want string }{
		{"a+b[", ""},
		{"a+%1", "invalid capture index %1"},
		{strings.Repeat("a*", maxDepth+1) + "ab", "pattern too complex"},
	} {
		m := Matcher{Src: s, Prog: Compile(tc.p, true), Fuel: Chunk, Out: func(int) bool { return true }}
		if a, _ := m.Find(0); a != -1 || m.Err != tc.want {
			t.Errorf("%q: match at %d, error %q, want %q", tc.p, a, m.Err, tc.want)
		}
	}
}

func TestIsSpecial(t *testing.T) {
	for _, c := range []byte("^$*+?.([%-") {
		if !IsSpecial(string(c)) {
			t.Errorf("IsSpecial(%q) = false, want true", c)
		}
		if !IsSpecial("abc" + string(c) + "xyz") {
			t.Errorf("IsSpecial with embedded %q = false, want true", c)
		}
	}
	for _, s := range []string{"", ")", "]", "abcXYZ0123_ /", "\x00", "a\x00b", "日本語", "plain\n\t"} {
		if IsSpecial(s) {
			t.Errorf("IsSpecial(%q) = true, want false", s)
		}
	}
}

func TestFindMustBeforeOrStraddlingInit(t *testing.T) {
	s := "XYZ" + strings.Repeat("a", 2048)
	pr := Compile("a+XYZ", true)
	for _, init := range []int{1, 3} {
		m := Matcher{Src: s, Prog: pr}
		if a, b := m.Find(init); a != -1 || b != -1 || m.Err != "" {
			t.Errorf("init=%d: got (%d, %d, %q), want (-1, -1, \"\")", init, a, b, m.Err)
		}
	}
}

func TestFindMustTruncatedFalsePositive(t *testing.T) {
	q := strings.Repeat("Q", 256)
	pr := Compile("a+"+q+"R", true)
	if len(pr.must) != 256 {
		t.Fatalf("len(pr.must)=%d want 256", len(pr.must))
	}
	miss := strings.Repeat("b", 1024) + "a" + q + "X"
	m := Matcher{Src: miss, Prog: pr}
	if a, b := m.Find(0); a != -1 || b != -1 || m.Err != "" {
		t.Fatalf("miss: got (%d, %d, %q), want (-1, -1, \"\")", a, b, m.Err)
	}
	hit := strings.Repeat("b", 1024) + "a" + q + "R"
	m = Matcher{Src: hit, Prog: pr}
	if a, b := m.Find(0); a != 1024 || b != len(hit) || m.Err != "" {
		t.Fatalf("hit: got (%d, %d, %q), want (1024, %d, \"\")", a, b, m.Err, len(hit))
	}
}

func TestFindAnchoredVsUnanchoredCaret(t *testing.T) {
	anchored := Compile("^a+XYZ", true)
	m := Matcher{Src: "b" + strings.Repeat("a", 2048) + "XYZ", Prog: anchored}
	if a, b := m.Find(0); a != -1 || b != -1 || m.Err != "" {
		t.Fatalf("anchored miss: got (%d, %d, %q)", a, b, m.Err)
	}
	m = Matcher{Src: strings.Repeat("a", 2048) + "XYZ", Prog: anchored}
	if a, b := m.Find(0); a != 0 || b != 2051 || m.Err != "" {
		t.Fatalf("anchored hit: got (%d, %d, %q)", a, b, m.Err)
	}
	unanchored := Compile("^a+XYZ", false)
	m = Matcher{Src: strings.Repeat("a", 2048) + "^aXYZ", Prog: unanchored}
	if a, b := m.Find(0); a != 2048 || b != 2053 || m.Err != "" {
		t.Fatalf("unanchored hit: got (%d, %d, %q)", a, b, m.Err)
	}
}

func TestFindPreservesLongStringErrors(t *testing.T) {
	s := strings.Repeat("a", 2048)
	for _, tc := range []struct{ p, src, want string }{
		{"a+%1xyz", s, "invalid capture index %1"},
		{"a+%0xyz", s, "invalid capture index %0"},
		{"a+)xyz", s, "invalid pattern capture"},
		{strings.Repeat("(", 33) + "a+xyz", s, "too many captures"},
		{"a+%bx", s, "malformed pattern (missing arguments to '%b')"},
		{"a+%b", s, "malformed pattern (missing arguments to '%b')"},
		{"a+%fxyz", s, "missing '[' after '%f' in pattern"},
		{"a+%", s, "malformed pattern (ends with '%')"},
		{"a+b[", s + "b", "malformed pattern (missing ']')"},
	} {
		m := Matcher{Src: tc.src, Prog: Compile(tc.p, true), Fuel: Chunk, Out: func(int) bool { return true }}
		if a, b := m.Find(0); a != -1 || b != -1 || m.Err != tc.want {
			t.Errorf("%q: got (%d, %d, %q), want (-1, -1, %q)", tc.p, a, b, m.Err, tc.want)
		}
	}
}

func TestFindBackrefSafety(t *testing.T) {
	pr := Compile("(%w+):%1", true)
	for _, s := range []string{"baaa:aa", strings.Repeat("a", 2048) + "baaa:aa"} {
		m := Matcher{Src: s, Prog: pr}
		a, b := m.Find(0)
		if m.Err != "" || a != len(s)-5 || b != len(s) || s[a:b] != "aa:aa" || m.Cap[0] != (Capture{a, 2}) {
			t.Errorf("len=%d: got (%d, %d, %v, %q)", len(s), a, b, m.Cap[0], m.Err)
		}
	}
}

func TestFindOpStarZeroMinAtPC0(t *testing.T) {
	s1 := strings.Repeat("a", 2048) + "cb"
	m := Matcher{Src: s1, Prog: Compile("a*b", true)}
	if a, b := m.Find(0); a != len(s1)-1 || b != len(s1) || s1[a:b] != "b" || m.Err != "" {
		t.Fatalf("a*b: got (%d, %d, %q)", a, b, m.Err)
	}
	s2 := strings.Repeat("a", 2048) + "X"
	m = Matcher{Src: s2, Prog: Compile("a*$", true)}
	if a, b := m.Find(0); a != len(s2) || b != len(s2) || m.Err != "" {
		t.Fatalf("a*$: got (%d, %d, %q)", a, b, m.Err)
	}
}

func TestFindLongSpecialOps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pat, src string
		lo, hi   int
		wantCap0 *Capture
	}{
		{"bal-hit", "%b()", strings.Repeat("x", 1500) + "(a(b)c)tail", 1500, 1507, nil},
		{"bal-long-body", "%b()", "(" + strings.Repeat("x", 1500) + ")", 0, 1502, nil},
		{"bal-miss", "%b()", strings.Repeat("x", 1500) + "(unclosed", -1, -1, nil},
		{"front-hit", "%f[%u]%u+", strings.Repeat("a", 1500) + "XYZ ", 1500, 1503, nil},
		{"front-miss", "%f[%a]XYZ", strings.Repeat("a", 1500) + "XYZ", -1, -1, nil},
		{"pos-hit", "a+()XYZ", strings.Repeat("a", 1500) + "XYZ", 0, 1503, &Capture{1500, CapPosition}},
		{"pos-miss", "a+()XYZ", strings.Repeat("a", 1500) + "XY", -1, -1, nil},
		{"notnul-hit", "[^\x00]+", "\x00" + strings.Repeat("a", 1500) + "\x00", 1, 1501, nil},
		{"notnul-eof", "[^\x00]+", strings.Repeat("a", 1500), 0, 1500, nil},
		{"notnul-miss", "[^\x00]+", strings.Repeat("\x00", 1500), -1, -1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := Matcher{Src: tc.src, Prog: Compile(tc.pat, true)}
			a, b := m.Find(0)
			if a != tc.lo || b != tc.hi || m.Err != "" {
				t.Fatalf("got (%d, %d, %q), want (%d, %d, \"\")", a, b, m.Err, tc.lo, tc.hi)
			}
			if tc.wantCap0 != nil && m.Cap[0] != *tc.wantCap0 {
				t.Fatalf("Cap[0]=%v want %v", m.Cap[0], *tc.wantCap0)
			}
		})
	}
}

func TestFindStopsDuringPrefilterHit(t *testing.T) {
	calls := 0
	m := Matcher{
		Src:  strings.Repeat("a", 1024) + "!x",
		Prog: Compile("a+!x", true),
		Fuel: 1,
		Out: func(used int) bool {
			calls++
			return true
		},
	}
	if a, b := m.Find(0); a != -1 || b != -1 || m.Err != Stopped || calls != 1 {
		t.Fatalf("got (%d, %d, %q, calls=%d)", a, b, m.Err, calls)
	}
}

func BenchmarkFindMiss(b *testing.B) {
	for _, pat := range []string{"%w+:", "(%w+)%s*=", "foo.-bar"} {
		b.Run(pat, func(b *testing.B) {
			m := Matcher{Src: strings.Repeat("foo", 2048), Prog: Compile(pat, true)}
			b.SetBytes(int64(len(m.Src)))
			for b.Loop() {
				m.Find(0)
			}
		})
	}
}
