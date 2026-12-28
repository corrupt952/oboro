package oboro

import (
	"fmt"
	"math"
	"math/rand"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestTableRandom(t *testing.T) {
	for seed := int64(0); seed < 300; seed++ {
		r := rand.New(rand.NewSource(seed))
		tb := newTable(r.Intn(8), r.Intn(8))
		ref := map[any]int64{}
		for op := 0; op < 1500; op++ {
			var k Value
			var g any
			x := r.Intn(1 + r.Intn(100))
			switch r.Intn(6) {
			case 0:
				s := fmt.Sprint("k", x)
				k, g = mkStr(s), s
			case 1:
				k, g = mkFloat(float64(x)), int64(x)
			case 2:
				k, g = mkFloat(float64(x)+0.5), float64(x)+0.5
			case 3:
				k, g = mkInt(tb.length()+1), tb.length()+1
			default:
				k, g = mkInt(int64(x)), int64(x)
			}
			if r.Intn(3) == 0 {
				tb.set(nil, k, Nil)
				delete(ref, g)
			} else {
				tb.set(nil, k, mkInt(int64(op)))
				ref[g] = int64(op)
			}
			if got, ok := ref[g]; tb.get(k).isNil() == ok || ok && tb.get(k).int() != got {
				t.Fatal("get", seed, op, g)
			}
			n := tb.length()
			if n > 0 && tb.getInt(n).isNil() || !tb.getInt(n+1).isNil() {
				t.Fatal("length", seed, op, n)
			}
			if op%50 == 0 {
				checkAll(t, tb, ref, false)
			}
		}
		checkAll(t, tb, ref, true)
		if _, _, ok, _ := tb.next(Nil); ok {
			t.Fatal("not empty")
		}
	}
}

func checkAll(t *testing.T, tb *Table, ref map[any]int64, clear bool) {
	t.Helper()
	k, seen := Nil, 0
	for {
		nk, v, ok, valid := tb.next(k)
		if !valid {
			t.Fatal("invalid key")
		}
		if !ok {
			break
		}
		var g any
		switch nk.kind() {
		case KString:
			g = nk.str()
		case KInt:
			g = nk.int()
		default:
			g = nk.flt()
		}
		if w, ok := ref[g]; !ok || w != v.int() {
			t.Fatal("next", g)
		}
		seen++
		if clear {
			tb.set(nil, nk, Nil)
		}
		k = nk
	}
	if seen != len(ref) {
		t.Fatal("seen", seen, len(ref))
	}
}

func TestTableArray(t *testing.T) {
	a := newTable(0, 0)
	for i := int64(1000); i > 0; i-- {
		a.setInt(nil, i, mkInt(i))
	}
	if a.length() != 1000 || len(a.arr) != 1000 {
		t.Fatal(a.length(), len(a.arr))
	}
	b := newTable(0, 0)
	b.setInt(nil, math.MaxInt64, mkInt(1))
	b.setInt(nil, math.MinInt64, mkInt(2))
	if b.length() != 0 || b.getInt(math.MaxInt64).int() != 1 || b.getInt(math.MinInt64).int() != 2 {
		t.Fatal("extremes")
	}
	if _, _, _, valid := b.next(mkStr("zz")); valid {
		t.Fatal("valid")
	}
	if !rawEq(mkInt(1), mkFloat(1)) || rawEq(mkFloat(math.NaN()), mkFloat(math.NaN())) || !rawEq(mkStr("a"), mkStr("a")) ||
		rawEq(mkInt(math.MaxInt64), mkFloat(1<<63)) || !rawEq(mkFloat(0), mkFloat(math.Copysign(0, -1))) {
		t.Fatal("rawEq")
	}
}

func BenchmarkTableGetStr(b *testing.B) {
	tb := newTable(0, 8)
	var ks [8]*strObj
	for i := range ks {
		ks[i] = mkStr(fmt.Sprint("name", i)).strObj()
		tb.setStr(nil, ks[i], mkInt(1))
	}
	for i := 0; i < b.N; i++ {
		tb.getStr(ks[i&7])
	}
}

func BenchmarkTableAppend(b *testing.B) {
	tb := newTable(0, 0)
	for i := 0; i < b.N; i++ {
		tb.setInt(nil, int64(i)+1, mkInt(1))
	}
}

func BenchmarkTableAppend1000(b *testing.B) {
	for i := 0; i < b.N; i++ {
		tb := newTable(0, 0)
		for j := int64(1); j <= 1000; j++ {
			tb.setInt(nil, j, mkInt(j))
		}
	}
}

func TestAssignWhileTraversing(t *testing.T) {
	g := New()
	_, err := g.DoString(`
for n = 0, 12 do for extra = 1, 6 do for del = 0, 1 do
  local t = {}
  for i = 1, n do t[i] = i end
  for i = n + extra + 3, n + 2, -1 do t[i] = i end
  t.x = 1
  for i = n, 1, -1 do if i % 3 == 0 then t[i] = nil end end
  t[n + 1] = n + 1
  local want, c, seen = 0, 0, {}
  for _ in pairs(t) do want = want + 1 end
  for k, v in pairs(t) do
    assert(not seen[k], k)
    seen[k] = true
    c = c + 1
    if del == 1 then t[k] = nil else t[k] = v end
  end
  assert(c == want)
end end end`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTableGrowthBounds(t *testing.T) {
	g := New()
	r, err := g.DoString(`
local big, sparse = {}, {}
for i = 1, 1000000 do big[i] = i end
local c = os.clock()
for i = 1, 2000 do big[-i] = 1 big[-i] = nil big["k" .. i] = 1 big["k" .. i] = nil end
c = os.clock() - c
sparse[1] = 1
for i = 1, 20 do sparse[4 * i] = 1 sparse[4 * i + 1] = 1 end
return c, sparse`)
	if err != nil {
		t.Fatal(err)
	}
	if r[0].flt() > 0.2 {
		t.Errorf("4000 insert/delete pairs took %.2fs", r[0].flt())
	}
	if c := cap(r[1].tab().arr); c > 41*4 {
		t.Errorf("array cap %d for 41 keys", c)
	}
}

func TestStringHashSeed(t *testing.T) {
	old := hashSeed
	defer func() { hashSeed = old }()
	const mask, want = 1<<10 - 1, 200
	hashSeed = 1
	var keys []string
	for i := 0; len(keys) < want; i++ {
		k := "k" + strconv.Itoa(i)
		if strHashSlow(&strObj{s: k})&mask == 0 {
			keys = append(keys, k)
		}
	}
	for seed := uint64(2); seed < 34; seed++ {
		hashSeed = seed * hmul1
		seen := map[uint32]int{}
		for _, k := range keys {
			h := strHashSlow(&strObj{s: k}) & mask
			if seen[h]++; seen[h] > 8 {
				t.Fatalf("seed %d: %d keys collided in one bucket", seed, seen[h])
			}
		}
	}
}

func TestReviveOtherString(t *testing.T) {
	pad := strings.Repeat("p", bigStr)
	for i := 0; i < 200; i++ {
		tb := newTable(0, 0)
		s := &strObj{hdr: hdr{KString}, s: pad + "x" + strconv.Itoa(i)}
		tb.setStr(nil, s, mkInt(1))
		tb.setStr(nil, s, Nil)
		if _, _, _, valid := tb.next(mkStrObj(s)); !valid {
			t.Fatal(i, "cannot continue from deleted key")
		}
		s.s, s.hash = pad+"y"+strconv.Itoa(i), 0
		if _, _, _, valid := tb.next(mkStrObj(s)); valid {
			t.Fatal(i, "continued from absent key")
		}
		tb.setStr(nil, s, mkInt(2))
		if v := tb.getStr(s); v.p == nil || v.int() != 2 {
			t.Fatal(i, "cannot read inserted value")
		}
	}
}

func TestDeadObjectKey(t *testing.T) {
	co := &Thread{hdr: hdr{KThread}}
	ud := &userdata{hdr: hdr{KUserdata}}
	fn := &closure{hdr: hdr{KLuaFn}}
	gf := &goFunc{hdr: hdr{KGoFn}}
	in := newTable(0, 0)
	for i, c := range []struct {
		k     Value
		renew func()
	}{
		{mkTable(in), func() { *in = Table{hdr: hdr{KTable}} }},
		{mkThread(co), func() { *co = Thread{hdr: hdr{KThread}} }},
		{mkUD(ud), func() { *ud = userdata{hdr: hdr{KUserdata}} }},
		{mkLua(fn), func() { *fn = closure{hdr: hdr{KLuaFn}} }},
		{mkGo(gf), func() { *gf = goFunc{hdr: hdr{KGoFn}} }},
	} {
		tb := newTable(0, 0)
		tb.set(nil, c.k, mkInt(1))
		tb.set(nil, mkFloat(0.5), mkInt(2))
		tb.set(nil, c.k, Nil)
		if _, _, _, valid := tb.next(c.k); !valid {
			t.Fatal(i, "cannot continue from deleted key")
		}
		c.renew()
		if _, _, _, valid := tb.next(c.k); valid {
			t.Fatal(i, "continued from absent key")
		}
		tb.set(nil, c.k, mkInt(3))
		if v := tb.get(c.k); v.p == nil || v.int() != 3 {
			t.Fatal(i, "cannot read inserted value")
		}
		tb.set(nil, c.k, Nil)
		if _, _, _, valid := tb.next(c.k); !valid {
			t.Fatal(i, "cannot continue from second deleted key")
		}
	}
	tb := newTable(0, 0)
	tb.set(nil, mkTable(in), mkInt(1))
	tb.set(nil, mkTable(in), Nil)
	for _, k := range []Value{mkBool(true), mkBool(false), mkFloat(0.5)} {
		tb.set(nil, k, mkInt(1))
		tb.set(nil, k, Nil)
		if _, _, _, valid := tb.next(k); !valid {
			t.Fatal("value key not valid after delete")
		}
	}
}

func TestDeadStringsSameHash(t *testing.T) {
	a := &strObj{hdr: hdr{KString}, s: strings.Repeat("a", bigStr), hash: 77}
	b := &strObj{hdr: hdr{KString}, s: strings.Repeat("b", bigStr), hash: 77}
	tb := newTable(0, 4)
	tb.setStr(nil, a, mkInt(1))
	tb.setStr(nil, b, mkInt(2))
	pos := map[*strObj]int32{a: tb.findStrNode(a), b: tb.findStrNode(b)}
	tb.setStr(nil, a, Nil)
	tb.setStr(nil, b, Nil)
	for _, s := range []*strObj{a, b} {
		j := tb.find(mkStrObj(s))
		if j < 0 {
			j = tb.nextDead(mkStrObj(s))
		}
		if j != pos[s] {
			t.Errorf("%c: continued at node %d, want %d", s.s[0], j, pos[s])
		}
	}
}

func TestTableGrowNeedsLiveValues(t *testing.T) {
	for _, at := range []func(n, i int) int{
		func(n, i int) int { return n * i / 8 },
		func(n, i int) int { return i },
		func(n, i int) int { return n - 1 - i },
	} {
		tb := newTable(0, 0)
		for i := int64(1); i <= 32; i++ {
			tb.setInt(nil, i, mkInt(i))
		}
		for n := 32; n < 1<<20; n *= 2 {
			keep := map[int64]bool{}
			for i := 0; i < 8; i++ {
				keep[int64(at(n, i)+1)] = true
			}
			for k := range keep {
				tb.setInt(nil, k, mkInt(k))
			}
			var drop []Value
			for k, _, ok, _ := tb.next(Nil); ok; k, _, ok, _ = tb.next(k) {
				if !keep[k.int()] && k.int() != int64(n) {
					drop = append(drop, k)
				}
			}
			for _, k := range drop {
				tb.set(nil, k, Nil)
			}
			tb.setInt(nil, int64(n+1), mkInt(1))
			tb.setInt(nil, int64(2*n), mkInt(1))
		}
		if c := cap(tb.arr) + int(tb.mask); c > 4*40 {
			t.Errorf("allocated %d slots for <=40 live values", c)
		}
	}
}

func TestTableCapBound(t *testing.T) {
	for seed := int64(0); seed < 200; seed++ {
		r := rand.New(rand.NewSource(seed))
		tb, ref, most := newTable(0, 0), map[int64]int64{}, 0
		span := int64(1) << (4 + r.Intn(10))
		for op := int64(1); op < 4000; op++ {
			k := 1 + r.Int63n(span)
			switch r.Intn(5) {
			case 0, 1:
				k = tb.length() + 1
			case 2:
				k = int64(cap(tb.arr)) + int64(r.Intn(3)) - 1
			}
			if r.Intn(5) < 1+int(op/1000)%3 {
				tb.setInt(nil, k, Nil)
				delete(ref, k)
			} else {
				tb.setInt(nil, k, mkInt(op))
				ref[k] = op
			}
			most = max(most, len(ref))
			if c := cap(tb.arr); c > 64 && c > 4*most {
				t.Fatalf("seed %d op %d: cap %d for max %d live", seed, op, c, most)
			}
			if v := tb.getInt(k); v.isNil() == (ref[k] != 0) || ref[k] != 0 && v.int() != ref[k] {
				t.Fatal("get", seed, op, k)
			}
			if n := tb.length(); n > 0 && tb.getInt(n).isNil() || !tb.getInt(n+1).isNil() {
				t.Fatal("length", seed, op, n)
			}
		}
		for i, a := len(tb.arr), tb.arr[:cap(tb.arr)]; i < len(a); i++ {
			if !a[i].isNil() {
				t.Fatal("non-nil value past len", seed, i)
			}
		}
		n := 0
		for k, v, ok, _ := tb.next(Nil); ok; k, v, ok, _ = tb.next(k) {
			if n++; ref[k.int()] != v.int() {
				t.Fatal("next", seed, k.int())
			}
		}
		if n != len(ref) {
			t.Fatal("count", seed, n, len(ref))
		}
	}
}

func TestTableTraverseAfterRefusedGrow(t *testing.T) {
	tb := newTable(0, 0)
	for i := int64(1); i <= 64; i++ {
		tb.setInt(nil, i, mkInt(i))
	}
	for i := int64(1); i <= 61; i += 3 {
		tb.setInt(nil, i, Nil)
		tb.setInt(nil, i+1, Nil)
	}
	for i := int64(65); i <= 80; i++ {
		tb.setInt(nil, i, mkInt(i))
	}
	if tb.lnode&lnFull == 0 || len(tb.arr) != 64 {
		t.Fatal("did not refuse array growth", len(tb.arr))
	}
	want := 64 - 2*21 + 16
	seen := map[int64]bool{}
	for k, _, ok, _ := tb.next(Nil); ok; k, _, ok, _ = tb.next(k) {
		if seen[k.int()] {
			t.Fatal("duplicate key", k.int())
		}
		if seen[k.int()] = true; k.int()%2 == 0 {
			tb.setInt(nil, k.int(), Nil)
		} else {
			tb.setInt(nil, k.int(), mkInt(-1))
		}
	}
	if len(seen) != want {
		t.Fatal(len(seen), want)
	}
}

func TestTableCycleCost(t *testing.T) {
	cost := func(c int64) time.Duration {
		tb := newTable(0, 0)
		for i := int64(1); i <= c/2+8; i++ {
			tb.setInt(nil, i, mkInt(i))
		}
		round := func(r int) {
			ks := []int64{c, c + 1, 2 * c, 2*c + 1, 4 * c, 4*c + 1}
			for _, k := range ks {
				tb.setInt(nil, k, mkInt(1))
			}
			for i := len(ks) - 1; i >= 0; i-- {
				tb.setInt(nil, ks[i], Nil)
			}
			for _, v := range []Value{mkInt(1), Nil} {
				for i := 0; i < 24; i++ {
					tb.set(nil, mkStr(fmt.Sprint("s", r, "_", i)), v)
				}
			}
		}
		for r := 0; r < 10; r++ {
			round(r)
		}
		best := time.Hour
		for try := 0; try < 5; try++ {
			t0 := time.Now()
			for r := 0; r < 20; r++ {
				round(100*try + r)
			}
			best = min(best, time.Since(t0))
		}
		return best
	}
	if a, b := cost(1<<10), cost(1<<20); b > 20*a {
		t.Errorf("len 1024 took %v, len 1048576 took %v", a, b)
	}
}

func TestTablePackCostWithManyNodes(t *testing.T) {
	cost := func(nodes int) time.Duration {
		tb := newTable(0, 0)
		for i := 0; i < nodes; i++ {
			tb.set(nil, mkStr(fmt.Sprint("k", i)), mkInt(1))
		}
		best := time.Hour
		for try := 0; try < 5; try++ {
			t0 := time.Now()
			for r := 0; r < 20; r++ {
				for i := int64(1); i <= 32; i++ {
					tb.setInt(nil, i, mkInt(i))
				}
				for i := int64(1); i <= 31; i++ {
					tb.setInt(nil, i, Nil)
				}
				tb.setInt(nil, 33, mkInt(1))
				tb.setInt(nil, 33, Nil)
				tb.setInt(nil, 32, Nil)
			}
			best = min(best, time.Since(t0))
		}
		return best
	}
	if a, b := cost(1000), cost(200000); b > 20*a {
		t.Errorf("1000 nodes took %v, 200000 nodes took %v", a, b)
	}
}

func TestSiteSizedBoundaryCost(t *testing.T) {
	cost := func(n int64) time.Duration {
		tb := &Table{hdr: hdr{KTable}, site: 1 | siteSized}
		tb.arr = make([]Value, 0, 4*n)
		for i := int64(1); i <= n; i++ {
			tb.setInt(nil, i, mkInt(i))
		}
		best := time.Hour
		for try := 0; try < 5; try++ {
			t0 := time.Now()
			for r := 0; r < 500; r++ {
				tb.setInt(nil, n+1, mkInt(1))
				tb.setInt(nil, n+1, Nil)
			}
			best = min(best, time.Since(t0))
		}
		if tb.limit() != int(2*n) {
			t.Errorf("limit %d, want %d", tb.limit(), 2*n)
		}
		return best
	}
	if a, b := cost(1<<8), cost(1<<18); b > 20*a {
		t.Errorf("len 256 took %v, len 262144 took %v", a, b)
	}
}

func TestObjKeysMatchPlainPath(t *testing.T) {
	g := New()
	defer g.Close()
	L := g.main
	r := rand.New(rand.NewSource(1))
	keys := []Value{mkBool(true), mkBool(false)}
	for i := 0; i < 300; i++ {
		keys = append(keys, mkTable(newTable(0, 0)))
	}
	a, b := newTable(0, 0), newTable(0, 0)
	for i := 0; i < 20000; i++ {
		k, v := keys[r.Intn(len(keys))], mkInt(int64(i))
		if r.Intn(3) == 0 {
			v = Value{}
		}
		if !objKey(&k) || !L.setObj(a, &k, &v) {
			a.set(L, k, v)
		}
		b.set(L, k, v)
		k = keys[r.Intn(len(keys))]
		var got Value
		if objKey(&k) {
			if p := a.getObj(&k); p != nil {
				got = *p
			}
		} else {
			got = a.get(k)
		}
		if want := b.get(k); got != want {
			t.Fatalf("iter %d: got %v, want %v", i, got, want)
		}
	}
}

func TestObjKeysInScripts(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
local log = {}
local t = setmetatable({}, {__newindex = function(t, k, v) log[#log + 1] = k; rawset(t, k, v) end})
local k1, k2 = {}, function() end
t[k1] = 1; t[k1] = 2; t[k2] = 3; t[true] = 4; t[true] = 5
assert(#log == 3 and log[1] == k1 and log[2] == k2 and log[3] == true)
t[k1] = nil; t[k1] = 6
assert(#log == 4 and t[k1] == 6 and t[true] == 5 and t[false] == nil)
local m = {__mode = "k"}
local w = setmetatable({}, m)
w[k1] = 1
m.__newindex = function() error("no") end
w[k1] = 2
assert(w[k1] == 2 and not pcall(function() w[k2] = 1 end))
m.__newindex = nil
w[k2] = 7
assert(w[k2] == 7)
local s, ks = {}, {}
for i = 1, 50 do ks[i] = {}; s[ks[i]] = i end
local n = 0
for k, v in pairs(s) do s[k] = nil; n = n + v end
assert(n == 1275 and next(s) == nil)
for i = 1, 50 do s[ks[i]] = i * 2 end
for i = 1, 50 do assert(s[ks[i]] == i * 2) end
`); err != nil {
		t.Fatal(err)
	}
}

func TestSiteSizedTablesBehaveAlike(t *testing.T) {
	g := New()
	r, err := g.DoString(`
local seed = 7
local function rnd(n) seed = (seed * 1103515245 + 12345) % 2147483648 return seed // 65536 % n + 1 end
local function show(t)
  local s = {#t}
  for k, v in pairs(t) do s[#s + 1] = k .. "=" .. v end
  return table.concat(s, " ")
end
local src = "return function() local t = {} return t end"
local hot = load(src)()
for i = 1, 40 do local t = hot() for j = 1, 100 do t[j] = j end end
for round = 1, 3000 do
  local a, b = hot(), load(src)()()
  for step = 1, rnd(60) do
    local k, v, m = nil, rnd(1000), rnd(6)
    if m <= 3 then k = #b + 1 elseif m == 4 then k = rnd(70) elseif m == 5 then k = "k" .. rnd(9) else k, v = rnd(70), nil end
    a[k] = v b[k] = v
  end
  if show(a) ~= show(b) then return round, show(a), show(b) end
  if round % 5 == 0 then for i = 1, 17 do local t = hot() for j = 1, 100 do t[j] = j end end end
end
for i = 1, 40 do local t = hot() for j = 1, 100 do t[j] = j end end
return 0`)
	if err != nil {
		t.Fatal(err)
	}
	if r[0].int() != 0 {
		t.Fatalf("round %v mismatch\nsized: %v\nfresh: %v", r[0], r[1], r[2])
	}
	sized := false
	for _, s := range g.sites {
		sized = sized || s.hint.arr >= 100
	}
	if !sized {
		t.Error("site did not record size hint")
	}
}

func TestSiteJump(t *testing.T) {
	g := New()
	r, err := g.DoString(`
local src = "return function(n, v) local t = {} for i = 1, n do t[i] = v or i end return t end"
local hot = load(src)()
for _, v in ipairs { false, "s" } do
  for i = 1, 40 do
    local t = hot(20000, v or nil)
    if #t ~= 20000 or t[1] ~= (v or 1) or t[513] ~= (v or 513) or t[20000] ~= (v or 20000) or t[20001] ~= nil then return 1 end
    local u = load(src)()(20000, v or nil)
    t[20003], u[20003] = 1, 1
    if #t ~= #u then return 2 end
    local n = 0
    for k in pairs(t) do n = n + 1 end
    if n ~= 20001 then return 3 end
  end
end
return 0, hot(2000), hot(2000), hot(100), hot(100)`)
	if err != nil {
		t.Fatal(err)
	}
	if r[0].int() != 0 {
		t.Fatalf("check %v failed", r[0])
	}
	jumped := false
	for _, v := range r[1:3] {
		jumped = jumped || cap(v.tab().arr) >= 512*siteJump
	}
	if !jumped {
		t.Error("site did not jump-grow array")
	}
	for _, v := range r[3:] {
		if c := cap(v.tab().arr); c > siteMax {
			t.Errorf("100-elem table allocated cap %d", c)
		}
	}
}

func TestRawArrays(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	g := New()
	raws, steps := 0, 0
	g.Set("check", func(tb *Table) bool {
		steps++
		if tb.raw {
			raws++
			return scalars(tb.arr[:cap(tb.arr)])
		}
		return true
	})
	rounds := 400
	if testing.Short() {
		rounds = 60
	}
	r, err := g.DoString(fmt.Sprintf(`
local seed = 11
local function rnd(n) seed = (seed * 1103515245 + 12345) %% 2147483648 return seed // 65536 %% n + 1 end
local function ref(i)
  local k = i %% 4
  if k == 0 then return {i} elseif k == 1 then return "s" .. i elseif k == 2 then return function() return i end end
  return i + 0.5
end
local function scalar(i) local k = i %% 4 if k == 0 then return true elseif k == 1 then return false elseif k == 2 then return i end return i / 7 end
local function key(v)
  if type(v) == "table" then return "t" .. v[1] elseif type(v) == "function" then return "f" .. v() end
  return tostring(v)
end
for round = 1, %d do`, rounds) + `
  local t, m = {}, {}
  local n = 0
  local function put(k, v) t[k] = v m["k" .. k] = key(v) if k > n then n = k end end
  for i = 1, rnd(80) do put(i, scalar(i)) end
  for step = 1, 40 do
    local op, i = rnd(9), rnd(1000)
    local v = rnd(12) == 1 and ref(i) or scalar(i)
    if op == 1 then put(n + 1, v)
    elseif op == 2 and n > 0 then put(rnd(n), v)
    elseif op == 3 then
      local p = rnd(n + 1)
      table.insert(t, p, v)
      for j = n, p, -1 do m["k" .. j + 1] = m["k" .. j] end
      m["k" .. p] = key(v) n = n + 1
    elseif op == 4 and n > 0 then
      local p = rnd(n)
      assert(key(table.remove(t, p)) == m["k" .. p])
      for j = p, n do m["k" .. j] = m["k" .. j + 1] end
      n = n - 1
    elseif op == 5 and n > 5 then
      local s = {scalar(i), v, scalar(i + 1)}
      table.move(s, 1, 3, 2, t)
      for j = 1, 3 do m["k" .. j + 1] = key(s[j]) end
    elseif op == 6 and n > 1 then
      table.sort(t, function(a, b) return key(a) < key(b) end)
      local ks = {} for j = 1, n do ks[j] = m["k" .. j] end
      table.sort(ks) for j = 1, n do m["k" .. j] = ks[j] end
    elseif op == 7 and n > 1 then t[1] = v m["k1"] = key(v)
    elseif op == 8 then rawset(t, n + 1, v) n = n + 1 m["k" .. n] = key(v)
    elseif op == 9 then for j = 1, rnd(70) do put(n + 1, scalar(j)) end
    end
    if not check(t) then return round, step, op end
  end
  for j = 1, n do if key(t[j]) ~= m["k" .. j] then return round, j, key(t[j]), m["k" .. j] end end
end
return 0`)
	if err != nil {
		t.Fatal(err)
	}
	if r[0].int() != 0 {
		t.Fatal(r)
	}
	if raws < steps/10 || raws == steps {
		t.Errorf("raw in %d/%d steps", raws, steps)
	}
}

func benchLua(b *testing.B, src string) {
	b.Helper()
	g := New(WithLibs(LibSafe))
	defer g.Close()
	fn, err := g.Load(src, "=bench")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := fn.Call(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTableArrayBuild(b *testing.B) {
	benchLua(b, `local t = {} for i = 1, 1000 do t[i] = i end return #t`)
}

func BenchmarkTableArrayStrings(b *testing.B) {
	benchLua(b, `local s = "hello" local t = {} for i = 1, 500 do t[i] = s end return #t`)
}

func BenchmarkTableHashBuild(b *testing.B) {
	benchLua(b, `
		local ks = {} for i = 1, 200 do ks[i] = "k" .. i end
		local t = {} for i = 1, 200 do t[ks[i]] = i end
		return t.k100`)
}

func BenchmarkTableInsertPop(b *testing.B) {
	benchLua(b, `
		local t = {}
		for i = 1, 500 do table.insert(t, i) end
		for i = 1, 500 do table.remove(t) end
		return #t`)
}

func BenchmarkTableNextLarge(b *testing.B) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	fn, err := g.Load(`
		local t = ...
		local n, k = 0, nil
		while true do
			local v
			k, v = next(t, k)
			if k == nil then break end
			n = n + v
		end
		return n`, "=bench")
	if err != nil {
		b.Fatal(err)
	}
	r, err := g.DoString(`local t = {} for i = 1, 2048 do t["k" .. i] = i end return t`)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := fn.Call(r[0]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTableSetmeta(b *testing.B) {
	benchLua(b, `
		local mt = { __index = function() return 1 end }
		for i = 1, 1000 do
			local t = {}
			setmetatable(t, mt)
		end`)
}
