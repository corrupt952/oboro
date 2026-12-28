package syntax

import (
	"strconv"
	"strings"
	"testing"
)

var benchParts = []string{`
-- Account@: a small class with inheritance.
-- Balances are kept in cents, so that no rounding errors build up over time.
local Account@ = {}
Account@.__index = Account@
Account@.count = 0

--- Creates a new account.
-- @param owner   name of the owner
-- @param balance initial balance (optional)
function Account@.new(owner, balance)
  local self = setmetatable({}, Account@)
  self.owner = owner or "nobody"
  self.balance = balance or 0
  self.history = {}
  Account@.count = Account@.count + 1
  return self
end

function Account@:deposit(amount, note)
  if type(amount) ~= "number" or amount <= 0 then
    error("invalid amount: " .. tostring(amount), 2)
  end
  self.balance = self.balance + amount
  self.history[#self.history + 1] = { kind = "deposit", amount = amount, note = note }
  return self.balance
end

function Account@:withdraw(amount)
  if amount > self.balance then
    return nil, string.format("%s has only %d.%02d", self.owner, self.balance // 100, self.balance % 100)
  end
  self.balance = self.balance - amount
  table.insert(self.history, { kind = "withdraw", amount = amount })
  return self.balance
end

function Account@:__tostring()
  return "Account(" .. self.owner .. ", " .. self.balance .. ")"
end
`, `
-- Splits a string at each separator; empty fields are kept.
local function split@(text, sep, limit)
  local result, start = {}, 1
  while true do
    local first, last = text:find(sep, start, true)
    if not first or (limit and #result + 1 >= limit) then
      break
    end
    result[#result + 1] = text:sub(start, first - 1)
    start = last + 1
  end
  result[#result + 1] = text:sub(start)
  return result
end

local function trim@(s) return (s:gsub("^%s+", ""):gsub("%s+$", "")) end

local function parseConfig@(text)
  local config, section = {}, "default"
  for number, line in ipairs(split@(text, "\n")) do
    line = trim@(line)
    if line == "" or line:sub(1, 1) == "#" then
      goto continue
    end
    do
      local name = line:match("^%[([%w_]+)%]$")
      if name then
        section = name
        config[section] = config[section] or {}
      else
        local key, value = line:match("^([%w_.]+)%s*=%s*(.*)$")
        if not key then
          return nil, ("line %d: cannot parse '%s'"):format(number, line)
        elseif value == "true" or value == "false" then
          value = value == "true"
        elseif tonumber(value) then
          value = tonumber(value)
        end
        config[section][key] = value
      end
    end
    ::continue::
  end
  return config
end
`, `
local settings@ = {
  title = "Example number @",
  version = { 1, 4, @ },
  debug = false,
  colors = {
    background = 0x1e1e2e,
    foreground = 0xcdd6f4,
    accent = 0x89b4fa,
    ["error"] = 0xf38ba8,
  },
  sizes = { 8, 10, 12, 14, 18, 24, 36, 48.5, 72.25, 1e3 },
  keys = {
    { key = "ctrl+s", action = "save", enabled = true },
    { key = "ctrl+o", action = "open", enabled = true },
    { key = "ctrl+shift+p", action = "palette", enabled = false },
    { key = 'esc', action = 'cancel' },
  },
  help = [[
Usage: example [options] file...

  -h, --help      show this text
  -v, --verbose   print more messages
  -o FILE         write the output to FILE
]],
  on_error = function(message, level)
    io.stderr:write("[", level or "error", "] ", message, "\n")
  end,
}
`, `
--[[
  Matrix helpers. All matrices are arrays of rows,
  and every function returns a new matrix.
]]
local function multiply@(a, b)
  local rows, cols, inner = #a, #b[1], #b
  local c = {}
  for i = 1, rows do
    local row, ai = {}, a[i]
    for j = 1, cols do
      local sum = 0.0
      for k = 1, inner do
        sum = sum + ai[k] * b[k][j]
      end
      row[j] = sum
    end
    c[i] = row
  end
  return c
end

local function hash@(s)
  local h = 5381
  for i = 1, #s do
    h = ((h << 5) + h ~ s:byte(i)) & 0xffffffff -- keep 32 bits
  end
  return h
end

local cache@ <const> = setmetatable({}, { __mode = "k" })
local function memoize@(f)
  return function(x, ...)
    local value = cache@[x]
    if value == nil then
      value = f(x, ...)
      cache@[x] = value
    end
    return value
  end
end
`, `
local function sorted@(t, compare)
  local keys, n = {}, 0
  for k in pairs(t) do
    n = n + 1
    keys[n] = k
  end
  table.sort(keys, compare or function(a, b) return tostring(a) < tostring(b) end)
  local i = 0
  return function()
    i = i + 1
    local k = keys[i]
    if k ~= nil then return k, t[k] end
  end
end

-- Prints a table, one field on each line, nested tables indented.
local function dump@(value, indent, seen)
  indent, seen = indent or "", seen or {}
  if type(value) ~= "table" then
    return type(value) == "string" and ("%q"):format(value) or tostring(value)
  elseif seen[value] then
    return "<cycle>"
  end
  seen[value] = true
  local out = { "{" }
  for k, v in sorted@(value) do
    out[#out + 1] = indent .. "  [" .. dump@(k, "", seen) .. "] = " .. dump@(v, indent .. "  ", seen) .. ","
  end
  out[#out + 1] = indent .. "}"
  seen[value] = nil
  return table.concat(out, "\n")
end

repeat
  local line = io.read("l")
  local ok, message = pcall(dump@, line)
  if not ok then print("failed:", message) end
until line == nil or line == "quit"
`}

func benchChunk(i int) string {
	return strings.ReplaceAll(benchParts[i%len(benchParts)], "@", strconv.Itoa(i))
}

func benchSource(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		b.WriteString("do")
		b.WriteString(benchChunk(i))
		b.WriteString("end\n")
	}
	return b.String()
}

const benchSize = 256 << 10

func TestBenchSource(t *testing.T) {
	src := benchSource(benchSize)
	if got := parseResult(src); got != "" {
		t.Error(got)
	}
	if got := oracle(t, []string{src})[0]; got != "" {
		t.Errorf("lua5.5: %s", got)
	}
}

func BenchmarkParse(b *testing.B) {
	for _, bench := range []struct {
		name string
		size int
	}{{"small", 1}, {"large", benchSize}} {
		b.Run(bench.name, func(b *testing.B) {
			src := benchSource(bench.size)
			b.SetBytes(int64(len(src)))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := Parse("=bench", src); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkLex(b *testing.B) {
	src := benchSource(benchSize)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		var in interner
		in.init(len(src))
		var l lexer
		l.init("bench", src, &in)
		for l.next(); l.tok != tEOF; l.next() {
		}
	}
}
