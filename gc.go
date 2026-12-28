package oboro

import (
	"io"
	"os"
	"runtime"
	"runtime/metrics"
	"unsafe"
	"weak"
)

const gcSlice = 10000

type gcState struct {
	active, stopped, running, closed bool
	arms                             uint8
	full                             bool
	skip, gap                        uint8
	fin                              []finEntry
	due                              []finEntry
	has                              map[uintptr]uint64
	seq                              uint64
	given                            *holdList
	lost                             *lostList
	epoch                            uint16
	big                              []weak.Pointer[Thread]
	last, room                       int64
	heldBase, heldFrom               uint64
	use                              useCount
	params                           [6]int64
	paramsInit                       bool
}

var defaultGCParams = [6]int64{
	20,
	50,
	68,
	250,
	200,
	9600,
}

func (c *gcState) gcParams() *[6]int64 {
	if !c.paramsInit {
		c.params = defaultGCParams
		c.paramsInit = true
	}
	return &c.params
}

func allocBytes() int64 {
	s := [1]metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s[:])
	return int64(s[0].Value.Uint64())
}

func (c *gcState) hold() {
	heap, total := heapInUse()
	c.heldBase, c.heldFrom = c.use.from(heap), total
}

// held estimates usage while GC is stopped by adding allocations, since Go's GC keeps running.
func (c *gcState) held() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return c.heldBase + m.TotalAlloc - c.heldFrom
}

func (g *State) gcTrack(v Value, m *Table) {
	if m == nil {
		return
	}
	fin := !m.getStr(g.mmNames[mmGC]).isNil()
	if !fin && (v.kind() != KTable || v.tab().weak == 0) {
		return
	}
	x := g.ext()
	c := &x.gc
	if fin && !c.closed {
		if c.has == nil {
			c.has = map[uintptr]uint64{}
		}
		if _, ok := c.has[uintptr(v.p)]; !ok {
			c.seq++
			c.has[uintptr(v.p)] = c.seq
			c.fin = append(c.fin, finEntry{v: v, addr: uintptr(v.p), seq: c.seq})
		}
	}
	if !c.active {
		c.active = true
		c.last, c.room = allocBytes(), max(16<<20, heapBytes())
		if !x.limited {
			if x.sampleFn != nil && !x.finOn && g.budget > gcSlice {
				if d := x.sampleSlice - g.budget; d > 0 {
					x.sampleLeft -= d
				}
				n := min(int64(gcSlice), sampleBudget(x.sampleLeft))
				x.sampleSlice, g.budget = n, n
			} else {
				g.budget = min(g.budget, gcSlice)
			}
		}
	}
}

func (g *State) gcAuto(L *Thread, x *ext) {
	c := &x.gc
	if !c.active || c.stopped || c.running || c.closed {
		return
	}
	if len(c.due) > 0 {
		c.running = true
		defer func() { c.running = false }()
		g.callDue(L)
	} else if allocBytes()-c.last > c.room {
		g.collect(L)
	}
}

type marker struct {
	epoch   uint16
	seen    map[unsafe.Pointer]struct{}
	work    []Value
	eph     []*Table
	weak    []*Table
	pending map[unsafe.Pointer][]Value
	trail   bool
	marks   []unsafe.Pointer
	size    *useSize
}

func (m *marker) dead(v Value) bool {
	switch v.kind() {
	case KTable, KLuaFn, KGoFn, KUserdata, KThread:
		return !m.marked(v)
	}
	return false
}

func (m *marker) marked(v Value) bool {
	if v.kind() == KGoFn {
		_, ok := m.seen[v.p]
		return ok
	}
	e := *markOf(v.p)
	return e == m.epoch || e == sharedMark
}

func (m *marker) setMark(v Value) {
	if m.size != nil {
		m.size.add(v)
	}
	if v.kind() == KGoFn {
		m.seen[v.p] = struct{}{}
	} else {
		*markOf(v.p) = m.epoch
		if m.trail {
			m.marks = append(m.marks, v.p)
		}
	}
}

// markOf returns the mark field pointer without casting smaller objects to *strObj.
func markOf(p unsafe.Pointer) *uint16 {
	return (*uint16)(unsafe.Add(p, unsafe.Offsetof(strObj{}.mark)))
}

var _ = [1]struct{}{}[(unsafe.Offsetof(strObj{}.mark)^unsafe.Offsetof(Table{}.mark))|
	(unsafe.Offsetof(strObj{}.mark)^unsafe.Offsetof(closure{}.mark))|
	(unsafe.Offsetof(strObj{}.mark)^unsafe.Offsetof(userdata{}.mark))|
	(unsafe.Offsetof(strObj{}.mark)^unsafe.Offsetof(Thread{}.mark))]

func (m *marker) add(v Value) {
	k := v.kind()
	if k < KString || k == KLight {
		return
	}
	if m.marked(v) {
		return
	}
	m.setMark(v)
	if k != KString {
		m.work = append(m.work, v)
	}
}

func (m *marker) tab(t *Table) {
	if t != nil {
		m.add(mkTable(t))
	}
}

func (t *Table) nodes() []node {
	if t.node == nil {
		return nil
	}
	return unsafe.Slice((*node)(t.node), int(t.mask)+1)
}

func (m *marker) run() {
	for {
		if len(m.work) == 0 {
			n := len(m.eph)
			if n == 0 {
				return
			}
			t := m.eph[n-1]
			m.eph = m.eph[:n-1]
			for i, v := range t.slots() {
				if v.p != nil {
					m.add(mkStrObj(t.shape().keys[i]))
					m.add(v)
				}
			}
			ns := t.nodes()
			for i := range ns {
				n := &ns[i]
				if n.val.p == nil {
					continue
				}
				if m.dead(n.key) {
					if k := n.val.kind(); k >= KString && k != KLight && !m.marked(n.val) {
						if m.pending == nil {
							m.pending = map[unsafe.Pointer][]Value{}
						}
						m.pending[n.key.p] = append(m.pending[n.key.p], n.val)
					}
				} else {
					m.add(n.val)
				}
			}
			continue
		}
		v := m.work[len(m.work)-1]
		m.work = m.work[:len(m.work)-1]
		if len(m.pending) != 0 {
			if waiting, ok := m.pending[v.p]; ok {
				delete(m.pending, v.p)
				for _, e := range waiting {
					m.add(e)
				}
			}
		}
		switch v.kind() {
		case KTable:
			t := v.tab()
			m.tab(t.meta)
			if t.weak != 0 {
				m.weak = append(m.weak, t)
			}
			if t.weak&2 == 0 {
				for _, e := range t.arr {
					m.add(e)
				}
			}
			switch t.weak {
			case 1:
				m.eph = append(m.eph, t)
				continue
			case 3:
				continue
			}
			for i, v := range t.slots() {
				if v.p != nil {
					m.add(mkStrObj(t.shape().keys[i]))
					if t.weak == 0 {
						m.add(v)
					}
				}
			}
			ns := t.nodes()
			for i := range ns {
				n := &ns[i]
				if n.val.p == nil {
					continue
				}
				m.add(n.key)
				if t.weak == 0 {
					m.add(n.val)
				}
			}
		case KLuaFn:
			c := v.lfn()
			for _, u := range c.ups() {
				if u != nil && u.v != nil {
					m.add(*u.v)
				}
			}
		case KGoFn:
			for _, u := range v.gfn().ups {
				m.add(u)
			}
		case KUserdata:
			u := v.ud()
			m.tab(u.meta)
			for _, e := range u.uvs() {
				m.add(e)
			}
			switch x := u.data.(type) {
			case *ext:
				for _, t := range x.types {
					m.tab(t)
				}
				for _, t := range x.refs {
					m.tab(t)
				}
				m.tab(x.errMeta)
			case *ioState:
				m.add(x.input)
				m.add(x.output)
			}
		case KThread:
			m.thread(v.thr())
		}
	}
}

func (m *marker) thread(t *Thread) {
	end := t.top
	for i := range t.frames {
		f := &t.frames[i]
		if f.cl != nil {
			f.gf = nil // clear stale Go function pointer so Go GC can reclaim its captures
			m.add(mkLua(f.cl))
		} else if f.gf != nil {
			m.add(mkGo(f.gf))
		}
		if i == len(t.frames)-1 {
			if f.cl != nil {
				end = max(end, f.base+int32(f.cl.p.MaxStack))
				if r, ok := loopLive(t.g, f); ok {
					end = f.base + r
				}
			} else {
				end = max(f.top, f.base)
			}
		}
	}
	if len(t.frames) == 1 && t.status == tsSuspended {
		end = 2
	}
	if n := len(t.frames); n > 0 && t.frames[n-1].cl == nil && int(end) < len(t.stack) {
		clear(t.stack[end:])
	}
	for _, e := range t.stack[:min(int(end), len(t.stack))] {
		m.add(e)
	}
	m.add(t.hook)
	m.add(t.err)
	if t.parent != nil {
		m.add(mkThread(t.parent))
	}
}

func (m *marker) sweep(keys bool) {
	for _, t := range m.weak {
		if t.weak&2 != 0 {
			for i, e := range t.arr {
				if m.dead(e) {
					t.arr[i] = Value{}
				}
			}
		}
		if t.weak&2 != 0 {
			for i, vs := 0, t.slots(); i < len(vs); i++ {
				if m.dead(vs[i]) {
					vs[i] = Value{}
				}
			}
		}
		ns := t.nodes()
		for i := range ns {
			n := &ns[i]
			if n.val.p != nil && (t.weak&2 != 0 && m.dead(n.val) || keys && t.weak&1 != 0 && m.dead(n.key)) {
				n.val = Value{}
			}
			// Release dead keys; keep live keys so next can continue iteration.
			if keys && n.val.p == nil && n.key.kind() >= KString && n.key.kind() != KLight {
				if !m.marked(n.key) {
					n.key, n.h = Value{unsafe.Pointer(&hTomb), 0}, 0
				}
			}
		}
	}
}

const sizeMark = sharedMark - 1

func (c *gcState) newMarker() *marker {
	if c.epoch++; c.epoch >= sizeMark {
		c.epoch = 1
	}
	return &marker{epoch: c.epoch, seen: map[unsafe.Pointer]struct{}{}}
}

func (m *marker) roots(g *State, L *Thread) {
	g.refCursor = nil
	m.tab(g.registry)
	m.tab(g.globals)
	for _, t := range g.mt {
		m.tab(t)
	}
	for _, t := range [...]*Thread{g.main, g.cur, L} {
		if t != nil {
			m.add(mkThread(t))
		}
	}
}

func (g *State) collect(L *Thread) bool {
	c := &g.ext().gc
	if c.running || c.closed {
		return false
	}
	if !c.active && !goWeak.Load() {
		return true
	}
	c.running = true
	defer func() { c.running = false }()
	m := c.newMarker()
	m.roots(g, L)
	for i := range c.due {
		m.add(c.due[i].v)
	}
	m.run()
	var dead []finEntry
	fin := c.takeFin(m)
	m.markHeld(c, fin)
	m.sweep(false)
	c.fin, dead = c.sortFin(m, fin)
	for i := range dead {
		m.add(dead[i].v)
	}
	m.run()
	m.sweep(true)
	c.last, c.room = allocBytes(), max(16<<20, heapBytes())
	c.due = append(dead, c.due...)
	g.callDue(L)
	return true
}

// Entries stay in c.has until invoked so setmetatable cannot re-register them.
func (g *State) callDue(L *Thread) {
	x := g.ext()
	c := &x.gc
	if len(c.due) == 0 {
		return
	}
	if !x.finOn { // os.exit inside __gc may invoke Close reentrantly
		g.finEnter(x)
		defer g.finLeave(x)
	}
	for len(c.due) > 0 {
		if !c.closed && g.pressed(x) {
			return
		}
		x.finRun = 0
		last := len(c.due) - 1
		e := c.due[last]
		c.due[last] = finEntry{}
		c.due = c.due[:last]
		delete(c.has, e.addr)
		g.finalize(L, e.v)
		g.settle(x)
	}
	c.due = nil
}

func (g *State) finalize(L *Thread, v Value) {
	mt := L.metaOf(v)
	if mt == nil {
		return
	}
	f := mt.getStr(g.mmNames[mmGC])
	if f.isNil() {
		return
	}
	co := &Thread{hdr: hdr{KThread}, g: g, fin: true}
	co.initThread(g, 64)
	co.status, co.nGo, co.parent = tsRunning, L.nGo, L
	cur := g.cur
	g.cur = co
	defer func() { g.cur = cur }()
	co.push(f)
	co.push(v)
	if err := co.pcallAt(1, 0); err != nil {
		if w := g.ext().warn; w != nil && w.ups[0].falsy() {
			return
		}
		_, _ = io.WriteString(os.Stderr, "Lua warning: error in __gc ("+cStr(err.Error())+")\n")
	}
}

// Close runs all remaining __gc finalizers in reverse registration order.
// The State must not be used after Close returns.
func (g *State) Close() {
	x := g.ext()
	c := &x.gc
	c.closed = true
	if x.depth == 0 {
		g.arm(x)
		x.depth++
		defer func() { x.depth-- }()
	}
	fin := c.gather()
	c.fin = nil
	c.due = append(fin, c.due...)
	g.callDue(g.main)
	c.has = nil
	x.closeContexts()
}

const bigStack = 1024

// For an active L, call only from a Go function (execute reloads pointers on return).
func (g *State) shrink(L *Thread) {
	for ; L != nil; L = L.parent {
		L.trim()
	}
	c := &g.ext().gc
	keep := c.big[:0]
	for _, w := range c.big {
		if t := w.Value(); t != nil {
			if t.trim(); len(t.stack) >= bigStack {
				keep = append(keep, w)
			}
		}
	}
	clear(c.big[len(keep):])
	c.big = keep
}

const forgetEach = 8

// Frameless functions (select, table.unpack) can leave values above traced frames, so sweep periodically.
func (L *Thread) forget() {
	n := len(L.frames)
	f := &L.frames[n-1]
	live := int(max(f.top, f.base))
	if f.cl != nil {
		live = max(live, int(f.base)+int(f.cl.p.MaxStack), int(L.top))
	} else if n == 1 && L.status == tsSuspended {
		live = 2
	}
	end := max(live, int(L.top))
	if L == L.g.main && n == 1 {
		L.top = int32(live)
	}
	for i, fs := n, L.frames[:cap(L.frames)]; i < len(fs) && (fs[i].cl != nil || fs[i].gf != nil); i++ {
		f := &fs[i]
		e := max(f.top, f.base, f.base+f.nva)
		if f.cl != nil {
			e = max(e, f.base+int32(f.cl.p.MaxStack))
		}
		end = max(end, int(e))
		f.cl, f.gf = nil, nil
	}
	if L.skipped++; int(L.skipped)*forgetEach >= len(L.stack) {
		end, L.skipped = len(L.stack), 0
	}
	if end = min(end, len(L.stack)); end-live > 16 {
		clear(L.stack[live:end])
		return
	}
	for i := live; i < end; i++ { // element-wise clear avoids bulk write barrier overhead on short ranges
		if v := &L.stack[i]; v.p != nil {
			v.p = nil
		}
	}
}

func (L *Thread) trim() {
	live := 2
	need := 0
	for i := range L.frames {
		f := &L.frames[i]
		var end int
		if f.cl != nil {
			end = int(f.base) + int(f.cl.p.MaxStack)
		} else {
			end = int(max(f.top, f.base))
		}
		need = max(need, end, int(f.fn)+int(f.nret))
		if i == len(L.frames)-1 {
			if f.cl != nil { // while a Go function runs, L.top holds a prior call's value
				end = max(end, int(L.top))
			}
			live = max(live, end)
		}
	}
	need = max(need, live) + stackSlack
	live = min(live, len(L.stack))
	if n := len(L.stack); n >= bigStack && need < n/4 {
		L.moveStack(max(2*need, 256), live)
	} else {
		clear(L.stack[live:])
	}
	if n := len(L.frames); cap(L.frames) >= bigStack/4 && n < cap(L.frames)/4 {
		L.frames = append(make([]frame, 0, max(2*n, 32)), L.frames...)
		L.setBounds()
	} else {
		clear(L.frames[n:cap(L.frames)])
	}
}

func (L *Thread) fullGC() bool {
	c := &L.g.ext().gc
	c.full = true
	ok := L.g.collect(L)
	c.full = false
	if ok {
		L.g.shrink(L)
		live := L.g.liveBytes(L)
		runtime.GC()
		heap, _ := heapInUse()
		for range 20 {
			runtime.Gosched()
			before := heap
			if heap, _ = heapInUse(); heap == before {
				break
			}
		}
		L.g.ext().gc.use.settle(live, int64(heap))
	}
	return ok
}

func loopLive(g *State, f *frame) (int32, bool) {
	p := f.cl.p
	pc := f.pc
	if !g.atLoop && pc > 0 && (p.Code[pc-1].op() == opCall || p.Code[pc-1].op() == opTailCall) {
		return 0, false
	}
	found := false
	for j := int(pc); j < len(p.Code) && !found; j++ {
		found = p.Code[j].op() == opLoop && j+1+int(p.Code[j].sj()) == int(pc)
	}
	if !found {
		return 0, false
	}
	n := int32(p.NumParams)
	for i := range p.Locals {
		if l := &p.Locals[i]; l.StartPC <= pc && pc <= l.EndPC {
			n = max(n, int32(l.Reg)+1)
		}
	}
	return n, true
}
