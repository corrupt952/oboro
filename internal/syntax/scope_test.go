package syntax

import (
	"fmt"
	"math/rand"
	"os/exec"
	"strings"
	"testing"
)

type mini struct {
	*parser
	uses []NodeID
}

func parseMini(src string) (t *Tree, uses []NodeID, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			err = fmt.Errorf("%s:%d: %s", e.Chunk, e.Line, e.Msg)
		}
	}()
	var in interner
	in.init(16)
	t = &Tree{Chunk: "x", Nodes: make([]Node, 1), Extra: make([]uint32, 1)}
	p := &parser{t: t}
	p.lexer.init("x", src, &in)
	m := &mini{parser: p}
	m.next()
	m.openFunc(0)
	m.setVararg()
	m.block()
	if m.tok != tEOF {
		m.fail("'<eof>' expected")
	}
	m.closeFunc(m.line, 0, 0)
	t.Strings = in.strings
	return t, m.uses, nil
}

func (m *mini) accept(k token) bool {
	if m.tok == k {
		m.next()
		return true
	}
	return false
}
func (m *mini) want(k token) {
	if !m.accept(k) {
		m.fail("'" + k.text() + "' expected")
	}
}
func (m *mini) name() StrID {
	if m.tok != tName {
		m.fail("<name> expected")
	}
	s := m.str
	m.next()
	return s
}
func (m *mini) use() NodeID {
	line := m.line
	n := m.resolve(m.name(), line)
	m.uses = append(m.uses, n)
	return n
}
func (m *mini) blockEnd() bool {
	return m.tok == tEOF || m.tok == tEnd || m.tok == tElse || m.tok == tElseif
}
func (m *mini) block() {
	for !m.blockEnd() && m.tok != tUntil {
		if m.tok == tReturn {
			m.next()
			if !m.blockEnd() && m.tok != tUntil && m.tok != tSemi {
				m.exprs()
			}
			m.accept(tSemi)
			return
		}
		m.stat()
	}
}
func (m *mini) scoped(loop bool) { m.openBlock(loop); m.block(); m.closeBlock() }
func (m *mini) exprs() {
	m.expr()
	for m.accept(tComma) {
		m.expr()
	}
}

func (m *mini) expr() NodeID {
	n := m.simple()
	for m.accept(tPlus) {
		m.simple()
		n = 0
	}
	return n
}
func (m *mini) simple() NodeID {
	line := m.line
	switch m.tok {
	case tNil:
		m.next()
		return m.add(KindNil, 0, line, 0, 0, 0)
	case tTrue:
		m.next()
		return m.add(KindTrue, 0, line, 0, 0, 0)
	case tInt:
		v := m.num
		m.next()
		return m.add(KindInt, 0, line, uint32(v), uint32(v>>32), 0)
	case tString:
		v := m.str
		m.next()
		return m.add(KindString, 0, line, uint32(v), 0, 0)
	case tEllipsis:
		if !m.isVararg() {
			m.fail("cannot use '...' outside a vararg function")
		}
		m.next()
		return 0
	case tFunction:
		m.next()
		m.body(false, m.line)
		return 0
	}
	if m.tok != tName {
		m.fail("unexpected symbol")
	}
	n := m.suffix()
	if k := m.t.Nodes[n].Kind; k < KindNil || k > KindString {
		return 0
	}
	return n
}
func (m *mini) suffix() NodeID {
	n := m.use()
	for {
		switch m.tok {
		case tDot:
			m.next()
			n = m.add(KindField, 0, m.line, uint32(n), uint32(m.name()), 0)
		case tLParen:
			m.next()
			if m.tok != tRParen {
				m.exprs()
			}
			m.want(tRParen)
			n = m.add(KindCall, 0, m.line, uint32(n), 0, 0)
		default:
			return n
		}
	}
}
func (m *mini) body(self bool, line int32) {
	m.openFunc(line)
	if self {
		m.activate(m.declare(m.lexIn.add("self"), AttrNone))
	}
	m.want(tLParen)
	var ps []LocalID
	for m.tok != tRParen {
		if m.accept(tEllipsis) {
			m.setVararg()
			break
		}
		ps = append(ps, m.declare(m.name(), AttrNone))
		if !m.accept(tComma) {
			break
		}
	}
	for _, id := range ps {
		m.activate(id)
	}
	m.want(tRParen)
	m.block()
	end := m.line
	m.want(tEnd)
	m.closeFunc(end, 0, 0)
}
func (m *mini) stat() {
	line := m.line
	switch m.tok {
	case tSemi:
		m.next()
	case tDo:
		m.next()
		m.scoped(false)
		m.want(tEnd)
	case tWhile:
		m.next()
		m.expr()
		m.want(tDo)
		m.scoped(true)
		m.want(tEnd)
	case tRepeat:
		m.next()
		m.openBlock(true)
		m.openBlock(false)
		m.block()
		m.want(tUntil)
		m.expr()
		m.closeBlock()
		m.closeBlock()
	case tIf:
		m.next()
		m.expr()
		m.want(tThen)
		m.scoped(false)
		if m.accept(tElse) {
			m.scoped(false)
		}
		m.want(tEnd)
	case tFor:
		m.next()
		m.openBlock(true)
		v := m.name()
		var ids []LocalID
		if m.tok == tAssign {
			m.hide(3)
			ids = append(ids, m.declare(v, AttrNone))
			m.next()
		} else {
			m.hide(4)
			ids = append(ids, m.declare(v, AttrNone))
			for m.accept(tComma) {
				ids = append(ids, m.declare(m.name(), AttrNone))
			}
			m.want(tIn)
		}
		m.exprs()
		m.want(tDo)
		for _, id := range ids {
			m.activate(id)
		}
		m.scoped(false)
		m.closeBlock()
		m.want(tEnd)
	case tFunction:
		m.next()
		n := m.use()
		for m.accept(tDot) {
			n = m.add(KindField, 0, line, uint32(n), uint32(m.name()), 0)
		}
		self := m.accept(tColon)
		if self {
			n = m.add(KindField, 0, line, uint32(n), uint32(m.name()), 0)
		}
		m.body(self, line)
		m.assignTo(n)
	case tLocal:
		m.next()
		if m.accept(tFunction) {
			m.activate(m.declare(m.name(), AttrNone))
			m.body(false, m.line)
			return
		}
		var ids []LocalID
		for {
			id := m.declare(m.name(), AttrNone)
			if m.accept(tLt) {
				a := AttrConst
				if m.lexIn.strings[m.name()] == "close" {
					a = AttrClose
				}
				m.t.Locals[id].Attr = a
				m.want(tGt)
			}
			ids = append(ids, id)
			if !m.accept(tComma) {
				break
			}
		}
		var vals []NodeID
		if m.accept(tAssign) {
			vals = append(vals, m.expr())
			for m.accept(tComma) {
				vals = append(vals, m.expr())
			}
		}
		if last := ids[len(ids)-1]; len(vals) == len(ids) && m.t.Locals[last].Attr == AttrConst && vals[len(vals)-1] != 0 {
			m.inline(last, vals[len(vals)-1])
		}
		for _, id := range ids {
			m.activate(id)
		}
	case tBreak:
		m.next()
		m.addBreak(line)
	case tGoto:
		m.next()
		m.addGoto(m.name(), line)
	case tDColon:
		m.next()
		name := m.name()
		m.want(tDColon)
		for m.tok == tSemi || m.tok == tDColon {
			m.stat()
		}
		m.addLabel(name, line, m.blockEnd())
	default:
		n := m.suffix()
		if m.tok != tAssign && m.tok != tComma {
			if m.t.Nodes[n].Kind != KindCall {
				m.fail("syntax error")
			}
			return
		}
		for {
			if m.t.Nodes[n].Kind == KindCall {
				m.fail("syntax error")
			}
			m.assignTo(n)
			if !m.accept(tComma) {
				break
			}
			n = m.suffix()
		}
		m.want(tAssign)
		m.exprs()
	}
}

func scopeLocals(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "local v%d\n", i)
	}
	return b.String()
}

func scopeUpvals(n int, tail string) string {
	var b strings.Builder
	for k := range 2 {
		fmt.Fprintf(&b, "local function g%d()\n", k)
		for i := 1; i <= 150; i++ {
			fmt.Fprintf(&b, "local u%d\n", k*150+i)
		}
	}
	b.WriteString("return function()\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "x=u%d\n", i)
	}
	return b.String() + tail + " end end end"
}

var scopeSources = []string{
	"local x<const> =1\nx=2",
	"local x<const> =1; x=2",
	"local x<const> =f()\nx=2",
	"local x<close> =nil\nx=2",
	"local x<const> =1; x,y=2",
	"local x<const> =1; y,x=2",
	"local x<const> =1; y,x\n=2",
	"local x<const> =1; function x() end",
	"local x<const> =1; function x.y() end",
	"local x<const> =1; function x:y() end",
	"local x<const> =1; x.y=1",
	"local x<const> =f(); x()",
	"local x<const> =1; function g() x=2 end",
	"local x<const> =f(); function g() x\n=\n2 end",
	"local x<const> =f(); function g() function x() end end",
	"local x<const> =1; x,x=\n2",
	"local x<const> =1; local x; x=1",
	"local x<const> =1; x",
	"local x <const> =1; x y=2",
	"local x<const> = 1; x, y z",
	"local x<const> =1; for x=1,2 do x=3 end",
	"local x<const> = nil; x = 1",
	"local x<const> ='a'; x = 1",
	"local x <const>; x=1",
	"local x<const> =1; x=",
	"local x<const> =1; y.z,x,w w",
	"local x<const>, y = 1; x=1",
	"local x<const>,y<const> =1,2; y=1",
	"\nlocal x<const> =1\ndo x=1 end",
	"::a:: ::a::",
	"::a::\n::a::",
	"::a::\n::a:: ;",
	"::a::\n::a",
	"::a::\ndo ::a:: end",
	"do ::a:: end\n::a::",
	"::a::\nfunction f() ::a:: end",
	"\n::a::\n\ndo\n::a\n:: end",
	"::a:: ::b\n::a",
	"goto a",
	"goto a\n\n\n",
	"\ngoto a; x=1",
	"do goto a end x=1\n",
	"function f()\n goto a\n end",
	"function f() goto a end ::a::",
	"do goto a end\nlocal function f() ::a:: end",
	"break",
	"\nbreak\n\nx=1",
	"do break end x=1",
	"function f()\nbreak\nend\nx=1",
	"while 1 do function f() break end end",
	"while 1 do function f()\n break x=1 \nend end",
	"repeat break until 1",
	"if x then break end y=1",
	"if x then break\n else y=1 end",
	"break break",
	"goto a goto b",
	"do goto b end goto a",
	"goto a do goto b end",
	"goto a break",
	"break goto a",
	"do goto a\n break end",
	"if x then goto a end",
	"goto a; local x; ::a::",
	"goto a; local x; ::a:: ;;",
	"goto a; local x; ::a:: x=1",
	"goto a\nlocal x\n::a::\nx=1",
	"goto a; local x; ::a:: ::b::",
	"goto a; local x; ::a:: ::b:: x=1",
	"goto a; local x; ::a:: return",
	"goto a; local x; ::a:: do end",
	"do goto a; local x; ::a:: end",
	"do goto a; local x; ::a:: end x=1",
	"while 1 do goto a; local x; ::a:: end",
	"repeat goto a; local x; ::a:: until x",
	"repeat goto a; local x; ::a:: until 1",
	"repeat goto a; local x; ::a:: ; until x",
	"repeat goto a; local x; ::a:: ; ; ::b:: until 1",
	"repeat\ngoto a\nlocal x\n::a::\nuntil\n 1",
	"repeat do goto a end; local x; ::a:: until x",
	"repeat goto a; ::a:: until x",
	"repeat goto a; local x; x=1; ::a:: until x",
	"repeat goto a; do local x end ::a:: until x",
	"if y then goto a; local x; ::a:: end",
	"if y then goto a; local x; ::a:: else end",
	"function f() goto a; local x; ::a:: end",
	"for i=1,2 do goto a; local x; ::a:: end",
	"do goto a end; local x; ::a:: y=1",
	"do goto a end; local x; ::a::",
	"do do goto a end; local x end ::a:: y=1",
	"do goto a end; local x,y; ::a:: y=1",
	"goto a; local x; local y; ::a:: y=1",
	"local z; goto a; local x,y; ::a:: y=1",
	"goto a; local x<const> =1; ::a:: y=1",
	"goto a; local x<const> =1; local y; ::a:: y=1",
	"goto a; local function x() end ::a:: y=1",
	"::a:: local x; goto a",
	"do ::a:: end goto a",
	"do goto a ::a:: end goto a",
	"goto a; do ::a:: end",
	"::a:: do goto a end",
	"do ::a:: end; do goto a end\n",
	"goto a; goto b; local x; ::b:: ::a:: y=1",
	"goto a; goto b; local x; ::b:: y=1 ::a:: y=1",
	"goto a; goto b; local x; ::a:: y=1 ::b:: y=1",
	"goto a; local x; ::a:: goto b; local y ::b:: y=1",
	"goto a; local x; ::a:: y",
	"goto a; local x; ::a:: ::a::",
	"goto zz\ngoto a; local x; ::a:: y=1",
	"do goto a end\nlocal x\n::a::\ny=1\ngoto q",
	"while 1 do break; local x; end",
	"while 1 do break local x; x=1 end",
	"break; goto a; local x; ::a:: y=1",
	"::break::",
	"goto break",
	"goto continue; local x; ::continue:: ;\n",
	"if x then goto a; end local y; ::a:: ; y=1",
	"\ngoto a\n\n;::b::\ndo local x goto c end",
	"goto a; local _ENV; ::a:: x=1",
	"local _ENV<const> =1; x=1",
	"local _ENV<const> =1; return x",
	"local _ENV<const> =1; _ENV=1",
	"local _ENV<const> =nil; return x",
	"local _ENV<const> ='a'; return x",
	"local _ENV<const> ='a'; return function() return x end",
	"local _ENV<const> =true; x()",
	"local _ENV<const> =1; return function() x=1 end",
	"local _ENV<const> =1; return x.y",
	"local _ENV <const> =1; return _ENV",
	"local _ENV <const> =1; function x() end",
	"local _ENV<const> =1; do x,y=1 end",
	"return ...",
	"function f() return ... end",
	"local x<const> =1; x.y.z=1",
	"local x<const> =1\nfunction x()\nend\ny=1",
	"local _ENV<const> =nil; return x",
	"local _ENV<const> =1; return x",
	"local _ENV<const> =1; x=1",
	"local _ENV<const> ='a'; return len",
	"local _ENV<const> ='a'; return upper",
	"local _ENV<const> ='a'; upper()",
	"local _ENV<const> =1; x()",
	"local _ENV=nil; x=1",
	"local _ENV=nil; local y=_ENV.x",
	"f()=1",
	"f(),x=1",
	"x,f()=1",
	"local x<const> =1; f(),x=1",
	"local x <const> = 1\nx\n,\ny=1",
	"local x<const> =2; x.y=1",
	"local x<const> =2; return x.y",
	"while 1 do goto a end\n\n;",
	"goto a; repeat local x; until 1 ::a::",
}

func scopeLimitSources() []string {
	l := scopeLocals
	c := strings.ReplaceAll(l(200), "\n", "<const> =1\n")
	params := func(head string, n int) string { return "\n" + head + strings.Repeat("a,", n-1) + "a) end" }
	out := []string{
		l(200), l(201), l(201) + "x=1", l(200) + "local a=1", l(199) + "local a,b,c",
		c, c + "local z = 1", c + "local z <const> = 1",
		"\nfunction f()\n" + l(201) + "end", "do " + l(200) + " end " + l(200), "do " + l(200) + " end " + l(201),
		params("function f(", 200), params("function f(", 201), params("function q:f(", 199), params("function q:f(", 200),
		l(200) + "local function f() end", l(199) + "local function f() end",
		scopeUpvals(254, ""), scopeUpvals(255, ""), scopeUpvals(253, "u254=1"), scopeUpvals(254, "u255=1"), scopeUpvals(254, "local y = u255+1"),
		scopeUpvals(0, "\nreturn function()\n"+strings.SplitN(scopeUpvals(254, "u255=1"), "return function()\n", 2)[1]+" end"),
	}
	for n := 193; n <= 199; n++ {
		out = append(out, l(n)+"for i=1,2 do end", l(n)+"for i in x do end", l(n)+"for i,j in x do end", l(n)+"for i=1,2 do local z end")
	}
	return out
}

func scopeReference(t *testing.T, srcs []string) []string {
	t.Helper()
	bin, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 not found")
	}
	const script = `local all=io.read("a")
for s in all:gmatch("([^\0]*)\0") do local f,e=load(s,"=x"); io.write(f and "OK" or e,"\0") end`
	cmd := exec.Command(bin, "-e", script)
	cmd.Stdin = strings.NewReader(strings.Join(srcs, "\x00") + "\x00")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	r := strings.Split(string(out), "\x00")
	if len(r) != len(srcs)+1 {
		t.Fatalf("result count %d != %d", len(r)-1, len(srcs))
	}
	return r
}

func scopeCompare(t *testing.T, srcs []string) (ok, bad int) {
	t.Helper()
	want := scopeReference(t, srcs)
	fails := 0
	for i, src := range srcs {
		_, _, err := parseMini(src)
		got := "OK"
		if err != nil {
			got = err.Error()
			bad++
		} else {
			ok++
		}
		if got != want[i] {
			if len(src) > 600 {
				src = src[:100] + " ... " + src[len(src)-300:]
			}
			t.Errorf("%q\n got %s\nwant %s", src, got, want[i])
			if fails++; fails > 10 {
				t.FailNow()
			}
		}
	}
	return
}

func TestScopeMatchesLua(t *testing.T) {
	ok, bad := scopeCompare(t, append(scopeLimitSources(), scopeSources...))
	t.Logf("ok %d, errors %d", ok, bad)
}

func scopeRandomBlock(r *rand.Rand, b *strings.Builder, depth int) {
	for range 1 + r.Intn(6) {
		n := string(rune('a' + r.Intn(4)))
		switch k := r.Intn(18); {
		case k < 3:
			b.WriteString("goto " + n)
		case k < 6:
			b.WriteString("::" + n + "::")
		case k < 8:
			b.WriteString("local " + n)
		case k == 8:
			b.WriteString("local " + n + " <const> = 1")
		case k == 9:
			b.WriteString(";")
		case k == 10:
			b.WriteString("if x then break end")
		case k == 11 && r.Intn(3) == 0:
			b.WriteString(n + "=1")
		case k > 11 && depth > 0:
			f := [][2]string{{"do ", " end"}, {"while x do ", " end"}, {"repeat ", " until x"}, {"for i=1,2 do ", " end"}, {"if x then ", " end"}, {"local function f() ", " end"}}[k-12]
			b.WriteString(f[0])
			scopeRandomBlock(r, b, depth-1)
			b.WriteString(f[1])
		}
		b.WriteString([]string{" ", "\n"}[r.Intn(2)])
	}
}

func TestScopeRandom(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	srcs := make([]string, 40000)
	for i := range srcs {
		var b strings.Builder
		scopeRandomBlock(r, &b, 3)
		srcs[i] = b.String()
	}
	ok, bad := scopeCompare(t, srcs)
	t.Logf("ok %d, errors %d", ok, bad)
}

func mustMini(t *testing.T, src string) (*Tree, []NodeID) {
	t.Helper()
	tr, uses, err := parseMini(src)
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	return tr, uses
}

func TestScopeJumps(t *testing.T) {
	const cap = " local function f() return v end "
	for _, c := range []struct {
		src string
		c   string
		d   string
	}{
		{"while 1 do local v; break end", "0", ""},
		{"while 1 do local v; if x then break end" + cap + "end", "1", ""},
		{"while 1 do break local v" + cap + "end", "0", ""},
		{"local v while 1 do break end" + cap, "0", ""},
		{"while 1 do local v <close> = nil; break end", "1", ""},
		{"while 1 do local v <const> = 1;" + cap + "break end", "0", ""},
		{"for v=1,2 do" + cap + "break end", "1", ""},
		{"repeat local v; if x then break end until (function() return v end)", "1", ""},
		{"local z ::a:: local v" + cap + "goto a", "1", "1"},
		{"local z ::a:: do local v goto a end", "0", "1"},
		{"local v ::a::" + cap + "goto a", "0", "1"},
		{"do local v; do goto a end" + cap + "::a:: end", "1", "0"},
		{"local z do local v; do goto a end" + cap + "::a:: x=1 end", "", ""},
		{"do local v; goto a; ::a:: x=1" + cap + "end", "0", "1"},
		{"local z; for i=1,2 do local v; goto a; do" + cap + "end ::a:: end", "1", "2"},
	} {
		src := strings.ReplaceAll(c.src, "until (function() return v end)", "until function() return v end")
		tr, _, err := parseMini(src)
		if c.d == "" && c.c == "" {
			if err == nil {
				t.Errorf("%q: expected error", src)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		gotC, gotD := "", ""
		for _, n := range tr.Nodes {
			if n.Kind == KindGoto || n.Kind == KindBreak {
				gotC += fmt.Sprint(n.C)
			}
			if n.Kind == KindGoto && n.A == 0 {
				t.Errorf("%q: unresolved goto", src)
			}
		}
		for _, l := range tr.Labels[1:] {
			gotD += fmt.Sprint(l.Depth)
		}
		if gotC != c.c || gotD != c.d {
			t.Errorf("%q: C=%s Depth=%s, want %s %s", src, gotC, gotD, c.c, c.d)
		}
	}
}

func scopeDescribe(tr *Tree, uses []NodeID) string {
	var out []string
	for _, id := range uses {
		n := tr.Nodes[id]
		switch n.Kind {
		case KindLocal:
			out = append(out, fmt.Sprintf("L%d", n.A))
		case KindUpvalue:
			out = append(out, fmt.Sprintf("U%d/%d", n.A, n.B))
		case KindGlobal:
			out = append(out, fmt.Sprintf("G%s%d/%d", map[Op]string{EnvUpvalue: "u", EnvLocal: "l"}[n.Op], n.B, n.C))
		case KindInt:
			out = append(out, fmt.Sprintf("I%d", tr.Int(id)))
		case KindField:
			out = append(out, fmt.Sprintf("F%d", tr.Nodes[n.A].Kind))
		default:
			out = append(out, fmt.Sprintf("K%d", n.Kind))
		}
	}
	return strings.Join(out, " ")
}

func TestScopeResolve(t *testing.T) {
	for _, c := range [][2]string{
		{"x=_ENV", "Gu0/1 U0/0"},
		{"local a; a=b; local a; a=1 do local a; a=1 end a=1", "L1 Gu0/1 L2 L3 L2"},
		{"local a = a", "Gu0/1"},
		{"local a,a; a=1", "L2"},
		{"local a <const> = 7; x=a; x=function() return a end; do local a; x=a end", "Gu0/1 I7 Gu0/1 I7 Gu0/1 L2"},
		{"local a,b <const> = f(),2; x=a+b", "Gu0/1 Gu0/1 L1 I2"},
		{"local a,b; return function() local c return function() return b,c,a,b,x end end", "U0/2 U1/3 U2/1 U0/2 Gu3/1"},
		{"return function() return x end, _ENV", "Gu0/1 U0/0"},
		{"local _ENV; x=1; return function() y=_ENV end", "Gl1/0 Gu0/0 U0/1"},
		{"local function f(_ENV) return x end; y=1", "Gl2/0 Gu0/1"},
		{"local _ENV <const> = 5; x=_ENV; return function() return y end", fmt.Sprintf("F%d I5 F%d", KindInt, KindInt)},
		{"local _ENV <const> = nil; return x", fmt.Sprintf("F%d", KindNil)},
		{"local _ENV <close> = nil; return x", "Gl1/0"},
	} {
		tr, uses := mustMini(t, c[0])
		if got := scopeDescribe(tr, uses); got != c[1] {
			t.Errorf("%q\n got %s\nwant %s", c[0], got, c[1])
		}
	}
}

func TestScopeFuncs(t *testing.T) {
	tr, _ := mustMini(t, `local a, k <const> = 1, 2
local function f(p, ...)
	local q; do local r, s end
	return function() a = p; return q, x end
end
do local t <close> = nil end`)
	f := tr.Funcs
	if len(f) != 3 || f[0].MaxLocals != 3 || f[1].MaxLocals != 4 || f[2].MaxLocals != 0 {
		t.Fatalf("Funcs %+v", f)
	}
	if !f[0].IsVararg || !f[1].IsVararg || f[2].IsVararg || !f[0].HasClose || f[1].HasClose ||
		!f[0].HasFuncs || !f[1].HasFuncs || f[2].HasFuncs || f[1].Parent != 0 || f[2].Parent != 1 || f[1].EndLine != 5 {
		t.Errorf("Funcs %+v", f)
	}
	want1 := []Upvalue{{tr.Locals[1].Name, true, 1, 1}, {strEnv, false, 0, 0}}
	want2 := []Upvalue{{tr.Locals[1].Name, false, 0, 1}, {tr.Locals[4].Name, true, 4, 4}, {tr.Locals[5].Name, true, 5, 5}, {strEnv, false, 1, 0}}
	if fmt.Sprint(f[1].Upvalues) != fmt.Sprint(want1) || fmt.Sprint(f[2].Upvalues) != fmt.Sprint(want2) {
		t.Errorf("Upvalues %v / %v", f[1].Upvalues, f[2].Upvalues)
	}
	if len(f[0].Upvalues) != 1 || f[0].Upvalues[0].Name != strEnv {
		t.Errorf("main Upvalues %v", f[0].Upvalues)
	}
	for i := range f {
		if len(f[i].Upvalues) != cap(f[i].Upvalues) {
			t.Errorf("Upvalues cap not clipped: %d", i)
		}
	}
	l := tr.Locals
	if !l[1].Assigned || !l[1].Captured || !l[2].Inlined || l[2].Captured || l[3].Depth != 1 || l[3].Outer != 2 || l[4].Assigned || !l[4].Captured {
		t.Errorf("Locals %+v", l)
	}
}

func TestScopeReuse(t *testing.T) {
	p := &parser{}
	run := func(src string) (tr *Tree) {
		defer func() { recover() }()
		var in interner
		in.init(8)
		tr = &Tree{Nodes: make([]Node, 1)}
		p.t = tr
		p.lexer.init("x", src, &in)
		m := &mini{parser: p}
		m.next()
		m.openFunc(0)
		m.block()
		m.closeFunc(1, 0, 0)
		return tr
	}
	first := run("local a; return function() return a, x end")
	before := fmt.Sprint(first.Funcs)
	run("local a; do local b; ::q:: goto z; local function g() local c goto w local 1")
	second := run("goto q; ::q:: return function() return a, x end")
	if len(second.Funcs) != 2 || len(second.Funcs[1].Upvalues) != 1 || fmt.Sprint(first.Funcs) != before {
		t.Errorf("%+v / %+v", second.Funcs, first.Funcs)
	}
}

func TestStripShebang(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"return 1", "return 1"},
		{"", ""},
		{"#!/usr/bin/env lua\nreturn 1", "\nreturn 1"},
		{"#!/usr/bin/env lua\r\nreturn 1", "\nreturn 1"},
		{"#!/usr/bin/env lua", ""},
		{"#", ""},
		{"#\n", "\n"},
		{"\xef\xbb\xbf#!/usr/bin/env lua\nreturn 1", "\nreturn 1"},
		{"\xef\xbb\xbf#!/usr/bin/env lua", ""},
		{"\xef\xbb\xbfreturn 1", "return 1"},
		{"#!/usr/bin/env lua\n\x1bLua\x55\x00", "\n\x1bLua\x55\x00"},
	}
	for _, tc := range cases {
		if got := StripShebang(tc.in); got != tc.want {
			t.Errorf("StripShebang(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func normalizeTree(tr *Tree) string {
	var b strings.Builder
	for i, n := range tr.Nodes {
		a, bv, c := fmt.Sprint(n.A), fmt.Sprint(n.B), fmt.Sprint(n.C)
		switch n.Kind {
		case KindString, KindGlobal:
			a = tr.Strings[n.A]
		case KindField:
			bv = tr.Strings[n.B]
		case KindMethod:
			c = tr.Strings[n.C]
		case KindNamed:
			a = tr.Strings[n.A]
		}
		fmt.Fprintf(&b, "N%d:%d/%d/%d/%s/%s/%s;", i, n.Kind, n.Op, n.Line, a, bv, c)
	}
	for i, l := range tr.Locals {
		fmt.Fprintf(&b, "L%d:%s/%d/%d/%d/%d/%v/%v/%v;", i, tr.Strings[l.Name], l.Func, l.Line, l.Depth, l.Attr, l.Captured, l.Assigned, l.Inlined)
	}
	for i, l := range tr.Labels {
		fmt.Fprintf(&b, "B%d:%s/%d/%d/%d;", i, tr.Strings[l.Name], l.Func, l.Line, l.Depth)
	}
	fmt.Fprintf(&b, "E:%v", tr.Extra)
	return b.String()
}

func TestParseInputStreaming(t *testing.T) {
	src := `-- short comment
local a = 0x1.fp+3 + 0X1p-2 + 0x.8p0
--[==[ long
comment ==] still comment ]==]
local s = [=[line1
line2]=] .. "tail"
local function f(...)
  local b = (a // 2) << 1 >> 1
  if b == 1 or b ~= 2 and b <= 3 and b >= 0 then
    goto done
  end
  ::done::
  return s, ...
end
return f(1, 2)`
	want, err := Parse("=stream", src)
	if err != nil {
		t.Fatal(err)
	}
	wantNorm := normalizeTree(want)
	want.Free()

	parseChunked := func(s string, step int, tick func()) (*Tree, error) {
		pos := 0
		in := &Input{
			Tick: tick,
			More: func() (string, bool) {
				pos = min(pos+step, len(s))
				return s[:pos], pos >= len(s)
			},
		}
		return ParseInput("=stream", in)
	}

	for _, step := range []int{1, 3, 7} {
		got, err := parseChunked(src, step, nil)
		if err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		if normalizeTree(got) != wantNorm {
			t.Errorf("step %d: AST mismatch", step)
		}
		got.Free()
	}

	big := "-- " + strings.Repeat("a", lexPart+500) + "\nlocal s = [=[" + strings.Repeat("b", lexExact+500) + "]=]\nreturn s\n"
	wantBig, err := Parse("=big", big)
	if err != nil {
		t.Fatal(err)
	}
	wantBigNorm := normalizeTree(wantBig)
	wantBig.Free()
	ticks := 0
	gotBig, err := parseChunked(big, 17, func() { ticks++ })
	if err != nil {
		t.Fatal(err)
	}
	defer gotBig.Free()
	if ticks == 0 {
		t.Error("expected lexPass tick callback to fire")
	}
	if normalizeTree(gotBig) != wantBigNorm {
		t.Error("big streaming AST mismatch")
	}

	for _, bad := range []string{
		"local x = 'unfinished\n",
		"local x = [==[unterminated",
		"local x = 1 .. .. 2",
	} {
		_, wantErr := Parse("=stream", bad)
		_, gotErr := parseChunked(bad, 1, nil)
		if wantErr == nil || gotErr == nil || wantErr.Error() != gotErr.Error() {
			t.Errorf("%q: got %v, want %v", bad, gotErr, wantErr)
		}
	}
}

func TestTreeLastLine(t *testing.T) {
	cases := []struct {
		src  string
		want int32
	}{
		{"", 1},
		{"\n\n", 1},
		{"\n\nlocal a = 1\n\n", 3},
		{"local a = 1\nlocal b = 2\nreturn a + b", 3},
	}
	for _, tc := range cases {
		tr, err := Parse("=lines", tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := tr.LastLine(tr.Funcs[0].Body); got != tc.want {
			t.Errorf("%q: LastLine = %d, want %d", tc.src, got, tc.want)
		}
		tr.Free()
	}

	tr, err := Parse("=do", "do\n\nend\ndo\nlocal a = 1\nlocal b = 2\nend")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Free()
	stmts := tr.List(tr.Funcs[0].Body)
	if len(stmts) != 2 {
		t.Fatalf("got %d statements, want 2", len(stmts))
	}
	emptyDo := ListID(tr.Nodes[stmts[0]].A)
	multiDo := ListID(tr.Nodes[stmts[1]].A)
	if len(tr.List(emptyDo)) != 0 || tr.LastLine(emptyDo) != 1 {
		t.Errorf("empty do: len=%d LastLine=%d, want 0, 1", len(tr.List(emptyDo)), tr.LastLine(emptyDo))
	}
	if len(tr.List(multiDo)) != 2 || tr.LastLine(multiDo) != 6 {
		t.Errorf("multi do: len=%d LastLine=%d, want 2, 6", len(tr.List(multiDo)), tr.LastLine(multiDo))
	}
}

func TestAlwaysAndRecountPressure(t *testing.T) {
	alwaysCases := []struct {
		expr      string
		wantTrue  bool
		wantFalse bool
	}{
		{"nil", false, true},
		{"false", false, true},
		{"true", true, false},
		{"0", true, false},
		{"1.5", true, false},
		{"'s'", true, false},
		{"x", false, false},
		{"true and 1", true, false},
		{"x and false", false, true},
		{"x or true", true, false},
		{"false or nil", false, true},
		{"(x or true) and 1", true, false},
		{"(x and false) or nil", false, true},
		{"x or false", false, false},
		{"x and true", false, false},
	}
	for _, tc := range alwaysCases {
		tr, err := Parse("=always", "return "+tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		ret := tr.Nodes[tr.List(tr.Funcs[0].Body)[0]]
		e := NodeID(tr.List(ListID(ret.A))[0])
		if gotT, gotF := tr.Always(e, true), tr.Always(e, false); gotT != tc.wantTrue || gotF != tc.wantFalse {
			t.Errorf("%s: Always(true)=%v Always(false)=%v, want %v %v", tc.expr, gotT, gotF, tc.wantTrue, tc.wantFalse)
		}
		tr.Free()
	}

	var globals strings.Builder
	for i := range 190 {
		fmt.Fprintf(&globals, "local a%d = %d\n", i, i)
	}
	for i := range 270 {
		fmt.Fprintf(&globals, "a0 = g%d\n", i)
	}
	globals.WriteString("return " + strings.Repeat("(", 20))
	for i := range 210 {
		if i > 0 {
			globals.WriteString(" and ")
		}
		if i%2 == 0 {
			globals.WriteString("true")
		} else {
			fmt.Fprintf(&globals, "%d", i)
		}
	}
	globals.WriteString(strings.Repeat(")", 20) + "\n")
	if _, err := parse("=recount", &Input{Src: globals.String(), Done: true}, false); err != errRecount {
		t.Fatalf("expected errRecount for constant/and chain, got %v", err)
	}
	tr, err := Parse("=recount", globals.String())
	if err != nil {
		t.Fatalf("constant/and chain under recount failed: %v", err)
	}
	tr.Free()

	var okChain strings.Builder
	for i := range 195 {
		fmt.Fprintf(&okChain, "local v%d = %d\n", i, i)
	}
	okChain.WriteString("local r = " + strings.Repeat("(", 20))
	for i := range 220 {
		if i > 0 {
			if i%2 == 0 {
				okChain.WriteString(" and ")
			} else {
				okChain.WriteString(" or ")
			}
		}
		fmt.Fprintf(&okChain, "v%d", i%195)
	}
	okChain.WriteString(strings.Repeat(")", 20) + "\nreturn r\n")
	if _, err := parse("=chain", &Input{Src: okChain.String(), Done: true}, false); err != errRecount {
		t.Fatalf("expected errRecount for chained and/or, got %v", err)
	}
	tr2, err := Parse("=chain", okChain.String())
	if err != nil {
		t.Fatalf("chained and/or under recount failed: %v", err)
	}
	tr2.Free()

	var overflow strings.Builder
	for i := range 195 {
		fmt.Fprintf(&overflow, "local v%d = %d\n", i, i)
	}
	overflow.WriteString("return f(")
	for i := range 70 {
		if i > 0 {
			overflow.WriteString(", ")
		}
		fmt.Fprintf(&overflow, "g%d", i)
	}
	overflow.WriteString(")\n")
	if _, err := Parse("=overflow", overflow.String()); err == nil || !strings.Contains(err.Error(), "too many registers (limit is 255)") {
		t.Fatalf("expected register overflow, got %v", err)
	}
}
