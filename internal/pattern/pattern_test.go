package pattern

import (
	"strings"
	"testing"
)

func run(s, p string) string {
	m := &Matcher{Src: s, Prog: Compile(p, true)}
	a, b := m.Find(0)
	if m.Err != "" {
		return "!" + m.Err
	}
	if a < 0 {
		return "nil"
	}
	out := s[a:b]
	for i := 0; i < m.Level; i++ {
		c := m.Cap[i]
		switch c.Len {
		case CapPosition:
			out += "|@"
		case CapUnfinished:
			out += "|?"
		default:
			out += "|" + s[c.Init:c.Init+c.Len]
		}
	}
	return out
}

func TestMatch(t *testing.T) {
	for _, c := range [][3]string{
		{"hello world", "o w", "o w"},
		{"hello world", "(%w+) (%w+)", "hello world|hello|world"},
		{"key = val", "^(%w+)%s*=%s*(%w+)$", "key = val|key|val"},
		{"aaab", ".-b", "aaab"},
		{"aaa", "a-$", "aaa"},
		{"aaa", "^.-b", "nil"},
		{"THE (quick) fox", "%((%a+)%)", "(quick)|quick"},
		{"f(a(b)c)d", "%b()", "(a(b)c)"},
		{"x''y", "%b''", "''"},
		{"THE (quick) fox", "%f[%a]%a+%f[%A]", "THE"},
		{"\"it's\"", "([\"'])(.-)%1", "\"it's\"|\"|it's"},
		{"a-b", "[a-]+", "a-"},
		{"]]x", "[]]+", "]]"},
		{"abc", "[^%a]", "nil"},
		{"abc", "()b()", "b|@|@"},
		{"aXb", "%u", "X"},
		{"ab", "a?ab", "ab"},
		{"aab", "a?ab", "aab"},
		{"$a", "$a", "$a"},
		{"", "^$", ""},
		{"x", "[a", "!malformed pattern (missing ']')"},
		{"b", "a[", "nil"},
		{strings.Repeat("a", 300), strings.Repeat(".?", 300), "!pattern too complex"},
		{strings.Repeat("a", 100) + "\nz", "[^\n]*", strings.Repeat("a", 100)},
	} {
		if g := run(c[0], c[1]); g != c[2] {
			t.Errorf("%q %q: %q want %q", c[0], c[1], g, c[2])
		}
	}
}
