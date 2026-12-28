package oboro

import "testing"

func TestMetaFastPaths(t *testing.T) {
	const src = `
local M = {}
M.__add = function(a, b) return "add", 1 end
M.__sub = function(a, b) return type(a) .. type(b) end
M.__unm = function(a, b) return rawequal(a, b) end
M.__idiv = function() end
M.__lt = function(a, b) return 1 end
M.__le = function(a, b) return nil end
M.__eq = function(a, b) return "x" end
M.__len = function(a) return a.n, 9 end
M.__concat = function(a, b) return (type(a) == "table" and "T" or a) .. "|" .. (type(b) == "table" and "T" or b) end
local function new(n) return setmetatable({n = n}, M) end
local a, b = new(3), new(4)
for i = 1, 3 do
  local x, y = a + b
  assert(x == "add" and y == nil)
  assert(a - 1 == "tablenumber" and 1 - a == "numbertable" and "s" - a == "stringtable")
  assert(-a == true)
  assert(a // 2 == nil)
  assert((a < b) == true and (a <= b) == false and (a > b) == true and (a >= b) == false)
  assert((a == b) == true and (a ~= b) == false and a == a)
  assert(#a == 3 and #b == 4)
  assert(a .. "z" == "T|z" and "z" .. a == "z|T" and 1 .. a == "1|T")
  assert("p" .. "q" .. a == "pq|T")
  assert(a .. b .. "c" == "T|T|c")
end
local plain = {}
assert(plain + a == "add" and plain - a == "tabletable")
assert(plain == a)
local other = setmetatable({}, {__add = function() return "other" end})
assert(other + a == "other" and a + other == "add")
local late = setmetatable({}, {})
assert(not pcall(function() return late + 1 end))
getmetatable(late).__add = function() return 7 end
assert(late + 1 == 7)
getmetatable(late).__add = nil
assert(not pcall(function() return late + 1 end))
local viaCall = setmetatable({}, {__add = setmetatable({}, {__call = function(self, x, y) return y end})})
assert(viaCall + 5 == 5)
debug.setmetatable(1, {__add = function() return "never" end, __concat = function() return "never" end,
  __index = function(_, k) return k end})
assert(1 + 1 == 2 and 1 .. 2 == "12" and (5).foo == "foo")
assert(1 + a == "never" and a + 1 == "add")
debug.setmetatable(1, nil)
local c = setmetatable({}, {__call = function(self, ...) return self, select("#", ...), ... end})
local s, n, p, q = c(1, nil)
assert(s == c and n == 2 and p == 1 and q == nil)
assert(select(2, c()) == 0)
assert(select(2, c(table.unpack({}, 1, 200))) == 200)
local fixed = setmetatable({}, {__call = function(self, x, y) return x, y end})
local u, v, w = fixed(1, 2, 3)
assert(u == 1 and v == 2 and w == nil)
assert(select("#", fixed()) == 2)
local tail = function(...) return fixed(...) end
assert(tail(8) == 8)
local nest = setmetatable({}, {__call = c})
local n1, n2, n3 = nest(4)
assert(n1 == c and n2 == 2 and n3 == nest)
local deep = setmetatable({}, {__call = function(self, k) if k == 0 then return 0 end return 1 + self(k - 1) end})
assert(deep(20000) == 20000)
local bad = setmetatable({}, {__add = function() error("boom", 0) end, __call = function() error("bang", 0) end})
local ok, e = pcall(function() return bad + 1 end)
assert(not ok and e == "boom")
ok, e = pcall(bad)
assert(not ok and e == "bang")
local Y = setmetatable({}, {
  __add = function(_, x) return coroutine.yield(x) end,
  __lt = function(_, x) return coroutine.yield("lt") end,
  __eq = function() return coroutine.yield("eq") end,
  __len = function() return coroutine.yield("len") end,
  __concat = function() return coroutine.yield("cat") end,
  __call = function(_, x) return coroutine.yield(x) end})
local co = coroutine.wrap(function()
  local r = {Y + 1, Y < Y, Y == setmetatable({}, getmetatable(Y)), #Y, Y .. "x", (Y("c"))}
  return table.concat({tostring(r[1]), tostring(r[2]), tostring(r[3]), tostring(r[4]), tostring(r[5]), tostring(r[6])}, ",")
end)
assert(co() == 1)
assert(co("A") == "lt")
assert(co(false) == "eq")
assert(co(1) == "len")
assert(co("L") == "cat")
assert(co("C") == "c")
assert(co("D") == "A,false,true,L,C,D")
return "ok"
`
	L := New()
	defer L.Close()
	if _, err := L.DoString(src); err != nil {
		t.Fatal(err)
	}
}

func TestStringKeyFastPaths(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
local log = {}
local m = {__newindex = function(t, k, v) log[#log + 1] = k; rawset(t, k, v) end,
  __index = function(t, k) return "?" .. k end}
local t = setmetatable({}, m)
local names = {"alpha", "beta", "gamma", "delta", ("long"):rep(20)}
for round = 1, 3 do
  for i, k in ipairs(names) do t[k] = i * round end
  for i, k in ipairs(names) do assert(t[k] == i * round) end
end
assert(#log == 5)
t[names[1]] = nil
assert(t[names[1]] == "?alpha")
t[names[1]] = 9
assert(#log == 6 and t.alpha == 9)
t.fresh = 1; t.fresh = 2
assert(#log == 7 and t.fresh == 2 and t.none == "?none")
local k = "al"; k = k .. "pha"
assert(t[k] == 9); t[k] = 10
assert(t.alpha == 10 and #log == 7)
local lk = ("lo" .. "ng"):rep(20)
assert(t[lk] == 15); t[lk] = 16
assert(t[names[5]] == 16 and #log == 7)
local u = setmetatable({}, {})
u.a = 1
local seen
getmetatable(u).__newindex = function(_, key) seen = key end
u.b = 2; u.a = 3
assert(seen == "b" and rawget(u, "b") == nil and u.a == 3)
local side = {}
getmetatable(u).__newindex = side
u.c = 4
assert(side.c == 4 and rawget(u, "c") == nil)
getmetatable(u).__newindex = nil
u.d = 5; u.e = nil
assert(rawget(u, "d") == 5)
`); err != nil {
		t.Fatal(err)
	}
}

func TestMetaOperatorDepthAndHook(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
local V = {}
local function new(n) return setmetatable({n = n}, V) end
V.__add = function(a, k) if k == 0 then return a.n end return 1 + (a + (k - 1)) end
V.__lt = function(a, b) if a.n == 0 then return true end return new(a.n - 1) < b end
V.__eq = function(a, b) if a.n == 0 then return false end return new(a.n - 1) == b end
V.__unm = function(a) return a.n end
V.__sub = function(a, b, c) return c end
V.__mul = function(...) return select("#", ...) end
local function all()
  assert(new(5) + 150 == 155)
  assert(new(150) < new(1) and not (new(150) == new(1)))
  assert(-new(4) == 4 and new(1) - 1 == nil and new(1) * 2 == 2)
end
all()
local co = coroutine.wrap(function() all() return "done" end)
assert(co() == "done")
local calls = 0
debug.sethook(function() calls = calls + 1 end, "c")
local r = new(1) + 10
debug.sethook()
assert(r == 11 and calls == 14)
local ok, e = pcall(function() return new(1) + math.huge end)
assert(not ok and tostring(e):find("C stack overflow"))
V.__div = function(a, b) local x = nil; return x.y end
ok, e = pcall(function() return new(1) / 2 end)
assert(not ok and e:find("index a nil value %(local 'x'%)"))
`); err != nil {
		t.Fatal(err)
	}
}

func TestMetaHooks(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
local V = {}
for _, k in ipairs{"add", "index", "newindex", "lt", "eq", "len", "concat", "call", "unm"} do
  V["__" .. k] = function() return 1 end
end
local a, b = setmetatable({}, V), setmetatable({}, V)
for name, f in pairs{
  add = function() return (a + 1) end, index = function() return (a.q) end, newindex = function() a.q = 1 end,
  lt = function() return (a < b) end, eq = function() return (a == b) end, len = function() return (#a) end,
  concat = function() return (a .. "x") end, call = function() return (a()) end, unm = function() return (-a) end,
} do
  local n = {call = 0, ["return"] = 0, line = 0}
  debug.sethook(function(e) n[e] = n[e] + 1 end, "crl")
  f()
  debug.sethook()
  assert(n.call == 3 and n["return"] == 3 and n.line == 4, name .. n.call .. n["return"] .. n.line)
end
`); err != nil {
		t.Fatal(err)
	}
}
