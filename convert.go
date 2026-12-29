package oboro

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unsafe"
)

const maxConvDepth = 200

var (
	tError       = reflect.TypeFor[error]()
	tContext     = reflect.TypeFor[context.Context]()
	tState       = reflect.TypeFor[*State]()
	tThread      = reflect.TypeFor[*Thread]()
	tTable       = reflect.TypeFor[*Table]()
	tCoroutine   = reflect.TypeFor[*Coroutine]()
	tErrorPtr    = reflect.TypeFor[*Error]()
	tValue       = reflect.TypeFor[Value]()
	tFunction    = reflect.TypeFor[Function]()
	tSliceViewer = reflect.TypeFor[sliceViewer]()
	tDuration    = reflect.TypeFor[time.Duration]()

	errNeedState = errors.New("lua: this value needs a State (use State.ToValue, State.SetIn or State.Set)")
)

// ToValue converts a Go value to a Lua Value. Tables are copied; use ToRef or
// SetRef for mutable references. Struct fields use `lua:"name"` tags or
// snake_case; struct pointers, errors, and RegisterType types become userdata.
func (g *State) ToValue(v any) (Value, error) {
	r, err := toValue(g, v, 0)
	return g.hold(r), err
}

func (g *State) toValueNamed(v, name any) (Value, error) {
	if rv := reflect.ValueOf(v); rv.IsValid() && rv.Kind() == reflect.Func && !rv.IsNil() {
		if s, ok := name.(string); ok {
			return g.wrapFunc(s, v), nil
		}
	}
	return toValue(g, v, 0)
}

func strValue(g *State, s string) Value {
	if g != nil {
		switch len(s) {
		case 0:
			return mkStrObj(&noBytes)
		case 1:
			return mkStrObj(&oneByte[s[0]])
		default:
			if len(s) <= 40 {
				key := strObj{s: s}
				h := strHash(&key)
				if p := g.strings.lookupHash(s, h); p != nil {
					return mkStrObj(p)
				}
				x := g.ext()
				slot := h & 63
				if p := x.strCache[slot]; p != nil && p.hash == h && p.s == s {
					return mkStrObj(p)
				}
				so, b := newStrBuf(len(s))
				copy(b, s)
				so.hash = h
				x.strCache[slot] = so
				g.noteAlloc(int64(len(s)) + 32)
				return mkStrObj(so)
			}
		}
		g.noteAlloc(int64(len(s)) + 32)
	}
	return mkStr(s)
}

func readDirectField(g *State, x *ext, base unsafe.Pointer, f *fieldInfo) (Value, bool) {
	p := unsafe.Add(base, f.offset)
	if f.op != opAny {
		if f.op == opDuration {
			return mkFloat((*(*time.Duration)(p)).Seconds()), true
		}
		if x.types[f.typ] != nil {
			return Nil, false
		}
		switch f.op {
		case opString:
			return strValue(g, *(*string)(p)), true
		case opBool:
			return mkBool(*(*bool)(p)), true
		case opInt:
			switch f.typ.Kind() {
			case reflect.Int:
				return mkInt(int64(*(*int)(p))), true
			case reflect.Int64:
				return mkInt(*(*int64)(p)), true
			case reflect.Int32:
				return mkInt(int64(*(*int32)(p))), true
			case reflect.Int16:
				return mkInt(int64(*(*int16)(p))), true
			case reflect.Int8:
				return mkInt(int64(*(*int8)(p))), true
			}
		case opFloat:
			if f.typ.Kind() == reflect.Float64 {
				return mkFloat(*(*float64)(p)), true
			}
			return mkFloat(float64(*(*float32)(p))), true
		}
		return Nil, false
	}
	if et := f.typ; et.Kind() == reflect.Pointer && et != tTable && et != tCoroutine && et != tErrorPtr && !et.Implements(tError) && x.types[et] == nil {
		q := *(*unsafe.Pointer)(p)
		if q == nil {
			return Nil, true
		}
		g.noteAlloc(userdataBytes)
		return mkUD(&userdata{hdr: hdr{KUserdata}, meta: g.typeMeta(et.Elem()), data: reflect.NewAt(et.Elem(), q).Interface()}), true
	}
	return Nil, false
}

func toValue(g *State, v any, depth int) (Value, error) {
	switch x := v.(type) {
	case nil:
		return Nil, nil
	case Value:
		return x, nil
	case string:
		return strValue(g, x), nil
	case bool:
		return mkBool(x), nil
	case int:
		return mkInt(int64(x)), nil
	case int64:
		return mkInt(x), nil
	case float64:
		return mkFloat(x), nil
	case []byte:
		if g != nil {
			g.noteAlloc(int64(len(x)) + 32)
		}
		return mkStr(string(x)), nil
	case time.Duration:
		return mkFloat(x.Seconds()), nil
	case *Table:
		if x == nil {
			return Nil, nil
		}
		return mkTable(x), nil
	case Function:
		return x.v, nil
	case *Coroutine:
		if x == nil {
			return Nil, nil
		}
		return mkThread(x.t), nil
	case *Error:
		if x == nil {
			return Nil, nil
		}
		return x.Value, nil
	case sliceViewer:
		if g == nil {
			return Nil, errNeedState
		}
		return x.toSliceViewValue(g), nil
	}
	return reflectToValue(g, reflect.ValueOf(v), depth)
}

func reflectToValue(g *State, rv reflect.Value, depth int) (Value, error) {
	if depth > maxConvDepth {
		return Nil, errors.New("lua: value is nested too deeply (or contains a cycle)")
	}
	t := rv.Type()
	switch t {
	case tValue, tFunction, tTable, tDuration:
		return toValue(g, rv.Interface(), depth)
	}
	switch rv.Kind() {
	case reflect.Interface, reflect.Pointer, reflect.Func, reflect.Chan:
		if rv.IsNil() {
			return Nil, nil
		}
	}
	if g != nil && rv.Kind() != reflect.Interface {
		if m := g.ext().types[t]; m != nil && t.Kind() != reflect.Pointer {
			p := reflect.New(t)
			p.Elem().Set(rv)
			g.noteAlloc(userdataBytes)
			return mkUD(&userdata{hdr: hdr{KUserdata}, meta: m, data: p.Interface()}), nil
		}
	}
	switch rv.Kind() {
	case reflect.Interface:
		return toValue(g, rv.Interface(), depth+1)
	case reflect.Bool:
		return mkBool(rv.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return mkInt(rv.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if u := rv.Uint(); u > math.MaxInt64 {
			return mkFloat(float64(u)), nil
		}
		return mkInt(int64(rv.Uint())), nil
	case reflect.Float32, reflect.Float64:
		return mkFloat(rv.Float()), nil
	case reflect.String:
		return strValue(g, rv.String()), nil
	}
	if rv.Kind() == reflect.Struct {
		if sv, ok := rv.Interface().(sliceViewer); ok {
			if g == nil {
				return Nil, errNeedState
			}
			return sv.toSliceViewValue(g), nil
		}
		if fs := fieldsOf(t); !fs.isErr {
			return structToValue(g, rv, fs, fs.plain(g), depth)
		}
	}
	if t.Implements(tError) {
		if g == nil {
			return Nil, errNeedState
		}
		return g.errorValue(rv.Interface().(error)), nil
	}
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 && rv.Kind() == reflect.Slice {
			return strValue(g, string(rv.Bytes())), nil
		}
		n := rv.Len()
		out := newTable(n, 0)
		if g != nil {
			g.noteAlloc(tableAllocBytes(n, 0))
		}
		if fs := rowFields(g, t.Elem()); fs != nil && n > 0 && depth < maxConvDepth {
			if g != nil && g.strs == nil && n >= strReuseMin {
				x := g.ext()
				g.strs = &x.strsBuf
				defer func() {
					clear(g.strs[:])
					g.strs = nil
				}()
			}
			plain := fs.plain(g)
			out.arr = out.arr[:n]
			for i := range n {
				v, err := structToValue(g, rv.Index(i), fs, plain, depth+1)
				if err != nil {
					return Nil, fmt.Errorf("[%d]: %w", i, err)
				}
				out.arr[i] = v
			}
			return mkTable(out), nil
		}
		if et := t.Elem(); g != nil && n > 0 && et.Kind() == reflect.Pointer && et != tTable && et != tCoroutine && et != tErrorPtr && !et.Implements(tError) && g.ext().types[et] == nil {
			meta := g.typeMeta(et.Elem())
			out.arr = out.arr[:n]
			last := 0
			count := 0
			for i := range n {
				elem := rv.Index(i)
				if elem.IsNil() {
					continue
				}
				out.arr[i] = mkUD(&userdata{hdr: hdr{KUserdata}, meta: meta, data: elem.Interface()})
				last = i + 1
				count++
			}
			if count > 0 {
				g.noteAlloc(int64(count) * userdataBytes)
			}
			out.arr = out.arr[:last]
			return mkTable(out), nil
		}
		out.arr = out.arr[:n]
		last := 0
		for i := range n {
			v, err := reflectToValue(g, rv.Index(i), depth+1)
			if err != nil {
				return Nil, fmt.Errorf("[%d]: %w", i, err)
			}
			if !v.isNil() {
				out.arr[i] = v
				last = i + 1
			}
		}
		out.arr = out.arr[:last]
		return mkTable(out), nil
	case reflect.Map:
		out := newTable(0, rv.Len())
		if g != nil {
			g.noteAlloc(tableAllocBytes(0, rv.Len()))
		}
		for it := rv.MapRange(); it.Next(); {
			k, err := reflectToValue(g, it.Key(), depth+1)
			if err != nil {
				return Nil, err
			}
			v, err := reflectToValue(g, it.Value(), depth+1)
			if err != nil {
				return Nil, fmt.Errorf("[%v]: %w", it.Key(), err)
			}
			if err := out.putChecked(k, v); err != nil {
				return Nil, err
			}
		}
		return mkTable(out), nil
	}
	if g == nil {
		return Nil, errNeedState
	}
	if rv.Kind() == reflect.Func {
		if isIterSeq(t) {
			return g.wrapIterSeq(rv, t), nil
		}
		return g.wrapFunc("?", rv.Interface()), nil
	}
	u := &userdata{hdr: hdr{KUserdata}, data: rv.Interface()}
	if rv.Kind() == reflect.Pointer {
		u.meta = g.typeMeta(t.Elem())
	}
	g.noteAlloc(userdataBytes)
	return mkUD(u), nil
}

func rowFields(g *State, t reflect.Type) *fieldSet {
	if t.Kind() != reflect.Struct || t == tValue || t == tFunction || t.Implements(tSliceViewer) || g != nil && g.ext().types[t] != nil {
		return nil
	}
	if fs := fieldsOf(t); !fs.isErr {
		return fs
	}
	return nil
}

func structToValue(g *State, rv reflect.Value, fs *fieldSet, plain bool, depth int) (Value, error) {
	var buf [16]Value
	vals := buf[:]
	if len(fs.list) > len(buf) {
		vals = make([]Value, len(fs.list))
	}
	plain = plain && depth < maxConvDepth
	n := 0
	for i := range fs.list {
		f := &fs.list[i]
		var fv reflect.Value
		if len(f.index) == 1 {
			fv = rv.Field(f.index[0])
		} else {
			var err error
			if fv, err = rv.FieldByIndexErr(f.index); err != nil {
				continue
			}
		}
		if f.omitEmpty && fv.IsZero() {
			continue
		}
		op := f.op
		if !plain {
			op = opAny
		}
		var v Value
		switch op {
		case opInt:
			v = mkInt(fv.Int())
		case opString:
			v = g.newStr(fv.String())
		case opBool:
			v = mkBool(fv.Bool())
		case opFloat:
			v = mkFloat(fv.Float())
		case opDuration:
			v = mkFloat(time.Duration(fv.Int()).Seconds())
		default:
			var err error
			if v, err = reflectToValue(g, fv, depth+1); err != nil {
				return Nil, fmt.Errorf("%s: %w", f.name, err)
			}
			if v.isNil() {
				continue
			}
		}
		vals[i] = v
		n++
	}
	if n > 0 {
		if s := fs.shapeFor(g, n); s != nil {
			if g != nil {
				g.noteAlloc(int64(shapedSize(len(s.keys))))
			}
			out := newShaped(s)
			copy(out.slots(), vals)
			return mkTable(out), nil
		}
		if n == len(fs.list) {
			if g != nil {
				g.noteAlloc(tableAllocBytes(0, len(fs.nodes)))
			}
			return mkTable(fs.fill(vals)), nil
		}
	}
	if g != nil {
		g.noteAlloc(tableAllocBytes(0, n))
	}
	out := newTable(0, n)
	for i := range fs.list {
		if !vals[i].isNil() {
			out.setStr(nil, fs.list[i].key, vals[i])
		}
	}
	return mkTable(out), nil
}

func (fs *fieldSet) shapeFor(g *State, n int) *shape {
	if fs.shape == nil || shapedSize(len(fs.list)) > int(unsafe.Sizeof(Table{}))+int(nodeSize)<<bits.Len(uint(n-1)) {
		return nil
	}
	if g == nil {
		return fs.shape
	}
	x := g.ext()
	if x.lastSet == fs {
		return x.lastForm
	}
	s := x.shapes[fs]
	if s == nil {
		// Reuse the State's interned constant keys so Lua bytecode matches by pointer.
		keys := make([]*strObj, len(fs.list))
		for i := range keys {
			keys[i] = g.intern(fs.list[i].name)
		}
		s = newShape(keys)
		if x.shapes == nil {
			x.shapes = map[*fieldSet]*shape{}
		}
		x.shapes[fs] = s
	}
	x.lastSet, x.lastForm = fs, s
	return s
}

type strReuse [256]*strObj

const (
	strReuseMin = 8
	strReuseLen = 32
)

func (g *State) newStr(s string) Value {
	n := len(s)
	if g == nil || g.strs == nil || n == 0 || n > strReuseLen {
		if g != nil {
			g.noteAlloc(int64(n) + 32)
		}
		return mkStr(s)
	}
	h := (uint32(s[0])*31+uint32(s[n>>1]))*31 + uint32(s[n-1])*7 + uint32(n)
	e := &g.strs[(h^h>>8)&255]
	if *e == nil || (*e).s != s {
		*e = &strObj{hdr: hdr{KString}, s: s}
		g.noteAlloc(int64(n) + 32)
	}
	return mkStrObj(*e)
}

func (fs *fieldSet) fill(vals []Value) *Table {
	m := &fs.model
	var t *Table
	if len(fs.nodes) <= 4 {
		t = newTable(0, len(fs.nodes))
		copy(t.nodes(), fs.nodes)
	} else {
		ns := make([]node, len(fs.nodes))
		copy(ns, fs.nodes)
		t = &Table{hdr: hdr{KTable}, node: unsafe.Pointer(unsafe.SliceData(ns)), mask: m.mask}
	}
	t.free, t.marks, t.lnode = m.free, m.marks, m.lnode
	ns := t.nodes()
	for i := range fs.list {
		ns[fs.list[i].node].val = vals[i]
	}
	return t
}

type fieldOp uint8

const (
	opAny fieldOp = iota
	opInt
	opString
	opBool
	opFloat
	opDuration
)

func fieldOpOf(t reflect.Type) fieldOp {
	if t == tDuration {
		return opDuration
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return opInt
	case reflect.String:
		return opString
	case reflect.Bool:
		return opBool
	case reflect.Float32, reflect.Float64:
		return opFloat
	}
	return opAny
}

type fieldInfo struct {
	name      string
	key       *strObj
	index     []int
	offset    uintptr
	typ       reflect.Type
	direct    bool
	omitEmpty bool
	op        fieldOp
	node      int32
}

type fieldSet struct {
	list   []fieldInfo
	byName map[string]*fieldInfo
	strict bool
	isErr  bool
	direct []reflect.Type
	shape  *shape
	nodes  []node
	model  struct {
		mask, marks uint32
		free        int32
		lnode       uint8
	}
}

func (fs *fieldSet) plain(g *State) bool {
	if g == nil || len(fs.direct) == 0 {
		return true
	}
	types := g.ext().types
	if len(types) == 0 {
		return true
	}
	for _, t := range fs.direct {
		if types[t] != nil {
			return false
		}
	}
	return true
}

func (fs *fieldSet) prepare(t reflect.Type) {
	fs.isErr = t.Implements(tError)
	m := newTable(0, len(fs.list))
	for i := range fs.list {
		f := &fs.list[i]
		ft := t.FieldByIndex(f.index).Type
		f.op = fieldOpOf(ft)
		if f.op != opAny && f.op != opDuration && !slices.Contains(fs.direct, ft) {
			fs.direct = append(fs.direct, ft)
		}
		m.setStr(nil, f.key, mkBool(true))
	}
	for i := range fs.list {
		fs.list[i].node = m.findStrNode(fs.list[i].key)
	}
	keys := make([]*strObj, len(fs.list))
	for i := range keys {
		keys[i] = fs.list[i].key
	}
	fs.shape = newShape(keys)
	fs.nodes = slices.Clone(m.nodes())
	for i := range fs.nodes {
		fs.nodes[i].val = Nil
	}
	fs.model.mask, fs.model.marks, fs.model.free, fs.model.lnode = m.mask, m.marks, m.free, m.lnode
}

var fieldCache sync.Map

func fieldsOf(t reflect.Type) *fieldSet {
	if c, ok := fieldCache.Load(t); ok {
		return c.(*fieldSet)
	}
	fs := &fieldSet{byName: map[string]*fieldInfo{}}
	goNames := map[string]string{}
	for _, f := range reflect.VisibleFields(t) {
		if f.Name == "_" && len(f.Index) == 1 && f.Tag.Get("lua") == ",strict" {
			fs.strict = true
		}
		if !f.IsExported() {
			continue
		}
		tag, opt, _ := strings.Cut(f.Tag.Get("lua"), ",")
		if tag == "-" || f.Anonymous && tag == "" {
			continue
		}
		if tag == "" {
			tag = snake(f.Name)
		}
		key := &strObj{hdr: hdr{KString}, s: tag}
		key.share()
		fs.list = append(fs.list, fieldInfo{
			name:      tag,
			key:       key,
			index:     f.Index,
			offset:    f.Offset,
			typ:       f.Type,
			direct:    len(f.Index) == 1,
			omitEmpty: opt == "omitempty",
		})
		goNames[f.Name] = tag
	}
	for i := range fs.list {
		fs.byName[fs.list[i].name] = &fs.list[i]
	}
	for name, tag := range goNames {
		if fs.byName[name] == nil {
			fs.byName[name] = fs.byName[tag]
		}
	}
	fs.prepare(t)
	c, _ := fieldCache.LoadOrStore(t, fs)
	return c.(*fieldSet)
}

func snake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if unicode.IsUpper(c) && i > 0 && (!unicode.IsUpper(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) && r[i-1] != '_' {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

// As converts v to Go type T. Converting to Go func types or Function requires
// a State; use Get or State.Convert instead. Missing struct fields are left as
// is and unknown fields are ignored unless ConvertStrict/GetStrict is used.
func As[T any](v Value) (T, error) { return convertTo[T](nil, v) }

// Get converts a global variable (supporting dotted paths like "a.b.c") to T.
func Get[T any](g *State, path string) (T, error) {
	return GetIn[T](g, g.globals, path)
}

// GetIn converts path within table t to T, including the field path in errors.
func GetIn[T any](g *State, t *Table, path string) (T, error) {
	cur := mkTable(t)
	for part := range strings.SplitSeq(path, ".") {
		if !cur.isTable() {
			var zero T
			return zero, fmt.Errorf("lua: %s: cannot index a %s value with %q", path, cur.kind(), part)
		}
		cur = cur.tab().Get(part)
	}
	out, err := convertTo[T](g, cur)
	if err != nil {
		return out, fmt.Errorf("lua: %s: %w", path, err)
	}
	return out, nil
}

// Call1 invokes fn like State.Call and converts the first result to T.
func Call1[T any](g *State, fn any, args ...any) (T, error) {
	var zero T
	res, err := g.Call(fn, args...)
	if err != nil {
		return zero, err
	}
	v := Nil
	if len(res) > 0 {
		v = res[0]
	}
	out, err := convertTo[T](g, v)
	if err != nil {
		return out, fmt.Errorf("lua: result 1: %w", err)
	}
	return out, nil
}

// Eval executes src as an expression (or statements) with args as '...' and
// converts the first result to T.
func Eval[T any](g *State, src string, args ...any) (T, error) {
	f, err := g.Load("return "+src, src)
	if err != nil {
		if !errors.Is(err, ErrSyntax) {
			var zero T
			return zero, err
		}
		if f, err = g.Load(src, src); err != nil {
			var zero T
			return zero, err
		}
	}
	return Call1[T](g, f, args...)
}

// ConvertAll converts Call or Resume results sequentially into dst pointers,
// treating missing results as nil and ignoring extras.
func (g *State) ConvertAll(vals []Value, dst ...any) error {
	for i, d := range dst {
		v := Nil
		if i < len(vals) {
			v = vals[i]
		}
		if err := g.Convert(v, d); err != nil {
			return fmt.Errorf("lua: result %d: %w", i+1, err)
		}
	}
	return nil
}

// Convert converts v into the value pointed to by dst.
func (g *State) Convert(v Value, dst any) error {
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("lua: Convert needs a non-nil pointer")
	}
	return fromValue(g, v, rv.Elem(), 0)
}

func convertTo[T any](g *State, v Value) (T, error) {
	var out T
	switch p := any(&out).(type) {
	case *Value:
		*p = v
		return out, nil
	case *string:
		if v.isStr() {
			*p = v.str()
			return out, nil
		}
	case *bool:
		if k := v.kind(); k == KTrue || k == KFalse {
			*p = k == KTrue
			return out, nil
		}
	case *int64:
		if v.isInt() {
			*p = v.int()
			return out, nil
		}
	case *int:
		if x := v.int(); v.isInt() && int64(int(x)) == x {
			*p = int(x)
			return out, nil
		}
	case *float64:
		if v.isFloat() {
			*p = v.flt()
			return out, nil
		}
	case **Table:
		if v.isTable() {
			*p = v.tab()
			return out, nil
		}
	}
	err := fromValue(g, v, reflect.ValueOf(&out).Elem(), 0)
	return out, err
}

func shortName(t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Name() != "" {
		return t.Name()
	}
	return t.String()
}

func mismatch(want string, v Value) error {
	got := v.kind().String()
	if v.isNil() {
		got = "nil"
	}
	return fmt.Errorf("%s expected, got %s", want, got)
}

func fromValue(g *State, v Value, dst reflect.Value, depth int) error {
	if depth > maxConvDepth {
		return errors.New("table is nested too deeply (or contains a cycle)")
	}
	if depth == 0 && v.isTable() {
		if h := convList(g, v.tab()); h != nil {
			h.conv = 0
		}
	}
	t := dst.Type()
	switch t {
	case tValue:
		dst.Set(reflect.ValueOf(holdIn(g, v)))
		return nil
	case tTable:
		if v.isNil() {
			dst.SetZero()
			return nil
		}
		if !v.isTable() {
			return mismatch("table", v)
		}
		dst.Set(reflect.ValueOf(holdIn(g, v).tab()))
		return nil
	case tFunction:
		if g == nil {
			return errNeedState
		}
		if k := v.kind(); k != KLuaFn && k != KGoFn {
			return mismatch("function", v)
		}
		dst.Set(reflect.ValueOf(Function{g, g.hold(v)}))
		return nil
	case tDuration:
		if v.isStr() {
			d, err := time.ParseDuration(v.str())
			if err != nil {
				return err
			}
			dst.SetInt(int64(d))
			return nil
		}
		f, ok := v.Float()
		if !ok {
			return mismatch("duration (seconds or a string such as \"1.5s\")", v)
		}
		f *= float64(time.Second)
		if !(f >= math.MinInt64 && f < -math.MinInt64) {
			return fmt.Errorf("%s seconds is out of range for %s", v, t)
		}
		dst.SetInt(int64(f))
		return nil
	}
	if v.kind() == KUserdata {
		if u := v.ud(); isRefUD(u) {
			if _, err := refResolve(g, u); err != nil {
				return err
			}
		}
		if v.ud().data == nil {
			return mismatch(t.String(), v)
		}
		rv := reflect.ValueOf(v.ud().data)
		if rv.Type().AssignableTo(t) {
			dst.Set(rv)
			return nil
		}
		if rv.Kind() == reflect.Pointer && rv.Type().Elem().AssignableTo(t) {
			dst.Set(rv.Elem())
			return nil
		}
		return fmt.Errorf("%s expected, got %s", shortName(t), shortName(rv.Type()))
	}
	switch t.Kind() {
	case reflect.String:
		if v.isStr() || v.isNum() {
			dst.SetString(v.String())
			return nil
		}
		return mismatch("string", v)
	case reflect.Bool:
		if k := v.kind(); k == KTrue || k == KFalse {
			dst.SetBool(k == KTrue)
			return nil
		}
		return mismatch("boolean", v)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, ok := v.int(), v.isInt()
		if !ok {
			if n, ok = toInteger(v); !ok {
				if v.isNum() {
					return errors.New("number has no integer representation")
				}
				return mismatch("number", v)
			}
		}
		if t.Kind() >= reflect.Uint {
			if n < 0 || dst.OverflowUint(uint64(n)) {
				return fmt.Errorf("%d is out of range for %s", n, t)
			}
			dst.SetUint(uint64(n))
			return nil
		}
		if dst.OverflowInt(n) {
			return fmt.Errorf("%d is out of range for %s", n, t)
		}
		dst.SetInt(n)
		return nil
	case reflect.Float32, reflect.Float64:
		f, ok := v.Float()
		if !ok {
			n, ok2 := toNumber(v)
			if !ok2 {
				return mismatch("number", v)
			}
			f, _ = n.Float()
		}
		dst.SetFloat(f)
		return nil
	case reflect.Interface:
		if v.isNil() {
			dst.SetZero()
			return nil
		}
		if t.NumMethod() == 0 {
			x, err := toAny(g, v, depth)
			if err == nil {
				dst.Set(reflect.ValueOf(x))
			}
			return err
		}
		if t == tError && g != nil {
			dst.Set(reflect.ValueOf(error(g.newError(v))))
			return nil
		}
		return mismatch(t.String(), v)
	case reflect.Pointer:
		if v.isNil() {
			dst.SetZero()
			return nil
		}
		if v.isTable() {
			if err := convSpend(g, v.tab(), int64(t.Elem().Size())); err != nil {
				return err
			}
		}
		p := reflect.New(t.Elem())
		if err := fromValue(g, v, p.Elem(), depth+1); err != nil {
			return err
		}
		dst.Set(p)
		return nil
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice {
			if v.isNil() {
				dst.SetZero()
				return nil
			}
			if v.isStr() && t.Elem().Kind() == reflect.Uint8 {
				dst.SetBytes([]byte(v.str()))
				return nil
			}
		}
		if !v.isTable() {
			return mismatch("table", v)
		}
		n := v.tab().Len()
		out := dst
		if t.Kind() == reflect.Slice {
			if err := convSpend(g, v.tab(), 24+int64(n)*int64(t.Elem().Size())); err != nil {
				return err
			}
			out = reflect.MakeSlice(t, n, n)
		} else if n != t.Len() {
			return fmt.Errorf("%d elements expected, got %d", t.Len(), n)
		}
		for i := range n {
			if err := fromValue(g, child(g, v.tab(), v.tab().getInt(int64(i+1))), out.Index(i), depth+1); err != nil {
				return fmt.Errorf("[%d]: %w", i+1, err)
			}
		}
		if t.Kind() == reflect.Slice {
			dst.Set(out)
		}
		return nil
	case reflect.Map:
		if v.isNil() {
			dst.SetZero()
			return nil
		}
		if !v.isTable() {
			return mismatch("table", v)
		}
		group := 8 * int64(t.Key().Size()+t.Elem().Size()+1)
		if err := convSpend(g, v.tab(), 48+group); err != nil {
			return err
		}
		out, n := reflect.MakeMap(t), 0
		for k, e := range v.tab().each() {
			if n++; n&7 == 0 {
				if err := convSpend(g, v.tab(), group); err != nil {
					return err
				}
			}
			kv, ev := reflect.New(t.Key()).Elem(), reflect.New(t.Elem()).Elem()
			if err := fromValue(g, child(g, v.tab(), k), kv, depth+1); err != nil {
				return fmt.Errorf("key %s: %w", k, err)
			}
			if !kv.Comparable() {
				return errMapKey(k, kv)
			}
			if err := fromValue(g, child(g, v.tab(), e), ev, depth+1); err != nil {
				return fmt.Errorf("[%s]: %w", k, err)
			}
			out.SetMapIndex(kv, ev)
		}
		dst.Set(out)
		return nil
	case reflect.Struct:
		if !v.isTable() {
			if t.Name() != "" {
				return mismatch(t.Name()+" or table", v)
			}
			return mismatch("table", v)
		}
		fs := fieldsOf(t)
		if fs.strict {
			if err := fs.unknown(v.tab()); err != nil {
				return err
			}
		}
		for i := range fs.list {
			f := &fs.list[i]
			e := v.tab().getStr(f.key)
			if e.isNil() {
				continue
			}
			fv, err := dst.FieldByIndexErr(f.index)
			if err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
			if err := fromValue(g, child(g, v.tab(), e), fv, depth+1); err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
		}
		return nil
	case reflect.Func:
		if v.isNil() {
			dst.SetZero()
			return nil
		}
		if k := v.kind(); k != KLuaFn && k != KGoFn {
			return mismatch("function", v)
		}
		if g == nil {
			return errNeedState
		}
		dst.Set(makeGoFunc(g, v, t))
		return nil
	}
	return mismatch(t.String(), v)
}

func errMapKey(k Value, kv reflect.Value) error {
	if kv.Kind() == reflect.Interface {
		kv = kv.Elem()
	}
	return fmt.Errorf("key %s: a %s cannot be a Go map key", k, kv.Type())
}

const maxConvBytes = 4 << 30

func convList(g *State, t *Table) *holdList {
	if g == nil {
		owners.mu.RLock()
		defer owners.mu.RUnlock()
		return owners.m[t.owner()].Value()
	}
	c := &g.ext().gc
	if c.given == nil {
		c.given = &holdList{mem: g.limits.memory}
	}
	return c.given
}

func convSpend(g *State, t *Table, n int64) error {
	h := convList(g, t)
	if h == nil {
		return nil
	}
	h.conv += n
	if h.mem > 0 && h.conv > h.mem {
		return ErrMemoryLimit
	}
	if h.conv > maxConvBytes {
		return errors.New("table is too large to convert (the same table may be used many times)")
	}
	return nil
}

func toAny(g *State, v Value, depth int) (any, error) {
	switch v.kind() {
	case KNil:
		return nil, nil
	case KTrue, KFalse:
		return v.Truthy(), nil
	case KInt:
		return v.int(), nil
	case KFloat:
		return v.flt(), nil
	case KString:
		return v.str(), nil
	case KTable:
		isList := func(n int) bool {
			for k := range v.tab().each() {
				if i, ok := k.Int(); !ok || i < 1 || i > int64(n) {
					return false
				}
			}
			return true
		}
		if n := v.tab().Len(); n > 0 && isList(n) {
			var l []any
			err := fromValue(g, v, reflect.ValueOf(&l).Elem(), depth+1)
			return l, err
		}
		for k := range v.tab().each() {
			if !k.isStr() {
				var m map[any]any
				err := fromValue(g, v, reflect.ValueOf(&m).Elem(), depth+1)
				return m, err
			}
		}
		m := map[string]any{}
		err := fromValue(g, v, reflect.ValueOf(&m).Elem(), depth+1)
		return m, err
	}
	return holdIn(g, v), nil
}

func makeGoFunc(g *State, v Value, t reflect.Type) reflect.Value {
	holdIn(g, v)
	return reflect.MakeFunc(t, func(in []reflect.Value) []reflect.Value {
		out := make([]reflect.Value, t.NumOut())
		for i := range out {
			out[i] = reflect.New(t.Out(i)).Elem()
		}
		nres := len(out)
		hasErr := nres > 0 && t.Out(nres-1) == tError
		if hasErr {
			nres--
		}
		err := func() error {
			var args []any
			for i, a := range in {
				if t.IsVariadic() && i == len(in)-1 {
					for j := range a.Len() {
						args = append(args, a.Index(j).Interface())
					}
				} else {
					args = append(args, a.Interface())
				}
			}
			res, err := g.Call(v, args...)
			if err != nil {
				return err
			}
			for i := range nres {
				r := Nil
				if i < len(res) {
					r = res[i]
				}
				if err := fromValue(g, r, out[i], 0); err != nil {
					return fmt.Errorf("result %d: %w", i+1, err)
				}
			}
			return nil
		}()
		if err != nil {
			if !hasErr {
				var le *Error
				if !errors.As(err, &le) {
					le = g.newError(g.errorValue(err))
				}
				panic(le)
			}
			out[nres].Set(reflect.ValueOf(&err).Elem())
		}
		return out
	})
}

// NewFunction wraps a Go function as a named Lua Function.
func (g *State) NewFunction(name string, fn any) (Function, error) {
	rv := reflect.ValueOf(fn)
	if !rv.IsValid() || rv.Kind() != reflect.Func || rv.IsNil() {
		return Function{}, fmt.Errorf("lua: function expected, got %T", fn)
	}
	return Function{g, g.hold(g.wrapFunc(name, fn))}, nil
}

// checkedFn rejects mismatched return counts because negative counts are reserved sentinels.
func checkedFn(x GoFn) GoFn {
	return func(L *Thread) int {
		n := x(L)
		if f := &L.frames[len(L.frames)-1]; uint(n) > uint(f.top-f.base) {
			L.errorf("Go function returned %d as its number of results, but pushed fewer", n)
		}
		return n
	}
}

func (g *State) wrapFunc(name string, fn any) Value {
	var f GoFn
	switch x := fn.(type) {
	case GoFn:
		f = checkedFn(x)
	case func(*Thread) int:
		f = checkedFn(x)
	case func():
		f = func(L *Thread) int { x(); return 0 }
	case func() error:
		f = func(L *Thread) int {
			if err := x(); err != nil {
				L.throwGo(err)
			}
			return 0
		}
	case func(string):
		f = func(L *Thread) int { x(L.checkStr(1)); return 0 }
	case func(string) string:
		f = func(L *Thread) int { L.pushStr(x(L.checkStr(1))); return 1 }
	case func(string) bool:
		f = func(L *Thread) int { L.pushBool(x(L.checkStr(1))); return 1 }
	case func(string, string) bool:
		f = func(L *Thread) int { L.pushBool(x(L.checkStr(1), L.checkStr(2))); return 1 }
	case func(string) (string, error):
		f = func(L *Thread) int {
			s, err := x(L.checkStr(1))
			if err != nil {
				L.throwGo(err)
			}
			L.pushStr(s)
			return 1
		}
	case func(int) int:
		f = func(L *Thread) int { L.pushInt(int64(x(L.checkGoInt(1)))); return 1 }
	case func(int64) int64:
		f = func(L *Thread) int { L.pushInt(x(L.checkInt(1))); return 1 }
	case func(int, int) int:
		f = func(L *Thread) int { L.pushInt(int64(x(L.checkGoInt(1), L.checkGoInt(2)))); return 1 }
	case func(int64, int64) int64:
		f = func(L *Thread) int { L.pushInt(x(L.checkInt(1), L.checkInt(2))); return 1 }
	case func(float64) float64:
		f = func(L *Thread) int { L.pushFloat(x(L.checkNum(1))); return 1 }
	case func(float64, float64) float64:
		f = func(L *Thread) int { L.pushFloat(x(L.checkNum(1), L.checkNum(2))); return 1 }
	case func(*Table):
		f = func(L *Thread) int { x(g.hold(mkTable(L.checkTable(1))).tab()); return 0 }
	case func(Value) Value:
		f = func(L *Thread) int { L.push(x(g.hold(L.arg(1)))); return 1 }
	default:
		f = g.reflectFn(reflect.ValueOf(fn), false)
	}
	return mkGoFn(name, f)
}

func (g *State) reflectFn(fv reflect.Value, method bool) GoFn {
	t := fv.Type()
	nin, nout := t.NumIn(), t.NumOut()
	hasErr := nout > 0 && t.Out(nout-1) == tError
	variadic := t.IsVariadic()
	fixed := nin
	var varElem reflect.Type
	if variadic {
		fixed--
		varElem = t.In(nin - 1).Elem()
	}
	inTypes := make([]reflect.Type, fixed)
	for i := range fixed {
		inTypes[i] = t.In(i)
	}
	ptrRecv := method && fixed > 0 && inTypes[0].Kind() == reflect.Pointer
	return func(L *Thread) int {
		x := g.ext()
		base := len(x.rvBuf)
		extra := 0
		if variadic {
			if n := L.nargs(); n > fixed {
				extra = n - fixed
			}
		}
		need := base + fixed + extra
		if cap(x.rvBuf) < need {
			buf := make([]reflect.Value, base+fixed, max(need, 2*cap(x.rvBuf), 8))
			copy(buf, x.rvBuf)
			x.rvBuf = buf
		} else {
			x.rvBuf = x.rvBuf[:base+fixed]
		}
		in := x.rvBuf[base : base+fixed]
		defer func() {
			clear(x.rvBuf[base:])
			if base == 0 && cap(x.rvBuf) > 128 {
				x.rvBuf = nil
			} else {
				x.rvBuf = x.rvBuf[:base]
			}
		}()
		ai := 1
		get := func(pt reflect.Type) reflect.Value {
			p := reflect.New(pt).Elem()
			if err := fromValue(g, L.arg(ai), p, 0); err != nil {
				L.argError(ai, err.Error())
			}
			ai++
			return p
		}
		var usedCtx context.Context
		for i, pt := range inTypes {
			if i == 0 && ptrRecv {
				if u := L.arg(1); u.kind() == KUserdata && !isRefUD(u.ud()) {
					if rv := reflect.ValueOf(u.ud().data); rv.IsValid() && rv.Type() == pt {
						if rv.IsNil() {
							L.typeError(1, pt.Elem().Name())
						}
						in[0] = rv
						ai = 2
						continue
					}
				}
			}
			switch pt {
			case tState:
				if method && i == 0 {
					in[i] = get(pt)
				} else {
					in[i] = reflect.ValueOf(g)
				}
			case tThread:
				in[i] = reflect.ValueOf(L)
			case tContext:
				ctx := L.Context()
				usedCtx = ctx
				in[i] = reflect.ValueOf(&ctx).Elem()
			default:
				in[i] = get(pt)
			}
			if method && i == 0 && in[0].Kind() == reflect.Pointer && in[0].IsNil() {
				L.typeError(1, pt.Elem().Name())
			}
		}
		if variadic {
			for ai <= L.nargs() {
				x.rvBuf = append(x.rvBuf, get(varElem))
			}
			in = x.rvBuf[base:]
		}
		out := fv.Call(in)
		if hasErr {
			if e := out[nout-1]; !e.IsNil() {
				if usedCtx != nil && context.Cause(usedCtx) == errInterrupted {
					if m := x.intr.Load(); m != nil {
						x.taken(m)
					}
				}
				L.throwGo(e.Interface().(error))
			}
			out = out[:nout-1]
		}
		for _, o := range out {
			v, err := reflectToValue(g, o, 0)
			if err != nil {
				L.throwGo(err)
			}
			L.push(v)
		}
		return len(out)
	}
}

// Methods maps method or metamethod names (e.g. "__add") to functions for RegisterType.
type Methods map[string]any

// RegisterType registers T so both T and *T are exposed as userdata with their
// exported fields and methods accessible by Go name or snake_case. Values are
// copied and pointers are shared; registered field structs remain addressable.
func RegisterType[T any](g *State, methods ...Methods) error {
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Interface {
		return fmt.Errorf("lua: RegisterType needs a value type, got %s", t)
	}
	m := g.typeMeta(t)
	g.ext().setType(t, m)
	pt := reflect.PointerTo(t)
	for _, ms := range methods {
		for name, fn := range ms {
			rv := reflect.ValueOf(fn)
			if !rv.IsValid() || rv.Kind() != reflect.Func || rv.IsNil() {
				return fmt.Errorf("lua: method %s of %s is a %T, not a function", name, t, fn)
			}
			dst := m
			var fv Value
			if !strings.HasPrefix(name, "__") {
				dst = m.Get(metaMethodsKey).tab()
				if ft := rv.Type(); ft.NumIn() > 0 && ft.In(0) == pt {
					fv = mkGoFn(name, g.reflectFn(rv, true))
				} else {
					fv = g.wrapFunc(name, fn)
				}
			} else {
				fv = g.wrapFunc(name, fn)
			}
			if err := dst.putChecked(mkStr(name), fv); err != nil {
				return err
			}
		}
	}
	return nil
}

const metaMethodsKey = "__methods"

func (g *State) typeMeta(t reflect.Type) *Table {
	x := g.ext()
	pt := reflect.PointerTo(t)
	if m := x.types[pt]; m != nil {
		return m
	}
	m, methods := newTable(0, 8), newTable(0, pt.NumMethod())
	x.setType(pt, m)
	put := func(k string, v Value) { _ = m.putChecked(mkStr(k), v) }
	for i := range pt.NumMethod() {
		mt := pt.Method(i)
		f := mkGoFn(mt.Name, g.reflectFn(mt.Func, true))
		_ = methods.putChecked(mkStr(mt.Name), f)
		_ = methods.putChecked(mkStr(snake(mt.Name)), f)
	}
	var fs *fieldSet
	if t.Kind() == reflect.Struct {
		fs = fieldsOf(t)
	}
	name := t.Name()
	if name == "" {
		name = t.String()
	}
	field := func(L *Thread, k Value) (reflect.Value, bool) {
		if fs == nil || !k.isStr() {
			return reflect.Value{}, false
		}
		f := fs.byName[k.str()]
		if f == nil {
			return reflect.Value{}, false
		}
		d, _ := L.arg(1).UserData()
		rv := reflect.ValueOf(d)
		if !rv.IsValid() || rv.Type() != pt {
			L.errorf("%s expected, got %s", name, L.arg(1).Type())
		}
		fv, err := rv.Elem().FieldByIndexErr(f.index)
		if err != nil {
			L.throwGo(err)
		}
		return fv, true
	}
	var ptWord unsafe.Pointer
	if fs != nil {
		sample := reflect.New(t).Interface()
		ptWord = (*[2]unsafe.Pointer)(unsafe.Pointer(&sample))[0]
	}
	put("__name", mkStr(name))
	put("__metatable", mkBool(false))
	put(metaMethodsKey, mkTable(methods))
	put("__index", mkGoFn("__index", func(L *Thread) int {
		k := L.arg(2)
		if fs != nil && k.isStr() {
			if f := fs.byName[k.str()]; f != nil {
				if f.direct {
					if a1 := L.arg(1); a1.kind() == KUserdata {
						d := a1.ud().data
						ew := (*[2]unsafe.Pointer)(unsafe.Pointer(&d))
						if ew[0] == ptWord && ew[1] != nil {
							if v, ok := readDirectField(g, x, ew[1], f); ok {
								L.push(v)
								return 1
							}
						}
					}
				}
				fv, _ := field(L, k)
				if fv.Kind() == reflect.Struct && x.types[fv.Type()] != nil {
					fv = fv.Addr() // keep registered struct fields addressable so mutations persist
				}
				v, err := reflectToValue(g, fv, 0)
				if err != nil {
					L.throwGo(err)
				}
				L.push(v)
				return 1
			}
		}
		if k.isNil() {
			L.push(Nil)
			return 1
		}
		L.push(methods.get(k))
		return 1
	}))
	put("__newindex", mkGoFn("__newindex", func(L *Thread) int {
		k := L.arg(2)
		fv, ok := field(L, k)
		if !ok {
			L.errorf("%s has no field '%s'", name, k.String())
		}
		if err := fromValue(g, L.arg(3), fv, 0); err != nil {
			L.errorf("%s.%s: %s", name, k.String(), err.Error())
		}
		return 0
	}))
	put("__eq", mkGoFn("__eq", func(L *Thread) int {
		a, _ := L.arg(1).UserData()
		b, _ := L.arg(2).UserData()
		pa, pb := reflect.ValueOf(a), reflect.ValueOf(b)
		L.pushBool(pa.Kind() == reflect.Pointer && pb.Kind() == reflect.Pointer && a == b)
		return 1
	}))
	if pt.Implements(reflect.TypeFor[fmt.Stringer]()) {
		put("__tostring", mkGoFn("__tostring", func(L *Thread) int {
			d, _ := L.arg(1).UserData()
			s, ok := d.(fmt.Stringer)
			if !ok {
				L.errorf("%s expected", name)
			}
			L.pushStr(s.String())
			return 1
		}))
	}
	return m
}
