package oboro

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

type shRow struct {
	ID    int
	Name  string
	Next  any `lua:",omitempty"`
	Score float64
	On    bool
}

func shapedRow(t *testing.T, g *State, v any) *Table {
	t.Helper()
	x, err := g.ToValue(v)
	if err != nil {
		t.Fatal(err)
	}
	if !x.isTable() || !x.tab().isShaped() {
		t.Fatalf("%T did not produce a shaped table", v)
	}
	return x.tab()
}

func structOf(n int) any {
	var fs []reflect.StructField
	for i := range n {
		fs = append(fs, reflect.StructField{Name: fmt.Sprintf("F%d", i+1), Type: reflect.TypeFor[int]()})
	}
	v := reflect.New(reflect.StructOf(fs)).Elem()
	for i := range n {
		v.Field(i).SetInt(int64(i + 1))
	}
	return v.Interface()
}

func TestShapeSizes(t *testing.T) {
	g := New()
	for n := 1; n <= shapeMax+2; n++ {
		s := structOf(n)
		v, err := g.ToValue(s)
		if err != nil {
			t.Fatal(err)
		}
		tb := v.tab()
		if tb.isShaped() != (n <= shapeMax) {
			t.Errorf("%d fields: shaped=%v", n, tb.isShaped())
		}
		for i := 1; i <= n; i++ {
			if x := tb.getStr(mkStr(fmt.Sprintf("f%d", i)).strObj()); !x.isInt() || x.int() != int64(i) {
				t.Fatalf("%d fields: f%d = %v", n, i, x)
			}
		}
		if tb.getStr(mkStr("f0").strObj()).p != nil || tb.get(mkInt(1)).p != nil || tb.get(mkBool(true)).p != nil {
			t.Errorf("%d fields: missing key found", n)
		}
		if !tb.isShaped() {
			continue
		}
		sh, a := tb.shape(), make([]*Table, 2000)
		before := liveHeap()
		for i := range a {
			a[i] = newShaped(sh)
		}
		got := float64(liveHeap()-before) / float64(len(a))
		u := newUseSize()
		u.table(a[0])
		if d := got - float64(u.sum); d > 16 || d < -16 {
			t.Errorf("%d fields: %.0f bytes/table, estimated %d", n, got, u.sum)
		}
		if n >= 2 && u.sum > int64(88+16*n)*5/4 {
			t.Errorf("%d fields: %d bytes/table", n, u.sum)
		}
		runtime.KeepAlive(a)
	}
}

func TestShapeRandomOps(t *testing.T) {
	g := New()
	L := g.main
	for seed := range uint64(3000) {
		r := rand.New(rand.NewPCG(seed, 1))
		row := shRow{ID: 1, Name: "a", Score: 2.5, On: true}
		if seed%2 == 0 {
			row.Next = 9
		}
		a := shapedRow(t, g, row)
		b := newTable(0, 0)
		for k, v := range a.each() {
			b.set(L, k, v)
		}
		names := []string{"id", "name", "next", "score", "on"}
		if seed%3 == 0 {
			names = append(names, "extra", "more")
		}
		key := func() Value {
			switch r.IntN(12) {
			case 0, 1:
				return mkInt(int64(r.IntN(6)))
			case 2:
				if seed%5 == 0 {
					return mkBool(r.IntN(2) == 0)
				}
			}
			s := names[r.IntN(len(names))]
			if r.IntN(2) == 0 {
				return mkStrObj(g.intern(s))
			}
			return mkStr(strings.Clone(s))
		}
		same := func(op string) {
			for _, s := range names {
				if x, y := a.get(mkStr(s)), b.get(mkStr(s)); !rawEq(x, y) {
					t.Fatalf("seed %d %s: %s = %v vs %v", seed, op, s, x, y)
				}
			}
			m, n := 0, 0
			for k, v := range a.each() {
				if !rawEq(b.get(k), v) {
					t.Fatalf("seed %d %s: iter %v = %v, plain %v", seed, op, k, v, b.get(k))
				}
				m++
			}
			for range b.each() {
				n++
			}
			if m != n {
				t.Fatalf("seed %d %s: %d vs %d entries", seed, op, m, n)
			}
		}
		for step := range 12 {
			switch r.IntN(4) {
			case 0:
				seen := map[string]bool{}
				var k Value
				var ok bool
				valid := true
				for {
					if r.IntN(2) == 0 {
						k, _, ok, valid = a.next(k)
					} else if x, _, hit := a.iterNext(g, k); !hit {
						k, _, ok, valid = a.next(k)
					} else {
						k, ok = x, x.p != nil
					}
					if !valid {
						t.Fatalf("seed %d: invalid key during iteration", seed)
					}
					if !ok {
						break
					}
					if s := k.String(); seen[s] {
						t.Fatalf("seed %d: duplicate key %s", seed, s)
					} else {
						seen[s] = true
					}
					v := mkInt(int64(step))
					if r.IntN(3) == 0 {
						v = Value{}
					}
					a.set(L, k, v)
					b.set(L, k, v)
				}
				same("iter")
			default:
				k, v := key(), mkInt(int64(r.IntN(100)))
				if r.IntN(3) == 0 {
					v = Value{}
				} else if r.IntN(4) == 0 {
					v = mkStr("s")
				}
				a.set(L, k, v)
				b.set(L, k, v)
				same(fmt.Sprintf("%v = %v", k, v))
			}
		}
	}
}

func TestShapeFromLua(t *testing.T) {
	g := New()
	rows := make([]shRow, 20)
	for i := range rows {
		rows[i] = shRow{ID: i + 1, Name: "n", Score: 1.5}
	}
	set := func(name string, v any) {
		if err := g.Set(name, v); err != nil {
			t.Fatal(err)
		}
	}
	set("rows", rows)
	set("mt", struct {
		Index    any `lua:"__index"`
		Newindex any `lua:"__newindex"`
		Call     any `lua:"__call"`
		Add      any `lua:"__add"`
		Len      any `lua:"__len"`
	}{
		func(self *Table, k string) string { return "?" + k }, nil,
		func(self *Table, x int) int { return x + 1 },
		func(a, b *Table) string { return "add" },
		func(a *Table) int { return 77 },
	})
	set("class", struct {
		Hello any
		Kind  string
	}{func(self *Table) string { return "hi " + self.Get("name").String() }, "c"})
	set("weakv", struct {
		Mode string `lua:"__mode"`
		X    int
	}{"v", 1})
	set("weakk", struct {
		Mode string `lua:"__mode"`
		X    int
	}{"k", 1})
	set("box", struct{ A, B, C any }{1, "s", nil})
	set("fin", struct {
		Gc any `lua:"__gc"`
		N  int
	}{func(v Value) {}, 1})
	set("shaped", func(v any) bool { x, _ := v.(Value); return x.isTable() && x.tab().isShaped() })
	_, err := g.DoString(`
		local sum = 0
		for round = 1, 3 do
			for _, r in ipairs(rows) do
				sum = sum + r.id
				r.score = r.score + 1
				r.id = r.id + 1 r.id = r.id - 1
				assert(r.name == "n" and r["name"] == "n" and r.nothing == nil and r.next == nil)
			end
		end
		assert(sum == 630 and rows[20].score == 4.5)
		local ks = {}
		for k, v in pairs(rows[1]) do ks[#ks + 1] = k end
		assert(table.concat(ks, ",") == "id,name,score,on", table.concat(ks, ","))
		assert(next({}, nil) == nil and #rows[1] == 0)
		rows[1][1], rows[1][2] = "x", "y"
		assert(#rows[1] == 2 and rows[1][2] == "y" and rows[1].id == 1)
		rows[2][{}] = 1
		rows[2].extra = 5
		assert(rows[2].id == 2 and rows[2].extra == 5 and rows[3].extra == nil)
		rows[3].next = rows[4]
		assert(rows[3].next.id == 4)
		rawset(rows[5], "id", nil)
		assert(rows[5].id == nil and rawget(rows[5], "name") == "n" and rawlen(rows[5]) == 0)

		local o = setmetatable({name = "me"}, mt)
		assert(o.zip == "?zip" and o(4) == 5 and o + o == "add" and #o == 77)
		o.fresh = 3
		assert(rawget(o, "fresh") == 3)
		local r = setmetatable(rows[6], {__index = class})
		assert(r:hello() == "hi n" and r.kind == "c" and r.id == 6)
		for i = 1, 3 do assert(r:hello() == "hi n") end

		box.a, box.b, box.c = {}, {}, "str"
		local keep = box.b
		setmetatable(box, weakv)
		collectgarbage()
		assert(box.a == nil and box.b == keep and box.c == "str")
		box.a = {}
		setmetatable(box, weakk)
		collectgarbage()
		assert(type(box.a) == "table" and box.b == keep)

		local n = 0
		getmetatable(setmetatable({}, fin))
		collectgarbage()
		table.sort(rows, function(x, y) return (x.id or 0) > (y.id or 0) end)
		assert(rows[1].id == 20)
	`)
	if err != nil {
		t.Fatal(err)
	}
	if s := unsafe.Sizeof(Table{}); shapedSize(7) > int(s)+8+7*16 {
		t.Errorf("7-field shaped table is %d bytes", shapedSize(7))
	}
}

func TestConvertReusesStrings(t *testing.T) {
	g := New()
	rows := make([]shRow, 1000)
	for i := range rows {
		rows[i].Name = strings.Clone([]string{"ident", "punct", "number"}[i%3])
	}
	v, err := g.ToValue(rows)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[*strObj]bool{}
	for i := range rows {
		s := v.tab().getInt(int64(i + 1)).tab().get(mkStr("name")).strObj()
		if s.s != rows[i].Name {
			t.Fatalf("%d: %q", i, s.s)
		}
		seen[s] = true
	}
	if len(seen) > 100 {
		t.Errorf("created %d distinct strings", len(seen))
	}
	if g.strs != nil {
		t.Error("g.strs not cleared after conversion")
	}
}

func TestShapeWeakHeldByGo(t *testing.T) {
	g := New()
	set := func(name string, v any) {
		if err := g.Set(name, v); err != nil {
			t.Fatal(err)
		}
	}
	set("mode", struct {
		Mode string `lua:"__mode"`
		X    int
	}{"v", 1})
	set("box", struct{ A, B, C any }{1, 2, 3})
	if _, err := g.DoString(`box.a, box.b, box.c = {1}, {2}, "s" setmetatable(box, mode)`); err != nil {
		t.Fatal(err)
	}
	box := g.Get("box").tab()
	if !box.isShaped() {
		t.Fatal("not a shaped table")
	}
	held := box.Get("a").tab()
	count := func() string {
		res, err := g.DoString(`collectgarbage() local s = "" for k in pairs(box) do s = s .. k end return s`)
		if err != nil {
			t.Fatal(err)
		}
		return res[0].str()
	}
	if s := count(); s != "ac" {
		t.Errorf("while Go holds a: %q", s)
	}
	if held.Get(1).int() != 1 {
		t.Error("unexpected contents in a")
	}
	held = nil
	if s := count(); s != "c" {
		t.Errorf("after releasing a: %q", s)
	}
}

func TestShapeHeldCycle(t *testing.T) {
	g := New()
	defer g.Close()
	if _, err := g.DoString(`n = 0 E = setmetatable({}, {__mode = "k"})
		function wire(b) b.a = setmetatable({box = b}, {__gc = function() n = n + 1 end}) E[b] = b.a return b end
		function left() collectgarbage() collectgarbage() local e = 0 for _ in pairs(E) do e = e + 1 end return n, e end`); err != nil {
		t.Fatal(err)
	}
	left := func() string {
		r, err := g.Call("left")
		if err != nil {
			t.Fatal(err)
		}
		return r[0].String() + "," + r[1].String()
	}
	hold := make([]*Table, 3)
	for i := range hold {
		r, err := g.Call("wire", struct{ A, B any }{1, i})
		if err != nil {
			t.Fatal(err)
		}
		if hold[i] = r[0].tab(); !hold[i].isShaped() {
			t.Fatal("not a shaped table")
		}
	}
	if s := left(); s != "0,3" {
		t.Error("while held", s)
	}
	keep := hold[1]
	hold = nil //nolint:ineffassign // drop references before GC
	if s := left(); s != "2,1" {
		t.Error("after releasing all but one", s)
	}
	if keep.Get("b").String() != "1" || keep.Get("a").tab().Get("box").tab() != keep {
		t.Error("retained table corrupted")
	}
	keep = nil
	if s := left(); s != "3,0" {
		t.Error("after releasing all", s)
	}
}

func TestShapeRandomLua(t *testing.T) {
	g := New()
	defer g.Close()
	f, err := g.Load(`
		local a, b, seed = ...
		local x = seed * 7919 + 1
		local function rnd(n) x = (x * 1103515245 + 12345) % 2147483648 return x // 65536 % n end
		local names = {"id", "name", "next", "score", "on", "extra", "more"}
		if seed % 2 == 0 then names[7] = nil names[6] = nil end
		local log = {{}, {}}
		local function metas(l)
			return {
				false,
				{__index = {id = "I", extra = "E"}},
				{__index = function(_, k) l[#l + 1] = "get " .. tostring(k) return "f" end},
				{__newindex = function(t, k, v) l[#l + 1] = "set " .. tostring(k) rawset(t, k, v) end},
				{__mode = "v", __len = function() return 5 end},
				{__mode = "k", __index = rawget},
			}
		end
		local ma, mb = metas(log[1]), metas(log[2])
		local mode = 1
		local function meta(i) mode = i setmetatable(a, ma[i] or nil) setmetatable(b, mb[i] or nil) end
		local function same(op)
			for i = 1, #names do
				local k = names[i]
				if a[k] ~= b[k] or rawget(a, k) ~= rawget(b, k) then error(op .. ": " .. k .. " " .. tostring(a[k]) .. " " .. tostring(b[k])) end
			end
			assert(a.id == b.id and a.name == b.name and a.next == b.next and a.score == b.score and a.on == b.on and a.extra == b.extra, op)
			for i = 0, 4 do assert(a[i] == b[i], op) end
			assert(rawlen(a) == rawlen(b) or rawget(a, rawlen(a) + 1) == nil, op)
			local n, m = 0, 0
			for k, v in pairs(a) do assert(rawequal(rawget(b, k), v), op) n = n + 1 end
			for k, v in next, b do m = m + 1 end
			assert(n == m, op)
			assert(table.concat(log[1], ";") == table.concat(log[2], ";"), op)
		end
		local objs = {{}, {}, {}}
		local function value()
			local r = rnd(8)
			if r < 3 then return nil elseif r < 5 then return rnd(100) elseif r < 6 then return "s" .. rnd(9) elseif r < 7 then return objs[rnd(3) + 1] end
			return rnd(2) == 0
		end
		for step = 1, 25 do
			local r, v, k = rnd(9), value(), names[rnd(#names) + 1]
			if r == 0 then a.id = v b.id = v
			elseif r == 1 then a.next = v b.next = v
			elseif r == 2 then a.extra = v b.extra = v
			elseif r == 3 then a[k] = v b[k] = v
			elseif r == 4 then rawset(a, k, v) rawset(b, k, v)
			elseif r == 5 then local i = rnd(5) a[i] = v b[i] = v
			elseif r == 6 then meta(rnd(6) + 1)
			elseif r == 7 then
				local seen, at, to = {}, rnd(4), rnd(6) + 1
				for key in next, a do
					assert(not seen[key], "duplicate key") seen[key] = true
					if rnd(2) == 0 then rawset(a, key, v) rawset(b, key, v) end
					at = at - 1
					if at == 0 then meta(to) end
				end
				for key in next, b do assert(seen[key] or v == nil or rawget(a, key) ~= nil) end
			else
				if type(rawget(a, "score")) == "number" then a.score = a.score + 1 b.score = b.score + 1 end
				if rnd(20) == 0 then collectgarbage() end
			end
			same("step " .. step .. " op " .. r)
		end
		return true`, "=ops")
	if err != nil {
		t.Fatal(err)
	}
	shapedLeft := 0
	seeds := 4000
	if testing.Short() {
		seeds = 400
	}
	for seed := range seeds {
		row := shRow{ID: 1, Name: "a", Score: 2.5, On: true}
		if seed%3 == 0 {
			row.Next = 9
		}
		a := shapedRow(t, g, row)
		b := newTable(0, 0)
		for k, v := range a.each() {
			b.set(g.main, k, v)
		}
		if _, err := f.Call(a, b, seed); err != nil {
			t.Fatal("seed", seed, err)
		}
		if a.isShaped() {
			shapedLeft++
		}
	}
	if shapedLeft == 0 {
		t.Error("no table remained shaped")
	}
}
