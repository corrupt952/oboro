package oboro

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestNextScanWork(t *testing.T) {
	for _, n := range []int{256, 512, 1024, 2048} {
		tab := newTable(n, n)
		for i := range n {
			v := mkInt(int64(i + 1))
			tab.set(nil, v, v)
			tab.set(nil, mkStr(strconv.Itoa(i)), v)
		}
		for i := range n {
			if i%4 != 0 {
				tab.set(nil, mkInt(int64(i+1)), Nil)
				tab.set(nil, mkStr(strconv.Itoa(i)), Nil)
			}
		}
		steps, seen := 0, 0
		for key := Nil; ; {
			next, _, ok, valid, work := tab.nextSteps(key)
			steps += work
			if !valid || steps > 4*n || seen > n/2 {
				t.Fatalf("size %d: invalid scan after %d entries, %d steps", n, seen, steps)
			}
			if !ok {
				break
			}
			seen++
			key = next
		}
		if seen != n/2 || steps != len(tab.arr)+len(tab.nodes()) {
			t.Fatalf("size %d: saw %d entries, scanned %d of %d slots", n, seen, steps, len(tab.arr)+len(tab.nodes()))
		}
	}
}

func TestEphemeronChainWork(t *testing.T) {
	for _, n := range []int{256, 512, 1024, 2048} {
		m := new(gcState).newMarker()
		m.trail = true
		weak := newTable(0, n+1)
		weak.weak = 1
		first := mkTable(newTable(0, 0))
		key := first
		for range n {
			next := mkTable(newTable(0, 0))
			weak.set(nil, key, next)
			key = next
		}
		weak.set(nil, key, first)
		m.tab(weak)
		m.run()
		if len(m.pending) != n+1 || len(m.marks) != 1 {
			t.Fatalf("size %d: %d pending, %d marks before reaching first key", n, len(m.pending), len(m.marks))
		}
		m.add(first)
		m.run()
		if !m.marked(key) || len(m.marks) != n+2 || len(m.pending) != 0 || len(m.work) != 0 || cap(m.work) > 8 {
			t.Fatalf("size %d: %d marks, %d pending, work %d/%d", n, len(m.marks), len(m.pending), len(m.work), cap(m.work))
		}
	}
}

type traversalContext struct {
	context.Context
	root *traversalNode
}

func (c traversalContext) Err() error {
	c.root.Next = &traversalNode{N: c.root.Next.N + 1}
	return c.Context.Err()
}

func TestRefTraversalHostBoundaries(t *testing.T) {
	g := New()
	defer g.Close()
	root := &traversalNode{Next: &traversalNode{N: 1}}
	if err := g.SetRef("root", root); err != nil {
		t.Fatal(err)
	}
	g.SetHook(HookLine, 0, func(info HookInfo) error {
		if info.Line == 2 {
			root.Next = &traversalNode{N: 2}
		}
		return nil
	})
	v, err := g.DoString("local p=root.next\nreturn p.n")
	g.RemoveHook()
	if err != nil || len(v) != 1 || v[0] != mkInt(2) {
		t.Fatal(v, err)
	}
	fn, err := g.Load("local p=root.next local before=p.n for i=1,10000 do end return before,p.n", "=context")
	if err != nil {
		t.Fatal(err)
	}
	v, err = fn.CallContext(traversalContext{context.Background(), root})
	if err != nil || len(v) != 2 || v[0] == v[1] || v[1] != mkInt(int64(root.Next.N)) {
		t.Fatal(v, err, root.Next.N)
	}
}

func TestRefTraversalDeepPath(t *testing.T) {
	g := New()
	defer g.Close()
	root := &traversalNode{N: 1}
	root.Next = root
	if err := g.SetRef("root", root); err != nil {
		t.Fatal(err)
	}
	v, err := g.DoString("local p=root for i=1,4096 do p=p.next end return p")
	if err != nil || len(v) != 1 {
		t.Fatal(v, err)
	}
	next := &traversalNode{N: 2}
	next.Next, root.Next = next, next
	if p, ok := v[0].UserData(); !ok || p != next {
		t.Fatal("derived reference did not follow the replaced pointer")
	}
	root.Next = nil
	if _, ok := v[0].UserData(); ok {
		t.Fatal("derived reference survived a removed ancestor")
	}
}

func TestRefTraversalInvalidation(t *testing.T) {
	g := New()
	defer g.Close()
	root := &traversalNode{Next: &traversalNode{N: 1}}
	if err := g.SetRef("root", root); err != nil {
		t.Fatal(err)
	}
	if err := g.Set("replace", func(n int) { root.Next = &traversalNode{N: n} }); err != nil {
		t.Fatal(err)
	}
	check := func(src string, want ...Value) {
		t.Helper()
		got, err := g.DoString(src)
		if err != nil || !slices.Equal(got, want) || g.refCursor != nil {
			t.Fatalf("%q: got %v, %v, want %v, retained ref %t", src, got, err, want, g.refCursor != nil)
		}
	}
	check("saved=root.next local a=saved.n replace(2) return a,saved.n", mkInt(1), mkInt(2))
	check("local p=root.next root.next={n=3} return p.n", mkInt(3))
	check("saved=root.next return saved.n", mkInt(3))
	root.Next = &traversalNode{N: 4}
	check("return saved.n", mkInt(4))
	check("local p=root.next replace(5) local ok=pcall(function() error(p.n) end) return ok,p.n", mkBool(false), mkInt(5))
	check("local p=root.next root.next=nil return pcall(function() return p.n end) == false", mkBool(true))
}

func TestRefTraversalReentry(t *testing.T) {
	g := New()
	defer g.Close()
	root := &traversalNode{Next: &traversalNode{N: 1}}
	if err := g.SetRef("root", root); err != nil {
		t.Fatal(err)
	}
	if err := g.Set("swap", func() error {
		root.Next = &traversalNode{N: 2}
		v, err := g.DoString("return saved.n")
		if err != nil || len(v) != 1 || v[0] != mkInt(2) {
			return fmt.Errorf("nested read: %v %v", v, err)
		}
		root.Next = &traversalNode{N: 3}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fn, err := g.Load("saved=root.next swap() coroutine.yield(saved.n) return saved.n", "=resume")
	if err != nil {
		t.Fatal(err)
	}
	co, err := g.NewCoroutine(fn)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{3, 4} {
		got, err := co.Resume()
		if err != nil || len(got) != 1 || got[0] != mkInt(want) || g.refCursor != nil {
			t.Fatalf("resume: got %v, %v, want %d", got, err, want)
		}
		root.Next = &traversalNode{N: 4}
	}
}

type refMutErr struct {
	root  *traversalNode
	next  *traversalNode
	calls int
}

func (e *refMutErr) Error() string {
	e.calls++
	e.root.Next = e.next
	return "mut"
}

type sliceErr []int

var sliceErrHook func()

func (s sliceErr) Error() string {
	if sliceErrHook != nil {
		sliceErrHook()
	}
	return "slice-err"
}

type traversalBox struct {
	V any
}

type traversalOther struct {
	N    int
	Next *traversalOther
}

func TestRefCursorErrorKeyRegression(t *testing.T) {
	t.Run("map_string_int_mutating_error", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			next *traversalNode
		}{
			{"replace", &traversalNode{N: 99}},
			{"nil", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := New()
				defer g.Close()
				root := &traversalNode{Next: &traversalNode{N: 1}}
				m := map[string]int{"k": 1}
				e := &refMutErr{root: root, next: tc.next}
				if err := g.SetRef("root", root); err != nil {
					t.Fatal(err)
				}
				if err := g.SetRef("m", m); err != nil {
					t.Fatal(err)
				}
				if err := g.Set("e", error(e)); err != nil {
					t.Fatal(err)
				}
				got, err := g.DoString("local p = root.next; local _ = m[e]; return p.n")
				if g.refCursor != nil {
					t.Fatalf("retained refCursor after lookup")
				}
				if e.calls > 0 {
					if tc.next != nil {
						if err != nil || len(got) != 1 || got[0] != mkInt(99) {
							t.Fatalf("replace lookup: got %v, %v, want 99", got, err)
						}
					} else if err == nil || strings.Contains(err.Error(), "internal error") {
						t.Fatalf("nil lookup: expected clean error, got %v, %v", got, err)
					}
				} else if err != nil || len(got) != 1 || got[0] != mkInt(1) {
					t.Fatalf("no-format lookup: got %v, %v, want 1", got, err)
				}

				root.Next = &traversalNode{N: 1}
				e.calls = 0
				got, err = g.DoString("local p = root.next; local ok = pcall(function() m[e] = 1 end); assert(not ok); return p.n")
				if g.refCursor != nil {
					t.Fatalf("retained refCursor after assign")
				}
				if e.calls == 0 {
					t.Fatal("expected mutating Error() to run on map assign")
				}
				if tc.next != nil {
					if err != nil || len(got) != 1 || got[0] != mkInt(99) {
						t.Fatalf("replace assign: got %v, %v, want 99", got, err)
					}
				} else if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("nil assign: expected clean invalidation error, got %v, %v", got, err)
				}
			})
		}
	})

	t.Run("map_any_int_slice_error", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			next *traversalNode
		}{
			{"replace", &traversalNode{N: 99}},
			{"nil", nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := New()
				defer g.Close()
				root := &traversalNode{Next: &traversalNode{N: 1}}
				m := map[any]int{"a": 1}
				calls := 0
				sliceErrHook = func() {
					calls++
					root.Next = tc.next
				}
				defer func() { sliceErrHook = nil }()
				if err := g.SetRef("root", root); err != nil {
					t.Fatal(err)
				}
				if err := g.SetRef("m", m); err != nil {
					t.Fatal(err)
				}
				if err := g.Set("se", error(sliceErr{1, 2})); err != nil {
					t.Fatal(err)
				}
				got, err := g.DoString("local p = root.next; local v = m[se]; return v == nil, p.n")
				if g.refCursor != nil {
					t.Fatalf("retained refCursor after sliceErr lookup")
				}
				if calls > 0 {
					if tc.next != nil {
						if err != nil || len(got) != 2 || got[0] != mkBool(true) || got[1] != mkInt(99) {
							t.Fatalf("replace sliceErr lookup: got %v, %v", got, err)
						}
					} else if err == nil || strings.Contains(err.Error(), "internal error") {
						t.Fatalf("nil sliceErr lookup: expected clean error, got %v, %v", got, err)
					}
				} else if err != nil || len(got) != 2 || got[0] != mkBool(true) || got[1] != mkInt(1) {
					t.Fatalf("sliceErr lookup: got %v, %v", got, err)
				}

				root.Next = &traversalNode{N: 1}
				calls = 0
				got, err = g.DoString("local p = root.next; local v = m[{[se] = 1}]; return v == nil, p.n")
				if g.refCursor != nil {
					t.Fatalf("retained refCursor after table-wrapped sliceErr lookup")
				}
				if calls == 0 {
					t.Fatal("expected sliceErr.Error() to run inside mapKeyLookup via fromValue")
				}
				if tc.next != nil {
					if err != nil || len(got) != 2 || got[0] != mkBool(true) || got[1] != mkInt(99) {
						t.Fatalf("replace table sliceErr: got %v, %v", got, err)
					}
				} else if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("nil table sliceErr: expected clean error, got %v, %v", got, err)
				}

				root.Next = &traversalNode{N: 1}
				calls = 0
				got, err = g.DoString("local p = root.next; local ok = pcall(function() m[se] = 1 end); assert(not ok); return p.n")
				if g.refCursor != nil {
					t.Fatalf("retained refCursor after sliceErr assign")
				}
				if calls == 0 {
					t.Fatal("expected sliceErr.Error() to run on map assign")
				}
				if tc.next != nil {
					if err != nil || len(got) != 1 || got[0] != mkInt(99) {
						t.Fatalf("replace sliceErr assign: got %v, %v", got, err)
					}
				} else if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("nil sliceErr assign: expected clean error, got %v, %v", got, err)
				}
			})
		}
	})

	t.Run("map_dead_ref_mutating_error_key", func(t *testing.T) {
		for _, mapKind := range []string{"string", "any"} {
			for _, tc := range []struct {
				name string
				next *traversalNode
			}{
				{"replace", &traversalNode{N: 99}},
				{"nil", nil},
			} {
				t.Run(mapKind+"_"+tc.name, func(t *testing.T) {
					g := New()
					defer g.Close()
					root := &traversalNode{Next: &traversalNode{N: 1}}
					e := &refMutErr{root: root, next: tc.next}
					holder := map[any]*traversalNode{e: {N: 7}}
					if err := g.SetRef("root", root); err != nil {
						t.Fatal(err)
					}
					if mapKind == "string" {
						if err := g.SetRef("m", map[string]int{"a": 1}); err != nil {
							t.Fatal(err)
						}
					} else {
						if err := g.SetRef("m", map[any]int{"a": 1}); err != nil {
							t.Fatal(err)
						}
					}
					if err := g.SetRef("holder", holder); err != nil {
						t.Fatal(err)
					}
					if err := g.Set("e", error(e)); err != nil {
						t.Fatal(err)
					}
					if _, err := g.DoString("deadRef = holder[e]; assert(deadRef.n == 7)"); err != nil {
						t.Fatal(err)
					}
					delete(holder, e)
					e.calls = 0
					got, err := g.DoString("local p = root.next; local _ = m[deadRef]; return p.n")
					if g.refCursor != nil {
						t.Fatalf("retained refCursor after deadRef lookup")
					}
					if e.calls == 0 {
						t.Fatal("expected deadRef resolution to invoke mutating Error()")
					}
					if tc.next != nil {
						if err != nil || len(got) != 1 || got[0] != mkInt(99) {
							t.Fatalf("replace deadRef: got %v, %v, want 99", got, err)
						}
					} else if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "is no longer") {
						t.Fatalf("nil deadRef: expected clean error, got %v, %v", got, err)
					}
				})
			}
		}
	})
}

func TestRefCursorContainerInvalidation(t *testing.T) {
	t.Run("slice_realloc_and_tail_shrink", func(t *testing.T) {
		g := New()
		defer g.Close()
		s := make([]traversalNode, 2)
		s[0].N, s[1].N = 10, 20
		if err := g.SetRef("s", &s); err != nil {
			t.Fatal(err)
		}
		got, err := g.DoString(`
			local p = s[1]
			for i = 3, 32 do
				s[#s + 1] = {n = i * 10}
			end
			s[1].n = 77
			local afterRealloc = p.n
			p.n = 88
			local last = s[#s]
			local lastBefore = last.n
			s[#s] = nil
			local ok, msg = pcall(function() return last.n end)
			return afterRealloc, s[1].n, lastBefore, ok, msg
		`)
		if err != nil || g.refCursor != nil {
			t.Fatalf("slice realloc/shrink: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		if got[0] != mkInt(77) || got[1] != mkInt(88) || got[2] != mkInt(320) || got[3] != mkBool(false) {
			t.Fatalf("unexpected results: %v", got)
		}
		if msg, _ := got[4].Str(); !strings.Contains(msg, "is no longer") {
			t.Fatalf("unexpected shrink error: %q", msg)
		}
		if len(s) != 31 || s[0].N != 88 {
			t.Fatalf("Go slice mismatch: len=%d s[0]=%+v", len(s), s[0])
		}
	})

	t.Run("value_struct_map_overwrite_and_delete", func(t *testing.T) {
		g := New()
		defer g.Close()
		m := map[string]traversalNode{"a": {N: 1}}
		if err := g.SetRef("m", m); err != nil {
			t.Fatal(err)
		}
		got, err := g.DoString(`
			local p = m.a
			m.a = {n = 2}
			local v1 = p.n
			p.n = 9
			local v2 = m.a.n
			m.a = nil
			local ok, msg = pcall(function() return p.n end)
			return v1, v2, ok, msg
		`)
		if err != nil || g.refCursor != nil {
			t.Fatalf("value map: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		if got[0] != mkInt(2) || got[1] != mkInt(9) || got[2] != mkBool(false) {
			t.Fatalf("unexpected results: %v", got)
		}
		if msg, _ := got[3].Str(); !strings.Contains(msg, "is no longer") {
			t.Fatalf("unexpected delete error: %q", msg)
		}
		if len(m) != 0 {
			t.Fatalf("expected empty Go map, got %v", m)
		}
	})

	t.Run("any_field_type_swap", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			init any
		}{
			{"pointer", &traversalNode{N: 1}},
			{"value", traversalNode{N: 1}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := New()
				defer g.Close()
				box := &traversalBox{V: tc.init}
				if err := g.SetRef("root", box); err != nil {
					t.Fatal(err)
				}
				got, err := g.DoString(`
					local p = root.v
					assert(p.n == 1)
					root.v = 123
					local ok, msg = pcall(function() return p.n end)
					return ok, msg, root.v
				`)
				if err != nil || g.refCursor != nil {
					t.Fatalf("any swap: err=%v refCursor=%v", err, g.refCursor != nil)
				}
				if got[0] != mkBool(false) || got[2] != mkInt(123) {
					t.Fatalf("unexpected results: %v", got)
				}
				if msg, _ := got[1].Str(); !strings.Contains(msg, "is no longer") {
					t.Fatalf("unexpected error: %q", msg)
				}
			})
		}
	})

	t.Run("scope_nested_and_outer_invalidation", func(t *testing.T) {
		g := New()
		defer g.Close()
		outerNode := &traversalNode{Next: &traversalNode{N: 10}}
		innerNode := &traversalNode{Next: &traversalNode{N: 20}}
		if err := g.Scope(func(outer *Scope) error {
			if err := outer.Set("outerRoot", outerNode); err != nil {
				return err
			}
			if _, err := g.DoString("outerRef = outerRoot.next; assert(outerRef.n == 10)"); err != nil {
				return err
			}
			if err := g.Scope(func(inner *Scope) error {
				if err := inner.Set("innerRoot", innerNode); err != nil {
					return err
				}
				_, err := g.DoString("innerRef = innerRoot.next; assert(innerRef.n == 20 and outerRef.n == 10)")
				return err
			}); err != nil {
				return err
			}
			got, err := g.DoString(`
				local ok, msg = pcall(function() return innerRef.n end)
				return ok, msg, outerRef.n
			`)
			if err != nil {
				return err
			}
			if got[0] != mkBool(false) || got[2] != mkInt(10) {
				t.Fatalf("after inner scope: got %v", got)
			}
			if msg, _ := got[1].Str(); !strings.Contains(msg, "used after its scope ended") {
				t.Fatalf("inner scope error: %q", msg)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_, err := g.DoString("return outerRef.n")
		if err == nil || !strings.Contains(err.Error(), "used after its scope ended") || g.refCursor != nil {
			t.Fatalf("outer scope error: got %v, refCursor=%v", err, g.refCursor != nil)
		}
	})

	t.Run("hooks_call_return_count", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			event HookEvent
			count int
			src   string
		}{
			{"HookCall", HookCall, 0, "local function noop() end; local p = root.next; noop(); return p.n"},
			{"HookReturn", HookReturn, 0, "local function noop() end; local p = root.next; noop(); return p.n"},
			{"HookCount", HookCount, 1, "local p = root.next\nlocal s = 0; for i = 1, 10 do s = s + i end; return p.n"},
		} {
			for _, nilOut := range []bool{false, true} {
				sub := tc.name + "_replace"
				if nilOut {
					sub = tc.name + "_nil"
				}
				t.Run(sub, func(t *testing.T) {
					g := New()
					defer g.Close()
					root := &traversalNode{Next: &traversalNode{N: 1}}
					if err := g.SetRef("root", root); err != nil {
						t.Fatal(err)
					}
					mutated := false
					g.SetHook(tc.event, tc.count, func(info HookInfo) error {
						if info.Event != tc.event || mutated {
							return nil
						}
						if tc.event == HookCount {
							if info.Line < 2 {
								return nil
							}
						} else if info.Name != "noop" {
							return nil
						}
						mutated = true
						if nilOut {
							root.Next = nil
						} else {
							root.Next = &traversalNode{N: 44}
						}
						return nil
					})
					got, err := g.DoString(tc.src)
					g.RemoveHook()
					if g.refCursor != nil {
						t.Fatalf("retained refCursor after %s", sub)
					}
					if !mutated {
						t.Fatalf("%s hook did not fire", sub)
					}
					if nilOut {
						if err == nil || !strings.Contains(err.Error(), "is no longer") {
							t.Fatalf("%s: expected invalidation error, got %v, %v", sub, got, err)
						}
					} else if err != nil || len(got) != 1 || got[0] != mkInt(44) {
						t.Fatalf("%s: got %v, %v, want 44", sub, got, err)
					}
				})
			}
		}
	})

	t.Run("xpcall_handler_mutation", func(t *testing.T) {
		for _, nilOut := range []bool{false, true} {
			g := New()
			defer g.Close()
			root := &traversalNode{Next: &traversalNode{N: 1}}
			if err := g.SetRef("root", root); err != nil {
				t.Fatal(err)
			}
			if err := g.Set("mutate", func() {
				if nilOut {
					root.Next = nil
				} else {
					root.Next = &traversalNode{N: 55}
				}
			}); err != nil {
				t.Fatal(err)
			}
			got, err := g.DoString(`
				local p = root.next
				local ok, e = xpcall(function() error("boom") end, function(msg) mutate(); return msg end)
				assert(not ok and string.find(e, "boom", 1, true))
				return p.n
			`)
			if g.refCursor != nil {
				t.Fatalf("retained refCursor after xpcall")
			}
			if nilOut {
				if err == nil || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("xpcall nil: got %v, %v", got, err)
				}
			} else if err != nil || len(got) != 1 || got[0] != mkInt(55) {
				t.Fatalf("xpcall replace: got %v, %v", got, err)
			}
		}
	})

	t.Run("coroutine_close_mutation", func(t *testing.T) {
		for _, nilOut := range []bool{false, true} {
			g := New()
			defer g.Close()
			root := &traversalNode{Next: &traversalNode{N: 1}}
			if err := g.SetRef("root", root); err != nil {
				t.Fatal(err)
			}
			if err := g.Set("mutate", func() {
				if nilOut {
					root.Next = nil
				} else {
					root.Next = &traversalNode{N: 66}
				}
			}); err != nil {
				t.Fatal(err)
			}
			got, err := g.DoString(`
				local p = root.next
				local co = coroutine.create(function()
					local c <close> = setmetatable({}, {__close = function() mutate() end})
					coroutine.yield()
				end)
				assert(coroutine.resume(co))
				assert(coroutine.close(co))
				return p.n
			`)
			if g.refCursor != nil {
				t.Fatalf("retained refCursor after coroutine.close")
			}
			if nilOut {
				if err == nil || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("coroutine.close nil: got %v, %v", got, err)
				}
			} else if err != nil || len(got) != 1 || got[0] != mkInt(66) {
				t.Fatalf("coroutine.close replace: got %v, %v", got, err)
			}
		}
	})

	t.Run("gc_finalizer_mutation", func(t *testing.T) {
		for _, nilOut := range []bool{false, true} {
			g := New()
			defer g.Close()
			root := &traversalNode{Next: &traversalNode{N: 1}}
			if err := g.SetRef("root", root); err != nil {
				t.Fatal(err)
			}
			if err := g.Set("mutate", func() {
				if nilOut {
					root.Next = nil
				} else {
					root.Next = &traversalNode{N: 77}
				}
			}); err != nil {
				t.Fatal(err)
			}
			got, err := g.DoString(`
				local p = root.next
				setmetatable({}, {__gc = function() mutate() end})
				collectgarbage()
				return p.n
			`)
			if g.refCursor != nil {
				t.Fatalf("retained refCursor after __gc")
			}
			if nilOut {
				if err == nil || !strings.Contains(err.Error(), "is no longer") {
					t.Fatalf("__gc nil: got %v, %v", got, err)
				}
			} else if err != nil || len(got) != 1 || got[0] != mkInt(77) {
				t.Fatalf("__gc replace: got %v, %v", got, err)
			}
		}
	})

	t.Run("interleaved_and_aliased_refs", func(t *testing.T) {
		g := New()
		defer g.Close()
		root := &traversalNode{Next: &traversalNode{N: 1, Next: &traversalNode{N: 2}}}
		if err := g.SetRef("root", root); err != nil {
			t.Fatal(err)
		}
		got, err := g.DoString(`
			local a = root.next
			local b = root.next.next
			local r1, r2 = a.n, b.n
			a.n = 11
			b.n = 22
			local r3, r4 = a.n, b.n

			local x = root.next
			local y = root.next
			x.n = 33
			local r5 = y.n
			root.next = {n = 50}
			local r6, r7 = x.n, y.n
			y.n = 60
			return r1, r2, r3, r4, r5, r6, r7, x.n
		`)
		if err != nil || g.refCursor != nil {
			t.Fatalf("interleaved/aliased: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		want := []Value{mkInt(1), mkInt(2), mkInt(11), mkInt(22), mkInt(33), mkInt(50), mkInt(50), mkInt(60)}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if root.Next.N != 60 {
			t.Fatalf("Go struct not updated: %+v", root.Next)
		}
	})

	t.Run("pairs_map_any_exact_key", func(t *testing.T) {
		g := New()
		defer g.Close()
		m := map[any]traversalNode{
			int(1):   {N: 10},
			int64(1): {N: 20},
		}
		if err := g.SetRef("m", m); err != nil {
			t.Fatal(err)
		}
		if _, err := g.DoString(`
			refs = {}
			for k, v in pairs(m) do
				assert(k == 1)
				if v.n == 10 then
					refs.intKey = v
				elseif v.n == 20 then
					refs.int64Key = v
				end
				v.n = v.n + 5
			end
			assert(refs.intKey ~= nil and refs.int64Key ~= nil)
		`); err != nil {
			t.Fatal(err)
		}
		if m[int(1)].N != 15 || m[int64(1)].N != 25 {
			t.Fatalf("distinct Go keys not preserved: %#v", m)
		}
		m[int(1)] = traversalNode{N: 100}
		got, err := g.DoString("return refs.intKey.n, refs.int64Key.n")
		if err != nil || !slices.Equal(got, []Value{mkInt(100), mkInt(25)}) || g.refCursor != nil {
			t.Fatalf("after update: got %v, %v", got, err)
		}
		delete(m, int64(1))
		got, err = g.DoString(`
			local ok, msg = pcall(function() return refs.int64Key.n end)
			return refs.intKey.n, ok, msg
		`)
		if err != nil || g.refCursor != nil {
			t.Fatalf("after delete: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		if got[0] != mkInt(100) || got[1] != mkBool(false) {
			t.Fatalf("unexpected results after delete: %v", got)
		}
		if msg, _ := got[2].Str(); !strings.Contains(msg, "is no longer") {
			t.Fatalf("unexpected delete error: %q", msg)
		}
	})

	t.Run("cross_type_metatable_index", func(t *testing.T) {
		g := New()
		defer g.Close()
		if err := g.SetRef("refA", &traversalNode{N: 1}); err != nil {
			t.Fatal(err)
		}
		if err := g.SetRef("refB", &traversalOther{N: 7, Next: &traversalOther{N: 9}}); err != nil {
			t.Fatal(err)
		}
		for _, src := range []string{
			`return debug.getmetatable(refA).__index(refB, "n")`,
			`local p = refB.next; return debug.getmetatable(refA).__index(p, "n")`,
		} {
			_, err := g.DoString(src)
			if err == nil || strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "expected") || g.refCursor != nil {
				t.Fatalf("%s: expected type mismatch error, got %v, refCursor=%v", src, err, g.refCursor != nil)
			}
		}
	})

	t.Run("refCursor_cleared_at_boundaries", func(t *testing.T) {
		g := New()
		defer g.Close()
		root := &traversalNode{Next: &traversalNode{N: 7}}
		if err := g.SetRef("root", root); err != nil {
			t.Fatal(err)
		}
		v, err := g.DoString("return root.next")
		if err != nil || g.refCursor != nil {
			t.Fatalf("DoString: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		fn, err := g.Load("local p = root.next; return p.n", "=call")
		if err != nil {
			t.Fatal(err)
		}
		if res, err := fn.Call(); err != nil || len(res) != 1 || res[0] != mkInt(7) || g.refCursor != nil {
			t.Fatalf("Call: res=%v err=%v refCursor=%v", res, err, g.refCursor != nil)
		}
		coFn, err := g.Load("local p = root.next; coroutine.yield(p); return p.n", "=co")
		if err != nil {
			t.Fatal(err)
		}
		co, err := g.NewCoroutine(coFn)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := co.Resume(); err != nil || g.refCursor != nil {
			t.Fatalf("Resume yield: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		if res, err := co.Resume(); err != nil || len(res) != 1 || res[0] != mkInt(7) || g.refCursor != nil {
			t.Fatalf("Resume finish: res=%v err=%v refCursor=%v", res, err, g.refCursor != nil)
		}
		if _, err := g.DoString("local p = root.next; collectgarbage(); return p.n"); err != nil || g.refCursor != nil {
			t.Fatalf("collectgarbage: err=%v refCursor=%v", err, g.refCursor != nil)
		}
		g.refCursor = v[0].ud()
		g.ext().gc.active = true
		g.collect(g.main)
		if g.refCursor != nil {
			t.Fatal("g.collect did not clear g.refCursor")
		}
	})
}

func TestGCEphemeronAndHoldInteractions(t *testing.T) {
	t.Run("finalizer_resurrection_multihop", func(t *testing.T) {
		for _, withHeld := range []bool{false, true} {
			name := "plain"
			if withHeld {
				name = "with_markHeld"
			}
			t.Run(name, func(t *testing.T) {
				g := New()
				defer g.Close()
				var held []Value
				if withHeld {
					var err error
					held, err = g.DoString(`
						W_probe = setmetatable({}, {__mode = "k"})
						local h = {id = "probe"}
						W_probe[h] = 1
						return h
					`)
					if err != nil {
						t.Fatal(err)
					}
				}
				got, err := g.DoString(`
					E = setmetatable({}, {__mode = "k"})
					seen = nil
					resurrected = nil
					do
						local ks = {}
						for i = 0, 8 do
							ks[i] = {}
						end
						local leaf = {tag = "leaf"}
						for i = 0, 7 do
							E[ks[i]] = ks[i + 1]
						end
						E[ks[8]] = leaf
						setmetatable(ks[0], {__gc = function(self)
							local cur = self
							for _ = 1, 9 do
								cur = E[cur]
								if cur == nil then
									seen = "broken"
									return
								end
							end
							seen = cur.tag
							resurrected = self
						end})
					end
					collectgarbage()
					collectgarbage()
					local cur = resurrected
					for _ = 1, 9 do
						cur = cur and E[cur] or nil
					end
					return seen, cur and cur.tag
				`)
				runtime.KeepAlive(held)
				if err != nil {
					t.Fatal(err)
				}
				if s0, _ := got[0].Str(); s0 != "leaf" {
					t.Fatalf("during __gc: want leaf, got %v", got[0])
				}
				if s1, _ := got[1].Str(); s1 != "leaf" {
					t.Fatalf("after resurrection: want leaf, got %v", got[1])
				}
			})
		}
	})

	t.Run("cross_table_ephemeron_weak_value_table", func(t *testing.T) {
		g := New()
		defer g.Close()
		_, err := g.DoString(`
			E1 = setmetatable({}, {__mode = "k"})
			keep = {}
			do
				local E2 = setmetatable({}, {__mode = "k"})
				local k0, k0b, k1, v = {}, {}, {}, {val = 42}
				E1[k0] = E2
				E2[k1] = v
				E1[k0b] = k1
				keep[1], keep[2] = k0, k0b
			end
			collectgarbage()
			assert(E1[keep[1]] ~= nil and E1[keep[2]] ~= nil)
			assert(E1[keep[1]][E1[keep[2]]].val == 42)

			keep[2] = nil
			collectgarbage()
			assert(E1[keep[1]] ~= nil and next(E1[keep[1]]) == nil)

			keep[1] = nil
			collectgarbage()
			assert(next(E1) == nil)
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("unreachable_ephemeron_cycles", func(t *testing.T) {
		g := New()
		defer g.Close()
		_, err := g.DoString(`
			E = setmetatable({}, {__mode = "k"})
			fins = 0
			do
				local k1, k2 = {}, {}
				E[k1] = k2
				E[k2] = k1
				local k = {}
				E[k] = k

				local f1, f2 = setmetatable({}, {__gc = function() fins = fins + 1 end}),
					setmetatable({}, {__gc = function() fins = fins + 1 end})
				E[f1] = f2
				E[f2] = f1
				local f3 = setmetatable({}, {__gc = function() fins = fins + 1 end})
				E[f3] = f3
			end
			collectgarbage()
			assert(fins == 3, fins)
			collectgarbage()
			assert(next(E) == nil)
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("weak_key_weak_value_gc_simultaneous", func(t *testing.T) {
		g := New()
		defer g.Close()
		_, err := g.DoString(`
			E = setmetatable({}, {__mode = "k"})
			V = setmetatable({}, {__mode = "v"})
			vWasNil = false
			eTag = nil
			do
				local k = setmetatable({}, {__gc = function(self)
					vWasNil = (V[1] == nil)
					eTag = E[self] and E[self].tag
				end})
				V[1] = k
				E[k] = {tag = "alive"}
			end
			collectgarbage()
			assert(vWasNil == true)
			assert(eTag == "alive")
			collectgarbage()
			assert(next(E) == nil)
		`)
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("go_held_key_multihop_ephemeron_cycle", func(t *testing.T) {
		g := New()
		defer g.Close()
		if _, err := g.DoString(`
			E = setmetatable({}, {__mode = "k"})
			function countE()
				local n = 0
				for _ in pairs(E) do n = n + 1 end
				return n
			end
		`); err != nil {
			t.Fatal(err)
		}
		func() {
			held, err := g.DoString(`
				local goKey, k1, k2 = {}, {}, {}
				E[goKey] = k1
				E[k1] = k2
				E[k2] = {goKey}
				return goKey
			`)
			if err != nil {
				t.Fatal(err)
			}
			for range 5 {
				got, err := g.DoString("collectgarbage() collectgarbage() return countE()")
				if err != nil {
					t.Fatal(err)
				}
				if got[0] != mkInt(3) {
					t.Fatalf("while held: want 3 entries, got %v", got[0])
				}
			}
			runtime.KeepAlive(held)
		}()
		collected := false
		for range 20 {
			got, err := g.DoString("collectgarbage() collectgarbage() return countE()")
			if err != nil {
				t.Fatal(err)
			}
			if got[0] == mkInt(0) {
				collected = true
				break
			}
			runtime.Gosched()
		}
		if !collected {
			got, _ := g.DoString("return countE()")
			t.Fatalf("after release: ephemeron cycle not collected, remaining=%v", got)
		}
	})

	t.Run("reach_shared_pending_slice", func(t *testing.T) {
		g := New()
		defer g.Close()
		if _, err := g.DoString(`
			E1 = setmetatable({}, {__mode = "k"})
			E2 = setmetatable({}, {__mode = "k"})
			E3 = setmetatable({}, {__mode = "k"})
			V_go = setmetatable({}, {__mode = "v"})
		`); err != nil {
			t.Fatal(err)
		}

		func() {
			held, err := g.DoString(`
				local E_go = setmetatable({}, {__mode = "k"})
				local k = {}
				E1[k] = {id = 1}
				E2[k] = {id = 2}
				E3[k] = {id = 3}
				local v_go = {id = "go"}
				E_go[k] = v_go
				V_go[1] = v_go
				return E_go, k
			`)
			if err != nil {
				t.Fatal(err)
			}
			got, err := g.DoString(`
				collectgarbage()
				collectgarbage()
				local n1, n2, n3 = 0, 0, 0
				for _ in pairs(E1) do n1 = n1 + 1 end
				for _ in pairs(E2) do n2 = n2 + 1 end
				for _ in pairs(E3) do n3 = n3 + 1 end
				return n1, n2, n3, V_go[1] and V_go[1].id
			`)
			runtime.KeepAlive(held)
			if err != nil {
				t.Fatal(err)
			}
			if got[0] != mkInt(1) || got[1] != mkInt(1) || got[2] != mkInt(1) {
				t.Fatalf("while held: counts=%v", got[:3])
			}
			if id, _ := got[3].Str(); id != "go" {
				t.Fatalf("while held: V_go[1]=%v, want go", got[3])
			}
		}()

		for range 20 {
			got, err := g.DoString("collectgarbage() collectgarbage() return next(E1), next(E2), next(E3), V_go[1]")
			if err != nil {
				t.Fatal(err)
			}
			if got[0].IsNil() && got[1].IsNil() && got[2].IsNil() && got[3].IsNil() {
				break
			}
			runtime.Gosched()
		}

		func() {
			eGo, err := g.DoString(`
				V_go2 = setmetatable({}, {__mode = "v"})
				seenPending = nil
				vGo2Finalized = false
				local E_go2 = setmetatable({}, {__mode = "k"})
				local k2 = setmetatable({}, {__gc = function(self)
					local a, b, c = E1[self], E2[self], E3[self]
					seenPending = (a and a.id or 0) + (b and b.id or 0) + (c and c.id or 0)
				end})
				E1[k2] = {id = 10}
				E2[k2] = {id = 20}
				E3[k2] = {id = 30}
				local v_go2 = setmetatable({id = "dead"}, {__gc = function() vGo2Finalized = true end})
				E_go2[k2] = v_go2
				V_go2[1] = v_go2
				return E_go2
			`)
			if err != nil {
				t.Fatal(err)
			}
			runtime.KeepAlive(eGo)
		}()
		got, err := g.DoString("collectgarbage() return seenPending, V_go2[1], vGo2Finalized")
		if err != nil {
			t.Fatal(err)
		}
		if got[0] != mkInt(60) {
			t.Fatalf("shared pending finalizer: want sum 60, got %v", got[0])
		}
		if !got[1].IsNil() || !got[2].Truthy() {
			t.Fatalf("dead Go-held weak table leaked into m.pending: V_go2[1]=%v finalized=%v", got[1], got[2])
		}

		eGo3, err := g.DoString(`
			resurrected3 = nil
			seenPending3 = nil
			local E_go3 = setmetatable({}, {__mode = "k"})
			local k3 = setmetatable({}, {__gc = function(self)
				local a, b, c = E1[self], E2[self], E3[self]
				seenPending3 = (a and a.id or 0) + (b and b.id or 0) + (c and c.id or 0)
				resurrected3 = self
			end})
			E1[k3] = {id = 100}
			E2[k3] = {id = 200}
			E3[k3] = {id = 300}
			E_go3[k3] = {id = 400}
			return E_go3
		`)
		if err != nil {
			t.Fatal(err)
		}
		got, err = g.DoString("collectgarbage() collectgarbage() return seenPending3, resurrected3")
		if err != nil {
			t.Fatal(err)
		}
		eGoTab, _ := eGo3[0].Table()
		vGo3 := eGoTab.RawGet(got[1])
		runtime.KeepAlive(eGo3)
		if got[0] != mkInt(600) {
			t.Fatalf("held E_go3 pending finalizer: want 600, got %v", got[0])
		}
		vGo3Tab, ok := vGo3.Table()
		if !ok || vGo3Tab.Get("id") != mkInt(400) {
			t.Fatalf("held E_go3 value not preserved: %v", vGo3)
		}
	})

	t.Run("shaped_weak_key_mixed_hash", func(t *testing.T) {
		g := New()
		defer g.Close()
		got, err := g.DoString(`
			S = setmetatable({a = {v = 1}, b = {v = 2}}, {__mode = "k"})
			local key = {}
			S2 = setmetatable({ref = key}, {__mode = "k"})
			E = setmetatable({}, {__mode = "k"})
			E[key] = {v = 9}
			return S, S2
		`)
		if err != nil {
			t.Fatal(err)
		}
		sTab, _ := got[0].Table()
		s2Tab, _ := got[1].Table()
		if !sTab.isShaped() || !s2Tab.isShaped() {
			t.Fatalf("expected shaped tables: S=%v S2=%v", sTab.isShaped(), s2Tab.isShaped())
		}
		if _, err := g.DoString(`
			collectgarbage()
			assert(S.a.v == 1 and S.b.v == 2)
			assert(E[S2.ref].v == 9)

			liveKey = {}
			M = setmetatable({a = {v = 1}, b = {v = 2}}, {__mode = "k"})
			M[{}] = {v = 3}
			M[liveKey] = {v = 4}
			collectgarbage()
			assert(M.a.v == 1 and M.b.v == 2 and M[liveKey].v == 4)
			local n = 0
			for _ in pairs(M) do n = n + 1 end
			assert(n == 3, n)
		`); err != nil {
			t.Fatal(err)
		}
	})
}
