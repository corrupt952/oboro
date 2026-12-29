package oboro

import (
	"errors"
	"fmt"
	"reflect"
)

var errDeadRef = errors.New("reference used after its scope ended")

// ToRef returns a userdata referencing a struct, slice, array, or map without
// copying it. p must be a non-nil pointer or map. Mutations from Lua write
// through to the Go value (including nested fields). Nested refs address a
// slot rather than an element identity; mutations to a struct value inside a
// map are written back, though pointer-receiver methods and Go functions need
// map[K]*T to persist changes.
func (g *State) ToRef(p any) (Value, error) {
	u, err := g.newRoot(p)
	if err != nil {
		return Nil, err
	}
	return g.hold(mkUD(u)), nil
}

// SetRef stores a reference created by ToRef in the global variable name.
func (g *State) SetRef(name string, p any) error {
	v, err := g.ToRef(p)
	if err != nil {
		return err
	}
	return g.Set(name, v)
}

func (g *State) newRoot(p any) (*userdata, error) {
	rv := reflect.ValueOf(p)
	if rv.Kind() == reflect.Map && !rv.IsNil() {
		q := reflect.New(rv.Type())
		q.Elem().Set(rv)
		rv = q
	}
	if rv.Kind() != reflect.Pointer || rv.IsNil() || !refKind(rv.Type().Elem()) {
		return nil, fmt.Errorf("lua: ToRef needs a non-nil map or a pointer to a struct, slice, array or map, got %T", p)
	}
	return g.newRef(rv, Nil, Nil), nil
}

func (g *State) newRef(p reflect.Value, parent, key Value) *userdata {
	g.noteAlloc(userdataBytes + 2*int64(valueSize))
	return newUserdataUV(g.refMeta(p.Type().Elem()), p.Interface(), parent, key)
}

func refKind(t reflect.Type) bool {
	switch t {
	case tValue, tFunction, reflect.TypeFor[Table]():
		return false
	}
	switch t.Kind() {
	case reflect.Slice:
		return t.Elem().Kind() != reflect.Uint8
	case reflect.Struct, reflect.Array, reflect.Map:
		return true
	}
	return false
}

func isRefUD(u *userdata) bool { return u.nuv == 2 }

type refExactKey struct {
	k Value
	g reflect.Value
}

func refKeyDisp(k Value) Value {
	if k.kind() == KUserdata {
		if rk, ok := k.ud().data.(refExactKey); ok {
			return rk.k
		}
	}
	return k
}

// refResolve walks from the root because slice growth or map mutation can move
// elements, and clearing root data invalidates all derived references.
func refResolve(g *State, u *userdata) (reflect.Value, error) {
	path := make([]*userdata, 0, 16)
	for {
		if u.data == nil {
			return reflect.Value{}, errDeadRef
		}
		parent := u.uvs()[0]
		if parent.kind() != KUserdata {
			break
		}
		path = append(path, u)
		u = parent.ud()
	}
	p := reflect.ValueOf(u.data)
	for i := len(path) - 1; i >= 0; i-- {
		child := path[i]
		key := child.uvs()[1]
		old := reflect.TypeOf(child.data)
		if slot, ok := refSlot(g, p.Elem(), key); ok {
			if next := refPointer(slot); next.IsValid() && next.Type() == old {
				child.data = next.Interface()
				p = next
				continue
			}
		}
		return p, fmt.Errorf("[%s] is no longer a %s", refKeyDisp(key), shortName(old))
	}
	return p, nil
}

func refSlot(g *State, c reflect.Value, k Value) (reflect.Value, bool) {
	switch c.Kind() {
	case reflect.Struct:
		if !k.isStr() {
			return c, false
		}
		f := fieldsOf(c.Type()).byName[k.str()]
		if f == nil {
			return c, false
		}
		fv, err := c.FieldByIndexErr(f.index)
		return fv, err == nil
	case reflect.Slice, reflect.Array:
		i, ok := k.Int()
		if !ok || i < 1 || i > int64(c.Len()) {
			return c, false
		}
		return c.Index(int(i - 1)), true
	default:
		if k.isNil() {
			return c, false
		}
		return mapKeyLookup(g, c, k)
	}
}

func mapKeyLookup(g *State, c reflect.Value, k Value) (reflect.Value, bool) {
	if k.kind() == KUserdata {
		if rk, ok := k.ud().data.(refExactKey); ok {
			e := c.MapIndex(rk.g)
			return e, e.IsValid()
		}
		g.refCursor = nil
	}
	key := reflect.New(c.Type().Key()).Elem()
	if err := fromValue(g, k, key, 0); err != nil {
		g.refCursor = nil
		return reflect.Value{}, false
	}
	if !key.Comparable() {
		return reflect.Value{}, false
	}
	e := c.MapIndex(key)
	if e.IsValid() || c.Len() == 0 || !k.isNum() || c.Type().Key().Kind() != reflect.Interface {
		return e, e.IsValid()
	}
	for _, t := range numTypes {
		if x, ok := sameNum(k, t); ok {
			if v := c.MapIndex(x); v.IsValid() {
				return v, true
			}
		}
	}
	return reflect.Value{}, false
}

func mapKey(g *State, c reflect.Value, k Value) (key, e reflect.Value, err error) {
	if k.kind() == KUserdata {
		if rk, ok := k.ud().data.(refExactKey); ok {
			return rk.g, c.MapIndex(rk.g), nil
		}
	}
	key = reflect.New(c.Type().Key()).Elem()
	if err := fromValue(g, k, key, 0); err != nil {
		return key, e, fmt.Errorf("key %s: %w", k, err)
	}
	if !key.Comparable() {
		return key, e, errMapKey(k, key)
	}
	e = c.MapIndex(key)
	if e.IsValid() || c.Len() == 0 || !k.isNum() || c.Type().Key().Kind() != reflect.Interface {
		return key, e, nil
	}
	for _, t := range numTypes {
		if x, ok := sameNum(k, t); ok {
			if v := c.MapIndex(x); v.IsValid() {
				return x, v, nil
			}
		}
	}
	return key, e, nil
}

var numTypes = [...]reflect.Type{
	reflect.TypeFor[int](), reflect.TypeFor[int64](), reflect.TypeFor[int32](), reflect.TypeFor[int16](), reflect.TypeFor[int8](),
	reflect.TypeFor[uint](), reflect.TypeFor[uint64](), reflect.TypeFor[uint32](), reflect.TypeFor[uint16](), reflect.TypeFor[uint8](),
	reflect.TypeFor[uintptr](), reflect.TypeFor[float64](), reflect.TypeFor[float32](),
}

func sameNum(k Value, t reflect.Type) (reflect.Value, bool) {
	x := reflect.New(t).Elem()
	n, isInt := k.Int()
	switch {
	case x.CanFloat():
		f, _ := k.Float()
		if isInt && (int64(f) != n || f >= 1<<63) || x.OverflowFloat(f) {
			return x, false
		}
		x.SetFloat(f)
		return x, x.Float() == f
	case x.CanInt():
		if !isInt || x.OverflowInt(n) {
			return x, false
		}
		x.SetInt(n)
	case isInt:
		if n < 0 || x.OverflowUint(uint64(n)) {
			return x, false
		}
		x.SetUint(uint64(n))
	default:
		f, _ := k.Float()
		if !(f >= 1<<63 && f < 1<<64) || x.OverflowUint(uint64(f)) {
			return x, false
		}
		x.SetUint(uint64(f))
	}
	return x, true
}

func refPointer(slot reflect.Value) reflect.Value {
	if slot.Kind() == reflect.Interface {
		slot = slot.Elem()
	}
	if !slot.IsValid() {
		return slot
	}
	if slot.Kind() == reflect.Pointer {
		if slot.IsNil() || !refKind(slot.Type().Elem()) {
			return reflect.Value{}
		}
		return slot
	}
	if !refKind(slot.Type()) || slot.Kind() == reflect.Map && slot.IsNil() && !slot.CanAddr() {
		return reflect.Value{}
	}
	if slot.CanAddr() {
		return slot.Addr()
	}
	p := reflect.New(slot.Type())
	p.Elem().Set(slot)
	return p
}

func refCommit(g *State, u *userdata) error {
	for {
		uv := u.uvs()
		if uv[0].kind() != KUserdata {
			return nil
		}
		parent, k := uv[0].ud(), uv[1]
		c := reflect.ValueOf(parent.data).Elem()
		slot, ok := refSlot(g, c, k)
		if !ok || slot.Kind() == reflect.Pointer || slot.Kind() == reflect.Interface && slot.Elem().Kind() == reflect.Pointer {
			return nil
		}
		if c.Kind() == reflect.Map {
			key, _, err := mapKey(g, c, k)
			if err != nil {
				return err
			}
			c.SetMapIndex(key, reflect.ValueOf(u.data).Elem())
		} else if slot.Kind() == reflect.Interface {
			slot.Set(reflect.ValueOf(u.data).Elem())
		}
		u = parent
	}
}

func refAssign(g *State, u *userdata, c reflect.Value, k, v Value) error {
	var et reflect.Type
	switch c.Kind() {
	case reflect.Struct:
		slot, ok := refSlot(g, c, k)
		if !ok {
			return fmt.Errorf("%s has no field '%s'", shortName(c.Type()), k)
		}
		et = slot.Type()
	default:
		et = c.Type().Elem()
	}
	e := reflect.New(et).Elem()
	pop := false
	if v.isNil() {
		n, ok := k.Int()
		pop = c.Kind() == reflect.Map || c.Kind() == reflect.Slice && ok && n == int64(c.Len()) && n > 0
	}
	if !pop {
		if err := fromValue(g, v, e, 0); err != nil {
			return fmt.Errorf("[%s]: %w", k, err)
		}
	}
	switch c.Kind() {
	case reflect.Map:
		key, _, err := mapKey(g, c, k)
		if err != nil {
			return err
		}
		if pop {
			c.SetMapIndex(key, reflect.Value{})
			break
		}
		if c.IsNil() {
			c.Set(reflect.MakeMap(c.Type()))
		}
		c.SetMapIndex(key, e)
	case reflect.Slice:
		n, ok := k.Int()
		switch {
		case pop:
			c.Index(int(n - 1)).SetZero()
			c.SetLen(int(n - 1))
		case ok && n == int64(c.Len())+1:
			c.Set(reflect.Append(c, e))
		default:
			slot, ok := refSlot(g, c, k)
			if !ok {
				return fmt.Errorf("index %s is out of range (length %d)", k, c.Len())
			}
			slot.Set(e)
		}
	default:
		slot, ok := refSlot(g, c, k)
		if !ok {
			return fmt.Errorf("index %s is out of range (length %d)", k, c.Len())
		}
		slot.Set(e)
	}
	return refCommit(g, u)
}

func (g *State) refMeta(t reflect.Type) *Table {
	x := g.ext()
	if m := x.refs[t]; m != nil {
		return m
	}
	base := g.typeMeta(t)
	methods := base.Get(metaMethodsKey).tab()
	m := newTable(0, 12)
	for k, v := range base.each() {
		_ = m.putChecked(k, v)
	}
	if x.refs == nil {
		x.refs = map[reflect.Type]*Table{}
	}
	x.refs[t] = m
	at := func(L *Thread, i int) (*userdata, reflect.Value) {
		v := L.arg(i)
		if v.kind() != KUserdata || !isRefUD(v.ud()) {
			L.errorf("%s expected, got %s", shortName(t), L.objTypeName(v))
		}
		if u := v.ud(); L.g.refCursor == u && u.data != nil {
			if c := reflect.ValueOf(u.data).Elem(); c.Type() == t {
				return u, c
			}
		}
		p, err := refResolve(g, v.ud())
		if err != nil {
			L.errorf("%s", err.Error())
		}
		if p.Type().Elem() != t {
			L.errorf("%s expected, got %s", shortName(t), shortName(p.Type()))
		}
		return v.ud(), p.Elem()
	}
	read := func(L *Thread, u *userdata, slot reflect.Value, k Value) Value {
		if p := refPointer(slot); p.IsValid() {
			child := g.newRef(p, mkUD(u), k)
			L.g.refCursor = child
			return mkUD(child)
		}
		switch slot.Kind() {
		case reflect.Bool, reflect.String, reflect.Float32, reflect.Float64,
			reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			if u.uvs()[0].kind() == KUserdata {
				L.g.refCursor = u
			}
		default:
			L.g.refCursor = nil
		}
		v, err := reflectToValue(g, slot, 0)
		if err != nil {
			L.throwGo(err)
		}
		return v
	}
	get := func(L *Thread, u *userdata, c reflect.Value, k Value) Value {
		slot, ok := refSlot(g, c, k)
		if !ok {
			if c.Kind() == reflect.Map || k.isNil() {
				return Nil
			}
			return methods.get(k)
		}
		return read(L, u, slot, k)
	}
	put := func(name string, f GoFn) *goFunc {
		v := mkGoFn(name, f)
		_ = m.putChecked(mkStr(name), v)
		return v.gfn()
	}
	put("__index", func(L *Thread) int {
		u, c := at(L, 1)
		L.push(get(L, u, c, L.arg(2)))
		return 1
	}).refIdx = true
	put("__newindex", func(L *Thread) int {
		u, c := at(L, 1)
		if err := refAssign(g, u, c, L.arg(2), L.arg(3)); err != nil {
			L.errorf("%s", err.Error())
		}
		return 0
	})
	put("__eq", func(L *Thread) int {
		a, ok1 := L.arg(1).UserData()
		b, ok2 := L.arg(2).UserData()
		pb := reflect.ValueOf(b)
		L.pushBool(ok1 && ok2 && pb.Kind() == reflect.Pointer && a == b)
		return 1
	})
	put("__pairs", func(L *Thread) int {
		u, c := at(L, 1)
		if k := c.Kind(); k == reflect.Slice || k == reflect.Array {
			L.push(mkGoFn("next", func(L *Thread) int {
				_, c := at(L, 1)
				n := c.Len()
				idx := 0
				if !L.arg(2).isNil() {
					k := L.checkInt(2)
					if k < 0 || k > int64(n) {
						L.errorf("invalid key to 'next'")
					}
					idx = int(k)
				}
				for steps := 0; idx < n; steps++ {
					if steps&63 == 63 {
						L.work(1)
					}
					idx++
					kv := mkInt(int64(idx))
					v := get(L, u, c, kv)
					if !v.isNil() {
						L.push(kv)
						L.push(v)
						return 2
					}
				}
				L.push(Nil)
				return 1
			}))
			L.push(mkUD(u))
			return 2
		}
		var keys []Value
		var goKeys []reflect.Value // map only: preserves distinct Go keys that compare equal in Lua
		switch c.Kind() {
		case reflect.Struct:
			for _, f := range fieldsOf(t).list {
				keys = append(keys, mkStrObj(f.key))
			}
		case reflect.Map:
			goKeys = c.MapKeys()
			for _, k := range goKeys {
				v, err := reflectToValue(g, k, 0)
				if err != nil {
					L.throwGo(err)
				}
				keys = append(keys, v)
			}
		}
		L.push(mkGoFn("next", func(L *Thread) int {
			_, c := at(L, 1)
			for steps := 0; len(keys) > 0; steps++ {
				if steps&63 == 63 {
					L.work(1)
				}
				k := keys[0]
				keys = keys[1:]
				var v Value
				if goKeys == nil {
					v = get(L, u, c, k)
				} else {
					gk := goKeys[0]
					goKeys = goKeys[1:]
					if e := c.MapIndex(gk); e.IsValid() {
						rk := mkUD(&userdata{hdr: hdr{KUserdata}, data: refExactKey{k: k, g: gk}})
						v = read(L, u, e, rk)
					}
				}
				if !v.isNil() {
					L.push(k)
					L.push(v)
					return 2
				}
			}
			L.push(Nil)
			return 1
		}))
		L.push(mkUD(u))
		return 2
	})
	if t.Kind() != reflect.Struct {
		put("__len", func(L *Thread) int {
			_, c := at(L, 1)
			L.pushInt(int64(c.Len()))
			return 1
		})
	}
	return m
}

// Scope creates references and functions valid only during State.Scope.
type Scope struct {
	g    *State
	refs []*userdata
	fns  []*goFunc
	done bool
}

// Scope calls fn and invalidates all references (including derived nested refs)
// and functions created through s when fn returns or panics. Subsequent Lua
// accesses raise "used after its scope ended". Pointers retained by Go code or
// method return values are not tracked.
func (g *State) Scope(fn func(s *Scope) error) error {
	s := &Scope{g: g}
	defer s.end()
	return fn(s)
}

func (s *Scope) end() {
	s.done = true
	for _, u := range s.refs {
		u.data = nil
	}
	for _, f := range s.fns {
		f.fn, f.fast = deadFn, nil
	}
	s.refs, s.fns = nil, nil
}

func deadFn(L *Thread) int {
	L.errorf("function used after its scope ended")
	return 0
}

var errScopeDone = errors.New("lua: the scope has already ended")

// ToRef creates a scoped reference with the same rules as State.ToRef.
func (s *Scope) ToRef(p any) (Value, error) {
	if s.done {
		return Nil, errScopeDone
	}
	u, err := s.g.newRoot(p)
	if err != nil {
		return Nil, err
	}
	s.refs = append(s.refs, u)
	return s.g.hold(mkUD(u)), nil
}

// NewFunction creates a scoped function with the same rules as State.NewFunction.
func (s *Scope) NewFunction(name string, fn any) (Function, error) {
	if s.done {
		return Function{}, errScopeDone
	}
	f, err := s.g.NewFunction(name, fn)
	if err == nil {
		s.fns = append(s.fns, f.v.gfn())
	}
	return f, err
}

// Set binds name globally to a scoped function (if v is a func) or a scoped
// reference. The global entry persists after Scope ends and errors on use.
func (s *Scope) Set(name string, v any) error {
	var (
		out any
		err error
	)
	if rv := reflect.ValueOf(v); rv.IsValid() && rv.Kind() == reflect.Func {
		out, err = s.NewFunction(name, v)
	} else {
		out, err = s.ToRef(v)
	}
	if err != nil {
		return err
	}
	return s.g.Set(name, out)
}
