package syntax

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func lexTestCatch(f func()) (err *Error) {
	defer func() {
		if r := recover(); r != nil {
			err = r.(*Error)
		}
	}()
	f()
	return nil
}

func lexTestDump(src string, peek bool) string {
	var in interner
	in.init(0)
	var l lexer
	l.init("x", src, &in)
	var b strings.Builder
	err := lexTestCatch(func() {
		for {
			var ahead token
			if peek {
				ahead = l.peek()
			}
			l.next()
			if peek && l.tok != ahead {
				panic("peek and next differ")
			}
			fmt.Fprintf(&b, "%s", l.tok.text())
			switch l.tok {
			case tName, tString:
				fmt.Fprintf(&b, "=%q", in.strings[l.str])
			case tInt:
				fmt.Fprintf(&b, "=%d", int64(l.num))
			case tFloat:
				fmt.Fprintf(&b, "=%v", math.Float64frombits(l.num))
			}
			fmt.Fprintf(&b, "@%d ", l.line)
			if l.tok == tEOF {
				return
			}
		}
	})
	if err != nil {
		fmt.Fprintf(&b, "!%d: %s", err.Line, err.Msg)
	}
	return strings.TrimSpace(b.String())
}

func TestLexTokens(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"", "<eof>@1"},
		{"local function f1_(...) end", `local@1 function@1 <name>="f1_"@1 (@1 ...@1 )@1 end@1 <eof>@1`},
		{"and break do else elseif end false for function goto if in local nil not or repeat return then true until while",
			"and@1 break@1 do@1 else@1 elseif@1 end@1 false@1 for@1 function@1 goto@1 if@1 in@1 local@1 nil@1 not@1 or@1 repeat@1 return@1 then@1 true@1 until@1 while@1 <eof>@1"},
		{"+-*/ // %^#&~|<<>>== ~=<=>=< >=()", "+@1 -@1 *@1 /@1 //@1 %@1 ^@1 #@1 &@1 ~@1 |@1 <<@1 >>@1 ==@1 ~=@1 <=@1 >=@1 <@1 >=@1 (@1 )@1 <eof>@1"},
		{"{}[]:::;:,......=", "{@1 }@1 [@1 ]@1 ::@1 :@1 ;@1 :@1 ,@1 ...@1 ...@1 =@1 <eof>@1"},
		{"a..b.c", `<name>="a"@1 ..@1 <name>="b"@1 .@1 <name>="c"@1 <eof>@1`},
		{"\r\n a\n\rb\r\rc", `<name>="a"@2 <name>="b"@3 <name>="c"@5 <eof>@5`},
		{"--x\n--[[\n]] a --[==[ ]] ]=]\n]==]b--[=x\n--", `<name>="a"@3 <name>="b"@4 <eof>@5`},
		{"[[\r\na\r\nb\rc\n\r]][==[]]]=]==]", `<string>="a\nb\nc\n"@5 <string>="]]]="@5 <eof>@5`},
		{`"end" end "a'b" 'c"\'d' '\z  ` + "\n" + `  x\` + "\r\n" + `y'`, `<string>="end"@1 end@1 <string>="a'b"@1 <string>="c\"'d"@1 <string>="x\ny"@3 <eof>@3`},
		{"_ENV end_ End", `<name>="_ENV"@1 <name>="end_"@1 <name>="End"@1 <eof>@1`},
		{"a[b[1]]", `<name>="a"@1 [@1 <name>="b"@1 [@1 <integer>=1@1 ]@1 ]@1 <eof>@1`},
		{"9223372036854775807 9223372036854775808 999999999999999999 0xffffffffffffffff .5 3. 0x.8p1", "<integer>=9223372036854775807@1 <number>=9.223372036854776e+18@1 <integer>=999999999999999999@1 <integer>=-1@1 <number>=0.5@1 <number>=3@1 <number>=1@1 <eof>@1"},
	} {
		for _, peek := range []bool{false, true} {
			if got := lexTestDump(c.src, peek); got != c.want {
				t.Errorf("%q (peek=%v)\n got %s\nwant %s", c.src, peek, got, c.want)
			}
		}
	}
}

func TestLexPeek(t *testing.T) {
	var in interner
	in.init(0)
	var l lexer
	l.init("x", "a\nb \"c\"\n= 5", &in)
	l.next()
	if l.peek() != tName || l.peek() != tName || l.tok != tName || l.line != 1 || in.strings[l.str] != "a" { //nolint:staticcheck // verify peek is idempotent
		t.Fatalf("peek changed current token: %v line %d", l.tok, l.line)
	}
	if err := lexTestCatch(func() { l.fail("m") }); err.Msg != "m near 'a'" || err.Line != 1 {
		t.Errorf("fail after peek: %+v", err)
	}
	l.next()
	if l.lastLine != 1 || l.line != 2 || in.strings[l.str] != "b" {
		t.Errorf("next: lastLine=%d line=%d", l.lastLine, l.line)
	}
}

func TestLexErrorEOF(t *testing.T) {
	for src, want := range map[string]bool{`"abc`: true, "[[abc": true, "--[[": true, `"\`: true, "\"a\n": false, `"\x`: false, "3x": false} {
		var in interner
		in.init(0)
		var l lexer
		l.init("x", src, &in)
		if err := lexTestCatch(l.next); err == nil || err.EOF != want {
			t.Errorf("%q: %+v, want EOF=%v", src, err, want)
		}
	}
}

func TestIntern(t *testing.T) {
	var in interner
	in.init(0)
	if in.add("") != 0 || in.add("_ENV") != strEnv {
		t.Fatal("unexpected initial string IDs")
	}
	ids := map[string]StrID{}
	for round := range 2 {
		for i := range 20000 {
			s := strings.Repeat("k", i%40) + strconv.Itoa(i)
			id := in.add(s)
			if round == 1 && id != ids[s] || in.strings[id] != s {
				t.Fatalf("id for %q = %d", s, id)
			}
			ids[s] = id
		}
	}
	if len(in.strings) != 20002 {
		t.Errorf("count %d, want 20002", len(in.strings))
	}
	for k := tAnd; k <= tWhile; k++ {
		if _, got := in.addName(k.text()); got != k {
			t.Errorf("keyword %s got %s", k.text(), got.text())
		}
		if id := in.add(k.text()); in.strings[id] != k.text() {
			t.Errorf("string %q", k.text())
		}
	}
}

func TestParseNumberRejects(t *testing.T) {
	for _, s := range []string{"", ".", "0x", "0x.", "1e", "1e+", "inf", "nan", "Infinity", "1_0", "0x1_0", "0b1", "0o7", "+1", "-1", " 1", "1 ", "0x1p", "0x.p1", "1..2", "0x1e+1", "1p3", "1.e", "0x1.8.1", "1f"} {
		if _, _, ok := parseNumber(s, nil); ok {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestLexNoAlloc(t *testing.T) {
	src := strings.Repeat("local abc = def.ghi + 12 * 3.5 == 'str' -- c\n [[long]] while end\n", 50)
	var in interner
	in.init(0)
	var l lexer
	run := func() {
		l.init("x", src, &in)
		for l.next(); l.tok != tEOF; l.next() {
		}
	}
	run()
	if n := testing.AllocsPerRun(10, run); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

const lexTestLua = `
local function hex(s) return (s:gsub(".", function(c) return string.format("%02x", c:byte()) end)) end
local function unhex(s) return (s:gsub("..", function(h) return string.char(tonumber(h, 16)) end)) end
for line in io.lines() do
  local name, src = line:match("^x(%x*) x(%x*)$")
  local f, e = load(unhex(src), unhex(name), "t")
  local r
  if not f then r = "E" .. e
  else
    local ok, v = pcall(f)
    if not ok then r = "R"
    elseif math.type(v) == "integer" then r = "I" .. string.format("%d", v)
    elseif math.type(v) == "float" then r = "F" .. string.format("%016x", (string.unpack("<I8", string.pack("<d", v))))
    elseif type(v) == "string" then r = "S" .. v
    else r = "O" end
  end
  print("x" .. hex(r))
end`

func lexTestRunLua(t *testing.T, cases [][2]string) []string {
	bin, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 not found")
	}
	var in bytes.Buffer
	for _, c := range cases {
		fmt.Fprintf(&in, "x%x x%x\n", c[0], c[1])
	}
	cmd := exec.Command(bin, "-e", lexTestLua)
	cmd.Stdin = &in
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lua5.5: %v\n%s", err, out)
	}
	var res []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		b, err := hex.DecodeString(strings.TrimPrefix(sc.Text(), "x"))
		if err != nil {
			t.Fatal(err)
		}
		res = append(res, string(b))
	}
	if len(res) != len(cases) {
		t.Fatalf("got %d results for %d cases", len(res), len(cases))
	}
	return res
}

func lexTestReturn(src string) (res string, ok bool) {
	ok = true
	err := lexTestCatch(func() {
		var in interner
		in.init(0)
		var l lexer
		l.init("x", src, &in)
		l.next()
		l.next()
		switch l.tok {
		case tString:
			res = "S" + in.strings[l.str]
		case tInt:
			res = "I" + strconv.FormatInt(int64(l.num), 10)
		case tFloat:
			res = fmt.Sprintf("F%016x", l.num)
		case tOther, tDot, tConcat, tAssign, tRBracket:
			l.fail("unexpected symbol")
		default:
			ok = false
			return
		}
		l.next()
		switch l.tok {
		case tEOF:
		case tName, tString, tInt, tFloat, tOther, tAssign, tRBracket, tDot, tEnd, tWhile, tEllipsis, tDColon:
			l.fail("<eof> expected")
		default:
			ok = false
		}
	})
	if err != nil {
		res = fmt.Sprintf("Ex:%d: %s", err.Line, err.Msg)
	}
	return res, ok
}

func lexTestCompare(t *testing.T, srcs []string) {
	t.Helper()
	var cases [][2]string
	var got []string
	errs := 0
	for _, s := range srcs {
		s = "return " + s
		if g, ok := lexTestReturn(s); ok {
			cases = append(cases, [2]string{"=x", s})
			got = append(got, g)
			if g[0] == 'E' {
				errs++
			}
		}
	}
	bad := 0
	for i, want := range lexTestRunLua(t, cases) {
		if got[i] != want {
			if bad++; bad <= 20 {
				t.Errorf("%q\n got %q\nwant %q", cases[i][1], got[i], want)
			}
		}
	}
	t.Logf("compared %d (%d errors), mismatches %d", len(cases), errs, bad)
}

func lexTestRandom(n, maxLen int, wrap [2]string, parts []string) []string {
	r := rand.New(rand.NewPCG(1, 2))
	out := make([]string, n)
	for i := range out {
		var b strings.Builder
		b.WriteString(wrap[0])
		for range r.IntN(maxLen + 1) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		if r.IntN(8) != 0 {
			b.WriteString(wrap[1])
		}
		out[i] = b.String()
	}
	return out
}

func TestLexStringsLikeLua(t *testing.T) {
	parts := []string{"a", "g", "Z", " ", "0", "7", "\\", "\\n", "\\t", "\\a\\b\\f\\r\\v", "\\\\", "\\\"", "\\'", "'", "\\x4", "\\x41", "\\xfF", "\\x", "\\0", "\\65", "\\255", "\\256", "\\9",
		"\\z", "\\z \t\r\n\v\f", "\\\n", "\\\r", "\\\r\n", "\\\n\r", "\\u{41}", "\\u{7FF}", "\\u{800}", "\\u{FFFF}", "\\u{10000}", "\\u{1FFFFF}", "\\u{200000}", "\\u{3FFFFFF}", "\\u{4000000}", "\\u{7FFFFFFF}", "\\u{80000000}", "\\u{", "\\u", "\\q", "}", "é", "\x00", "\x01", "\x7f", "\xff"}
	srcs := lexTestRandom(30000, 6, [2]string{`"`, `"`}, parts)
	srcs = append(srcs, lexTestRandom(5000, 5, [2]string{`"`, `"`}, append(parts, "\n", "\r", "\"", "\"1"))...)
	for c := range 256 {
		srcs = append(srcs, "'\\"+string([]byte{byte(c)})+"'", "'"+string([]byte{byte(c)})+"'")
	}
	lexTestCompare(t, srcs)
}

func TestLexLongStringsLikeLua(t *testing.T) {
	parts := []string{"a", "]", "=", "]]", "]=]", "]==]", "[", "[[", "\n", "\r", "\r\n", "\n\r", "\\n", "\"", "\x00", "--"}
	for _, w := range [][2]string{{"[[", "]]"}, {"[=[", "]=]"}, {"[==[", "]==]"}, {"[=", "]=]"}, {"--[[", "]] 5"}, {"--[=[", "]=]5"}, {"--[=", "\n5"}, {"1 [[", "]]"}, {"1 [=[", "]=]"}} {
		lexTestCompare(t, lexTestRandom(3000, 7, w, parts))
	}
}

func TestLexNumbersLikeLua(t *testing.T) {
	dec := []string{"0", "1", "9", "5", "123", "922337203685477580", "7", "8", ".", "e", "E", "+", "-", "x", "f", "_", "p", "00000"}
	hexa := []string{"0", "1", "8", "f", "A", "ffffffff", "0000000000", ".", "p", "P", "+", "-", "1", "g", "_", "e", "7"}
	lexTestCompare(t, lexTestRandom(20000, 5, [2]string{"1", ""}, dec))
	lexTestCompare(t, lexTestRandom(10000, 5, [2]string{".", ""}, dec))
	lexTestCompare(t, lexTestRandom(30000, 6, [2]string{"0x", ""}, hexa))
	lexTestCompare(t, lexTestRandom(3000, 5, [2]string{".0x", ""}, hexa))
	r := rand.New(rand.NewPCG(3, 4))
	var srcs []string
	for range 20000 {
		srcs = append(srcs,
			fmt.Sprintf("%d.%de%d", r.Uint64(), r.Uint64(), r.IntN(700)-350),
			fmt.Sprintf("0x%x.%xp%d", r.Uint64()>>r.IntN(64), r.Uint64(), r.IntN(2300)-1150),
			strconv.FormatUint(r.Uint64(), 10))
	}
	srcs = append(srcs, "1e400", "1e-400", "0x1p99999", "0x1p-1074", "0x1p-1075", "0x1.8p-1075", "0x1.00000000000008", "0x1.000000000000080000000001",
		"0x"+strings.Repeat("f", 300)+"p-1200", "0x"+strings.Repeat("0", 400)+"1.8", "0."+strings.Repeat("0", 400)+"1e401", strings.Repeat("9", 400), "0x1p99999999999999999999", "1e-99999999999999999999")
	lexTestCompare(t, srcs)
}

func TestLexMiscLikeLua(t *testing.T) {
	var srcs []string
	for c := range 256 {
		s := string([]byte{byte(c)})
		srcs = append(srcs, s, "1 "+s, "1"+s, "1\n"+s+"\n", "'a'"+s+"b")
	}
	parts := []string{"1", "2.5", "'a'", " ", "\n", "\r\n", "--", "--[[", "]]", "[[", "]", "=", ".", "..", "...", "end", "abc", "::", "@", "$", "\v", "\f", "~", "!", "'\\65'"}
	srcs = append(srcs, lexTestRandom(30000, 7, [2]string{"", ""}, parts)...)
	lexTestCompare(t, srcs)
}

func TestChunkIDLikeLua(t *testing.T) {
	names := []string{"=", "@", "", "\n", "a\nb", "a\rb", "a\x00b", "=a\x00b", "@a\x00b", "=a\nb", "@a\nb", "\x00"}
	for n := 35; n < 75; n++ {
		s := strings.Repeat("abcdefghij", 10)[:n]
		names = append(names, s, "="+s, "@"+s, s+"\n", s+"\nx", "\n"+s, s[:20]+"\n"+s)
	}
	var cases [][2]string
	for _, n := range names {
		cases = append(cases, [2]string{n, "@"})
	}
	for i, want := range lexTestRunLua(t, cases) {
		if got := "E" + ChunkID(names[i]) + ":1: unexpected symbol near '@'"; got != want {
			t.Errorf("%q\n got %q\nwant %q", names[i], got, want)
		}
	}
	t.Logf("compared %d", len(cases))
}

func BenchmarkLexerOnly(b *testing.B) {
	src := strings.Repeat(`-- comment line here
local function update(self, dt, count)
  local x, y = self.position.x + dt * 10, self.position["y"] - 0.5
  if x >= 100 and not self.done then
    self.items[#self.items + 1] = { name = "item", value = count, "a\n" }
    return x // 2, y .. "suffix"
  end
end
`, 500)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		var in interner
		in.init(256)
		var l lexer
		l.init("x", src, &in)
		for l.next(); l.tok != tEOF; l.next() {
		}
	}
}
