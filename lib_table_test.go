package oboro

import (
	"testing"
)

func TestSortCall(t *testing.T) {
	L := New()
	f, err := L.Load(`
local function check(n, f)
  local t = {} for i = 1, n do t[i] = {k = i * 7919 % n} end
  table.sort(t, f)
  for i = 2, n do assert(not f(t[i], t[i-1])) end
end
local lt = function(a, b) return a.k < b.k end
for _, n in ipairs{2, 3, 16, 17, 500, 20000} do
  check(n, lt)
  check(n, function(...) local a, b = ... return a.k > b.k end)
  check(n, function(a, b, c, d) assert(c == nil and d == nil) c, d = 1, 2 return a.k < b.k end)
  check(n, function(a, b) return lt(a, b) end)
  check(n, function(a, b) local x = 0 local f = function() x = x + 1 end f() return a.k < b.k end)
end
check(50, function(a, b) local c <close> = setmetatable({}, {__close = function() end}) return a.k < b.k end)
assert(select("#", table.sort({2, 1}, function(a, b) return a < b end)) == 0)
local t = {3, 1, 2}
local co = coroutine.wrap(function()
  local ok, e = pcall(table.sort, t, function() coroutine.yield() end)
  assert(not ok and e == "attempt to yield across a C-call boundary")
  assert(coroutine.isyieldable())
  coroutine.yield(1)
  table.sort(t, function(a, b)
    assert(not pcall(error, "x") and not coroutine.isyieldable())
    return a < b
  end)
  assert(coroutine.isyieldable())
  return table.concat(t, " ")
end)
assert(co() == 1 and t[1] + t[2] + t[3] == 6 and co() == "1 2 3")
local function rec() table.sort({2, 1}, function(a, b) rec() end) end
local ok, e = pcall(rec)
assert(not ok and e:find("C stack overflow"))
assert(not pcall(table.sort, {1, 2, 3, 4, 5}, function() return true end))
local n = 0
for i = 1, 3 do
  local u = {3, 1, 2, 5}
  if i ~= 2 then debug.sethook(function() n = n + 1 end, "crl") end
  table.sort(u, function(a, b)
    if i == 2 then debug.sethook(function() n = n + 1 end, "crl") elseif i == 3 then debug.sethook() end
    return a < b
  end)
  debug.sethook()
  assert(u[1] == 1 and u[4] == 5)
end
assert(n > 0)
`, "=sort")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(); err != nil {
		t.Fatal(err)
	}
}

func TestSortLt(t *testing.T) {
	L := New()
	f, err := L.Load(`
local function T(k, m) return setmetatable({k = k}, m) end
local function sorted(u) for i = 2, #u do assert(u[i-1].k <= u[i].k) end end
local lt = function(a, b) return a.k < b.k end
local A, B = {__lt = lt}, {__lt = function(a, b) return a.k < b.k end}
local C = {__lt = setmetatable({}, {__call = function(_, a, b) return a.k < b.k end})}
local D, n = {}, 0
D.__lt = function(a, b) n = n + 1 if n == 5 then D.__lt = lt end return a.k < b.k end
for _, ms in ipairs{{A}, {A, B}, {C}, {A, B, C}, {D}} do
  local u = {} for i = 1, 60 do u[i] = T(i * 37 % 61, ms[i % #ms + 1]) end
  table.sort(u) sorted(u)
end
assert(n == 5)
local function num(v) return type(v) == "table" and v.k or v end
local M = {__lt = function(a, b) return num(a) < num(b) end}
local u = {5, T(4, M), 1, T(2, M), 7} table.sort(u)
for i = 2, 5 do assert(num(u[i-1]) < num(u[i])) end
local ok, e = pcall(table.sort, {T(1, {__lt = function() error("x", 0) end}), T(2)})
assert(not ok and e == "x")
ok, e = pcall(table.sort, {T(1), T(2)})
assert(not ok and e == "attempt to compare two table values")
local co = coroutine.wrap(function()
  local ok, e = pcall(table.sort, {T(1, {__lt = coroutine.yield}), T(2)})
  assert(not ok and e == "attempt to yield across a C-call boundary")
  ok, e = pcall(table.sort, {T(1, {__lt = function() coroutine.yield() end}), T(2)})
  assert(not ok and e == "attempt to yield across a C-call boundary")
  assert(coroutine.isyieldable()) coroutine.yield(1) return 2
end)
assert(co() == 1 and co() == 2)
local h = 0
local H = {__lt = function(a, b) debug.sethook(function() h = h + 1 end, "crl") return a.k < b.k end}
u = {T(3, H), T(1, H), T(2, H)} table.sort(u) debug.sethook() sorted(u) assert(h > 0)
`, "=sortlt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(); err != nil {
		t.Fatal(err)
	}
}
