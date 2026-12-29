package oboro

import (
	"cmp"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
	"weak"
)

type weakRef = weak.Pointer[hdr]

func weakOf(v Value) weakRef { return weak.Make((*hdr)(v.p)) }

func strong(w weakRef) Value { return Value{unsafe.Pointer(w.Value()), 0} }

func isRef(v Value) bool {
	switch v.kind() {
	case KTable, KLuaFn, KGoFn, KUserdata, KThread:
		return true
	}
	return false
}

type holdList struct {
	mu        sync.Mutex
	refs      []weakRef
	limit     int
	armed     bool
	quiet     int
	id        uint32
	mem       int64
	conv      int64
	hostAlloc atomic.Int64
}

var owners struct {
	mu   sync.RWMutex
	m    map[uint32]weak.Pointer[holdList]
	last uint32
}

func (h *holdList) number() uint32 {
	o := &owners
	o.mu.Lock()
	defer o.mu.Unlock()
	if h.id == 0 {
		if o.m == nil {
			o.m = map[uint32]weak.Pointer[holdList]{}
		}
		for {
			o.last = (o.last + 1) & (1<<24 - 1)
			if _, used := o.m[o.last]; o.last != 0 && !used {
				break
			}
		}
		h.id = o.last
		o.m[h.id] = weak.Make(h)
		runtime.AddCleanup(h, func(id uint32) {
			owners.mu.Lock()
			delete(owners.m, id)
			owners.mu.Unlock()
		}, h.id)
	}
	return h.id
}

func (t *Table) owner() uint32 { return uint32(t.own[0]) | uint32(t.own[1])<<8 | uint32(t.own[2])<<16 }

func (t *Table) setOwner(id uint32) { t.own = [3]uint8{uint8(id), uint8(id >> 8), uint8(id >> 16)} }

func (t *Table) billHost(n int64) {
	if n <= 0 {
		return
	}
	id := t.owner()
	if id == 0 {
		return
	}
	owners.mu.RLock()
	h := owners.m[id].Value()
	owners.mu.RUnlock()
	if h != nil {
		h.hostAlloc.Add(n)
	}
}

var goWeak atomic.Bool

func (h *holdList) note(v Value) {
	if !isRef(v) {
		return
	}
	if v.isTable() {
		if v.tab().held {
			return
		}
		v.tab().held = true
	}
	h.mu.Lock()
	h.refs = append(h.refs, weakOf(v))
	if len(h.refs) > h.limit {
		h.dedup()
	}
	h.mu.Unlock()
}

// dedup only removes duplicates; probing weak pointers during concurrent marking
// keeps dead objects alive for an extra cycle (internal_weak_runtime_makeStrongFromWeak).
func (h *holdList) dedup() {
	seen := make(map[weakRef]struct{}, len(h.refs))
	keep := h.refs[:0]
	for _, w := range h.refs {
		if _, dup := seen[w]; !dup {
			seen[w] = struct{}{}
			keep = append(keep, w)
		}
	}
	clear(h.refs[len(keep):])
	h.refs = keep
	h.limit = max(64, 2*len(keep))
	if len(keep) > 32 {
		h.sweepAfterGC()
	}
}

// gcMark carries a pointer field so the allocator does not share it with tiny objects.
type gcMark struct{ _ *gcMark }

func (h *holdList) sweepAfterGC() {
	if h.armed {
		return
	}
	h.armed = true
	runtime.AddCleanup(new(gcMark), func(w weak.Pointer[holdList]) {
		if h := w.Value(); h != nil {
			h.mu.Lock()
			if h.armed = false; h.quiet == 0 {
				h.compact()
			} else {
				h.sweepAfterGC()
			}
			h.mu.Unlock()
		}
	}, weak.Make(h))
}

// hush blocks concurrent sweepAfterGC weak dereferences while probing Go roots,
// preventing dead objects from appearing live due to makeStrongFromWeak.
func (h *holdList) hush(d int) {
	if h != nil {
		h.mu.Lock()
		h.quiet += d
		h.mu.Unlock()
	}
}

func (h *holdList) compact() {
	h.refs = slices.DeleteFunc(h.refs, func(w weakRef) bool { return w.Value() == nil })
	h.dedup()
}

func (h *holdList) alive() []Value {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.compact()
	var out []Value
	for _, w := range h.refs {
		if v := strong(w); v.p != nil {
			out = append(out, v)
		}
	}
	return out
}

func (g *State) hold(v Value) Value {
	if isRef(v) {
		c := &g.ext().gc
		if c.given == nil {
			c.given = &holdList{mem: g.limits.memory}
		}
		if v.isTable() && v.tab().owner() == 0 {
			v.tab().setOwner(c.given.number())
		}
		c.given.note(v)
	}
	return v
}

func (g *State) holdAll(vs []Value) []Value {
	for _, v := range vs {
		g.hold(v)
	}
	return vs
}

func holdFrom(t *Table, v Value) Value {
	if !isRef(v) || v.isTable() && v.tab().held {
		return v
	}
	owners.mu.RLock()
	h := owners.m[t.owner()].Value()
	owners.mu.RUnlock()
	if h == nil {
		return v
	}
	if v.isTable() {
		v.tab().setOwner(t.owner())
	}
	h.note(v)
	return v
}

func holdIn(g *State, v Value) Value {
	if g == nil {
		return v
	}
	return g.hold(v)
}

func child(g *State, t *Table, v Value) Value {
	if g == nil {
		return holdFrom(t, v)
	}
	return v
}

type finEntry struct {
	v    Value
	w    weakRef
	addr uintptr
	seq  uint64
}

func (e *finEntry) get() Value {
	if e.v.p != nil {
		return e.v
	}
	return strong(e.w)
}

type lostList struct {
	mu sync.Mutex
	vs []Value
}

func (l *lostList) put(v Value) {
	l.mu.Lock()
	l.vs = append(l.vs, v)
	l.mu.Unlock()
}

func (l *lostList) take() []Value {
	l.mu.Lock()
	defer l.mu.Unlock()
	vs := l.vs
	l.vs = nil
	return vs
}

func (e *finEntry) loosen(l *lostList) {
	switch e.v.kind() {
	case KTable:
		runtime.SetFinalizer(e.v.tab(), func(t *Table) { l.put(mkTable(t)) })
	case KUserdata:
		runtime.SetFinalizer(e.v.ud(), func(u *userdata) { l.put(mkUD(u)) })
	default:
		return
	}
	e.w, e.v = weakOf(e.v), Value{}
}

func (e *finEntry) tighten() {
	if e.v.p != nil {
		return
	}
	switch v := strong(e.w); v.kind() {
	case KTable:
		runtime.SetFinalizer(v.tab(), nil)
		e.v = v
	case KUserdata:
		runtime.SetFinalizer(v.ud(), nil)
		e.v = v
	}
}

func (c *gcState) takeFin(m *marker) (unreached []finEntry) {
	live := make([]finEntry, 0, len(c.fin))
	for _, e := range c.fin {
		v := e.get()
		if v.p == nil {
			continue
		}
		if m.dead(v) {
			unreached = append(unreached, e)
		} else {
			live = append(live, e)
		}
	}
	c.fin = live
	return unreached
}

func (c *gcState) takeLost(fin []finEntry) []finEntry {
	for _, v := range c.lost.take() {
		if v.isTable() {
			v.tab().held = false
		}
		addr := uintptr(v.p)
		fin = append(fin, finEntry{v: v, addr: addr, seq: c.has[addr]})
	}
	return fin
}

func byOrder(es []finEntry) []finEntry {
	slices.SortFunc(es, func(a, b finEntry) int { return cmp.Compare(a.seq, b.seq) })
	return es
}

func (c *gcState) sortFin(m *marker, unreached []finEntry) (fin, dead []finEntry) {
	fin = c.fin
	if c.lost != nil {
		dead = c.takeLost(nil)
	}
	for _, e := range unreached {
		v := e.get()
		if v.p == nil {
			continue
		}
		if !m.dead(v) {
			if e.v.p != nil {
				if c.lost == nil {
					c.lost = &lostList{}
				}
				e.loosen(c.lost)
			}
			fin = append(fin, e)
			continue
		}
		e.tighten()
		e.v = v
		dead = append(dead, e)
	}
	return byOrder(fin), byOrder(dead)
}

func (c *gcState) gather() []finEntry {
	fin := make([]finEntry, 0, len(c.fin))
	for _, e := range c.fin {
		if e.tighten(); e.v.p != nil {
			fin = append(fin, e)
		}
	}
	if c.lost == nil {
		return fin
	}
	for end := time.Now().Add(lostWait); ; time.Sleep(50 * time.Microsecond) {
		if fin = c.takeLost(fin); len(fin)+len(c.due) >= len(c.has) || time.Now().After(end) {
			return byOrder(fin)
		}
	}
}

const lostWait = time.Second

func (m *marker) markHeld(c *gcState, fin []finEntry) {
	given := m.given(c)
	if len(given) == 0 {
		return
	}
	if d := m.reach(given); m.matters(d, fin) && c.due2ask() {
		h := m.hide(d, given, fin)
		clear(given)
		d, m.work, m.eph, m.pending = nil, nil, nil, nil //nolint:ineffassign // drop references before GC
		c.given.hush(1)
		runtime.GC()
		c.given.hush(-1)
		n := len(given)
		given = h.show()
		runtime.KeepAlive(fin)
		runtime.KeepAlive(m.weak)
		c.asked(len(given) < n)
		for i := range fin {
			h.settle(&fin[i])
		}
		for i := range c.fin {
			h.settle(&c.fin[i])
		}
		for _, t := range m.weak {
			if t.weak == 1 {
				m.eph = append(m.eph, t)
			}
		}
	}
	for _, v := range given {
		m.add(v)
	}
	m.run()
}

func (c *gcState) due2ask() bool {
	if c.full || c.skip == 0 {
		return true
	}
	c.skip--
	return false
}

func (c *gcState) asked(found bool) {
	if found {
		c.gap = 0
	} else {
		c.gap = min(2*c.gap+1, 15)
	}
	c.skip = c.gap
}

func (m *marker) given(c *gcState) (out []Value) {
	seen := map[unsafe.Pointer]bool{}
	for _, v := range c.given.alive() {
		if m.dead(v) && !seen[v.p] {
			seen[v.p] = true
			out = append(out, v)
		}
	}
	return out
}

func (m *marker) reach(vs []Value) map[unsafe.Pointer]Value {
	probe := &marker{epoch: m.epoch, seen: maps.Clone(m.seen), trail: true}
	if len(m.pending) > 0 {
		probe.pending = make(map[unsafe.Pointer][]Value, len(m.pending))
		for k, v := range m.pending {
			probe.pending[k] = slices.Clip(v)
		}
	}
	for _, v := range vs {
		probe.add(v)
	}
	probe.run()
	d := make(map[unsafe.Pointer]Value, len(probe.marks))
	for _, p := range probe.marks {
		d[p] = Value{p, 0}
		if (*hdr)(p).kind != KGoFn {
			*markOf(p) = m.epoch - 1
		}
	}
	return d
}

func (m *marker) matters(d map[unsafe.Pointer]Value, fin []finEntry) bool {
	for i := range fin {
		if _, ok := d[fin[i].get().p]; ok {
			return true
		}
	}
	for _, t := range m.weak {
		if t.weak&2 != 0 {
			for _, e := range t.arr {
				if _, ok := d[e.p]; ok && e.kind() != KString {
					return true
				}
			}
		}
		if t.weak&2 != 0 {
			for _, v := range t.slots() {
				if _, ok := d[v.p]; ok && v.kind() != KString {
					return true
				}
			}
		}
		for _, n := range t.nodes() {
			if n.val.p == nil {
				continue
			}
			if _, ok := d[n.key.p]; ok && t.weak&1 != 0 && n.key.kind() != KString {
				return true
			}
			if _, ok := d[n.val.p]; ok && t.weak&2 != 0 && n.val.kind() != KString {
				return true
			}
		}
	}
	return false
}

// hidden temporarily clears internal references to given objects before runtime.GC
// so Go GC detects cycles held only within Lua. Finalizers keep unreachable
// objects alive in Go's finalizer queue (then keep), making raw addresses valid
// to restore without waiting for the finalizer goroutine to run.
type hidden struct {
	keep *lostList
	at   []hiddenRef
	ask  []hiddenObj
	idx  map[uintptr]int32
}

// hiddenRef stores a field address rather than a pointer because the field may
// live inline inside an object kept alive by finalizers, weak tables, or fin.
type hiddenRef struct {
	addr uintptr
	i    int32
}

type hiddenObj struct {
	w    weakRef
	addr uintptr
	obj  Value
}

func (m *marker) hide(d map[unsafe.Pointer]Value, given []Value, fin []finEntry) *hidden {
	k := &lostList{}
	h := &hidden{keep: k, idx: map[uintptr]int32{}}
	var pinned []Value
	for _, v := range given {
		switch v.kind() {
		case KTable:
			runtime.SetFinalizer(v.tab(), nil)
			runtime.SetFinalizer(v.tab(), func(p *Table) { k.put(mkTable(p)) })
		case KUserdata:
			runtime.SetFinalizer(v.ud(), nil)
			runtime.SetFinalizer(v.ud(), func(p *userdata) { k.put(mkUD(p)) })
		case KLuaFn:
			runtime.SetFinalizer(v.lfn(), nil)
			runtime.SetFinalizer(v.lfn(), func(p *closure) { k.put(mkLua(p)) })
		case KThread:
			runtime.SetFinalizer(v.thr(), nil)
			runtime.SetFinalizer(v.thr(), func(p *Thread) { k.put(mkThread(p)) })
		default: // KGoFn may be slab-allocated, so SetFinalizer cannot be used on it
			h.ask = append(h.ask, hiddenObj{w: weakOf(v)})
			continue
		}
		pinned = append(pinned, v)
		h.idx[uintptr(v.p)] = int32(len(h.ask))
		h.ask = append(h.ask, hiddenObj{w: weakOf(v), addr: uintptr(v.p)})
	}
	if len(pinned) < len(given) {
		// Only hide pointers inside objects reachable from finalizer-pinned roots;
		// objects reachable solely from KGoFn may be freed during runtime.GC().
		d = m.reach(pinned)
	}
	for _, v := range d {
		h.inside(v)
	}
	for _, t := range m.weak {
		h.inside(mkTable(t))
	}
	for i := range fin {
		h.value(&fin[i].v)
	}
	return h
}

func (h *hidden) ref(p *unsafe.Pointer) {
	if i, ok := h.idx[uintptr(*p)]; ok {
		h.at = append(h.at, hiddenRef{uintptr(unsafe.Pointer(p)), i})
		*p = nil
	}
}

func (h *hidden) value(v *Value) {
	if v.p != nil {
		h.ref(&v.p)
	}
}

func (h *hidden) values(vs []Value) {
	for i := range vs {
		h.value(&vs[i])
	}
}

func (h *hidden) inside(v Value) {
	switch v.kind() {
	case KTable:
		t := v.tab()
		h.ref((*unsafe.Pointer)(unsafe.Pointer(&t.meta)))
		if !t.raw {
			h.values(t.arr)
		}
		h.values(t.slots())
		ns := t.nodes()
		for i := range ns {
			h.value(&ns[i].key)
			h.value(&ns[i].val)
		}
	case KLuaFn:
		for _, u := range v.lfn().ups() {
			if u != nil && u.v != nil {
				h.value(u.v)
			}
		}
	case KGoFn:
		h.values(v.gfn().ups)
	case KUserdata:
		u := v.ud()
		h.ref((*unsafe.Pointer)(unsafe.Pointer(&u.meta)))
		h.values(u.uvs())
	case KThread:
		t := v.thr()
		h.values(t.stack)
		h.value(&t.hook)
		h.value(&t.err)
		h.ref((*unsafe.Pointer)(unsafe.Pointer(&t.parent)))
		for i := range t.frames {
			h.ref((*unsafe.Pointer)(unsafe.Pointer(&t.frames[i].cl)))
		}
	}
}

func (h *hidden) show() (held []Value) {
	for i := range h.ask {
		o := &h.ask[i]
		if o.obj = strong(o.w); o.obj.p != nil {
			held = append(held, o.obj)
			switch v := o.obj; v.kind() {
			case KTable:
				runtime.SetFinalizer(v.tab(), nil)
			case KUserdata:
				runtime.SetFinalizer(v.ud(), nil)
			case KLuaFn:
				runtime.SetFinalizer(v.lfn(), nil)
			case KThread:
				runtime.SetFinalizer(v.thr(), nil)
			}
			continue
		}
		if o.addr != 0 {
			o.obj.p = pointerAt(o.addr)
			if o.obj.isTable() {
				o.obj.tab().held = false
			}
		}
	}
	for _, r := range h.at {
		*(*unsafe.Pointer)(pointerAt(r.addr)) = h.ask[r.i].obj.p
	}
	runtime.KeepAlive(h.ask)
	runtime.KeepAlive(h.keep)
	return held
}

func pointerAt(addr uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&addr)) }

func (h *hidden) settle(e *finEntry) {
	if i, ok := h.idx[e.addr]; ok {
		e.v, e.w = h.ask[i].obj, weakRef{}
	}
}

// SetMetatable sets m as the metatable of t and registers __gc and __mode tracking.
func (g *State) SetMetatable(t, m *Table) {
	if t == nil {
		return
	}
	t.SetMetatable(m)
	g.gcTrack(mkTable(t), m)
}

// SetMetatable sets m as the metatable of t. Use State.SetMetatable to enable __gc.
func (t *Table) SetMetatable(m *Table) {
	if t == nil {
		return
	}
	t.meta, t.weak = m, 0
	if m == nil {
		return
	}
	if mode := m.getStr(&strObj{hdr: hdr{KString}, s: "__mode"}); mode.isStr() {
		if strings.Contains(cStr(mode.str()), "k") {
			t.weak |= 1
		}
		if strings.Contains(cStr(mode.str()), "v") {
			t.weak |= 2
		}
		if t.weak != 0 {
			goWeak.Store(true)
		}
	}
}
