package oboro

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const gcModelSrc = `
G, U, fin, res, resq = {}, {}, {}, {}, {}
V = setmetatable({}, {__mode = "v"})
K = setmetatable({}, {__mode = "k"})
KV = setmetatable({}, {__mode = "kv"})
E = setmetatable({}, {__mode = "k"})
local mt = {__gc = function(o)
	fin[o.id] = (fin[o.id] or 0) + 1
	if res[o.id] then res[o.id] = nil G[o.id] = o resq[#resq + 1] = o.id end
	if gcinfin then gcinfin() end
end}
local function index(o) V[o.id] = o K[o] = o.id KV[o] = o if eph then E[o] = {o} end end
function new(id, gc)
	local o = {id = id, l = {}}
	if gc then setmetatable(o, mt) end
	index(o) G[id] = o
end
function rearm(id) setmetatable(V[id], mt) end
function link(a, b) V[a].l[b] = V[b] end
function unlink(a, b) V[a].l[b] = nil end
function get(id) return V[id] end
function fun(id) local o = V[id] return function() return o end end
function thr(id) local o = V[id] return coroutine.wrap(function() while true do coroutine.yield(o) end end) end
function co(o) while true do coroutine.yield(o) end end
function throw(id) error(V[id]) end
function state(id)
	local o, s = V[id], fin[id] or 0
	if not o then return s, "V" end
	if o.id ~= id then return s, "id" end
	if K[o] ~= id then return s, "K" end
	if KV[o] ~= o then return s, "KV" end
	if eph and (not E[o] or E[o][1] ~= o) then return s, "E" end
	for k, c in pairs(o.l) do if c.id ~= k or V[k] ~= c then return s, "link " .. k end end
	return s
end
function revive()
	local function walk(o) index(o) for _, c in pairs(o.l) do walk(c) end end
	local q = resq resq = {}
	for _, id in ipairs(q) do walk(G[id]) end
	return table.unpack(q)
end
function scrub() local a, b, c, d, e, f, g, h, i, j, k, l, m, n, o, p, q, r, s, t = nil end
function collect() scrub() collectgarbage() end
`

type gcObj struct {
	gc, lost, res bool
	armed         int
	links         map[int]bool
}

type gcHolder struct {
	id   int
	kind string
	get  func() (Value, error)
}

type gcBox struct{ V Value }

type gcModel struct {
	g     *State
	r     *rand.Rand
	objs  []*gcObj
	roots map[int]bool
	boxes map[int]bool
	held  []*gcHolder
	log   []string
}

func (m *gcModel) do(src string) []Value {
	m.log = append(m.log, src)
	r, err := m.g.DoString(src)
	if err != nil {
		panic(fmt.Sprint(src, ": ", err))
	}
	return r
}

func (m *gcModel) walk(id int, seen map[int]bool) {
	if !seen[id] {
		seen[id] = true
		for c := range m.objs[id].links {
			m.walk(c, seen)
		}
	}
}

func (m *gcModel) reach() map[int]bool {
	seen := map[int]bool{}
	for id := range m.roots {
		m.walk(id, seen)
	}
	for id := range m.boxes {
		m.walk(id, seen)
	}
	for _, h := range m.held {
		m.walk(h.id, seen)
	}
	return seen
}

func (m *gcModel) mark() {
	seen := m.reach()
	for id, o := range m.objs {
		if !seen[id] {
			o.lost = true
		}
	}
}

func (m *gcModel) live() []int {
	var ids []int
	for id, o := range m.objs {
		if !o.lost {
			ids = append(ids, id)
		}
	}
	return ids
}

func (m *gcModel) check() error {
	for _, id := range m.live() {
		r, err := m.g.DoString(fmt.Sprintf("return state(%d)", id))
		if err != nil {
			return err
		}
		o := m.objs[id]
		want := 0
		if o.gc {
			want = o.armed - 1
			if o.res {
				want = o.armed
			}
		}
		if len(r) > 1 {
			return fmt.Errorf("object %d is alive but damaged: %s (gc calls %v)", id, r[1], r[0])
		}
		if n, _ := r[0].Int(); int(n) != want {
			return fmt.Errorf("object %d is alive: __gc ran %d times, want %d", id, n, want)
		}
	}
	for _, h := range m.held {
		if m.r.Intn(8) > 0 {
			continue
		}
		v, err := h.get()
		if err != nil {
			return err
		}
		tb, ok := v.Table()
		if !ok {
			return fmt.Errorf("holder %s of %d: got %s", h.kind, h.id, v)
		}
		if n, _ := tb.Get("id").Int(); int(n) != h.id {
			return fmt.Errorf("holder %s of %d: id %d", h.kind, h.id, n)
		}
	}
	return nil
}

func (m *gcModel) settle() error {
	var bad string
	for i := range 60 {
		m.do("collect()")
		runtime.GC()
		if i > 5 {
			time.Sleep(time.Millisecond)
		}
		bad = ""
		f, _ := m.g.Get("fin").Table()
		again := map[int]bool{}
		q, _ := m.g.Get("resq").Table()
		for _, v := range q.All() {
			id, _ := v.Int()
			m.walk(int(id), again)
		}
		for id, o := range m.objs {
			if n, _ := f.Get(id).Int(); o.lost && o.gc && int(n) != o.armed && !(again[id] && int(n) == o.armed-1) {
				bad = fmt.Sprintf("object %d is dead: __gc ran %d times, want %d", id, n, o.armed)
			}
		}
		if bad == "" && i > 1 {
			break
		}
	}
	if bad != "" {
		return fmt.Errorf("%s", bad)
	}
	for _, v := range m.do("return revive()") {
		id, _ := v.Int()
		m.roots[int(id)] = true
	}
	f, _ := m.g.Get("fin").Table()
	for id := range m.reach() {
		if o := m.objs[id]; o.lost {
			n, _ := f.Get(id).Int()
			o.lost, o.res = false, int(n) == o.armed
		}
	}
	return nil
}

func must1[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func (m *gcModel) hold(id int) {
	g := m.g
	h := &gcHolder{id: id}
	call := func(fn string) Value {
		r, err := g.Call(g.Get(fn), id)
		if err != nil {
			panic(err)
		}
		return r[0]
	}
	fnGet := func(f Function) func() (Value, error) {
		return func() (Value, error) {
			r, err := f.Call()
			if err != nil {
				return Nil, err
			}
			return r[0], nil
		}
	}
	switch m.r.Intn(24) {
	case 0:
		v := call("get")
		h.kind, h.get = "Value", func() (Value, error) { return v, nil }
	case 1:
		tb, _ := call("get").Table()
		h.kind, h.get = "Table", func() (Value, error) { return tb.Value(), nil }
	case 2:
		var f Function
		if err := g.Convert(call("fun"), &f); err != nil {
			panic(err)
		}
		h.kind, h.get = "Function", fnGet(f)
	case 3:
		var f func() Value
		if err := g.Convert(call("fun"), &f); err != nil {
			panic(err)
		}
		h.kind, h.get = "func", func() (Value, error) { return f(), nil }
	case 4:
		c, err := g.NewCoroutine(g.Get("co"))
		if err != nil {
			panic(err)
		}
		if _, err = c.Resume(call("get")); err != nil {
			panic(err)
		}
		h.kind, h.get = "Coroutine", func() (Value, error) {
			r, err := c.Resume()
			if err != nil {
				return Nil, err
			}
			return r[0], nil
		}
	case 5:
		_, err := g.Call(g.Get("throw"), id)
		e := err.(*Error)
		h.kind, h.get = "Error", func() (Value, error) { return e.Value, nil }
	case 6:
		var s struct{ V Value }
		tb := g.NewTable()
		if err := tb.Set("v", call("get")); err != nil {
			panic(err)
		}
		if err := g.Convert(tb.Value(), &s); err != nil {
			panic(err)
		}
		h.kind, h.get = "struct", func() (Value, error) { return s.V, nil }
	case 7:
		tb := g.NewTable()
		if err := tb.Set(1, call("get")); err != nil {
			panic(err)
		}
		h.kind, h.get = "in table", func() (Value, error) { return tb.Get(1), nil }
	case 8:
		tb := g.NewTable()
		if err := tb.Set(call("get"), true); err != nil {
			panic(err)
		}
		var v Value
		for k := range tb.All() {
			v = k
		}
		h.kind, h.get = "All", func() (Value, error) { return v, nil }
	case 9:
		mt := g.NewTable()
		if err := mt.Set("o", call("get")); err != nil {
			panic(err)
		}
		tb := g.NewTable()
		g.SetMetatable(tb, mt)
		h.kind, h.get = "metatable", func() (Value, error) { return tb.Metatable().Get("o"), nil }
	case 10:
		var f Function
		if err := g.Convert(call("thr"), &f); err != nil {
			panic(err)
		}
		h.kind, h.get = "wrap", fnGet(f)
	default:
		keep := func(v Value) func() (Value, error) { return func() (Value, error) { return v, nil } }
		fn := func(f func() Value) func() (Value, error) {
			return func() (Value, error) { return f(), nil }
		}
		must := func(err error) {
			if err != nil {
				panic(err)
			}
		}
		k := m.r.Intn(15)
		h.kind = "path " + strconv.Itoa(k)
		src := func(body string) string { return fmt.Sprintf("local o = V[%d] ", id) + body }
		switch k {
		case 0:
			must(g.Set("reg", func(f func() Value) { h.get = fn(f) }))
			m.do(src("reg(function() return o end)"))
		case 1:
			s, err := Eval[struct{ F func() Value }](g, src("return {f = function() return o end}"))
			must(err)
			h.get = fn(s.F)
		case 2:
			_, err := g.DoString(src("error(setmetatable({o = o}, {__tostring = function() return 'x' end}))"))
			e := err.(*Error)
			h.get = func() (Value, error) { t, _ := e.Value.Table(); return t.Get("o"), nil }
		case 3:
			s, err := Eval[map[string]any](g, src("return {f = function() return o end}"))
			must(err)
			var f Function
			must(g.Convert(s["f"].(Value), &f))
			h.get = fnGet(f)
		case 4:
			must(g.Set("reg", func(L *Thread) int { h.get = keep(L.Arg(2)); return 0 }))
			m.do(src("reg(1, o)"))
		case 5:
			must(g.Set("reg", func(vs ...Value) { h.get = keep(vs[1]) }))
			m.do(src("reg(1, o)"))
		case 6:
			s, err := Eval[[]Value](g, src("return {1, o}"))
			must(err)
			h.get = keep(s[1])
		case 7:
			s, err := Eval[map[string]*Table](g, src("return {x = o}"))
			must(err)
			h.get = keep(s["x"].Value())
		case 8:
			c, err := g.NewCoroutine(must1(g.Load(src("coroutine.yield(1) coroutine.yield(o) while true do coroutine.yield(o) end"), "=c")))
			must(err)
			_, err = c.Resume()
			must(err)
			h.get = func() (Value, error) {
				r, err := c.Resume()
				if err != nil {
					return Nil, err
				}
				return r[0], nil
			}
		case 9:
			must(g.Set("reg", func(f Function) error { _, err := f.Call(); return fmt.Errorf("w: %w", err) }))
			_, err := g.DoString(src("reg(function() error(o) end)"))
			var e *Error
			if !errors.As(errors.Unwrap(err), &e) {
				panic(err)
			}
			for w := errors.Unwrap(error(e)); w != nil; w = errors.Unwrap(w) {
				if x, ok := w.(*Error); ok {
					e = x
				}
			}
			if e.Value.Type() == "table" {
				h.get = keep(e.Value)
			}
		case 10:
			v, err := GetIn[func() Value](g, must1(g.DoString(src("return {f = function() return o end}")))[0].tab(), "f")
			must(err)
			h.get = fn(v)
		case 11:
			v, err := Call1[func() func() Value](g, must1(g.Load(src("return function() return function() return o end end"), "=c")))
			must(err)
			h.get = fn(v())
		case 13:
			must(g.Set("reg", func(x *gcBox, v Value) { x.V = v; h.get = func() (Value, error) { return x.V, nil } }))
			u, err := g.ToRef(&gcBox{})
			must(err)
			must(g.Set("ubox", u))
			m.do(src("reg(ubox, o) ubox = nil"))
		case 14:
			x := &gcBox{}
			must(g.SetRef("ubox", x))
			m.do(src("ubox.v = o ubox = nil"))
			h.get = func() (Value, error) { return x.V, nil }
		case 12:
			x := &struct{ F func() Value }{}
			must(g.SetRef("ubox", x))
			m.do(src("ubox.f = function() return o end ubox = nil"))
			h.get = fn(func() Value { return x.F() })
		}
	}
	if err := g.Set("reg", nil); err != nil {
		panic(err)
	}
	if h.get == nil {
		return
	}
	m.log = append(m.log, fmt.Sprintf("-- hold %d as %s", id, h.kind))
	m.held = append(m.held, h)
}

func (m *gcModel) step() {
	ids := m.live()
	if len(ids) == 0 || len(ids) < 12 && m.r.Intn(4) == 0 {
		id := len(m.objs)
		o := &gcObj{gc: m.r.Intn(3) > 0, links: map[int]bool{}}
		if o.gc {
			o.armed = 1
		}
		m.objs = append(m.objs, o)
		m.roots[id] = true
		m.do(fmt.Sprintf("new(%d, %v)", id, o.gc))
		return
	}
	id := ids[m.r.Intn(len(ids))]
	o := m.objs[id]
	switch m.r.Intn(12) {
	case 0, 1:
		m.hold(id)
	case 2, 3:
		if n := len(m.held); n > 0 {
			i := m.r.Intn(n)
			m.log = append(m.log, fmt.Sprintf("-- drop %d as %s", m.held[i].id, m.held[i].kind))
			m.held[i] = m.held[n-1]
			m.held[n-1] = nil
			m.held = m.held[:n-1]
		}
	case 4, 5, 6:
		delete(m.roots, id)
		m.do(fmt.Sprintf("G[%d] = nil", id))
	case 7:
		if b := ids[m.r.Intn(len(ids))]; b < id {
			o.links[b] = true
			m.do(fmt.Sprintf("link(%d, %d)", id, b))
		}
	case 8:
		for b := range o.links {
			delete(o.links, b)
			m.do(fmt.Sprintf("unlink(%d, %d)", id, b))
			break
		}
	case 9:
		if o.gc && !o.res && m.r.Intn(2) == 0 {
			m.do(fmt.Sprintf("res[%d] = true", id))
		} else if o.gc && o.res {
			o.res = false
			o.armed++
			m.do(fmt.Sprintf("rearm(%d)", id))
		}
	case 10:
		if m.boxes[id] {
			delete(m.boxes, id)
			m.do(fmt.Sprintf("U[%d] = nil", id))
			break
		}
		m.log = append(m.log, fmt.Sprintf("-- box %d", id))
		m.boxes[id] = true
		r := m.do(fmt.Sprintf("return get(%d)", id))
		u, _ := m.g.Get("U").Table()
		var x any
		if v := r[0]; m.r.Intn(2) == 0 {
			x = func() Value { return v }
		} else {
			x, _ = m.g.ToRef(&gcBox{v})
		}
		if err := m.g.SetIn(u, id, x); err != nil {
			panic(err)
		}
	case 11:
		runtime.GC()
	}
}

func gcModelRun(seed int64, steps int) (log []string, err error) {
	m := &gcModel{g: New(), r: rand.New(rand.NewSource(seed)), roots: map[int]bool{}, boxes: map[int]bool{}}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
		log = m.log
	}()
	counts := map[int]int{}
	m.do(gcModelSrc)
	m.do("eph = " + strconv.FormatBool(os.Getenv("EPH") != ""))
	m.log = nil
	if m.r.Intn(3) == 0 {
		m.g.Set("gcinfin", func() { runtime.GC() })
	}
	for range steps {
		m.step()
		m.mark()
		if m.r.Intn(3) == 0 {
			m.do("collect()")
		}
		if err := m.check(); err != nil {
			return nil, err
		}
		if m.r.Intn(8) == 0 {
			if err := m.settle(); err != nil {
				return nil, err
			}
			if err := m.check(); err != nil {
				return nil, fmt.Errorf("after settle: %w", err)
			}
		}
	}
	m.do("res = {}")
	if m.r.Intn(2) == 0 {
		m.held = nil
		runtime.GC()
	}
	f, _ := m.g.Get("fin").Table()
	m.log = append(m.log, "-- Close")
	m.g.Close()
	for id := range m.objs {
		n, _ := f.Get(id).Int()
		counts[id] = int(n)
	}
	for id, o := range m.objs {
		if counts[id] != o.armed {
			return nil, fmt.Errorf("after Close: object %d: __gc ran %d times, want %d", id, counts[id], o.armed)
		}
	}
	runtime.KeepAlive(m)
	return nil, nil
}

func gcEnv(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

func TestGCModel(t *testing.T) {
	seed, bad := gcEnv("SEED", 1), 0
	n := gcEnv("ROUNDS", 100)
	steps := gcEnv("STEPS", 15)
	run := func(i int) {
		if log, err := gcModelRun(int64(seed+i), steps); err != nil {
			t.Errorf("seed %d: %v", seed+i, err)
			if bad++; bad <= gcEnv("SHOW", 1) {
				t.Log("\n" + strings.Join(log, "\n"))
			}
		}
	}
	if sec := gcEnv("SEC", 0); sec > 0 {
		end := time.Now().Add(time.Duration(sec) * time.Second)
		for n = 0; time.Now().Before(end); n++ {
			run(n)
		}
	} else {
		for i := range n {
			run(i)
		}
	}
	t.Logf("%d runs, %d bad", n, bad)
}
