package oboro

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// ConvertStrict converts v into dst like Convert, but rejects table fields not
// present on structs (recursively) without modifying dst.
//
//	lua: db.prot: unknown field (did you mean "port"?)
//
// Structs with a field tagged `lua:",strict"` always enforce this rule.
func (g *State) ConvertStrict(v Value, dst any) error {
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("lua: ConvertStrict needs a non-nil pointer")
	}
	if err := checkFields(v, rv.Type().Elem(), 0); err != nil {
		return fmt.Errorf("lua: %w", err)
	}
	return g.Convert(v, dst)
}

// GetStrict reads a global path like Get using ConvertStrict rules.
func GetStrict[T any](g *State, path string) (T, error) {
	var out T
	v, err := Get[Value](g, path)
	if err != nil {
		return out, err
	}
	if err := checkFields(v, reflect.TypeFor[T](), 0); err != nil {
		sep := "."
		if strings.HasPrefix(err.Error(), "[") {
			sep = ""
		}
		return out, fmt.Errorf("lua: %s%s%w", path, sep, err)
	}
	return Get[T](g, path)
}

type checkKey struct {
	t   *Table
	typ reflect.Type
}

func checkFields(v Value, t reflect.Type, depth int) error {
	return checkFieldsSeen(v, t, depth, nil)
}

func checkFieldsSeen(v Value, t reflect.Type, depth int, seen map[checkKey]struct{}) error {
	if !v.isTable() || t == tTable || t == tValue || t == tFunction || depth > maxConvDepth {
		return nil
	}
	if t.Kind() == reflect.Pointer {
		return checkFieldsSeen(v, t.Elem(), depth+1, seen)
	}
	tb := v.tab()
	if seen != nil {
		if _, ok := seen[checkKey{tb, t}]; ok {
			return nil
		}
	}
	if depth >= 4 {
		if seen == nil {
			seen = make(map[checkKey]struct{}, 16)
		}
		seen[checkKey{tb, t}] = struct{}{}
	}
	in := func(name string, e Value, et reflect.Type) error {
		err := checkFieldsSeen(e, et, depth+1, seen)
		if err == nil {
			return nil
		}
		if strings.HasPrefix(err.Error(), "[") {
			return fmt.Errorf("%s%w", name, err)
		}
		return fmt.Errorf("%s.%w", name, err)
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		for k, e := range tb.each() {
			if err := in("["+k.String()+"]", e, t.Elem()); err != nil {
				return err
			}
		}
	case reflect.Map:
		for k, e := range tb.each() {
			if err := in("["+k.String()+"]", k, t.Key()); err != nil {
				return err
			}
			if err := in("["+k.String()+"]", e, t.Elem()); err != nil {
				return err
			}
		}
	case reflect.Struct:
		fs := fieldsOf(t)
		if err := fs.unknown(tb); err != nil {
			return err
		}
		for i := range fs.list {
			f := &fs.list[i]
			if e := tb.getStr(f.key); e.isTable() {
				if err := in(f.name, e, t.FieldByIndex(f.index).Type); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (fs *fieldSet) unknown(t *Table) error {
	for k := range t.each() {
		if !k.isStr() {
			return fmt.Errorf("[%s]: unknown field", k)
		}
		name := k.str()
		if f := fs.byName[name]; f != nil && f.name == name {
			continue
		}
		best, dist := "", 3
		for i := range fs.list {
			if d := editDistance(name, fs.list[i].name); d < dist && d < len(name) {
				best, dist = fs.list[i].name, d
			}
		}
		if best != "" {
			return fmt.Errorf("%s: unknown field (did you mean %q?)", name, best)
		}
		return fmt.Errorf("%s: unknown field", name)
	}
	return nil
}

func editDistance(a, b string) int {
	if d := len(a) - len(b); d > 2 || d < -2 {
		return 3
	}
	var prev2 []int
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev = prev, cur
	}
	return prev[len(b)]
}
