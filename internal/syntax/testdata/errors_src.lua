-- Invalid Lua sources, one per line. ¶ represents a newline. Long or control-char cases are built below.
local list = {}
local function add(s) list[#list + 1] = s end
local function lines(text)
  for l in text:gmatch("[^\n]+") do add((l:gsub("¶", "\n"))) end
end

-- Lexer
lines [==========[
x = "abc
x = 'abc
x = "abc¶"
x = 'abc¶def'
x = "abc\
x = "abc\¶
x = "\q"
x = "abc\qdef"
x = '\c'
x = "\
x = "\x"
x = "\x1"
x = "\xg0"
x = "\x0g"
x = "\xzz"
x = "ab\x4"
x = "\256"
x = "\300 tail"
x = "\999"
x = "\2555 \256"
x = "\u"
x = "\u41"
x = "\u{"
x = "\u{}"
x = "\u{41"
x = "\u{41 }"
x = "\u{g}"
x = "\u{80000000}"
x = "\u{FFFFFFFFFF}"
x = "\u{7FFFFFFFF}"
x = "\u{41
x = "\z
x = "\z   ¶¶  \q"
x = "\z ¶ abc
x = "a\'b
x = 'it's'
x = "a"b"
x = "\-"
x = "\ "
x = "\%"
x = "日本語
x = "日本語\q"
x = "\
x = [[abc
x = [[abc]
x = [==[abc]]
x = [==[abc]=]
x = [==[abc¶def¶ghi]=]¶¶
x = [=abc
x = [=
x = [==
x = [=[
x = [==x]
x = [===
--[[ abc
--[[ abc¶def¶
--[==[ abc ]]
¶¶--[=[ ¶¶ ]]¶ ]==]
x = 1 --[[
return --[==[ x
--[==[
x = 3x
x = 3e
x = 3e+
x = 3e-
x = 3e+x
x = 3.4.5
x = 3..4
x = 1..2
x = 0x
x = 0xg
x = 0x.
x = 0x.p1
x = 0x1p
x = 0x1p+
x = 0x1.8p-
x = 0x1p1f
x = 0xp1
x = 1e5.0
x = 12abc
x = 08a
x = 1_000
x = 0b101
x = 3LL
x = 3f
x = .5x
x = .5.5
x = 5..
x = 1.e
x = 1e1e1
x = 0x1..2
x = 0x1.1.1
x = 99999999999999999999x
x = 1¶y = 2z
x=1y=2
x = "a\¶¶"
local x<const>=1
x = 3@
@
@x
x @ 1
x = $y
x = `a`
x = a ! b
x = !a
x != 1
x = a ? b : c
\
x = \n
x = "a" \ "b"
x = é
é = 1
日本 = 1
x = 1; # comment
#
# x
#!/usr/bin/lua¶x = 1
x = a && b
x = a || b
x += 1
x -= 1
x ++
x = x++
x --> 1
x = ~= 1
x = 'a' 'b'
x = 'a¶
x = 'a' .. 'b¶
x = "\1234"  "\400"
x = "\0a\25x\2561"
]==========]
add("x = \0") add("\0") add("x\0y = 1") add("x = 1 \1") add("\127") add("x = \"a\0b\n\"") add("x = \"a\0b") add("x = \"\\\0\"")
add("\255") add("\239\187\191x = 1") add("x = \200\201") add("x = 1\r\ny = = 2") add("\r\r\n\n\rx = = 2") add("x\n\r\n\ry = =")
add("x = \"a\r\"") add("x = \"a\\\r\n b\" \n =") add("x = \"a\\\n\r b\" \r =") add("--[[\r\n\r\n]] =") add("[[\r\r\n]]") add("x = [[\n\n\n]] =")
add("\f\v\t =") add("-- comment\n\n=") add("x = \"\\u{7FFFFFFF}\\xff\" y") add("x = 'tab\there' 'x") add("x = \"\\\200\"") add("x = \"\\x\200\"")
add("x = '\200\\q'") add("x = \27") add("x = \"\\x4\n\"") add("x = \"\\12\n\"") add("x = \"\\u{4\n}\"")
add('x = "' .. ("a"):rep(100) .. "\n") add("x = [[" .. ("b"):rep(200)) add("x = " .. ("9"):rep(100) .. "x") add("x = y " .. ("n"):rep(150))
add("x = y [[" .. ("long string "):rep(20) .. "]] z") add('x = y "' .. ("long "):rep(30) .. '" z q')

-- Incomplete expressions
lines [==========[
x =
x = ¶
x = ;
x = )
x = (
x = ()
x = (1
x = (1,2)
x = (1¶¶
x = (¶1¶+2¶y
x = 1 +
x = 1 -
x = 1 *
x = 1 /
x = 1 //
x = 1 %
x = 1 ^
x = 1 ..
x = 1 ==
x = 1 ~=
x = 1 <
x = 1 <=
x = 1 >
x = 1 >=
x = 1 &
x = 1 |
x = 1 ~
x = 1 <<
x = 1 >>
x = a and
x = a or
x = not
x = -
x = #
x = ~
x = - )
x = + 1
x = * 1
x = / 2
x = == 2
x = .. "a"
x = and 1
x = or 1
x = 1 1
x = 1 + + 1
x = 1 + * 2
x = a b
x = a not b
x = a.
x = a.1
x = a."b"
x = a.end
x = a.b.
x = a.nil
x = a:
x = a:b
x = a:b + 1
x = a:b.c()
x = a:1()
x = a:end()
x = a:b:c()
x = a[
x = a[1
x = a[]
x = a[1¶
x = a[1¶¶]]
x = a[1,2]
x = a[1 2]
x = a(
x = a(1
x = a(1,
x = a(1,)
x = a(,1)
x = a(1 2)
x = a(1¶,2¶
x = a(¶¶b¶
x = a(b(c(
x = a{
x = a{1
x = a.b(1)(2
x = "a".b
x = "a":b()
x = "a" "b"
x = {}.a
x = {}()
x = 1.a
x = nil()
x = nil.a
x = true.x
x = function() end()
x = ...a
x = ...()
x = {
x = {1
x = {1,
x = {1,,2}
x = {,}
x = {;}
x = {1;;}
x = {1 2}
x = {a=}
x = {a=1
x = {a=1,¶b=2¶
x = {a=1¶b=2}
x = {[1]}
x = {[1]=}
x = {[1]=1
x = {[1=2}
x = {[]=1}
x = {[1] 2}
x = {1=2}
x = {"a"=2}
x = {a.b=2}
x = {a:b=2}
x = {end}
x = {end=1}
x = {return 1}
x = {f(}
x = {(1}
x = {[f(]=1}
x = {¶{¶{¶
x = {1, 2)
x = {1, 2]
x = a[(1]
x = (a]
x = (a}
x = f(a}
x = f(a]
x = f[a)
x = 1, 
x, y =
x, y = 1,
x = then
x = do
x = end
x = local
x = goto
x = if
x = while
x = return
x = break
x = in
x = until
x = else
x = :: a
x = a :: b
x = 1 = 2
x = y = 2
x = <close>
]==========]

-- Functions and varargs
lines [==========[
x = function
x = function(
x = function()
x = function(a
x = function(a,
x = function(a,)
x = function(,a)
x = function(a b)
x = function(...,a)
x = function(...a)
x = function(...a) a = 1 end
for i = 1, 2 do i = 3 end
local x <const> = 1; for x = 1, 2 do x = 3 end
for k, v in pairs(x) do k = 1 end
local <const> a, b = 1, 2; b = 3
global <const> a = 1; a = 2
global <const> *; y = 1
global <close> a = 1
global none; y = 1
global a; do global b end; return b
x = function(..., ...)
x = function(1)
x = function("a")
x = function(a.b)
x = function(nil)
x = function(self, end)
x = function(a=1)
x = function a() end
x = function() end end
x = function() return
x = function() return 1 2 end
x = function() x end
x = function()¶¶  local y = 1¶
x = function(¶a¶,b¶
function
function f
function f(
function f()
function f(a
function f() return 1
function f()¶  x = 1¶¶
function f()¶ if x then¶ end¶
function f()¶ if x then¶ y()¶end
function 1() end
function "f"() end
function f.() end
function f.1() end
function f.a.() end
function f:() end
function f:a.b() end
function f:a:b() end
function f[1]() end
function f() end)
function (a) end
function () end
function f() end end
function f{} end
function f "a" end
function f() return 1; 2 end
function f() return; return end
function end() end
function f.end() end
function f(a) ... end
function f() return ... end
function f() local a = ... end
function f() x = {...} end
function f() g(...) end
function f(...) return function() return ... end end
function f(...) local function g() print(...) end end
function f(a, b)¶ return a + ...¶end
x = function() return ... end
x = function(a) return (...) end
x = function() return ..., 1 end
local function
local function f
local function f(
local function f.a() end
local function f:a() end
local function 1() end
local function () end
local function f() return ... end
local function f()
local function f() end end
...
... = 1
...()
return function() return ... end
]==========]

-- local and attributes
lines [==========[
local
local 1
local "a"
local x =
local x = = 1
local x,
local x, = 1
local x y
local x.y = 1
local x[1] = 1
local x: = 1
local (x) = 1
local x, 1
local end
local nil = 1
local if = 1
local ...
local x += 1
local x <
local x <const
local x <const = 1
local x <> = 1
local x <1> = 1
local x <"const"> = 1
local x <constant> = 1
local x <foo> = 1
local x <Close> = 1
local x <foo>
local x <foo
local x <end> = 1
local x <const>, y <bar> = 1, 2
local x <const><close> = 1
local x <close>, y <close> = 1, 2
local x <close>, y <const>, z <close> = 1
local a, b <close>, c <close>
¶¶local x <close>, y, z <close> = 1¶
local x <const> = 1; x = 2
local x <const> = 1 x = 2
local x <const> = 1¶¶x = 2¶
local x <const> = 1¶x =¶ 2 y = 3
local x <const> = "a"; x = "b"
local x <const> = nil; x = 1
local x <const> = {}; x = 1
local x <const>; x = 1
local x <close> = nil; x = 1
local x <const> = 1; x, y = 1, 2
local x <const> = 1; y, x = 1, 2
local x <const> = 1; y, x, z = 1
local x <const>, y <const> = 1, 2; x, y = 2, 1
local x <const> = 1; function x() end
local x <const> = {}; function x() end
local x <close> = nil; function x() end
local x <const> = f(); return function() x = 2 end
local x <const> = 1; return function() x = 2 end
local x <const> = 1; return function() return function() x = 2 end end
local x <close> = f(); local function g() x = 2 end
local x <const> = 1; for i = 1, 2 do x = i end
local x <const> = 1; do local x = 2; x = 3 end x = 4
local x <const> = 5; x = x = 1
local x <const> = 1; x
local x <const> = 1; (x) = 1
local a <const>, b <const>, c = 1, 2; b = 1
local a <const>, b, c <const> = 1, 2; c = 1
local _ENV <const> = {}; _ENV = 1
local x <const> = 3; local y <const> = x; y = 1
local x <const> = -3; x = 1
local x <const> = 3 + 4; x = 1
local x <const> = 1; x, x = 1, 2, 3
local x <const = 1¶
local x <const>= 1, 
local function f <const>() end
for x <const> = 1, 2 do end
function f(x <const>) end
x <const> = 1
]==========]

-- Assignments and expression statements
lines [==========[
x
x¶
x y
x y = 1
x, y
x,
x, = 1
, x = 1
= 1
x = = 1
x.y
x.y.z
x[1]
x.y z
x:y
x:y = 1
x:y() = 1
x()= 1
x() = 1
x().y
x() y
x(), y = 1, 2
y, x() = 1, 2
y, x:z() = 1
y, z
y, z z = 1
y, 1 = 1
y, "a" = 1
y, (z) = 1
y, local z = 1
(x) = 1
(x)
(x).y
(x)()= 2
(x, y) = 1
((x)) = 1
(x + 1) = 1
()
(
(x
)
]
}
{
{}
{} = 1
{}.x = 1
[
[1]
[x] = 1
[[a]]
"a"
"a" = 1
"a".x = 1
"a":f()
1
1 = 1
1 = x
nil
nil = 1
true = 1
false
not x
-x
-x = 1
#x
~x
x + 1
x + 1 = 2
x == 1
x < 1
x .. y
x and y()
f() + 1
f() g
f() 1
f() "a" b
f().x, 1 = 1
f{}.x
f""=1
end
x = 1 end
x = 1¶end
do end end
then
else
elseif x then
until
until x
in
and
or
.
..
:
::
,
;;;x
;,
>
<
==
~=
//
&
|
<<
>>
%
^
+
*
/
]==========]

-- Block statements
lines [==========[
do
do¶
do x = 1
do¶¶x = 1¶
do do end
do¶ do¶ end¶
do until x
do else end
do )
if
if x
if x then
if x then¶y()
if x then¶¶y()¶¶
if then end
if x end
if x do end
if x¶ y() end
if x then else
if x then¶ else¶ y()¶
if x then elseif
if x then elseif y
if x then elseif y then
if x then¶ elseif y then¶ z()¶
if x then else else end
if x then else elseif y then end
if x then elseif y end
if x then elseif then end
if x then y end
if x = 1 then end
if (x then end
if (x¶ then end
if x then end end
if x then else if y then end
if local x then end
if x then until y
if x then )
if x, y then end
while
while x
while x do
while x do¶¶ y()¶
while do end
while x then end
while x¶do¶
while x end
while x do end end
while x = 1 do end
while x do until
while true do break
while x do )
repeat
repeat x()
repeat¶¶ x()¶
repeat x() end
repeat¶x()¶end
repeat until
repeat until )
repeat until end
repeat break
repeat do until x
repeat until x y
repeat until x, y
repeat repeat until x
for
for x
for 1
for x =
for x = 1
for x = 1,
for x = 1 do end
for x = 1, 2
for x = 1, 2 do
for x = 1, 2¶ do¶¶
for x = 1, 2, do end
for x = 1, 2, 3
for x = 1, 2, 3, 4 do end
for x = 1, 2, 3 do
for x = , 2 do end
for x = do end
for x = 1, 2 then end
for x in
for x in y
for x in y do
for x in y do¶ z()¶¶
for x in do end
for x in y, do end
for x in y then end
for x, in y do end
for x, y
for x, y = 1, 2 do end
for x, 1 in y do end
for x y in z do end
for x.y = 1, 2 do end
for x.y in z do end
for x of y do end
for (x) in y do end
for x = 1, 2 do end end
for x in y do until
for end = 1, 2 do end
for x == 1, 2 do end
for i = 1, 10 do x end
for ... in x do end
return 1 2
return 1,
return ,
return = 1
return return
return 1 return 2
return; x = 1
return;;
return 1; x()
return x = 1
return do end
return end
return (
return (1
return {
return f(
return "a" "b" c
return 1 end
return local x
do return 1 x = 2 end
do return end return x y
if x then return 1 y() end
]==========]

-- Matching delimiters and end lines
lines [==========[
x = (¶1
x = (¶1¶]
x = f(¶1,¶2
x = f(¶1,¶2¶}
x = a[¶1
x = a[¶1¶)
x = {¶1,¶2
x = {¶1,¶2¶)
x = {¶[¶1¶}
x = {¶[¶1¶]¶}
do¶¶)
if x then¶¶)
if x then¶else¶¶)
if x then¶elseif y then¶¶)
while x do¶¶)
for i = 1, 2 do¶¶)
for i in y do¶¶)
repeat¶¶)
function f()¶¶)
local function f()¶¶)
x = function()¶¶)
function f(¶a¶
function f(¶a¶]
¶function f()¶ do¶ while x do¶ end¶ end¶
¶function f()¶ do¶ while x do¶ end¶ end¶return
f(function()¶ x()¶)
f(function()¶ x()¶end
f({¶a = function()¶ x()¶}¶)
while x¶do¶ y()¶
for x¶in¶y¶do¶
local t = {¶ a = {¶ b = {¶ }¶ }¶
if a then¶ if b then¶ if c then¶ end¶ end¶
]==========]

-- goto, labels, and break
lines [==========[
break
break¶
x = 1¶¶break¶
do break end
if x then break end
function f() break end
while x do function f() break end end
while x do local f = function()¶ break¶ end end
repeat until (function() break end)()
for i = 1, 2 do end break
break break
goto
goto 1
goto "a"
goto end
goto = 1
goto a
¶¶goto a¶
goto a b
goto a.b
goto continue
do goto a end
goto a; do ::a:: end
do ::a:: end goto a
goto a; function f() ::a:: end
::a:: function f() goto a end
::a:: x = function()¶ goto a¶ end
function f() goto a end ::a::
function f()¶¶ goto a¶ end¶ x = 1
while x do goto continue end
while x do goto continue; local y; ::continue:: y = 1 end
goto a; local x; ::a:: x = 1
goto a; local x; ::a:: return
goto a; local x; ::a:: ; ::b:: y()
goto a¶local x¶local y¶::a::¶y()
do goto a; local x; ::a:: x() end
do goto a end; local x; ::a:: x()
do do goto a end local x ::a:: x() end
do do goto a end local x do end ::a:: do end end
goto a; local function f() end ::a:: f()
goto a; local x <const> = 1; ::a:: x()
goto a; local x <close> = nil; ::a:: x()
repeat goto a; local x; ::a:: until x
repeat goto a; local x; ::a:: until true
repeat¶ goto a¶ local x¶ ::a::¶until x
repeat local x; goto a; local y; ::a:: ; until x
::a:: ::a::
::a::¶¶::a::
::a:: do ::a:: end
::a:: while x do ::a:: end
do ::a:: ::a:: end
::a:: x() ::b:: y()¶::a::
function f() ::a::¶ ::b:: ::a:: end
::
::a
::a:
::a: :
::a x()
:: 1 ::
::end::
::"a"::
:: ::
::a::b::
::a:: x
goto a goto b
goto a goto b ::b::
goto a goto b ::a::
if x then goto a else goto b end ::a::
for i = 1, 2 do goto a end
for i = 1, 2 do¶ goto a¶ local b¶ ::a::¶ b()¶end
goto break
]==========]

-- Limits and deep nesting
local R = string.rep
local function names(n, p) local t = {} for i = 1, n do t[i] = p .. i end return table.concat(t, ",") end
add("local " .. names(201, "a"))
add("local " .. names(300, "a") .. " = 1")
add("local " .. names(200, "a") .. "\nlocal b")
add("local " .. names(200, "a") .. "\nlocal b = 1")
add("local " .. names(200, "a") .. "\nlocal function b() end")
add("local " .. names(198, "a") .. "\nfor i = 1, 2 do end")
add("local " .. names(197, "a") .. "\nfor i in x do end")
add("local " .. names(199, "a") .. "\ndo local b, c end")
add("function f(" .. names(201, "a") .. ") end")
add("function f:g(" .. names(200, "a") .. ") end")
add(R("local a\n", 201))
add("function f()\n" .. R("local a\n", 201) .. "end")
do -- Upvalues are limited to 255
  local s = "local " .. names(150, "a") .. "\nfunction f()\nlocal " .. names(150, "b") .. "\nfunction g()\n"
  for i = 1, 150 do s = s .. "a" .. i .. "()\n" end
  for i = 1, 150 do s = s .. "b" .. i .. "()\n" end
  add(s .. "end end")
  add("\n" .. s:gsub("%(%)\n", " = 1\n") .. "end end")
end
for _, u in ipairs { "(", "{", "f(", "a[", "f{", "- ", "not ", "#", "~", "-(-", "function() return ", "{[", "{a=", "a..", "2^", "1+(", "a and (", "function() x = ", "-(", "{(" } do
  add("x = " .. R(u, 300)) add("return " .. R(u, 300) .. "1")
end
for _, u in ipairs { "do ", "while x do ", "repeat ", "if x then ", "for i = 1, 2 do ", "for i in x do ", "function f() ", "local function f() ", "do\n", "if x then else ", "x = function() " } do
  add(R(u, 300))
end
add("x = " .. R("(", 300) .. "1" .. R(")", 300)) add("x = " .. R("{", 300) .. R("}", 300))
add("x = " .. R("-", 1) .. R(" -", 300) .. "1") add("x = " .. R("a..", 300) .. "a") add("x = " .. R("2^", 300) .. "2")
add(R("do ", 300) .. R("end ", 300)) add("x = " .. R("not ", 300) .. "x")
add("x = " .. R("(", 100) .. "1" .. R(")", 99)) add("x = " .. R("(", 100) .. "1" .. R(")", 101))
add(R("do ", 100) .. R("end ", 99)) add(R("do ", 100) .. R("end ", 101)) add("x = " .. R("{", 100) .. R("}", 99))
add("if x then" .. R(" elseif x then", 300)) add(R("a,", 300) .. "a = 1") add("a" .. R(",a", 300) .. " = 1")

-- Opening paren of a call on a different line from the callee; error reports the paren line
add("f\n(1\n;") add("f\n(g h)()") add("f\n(1") add("x = f\n.a\n:b\n(1\n;") add("f(1)\n(2\n;")

-- Rejected by reference Lua due to VM register limits
add("x = f(" .. names(300, "a") .. ")") add("return " .. names(300, "a")) add("local x = f(" .. R("f(1,", 254) .. "1" .. R(")", 254) .. ")")
return list
