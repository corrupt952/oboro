package utf8x

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const oracle = `
local function err(e)
  e = tostring(e)
  if e:find("invalid UTF-8 code", 1, true) then return "E:invalid" end
  if e:find("initial position is a continuation byte", 1, true) then return "E:cont" end
  return "E:" .. e
end
local function ret(ok, ...)
  if not ok then return err((...)) end
  local t = table.pack(...)
  for i = 1, t.n do t[i] = tostring(t[i]) end
  return table.concat(t, " ")
end
local iter = utf8.codes("")
local iterlax = utf8.codes("", true)
local ops = {
  char = function(s, a) return (utf8.char(a):gsub(".", function(c) return ("%02x"):format(c:byte()) end)) end,
  codepoint = function(s, a, b, lax) return ret(pcall(utf8.codepoint, s, a, b, lax)) end,
  len = function(s, a, b, lax) return ret(pcall(utf8.len, s, a, b, lax)) end,
  offset = function(s, a, b) return ret(pcall(utf8.offset, s, a, b)) end,
  iter = function(s, a, b, lax) return ret(pcall(lax and iterlax or iter, s, a)) end,
  codes = function(s, a, b, lax)
    local t = {}
    local ok, e = pcall(function()
      for p, c in utf8.codes(s, lax) do t[#t + 1] = p .. ":" .. c end
    end)
    if not ok then t[#t + 1] = err(e) end
    return table.concat(t, " ")
  end,
}
for l in io.lines(arg[1]) do
  local op, lax, a, b, hex = l:match("^(%a+) (%d) (%S+) (%S+) (%x*)$")
  local s = hex:gsub("%x%x", function(h) return string.char(tonumber(h, 16)) end)
  io.write(ops[op](s, math.tointeger(a), math.tointeger(b), lax == "1"), "\n")
end
`

type diffCase struct {
	op   string
	s    string
	a, b int64
	lax  bool
}

func (c diffCase) String() string {
	lax := 0
	if c.lax {
		lax = 1
	}
	return fmt.Sprintf("%s %d %d %d %x", c.op, lax, c.a, c.b, c.s)
}

func errName(err error) string {
	switch err.Error() {
	case "invalid UTF-8 code":
		return "E:invalid"
	case "initial position is a continuation byte":
		return "E:cont"
	}
	return "E:" + err.Error()
}

func (c diffCase) run() string {
	switch c.op {
	case "char":
		return fmt.Sprintf("%x", AppendRune(nil, uint32(c.a)))
	case "codepoint":
		var out []string
		for p := int(c.a - 1); p < int(c.b); {
			code, size, ok := Decode(c.s, p, !c.lax)
			if !ok {
				return "E:invalid"
			}
			out = append(out, strconv.Itoa(int(code)))
			p += size
		}
		return strings.Join(out, " ")
	case "len":
		n, bad := Len(c.s, int(c.a-1), int(c.b), !c.lax)
		if bad >= 0 {
			return fmt.Sprintf("nil %d", bad+1)
		}
		return strconv.Itoa(n)
	case "offset":
		pos, ok, err := Offset(c.s, c.a, int(c.b-1))
		switch {
		case err != nil:
			return errName(err)
		case !ok:
			return "nil"
		}
		return strconv.Itoa(pos + 1)
	case "iter":
		i := int(c.a)
		if i != 0 || c.s == "" || !IsCont(c.s[0]) {
			if i != math.MinInt {
				i--
			}
		}
		pos, code, done, err := Next(c.s, i, !c.lax)
		switch {
		case err != nil:
			return errName(err)
		case done:
			return ""
		}
		return fmt.Sprintf("%d %d", pos+1, code)
	case "codes":
		var out []string
		for i := -1; ; {
			pos, code, done, err := Next(c.s, i, !c.lax)
			if err != nil {
				out = append(out, errName(err))
			}
			if err != nil || done {
				return strings.Join(out, " ")
			}
			out = append(out, fmt.Sprintf("%d:%d", pos+1, code))
			i = pos
		}
	}
	panic(c.op)
}

func randString(r *rand.Rand, max int) string {
	var b []byte
	for n := r.Intn(max + 1); len(b) < n; {
		switch k := r.Intn(20); {
		case k < 6:
			for range 1 + r.Intn(12) {
				b = append(b, byte(r.Intn(0x80)))
			}
		case k < 14:
			b = AppendRune(b, randCode(r))
		case k < 15:
			e := AppendRune(nil, randCode(r))
			b = append(b, e[:r.Intn(len(e))+1]...)
		case k < 16:
			e := AppendRune(nil, randCode(r))
			e[r.Intn(len(e))] = byte(r.Intn(256))
			b = append(b, e...)
		case k < 17:
			lead := []string{"\xC0", "\xC1", "\xC2", "\xE0\x9F", "\xE0\xA0", "\xF0\x8F", "\xF0\x90", "\xF4\x8F", "\xF4\x90",
				"\xED\x9F", "\xED\xA0", "\xF8\x87", "\xF8\x88", "\xFC\x83", "\xFC\x84", "\xFD\xBF", "\xFE\xBF", "\xFF\xBF"}
			b = append(b, lead[r.Intn(len(lead))]...)
			for range r.Intn(6) {
				b = append(b, byte(0x80+r.Intn(0x40)))
			}
		case k < 18:
			b = append(b, byte(0x80+r.Intn(0x40)))
		default:
			b = append(b, byte(r.Intn(256)))
		}
	}
	return string(b)
}

func randCode(r *rand.Rand) uint32 {
	limits := []uint32{0x7F, 0x7FF, 0xD7FF, 0xDFFF, 0xFFFF, 0x10FFFF, 0x1FFFFF, 0x3FFFFFF, MaxCode - 1}
	if r.Intn(4) == 0 {
		return limits[r.Intn(len(limits))] + uint32(r.Intn(2))
	}
	bits := 31
	if r.Intn(4) != 0 {
		bits = 20
	}
	return uint32(r.Int63()) & (1<<(1+r.Intn(bits)) - 1)
}

var extremeN = []int64{math.MinInt64, math.MinInt64 + 1, -1 << 32, 1 << 32, math.MaxInt64 - 1, math.MaxInt64}

func compare(t *testing.T, lua string, cases []diffCase) (bad int) {
	t.Helper()
	dir := t.TempDir()
	script, input := filepath.Join(dir, "oracle.lua"), filepath.Join(dir, "cases")
	var in bytes.Buffer
	for _, c := range cases {
		in.WriteString(c.String())
		in.WriteByte('\n')
	}
	if err := os.WriteFile(script, []byte(oracle), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, in.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd := exec.Command(lua, script, input)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("lua5.5: %v\n%s", err, &stderr)
	}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 1<<20)
	n := 0
	for ; sc.Scan(); n++ {
		if got := cases[n].run(); got != sc.Text() {
			if bad++; bad <= 10 {
				t.Errorf("%v (%q):\n got %q\nwant %q", cases[n], cases[n].s, got, sc.Text())
			}
		}
	}
	if n != len(cases) {
		t.Fatalf("%d answers for %d cases", n, len(cases))
	}
	return bad
}

func TestDifferential(t *testing.T) {
	lua, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 not found")
	}

	count := map[string]int{}
	total, bad := 0, 0
	var cases []diffCase
	flush := func() {
		bad += compare(t, lua, cases)
		total += len(cases)
		cases = cases[:0]
	}
	add := func(c diffCase) {
		cases = append(cases, c)
		count[c.op]++
		if len(cases) == 50000 {
			flush()
		}
	}
	every := func(s string) {
		l := int64(len(s))
		for _, lax := range []bool{false, true} {
			add(diffCase{op: "codes", s: s, lax: lax})
			for i := int64(1); i <= l+1; i++ {
				for j := i - 1; j <= l; j++ {
					add(diffCase{"len", s, i, j, lax})
					add(diffCase{"codepoint", s, i, j, lax})
				}
			}
			for i := int64(-2); i <= l+2; i++ {
				add(diffCase{"iter", s, i, 0, lax})
			}
			for _, i := range extremeN {
				add(diffCase{"iter", s, i, 0, lax})
			}
		}
		for i := int64(1); i <= l+1; i++ {
			for n := -l - 2; n <= l+2; n++ {
				add(diffCase{"offset", s, n, i, false})
			}
			for _, n := range extremeN {
				add(diffCase{"offset", s, n, i, false})
			}
		}
	}

	for _, s := range []string{
		"", "\x00", "a", "abc", "\x80", "\x80\x80b", "a\x80", "a\x80b", "é", "é\x80", "é\x80b", "aé€😀z",
		"\xC0\x80", "\xC1\xBF", "\xE0\x9F\xBF", "\xF0\x8F\xBF\xBF", "\xF8\x87\xBF\xBF\xBF", "\xFC\x83\xBF\xBF\xBF\xBF",
		"\xED\x9F\xBF", "\xED\xA0\x80", "\xED\xBF\xBF", "\xEE\x80\x80", "\xF4\x8F\xBF\xBF", "\xF4\x90\x80\x80",
		"\xF7\xBF\xBF\xBF", "\xF8\x88\x80\x80\x80", "\xFC\x84\x80\x80\x80\x80", "\xFD\xBF\xBF\xBF\xBF\xBF",
		"\xFE\xBF\xBF\xBF\xBF\xBF\xBF", "\xFF\xBF\xBF\xBF\xBF\xBF\xBF\xBF",
		"a\xC3", "a\xE2\x82", "a\xF0\x9F\x98", "a\xF8\x88\x80\x80", "a\xFC\x84\x80\x80\x80", "\xC3a", "\xE2\x82a", "\xFF", "a\xFF",
		"12345678", "123456789", "1234567é", "12345678\x80", "\x80\x80\x80\x80\x80\x80\x80\x80\x80\x80",
	} {
		every(s)
	}
	for a := range 256 {
		for b := range 256 {
			s := string([]byte{byte(a), byte(b)})
			add(diffCase{op: "codes", s: s, lax: true})
			add(diffCase{"len", s, 1, 2, b&1 == 0})
		}
	}
	for shift := range 31 {
		for _, d := range []int64{-1, 0, 1} {
			add(diffCase{op: "char", a: 1<<shift + d})
		}
	}
	add(diffCase{op: "char", a: MaxCode})

	r := rand.New(rand.NewSource(54))
	for range 200 {
		every(randString(r, 8))
	}
	for range 100000 {
		s := randString(r, 60)
		l := len(s)
		lax := r.Intn(2) == 0
		i := int64(1 + r.Intn(l+1))
		j := i - 1 + int64(r.Intn(l+2-int(i)))
		add(diffCase{op: "char", a: int64(randCode(r))})
		add(diffCase{op: "codes", s: s, lax: lax})
		add(diffCase{"len", s, 1, int64(l), lax})
		add(diffCase{"len", s, i, j, lax})
		add(diffCase{"codepoint", s, i, min(j, i+int64(r.Intn(8))), lax})
		add(diffCase{"iter", s, int64(r.Intn(l + 2)), 0, lax})
		n := int64(r.Intn(2*l+5) - l - 2)
		if r.Intn(20) == 0 {
			n = extremeN[r.Intn(len(extremeN))]
		}
		add(diffCase{"offset", s, n, i, false})
		add(diffCase{"offset", s, int64(-r.Intn(l + 2)), int64(l + 1), false})
	}
	flush()
	t.Logf("%d cases compared, %d mismatches: %v", total, bad, count)
}
