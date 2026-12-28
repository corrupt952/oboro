package oboro

import (
	"os"
	"strings"
	"testing"
)

func TestUpvalueFuse(t *testing.T) {
	g := New()
	_, err := g.DoString(`
local n, s, u, w = 0, 0.5, 3, nil
local function add(v) n = n + v; return n end
local function inc() n = n + 1; return n end
local function fadd(v) s = s + v; return s end
local function mul(x) return x * u + 1 end
local function keep(x) local a = u; local b = x * a; return a, b end
local function keep2(v) local a = n; n = a + v; return a, n end
local function twice() n = n + n; return n end
local function two() return u, n end
for i = 1, 3 do assert(add(i) == i * (i + 1) // 2) end
assert(inc() == 7 and math.type(n) == "integer")
assert(add(math.maxinteger) == math.mininteger + 6)
n = 7
assert(add(0.5) == 7.5 and inc() == 8.5 and add(1) == 9.5 and n == 9.5)
n = "10" assert(inc() == 11 and add("2") == 13)
assert(fadd(1.5) == 2.0 and fadd(1) == 3.0 and math.type(s) == "float")
assert(mul(4) == 13 and mul(0.5) == 2.5 and mul("2") == 7)
u = 1.5 assert(mul(2.0) == 4.0 and mul(2) == 4.0)
u = 5
local a, b = keep(3) assert(a == 5 and b == 15)
n = 1 a, b = keep2(4) assert(a == 1 and b == 5)
assert(twice() == 10)
a, b = two() assert(a == 5 and b == 10)
local mt = {__add = function(x, y) return "A" end, __mul = function(x, y) return 41 end}
n = setmetatable({}, mt) assert(add(1) == "A")
u = setmetatable({}, mt) assert(mul(2) == 42)
n = nil
local ok, e = pcall(inc) assert(not ok and e:find("arithmetic on a nil value %(upvalue 'n'%)"), e)
u = nil
ok, e = pcall(mul, 1) assert(not ok and e:find("arithmetic on a nil value %(upvalue 'u'%)"), e)
n, u = 1, 2 assert(inc() == 2 and mul(3) == 7)
assert(debug.getupvalue(add, 1) == "n")
debug.setupvalue(add, 1, 100) assert(inc() == 101 and add(1) == 102)
local z = 1000
local function other() z = z + 1 return z end
debug.upvaluejoin(inc, 1, other, 1)
assert(inc() == 1001 and other() == 1002 and n == 102)
assert(debug.upvalueid(inc, 1) == debug.upvalueid(other, 1))
do
  local x = 5
  local function f() x = x + x return x end
  assert(f() == 10 and x == 10)
  local function self(k) local function r() k = k + 1 return k end r() return k + r() end
  assert(self(1) == 6)
end
do
  local c = 0
  local function rec(k) c = c + k if k > 0 then return rec(k - 1) end return c end
  assert(rec(10) == 55)
  local i = 1
  while true do local nm = debug.getlocal(1, i) if nm == "rec" then break end i = i + 1 end
  local old = rec
  debug.setlocal(1, i, function() return "new" end)
  assert(old(1) == "new" and c == 56)
end
do
  local cnt, x = 0, 0
  local function f()
    x = x + 1
    x = x + 2
    return x * u
  end
  debug.sethook(function() cnt = cnt + 1 end, "l", 1)
  local r = f()
  debug.sethook()
  assert(r == 6 and cnt > 4)
end
do
  local x = 0
  local co = coroutine.wrap(function() for i = 1, 3 do x = x + i coroutine.yield(x) end end)
  assert(co() == 1) x = x + 10 assert(co() == 13 and co() == 16)
end
`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestUpvalueFuseLong(t *testing.T) {
	src := "local a, b = 1, 2 return (function() return select('#'" + strings.Repeat(", a, b", 100) + ") end)()"
	r, err := New().DoString(src)
	if err != nil || len(r) != 1 || r[0].int() != 200 {
		t.Fatal(r, err)
	}
}

func TestVarargFuse(t *testing.T) {
	const src = `
local out = {}
local sel = select
local function p(...) local t = {} for i = 1, sel("#", ...) do t[i] = tostring((sel(i, ...))) end
  out[#out+1] = table.concat(t, ",") end
local function n(...) return select("#", ...) end
local function at(i, ...) return (select(i, ...)) end
local function g1(...) local x = select(2, ...) return x end
local function ret(...) return ... end
local function two(...) local a, b, c = ... return c, b, a end
p() p(nil) p(1, nil, 3, nil) p(ret()) p(ret(nil, nil)) p(two(1, 2)) p(two(1, 2, 3, 4)) p((ret(5, 6)))
p(at(1), at(3, 1, 2), at(-1, 7, 8), at("2", 7, 8), at(2.0, 7, 8), at(1, 9), g1(1), g1(1, "x"))
p(pcall(at, 0, 1)) p(pcall(at, -3, 1)) p(pcall(at, "x", 1)) p(pcall(at, 1.5, 1)) p(pcall(at)) p(pcall(at, nil))
p((n(ret(table.unpack({}, 1, 200)))))
local real = select
local function up(...) return (real(2, ...)), (real("#", ...)) end
p(up(4, 5, 6))
for _, f in ipairs{ function(...) return "fake", ... end, setmetatable({}, {__call = function(_, ...) return "tab", ... end}), real } do
  select = f
  p(n(1, 2)) p(at(1, "z")) p(g1("a", "b"))
end
select = nil
out[#out+1] = tostring(pcall(n, 1)) select = real
setmetatable(_G, {__index = function(_, k) return real end}) select = nil
out[#out+1] = tostring(n(1, 2, 3)) .. at(2, 1, 5)
select = real
local co = coroutine.wrap(function(...) local a = ret(coroutine.yield(...)) return select("#", ...), a end)
out[#out+1] = co(1, 2) .. "" out[#out+1] = table.concat({co("r")}, " ")
local ev = 0
debug.sethook(function() ev = ev + 1 end, "l") out[#out+1] = at(2, 1, "hook") .. n(1, 2) debug.sethook()
out[#out+1] = tostring(ev > 0)
for k = 0, 6 do local a = {} for i = 1, k do a[i] = i end
  local q = table.pack(ret(table.unpack(a))) q[q.n + 1] = "e" out[#out+1] = q.n .. ":" .. #q .. ":" .. table.concat(q, ",") end
local q = table.pack(nil, nil, 1) q.x = 1 q[5] = 5 out[#out+1] = q.n .. tostring(q[1]) .. q[3] .. q[5] .. q.x
local d = load(string.dump(function(...) return select("#", ...), (select(2, ...)) end)) out[#out+1] = table.concat({d(1, 2, 3)}, " ")
return table.concat(out, "\n")`
	b, err := os.ReadFile("testdata/vararg.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(string(b), "\n")
	g := New(WithBinaryChunks())
	fn, err := g.Load(src, "@v.lua")
	if err != nil {
		t.Fatal(err)
	}
	r, err := fn.Call()
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := r[0].Str(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
