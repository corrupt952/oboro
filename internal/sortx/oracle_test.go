package sortx

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const oracleSource = `
local spec = {["inf"]=1/0, ["-inf"]=-1/0}
local decode = {
  i = math.tointeger, f = function(s) return spec[s] or tonumber(s) + 0.0 end,
  s = function(s) return (s:sub(2):gsub("..", function(h) return string.char(tonumber(h, 16)) end)) end}
local encode = {
  i = function(v) return string.format("%d", v) end,
  f = function(v) return v == 0 and "0" or string.format("%.17g", v) end,
  s = function(v) return "x" .. v:gsub(".", function(c) return string.format("%02x", c:byte()) end) end}
decode.i = function(s) return math.tointeger(tonumber(s)) end
local n = 0
local special = {
  i = function(a, b) n = n + 1; local x, y = a % 7, b % 7; if x ~= y then return x < y end return a < b end,
  f = function(a, b) n = n + 1; local x, y = math.abs(a), math.abs(b); if x ~= y then return x < y end return a < b end,
  s = function(a, b) n = n + 1; if #a ~= #b then return #a < #b end return a < b end}
local function lt(a, b) n = n + 1 return a < b end
local function gt(a, b) n = n + 1 return a > b end
for line in io.lines() do
  local ty, order = line:sub(1, 1), line:sub(2, 2)
  local t, dec, enc = {}, decode[ty], encode[ty]
  for w in line:sub(3):gmatch("%S+") do t[#t + 1] = dec(w) end
  n = 0
  table.sort(t, ({d = nil, l = lt, g = gt, c = special[ty]})[order])
  for i = 1, #t do t[i] = enc(t[i]) end
  io.write(n, " ", table.concat(t, " "), "\n")
end`

func lua(t testing.TB, source string, stdin []byte) string {
	path, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 is not installed")
	}
	c := exec.Command(path, "-e", source)
	c.Stdin = bytes.NewReader(stdin)
	out, err := c.Output()
	if err != nil {
		t.Fatalf("lua5.5: %v", err)
	}
	return string(out)
}

type kind[T cmp.Ordered] struct {
	name    string
	encode  func(T) string
	show    func(T) string
	native  func([]T) error
	special func(a, b T) bool
}

func (k kind[T]) order(o byte) func(a, b T) (bool, error) {
	switch o {
	case 'g':
		return func(a, b T) (bool, error) { return a > b, nil }
	case 'c':
		return func(a, b T) (bool, error) { return k.special(a, b), nil }
	}
	return func(a, b T) (bool, error) { return a < b, nil }
}

func hexString(s string) string { return "x" + hex.EncodeToString([]byte(s)) }

func mod7(a int64) int64 { return ((a % 7) + 7) % 7 }

var (
	intKind = kind[int64]{"i", func(v int64) string {
		if v == math.MinInt64 {
			return "0x8000000000000000"
		}
		return strconv.FormatInt(v, 10)
	}, func(v int64) string { return strconv.FormatInt(v, 10) },
		func(s []int64) error { Ints(s); return nil },
		func(a, b int64) bool {
			if x, y := mod7(a), mod7(b); x != y {
				return x < y
			}
			return a < b
		}}
	floatKind = kind[float64]{"f", func(v float64) string {
		if math.IsInf(v, 0) {
			return strings.TrimPrefix(strings.ToLower(fmt.Sprint(v)), "+")
		}
		return strconv.FormatFloat(v, 'x', -1, 64)
	}, nil, Floats, func(a, b float64) bool {
		if x, y := math.Abs(a), math.Abs(b); x != y {
			return x < y
		}
		return a < b
	}}
	stringKind = kind[string]{"s", hexString, hexString,
		func(s []string) error { Strings(s); return nil },
		func(a, b string) bool {
			if len(a) != len(b) {
				return len(a) < len(b)
			}
			return a < b
		}}
)

func (k kind[T]) parse(s string) T {
	var v any
	switch k.name {
	case "i":
		v, _ = strconv.ParseInt(s, 10, 64)
	case "f":
		v, _ = strconv.ParseFloat(s, 64)
	case "s":
		b, _ := hex.DecodeString(s[1:])
		v = string(b)
	}
	return v.(T)
}

func differential[T cmp.Ordered](t *testing.T, k kind[T], arrays [][]T) (n, sorts int) {
	var in bytes.Buffer
	orders := []byte("dgc")
	for _, a := range arrays {
		for _, o := range orders {
			in.WriteString(k.name)
			in.WriteByte(o)
			for _, v := range a {
				in.WriteByte(' ')
				in.WriteString(k.encode(v))
			}
			in.WriteByte('\n')
		}
	}
	out := bufio.NewScanner(strings.NewReader(lua(t, oracleSource, in.Bytes())))
	out.Buffer(nil, 1<<26)
	bad := 0
	for _, a := range arrays {
		for _, o := range orders {
			if !out.Scan() {
				t.Fatal("the oracle's answer is short")
			}
			words := strings.Fields(out.Text())[1:]
			want := make([]T, len(words))
			for i, w := range words {
				want[i] = k.parse(w)
			}
			less := k.order(o)
			check := func(name string, sort func(s []T) error) {
				got := slices.Clone(a)
				sorts++
				if err := sort(got); err != nil || !slices.Equal(got, want) {
					if bad++; bad < 5 {
						t.Errorf("%s order %c of %v: got %v, %v want %v", name, o, a, got, err, want)
					}
				}
			}
			n++
			check("Func", func(s []T) error { return Func(s, less) })
			check("Sort", func(s []T) error { return Sort(&data[T]{s: s, less: less}, len(s)) })
			check("heapSort", func(s []T) error { return heapSort(&data[T]{s: s, less: less}, len(s)) })
			if o == 'd' {
				check("native", k.native)
				if s, ok := any(a).([]string); ok && len(s) > 0 {
					check("sortKeyed", func(s []T) error { sortKeyed(any(s).([]string)); return nil })
				}
			}
		}
	}
	if bad > 0 {
		t.Errorf("%s: %d mismatches", k.name, bad)
	}
	return n, sorts
}

func lengths(r *rand.Rand, count int) []int {
	var ns []int
	for range count {
		ns = append(ns, r.IntN(24))
	}
	for _, n := range []int{16, 32, 64, 128, 256, 512, 1024, 2048} {
		for d := -2; d <= 2; d++ {
			for range 8 {
				ns = append(ns, n+d)
			}
		}
	}
	return append(ns, 5000, 10000)
}

func randomArrays[T any](r *rand.Rand, count int, value func(limit int) T, less func(a, b T) int) [][]T {
	var out [][]T
	for _, n := range lengths(r, count) {
		limit := []int{2, 5, n + 1, 1 << 30}[r.IntN(4)]
		a := make([]T, n)
		for i := range a {
			a[i] = value(limit)
		}
		switch r.IntN(6) {
		case 0:
			slices.SortFunc(a, less)
		case 1:
			slices.SortFunc(a, less)
			slices.Reverse(a)
		case 2:
			for lo := 0; lo < n; {
				hi := min(n, lo+1+r.IntN(n))
				slices.SortFunc(a[lo:hi], less)
				lo = hi
			}
		}
		out = append(out, a)
	}
	return out
}

func TestOracle(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	const count = 12000
	total, sorts := 0, 0
	add := func(n, s int) { total += n; sorts += s }

	var perms [][]int64
	for n := 0; n <= 7; n++ {
		a := make([]int64, n)
		for i := range a {
			a[i] = int64(i)
		}
		permutations(a, 0, func(p []int64) { perms = append(perms, slices.Clone(p)) })
	}
	add(differential(t, intKind, perms))
	add(differential(t, intKind, randomArrays(r, count, func(limit int) int64 {
		if limit == 1<<30 {
			switch r.IntN(20) {
			case 0:
				return math.MinInt64
			case 1:
				return math.MaxInt64
			}
			return int64(r.Uint64())
		}
		return int64(r.IntN(limit) - limit/2)
	}, cmp.Compare)))
	add(differential(t, floatKind, randomArrays(r, count, func(limit int) float64 {
		if limit == 1<<30 {
			switch r.IntN(20) {
			case 0:
				return math.Inf(1 - 2*r.IntN(2))
			case 1:
				return math.Copysign(0, float64(r.IntN(2))-0.5)
			}
			for {
				if f := math.Float64frombits(r.Uint64()); f == f && !math.IsInf(f, 0) {
					return f
				}
			}
		}
		return float64(r.IntN(limit)-limit/2) / 4
	}, cmp.Compare)))
	add(differential(t, stringKind, randomArrays(r, count, func(limit int) string {
		b := make([]byte, r.IntN(4)+8*r.IntN(3))
		for i := range b {
			b[i] = byte(r.IntN(min(limit, 256)))
			if r.IntN(2) == 0 {
				b[i] = 0
			}
		}
		return string(b)
	}, cmp.Compare)))
	t.Logf("%d arrays (%d sorts) compared with lua5.5", total, sorts)
}

func permutations[T any](a []T, i int, f func([]T)) {
	if i >= len(a)-1 {
		f(a)
		return
	}
	for j := i; j < len(a); j++ {
		a[i], a[j] = a[j], a[i]
		permutations(a, i+1, f)
		a[i], a[j] = a[j], a[i]
	}
}

var shapes = []struct {
	name string
	at   func(r *rand.Rand, i, n int) int64
}{
	{"random", func(r *rand.Rand, i, n int) int64 { return int64(r.Uint32()) }},
	{"sorted", func(r *rand.Rand, i, n int) int64 { return int64(i) }},
	{"reversed", func(r *rand.Rand, i, n int) int64 { return int64(n - i) }},
	{"4 distinct", func(r *rand.Rand, i, n int) int64 { return int64(r.IntN(4)) }},
	{"all equal", func(r *rand.Rand, i, n int) int64 { return 1 }},
	{"organ pipe", func(r *rand.Rand, i, n int) int64 { return int64(min(i, n-i)) }},
	{"sorted+5% random", func(r *rand.Rand, i, n int) int64 {
		if r.IntN(20) == 0 {
			return int64(r.IntN(n))
		}
		return int64(i)
	}},
}

func countFunc(a []int64) (n int) {
	Func(slices.Clone(a), func(a, b int64) (bool, error) { n++; return a < b, nil })
	return n
}

const adversarySource = `
for w in io.read("a"):gmatch("%S+") do
  local size = tonumber(w)
  local t, val, solid, cand, count = {}, {}, 0, 0, 0
  for i = 1, size do t[i] = i; val[i] = size end
  table.sort(t, function(x, y)
    count = count + 1
    if val[x] == size and val[y] == size then
      if x == cand then val[x] = solid else val[y] = solid end
      solid = solid + 1
    end
    if val[x] == size then cand = x elseif val[y] == size then cand = y end
    return val[x] < val[y]
  end)
  print(count)
end`

func countAdversary(size int) (count int) {
	t, val := make([]int, size), make([]int, size)
	for i := range t {
		t[i], val[i] = i, size
	}
	solid, cand := 0, 0
	Func(t, func(x, y int) (bool, error) {
		count++
		if val[x] == size && val[y] == size {
			if x == cand {
				val[x] = solid
			} else {
				val[y] = solid
			}
			solid++
		}
		if val[x] == size {
			cand = x
		} else if val[y] == size {
			cand = y
		}
		return val[x] < val[y], nil
	})
	return count
}

func TestComparisons(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	sizes := []int{3, 4, 5, 6, 8, 12, 16, 20, 50, 100, 1000, 10000, 100000}
	var in bytes.Buffer
	type row struct{ ours, n, reps int }
	var rows []row
	for _, shape := range shapes {
		for _, n := range sizes {
			w := row{n: n}
			add := func(a []int64) {
				w.reps++
				in.WriteString("il")
				for _, v := range a {
					fmt.Fprintf(&in, " %d", v)
				}
				in.WriteByte('\n')
				w.ours += countFunc(a)
			}
			a := make([]int64, n)
			fill := func() {
				for i := range a {
					a[i] = shape.at(r, i, n)
				}
			}
			if fill(); shape.name == "random" && n <= 6 {
				permutations(a, 0, add)
			} else {
				for range max(1, min(300, 20000/n)) {
					add(a)
					fill()
				}
			}
			rows = append(rows, w)
		}
	}
	lines := strings.Split(lua(t, oracleSource, in.Bytes()), "\n")
	report := func(name string, w row, ref int) {
		reps := float64(w.reps)
		t.Logf("%-17s %7d  ours %10.1f  lua5.5 %11.1f  ratio %.2f",
			name, w.n, float64(w.ours)/reps, float64(ref)/reps, float64(w.ours)/float64(ref))
		if w.ours > ref {
			t.Errorf("%s, n = %d: more comparisons than the reference", name, w.n)
		}
	}
	for i, w := range rows {
		ref := 0
		for range w.reps {
			word, _, _ := strings.Cut(lines[0], " ")
			c, _ := strconv.Atoi(word)
			ref += c
			lines = lines[1:]
		}
		report(shapes[i/len(sizes)].name, w, ref)
	}
	kill := []int{10, 100, 1000, 10000}
	for i, word := range strings.Fields(lua(t, adversarySource, []byte(strings.Trim(fmt.Sprint(kill), "[]")))) {
		ref, _ := strconv.Atoi(word)
		report("adversary", row{countAdversary(kill[i]), kill[i], 1}, ref)
	}
}
