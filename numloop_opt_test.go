//go:build !nonumloop

package oboro

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/corrupt952/oboro/internal/txtar"
)

type exitSeen struct {
	op      opcode
	natural bool
	second  bool
	budget  bool
}

func checkRegs(t *testing.T, l *numLoop, x uint16, base unsafe.Pointer) {
	for _, g := range l.outs[x].tags {
		v := atR(base, g.r)
		if v.p == nil || v.p == unsafe.Pointer(&hTrue) || v.p == unsafe.Pointer(&hFalse) || v.isTable() {
			if v.n != 0 {
				t.Errorf("R[%d]: tag/payload mismatch %v %x", g.r, tagOf(v), v.n)
			}
		}
		want := g.t
		if want == tNil {
			want = tNone
		}
		if tagOf(v) != want {
			t.Errorf("R[%d]: tag %d, exit table has %d", g.r, tagOf(v), g.t)
		}
	}
}

func TestNumLoopExits(t *testing.T) {
	const pre = `local N, hole, bad, lim = ...
local t, u, m, w = {}, {}, {}, {}
for i = 1, 50 do t[i] = i; u[i] = i + 0.5; w[i] = i % 2 == 0; m[i] = {i, i + 1, i + 2} end
local x, y, z, r, q = 1, 2.5, true, 0, 0
local X, S = false, 0.5 -- X/S differ at exit vs loop end so stale tags alter S
`
	cases := []struct {
		name                    string
		src                     string
		op                      opcode
		second, natural, budget bool
	}{
		{"for natural exit", `for i = 1, 40 do x = i * 0.5; y = y + x; z = i > 7 end return x, y, z`, opForLoop, false, true, false},
		{"float for natural exit", `for i = 1.0, 40 do x = i * 2; z = i > 70 end return x, z`, opForLoop, false, true, false},
		{"float for budget", `for i = 1.0, 400000 do if X then S = S + 1.5 end; X = i - i // 2 * 2 == 1.0; x = i * 2; z = i > 70 end return S, X, x, z`, opForLoop, false, false, true},
		{"countdown for exit", `for i = 40, 1, -1 do x = i * 0.5; z = i > 7 end return x, z`, opForLoop, false, true, false},
		{"fused second for exit (int)", `for i = 1, 40 do x = x + i end return x`, opForLoop, true, true, false},
		{"fused second for exit (float)", `for i = 1, 40 do y = y + 1.5; r = y; y = y + r end return y, r`, opForLoop, true, true, false},
		{"for budget", `for i = 1, 400000 do if X then S = S + 1.5 end; X = i % 2 == 0; z = i % 3 == 0; x = i * 0.5 end return S, X, x, z`, opForLoop, false, false, true},
		{"fused second for budget", `for i = 1, 400000 do if X then S = S + 1.5 end; X = i % 2 == 0; x = x + i end return S, X, x`, opForLoop, true, false, true},
		{"while budget", `while x < 400000 do x = x + 1; if X then S = S + 1.5 end; X = x % 2 == 0; y = x * 0.5; z = x > 9 end return S, X, x, y, z`, opLoop, false, false, true},
		{"while condition", `while x < 40 do x = x + 1; y = x * 0.5; z = x > 9 end return x, y, z`, opLtKJ, false, true, false},
		{"while condition (register)", `while x < N do x = x + 1; y = x * 0.5; z = x > 9 end return x, y, z`, opLtJ, false, true, false},
		{"break", `for i = 1, 40 do x = i * 0.5; z = i > 3; if z then if x > 9 then r = 1 break end end end return x, z, r`, opJmp, false, true, false},
		{"bool exit", `while z do x = x + 1; y = x * 0.5; z = x < 30 end return x, y, z`, opTest, false, true, false},
		{"inner for prep (step 0)", `local get local ok, e = pcall(function() local x, X, z = 0, false get = function() return x, X end for i = 1, 40 do X = i * 0.25; local s = 31 - i; if s > 1 then s = 1 end; for j = 1, 9, s do x = x + j end; X = i % 2 == 0 end end) return ok, e, get()`, opForPrep, false, false, false},
		{"mod by zero", `local get local ok, e = pcall(function() local k, c, X = 30, 0, false get = function() return k, c, X end for i = 1, 40 do X = i * 0.25; k = k - 1; c = c + i % k; X = i % 2 == 0 end end) return ok, e, get()`, opMod, false, false, false},
		{"negative mod", `local e = 7 for i = 1, 40 do X = i * 0.25; local d = 20 - i; if d == 0 then d = -1 end; x = i * 0.5; z = i > 5; r = r + e % d; S = S + X; X = i % 2 == 0 end return S, X, x, z, r`, opMod, false, false, false},
		{"negative idiv", `local e = 77 for i = 1, 40 do X = i * 0.25; local d = 20 - i; if d == 0 then d = -1 end; x = i * 0.5; r = r + e // d; S = S + X; X = i % 2 == 0 end return S, X, x, r`, opIDiv, false, false, false},
		{"negative mod (fused)", `for i = 1, 40 do r = (r + i) % 7; x = r * 0.5 end return x, r`, opForLoop, false, true, false},
		{"array out of bounds", `for i = 1, 60 do X = i * 0.25; x = i * 0.5; z = i > 9; q = t[i]; if not q then y = x; r = i end; S = S + X; X = i % 2 == 0 end return S, X, x, y, z, r, q`, opGetIndex, false, false, false},
		{"element type mismatch", `t[30] = 7.25 for i = 1, 50 do X = i * 0.25; x = i * 0.5; z = i > 9; q = t[i]; S = S + X; X = i % 2 == 0 end return S, X, x, z, q`, opGetIndex, false, false, false},
		{"branch only on falsy element", `t[45] = false for i = 1, 50 do X = i * 0.25; local k = i; if k % 2 == 1 then x = i end; q = t[k]; if not q then r = x end; S = S + X; X = i % 2 == 0 end return S, X, x, r, q`, opGetIndex, false, false, false},
		{"bool element mismatch", `w[30] = 1 for i = 1, 50 do X = i * 0.25; x = i * 0.5; z = w[i]; if z then r = r + 1 end; S = S + X; X = i % 2 == 0 end return S, X, x, z, r`, opGetIndex, false, false, false},
		{"table element mismatch", `m[30] = false for i = 1, 50 do X = i * 0.25; x = i * 0.5; local row = m[i]; if row then r = r + row[2] else r = r + 1 end; S = S + X; X = i % 2 == 0 end return S, X, x, r`, opGetIndex, false, false, false},
		{"fused table+elem first", `setmetatable(t, nil) m[30] = nil m[29] = nil local ok = {9, 9, 9} for i = 1, 28 do m[i][3] = i end
m[30] = setmetatable({}, {__index = function() return 4 end}) m[29] = ok for i = 1, 50 do X = i * 0.25; r = r + m[i][3]; S = S + X; X = i % 2 == 0 end return S, X, r`, opGetInt, false, false, false},
		{"fused table+elem second", `local a = {1, 2, 3} m[30] = setmetatable({}, {__index = function() return 4 end})
local j = 2 for i = 1, 50 do X = i * 0.25; x = m[i][j]; r = r + x; S = S + X; X = i % 2 == 0 end return S, X, r, x`, opGetIndex, true, false, false},
		{"fused load+add first", `t[30] = 0.25 for i = 1, 50 do X = i * 0.25; r = r + t[i]; S = S + X; X = i % 2 == 0 end return S, X, r`, opGetIndex, false, false, false},
		{"fused load+mul first", `u[30] = 3 for i = 1, 50 do X = i * 0.25; y = u[i] * y; if y > 1e9 then y = 1.5 end; S = S + X; X = i % 2 == 0 end return S, X, y`, opGetIndex, false, false, false},
		{"const int key", `m[30] = {1, 0.5} for i = 1, 40 do X = i * 0.25; x = i * 0.5; local row = m[i]; z = i > 3; r = r + row[2]; S = S + X; X = i % 2 == 0 end return S, X, x, z, r`, opGetInt, false, false, false},
		{"store tag mismatch", `local s = {} for i = 1, 40 do s[i] = "s" end for i = 1, 40 do X = i * 0.25; x = i * 0.5; s[i] = i; S = S + X; X = i % 2 == 0 end return S, X, x, s[1], s[40]`, opSetIndex, false, false, false},
		{"store out of bounds", `local s = {} for i = 1, 40 do X = i * 0.25; x = i * 0.5; s[i] = x; S = S + X; X = i % 2 == 0 end return S, X, x, #s, s[40]`, opSetIndex, false, false, false},
		{"bool store", `local s = {} for i = 1, 40 do X = i * 0.25; z = i % 3 == 0; s[i] = z; S = S + X; X = i % 2 == 0 end return S, X, z, #s, s[39], s[40]`, opSetIndex, false, false, false},
		{"const store (fused first)", `local s = {} for i = 1, 40 do X = i * 0.25; s[i] = true; S = S + X; X = i % 2 == 0 end return S, X, #s, s[40]`, opSetIndexK, false, false, false},
		{"#t", `local s = setmetatable({}, {__len = function() return 5 end}) local a = t for i = 1, 40 do X = i * 0.25; x = i * 0.5; if i == 30 then a = s end; r = r + #a; S = S + X; X = i % 2 == 0 end return S, X, r, x`, opLen, false, false, false},
		{"upvalue type mismatch", `local v = 1 local T = {} function T.set(b) v = b end function T.f() local b, X = 1.5, false for i = 1, 40 do X = i * 0.25 local c = v; if c > 100 then b = 2.5 end; b = b + X; X = i % 2 == 0 end return b, X end
local e = T.f() T.set(0.5) return e, T.f()`, opGetUp, false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := func(on bool) (vs []Value, seen map[exitSeen]int, err error) {
				numLoopOn = on
				seen = map[exitSeen]int{}
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					checkRegs(t, l, x, base)
					for j := range l.code {
						if i := &l.code[j]; l.usesExit(j, x) {
							e := exitSeen{op: l.outs[x].op, natural: l.outs[x].natural, second: j > 0 && l.code[j-1].op >= nMulFAddF && l.code[j-1].op < nEnd}
							if i.op == nExit && e.op == opForLoop {
								e.second = j > 1 && l.code[j-2].op >= nMulFAddF && l.code[j-2].op < nEnd
							}
							e.budget = !e.natural && (i.op == nForI || i.op == nForF || i.op == nLoop)
							seen[e]++
							break
						}
					}
				}
				defer func() { numLoopOn, numLoopSeen = true, nil }()
				g := New(WithStepLimit(1 << 40))
				vs, err = g.DoString("local function f(...) " + pre + c.src + "\nend return f(40)")
				return
			}
			a, seen, e1 := run(true)
			b, none, e2 := run(false)
			if fmt.Sprint(e1) != fmt.Sprint(e2) || len(a) != len(b) || len(none) != 0 {
				t.Fatal(e1, e2, a, b, none)
			}
			for i := range a {
				if a[i].p != b[i].p && !(a[i].p != nil && (*hdr)(a[i].p).kind == KString) || a[i].n != b[i].n {
					t.Errorf("result %d mismatch: %v(%d) vs %v(%d)", i, a[i], tagOf(&a[i]), b[i], tagOf(&b[i]))
				}
			}
			if want := (exitSeen{c.op, c.natural, c.second, c.budget}); seen[want] == 0 {
				t.Errorf("exit path not hit: %+v; seen %+v", want, seen)
			}
		})
	}
}

func (l *numLoop) usesExit(j int, x uint16) bool {
	i := &l.code[j]
	if i.op == nExit && j+1 == len(l.code) {
		return false
	}
	return i.exit == x
}

func TestNumLoopExitLivenessOnDemand(t *testing.T) {
	b := nBuild{l: &numLoop{}, p: &proto{Code: []instr{mkABC(opReturn0, 0, 0, 0)}}}
	b.set(0, tInt)
	b.out(0, &b.cur)
	b.set(0, tMix)
	b.again = true
	b.out(0, &b.cur)
	if b.live != nil {
		t.Fatal("analyzed liveness for typed or discarded exits")
	}
	b.again = false
	b.out(0, &b.cur)
	if b.live == nil || b.bad {
		t.Fatal("mixed exit needs liveness")
	}
	first := &b.live[0]
	b.out(0, &b.cur)
	if first != &b.live[0] {
		t.Fatal("recomputed liveness within the same build")
	}
}

func BenchmarkNumLoopFirstCall(b *testing.B) {
	for _, n := range []int{32, 64, 128, 256} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			c, err := Compile("local s=0\n"+strings.Repeat("for i=1,10 do s=s+i end\n", n)+"return s", "=loops")
			if err != nil {
				b.Fatal(err)
			}
			g := New(WithLibs(0))
			defer g.Close()
			b.ReportAllocs()
			for b.Loop() {
				f, err := g.LoadChunk(c)
				if err != nil {
					b.Fatal(err)
				}
				if v, err := f.Call(); err != nil || len(v) != 1 || v[0] != mkInt(int64(55*n)) {
					b.Fatal(v, err)
				}
			}
		})
	}
}

func TestNumLoopLive(t *testing.T) {
	cases := []struct {
		name, src string
		enter     bool
	}{
		{"reuse only", `local s = 0.0 for i = 1, 40 do s = s + v[i] * m[i][2] end return s`, true},
		{"reuse also as bool", `local s = 0 for i = 1, 40 do if m[i][1] == i then s = s + m[i][2] * 2 end end return s`, true},
		{"read after exit", `local s, x = 0, 1 for i = 1, 40 do if i % 2 == 0 then x = i else x = i * 0.5 end s = s + 1 s = s ~ 3 s = s + i s = s % 1009 s = s * 3 s = s + 5 s = s ~ 9 s = s + i s = s % 1013 s = s * 5 s = s ~ 77 s = s + 2 s = s % 997 s = s ~ 5 s = s + 9 end return s, x`, false},
		{"read by inner closure", `local s, x = 0, 1 local g = {function() return x end} for i = 1, 40 do if i % 2 == 0 then x = i else x = i * 0.5 end s = s + 1 s = s ~ 3 s = s + i s = s % 1009 s = s * 3 s = s + 5 s = s ~ 9 s = s + i s = s % 1013 s = s * 5 s = s ~ 77 s = s + 2 s = s % 997 s = s ~ 5 s = s + 9 end return s, g[1]()`, false},
		{"visible via debug.getlocal", `local s, y = 0 do local x = 1 for i = 1, 40 do if i % 2 == 0 then x = i else x = i * 0.5 end s = s + 1 s = s ~ 3 s = s + i s = s % 1009 s = s * 3 s = s + 5 s = s ~ 9 s = s + i s = s % 1013 s = s * 5 s = s ~ 77 s = s + 2 s = s % 997 s = s ~ 5 s = s + 9 end local n, w = debug.getlocal(1, 6) y = w end return s, y`, false},
		{"named local in active scope", `local s = 0 for i = 1, 40 do local x = 0 if i % 2 == 0 then x = i else x = i * 0.5 end s = s + 1 s = s ~ 3 s = s + i s = s % 1009 s = s * 3 s = s + 5 s = s ~ 9 s = s + i s = s % 1013 s = s * 5 s = s ~ 77 s = s + 2 s = s % 997 s = s ~ 5 s = s + 9 end return s`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := func(on bool) (string, int) {
				numLoopOn = on
				n := 0
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) { n++; checkRegs(t, l, x, base) }
				defer func() { numLoopOn, numLoopSeen = true, nil }()
				vs, err := New().DoString("local v, m = {}, {} for _, i in ipairs(table.pack(string.byte(string.rep('a', 40), 1, -1))) do v[#v+1] = #v + 0.5; m[#m+1] = {#m + 1, #m + 2} end " + c.src)
				if err != nil {
					t.Fatal(err)
				}
				o := ""
				for i := range vs {
					o += fmt.Sprintf("%d:%x ", tagOf(&vs[i]), vs[i].n)
				}
				return o, n
			}
			a, n := run(true)
			b, _ := run(false)
			if a != b || n > 0 != c.enter {
				t.Errorf("enabled %s, disabled %s, entries %d", a, b, n)
			}
		})
	}
}

func TestNumLoopManyRegs(t *testing.T) {
	last := map[bool]int{}
	for n := 30; n <= 60; n++ {
		src := "local function f() local p, q, s = 3, 0.0, 0 for i = 1, 40 do q = q + i / p; s = s + i // 2 end "
		for i := 0; i < 190; i++ {
			src += fmt.Sprintf("local v%d = %d ", i, i)
		}
		src += "for i = 1, 40 do q = q + i / p; s = s + i // 2 end local r = select(-1"
		for i := 0; i < n; i++ {
			src += fmt.Sprintf(", v%d", i)
		}
		src += ") return q, s, r, v189 end return f()"
		g := New()
		c, err := g.Load(src, "=x")
		if err != nil {
			continue
		}

		in, max := 0, 0
		numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) { in++; checkRegs(t, l, x, base) }
		vs, err := g.DoString(src)
		numLoopSeen = nil
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range protosOf(c) {
			if int(p.MaxStack) > max {
				max = int(p.MaxStack)
			}
		}
		if in > 0 != (max <= 253) {
			t.Errorf("MaxStack %d: entries %d", max, in)
		}
		if q := vs[0].flt(); q < 546.6 || q > 546.7 || vs[1].int() != 800 || vs[2].int() != int64(n-1) || vs[3].int() != 189 {
			t.Errorf("MaxStack %d: %v", max, vs)
		}
		last[max <= 253]++
	}
	if last[true] == 0 || last[false] == 0 {
		t.Errorf("did not cover both sides of limit: %v", last)
	}
}

func protosOf(f Function) []*proto {
	p := (*closure)(f.v.p).p
	return append([]*proto{p}, p.Protos...)
}

func TestNumLoopDebugLocals(t *testing.T) {
	const pre = `local log = {}
local function see(l)
  for i = 1, 40 do
    local n, v = debug.getlocal(l, i)
    if not n then break end
    if n:sub(1, 1) ~= "(" then log[#log + 1] = n .. "=" .. (math.type(v) or type(v)) .. ":" .. (type(v) == "table" and "" or tostring(v)) end
  end
  log[#log + 1] = "|"
end
local mt = {__add = function(x, y) see(3) return x end, __index = function() see(3) return 1 end}
local function run(f)
  for n = 36, 39 do
    for _, bad in ipairs {setmetatable({}, mt), "x", false} do
      local A = {}
      for i = 1, 40 do A[i] = i end
      A[n] = bad
      log[#log + 1] = tostring(xpcall(f, function(e) see(3) return e end, A))
    end
  end
  return table.concat(log, " ")
end
`
	for _, body := range []string{
		"local a, b = (i % 2 == 0 and 1 or 2.5), A[i] s = s + b",
		"local a, b, c = (i % 2 == 0 and 1 or 2.5), A[i], (i % 3 == 0 and 1 or 2.5) s = s + b",
		"local a = (i % 2 == 0 and 1 or 2.5) do local b, c = (i % 4 < 2 and i or 0.5), A[i] s = s + c end",
		"do local a, b = (i % 2 == 0 and 1 or 2.5), 1 end local c, d = A[i], 2 s = s + c",
		"local a, a = (i % 2 == 0 and 1 or 2.5), A[i] s = s + a",
		"p, q = (i % 2 == 0 and 1 or 2.5), A[i] s = s + q",
	} {
		run := func(on bool) (string, int) {
			numLoopOn = on
			n := 0
			numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) { n++; checkRegs(t, l, x, base) }
			defer func() { numLoopOn, numLoopSeen = true, nil }()
			vs, err := New().DoString(pre + "return run(function(A) local s, p, q = 0, 1, 2 for i = 1, 40 do " + body + " end return s end)")
			if err != nil {
				t.Fatal(err)
			}
			return vs[0].String(), n
		}
		a, _ := run(true)
		if b, _ := run(false); a != b {
			t.Errorf("%s\nenabled %s\ndisabled %s", body, a, b)
		}
	}
	c, err := New().Load("local A, s = ... for i = 1, 40 do local a, b = (i % 2 == 0 and 1 or 2.5), A[i] s = s + b end", "=x")
	if err != nil {
		t.Fatal(err)
	}
	p, found := (*closure)(c.v.p).p, false
	live := liveRegs(p)
	for n, i := range p.Code {
		if i.op() == opGetIndex {
			for _, v := range p.Locals {
				if v.Name == "a" {
					found = int(v.StartPC) > n && live[n].has(uint32(v.Reg))
				}
			}
		}
	}
	if !found {
		t.Error("'a' treated as dead before debug scope starts")
	}
}

const guardPre = `local out = {}
local function show(...) local t = table.pack(...) for i = 1, t.n do local v = t[i] t[i] = math.type(v) == "float" and string.format("%a", v) or tostring(v) end out[#out + 1] = table.concat(t, " ") end
`

func TestNumLoopGuards(t *testing.T) {
	ran := 0
	numLoopSeen = func(*numLoop, uint16, unsafe.Pointer) { ran++ }
	defer func() { numLoopSeen = nil }()
	for _, c := range guardCases {
		ran = 0
		g := New(WithBinaryChunks())
		f, err := g.Load(guardPre+c.src+"\nreturn table.concat(out, '\\n')", "=T")
		if err != nil {
			t.Fatal(c.name, err)
		}
		r, err := g.Call(f)
		if err != nil {
			t.Error(c.name, err)
			continue
		}
		if (ran == 0) != c.plain {
			t.Error(c.name, "unexpected numLoop count:", ran)
		}
		got, want := strings.Split(r[0].String(), "\n"), strings.Split(c.want, "\n")
		for i := range max(len(got), len(want)) {
			var a, b string
			if i < len(got) {
				a = got[i]
			}
			if i < len(want) {
				b = want[i]
			}
			if a != b {
				t.Errorf("%s: line %d\n got %s\nwant %s", c.name, i+1, a, b)
			}
		}
	}
}

var guardCases = []struct {
	plain     bool
	name      string
	src, want string
}{
	{false, "phi splits int and float", `local function f(n, c) local x, s = 1, 0.0
  for i = 1, n do if i % 3 == c then x = i * 0.5 else x = i end s = s + x end
  return s, x end
for c = 0, 2 do show(f(40, c)) show(f(41, c)) end`,
		`0x1.55cp+9 40
0x1.6a4p+9 41
0x1.524p+9 0x1.4p+4
0x1.66cp+9 41
0x1.59p+9 40
0x1.634p+9 0x1.48p+4`},
	{true, "phi splits type read at exit", `local function f(n, m) local x = 1
  for i = 1, n do if i > m then x = i * 0.5 else x = i end if i == m + 9 then break end end
  return x end
show(f(40, 20)) show(f(40, 45)) show(f(40, 31)) show(f(9, 2))`,
		`0x1.dp+3
40
0x1.4p+4
0x1.2p+2`},
	{true, "phi splits bool and number", `local function f(n, c) local x, s = 1, 0
  for i = 1, n do if i % 4 == c then x = i > 9 else x = i end if x then s = s + 1 end end
  return s, x end
for c = 0, 3 do show(f(40, c)) end`,
		`38 true
37 40
38 40
38 40`},
	{false, "__newindex on hole in numeric array (expr)", `local function mk(n) local t = {} for i = 1, n do t[i] = i end t[50], t[51] = nil, nil
  local c = 0
  return setmetatable(t, {__newindex = function(t, k, v) c = c + 1 rawset(t, k, v + 1000) end}), function() return c end end
local function f(t) for i = 1, 100 do t[i] = i * 2 end end
local p = mk(100) setmetatable(p, nil) f(p)
local t, c = mk(100) f(t) show(c(), t[49], t[50], t[51], t[52], p[50])
local function g(t) for i = 1, 100 do t[i] = i * 0.5 end end
local t, c = mk(100) g(t) show(c(), t[49], t[50], t[51], t[52])`,
		`2 98 1100 1102 104 100
2 0x1.88p+4 0x1.004p+10 0x1.006p+10 0x1.ap+4`},
	{false, "__newindex on hole in numeric array (const)", `local function mk(n) local t = {} for i = 1, n do t[i] = i end t[50], t[51] = nil, nil
  local c = 0
  return setmetatable(t, {__newindex = function(t, k, v) c = c + 1 rawset(t, k, v + 1000) end}), function() return c end end
local function f(t) for i = 1, 100 do t[i] = 7 end end
local p = mk(100) setmetatable(p, nil) f(p)
local t, c = mk(100) f(t) show(c(), t[49], t[50], t[51], t[52], p[50])`,
		`2 7 1007 1007 7 7`},
	{false, "__newindex on array append", `local function mk(n) local t = {} for i = 1, n do t[i] = i end
  local c = 0
  return setmetatable(t, {__newindex = function(t, k, v) c = c + 1 rawset(t, k, v + 1000) end}), function() return c end end
local function f(t) for i = 60, 110 do t[i] = i * 2 end end
local p = mk(100) setmetatable(p, nil) f(p)
local t, c = mk(100) f(t) show(c(), t[99], t[100], t[101], t[110])`,
		`10 198 200 1202 1220`},
	{false, "upvalue type changes", `local u = 1
local function f(n) local r, c = 0, 0
  for i = 1, n do if i > 9 then local a = u if a > 0 then c = c + 1 end end r = r + 1 end
  return r, c end
show(f(30)) u = 2.5 show(f(30)) u = -2.5 show(f(30)) u = 3 show(f(30))`,
		`30 21
30 21
30 0
30 21`},
	{false, "upvalue type changes (store to array)", `local u = 1
local function f(n, t) for i = 1, n do if i > 9 then t[i] = u end end return t[8], t[20] end
local function mk() local t = {} for i = 1, 64 do t[i] = i end return t end
show(f(30, mk())) u = 2.5 show(f(30, mk())) u = "s" show(f(30, mk())) u = false show(f(30, mk())) u = nil show(f(30, mk()))`,
		`8 1
8 0x1.4p+1
8 s
8 false
8 nil`},
	{false, "upvalue table becomes number", `local u = {} for i = 1, 64 do u[i] = i end
local function f(n) local s = 0 for i = 1, n do if i > 9 then s = s + u[i] end end return s end
show(f(30)) u = 5 show(pcall(f, 30)) u = nil show(pcall(f, 30))
u = setmetatable({}, {__index = function(_, k) return k * 0.5 end}) show(pcall(f, 30))`,
		`420
false T:4: attempt to index a number value (upvalue 'u')
false T:4: attempt to index a nil value (upvalue 'u')
true 0x1.a4p+7`},
	{false, "hook installed mid-loop via metamethod", `local c, left = 0, 60
local o = setmetatable({}, {__index = function() debug.sethook(function() c = c + 1 left = left - 1 if left == 0 then debug.sethook() end end, "l") return 5 end})
local m = {} for i = 1, 40 do m[i] = {1, 2, 3} end
local function f() local s = 0
  for i = 1, 40 do
    s = s + m[i][1]
  end
  return s end
show(f()) m[20] = o show(f()) debug.sethook() show(c)`,
		`40
44
43`},
	{false, "inner loop with active hook", `local c = 0
local function f(n) local s = 0
  for i = 1, n do
    s = s + i
  end
  return s end
show(f(30)) debug.sethook(function() c = c + 1 end, "l") local r = f(30) debug.sethook() show(r, c)`,
		`465
465 63`},
	{false, "loop inside hook function", `local got = {}
local function f(n) local s = 0 for i = 1, n do s = s + i end return s end
f(30) local k = 0
debug.sethook(function() k = k + 1 got[#got + 1] = f(20 + k) end, "l")
local a = 1
local b = 2
debug.sethook()
show(#got > 1, got[1], got[2])`,
		`true 231 253`},
	{false, "nested table inner element type mismatch", `local m = {} for i = 1, 40 do m[i] = {i, i + 1, i + 2} end
local function f(j) local c, r = 0, 0
  for i = 1, 40 do local v = m[i][j] if v > 5 then c = c + 1 end r = r + 1 end
  return c, r end
show(f(2)) m[30][2] = 2.5 show(f(2)) m[31][2] = -2.5 show(f(2)) m[33][2] = "x" show(pcall(f, 2)) m[33][2] = nil show(pcall(f, 2))
m[33] = setmetatable({}, {__index = function() return 9.5 end}) show(pcall(f, 2)) m[34] = 1 show(pcall(f, 2))`,
		`36 40
35 40
34 40
false T:5: attempt to compare number with string
false T:5: attempt to compare number with nil
true 34 40
false T:5: attempt to index a number value (field '?')`},
	{false, "element type mismatch", `local t = {} for i = 1, 40 do t[i] = i end
local function f() local c, r = 0, 0
  for i = 1, 40 do local v = t[i] if v > 5 then c = c + 1 end r = r + 1 end
  return c, r end
show(f()) t[30] = 2.5 show(f()) t[31] = -2.5 show(f()) t[33] = true show(pcall(f))`,
		`35 40
34 40
33 40
false T:5: attempt to compare number with boolean`},
	{false, "divisor turns negative mid-loop", `local function f(x, d) local s, q, e = 0, 0, d
  for i = 1, 30 do s = s + x % d q = q * 3 + x // d d = d - 1 if d == 0 then d = -1 end end
  return s, q, d end
show(f(77, 9)) show(f(-77, 9)) show(f(math.mininteger, 5)) show(f(math.maxinteger, 12))`,
		`-78 891417693574523 -22
-97 -986723710157238 -22
-139 -6886412676837372153 -26
-26 -8832493194156362272 -19`},
	{false, "divisor becomes zero", `local function f(x, d) local s = 0 for i = 1, 30 do s = s + x // d d = d - 1 end return s end
local function g(x, d) local s = 0 for i = 1, 30 do s = s + x % d d = d - 1 end return s end
show(pcall(f, 77, 15)) show(pcall(g, 77, 15))`,
		`false T:3: attempt to divide by zero
false T:4: attempt to perform 'n%0'`},
	{false, "function with 255 registers", `local ps = {} for i = 1, 190 do ps[i] = "p" .. i end
for d = 24, 34 do
  local src = "local g = ... local function f(" .. table.concat(ps, ",") .. ") local s, r = 0, 0.5 for i = 1, 30 do s = s + p1 r = r + i / p2 end if s < 0 then g(" ..
    ("{1,"):rep(d) .. "{[1]=2}" .. ("}"):rep(d) .. ") end return s, r, p1, p2, p3 end return f"
  local f = load(src, "=c")
  if f then show(d, f(print)(7, 2, 3)) else show(d, "no") end
end`,
		`24 210 0x1.d2p+7 7 2 3
25 210 0x1.d2p+7 7 2 3
26 210 0x1.d2p+7 7 2 3
27 210 0x1.d2p+7 7 2 3
28 210 0x1.d2p+7 7 2 3
29 210 0x1.d2p+7 7 2 3
30 210 0x1.d2p+7 7 2 3
31 no
32 no
33 no
34 no`},
	{false, "switching between float and int for-loops", `local function f(a, b, c) local s, n = 0, 0 for i = a, b, c do s = s + i n = n + 1 end return s, n end
show(f(1, 30, 1)) show(f(1.0, 30, 1)) show(f(1, 30.5, 1)) show(f(1, 30, 1.0)) show(f(1, 30, 0.5)) show(f(1.0, 30, 2)) show(f(30, 1, -1)) show(f(30, 0.5, -1)) show(f(1, math.huge, math.maxinteger // 20))`,
		`465 30
0x1.d1p+8 30
465 30
0x1.d1p+8 30
0x1.c94p+9 59
0x1.c2p+7 15
465 30
465 30
4611686018427387841 21`},
	{false, "inner for-loop type changes across outer iterations", `local function f(lim, st) local s, n = 0, 0
  for j = 1, 12 do local a = j if j > 8 then a = j * 1.0 end
    for i = a, lim, st do n = n + 1 s = s + i end end
  return s, n end
show(f(20, 1)) show(f(20.5, 1)) show(f(20, 1.0)) show(f(20, 2))`,
		`0x1.174p+11 174
0x1.174p+11 174
0x1.174p+11 174
0x1.1bcp+10 90`},
	{false, "mutate for-loop vars via debug.setlocal", `local o = setmetatable({}, {__index = function()
  for k = 1, 20 do local n = debug.getlocal(2, k) if not n then break end if n == "s" then debug.setlocal(2, k, 0.5) elseif n == "i" then debug.setlocal(2, k, 99) end end return 1 end})
local m = {} for i = 1, 40 do m[i] = {1, 2} end m[25] = o
local function f() local s, l = 0, 0 for i = 1, 40 do local v = m[i][1] s = s + v l = i end return s, l end
show(f()) show(f())`,
		`0x1.08p+4 40
0x1.08p+4 40`},
	{false, "__newindex on append after array shrink", `local function mk(m) local t = {} for i = 1, 110 do t[i] = i end for i = 110, 100, -1 do t[i] = nil end
  local c = 0
  return setmetatable(t, m and {__newindex = function(t, k, v) c = c + 1 rawset(t, k, v + 1000) end}), function() return c end end
local function f(t) for i = 60, 110 do t[i] = i * 2 end end
f((mk()))
local t, c = mk(true) f(t) show(c(), t[99], t[100], t[101], t[110])`,
		`11 198 1200 1202 1220`},
	{false, "inner for-loop with float bounds", `local function f(a, lim, st) local s, n = 0.5, 0
  for j = 1, 12 do for i = a, lim, st do n = n + 1 s = s + i end end
  return s, n end
show(f(1, 20, 1)) show(f(1, 20.5, 1)) show(f(1.0, 20.0, 1.0)) show(f(20, 0.5, -1)) show(f(1, -0.5, 1))
show(pcall(f, 1, 20, 0)) show(pcall(f, 1, 20, 0.0)) show(f(1, 20.5, 1))`,
		`0x1.3b1p+11 240
0x1.3b1p+11 240
0x1.3b1p+11 240
0x1.3b1p+11 240
0x1p-1 0
false T:4: 'for' step is zero
false T:4: 'for' step is zero
0x1.3b1p+11 240`},
	{false, "change for-state types via debug.setlocal", `local which, val, at
local o = setmetatable({}, {__index = function() local c = 0
  for k = 1, 30 do local n = debug.getlocal(2, k) if not n then break end
    if n == "(for state)" then c = c + 1 if c == which then debug.setlocal(2, k, val) end end end return 1 end})
local function f(p) local m = {} for i = 1, 40 do m[i] = {1, 2} end m[p] = o
  local s, l = 0, 0 for i = 1, 40 do local v = m[i][1] s = s + v l = i if s > 60 then break end end return s, l end
which = 0 show(f(20)) show(f(20))
for w = 1, 3 do for _, x in ipairs {5, 0.0, 2.5} do which, val = w, x show(w, x, pcall(f, 20)) end end`,
		`40 40
40 40
1 5 true 40 10
1 0x0p+0 true 40 20
1 0x1.4p+1 false T:8: attempt to index a nil value (field '?')
2 5 true 25 25
2 0x0p+0 true 20 20
2 0x1.4p+1 false T:8: attempt to index a nil value (field '?')
3 5 false T:8: attempt to index a nil value (field '?')
3 0x0p+0 false T:8: attempt to index a nil value (field '?')
3 0x1.4p+1 true 20 20`},
	{false, "change for-state types (no-exit body)", `local val, which
local o = setmetatable({}, {__add = function() local c = 0
  for k = 1, 30 do local n = debug.getlocal(2, k) if not n then break end
    if n == "(for state)" then c = c + 1 if c == which then debug.setlocal(2, k, val) end end end return 1 end})
local function mk() return function(x) local n, y = 0, 0 for i = 1, 40 do n = n + 1 y = x + 1 x = 1 end return n, y end end
show(mk()(1)) show(mk()(o))
for w = 1, 3 do for _, v in ipairs {5, 0.0, 2.5} do which, val = w, v if w ~= 2 or v ~= 2.5 then show(w, v, pcall(mk(), o)) end end end`,
		`40 2
40 2
1 5 true 40 2
1 0x0p+0 true 40 2
1 0x1.4p+1 true 40 2
2 5 true 6 2
2 0x0p+0 true 1 1
3 5 true 40 2
3 0x0p+0 true 1 1
3 0x1.4p+1 true 1 1`},
	{false, "inner table and element change together", `local a, b = {}, {} for i = 1, 40 do a[i] = i b[i] = i * 0.5 end
local m = {} for i = 1, 40 do m[i] = i == 33 and b or a end
local function f(k) local c, r = 0, 0 for i = 1, 40 do local v = m[i][k] if v > 9 then c = c + 1 end r = r + 1 end return c, r end
show(f(10)) show(f(30)) show(f(9))`,
		`39 40
40 40
0 40`},
	{false, "x - 0 with -0.0", `local function f(z) local w = 1.5 for i = 1, 30 do w = z - 0 end return w end
show(f(-0.0)) show(f(-0.0)) show(f(0.0))`,
		`0x0p+0
0x0p+0
0x0p+0`},
	{false, "more than 32768 constants", `local o = {"local t, n = {}, 0\nif false then local z\n"}
for i = 1, 33000 do o[#o + 1] = "z=" .. i .. ".25\n" end
o[#o + 1] = [[end
local s, r, c, x = 0, 0.5, 0, -40
for i = 1, 40 do t[i] = i end
for i = 1, 40 do s = s + 99991 r = r * 0.8125 + 77777.5 x = x + 1
  if i == 200031 then c = c + 1 end if s < 700001 then c = c + 100 end if r > 88888.75 then c = c + 10000 end
  if s ~= 99991 then n = n + 1 end if 1500001 >= s then n = n + 3 end t[i] = 123457 s = s & 0xffffffffff s = s ~ 0x5a5a5a r = r - 0.4375 end
local q = 0 for i = 1, 40 do q = q + t[i] % 1013 + (x // 1019) end
return s, r, c, n, q, x]]
local f = assert(load(table.concat(o), "=c")) show(f()) show(f())
show(load(string.dump(f), "=c", "b")())`,
		`8218584 0x1.94fd1f1569ab8p+18 390300 57 35360 0
8218584 0x1.94fd1f1569ab8p+18 390300 57 35360 0
8218584 0x1.94fd1f1569ab8p+18 390300 57 35360 0`},
}

func TestNumLoopOps(t *testing.T) {
	ar, err := txtar.ParseFile("testdata/diff/numloop.txtar")
	if err != nil {
		t.Fatal(err)
	}
	src, ok, err := txtar.DecodeFile(ar, "numloop_ops.lua")
	if err != nil || !ok {
		t.Fatalf("numloop_ops.lua: %v", err)
	}
	want, ok, err := txtar.DecodeFile(ar, "numloop_ops.out")
	if err != nil || !ok {
		t.Fatalf("numloop_ops out: %v", err)
	}
	defer func() { numLoopOn = true }()
	for _, on := range []bool{true, false} {
		numLoopOn = on
		var out bytes.Buffer
		g := New(WithStepLimit(1<<40), WithStdout(&out))
		if raceOn {
			g.Set("QUICK", 12)
		}
		f, err := g.LoadNamed(string(src), "numloop_ops.lua")
		if err == nil {
			_, err = f.Call()
		}
		if err != nil {
			t.Fatal(err)
		}
		if raceOn {
			for _, l := range bytes.Split(out.Bytes(), []byte("\n")) {
				if !bytes.Contains(want, l) {
					t.Fatalf("numLoop=%v mismatch: %s", on, l)
				}
			}
			continue
		}
		if a, b := bytes.Split(out.Bytes(), []byte("\n")), bytes.Split(want, []byte("\n")); !bytes.Equal(out.Bytes(), want) {
			for i := range min(len(a), len(b)) {
				if !bytes.Equal(a[i], b[i]) {
					t.Fatalf("numLoop=%v line %d mismatch: %s vs %s", on, i+1, a[i], b[i])
				}
			}
			t.Fatalf("numLoop=%v line count mismatch", on)
		}
	}
}

func TestNumLoopSteps(t *testing.T) {
	defer func() { numLoopOn = true }()
	for _, loop := range []string{
		"for i = 1, 1e9 do n = i end",
		"for i = 1, 1e9 do n = n + 1 end",
		"for i = 1, 1e9 do n = n + 1; x = x + 0.5 end",
		"for i = 1, 1e9 do n = n + 1; x = x + y end",
		"for i = 1, 1e9 do n = n + 1; k = k + i end",
		"for i = 1, 1e9 do n = n + 1; t[1] = 5 end",
		"for i = 1.0, 1e9 do n = n + 1; x = i * 2 end",
		"while true do n = n + 1; x = n * 0.5 end",
		"repeat n = n + 1; x = n * 0.5 until n < 0",
		"for i = 1, 1e9 do for j = 1, 3 do n = n + 1; k = k ~ j end end",
		"for i = 1, 1e9 do for j = 1, 3 do n = n + 1; x = x + y end end",
		"for i = 1, 1e9 do for j = 1, 3 do n = n + 1; t[j] = 7 end end",
		"for i = 1, 1e9 do for j = 3, 1, -1 do n = n + 1; k = k + j end end",
	} {
		for _, limit := range []int64{1, 2, 37, 999, 1000, 1001, 1002, 2500, 5000} {
			var got [2]string
			for i, on := range []bool{true, false} {
				numLoopOn = on
				g := New(WithStepLimit(limit))
				_, err := g.DoString("local n, k, x, y, t = 0, 0, 0.0, 0.25, {} for i = 1, 8 do t[#t + 1] = i end function get() return n, k, x, t[1], t[3] end\n" + loop)
				if err == nil {
					t.Fatalf("%s: did not stop at limit %d", loop, limit)
				}
				vs, _ := g.DoString("return get()")
				got[i] = fmt.Sprint(err, vs)
			}
			if got[0] != got[1] {
				t.Errorf("%s: limit %d\nnumLoop %s\nplain   %s", loop, limit, got[0], got[1])
			}
		}
	}
}

func TestNumLoopHook(t *testing.T) {
	vs, err := New().DoString(`local function f() local s = 0
for i = 1, 100 do
s = s + i end return s end
f() f()
local n, c = 0, 0
debug.sethook(function(e) if e == "line" then n = n + 1 else c = c + 1 end end, "l", 1)
local s = f()
debug.sethook()
return s, n > 200, c > 200`)
	if err != nil || fmt.Sprint(vs) != "[5050 true true]" {
		t.Fatal(vs, err)
	}
}

func TestNumLoopSparse(t *testing.T) {
	defer func() { numLoopOn = true }()
	ar, err := txtar.ParseFile("testdata/diff/numloop.txtar")
	if err != nil {
		t.Fatal(err)
	}
	src, ok, err := txtar.DecodeFile(ar, "numloop_tables.lua")
	if err != nil || !ok {
		t.Fatalf("numloop_tables.lua: %v", err)
	}
	var out [2]bytes.Buffer
	for i, on := range []bool{true, false} {
		numLoopOn = on
		g := New(WithStdout(&out[i]))
		g.Set("SPARSE", true)
		if raceOn {
			g.Set("QUICK", 12)
		}
		if _, err := g.DoString(string(src)); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(out[0].Bytes(), out[1].Bytes()) {
		a, b := bytes.Split(out[0].Bytes(), []byte("\n")), bytes.Split(out[1].Bytes(), []byte("\n"))
		for i := range a {
			if !bytes.Equal(a[i], b[i]) {
				t.Errorf("numLoop %s\nplain   %s", a[i], b[i])
			}
		}
	}
}

func TestNumLoopInnerForFloatLimit(t *testing.T) {
	defer func() { numLoopOn = true }()
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			"positive fractional limit",
			`local s, n, last = 0, 0, 0
for i = 1, 40 do
  for j = 1, 5.5 do s = s + j; n = n + 1; last = j end
end
return s, n, last, math.type(s), math.type(last)`,
			"[600 200 5 integer integer]",
		},
		{
			"nan limit",
			`local s, n = 0, 0
for i = 1, 40 do
  for j = 1, 0/0, 1 do s = s + j; n = n + 1 end
end
return s, n, math.type(s)`,
			"[0 0 integer]",
		},
		{
			"negative step fractional limit",
			`local s, n, last = 0, 0, 0
for i = 1, 40 do
  for j = 10, 1.5, -1 do s = s + j; n = n + 1; last = j end
end
return s, n, last, math.type(s), math.type(last)`,
			"[2160 360 2 integer integer]",
		},
		{
			"large int limit rounding",
			`local n, last = 0, 0
for i = 1, 40 do
  for j = (1<<60), (1<<60)+2.0, 1 do n = n + 1; last = j end
end
return n, last == (1<<60), math.type(last)`,
			"[40 true integer]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]string
			for i, on := range []bool{true, false} {
				numLoopOn = on
				g := New(WithStepLimit(100000))
				vs, err := g.DoString(tc.src)
				g.Close()
				if err != nil {
					t.Fatalf("numLoop=%v: %v", on, err)
				}
				got[i] = fmt.Sprint(vs)
			}
			if got[0] != got[1] || got[0] != tc.want {
				t.Errorf("numLoop=%s plain=%s want=%s", got[0], got[1], tc.want)
			}
		})
	}
}

func TestNumLoopManyGuards(t *testing.T) {
	defer func() { numLoopOn, numLoopSeen = true, nil }()
	src := "local t = {1, 2, 3, 4, 5, 6, 7, 8, 9, 10}\n" +
		"local s, last = 0, 0\n" +
		"local ok, err = pcall(function()\n" +
		"for i = 1, 12 do\nlast = i\n" +
		strings.Repeat("s = s + t[i]\n", 65600) +
		"end\nend)\n" +
		"return ok, last, s, type(err)"
	var got [2]string
	ran := 0
	for i, on := range []bool{true, false} {
		numLoopOn = on
		if on {
			numLoopSeen = func(*numLoop, uint16, unsafe.Pointer) { ran++ }
		} else {
			numLoopSeen = nil
		}
		g := New()
		vs, err := g.DoString(src)
		g.Close()
		if err != nil {
			t.Fatalf("numLoop=%v: %v", on, err)
		}
		got[i] = fmt.Sprint(vs)
	}
	want := fmt.Sprintf("[false 11 %d string]", 55*65600)
	if got[0] != got[1] || got[0] != want {
		t.Errorf("numLoop=%s plain=%s want=%s", got[0], got[1], want)
	}
	if ran != 0 {
		t.Errorf("expected numLoop build abort, got %d entries", ran)
	}
}

func TestMarkLoopsManyBackwardGotos(t *testing.T) {
	src := "local x = 1 ::L:: " + strings.Repeat("if x == 0 then goto L end ", 20000) + "return x"
	start := time.Now()
	g := New(WithTimeout(2 * time.Second))
	defer g.Close()
	vs, err := g.DoString(src)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed >= 2*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	if fmt.Sprint(vs) != "[1]" {
		t.Fatalf("got %v, want [1]", vs)
	}
}

func TestNumLoopUnusedControlVar(t *testing.T) {
	defer func() { numLoopOn, numLoopSeen = true, nil }()
	t.Run("budget exit", func(t *testing.T) {
		for _, limit := range []int64{1000, 5000, 1 << 40} {
			var got [2]string
			ran := 0
			for idx, on := range []bool{true, false} {
				numLoopOn = on
				if on {
					numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
						ran++
						checkRegs(t, l, x, base)
					}
				} else {
					numLoopSeen = nil
				}
				g := New(WithStepLimit(limit))
				vs, err := g.DoString("local s = 0 function get() return s end for i = 1, 400000 do s = s + 1 end return s")
				gv, _ := g.DoString("return get()")
				g.Close()
				got[idx] = fmt.Sprint(err, vs, gv)
			}
			if got[0] != got[1] {
				t.Errorf("limit %d: numLoop=%s plain=%s", limit, got[0], got[1])
			}
			if ran == 0 {
				t.Errorf("limit %d: numLoop did not run", limit)
			}
		}
	})
	t.Run("break", func(t *testing.T) {
		var got [2]string
		ran := 0
		for idx, on := range []bool{true, false} {
			numLoopOn = on
			if on {
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					ran++
					checkRegs(t, l, x, base)
				}
			} else {
				numLoopSeen = nil
			}
			g := New()
			vs, err := g.DoString("local s = 0 for i = 1, 400000 do s = s + 1 if s == 50 then break end end return s")
			g.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[idx] = fmt.Sprint(vs)
		}
		if got[0] != got[1] || got[0] != "[50]" || ran == 0 {
			t.Errorf("numLoop=%s plain=%s ran=%d", got[0], got[1], ran)
		}
	})
	t.Run("debug.getlocal", func(t *testing.T) {
		src := `local seen, seenType
local mt = {__add = function(a, b)
  for k = 1, 20 do
    local n, v = debug.getlocal(2, k)
    if not n then break end
    if n == "i" then seen, seenType = v, math.type(v) end
  end
  return a + 1
end}
local t = {}
for k = 1, 50 do t[k] = 1 end
t[40] = setmetatable({}, mt)
local s = 0
for i = 1, 400000 do
  s = s + t[s + 1]
  if s >= 45 then break end
end
return s, seen, seenType`
		var got [2]string
		ran := 0
		for idx, on := range []bool{true, false} {
			numLoopOn = on
			if on {
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					ran++
					checkRegs(t, l, x, base)
				}
			} else {
				numLoopSeen = nil
			}
			g := New()
			vs, err := g.DoString(src)
			g.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[idx] = fmt.Sprint(vs)
		}
		if got[0] != got[1] || got[0] != "[45 40 integer]" || ran == 0 {
			t.Errorf("numLoop=%s plain=%s ran=%d", got[0], got[1], ran)
		}
	})
}

func numLoopHasOp(l *numLoop, op uint8) bool {
	for i := range l.code {
		if l.code[i].op == op {
			return true
		}
	}
	return false
}

func TestNumLoopPutKForIFallbacks(t *testing.T) {
	defer func() { numLoopOn, numLoopSeen = true, nil }()
	t.Run("metatable existing and hole", func(t *testing.T) {
		src := `local function fill(t, a, b)
  for i = a, b do t[i] = 7 end
end
local plain = {}
for i = 1, 40 do plain[i] = i end
fill(plain, 1, 40)
local hits = {}
local mt = {__newindex = function(t, k, v) hits[#hits + 1] = k; rawset(t, k, v + 100) end}
local existing = {}
for i = 1, 40 do existing[i] = i end
setmetatable(existing, mt)
fill(existing, 1, 40)
local existingHits = #hits
local holed = {}
for i = 1, 40 do holed[i] = i end
holed[25] = nil
setmetatable(holed, mt)
fill(holed, 1, 40)
return plain[25], existingHits, existing[25], #hits, hits[1], holed[24], holed[25], holed[26]`
		var got [2]string
		sawPutKForI := false
		for idx, on := range []bool{true, false} {
			numLoopOn = on
			if on {
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					checkRegs(t, l, x, base)
					if numLoopHasOp(l, nPutKForI) {
						sawPutKForI = true
					}
				}
			} else {
				numLoopSeen = nil
			}
			g := New()
			vs, err := g.DoString(src)
			g.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[idx] = fmt.Sprint(vs)
		}
		if got[0] != got[1] || got[0] != "[7 0 7 1 25 7 107 7]" || !sawPutKForI {
			t.Errorf("numLoop=%s plain=%s sawPutKForI=%v", got[0], got[1], sawPutKForI)
		}
	})
	t.Run("append within cap", func(t *testing.T) {
		src := `local function fill(t, a, b)
  for i = a, b do t[i] = 7 end
end
local plain = {}
for i = 1, 40 do plain[i] = i end
fill(plain, 1, 40)
local t = {}
for i = 1, 20 do t[i] = i end
fill(t, 1, 30)
return #t, t[1], t[20], t[21], t[30]`
		var got [2]string
		sawPutKForI := false
		for idx, on := range []bool{true, false} {
			numLoopOn = on
			if on {
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					checkRegs(t, l, x, base)
					if numLoopHasOp(l, nPutKForI) {
						sawPutKForI = true
					}
				}
			} else {
				numLoopSeen = nil
			}
			g := New()
			vs, err := g.DoString(src)
			g.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[idx] = fmt.Sprint(vs)
		}
		if got[0] != got[1] || got[0] != "[30 7 7 7 7]" || !sawPutKForI {
			t.Errorf("numLoop=%s plain=%s sawPutKForI=%v", got[0], got[1], sawPutKForI)
		}
	})
	t.Run("budget zero before nPutKForI", func(t *testing.T) {
		for _, limit := range []int64{999, 1000, 1001, 1002} {
			var got [2]string
			sawPutKForI := false
			for idx, on := range []bool{true, false} {
				numLoopOn = on
				g := New(WithStepLimit(limit))
				if _, err := g.DoString(`t = {} for i = 1, 500 do t[i] = 0 end`); err != nil {
					t.Fatal(err)
				}
				if _, err := g.DoString(`for i = 501, 1000 do t[i] = 0 end`); err != nil {
					t.Fatal(err)
				}
				if _, err := g.DoString(`for i = 1001, 1500 do t[i] = 0 end`); err != nil {
					t.Fatal(err)
				}
				if on {
					numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
						checkRegs(t, l, x, base)
						if numLoopHasOp(l, nPutKForI) {
							sawPutKForI = true
						}
					}
				} else {
					numLoopSeen = nil
				}
				_, err := g.DoString(`local t = t; for i = 1, 1500 do t[i] = 7 end`)
				numLoopSeen = nil
				gv, _ := g.DoString(`return t[999], t[1000], t[1001], t[1002], t[1003]`)
				g.Close()
				got[idx] = fmt.Sprint(err, gv)
			}
			if got[0] != got[1] || !sawPutKForI {
				t.Errorf("limit %d: numLoop=%s plain=%s sawPutKForI=%v", limit, got[0], got[1], sawPutKForI)
			}
		}
	})
}

func TestNumLoopFusedPairFailurePaths(t *testing.T) {
	defer func() { numLoopOn, numLoopSeen = true, nil }()
	t.Run("nGetTGet second instruction failure", func(t *testing.T) {
		src := `local function sum(m, k)
  local s = 0
  for i = 1, 40 do s = s + m[i][k] end
  return s
end
local function mk()
  local m = {}
  for i = 1, 40 do m[i] = {i, i + 1, i + 2} end
  return m
end
local r0 = sum(mk(), 2)
local m1 = mk(); m1[30] = {1, 2.5, 3}
local r1 = sum(m1, 2)
local m2 = mk(); m2[30] = {}
local ok2, e2 = pcall(sum, m2, 2)
local m3 = mk(); m3[30] = setmetatable({}, {__index = function() return 9 end})
local r3 = sum(m3, 2)
return r0, r1, ok2, type(e2), r3`
		var got [2]string
		sawPair, sawSecondExit := false, false
		for idx, on := range []bool{true, false} {
			numLoopOn = on
			if on {
				numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
					checkRegs(t, l, x, base)
					if numLoopHasOp(l, nGetTGet) && numLoopHasOp(l, nAddIForI) {
						sawPair = true
					}
					for j := 1; j < len(l.code); j++ {
						if l.code[j-1].op == nGetTGet && (l.code[j].op == nGet || l.code[j].op == nGetAddI) && l.code[j].exit == x {
							sawSecondExit = true
						}
					}
				}
			} else {
				numLoopSeen = nil
			}
			g := New()
			vs, err := g.DoString(src)
			g.Close()
			if err != nil {
				t.Fatal(err)
			}
			got[idx] = fmt.Sprint(vs)
		}
		if got[0] != got[1] || !sawPair || !sawSecondExit {
			t.Errorf("numLoop=%s plain=%s sawPair=%v sawSecondExit=%v", got[0], got[1], sawPair, sawSecondExit)
		}
	})
	t.Run("nMulF nAddF nForI natural and budget", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			n     int
			limit int64
		}{
			{"natural", 40, 1 << 40},
			{"budget 1000", 400000, 1000},
			{"budget 1001", 400000, 1001},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := fmt.Sprintf(`local a, b, s = 1.5, 2.25, 0.0
function get() return s end
for i = 1, %d do s = s + a * b end
return s`, tc.n)
				var got [2]string
				sawMulAdd, sawFor := false, false
				for idx, on := range []bool{true, false} {
					numLoopOn = on
					if on {
						numLoopSeen = func(l *numLoop, x uint16, base unsafe.Pointer) {
							checkRegs(t, l, x, base)
							if numLoopHasOp(l, nMulFAddF) || numLoopHasOp(l, nMulFAddFL) {
								sawMulAdd = true
							}
							if numLoopHasOp(l, nAddFForI) && numLoopHasOp(l, nForI) {
								sawFor = true
							}
						}
					} else {
						numLoopSeen = nil
					}
					g := New(WithStepLimit(tc.limit))
					vs, err := g.DoString(src)
					gv, _ := g.DoString("return get()")
					g.Close()
					got[idx] = fmt.Sprint(err, vs, gv)
				}
				if got[0] != got[1] || !sawMulAdd || !sawFor {
					t.Errorf("numLoop=%s plain=%s sawMulAdd=%v sawFor=%v", got[0], got[1], sawMulAdd, sawFor)
				}
			})
		}
	})
}
