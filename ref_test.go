package oboro

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

type rvSub struct{ N int }
type rvAll struct {
	*rvSub
	Name  string
	Arr   [2]int
	Sub   rvSub
	Ptr   *rvSub
	List  []rvSub
	ByKey map[string]rvSub
	Ints  map[int]string
	Any   any
	Err   error
	Bytes []byte
	Loop  any
}

func (r rvAll) Hello() string    { return "hi " + r.Name }
func (r *rvAll) Rename(s string) { r.Name = s }

func TestRefKinds(t *testing.T) {
	g := New()
	defer g.Close()
	a := &rvAll{Name: "a", List: []rvSub{{1}, {2}}, ByKey: map[string]rvSub{"k": {5}}, Ints: map[int]string{1: "x", 7: "y"}, Any: rvSub{8}}
	loop := []any{nil}
	loop[0] = loop
	a.Loop = map[string]any{"v": loop}
	if err := g.SetRef("r", a); err != nil {
		t.Fatal(err)
	}
	if err := g.SetRef("arr", &a.Arr); err != nil {
		t.Fatal(err)
	}
	r, err := g.DoString(`
		r.name = "b" r:rename(r:hello()) r.arr[2] = 4 r.sub.n = 3 r.ptr = {n = 6} r.ptr.n = r.ptr.n + 1
		r.list[2].n = 20 r.list[3] = {n = 30} r.by_key.k.n = 50 r.by_key.z = {n = 9} r.by_key.k2 = nil
		r.ints[7] = nil r.ints[9] = "z" r.any.n = 80 r.bytes = "raw" r.err = "e"
		local out = {}
		local ks = {} for k, v in pairs(r.ints) do ks[#ks + 1] = k .. v end table.sort(ks) out[1] = table.concat(ks, ",")
		ks = {} for i, v in ipairs(r.list) do ks[#ks + 1] = v.n end out[2] = table.concat(ks, ",")
		ks = {} for k, v in pairs(arr) do ks[#ks + 1] = k .. "=" .. v end out[3] = table.concat(ks, ",")
		ks = 0 for k, v in pairs(r) do ks = ks + 1 end out[4] = ks
		out[5] = #r.list .. #r.ints .. #arr
		out[6] = tostring(r.sub == r.sub) .. tostring(r.sub == r.ptr) .. tostring(r == arr)
		return table.concat(out, " ")`)
	if err != nil {
		t.Fatal(err)
	}
	if s := joinVals(r); s != "1x,9z 1,20,30 1=0,2=4 11 322 truefalsefalse" {
		t.Error(s)
	}
	if a.Name != "hi b" || a.Arr != [2]int{0, 4} || a.Sub.N != 3 || a.Ptr.N != 7 || a.List[1].N != 20 || a.List[2].N != 30 ||
		a.ByKey["k"].N != 50 || a.ByKey["z"].N != 9 || len(a.Ints) != 2 || a.Any.(rvSub).N != 80 || string(a.Bytes) != "raw" || a.Err == nil {
		t.Errorf("%+v", *a)
	}
	for _, c := range []struct{ src, want string }{
		{"r.nope = 1", "rvAll has no field 'nope'"},
		{"r.n = 1", ""},
		{"r[1] = 1", "has no field"},
		{"r.arr[3] = 1", "index 3 is out of range (length 2)"},
		{"r.arr.x = 1", "index x is out of range"},
		{"r.list[9] = {}", "index 9 is out of range (length 3)"},
		{"r.list[1] = 5", "rvSub or table expected, got number"},
		{"r.ints.x = 'a'", "key x: number expected, got string"},
		{"local p = r.ptr r.ptr = nil return p.n", "no longer"},
		{"getmetatable(r).__index(arr, 1)", ""},
		{"getmetatable(r).__index(1, 1)", ""},
	} {
		_, err := g.DoString(c.src)
		if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.src, err)
		}
	}
	if r, err := g.DoString("return r.n, r[1], r.zz, r.arr[5], r.arr.x"); err != nil || joinVals(r) != "nil nil nil nil nil" {
		t.Error(r, err)
	}
	for _, p := range []any{nil, 5, (*rvAll)(nil), map[string]int(nil), "x"} {
		if g.SetRef("bad", p) == nil {
			t.Errorf("SetRef(%T): no error", p)
		}
	}
}

func TestScopeAfterEnd(t *testing.T) {
	g := New()
	defer g.Close()
	var s *Scope
	if err := g.Scope(func(x *Scope) error {
		s = x
		if x.Set("bad", 5) == nil {
			t.Error("Set(5): no error")
		}
		if _, err := x.ToRef(nil); err == nil {
			t.Error("ToRef(nil): no error")
		}
		return x.Set("f", func() int { return 1 })
	}); err != nil {
		t.Fatal(err)
	}
	_, e1 := s.ToRef(&rvSub{})
	_, e2 := s.NewFunction("f", func() {})
	if !errors.Is(e1, errScopeDone) || !errors.Is(e2, errScopeDone) || s.Set("x", &rvSub{}) == nil {
		t.Error(e1, e2)
	}
	if _, err := g.DoString("f()"); err == nil || !strings.Contains(err.Error(), "scope ended") {
		t.Error(err)
	}
}

type rvReg struct{ X int }

func (r *rvReg) Get() int { return r.X }

func TestRegisterTypeErrors(t *testing.T) {
	g := New()
	defer g.Close()
	if RegisterType[*rvReg](g) == nil || RegisterType[rvReg](g, Methods{"m": 5}) == nil {
		t.Error("no error")
	}
	if err := RegisterType[rvReg](g, Methods{"twice": func(r *rvReg) int { return 2 * r.X }}); err != nil {
		t.Fatal(err)
	}
	g.Set("v", rvReg{4})
	g.Set("p", &rvReg{5})
	g.Set("q", &rvSub{1})
	if r, err := g.DoString("v.x = v.x + 1 return v:twice(), p:get(), v == v, v == p, p.zz, v[1]"); err != nil || joinVals(r) != "10 5 true false nil nil" {
		t.Error(r, err)
	}
	for _, src := range []string{"v.get()", "v.get(1)", "v.get(q)", "v.twice(q)", "v.x = {}", "v.zz = 1", "v[1] = 1", "getmetatable(v).__index()", "getmetatable(v).__index(q, 'x')", "getmetatable(v).__newindex(q, 'x', 1)"} {
		if _, err := g.DoString(src); err == nil || strings.Contains(err.Error(), "internal error") {
			t.Errorf("%s: %v", src, err)
		}
	}
	var fn func(int) int
	if err := g.Convert(must(Eval[Value](g, "function(x) if x > 1 then error({code = x}) end return 'z' end")), &fn); err != nil {
		t.Fatal(err)
	}
	for _, x := range []int{1, 2} {
		func() {
			defer func() {
				if _, ok := recover().(*Error); !ok {
					t.Error("panic is not *Error")
				}
			}()
			fn(x)
		}()
	}
}

func must(v Value, err error) Value {
	if err != nil {
		panic(err)
	}
	return v
}

func TestErrorTextFromMeta(t *testing.T) {
	g := New()
	defer g.Close()
	f, err := g.Load(`error(setmetatable({}, {__tostring = function() return "custom" end}))`, "=x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Call(); err == nil || err.Error() != "custom" {
		t.Error(err)
	}
	c, err := g.NewCoroutine(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resume(); err == nil || err.Error() != "custom" {
		t.Error(err)
	}
	if _, err := g.NewCoroutine(5); err == nil {
		t.Error("no error")
	}
	f, _ = g.Load(`error(setmetatable({}, {__tostring = function() error("in") end}))`, "=x")
	c, _ = g.NewCoroutine(f)
	if _, err := c.Resume(); err == nil || idle(g) != nil {
		t.Error(err, idle(g))
	}
}

type anyRow struct{ N int }

func TestRefAnyKeyNumbers(t *testing.T) {
	for _, k := range []any{int(7), int8(7), int16(7), int32(7), int64(7), uint(7), uint8(7), uint16(7), uint32(7),
		uint64(7), uintptr(7), float32(7), float64(7)} {
		t.Run(fmt.Sprintf("%T", k), func(t *testing.T) {
			g := New()
			defer g.Close()
			m := map[any]string{k: "a", "s": "b", 1.5: "c", float32(2.5): "d"}
			if err := g.SetRef("m", m); err != nil {
				t.Fatal(err)
			}
			_, err := g.DoString(`
				assert(m[7] == "a" and m[7.0] == "a" and m.s == "b" and m[1.5] == "c" and m[2.5] == "d")
				assert(m[8] == nil and m[-7] == nil and m[7.5] == nil and m[0/0] == nil and m[1/0] == nil)
				local n = 0
				for k, v in pairs(m) do n = n + 1 assert(m[k] == v) end
				assert(n == 4 and #m == 4)
				m[7] = "z"
				assert(#m == 4)`)
			if err != nil || m[k] != "z" || len(m) != 4 {
				t.Fatal(err, m)
			}
			if _, err := g.DoString(`m[7] = nil assert(#m == 3 and m[7] == nil) m[9] = "new"`); err != nil || m[int64(9)] != "new" {
				t.Error(err, m)
			}
		})
	}
}

func TestRefAnyKeyExact(t *testing.T) {
	g := New()
	defer g.Close()
	m := map[any]int{int8(-56): 1, uint8(200): 2, float64(1 << 53): 3, float32(16777216): 4, uint64(1 << 63): 5, float64(1 << 63): 6}
	g.SetRef("m", m)
	_, err := g.DoString(`
		assert(m[200] == 2 and m[-56] == 1 and m[456] == nil)
		assert(m[1 << 53] == 3 and m[(1 << 53) + 1] == nil)
		assert(m[16777216] == 4 and m[16777217] == nil)
		assert(m[math.maxinteger] == nil and m[math.mininteger] == nil)
		assert(m[2.0^63] == 6)
		m[2.0^63] = nil
		assert(m[2.0^63] == 5)`)
	if err != nil {
		t.Error(err)
	}
	if m[float64(math.MaxInt64)] != 0 {
		t.Error(m)
	}
}

func TestRefAnyKeyNested(t *testing.T) {
	g := New()
	defer g.Close()
	m := map[any]anyRow{1: {10}}
	p := map[any]any{uint8(3): map[any]int{4: 5}}
	g.SetRef("m", m)
	g.SetRef("p", p)
	if _, err := g.DoString(`m[1].n = m[1].n + 1 assert(m[1].n == 11) p[3][4] = 6`); err != nil {
		t.Fatal(err)
	}
	if len(m) != 1 || m[1].N != 11 || p[uint8(3)].(map[any]int)[4] != 6 || len(p[uint8(3)].(map[any]int)) != 1 {
		t.Error(m, p)
	}
}

type anyName string
type anyID int

func TestRefAnyKeyPairs(t *testing.T) {
	g := New()
	defer g.Close()
	g.SetRef("m", map[any]int{int(1): 1, int64(1): 2, anyName("x"): 4, anyID(5): 8})
	if _, err := g.DoString(`local s, n = 0, 0 for k, v in pairs(m) do s, n = s + v, n + 1 end assert(s == 15 and n == 4, s)`); err != nil {
		t.Error(err)
	}
}

func TestRefAnyKeyPairsNestedMutation(t *testing.T) {
	for range 20 {
		g := New()
		m := map[any]anyRow{int(1): {10}, int64(1): {20}}
		if err := g.SetRef("m", m); err != nil {
			g.Close()
			t.Fatal(err)
		}
		if _, err := g.DoString(`for _, v in pairs(m) do v.n = v.n + 1 end`); err != nil {
			g.Close()
			t.Fatal(err)
		}
		g.Close()
		if m[int(1)].N != 11 || m[int64(1)].N != 21 || len(m) != 2 {
			t.Fatalf("unexpected map after pairs mutation: int(1)=%v int64(1)=%v len=%d", m[int(1)], m[int64(1)], len(m))
		}
	}
}

type uvOuter struct{ C uvInner }
type uvInner struct{ N int }

func TestUserValueOfRef(t *testing.T) {
	g := New(WithLibs(LibAll))
	defer g.Close()
	o := &uvOuter{uvInner{3}}
	if err := g.SetRef("r", o); err != nil {
		t.Fatal(err)
	}
	r := mustDo(t, g, `local c, n = r.c, 0
		for i = -1, 4 do
			if debug.getuservalue(c, i) ~= nil or debug.setuservalue(c, c, i) ~= nil then n = n + 1 end
			if debug.setuservalue(r, c, i) ~= nil then n = n + 1 end
		end
		c.n = c.n + 1
		return n, c.n, r.c.n`)
	if s := joinVals(r); s != "0 4 4" || o.C.N != 4 {
		t.Error(s, o.C.N)
	}
}
