package oboro

import (
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type (
	csRow struct {
		ID     int
		Name   string
		Email  string
		Age    int
		Score  int
		Active bool
		Admin  bool
	}
	csOmit struct {
		A int     `lua:"a,omitempty"`
		B string  `lua:"b,omitempty"`
		C bool    `lua:"c,omitempty"`
		D *int    `lua:"d,omitempty"`
		E []int   `lua:"e,omitempty"`
		F float64 `lua:"f,omitempty"`
		G int
	}
	csStr   string
	csInt   int
	csBool  bool
	csFlt   float32
	csU8    uint8
	csBytes []byte
	csNamed struct {
		S csStr
		I csInt
		B csBool
		F csFlt
		U csU8
		Y csBytes
	}
	csInner struct {
		X, Y int
		Same string
	}
	csLower struct{ Low int }
	csEmbed struct {
		csLower
		csInner
		Same string
	}
	csEmbedPtr struct {
		*csInner
		Z int
	}
	csEmbedTag struct {
		csInner `lua:"inner"`
		Z       int
	}
	CsPub struct{ P int }

	csEmbedPub struct {
		CsPub `lua:"pub"`
		Q     int
	}
	csDup struct {
		A any `lua:"k"`
		B any `lua:"k"`
		C int
	}
	csNums struct {
		I8  int8
		I64 int64
		U   uint64
		Up  uintptr
		F32 float32
		F64 float64
		Dur time.Duration
	}
	csHidden struct {
		A    int
		b    int
		Skip int `lua:"-"`
		HTTP int
		Ren  int `lua:"other"`
	}
	csErrStr struct{ E csStrErr }
	csStrErr string
	csErr    struct{ N int }
	csPtrErr struct{ N int }
	csErrs   struct {
		V csErr
		P *csPtrErr
		N *csPtrErr
		W csPtrErr
		E error
		Z error
	}
	csIn struct {
		A, B, C any
		S       fmt.Stringer
	}
	csNode struct {
		V    int
		Next any
	}
	csTables struct {
		V Value
		T *Table
		N *Table
		F Function
	}
	csKinds struct {
		PI *int
		PS *string
		NI *int
		Fn func(int) int
		NF func()
		Ch chan int
		NC chan int
		M  map[string]int
		NM map[string]int
		L  []int
		NL []int
		Ar [2]string
		By []byte
		NB []byte
		In csInner
		C  complex128
	}
	csReg  struct{ N int }
	csHave struct {
		R csReg
		P *csReg
		S csStr
		I int
	}
)

func (e csStrErr) Error() string  { return "strerr " + string(e) }
func (e csErr) Error() string     { return fmt.Sprint("err ", e.N) }
func (e *csPtrErr) Error() string { return fmt.Sprint("ptrerr ", e.N) }

func csShow(v Value) string {
	switch v.kind() {
	case KTable:
		var ks []string
		for k, e := range v.tab().each() {
			ks = append(ks, csShow(k)+"="+csShow(e))
		}
		slices.Sort(ks)
		return "{" + strings.Join(ks, " ") + "}"
	case KString:
		return fmt.Sprintf("%q", v.str())
	case KInt:
		return fmt.Sprint(v.int())
	case KFloat:
		return fmt.Sprintf("f%v", v.flt())
	case KTrue, KFalse:
		return fmt.Sprint(v.kind() == KTrue)
	case KUserdata:
		d := v.ud().data
		if e, ok := d.(error); ok {
			return "ud:" + e.Error()
		}
		if rv := reflect.ValueOf(d); rv.Kind() == reflect.Pointer {
			return fmt.Sprintf("ud:%T:%v", d, rv.Elem())
		}
		return fmt.Sprintf("ud:%T", d)
	}
	return v.kind().String()
}

func csCheck(t *testing.T, g *State, v any, want string) {
	t.Helper()
	got, err := g.ToValue(v)
	if err != nil {
		t.Errorf("%T: %v", v, err)
		return
	}
	if s := csShow(got); s != want {
		t.Errorf("%T\n got %s\nwant %s", v, s, want)
	}
	sl := reflect.MakeSlice(reflect.SliceOf(reflect.TypeOf(v)), 2, 2)
	sl.Index(0).Set(reflect.ValueOf(v))
	sl.Index(1).Set(reflect.ValueOf(v))
	got, err = g.ToValue(sl.Interface())
	if s := csShow(got); err != nil || s != "{1="+want+" 2="+want+"}" {
		t.Errorf("[]%T: %v\n got %s\nwant 2 x %s", v, err, s, want)
	}
}

func TestConvertStructFields(t *testing.T) {
	g := New()
	n, s := 7, "p"
	tab := g.NewTable()
	tab.Set("x", 1)
	lf, err := g.Load("return 1", "f")
	if err != nil {
		t.Fatal(err)
	}
	big := struct{ A0, A1, A2, A3, A4, A5, A6, A7, A8, A9, B0, B1, B2, B3, B4, B5, B6, B7, B8, B9 int }{B9: 3, A0: 1}
	bigWant := `{"a0"=1 "a1"=0 "a2"=0 "a3"=0 "a4"=0 "a5"=0 "a6"=0 "a7"=0 "a8"=0 "a9"=0 ` +
		`"b0"=0 "b1"=0 "b2"=0 "b3"=0 "b4"=0 "b5"=0 "b6"=0 "b7"=0 "b8"=0 "b9"=3}`
	for _, c := range []struct {
		v    any
		want string
	}{
		{csRow{1, "n", "e", 2, 3, true, false}, `{"active"=true "admin"=false "age"=2 "email"="e" "id"=1 "name"="n" "score"=3}`},
		{struct{}{}, `{}`},
		{big, bigWant},
		{csOmit{}, `{"g"=0}`},
		{csOmit{A: 1, C: true, G: 2}, `{"a"=1 "c"=true "g"=2}`},
		{csOmit{1, "b", true, &n, []int{}, 1.5, 2}, `{"a"=1 "b"="b" "c"=true "d"=ud:*int:7 "e"={} "f"=f1.5 "g"=2}`},
		{csNamed{"s", 1, true, 0.5, 200, csBytes("yy")}, `{"b"=true "f"=f0.5 "i"=1 "s"="s" "u"=200 "y"="yy"}`},
		{csEmbed{csLower{4}, csInner{1, 2, "in"}, "out"}, `{"low"=4 "same"="out" "x"=1 "y"=2}`},
		{csEmbedPtr{nil, 3}, `{"z"=3}`},
		{csEmbedPtr{&csInner{1, 2, "q"}, 3}, `{"same"="q" "x"=1 "y"=2 "z"=3}`},
		{csEmbedTag{csInner{1, 2, "q"}, 3}, `{"same"="q" "x"=1 "y"=2 "z"=3}`},
		{csEmbedPub{CsPub{1}, 2}, `{"p"=1 "pub"={"p"=1} "q"=2}`},
		{csDup{1, 2, 3}, `{"c"=3 "k"=2}`},
		{csDup{1, nil, 3}, `{"c"=3 "k"=1}`},
		{csDup{nil, nil, 3}, `{"c"=3}`},
		{csNums{-8, math.MinInt64, math.MaxInt64, 9, 0.25, 1, 1500 * time.Millisecond},
			`{"dur"=f1.5 "f32"=f0.25 "f64"=f1 "i64"=-9223372036854775808 "i8"=-8 "u"=9223372036854775807 "up"=9}`},
		{struct{ U uint64 }{math.MaxInt64 + 1}, `{"u"=f9.223372036854776e+18}`},
		{csHidden{1, 2, 3, 4, 5}, `{"a"=1 "http"=4 "other"=5}`},
		{csErrStr{"x"}, `{"e"="x"}`},
		{csErr{1}, `ud:err 1`},
		{csErrs{csErr{1}, &csPtrErr{2}, nil, csPtrErr{3}, errors.New("e"), nil},
			`{"e"=ud:e "p"=ud:ptrerr 2 "v"=ud:err 1 "w"={"n"=3}}`},
		{csIn{1, "s", nil, nil}, `{"a"=1 "b"="s"}`},
		{csIn{csInner{1, 2, ""}, []any{nil, 1}, (*int)(nil), time.Second},
			`{"a"={"same"="" "x"=1 "y"=2} "b"={2=1} "s"=f1}`},
		{csNode{1, csNode{2, nil}}, `{"next"={"v"=2} "v"=1}`},
		{csTables{mkInt(3), tab, nil, lf}, `{"f"=function "t"={"x"=1} "v"=3}`},
		{csTables{}, `{}`},
		{csKinds{PI: &n, PS: &s, Fn: func(i int) int { return i }, Ch: make(chan int), M: map[string]int{"a": 1},
			L: []int{4}, By: []byte("by"), Ar: [2]string{"u", "v"}},
			`{"ar"={1="u" 2="v"} "by"="by" "c"=ud:complex128 "ch"=ud:chan int "fn"=function ` +
				`"in"={"same"="" "x"=0 "y"=0} "l"={1=4} "m"={"a"=1} "nb"="" "nl"={} "nm"={} "pi"=ud:*int:7 "ps"=ud:*string:p}`},
	} {
		csCheck(t, g, c.v, c.want)
	}
}

func TestConvertStructOrder(t *testing.T) {
	g := New()
	keys := func(t *Table) (ks []string) {
		for k := range t.each() {
			ks = append(ks, k.String())
		}
		return
	}
	for _, v := range []any{
		csRow{}, csInner{}, csNums{}, csDup{1, 2, 3}, csEmbed{},
		struct{ A int }{}, struct{ A, B int }{}, struct{ A, B, C, D int }{}, struct{ A, B, C, D, E, F, G, H int }{},
	} {
		fs := fieldsOf(reflect.TypeOf(v))
		want := newTable(0, len(fs.list))
		for i := range fs.list {
			want.setStr(nil, mkStr(fs.list[i].name).strObj(), mkInt(1))
		}
		got, err := g.ToValue([]any{v})
		if err != nil {
			t.Fatal(err)
		}
		order := keys(want)
		if _, dup := v.(csDup); !dup {
			order = order[:0]
			for i := range fs.list {
				order = append(order, fs.list[i].name)
			}
		}
		if a, b := keys(got.tab().getInt(1).tab()), order; !slices.Equal(a, b) {
			t.Errorf("%T: %v, want %v", v, a, b)
		}
	}
}

func TestConvertStructMutate(t *testing.T) {
	g := New()
	rows := []csRow{{ID: 1, Name: "a"}, {ID: 2, Name: "b"}}
	for range 3 {
		if err := g.Set("rows", rows); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString(`
			local a, b = rows[1], rows[2]
			assert(#rows == 2 and a.id == 1 and a.name == "a" and b.id == 2 and b.name == "b" and a.zz == nil)
			for i = 1, 40 do a["k" .. i] = i end
			for i = 1, 40 do assert(a["k" .. i] == i and b["k" .. i] == nil) end
			for k in pairs(b) do b[k] = nil end
			assert(next(b) == nil)
			b.name, b.new = "c", 1
			assert(b.name == "c" and b.new == 1 and b.id == nil and a.id == 1 and a.admin == false)
			local n = 0
			for k, v in pairs(a) do n = n + 1 end
			assert(n == 47)
			rows[3] = 1
			assert(#rows == 3)`)
		if err != nil {
			t.Fatal(err)
		}
	}
	if rows[0].Name != "a" || rows[1].Name != "b" {
		t.Error("changed the source")
	}
}

func TestConvertStructRegister(t *testing.T) {
	g, other := New(), New()
	v := csHave{csReg{1}, &csReg{2}, "s", 3}
	plain := `{"i"=3 "p"=ud:*oboro.csReg:{2} "r"={"n"=1} "s"="s"}`
	csCheck(t, g, v, plain)
	csCheck(t, g, csReg{1}, `{"n"=1}`)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(RegisterType[csReg](g))
	csCheck(t, g, v, `{"i"=3 "p"=ud:*oboro.csReg:{2} "r"=ud:*oboro.csReg:{1} "s"="s"}`)
	csCheck(t, g, csReg{1}, `ud:*oboro.csReg:{1}`)
	must(RegisterType[csStr](g))
	csCheck(t, g, v, `{"i"=3 "p"=ud:*oboro.csReg:{2} "r"=ud:*oboro.csReg:{1} "s"=ud:*oboro.csStr:s}`)
	must(RegisterType[int](g))
	csCheck(t, g, v, `{"i"=ud:*int:3 "p"=ud:*oboro.csReg:{2} "r"=ud:*oboro.csReg:{1} "s"=ud:*oboro.csStr:s}`)
	csCheck(t, other, v, plain)
	must(RegisterType[time.Duration](g))
	csCheck(t, g, struct{ D time.Duration }{time.Second}, `{"d"=f1}`)
	csCheck(t, other, csErrs{V: csErr{1}}, `{"v"=ud:err 1 "w"={"n"=0}}`)
	must(RegisterType[csErr](other))
	r, err := other.ToValue([]csErr{{1}})
	if err != nil || r.tab().getInt(1).ud().meta != other.ext().types[reflect.TypeFor[csErr]()] {
		t.Error("registered error type lost its metatable", err)
	}
	must(RegisterType[csRow](g))
	csCheck(t, g, csOmit{G: 1}, `{"g"=ud:*int:1}`)
	r, err = g.ToValue([]csRow{{ID: 1}, {ID: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if u := r.tab().getInt(2); u.kind() != KUserdata || u.ud().data.(*csRow).ID != 2 {
		t.Error("registered row type:", csShow(r))
	}
}

func TestConvertStructErrors(t *testing.T) {
	g := New()
	const deep = "lua: value is nested too deeply (or contains a cycle)"
	loop := map[string]any{}
	loop["k"] = csNode{1, loop}
	_, err := g.ToValue([]csNode{{1, loop}})
	if err == nil || !strings.HasPrefix(err.Error(), "[0]: next: [k]: next: [k]: ") || !strings.HasSuffix(err.Error(), ": "+deep) {
		t.Errorf("cycle: %v", err)
	}
	type inner struct{ V int }
	type outer struct{ L []inner }
	for _, c := range []struct {
		v     any
		depth int
		want  string
	}{
		{inner{}, 199, ""},
		{inner{}, 200, "v: " + deep},
		{inner{}, 201, deep},
		{[]inner{{}}, 198, ""},
		{[]inner{{}}, 199, "[0]: v: " + deep},
		{[]inner{{}}, 200, "[0]: " + deep},
		{[]inner{}, 200, ""},
		{outer{[]inner{{}}}, 197, ""},
		{outer{[]inner{{}}}, 198, "l: [0]: v: " + deep},
		{struct{ D time.Duration }{}, 200, "d: " + deep},
		{struct {
			A int `lua:"a,omitempty"`
		}{}, 200, ""},
		{struct{}{}, 200, ""},
	} {
		_, err := reflectToValue(g, reflect.ValueOf(c.v), c.depth)
		if got := fmt.Sprint(err); got != c.want && !(err == nil && c.want == "") {
			t.Errorf("%T at %d: %q, want %q", c.v, c.depth, got, c.want)
		}
	}
	n := 1
	for _, c := range []struct {
		v    any
		want string
	}{
		{csRow{}, ""},
		{csKinds{PI: &n}, "pi: " + errNeedState.Error()},
		{csErrs{}, "v: " + errNeedState.Error()},
		{[]csErrs{{}}, "[0]: v: " + errNeedState.Error()},
		{[]csErr{{}}, "[0]: " + errNeedState.Error()},
		{csEmbedPtr{}, ""},
	} {
		_, err := toValue(nil, c.v, 0)
		if got := fmt.Sprint(err); got != c.want && !(err == nil && c.want == "") {
			t.Errorf("no State, %T: %q, want %q", c.v, got, c.want)
		}
	}
}

func TestConvertStructParallel(t *testing.T) {
	type fresh struct {
		A int
		B string
		C csInner
		D *int `lua:"d,omitempty"`
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			g := New()
			for j := range 50 {
				if i%2 == 1 && j == 25 {
					if err := RegisterType[csInner](g); err != nil {
						t.Error(err)
					}
				}
				r, err := g.ToValue([]fresh{{A: i}, {B: "b"}})
				if err != nil {
					t.Error(err)
					return
				}
				c := `{"same"="" "x"=0 "y"=0}`
				if i%2 == 1 && j >= 25 {
					c = `ud:*oboro.csInner:{0 0 }`
				}
				want := fmt.Sprintf(`{1={"a"=%d "b"="" "c"=%s} 2={"a"=0 "b"="b" "c"=%s}}`, i, c, c)
				if s := csShow(r); s != want {
					t.Errorf("got %s\nwant %s", s, want)
				}
				r.tab().getInt(1).tab().Set("a", nil)
				r.tab().getInt(1).tab().Set("more", j)
			}
		})
	}
	wg.Wait()
}

func BenchmarkToValueStructs(b *testing.B) {
	const n = 1000
	run := func(name string, reg bool, rows any) {
		b.Run(name, func(b *testing.B) {
			g := New()
			if reg {
				if err := RegisterType[csReg](g); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := g.ToValue(rows); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/row")
		})
	}
	rows, omit := make([]csRow, n), make([]csOmit, n)
	anys := make([]any, n)
	for i := range rows {
		rows[i] = csRow{i, "name", "name@example.com", i % 90, i * 3, i%2 == 0, i%7 == 0}
		omit[i].G = i
		if i%2 == 0 {
			omit[i].A, omit[i].B = i, "b"
		}
		anys[i] = rows[i]
	}
	run("rows", false, rows)
	run("rows-registered", true, rows)
	run("any", false, anys)
	run("omit", false, omit)
}

type convTree struct{ A, B *convTree }

func TestConvertSharedTables(t *testing.T) {
	g := New(WithMemoryLimit(64 << 20))
	defer g.Close()
	const src = `local t = {} for i = 1, 40 do t = {a = t, b = t} end return t`
	const list = `local t = {1} for i = 1, 40 do t = {t, t} end return t`
	v, w := mustDo(t, g, src)[0], mustDo(t, g, list)[0]
	for name, f := range map[string]func() error{
		"Eval any":   func() error { _, err := Eval[any](g, src); return err },
		"Eval tree":  func() error { _, err := Eval[*convTree](g, src); return err },
		"Eval map":   func() error { _, err := Eval[map[string]any](g, src); return err },
		"Eval []any": func() error { _, err := Eval[[]any](g, list); return err },
		"As any":     func() error { _, err := As[any](v); return err },
		"As []any":   func() error { _, err := As[[]any](w); return err },
		"Convert":    func() error { var x any; return g.Convert(v, &x) },
	} {
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		err := f()
		runtime.ReadMemStats(&b)
		if n := (b.TotalAlloc - a.TotalAlloc) >> 20; n > 300 || !errors.Is(err, ErrMemoryLimit) {
			t.Errorf("%s: %d MB, %v", name, n, err)
		}
	}
	g.Set("f", func(any) {})
	if _, err := g.DoString(`local t = {} for i = 1, 40 do t = {a = t, b = t} end f(t)`); err == nil {
		t.Error("no error")
	}
	rounds, listN := 3, 1000000
	if testing.Short() {
		rounds, listN = 1, 100000
	}
	for range rounds {
		m, err := Eval[map[string]any](g, `local s = {x = 1} return {a = s, b = s, c = {s, s}}`)
		if err != nil || m["b"].(map[string]any)["x"] != int64(1) || len(m["c"].([]any)) != 2 {
			t.Fatal(m, err)
		}
		n, err := Eval[[]int64](g, fmt.Sprintf(`local t = {} for i = 1, %d do t[i] = i end return t`, listN))
		if err != nil || len(n) != listN {
			t.Fatal(len(n), err)
		}
	}
}

type cvInner struct{ V int }
type cvEmbed struct{ Deep string }
type cvAll struct {
	*cvEmbed
	B    bool
	I8   int8
	U    uint
	F    float32
	S    string
	By   []byte
	Arr  [2]int
	L    []cvInner
	M    map[string]int
	P    *cvInner
	D    time.Duration
	E    error
	W    io.Writer
	T    *Table
	Fn   Function
	Cb   func(int) int
	Any  any
	C    chan int
	Skip int `lua:"-"`
}

func TestConvertErrors(t *testing.T) {
	g := New()
	defer g.Close()
	for _, c := range []struct{ src, want string }{
		{"{b=1}", "b: boolean expected, got number"},
		{"{i8=128}", "i8: 128 is out of range for int8"},
		{"{i8=1.5}", "i8: number has no integer representation"},
		{"{i8={}}", "i8: number expected, got table"},
		{"{u=-1}", "u: -1 is out of range for uint"},
		{"{f='x'}", "f: number expected, got string"},
		{"{s={}}", "s: string expected, got table"},
		{"{by=1}", "by: table expected, got number"},
		{"{arr={1}}", "arr: 2 elements expected, got 1"},
		{"{arr={1,'x'}}", "arr: [2]: number expected, got string"},
		{"{l={{v=1},{v='q'}}}", "l: [2]: v: number expected, got string"},
		{"{l={{v=1},7}}", "l: [2]: cvInner or table expected, got number"},
		{"{m={a='z'}}", "m: [a]: number expected, got string"},
		{"{m={[{}]=1}}", "m: key table"},
		{"{p=1}", "p: cvInner or table expected, got number"},
		{"{d='zz'}", "d: time: invalid duration"},
		{"{d={}}", "d: duration (seconds"},
		{"{w=1}", "w: io.Writer expected, got number"},
		{"{t=1}", "t: table expected, got number"},
		{"{fn=1}", "fn: function expected, got number"},
		{"{cb=1}", "cb: function expected, got number"},
		{"{c=1}", "c: chan int expected, got number"},
		{"5", "cvAll or table expected, got number"},
		{"io.stdout", "expected, got"},
	} {
		_, err := Eval[cvAll](g, c.src)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s:\n got %v\nwant %s", c.src, err, c.want)
		}
	}
	v, err := Eval[cvAll](g, `{b=true,i8='-5',u=3.0,f='0x10',s=12,by='ab',arr={1,2},l={{v=1}},m={a=1},p={v=2},d=2,e='bad',t={7},
		fn=print,cb=function(x) return x+1 end,any={1,2},skip=9,Skip=9}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintln(v.B, v.I8, v.U, v.F, v.S, string(v.By), v.Arr, v.L, v.M, v.P.V, v.D, v.E, v.T.Len(), v.Cb(1), v.Any, v.Skip); got !=
		"true -5 3 16 12 ab [1 2] [{1}] map[a:1] 2 2s bad 1 2 [1 2] 0\n" {
		t.Error(got)
	}
	if _, err := As[func()](g.Get("print")); !errors.Is(err, errNeedState) {
		t.Error(err)
	}
	if _, err := As[Function](g.Get("print")); !errors.Is(err, errNeedState) {
		t.Error(err)
	}
	for _, d := range []any{nil, 5, (*int)(nil)} {
		if g.Convert(Nil, d) == nil || g.ConvertStrict(Nil, d) == nil {
			t.Error("no error for", d)
		}
	}
	var a, b int
	if err := g.ConvertAll([]Value{mkInt(1)}, &a, &b); err == nil || !strings.Contains(err.Error(), "result 2") {
		t.Error(err)
	}
}

func TestToValueEdges(t *testing.T) {
	g := New()
	defer g.Close()
	loop := []any{nil}
	loop[0] = loop
	type named []byte
	for _, c := range []struct {
		v    any
		want string
	}{
		{uint64(1 << 63), "9.2233720368547758e+18"}, {uint8(7), "7"}, {float32(0.5), "0.5"}, {named("nb"), "nb"},
		{(*Table)(nil), "nil"}, {(*Error)(nil), "nil"}, {&Error{Value: mkInt(4)}, "4"}, {(*cvInner)(nil), "nil"},
		{(func())(nil), "nil"}, {(chan int)(nil), "nil"},
	} {
		if v, err := g.ToValue(c.v); err != nil || v.String() != c.want {
			t.Errorf("%T: %v %v, want %s", c.v, v, err, c.want)
		}
	}
	for _, v := range []any{loop, map[string]any{"k": loop}, struct{ X any }{loop}, map[float64]int{nan(): 1}, map[any]int{[1]any{loop[0]}[0] == nil: 1, nil: 2}} {
		if x, err := g.ToValue(v); err == nil {
			t.Errorf("%T: no error, %v", v, x)
		}
	}
	tb := g.NewTable()
	for _, err := range []error{tb.Set(nil, 1), tb.Set(nan(), 1), tb.Set(loop, 1), tb.Set("f", func() {}), tb.Append(func() {}), g.SetIn(tb, loop, 1), g.SetIn(tb, 1, loop), tb.Set("e", errors.New("x"))} {
		if err == nil {
			t.Error("no error")
		}
	}
	if tb.Len() != 0 || !tb.Get(loop).IsNil() || !tb.Get(nil).IsNil() || !tb.Get(1.5).IsNil() {
		t.Error("table changed")
	}
}

func nan() float64 { z := 0.0; return z / z }

func TestFuncShapes(t *testing.T) {
	g := New()
	defer g.Close()
	fs := map[string]any{
		"sb":  func(s string) bool { return s == "1" },
		"ssb": func(a, b string) bool { return a == b },
		"ii":  func(i int) int { return i * 2 }, "iii": func(a, b int) int { return a - b },
		"i6": func(i int64) int64 { return -i }, "i66": func(a, b int64) int64 { return a % b },
		"ff": func(f float64) float64 { return f / 2 }, "fff": func(a, b float64) float64 { return a * b },
		"tb": func(t *Table) { t.Set("z", 1) }, "vv": func(v Value) Value { return v },
		"sse": func(s string) (string, error) {
			if s == "" {
				return "", errors.New("empty")
			}
			return s + s, nil
		},
	}
	for k, f := range fs {
		if err := g.Set(k, f); err != nil {
			t.Fatal(err)
		}
	}
	r, err := g.DoString(`local t={} tb(t)
		return sb(1), ssb(1,"1"), ii("4"), iii(5.0,3), i6(2), i66(7,4), ff("3"), fff(2,1.5), t.z, vv(nil), vv(t)==t, sse("a")`)
	if err != nil {
		t.Fatal(err)
	}
	if s := joinVals(r); s != "true true 8 2 -2 3 1.5 3.0 1 nil true aa" {
		t.Error(s)
	}
	for _, c := range []struct{ src, want string }{
		{"sb()", "bad argument #1 to 'sb' (string expected, got no value)"},
		{"ssb('a',{})", "bad argument #2 to 'ssb' (string expected, got table)"},
		{"ii(1.5)", "bad argument #1 to 'ii' (number has no integer representation)"},
		{"iii(1)", "bad argument #2 to 'iii' (number expected, got no value)"},
		{"i6('x')", "bad argument #1 to 'i6' (number expected, got string)"},
		{"ff({})", "bad argument #1 to 'ff' (number expected, got table)"},
		{"tb(1)", "bad argument #1 to 'tb' (table expected, got number)"},
		{"sse('')", "empty"},
		{"i66(1,0)", "divide by zero"},
	} {
		if _, err := g.DoString(c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.src, err)
		}
	}
}

type benchExpr struct {
	Kind   string `lua:"kind"`
	Name   string `lua:"name,omitempty"`
	Member string `lua:"member,omitempty"`
	Base   *benchExpr
}

type benchFile struct {
	Path  string
	exprs []*benchExpr
}

func (f *benchFile) Exprs(kind string) []*benchExpr {
	out := make([]*benchExpr, 0, len(f.exprs))
	for _, e := range f.exprs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func BenchmarkPluginASTScan(b *testing.B) {
	f := &benchFile{Path: "View.swift"}
	for i := range 200 {
		name := "Color"
		member := "primary"
		if i%5 == 0 {
			member = "red"
		} else if i%3 == 0 {
			name = "Other"
		}
		f.exprs = append(f.exprs, &benchExpr{
			Kind:   "member",
			Member: member,
			Base:   &benchExpr{Kind: "ref", Name: name},
		})
	}
	g := New(WithLibs(LibSafe))
	defer g.Close()
	fn, err := g.Load(`
		local file = ...
		local types = { Color = true, UIColor = true }
		local allowed = { clear = true, primary = true }
		local hits = 0
		for _, expr in ipairs(file:exprs("member")) do
			local base = expr.base
			if base and base.kind == "ref" and types[base.name] and not allowed[expr.member] then
				hits = hits + 1
			end
		end
		return hits`, "=rule")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r, err := fn.Call(f)
		if err != nil || r[0].int() != 40 {
			b.Fatal(r, err)
		}
	}
}

func TestReflectFnReentrantBuf(t *testing.T) {
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if err := g.Set("reenter", func(n int, cb Function, extra ...int) (int, error) {
		sum := n
		for _, e := range extra {
			sum += e
		}
		if n > 0 {
			r, err := cb.Call(n - 1)
			if err != nil {
				return 0, err
			}
			v, _ := r[0].Int()
			sum += int(v)
		}
		return sum, nil
	}); err != nil {
		t.Fatal(err)
	}
	res, err := g.DoString(`
		local function rec(k)
			return reenter(k, rec, 1, 2)
		end
		return rec(10)
	`)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := res[0].Int(); got != 88 {
		t.Fatalf("want 88, got %d", got)
	}
}

func BenchmarkPluginASTScanSliceView(b *testing.B) {
	f := &benchFile{}
	for i := range 200 {
		name := "Other"
		member := "value"
		if i%5 == 0 {
			name = "Color"
			member = "red"
		}
		f.exprs = append(f.exprs, &benchExpr{
			Kind:   "member",
			Member: member,
			Base:   &benchExpr{Kind: "ref", Name: name},
		})
	}
	g := New(WithLibs(LibSafe))
	defer g.Close()
	if err := g.Set("exprsView", func(bf *benchFile) SliceView[*benchExpr] {
		return ViewSlice(bf.exprs)
	}); err != nil {
		b.Fatal(err)
	}
	fn, err := g.Load(`
		local file = ...
		local types = { Color = true, UIColor = true }
		local allowed = { clear = true, primary = true }
		local hits = 0
		for _, expr in ipairs(exprsView(file)) do
			local base = expr.base
			if base and base.kind == "ref" and types[base.name] and not allowed[expr.member] then
				hits = hits + 1
			end
		end
		return hits`, "=rule")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		r, err := fn.Call(f)
		if err != nil || r[0].int() != 40 {
			b.Fatal(r, err)
		}
	}
}

func TestConvertStrictMapKeyAndValue(t *testing.T) {
	type key struct{ ID int }
	g := New()
	defer g.Close()

	if _, err := g.DoString(`
		badKey = { [{id = 1, typo = true}] = 42 }
		goodKey = { [{id = 1}] = 42 }
		badVal = { a = {id = 1, typo = true} }
	`); err != nil {
		t.Fatal(err)
	}

	origKeyMap := map[key]int{{ID: 9}: 99}
	if err := g.ConvertStrict(g.Get("badKey"), &origKeyMap); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("ConvertStrict badKey: want typo error, got %v", err)
	}
	if len(origKeyMap) != 1 || origKeyMap[key{ID: 9}] != 99 {
		t.Fatalf("ConvertStrict modified dst on badKey error: %v", origKeyMap)
	}
	if _, err := GetStrict[map[key]int](g, "badKey"); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("GetStrict badKey: want typo error, got %v", err)
	}

	origValMap := map[string]key{"keep": {ID: 7}}
	if err := g.ConvertStrict(g.Get("badVal"), &origValMap); err == nil || !strings.Contains(err.Error(), "typo") {
		t.Fatalf("ConvertStrict badVal: want typo error, got %v", err)
	}
	if len(origValMap) != 1 || origValMap["keep"].ID != 7 {
		t.Fatalf("ConvertStrict modified dst on badVal error: %v", origValMap)
	}

	got, err := GetStrict[map[key]int](g, "goodKey")
	if err != nil || len(got) != 1 || got[key{ID: 1}] != 42 {
		t.Fatalf("GetStrict goodKey: got %v, %v", got, err)
	}
}

func TestConvertStrictMutationGaps(t *testing.T) {
	type item struct {
		Port int
		Host string
		Ab   int
	}
	g := New()
	defer g.Close()
	if _, err := g.DoString(`
		badTrans = { prot = 80 }
		badDel = { por = 80 }
		badIns = { portt = 80 }
		badSub2 = { pxrt = 80 }
		badShort = { x = 1 }
		badFar = { zzzzzz = 1 }
		badSlice = { { prot = 80 } }
		notTable = 123
	`); err != nil {
		t.Fatal(err)
	}

	var nilPtr *item
	if err := g.ConvertStrict(g.Get("badTrans"), nilPtr); err == nil {
		t.Fatal("ConvertStrict accepted typed nil pointer")
	}
	if _, err := GetStrict[item](g, "notTable.sub"); err == nil {
		t.Fatal("GetStrict on non-table path should fail")
	}

	if _, err := GetStrict[[]item](g, "badSlice"); err == nil || !strings.Contains(err.Error(), "lua: badSlice[1].prot: unknown field (did you mean \"port\"?)") {
		t.Fatalf("GetStrict slice format mismatch: %v", err)
	}
	for _, tc := range []struct {
		name, want string
		noSuggest  bool
	}{
		{"badTrans", `did you mean "port"?`, false},
		{"badDel", `did you mean "port"?`, false},
		{"badIns", `did you mean "port"?`, false},
		{"badSub2", `did you mean "port"?`, false},
		{"badShort", "x: unknown field", true},
		{"badFar", "zzzzzz: unknown field", true},
	} {
		_, err := GetStrict[item](g, tc.name)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: got %v, want substring %q", tc.name, err, tc.want)
		}
		if tc.noSuggest && strings.Contains(err.Error(), "did you mean") {
			t.Fatalf("%s: unexpected suggestion: %v", tc.name, err)
		}
	}
}
