-- Valid Lua sources, one per line. ¶ represents a newline.
local list = {}
local function add(s) list[#list + 1] = s end
local function lines(text)
  for l in text:gmatch("[^\n]+") do add((l:gsub("¶", "\n"))) end
end
add ""
lines [==========[
 
¶
;
;;;
-- c
--
--[[ x ]]
--[==[ ]] ]=] ]==]
--[ x
--[= x
--[=x¶y = 1
---[[ x¶y = 1
--[[¶]]y = 1
x = 1
x = 1;
x = 1; ;
x = 1 y = 2
x = "a"y = 'b'
x, y = 1
x, y, z = 1, 2, 3
x, y = y, x
x, x = 1, 2
x = 1, 2, 3
x.y = 1
x.y.z = 1
x[1] = 1
x[y][z] = 1
x[y].z, w = 1, 2
x().y = 1
x().y, z()[1] = 1
x:y().z = 1
(x).y = 1
(x)[1] = 1
(x or y).z = 1
("a").b = 1
({}).x = 1
(x)()
(x):y()
("a"):rep(1)
(f)()¶(g)()
((((x))))()
f()
f(1)
f(1, 2, ...)
f((...))
f{}
f{1, 2}
f"a"
f'a'
f[[a]]
f[==[a]==]
f"a""b"
f{}{}
f"a"{}()[1]()
f.g()
f.g.h()
f:g()
f:g{}
f:g"a"
f:g[[a]]
f:g():h():i()
f[1]()
f[1]:g()
f(function() end)
f¶()
f¶"a"
x = f¶(g or h)()
x = a.b.c
x = a . b
x = a["b"]
x = a[ [[b]] ]
x = a[b[c[d]]]
x = a:b()
x = a:b "c"
x = (a)
x = (f())
x = (...)
x = ...
x = nil
x = true
x = false
x = not true
x = not not x
x = -1
x = - -1
x = -x
x = #x
x = #"abc"
x = ~x
x = ~~1
x = -#x
x = not #-~x
x = #{}
x = -"2"
x = -nil
x = -{}
x = not nil
x = 1 + 2
x = 1 - 2
x = 1 * 2
x = 1 / 0
x = 1 // 0
x = 1 % 0
x = 1 // 0.0
x = 1 ^ 2 ^ 3
x = -2 ^ 2
x = 2 ^ -2
x = 2 ^ - - 2
x = 2 ^ not x
x = a .. b .. c
x = 1 .. 2
x = 1 ..2
x = "a".."b"
x = "a"..1 .."b"
x = a == b
x = a ~= b
x = a < b
x = a <= b
x = a > b
x = a >= b
x = 1 < 2 == true
x = a < b < c
x = a == b == c
x = a & b | c ~ d
x = a << 1 >> 2
x = a ~ ~b
x = a~b
x = a and b or c
x = a or b and c
x = not a == b
x = nil and 1
x = 1 and nil
x = "a" and 2
x = nil or 1
x = nil == 1
x = nil + 1
x = {} + 1
x = "10" + 5
x = 1 & 1.5
x = 1 << 64
x = 1 >> -1
x = 1 + 2 * 3 - 4 / 5 // 6 % 7 ^ 8 .. 9 << 10 >> 11 & 12 ~ 13 | 14 < 15 and 16 or 17
x = (a + b) * c
x = (a, b)[1]
]==========]
list[#list] = nil -- last line above is invalid
lines [==========[
x=1 y=2
x = 0
x = 00012
x = 3.
x = .5
x = 3.14
x = 3e10
x = 3E+10
x = 3e-10
x = 3.e2
x = .5e2
x = 0x10
x = 0XaBcDeF
x = 0x.8
x = 0x8.
x = 0x1p4
x = 0x1.8P-3
x = 0x.8p+1
x = 0xA.8
x = 0xep1
x = 9223372036854775807
x = 9223372036854775808
x = -9223372036854775808
x = 0xffffffffffffffff
x = 0x123456789abcdef0123456789
x = 99999999999999999999999999999
x = 1e400
x = 1e-400
x = 1e99999999999999999999
x = 0x1p99999
x = 0.1e1
x = 1--c
x = 3--[[c]]+4
x = ""
x = ''
x = "'"
x = '"'
x = "\""
x = '\''
x = "\a\b\f\n\r\t\v\\"
x = "\0\1\12\123\255"
x = "\1234"
x = "\x41\xfF\x00"
x = "\u{41}\u{0}\u{7FFFFFFF}\u{000000000041}\u{10FFFF}"
x = "a\z   ¶¶   b"
x = "\z"
x = "a\¶b"
x = "日本語"
x = "a--b"
x = "[[a"
x = [[]]
x = [[a]b]]
x = [=[a]]b]=]
x = [[¶a]]
x = [[¶¶a¶]]
x = [==[¶]=]¶]==]
x = [[\q\]]
x = [==[]]==]
x = [[a[[b]]
x = {}
x = {1}
x = {1,}
x = {1;}
x = {1, 2; 3}
x = {a = 1}
x = {a = 1, b = 2;}
x = {[1] = 2}
x = {["a"] = 2, [a] = 3, [a.b] = 4,}
x = {1, a = 2, 3, [4] = 5, f()}
x = {...}
x = {..., 1}
x = {(...)}
x = {f(), g()}
x = {a}
x = {a == 1}
x = {a.b, a[1], a()}
x = {{}, {{}}, {{{}}}}
x = {function() end, a = function() end}
x = {[ [[a]] ] = 1}
x = {¶1¶,¶2¶}
x = {_ENV}
x = {goto1 = 1}
local x
local x = 1
local x, y
local x, y = 1
local x, y = 1, 2, 3
local x, x = 1, 2
local x = x
local x = f(), g()
local x = ...
local x <const> = 1
local x <const>
local x <const> = nil
local x <close> = nil
local x <close>
local x < const > = 1
local x <const>, y <close> = 1, nil
local x <const>, y <const>, z = 1, 2
local x <close>, y <const>, z = nil
local const <const>, close = 1
local x <const> = 1; return x + 1
local x <const> = "a"; return x .. x, {x}, x == x
local x <const> = "a"; return (x):rep(2)
local x <const> = {}; x.a = 1; x[1] = 2
local x <const> = "a"; (x).y = 1
local x <const> = 1; do local x = 2; x = 3 end
local x <const> = 1; local x = 2; x = 3
local x <const> = 1; return function() return x end
local x <const> = 1; return function(x) x = 1 end
local x <const>, y = 1; y = 2
local x <const> = -1; local y <const> = x * 2; return y
local <const> a, b = 1, 2; return a, b
local global = 1; global = 2
local t = {global = 1}; return t.global
global *
global <const> *
global x = 1; return x
global a; do global <const> *; a = 2 end; return a
global function gf(a, ...args) return a, args, ... end
local x <close> = f(); return x
local x <close> = f(); return g(x)
local const = 1; const = 2
local close, attrib
local function f() end
local function f() return f() end
local function f(...) return ... end
local function f(a, ...) local b = ... end
local function f(a, a) end
function f() end
function f(a) end
function f(a, b, ...) end
function f.g() end
function f.g.h() end
function f:g() return self end
function f.g.h:i(...) end
function f() return end
function f() return; end
function f() return 1, 2; end
function f() return g() end
function f() return (g()) end
function f() return ... == 1 end function g(...) end
]==========]
list[#list] = nil -- last line above is invalid
lines [==========[
x = function() end
x = function(...) return ... end
x = function(a, b) return a end
x = (function() end)()
(function() end)()
(function(...) end)(...)
function f(self) end
function f:g(self) end
function f() local x; return function() x = 1; return function() return x end end end
do end
do ; end
do x = 1 end
do do do end end end
do local x end
do return end
do return 1 end
do return 1; end
if x then end
if x then y() end
if x then else end
if x then y() else z() end
if x then elseif y then end
if x then elseif y then elseif z then else end
if x then return end
if x then return else return 1 end
if (x) then end
if x == 1 then end
if nil then end
if x then if y then end else end
while x do end
while true do break end
while x do break; end
while x do break y() end
while x do if y then break end end
while x do do break end z() end
while not x do end
repeat until x
repeat local x until x
repeat local x = 1; local y until x == y
repeat break until x
repeat repeat until x until y
repeat local x; local f = function() return x end until x
repeat return until x
repeat if x then break end local y until y
for i = 1, 2 do end
for i = 1, 2, 3 do end
for i = 1, 2 do local i = 3 end
for i = i, i, i do end
for i = 1, 2 do for i = 3, 4 do end end
for i = 1, 2 do break end
for i = 10, 1, -1 do f(i) end
for i in x do end
for i, j in pairs(x) do end
for i, j, k, l, m in a, b, c, d, e do end
for i in f do break end
for _ in f do local g = function() return _ end end
for i in f do goto continue; local x; ::continue:: end
return
return;
return 1
return 1, 2, 3
return ...
return f()
return (f())
return f(), g()
return function() end
return {}
return "a"
return -1;
return not x
return f "a"
return f:g()
::a::
::a:: ::b::
::a:: ;;
goto a ::a::
goto a; ::a::
::a:: goto a
::a:: x() goto a
do goto a end ::a::
goto a; do end ::a:: x()
goto a; local x; ::a::
goto a; local x; ::a:: ;;; ::b::
do goto a; local x; ::a:: end
do goto a; local x; ::a:: ; ::b:: ; end x()
while x do goto a; local y; ::a:: end
while x do if y then goto continue end z() ::continue:: end
do ::a:: end do ::a:: end
::a:: function f() ::a:: goto a end
do ::a:: goto a end ::a::
goto a; do local x; goto b; ::b:: end ::a::
function f() goto a; local x; ::a:: end
repeat goto a; ::a:: local x until x
if x then goto a end ::a::
::a:: local x; local f = function() return x end; goto a
do local x; goto a; ::a:: local y; if y then goto a end end
goto a; do ::b:: goto c end ::a:: goto d; ::c:: ::d::
do local x <close> = nil; goto out end ::out::
while x do local y <close> = nil; break end
local x <const> = 1; x()
local x <const> = 1; x.a = 1
local x <const> = 1; x[1] = 1
local x <const> = "s"; x:f()
_ENV = {}
local _ENV = {}
local _ENV = {}; x = 1
local _ENV <const> = {}; x = 1
local function f(_ENV) return x end
function _ENV.f() end
_ENV.x = 1
_ENV["x"] = 1
for _ENV in f do x = 1 end
self = 1
const = 1
close = 1
_ = 1
_1, a1, A_b = 1
End = 1
nill = 1
x = a.b["c"].d[1]:e(2).f
x = a.b "c" .d
x = f{...}[1]
x = f{a=1,2}.b
x = ({})[1]
x = ({f=1}).f
x = ("x"):rep(3)
x = #a.b[1]
x = -a.b()
x = not a:b()
x = a.b^2
x = 2^a.b
x = a.b..c.d
x = a[-1]
x = a[1.5]
x = a[nil]
x = a[true]
x = a["b c"]
a.b.c.d.e.f = 1
a[1][2][3] = {}
a, b.c, d[1] = f()
a, a.b, a[a] = 1, 2
]==========]
add("x = 1\r\ny = 2\r\n") add("x = 1\ry = 2") add("\t\v\f\r x = 1") add("x = \"a\0b\"") add("x = [[a\0b]]") add("--\0\nx = 1") add("--[[\0]]")
add("x = \"\1\2\200\"") add("x = [[\r\na\r\n]]") add("x = \"a\\\r\nb\"") add("x = \"\\z\r\n\v\f b\"") add("-- \200\201") add("x = \"a\tb\"")
local R = string.rep
local function names(n, p) local t = {} for i = 1, n do t[i] = p .. i end return table.concat(t, ",") end
add("local " .. names(200, "a")) add("function f(" .. names(200, "a") .. ") end") add("function f:g(" .. names(199, "a") .. ") end")
add("local " .. names(199, "a") .. "\ndo local b end\ndo local b end\nlocal b") add(R("local a <const> = 1\n", 200))
add(R("do local a, b, c end\n", 300)) add("local " .. names(196, "a") .. "\nfor i = 1, 2 do end")
add("local " .. names(150, "a") .. "\nfunction f()\nlocal " .. names(150, "b") .. " end")
add("x = " .. R("(", 150) .. "1" .. R(")", 150)) add("x = " .. R("{", 150) .. R("}", 150)) add(R("do ", 150) .. R("end ", 150))
add("x = " .. R("- ", 150) .. "1") add("x = " .. R("a..", 150) .. "a") add("x = " .. R("2^", 150) .. "2") add("x = " .. R("not ", 150) .. "x")
add("if x then" .. R(" elseif x then", 1000) .. " end") add("x = " .. R("1+", 5000) .. "1") add("x = a" .. R(".b", 5000)) add("f" .. R("()", 5000))
add("x = {" .. R("1,", 5000) .. "}") add(R("a,", 150) .. "a = 1") add("f(" .. names(200, "a") .. ")") add(R(";", 5000)) add("x = a" .. R(" and a", 3000))
add(R("::", 0) .. R("do goto a ::a:: end ", 500)) add("x = " .. R("a or b and ", 2000) .. "c") add('x = "' .. R("a", 100000) .. '"')
return list
