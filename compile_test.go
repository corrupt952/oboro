package oboro

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestCompileReuse(t *testing.T) {
	files, _ := filepath.Glob("bench/scripts/*.lua")
	srcs := []string{"", "return 1", "local a <const>, b <close> = 1 ::x:: do goto y end ::y:: return a",
		"local t = {} for i = 1, 3 do for j = 1, 3 do if j == 2 then goto c end t[#t+1] = i ::c:: end end return t",
		strings.Repeat("local function f(a, ...) local x = 'k' .. a return function() x = x .. 1.5 return x end end\n", 180)}
	var big strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&big, "x%d = 'v%d' + %d.5\n", i, i, i)
	}
	srcs = append(srcs, big.String())
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		srcs = append(srcs, string(b))
	}
	dump := func(g *State, i int) string {
		f, err := g.Load(srcs[i], "=x")
		if err != nil {
			t.Errorf("%d: %v", i, err)
			return ""
		}
		s, err := Call1[string](g, "string.dump", f)
		if err != nil {
			t.Errorf("%d: %v", i, err)
		}
		return s
	}
	want := make([]string, len(srcs))
	g := New()
	for i := range srcs {
		want[i] = dump(g, i)
	}
	g.Close()
	var wg sync.WaitGroup
	for n := range 4 {
		wg.Go(func() {
			g, r := New(), rand.New(rand.NewSource(int64(n)))
			defer g.Close()
			for range 300 {
				i := r.Intn(len(srcs))
				if s := srcs[i]; r.Intn(3) == 0 && len(s) > 0 {
					g.Load(s[:r.Intn(len(s))], "=cut")
				}
				if dump(g, i) != want[i] {
					t.Errorf("%d: output changed", i)
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkNew(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		New().Close()
	}
}

func BenchmarkNewRun(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		L := New()
		if _, err := L.DoString("return 1"); err != nil {
			b.Fatal(err)
		}
		L.Close()
	}
}

func BenchmarkLoad(b *testing.B) {
	L := New()
	defer L.Close()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := L.Load("local a = 1; return a + 1", "=x"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestTightenNestedBranchLocal(t *testing.T) {
	for _, tail := range []struct {
		code  string
		jumps int
	}{
		{"return x", 0},
		{"local v=x+1 return v", 2},
	} {
		src := "local a,b,c,x=... if a then x=0 else if b then x=1 elseif c then x=2 else local z=3 x=z end " + tail.code + " end return x"
		chunk, err := Compile(src, "=nested")
		if err != nil {
			t.Fatal(err)
		}
		jumps := 0
		for _, i := range chunk.p.Code {
			if i.op() == opJmp {
				jumps++
			}
		}
		if jumps != tail.jumps {
			t.Errorf("%s: got %d jumps, want %d", tail.code, jumps, tail.jumps)
		}
	}
}

func BenchmarkCompileBranches(b *testing.B) {
	for _, n := range []int{1000, 2000, 4000, 8000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			src := "local s=0\n" + strings.Repeat("if s == 0 then local v = 1; s=v else s=2 end\n", n) + "return s"
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Compile(src, "=branches"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestIntern(t *testing.T) {
	g := New()
	defer g.Close()
	if n := g.strings.n; n != 0 {
		t.Errorf("stdlib names not shared: %d", n)
	}
	seen := map[string]*strObj{}
	for i := range 5000 {
		s := "k" + strconv.Itoa(i)
		seen[s] = g.intern(s)
	}
	for s, p := range seen {
		if q := g.intern(s); q != p || q.s != s {
			t.Fatalf("%q returned a different interned string", s)
		}
	}
}

func TestTightenOuterBlockEndPC(t *testing.T) {
	src := `local function f(a, tbl)
  local x = 0
  do
    local z = 10
    if a then x = 1 else x = 2 end
  end
  return tbl.bad.foo
end
local ok1, e1 = pcall(f, true, {})
local ok2, e2 = pcall(f, false, {})
local seen = {}
local mt = {__index = function()
  local n = debug.getlocal(2, 4)
  seen[#seen + 1] = n == nil and "none" or n
  return {foo = 42}
end}
local r1 = f(true, setmetatable({}, mt))
local r2 = f(false, setmetatable({}, mt))
return ok1, e1, ok2, e2, r1, r2, seen[1], seen[2]`
	g := New()
	defer g.Close()
	vs, err := g.DoString(src)
	if err != nil {
		t.Fatal(err)
	}
	if !vs[0].falsy() || !vs[2].falsy() {
		t.Fatalf("expected errors: %v", vs)
	}
	for _, idx := range []int{1, 3} {
		msg := vs[idx].String()
		if !strings.Contains(msg, "field 'bad'") || strings.Contains(msg, "local 'z'") {
			t.Errorf("error[%d] = %q, want field 'bad' without local 'z'", idx, msg)
		}
	}
	if vs[4].int() != 42 || vs[5].int() != 42 {
		t.Errorf("results = %v, want 42, 42", vs[4:6])
	}
	for _, idx := range []int{6, 7} {
		if got := vs[idx].String(); got == "z" {
			t.Errorf("debug.getlocal(2, 4) saw ended local %q", got)
		}
	}
}

func TestTightenLoopBranches(t *testing.T) {
	cases := []struct {
		name      string
		op        opcode
		minOps    int
		src       string
		wantRes   string
		wantLines string
	}{
		{
			"for with mixed branches",
			opForLoop,
			1,
			`local function f()
  local s, x = "", 0
  for i = 1, 4 do
    if i % 2 == 1 then s = s .. "a" else x = x + i end
  end
  return s .. ":" .. x
end
local lines = {}
debug.sethook(function(_, l) lines[#lines + 1] = l end, "l")
local r = f()
debug.sethook()
return r, table.concat(lines, ",")`,
			"aa:6",
			"10,2,3,4,3,4,3,4,3,4,3,6,11",
		},
		{
			"while with opLoop",
			opLoop,
			2,
			`local function f()
  local i, s, x = 0, "", 0
  while i < 4 do
    i = i + 1
    if i % 2 == 1 then s = s .. "a" else x = x + i end
  end
  return s .. ":" .. x
end
local lines = {}
debug.sethook(function(_, l) lines[#lines + 1] = l end, "l")
local r = f()
debug.sethook()
return r, table.concat(lines, ",")`,
			"aa:6",
			"11,2,3,4,5,3,4,5,3,4,5,3,4,5,3,7,12",
		},
		{
			"while multiline branches",
			opLoop,
			2,
			`local function f()
  local i, s, x = 0, "", 0
  while i < 4 do
    i = i + 1
    if i % 2 == 1 then
      s = s .. "a"
    else
      x = x + i
    end
  end
  return s .. ":" .. x
end
local lines = {}
debug.sethook(function(_, l) lines[#lines + 1] = l end, "l")
local r = f()
debug.sethook()
return r, table.concat(lines, ",")`,
			"aa:6",
			"15,2,3,4,5,6,3,4,5,8,9,3,4,5,6,3,4,5,8,9,3,11,16",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, err := Compile(tc.src, "=loop")
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, ins := range chunk.p.Protos[0].Code {
				if ins.op() == tc.op {
					count++
				}
			}
			if count < tc.minOps {
				t.Errorf("expected %v count >= %d, got %d", tc.op, tc.minOps, count)
			}
			g := New()
			defer g.Close()
			vs, err := g.DoString(tc.src)
			if err != nil {
				t.Fatal(err)
			}
			if vs[0].String() != tc.wantRes {
				t.Errorf("result = %q, want %q", vs[0].String(), tc.wantRes)
			}
			if vs[1].String() != tc.wantLines {
				t.Errorf("lines = %q, want %q", vs[1].String(), tc.wantLines)
			}
		})
	}
}

func TestTightenSharedTargetZeroLengthLocal(t *testing.T) {
	src := `local function f(a, b, x)
  if a then x = 1 elseif b then x = 2 else x = 3 end
  do local dead = x + 1 end
  return x
end
return f(true, false, 0), f(false, true, 0), f(false, false, 0)`
	chunk, err := Compile(src, "=zero")
	if err != nil {
		t.Fatal(err)
	}
	fn := chunk.p.Protos[0]
	jmps := 0
	for _, ins := range fn.Code {
		if ins.op() == opJmp {
			jmps++
		}
	}
	if jmps != 0 {
		t.Errorf("got %d opJmp, want 0", jmps)
	}
	foundDead := false
	for _, v := range fn.Locals {
		if v.Name == "dead" {
			foundDead = true
			if v.StartPC != v.EndPC {
				t.Errorf("dead StartPC=%d EndPC=%d, want equal", v.StartPC, v.EndPC)
			}
		}
	}
	if !foundDead {
		t.Fatal("local 'dead' not found")
	}
	g := New()
	defer g.Close()
	vs, err := g.DoString(src)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(vs) != "[1 2 3]" {
		t.Errorf("got %v, want [1 2 3]", vs)
	}
}

func TestCondExitBackGotoAndGenForClose(t *testing.T) {
	t.Run("back goto step limit", func(t *testing.T) {
		for _, src := range []string{
			"local cond = true ::back:: if cond then goto back end",
			"local x = 1 ::back:: if x < 10 then goto back end",
		} {
			chunk, err := Compile(src, "=back")
			if err != nil {
				t.Fatal(err)
			}
			hasLoop := false
			for _, ins := range chunk.p.Code {
				if ins.op() == opLoop {
					hasLoop = true
				}
			}
			if !hasLoop {
				t.Errorf("%s: missing opLoop", src)
			}
			g := New(WithStepLimit(200))
			_, err = g.DoString(src)
			g.Close()
			if !errors.Is(err, ErrStepLimit) {
				t.Errorf("%s: got %v, want ErrStepLimit", src, err)
			}
		}
	})
	t.Run("genfor close on condExit goto and break", func(t *testing.T) {
		src := `local log = {}
local function makeIter(tag)
  local c = setmetatable({tag = tag}, {
    __close = function(self, err)
      log[#log + 1] = self.tag .. ":" .. tostring(err)
    end
  })
  local i = 0
  return function()
    i = i + 1
    if i <= 5 then return i end
  end, nil, nil, c
end
local function testGoto(cond)
  for k in makeIter("goto") do
    if cond and k == 2 then goto out end
  end
  ::out::
end
local function testBreak()
  for k in makeIter("break") do
    if k == 2 then break end
  end
end
testGoto(true)
testBreak()
return table.concat(log, ",")`
		g := New()
		defer g.Close()
		vs, err := g.DoString(src)
		if err != nil {
			t.Fatal(err)
		}
		if got := vs[0].String(); got != "goto:nil,break:nil" {
			t.Errorf("got %q, want %q", got, "goto:nil,break:nil")
		}
	})
}
