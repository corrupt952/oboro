package oboro

import (
	"iter"
	"reflect"
	"strings"
)

// SliceView exposes a Go slice to Lua as a read-only lazy view without eagerly
// copying elements into a Lua table. Elements are converted on demand when
// indexed or iterated with ipairs/pairs.
type SliceView[T any] struct {
	s []T
}

// ViewSlice wraps s in a read-only lazy SliceView for passing to Lua.
func ViewSlice[T any](s []T) SliceView[T] { return SliceView[T]{s: s} }

// Len returns the number of elements in the underlying slice.
func (v SliceView[T]) Len() int { return len(v.s) }

type sliceViewer interface {
	toSliceViewValue(g *State) Value
}

type viewOps interface {
	viewLen() int
	viewAt(g *State, i int) (Value, error)
}

type sliceViewObj[T any] struct {
	s     []T
	meta  *Table
	fs    *fieldSet
	plain bool
	kind  uint8
}

func (v SliceView[T]) toSliceViewValue(g *State) Value {
	obj := &sliceViewObj[T]{s: v.s}
	var zero T
	et := reflect.TypeOf(&zero).Elem()
	switch {
	case et.Kind() == reflect.Pointer && et != tTable && et != tCoroutine && et != tErrorPtr && !et.Implements(tError) && g.ext().types[et] == nil:
		obj.kind = 1
		obj.meta = g.typeMeta(et.Elem())
	case et.Kind() == reflect.Struct:
		if fs := rowFields(g, et); fs != nil {
			obj.kind = 2
			obj.fs = fs
			obj.plain = fs.plain(g)
		}
	}
	g.noteAlloc(userdataBytes)
	return mkUD(&userdata{hdr: hdr{KUserdata}, meta: g.sliceViewMeta(), data: obj})
}

func (o *sliceViewObj[T]) viewLen() int { return len(o.s) }

func (o *sliceViewObj[T]) viewAt(g *State, i int) (Value, error) {
	if i < 0 || i >= len(o.s) {
		return Nil, nil
	}
	elem := o.s[i]
	switch o.kind {
	case 1:
		rv := reflect.ValueOf(elem)
		if !rv.IsValid() || rv.IsNil() {
			return Nil, nil
		}
		g.noteAlloc(userdataBytes)
		return mkUD(&userdata{hdr: hdr{KUserdata}, meta: o.meta, data: any(elem)}), nil
	case 2:
		return structToValue(g, reflect.ValueOf(elem), o.fs, o.plain, 0)
	}
	return toValue(g, elem, 0)
}

func (g *State) sliceViewMeta() *Table {
	x := g.ext()
	if x.viewMeta != nil {
		return x.viewMeta
	}
	m := newTable(0, 6)
	put := func(name string, fn GoFn) { _ = m.putChecked(mkStr(name), mkGoFn(name, fn)) }
	nextFn := mkGoFn("next", func(L *Thread) int {
		u := L.arg(1)
		if u.kind() != KUserdata {
			L.typeError(1, "slice view")
		}
		ops, ok := u.ud().data.(viewOps)
		if !ok {
			L.typeError(1, "slice view")
		}
		n := ops.viewLen()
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
			v, err := ops.viewAt(L.g, idx)
			idx++
			if err != nil {
				L.throwGo(err)
			}
			if !v.isNil() {
				L.pushInt(int64(idx))
				L.push(v)
				return 2
			}
		}
		L.push(Nil)
		return 1
	})
	put("__len", func(L *Thread) int {
		if u := L.arg(1); u.kind() == KUserdata {
			if ops, ok := u.ud().data.(viewOps); ok {
				L.pushInt(int64(ops.viewLen()))
				return 1
			}
		}
		L.typeError(1, "slice view")
		return 0
	})
	put("__index", func(L *Thread) int {
		u := L.arg(1)
		if u.kind() != KUserdata {
			L.typeError(1, "slice view")
		}
		ops, ok := u.ud().data.(viewOps)
		if !ok {
			L.typeError(1, "slice view")
		}
		idx, isInt := toInteger(L.arg(2))
		if !isInt || idx < 1 || idx > int64(ops.viewLen()) {
			L.push(Nil)
			return 1
		}
		v, err := ops.viewAt(L.g, int(idx-1))
		if err != nil {
			L.throwGo(err)
		}
		L.push(v)
		return 1
	})
	put("__newindex", func(L *Thread) int {
		L.errorf("attempt to modify read-only slice view")
		return 0
	})
	put("__pairs", func(L *Thread) int {
		L.push(nextFn)
		L.push(L.arg(1))
		L.push(Nil)
		return 3
	})
	_ = m.putChecked(mkStr("__name"), mkStr("slice view"))
	_ = m.putChecked(mkStr("__metatable"), mkBool(false))
	x.viewMeta = m
	return m
}

func isIterSeq(t reflect.Type) bool {
	if t.PkgPath() != "iter" {
		return false
	}
	name := t.Name()
	return strings.HasPrefix(name, "Seq[") || strings.HasPrefix(name, "Seq2[")
}

type iterSeqObj struct {
	rv   reflect.Value
	two  bool
	ytyp reflect.Type
}

type iterCloser struct {
	stop func()
	done bool
}

func (c *iterCloser) close() {
	if !c.done {
		c.done = true
		if c.stop != nil {
			c.stop()
			c.stop = nil
		}
	}
}

func (g *State) wrapIterSeq(rv reflect.Value, t reflect.Type) Value {
	obj := &iterSeqObj{
		rv:   rv,
		two:  strings.HasPrefix(t.Name(), "Seq2["),
		ytyp: t.In(0),
	}
	return mkUD(&userdata{hdr: hdr{KUserdata}, meta: g.iterSeqMeta(), data: obj})
}

func (g *State) iterCloseMeta() *Table {
	x := g.ext()
	if x.seqClose != nil {
		return x.seqClose
	}
	m := newTable(0, 4)
	closeFn := mkGoFn("close", func(L *Thread) int {
		if u := L.arg(1); u.kind() == KUserdata {
			if c, ok := u.ud().data.(*iterCloser); ok {
				c.close()
			}
		}
		return 0
	})
	_ = m.putChecked(mkStr("__close"), closeFn)
	_ = m.putChecked(mkStr("__gc"), closeFn)
	_ = m.putChecked(mkStr("__metatable"), mkBool(false))
	x.seqClose = m
	return m
}

func (g *State) iterSeqMeta() *Table {
	x := g.ext()
	if x.seqMeta != nil {
		return x.seqMeta
	}
	m := newTable(0, 4)
	start := func(L *Thread) int {
		u := L.arg(1)
		if u.kind() != KUserdata {
			L.typeError(1, "iterator")
		}
		obj, ok := u.ud().data.(*iterSeqObj)
		if !ok {
			L.typeError(1, "iterator")
		}
		var step GoFn
		closer := &iterCloser{}
		if !obj.two {
			seq := iter.Seq[reflect.Value](func(yield func(reflect.Value) bool) {
				cb := reflect.MakeFunc(obj.ytyp, func(args []reflect.Value) []reflect.Value {
					return []reflect.Value{reflect.ValueOf(yield(args[0]))}
				})
				obj.rv.Call([]reflect.Value{cb})
			})
			next, stop := iter.Pull(seq)
			closer.stop = stop
			step = func(L *Thread) int {
				if closer.done {
					L.push(Nil)
					return 1
				}
				v, ok := next()
				if !ok {
					closer.close()
					L.push(Nil)
					return 1
				}
				lv, err := reflectToValue(L.g, v, 0)
				if err != nil {
					closer.close()
					L.throwGo(err)
				}
				L.push(lv)
				return 1
			}
		} else {
			seq := iter.Seq2[reflect.Value, reflect.Value](func(yield func(reflect.Value, reflect.Value) bool) {
				cb := reflect.MakeFunc(obj.ytyp, func(args []reflect.Value) []reflect.Value {
					return []reflect.Value{reflect.ValueOf(yield(args[0], args[1]))}
				})
				obj.rv.Call([]reflect.Value{cb})
			})
			next, stop := iter.Pull2(seq)
			closer.stop = stop
			step = func(L *Thread) int {
				if closer.done {
					L.push(Nil)
					return 1
				}
				k, v, ok := next()
				if !ok {
					closer.close()
					L.push(Nil)
					return 1
				}
				lk, err := reflectToValue(L.g, k, 0)
				if err != nil {
					closer.close()
					L.throwGo(err)
				}
				lv, err := reflectToValue(L.g, v, 0)
				if err != nil {
					closer.close()
					L.throwGo(err)
				}
				L.push(lk)
				L.push(lv)
				return 2
			}
		}
		cu := &userdata{hdr: hdr{KUserdata}, meta: L.g.iterCloseMeta(), data: closer}
		L.g.gcTrack(mkUD(cu), cu.meta)
		L.push(mkGoFn("iter", step))
		L.push(Nil)
		L.push(Nil)
		L.push(mkUD(cu))
		return 4
	}
	_ = m.putChecked(mkStr("__call"), mkGoFn("iter", start))
	_ = m.putChecked(mkStr("__pairs"), mkGoFn("pairs", start))
	_ = m.putChecked(mkStr("__name"), mkStr("iterator"))
	_ = m.putChecked(mkStr("__metatable"), mkBool(false))
	x.seqMeta = m
	return m
}
