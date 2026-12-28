package syntax

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
)

type testCase struct {
	src string
	err string
}

func loadCases(t testing.TB, name string) []testCase {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var cases []testCase
	for i, line := range strings.Split(string(data), "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		key, quoted, _ := strings.Cut(line, " ")
		s, err := strconv.Unquote(quoted)
		switch {
		case err != nil:
			t.Fatalf("%s:%d: %v", name, i+1, err)
		case key == "src":
			cases = append(cases, testCase{src: s})
		case key == "err" && len(cases) > 0:
			cases[len(cases)-1].err = s
		default:
			t.Fatalf("%s:%d: bad line", name, i+1)
		}
	}
	return cases
}

func parseResult(src string) (result string) {
	defer func() {
		if r := recover(); r != nil {
			result = fmt.Sprintf("PANIC: %v", r)
		}
	}()
	tree, err := Parse("=x", src)
	if err == nil {
		if tree == nil {
			return "BAD RESULT: nil tree without error"
		}
		return ""
	}
	var e *Error
	if !errors.As(err, &e) {
		return fmt.Sprintf("BAD RESULT: error is %T: %v", err, err)
	}
	return err.Error()
}

type report struct {
	t     *testing.T
	total int
	bad   int
	file  io.WriteCloser
}

func newReport(t *testing.T) *report {
	r := &report{t: t}
	if path := os.Getenv("OBORO_DIFFS"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
		if err != nil {
			t.Fatal(err)
		}
		r.file = f
	}
	return r
}

func (r *report) compare(src, want string) {
	r.total++
	got := parseResult(src)
	if got == want {
		return
	}
	r.bad++
	show := func(s string) string {
		if s == "" {
			return "(ok)"
		}
		return strconv.Quote(s)
	}
	if r.file != nil {
		fmt.Fprintf(r.file, "[%s]\nsrc  %s\nwant %s\ngot  %s\n\n", r.t.Name(), strconv.Quote(src), show(want), show(got))
	}
	if r.bad <= 30 {
		q := strconv.Quote(src)
		if len(q) > 300 {
			q = q[:300] + "..."
		}
		r.t.Errorf("src  %s\nwant %s\ngot  %s", q, show(want), show(got))
	}
}

func (r *report) done() {
	if r.file != nil {
		r.file.Close()
	}
	if r.bad > 0 {
		r.t.Errorf("%d of %d cases differ", r.bad, r.total)
	} else {
		r.t.Logf("%d cases agree", r.total)
	}
}

func TestErrors(t *testing.T) {
	r := newReport(t)
	for _, c := range loadCases(t, "errors.txt") {
		if c.err == "" {
			t.Fatalf("no expected error for %q", c.src)
		}
		r.compare(c.src, c.err)
	}
	r.done()
}

func TestValid(t *testing.T) {
	r := newReport(t)
	for _, c := range loadCases(t, "valid.txt") {
		r.compare(c.src, "")
	}
	r.done()
}

func TestErrorFields(t *testing.T) {
	position := regexp.MustCompile(`^x:(\d+): `)
	for _, c := range loadCases(t, "errors.txt") {
		_, err := Parse("=x", c.src)
		var e *Error
		if !errors.As(err, &e) || err.Error() != c.err {
			continue
		}
		if want := strings.HasSuffix(c.err, "near <eof>"); e.EOF != want {
			t.Errorf("%.200q: %s: EOF = %v", c.src, c.err, e.EOF)
		}
		if m := position.FindStringSubmatch(c.err); m != nil && m[1] != strconv.Itoa(e.Line) {
			t.Errorf("%.200q: %s: Line = %d", c.src, c.err, e.Line)
		}
	}
}

var roughToken = regexp.MustCompile(`(?s)\s*(?:--\[\[.*?\]\]|--[^\n]*|\[\[.*?\]\]|\[=\[.*?\]=\]|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|` +
	`0[xX][0-9a-fA-F.]+(?:[pP][+-]?\d+)?|\d+\.?\d*(?:[eE][+-]?\d+)?|\w+|\.\.\.|\.\.|::|//|<<|>>|[=~<>]=|.)|\s+$`)

var insertPool = strings.Fields(`and break do else elseif end false for function goto if in local nil not or repeat return
	then true until while + - * / // % ^ # & ~ | << >> == ~= <= >= < > = ( ) { } [ ] :: ; : , . .. ... x y a 1 0x1p4 3.5
	"s" 'q' [[l]] <const> <close> ::a:: a.b f() _ENV " ' [[ --[[ -- @ \ 1x 0x`)

var insertBytes = []byte("\x00\x01\n\r\t \"'\\[]=-.:x0e<>~{}()\x7f\x80\xff")

func mutate(rng *rand.Rand, src string) string {
	if rng.Intn(5) == 0 {
		b := []byte(src)
		for n := 1 + rng.Intn(2); n > 0 && len(b) > 0; n-- {
			i := rng.Intn(len(b))
			switch rng.Intn(3) {
			case 0:
				b = append(b[:i], b[i+1:]...)
			case 1:
				b[i] = insertBytes[rng.Intn(len(insertBytes))]
			case 2:
				b = append(b[:i+1], b[i:]...)
				b[i] = insertBytes[rng.Intn(len(insertBytes))]
			}
		}
		return string(b)
	}
	toks := roughToken.FindAllString(src, -1)
	for n := 1 + rng.Intn(3)/2 + rng.Intn(4)/3; n > 0 && len(toks) > 0; n-- {
		i, j := rng.Intn(len(toks)), rng.Intn(len(toks))
		insert := func(at int, tok string) {
			toks = append(toks, "")
			copy(toks[at+1:], toks[at:])
			toks[at] = tok
		}
		switch rng.Intn(8) {
		case 0, 1:
			toks = append(toks[:i], toks[i+1:]...)
		case 2:
			if i+1 < len(toks) {
				toks[i], toks[i+1] = toks[i+1], toks[i]
			}
		case 3:
			toks[i], toks[j] = toks[j], toks[i]
		case 4:
			insert(i, toks[i])
		case 5:
			insert(j, toks[i])
		case 6:
			if tok := " " + insertPool[rng.Intn(len(insertPool))]; rng.Intn(2) == 0 {
				insert(i, tok+" ")
			} else {
				toks[i] = tok + " "
			}
		case 7:
			toks = toks[:i]
		}
	}
	return strings.Join(toks, "")
}

func oracle(t testing.TB, srcs []string) []string {
	t.Helper()
	lua, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 is not installed")
	}
	var in bytes.Buffer
	for _, s := range srcs {
		fmt.Fprintf(&in, "%d\n%s", len(s), s)
	}
	cmd := exec.Command(lua, "testdata/oracle.lua")
	cmd.Stdin = &in
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(out))
	results := make([]string, len(srcs))
	for i := range results {
		var n int
		if _, err := fmt.Fscanf(r, "%d\n", &n); err != nil {
			t.Fatalf("oracle: result %d: %v", i, err)
		}
		if n >= 0 {
			buf := make([]byte, n)
			if _, err := io.ReadFull(r, buf); err != nil {
				t.Fatal(err)
			}
			results[i] = string(buf)
		}
	}
	return results
}

func envInt(t testing.TB, name string, def int) int {
	s := os.Getenv(name)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return n
}

func TestMutations(t *testing.T) {
	var seeds []string
	for _, c := range loadCases(t, "valid.txt") {
		if len(c.src) < 1000 && c.src != "" {
			seeds = append(seeds, c.src)
		}
	}
	for i := range len(seeds) / 3 {
		seeds = append(seeds, benchChunk(i))
	}
	rng := rand.New(rand.NewSource(int64(envInt(t, "OBORO_SEED", 1))))
	left := envInt(t, "OBORO_MUTATIONS", 5000)
	r := newReport(t)
	seen := map[string]bool{}
	passed := 0
	for left > 0 {
		n := min(left, 20000)
		left -= n
		var srcs []string
		for tries := 0; len(srcs) < n && tries < n*20; tries++ {
			s := mutate(rng, seeds[rng.Intn(len(seeds))])
			if !seen[s] {
				seen[s] = true
				srcs = append(srcs, s)
			}
		}
		for i, want := range oracle(t, srcs) {
			if want == "" {
				passed++
			}
			r.compare(srcs[i], want)
		}
	}
	t.Logf("%d mutations, %d accepted by lua5.5", r.total, passed)
	r.done()
}

func TestDeepNesting(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(64 << 20))
	const depth = 100000
	for _, c := range []struct{ name, prefix, open, mid, close string }{
		{"paren", "x = ", "(", "1", ")"},
		{"table", "x = ", "{", "", "}"},
		{"table key", "x = ", "{[", "1", "] = 1}"},
		{"table field", "x = ", "{a = ", "1", "}"},
		{"function", "x = ", "function() return ", "1", " end"},
		{"function stat", "", "function f() ", "", " end"},
		{"local function", "", "local function f() ", "", " end"},
		{"do", "", "do ", "", " end"},
		{"while", "", "while x do ", "", " end"},
		{"repeat", "", "repeat ", "", " until x"},
		{"if", "", "if x then ", "", " end"},
		{"else", "", "if x then else ", "", " end"},
		{"for", "", "for i = 1, 2 do ", "", " end"},
		{"for in", "", "for i in x do ", "", " end"},
		{"neg", "x = ", "- ", "1", ""},
		{"not", "x = ", "not ", "x", ""},
		{"len", "x = ", "#", "x", ""},
		{"bnot", "x = ", "~", "x", ""},
		{"concat", "x = ", "a .. ", "a", ""},
		{"concat constants", "x = ", "'a' .. ", "'a'", ""},
		{"pow", "x = ", "2 ^ ", "2", ""},
		{"call", "x = ", "f(", "1", ")"},
		{"call stat", "", "f(", "1", ")"},
		{"call table", "x = ", "f{", "1", "}"},
		{"method", "x = ", "a:b(", "1", ")"},
		{"index", "x = ", "a[", "1", "]"},
		{"right operand", "x = ", "a + (", "1", ")"},
		{"growing priority", "x = ", "a or b and c < d | e ~ f & g << h .. i + j * -k ^ (", "1", ")"},
	} {
		t.Run(c.name, func(t *testing.T) {
			head := c.prefix + strings.Repeat(c.open, depth)
			for _, src := range []string{head, head + c.mid + strings.Repeat(c.close, depth)} {
				if got := parseResult(src); got == "" {
					t.Error("accepted, want an error")
				} else if strings.HasPrefix(got, "PANIC") || strings.HasPrefix(got, "BAD") {
					t.Errorf("%.300s", got)
				} else if want := deepError(c.name); got != want {
					t.Errorf("got %.300q, want %q", got, want)
				}
			}
			if got := parseResult("x = 1"); got != "" {
				t.Errorf("after deep nesting: %s", got)
			}
		})
	}
}

func deepError(name string) string {
	switch name {
	case "for":
		return "x:1: too many local variables (limit is 200) in main function near 'for'"
	case "for in":
		return "x:1: too many local variables (limit is 200) in main function near 'do'"
	case "call table":
		return "x:1: too many registers (limit is 255) in main function near '{'"
	case "method":
		return "x:1: too many registers (limit is 255) in main function near '('"
	}
	return "C stack overflow"
}

func TestLongFlat(t *testing.T) {
	defer debug.SetMaxStack(debug.SetMaxStack(64 << 20))
	const n = 100000
	rep := strings.Repeat
	for name, src := range map[string]string{
		"add":        "x = a" + rep(" + a", n),
		"compare":    "x = a" + rep(" < a", n),
		"and":        "x = a" + rep(" and a", n),
		"field":      "x = a" + rep(".b", n),
		"index":      "x = a" + rep("[b]", n),
		"call":       "f" + rep("()", n),
		"method":     "f" + rep(":g()", n),
		"statements": rep("x = 1 ", n),
		"locals":     rep("do local a = 1 end ", 30000),
		"semicolons": rep(";", n),
		"table":      "x = {" + rep("a,", n) + "}",
		"functions":  rep("function f(a) return a end ", n/2),
		"newlines":   rep("\n", n) + "x = 1",
	} {
		t.Run(name, func(t *testing.T) {
			if got := parseResult(src); got != "" {
				t.Errorf("%.300s", got)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	for _, name := range []string{"errors.txt", "valid.txt"} {
		for _, c := range loadCases(f, name) {
			if len(c.src) < 2000 {
				f.Add([]byte(c.src))
			}
		}
	}
	f.Add([]byte(benchChunk(0)))
	f.Fuzz(func(t *testing.T, src []byte) {
		if got := parseResult(string(src)); strings.HasPrefix(got, "PANIC") || strings.HasPrefix(got, "BAD") {
			t.Errorf("%q: %s", src, got)
		}
	})
}

func TestRandomBytes(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	base := benchChunk(1)
	for range 20000 {
		b := make([]byte, rng.Intn(80))
		if rng.Intn(2) == 0 {
			rng.Read(b)
		} else {
			at := rng.Intn(len(base) - len(b))
			copy(b, base[at:])
			for i := 0; i < len(b); i += 1 + rng.Intn(20) {
				b[i] = byte(rng.Intn(256))
			}
		}
		if got := parseResult(string(b)); strings.HasPrefix(got, "PANIC") || strings.HasPrefix(got, "BAD") {
			t.Fatalf("%q: %s", b, got)
		}
	}
}
