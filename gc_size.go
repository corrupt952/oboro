package oboro

import (
	"math/bits"
	"runtime"
	"sort"
	"sync"
	"unsafe"
)

// Hysteresis so Go runtime overhead does not perturb collectgarbage("count").
const useSlack = 64 << 10

type useCount struct {
	adj  int64
	rest int64
	set  bool
	live int64
	at   usePoint
}

// usePoint identifies a collectgarbage call site using raw addresses to avoid retaining objects.
type usePoint struct {
	th, cl    uintptr
	frame, pc int
	budget    int64
}

func (L *Thread) usePoint() (p usePoint, f *frame) {
	i := len(L.frames) - 2
	if i < 1 || L.frames[i].cl == nil {
		return p, nil
	}
	f = &L.frames[i]
	return usePoint{uintptr(unsafe.Pointer(L)), uintptr(unsafe.Pointer(f.cl)), i, L.framePC(f), int64(L.g.budget)}, f
}

// budget decreases by exactly 1 iff no calls or loops ran between count calls.
func (u *useCount) still(L *Thread) bool {
	p, f := L.usePoint()
	a := u.at
	if f == nil || a.th != p.th || a.cl != p.cl || a.frame != p.frame || a.pc >= p.pc || a.budget-p.budget != 1 {
		return false
	}
	for _, i := range f.cl.p.Code[a.pc+1 : p.pc] {
		switch i.op() {
		case opMove, opLoadI, opLoadK, opLoadNil, opLoadBool, opGetUp, opGetGlobal, opGetField:
		default:
			return false
		}
	}
	return true
}

func (u *useCount) from(heap uint64) uint64 { return uint64(max(0, int64(heap)+u.adj)) }

func heapInUse() (heap, total uint64) {
	var m runtime.MemStats
	n, _ := runtime.ThreadCreateProfile(nil)
	for range 100 {
		runtime.ReadMemStats(&m)
		k := n
		if n, _ = runtime.ThreadCreateProfile(nil); n == k {
			break
		}
	}
	return m.HeapAlloc - min(m.HeapAlloc, uint64(n)*goThreadBytes), m.TotalAlloc
}

// goThreadBytes is measured per-OS-thread heap overhead from runtime.allocm (go1.27).
const goThreadBytes = 2048 + 2*480 + 2*1152

func (g *State) liveBytes(L *Thread) int64 {
	c := &g.ext().gc
	m := c.newMarker()
	m.size = newUseSize()
	m.roots(g, L)
	for i := range c.fin {
		m.add(c.fin[i].get())
	}
	m.run()
	if len(m.given(c)) > 0 {
		c.given.hush(1)
		runtime.GC()
		c.given.hush(-1)
		for _, v := range m.given(c) {
			m.add(v)
		}
		m.run()
	}
	for _, t := range m.weak { // strings in weak tables are value types and remain alive
		for _, v := range t.arr {
			m.addStr(v)
		}
		for i, v := range t.slots() {
			if v.p != nil {
				m.addStr(mkStrObj(t.shape().keys[i]))
				m.addStr(v)
			}
		}
		for i, ns := 0, t.nodes(); i < len(ns); i++ {
			if ns[i].val.p != nil {
				m.addStr(ns[i].key)
				m.addStr(ns[i].val)
			}
		}
	}
	return m.size.sum + g.strings.bytes(m.size)
}

func (u *useCount) settle(live, heap int64) {
	if r := heap - live; !u.set || r-u.rest > useSlack || u.rest-r > useSlack {
		u.rest, u.set = r, true
	}
	u.live, u.adj = live, live+u.rest-heap
}

func (m *marker) addStr(v Value) {
	if v.isStr() {
		m.add(v)
	}
}

type useSize struct {
	sum    int64
	protos map[*proto]struct{}
	*sizeClasses
}

type sizeClasses struct {
	byWord [129]uint16
	class  []uint32
}

func newUseSize() *useSize {
	return &useSize{protos: map[*proto]struct{}{}, sizeClasses: readSizeClasses()}
}

var readSizeClasses = sync.OnceValue(func() *sizeClasses {
	u := &sizeClasses{}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	for _, b := range m.BySize {
		if b.Size > 0 {
			u.class = append(u.class, b.Size)
		}
	}
	for i := 1; i < len(u.byWord); i++ {
		u.byWord[i] = uint16(u.class[sort.Search(len(u.class), func(j int) bool { return int(u.class[j]) >= i*8 })])
	}
	return u
})

// Go scan objects larger than 512B (64-bit) or 128B (32-bit) carry an 8-byte GC header.
func (u *sizeClasses) block(n int, scan bool) int64 {
	if scan && n > int(unsafe.Sizeof(uintptr(0)))*bits.UintSize {
		n += 8
	}
	if w := (n + 7) / 8; w < len(u.byWord) {
		return int64(u.byWord[w])
	}
	if i := sort.Search(len(u.class), func(j int) bool { return int(u.class[j]) >= n }); i < len(u.class) {
		return int64(u.class[i])
	}
	return (int64(n) + 8191) &^ 8191
}

func (u *useSize) add(v Value) {
	switch v.kind() {
	case KString:
		u.str(v.strObj())
	case KTable:
		u.table(v.tab())
	case KLuaFn:
		c := v.lfn()
		u.sum += u.block(int(unsafe.Sizeof(*c))+int(c.nup)*int(unsafe.Sizeof(uintptr(0))), true) +
			int64(c.nup)*u.block(int(unsafe.Sizeof(upval{})), true)
		u.proto(c.p)
	case KGoFn:
		f := v.gfn()
		u.sum += u.block(int(unsafe.Sizeof(*f)), true) + u.block(cap(f.ups)*int(valueSize), true)
	case KUserdata:
		d := v.ud()
		u.sum += u.block(int(unsafe.Sizeof(*d))+int(d.nuv)*int(valueSize), true)
	case KThread:
		t := v.thr()
		u.sum += u.block(int(unsafe.Sizeof(*t)), true) + u.block(cap(t.stack)*int(valueSize), true) +
			u.block(cap(t.frames)*int(unsafe.Sizeof(frame{})), true)
	}
}

func (u *useSize) str(s *strObj) {
	n := int(unsafe.Sizeof(*s))
	if d := uintptr(unsafe.Pointer(unsafe.StringData(s.s))) - uintptr(unsafe.Pointer(s)); d == uintptr(n) {
		u.sum += u.block(n+len(s.s), true)
		return
	}
	u.sum += u.block(n, true) + u.block(len(s.s), false)
}

func (u *useSize) table(t *Table) {
	self := uintptr(unsafe.Pointer(t))
	near := func(p unsafe.Pointer) bool {
		return uintptr(p)-self < unsafe.Sizeof(*t)+4*uintptr(valueSize)+4*nodeSize
	}
	n := int(unsafe.Sizeof(*t))
	if t.isShaped() {
		n = shapedSize(len(t.shape().keys))
	}
	if a := cap(t.arr) * int(valueSize); a > 0 {
		if near(unsafe.Pointer(unsafe.SliceData(t.arr))) {
			n += a
		} else {
			u.sum += u.block(a, !t.raw)
		}
	}
	if t.node != nil {
		if a := (int(t.mask) + 1) * int(nodeSize); near(t.node) {
			n += a
		} else {
			u.sum += u.block(a, true)
		}
	}
	u.sum += u.block(n, true)
}

func (u *useSize) proto(p *proto) {
	if p == nil {
		return
	}
	if _, ok := u.protos[p]; ok {
		return
	}
	u.protos[p] = struct{}{}
	u.sum += u.block(int(unsafe.Sizeof(*p)), true) + u.block(cap(p.Code)*8, false) + u.block(cap(p.K)*int(valueSize), true) +
		u.block(cap(p.Lines)*4, false) + u.block(cap(p.Locals)*int(unsafe.Sizeof(locVar{})), true) +
		u.block(cap(p.Upvals)*int(unsafe.Sizeof(upvalDesc{})), true)
	for _, q := range p.Protos {
		u.proto(q)
	}
}

func (t *strTab) bytes(u *useSize) int64 {
	n := int64(len(t.slots)) * int64(unsafe.Sizeof(uintptr(0)))
	for _, s := range t.slots {
		if s != nil {
			n += int64(unsafe.Sizeof(*s)) + u.block(len(s.s), false)
		}
	}
	return n
}

const (
	sizeScratchCap = 65536
	sizeSeenMax    = 16384
)

func (g *State) liveSize() int64 {
	var size int64
	x := g.ext()
	work := x.sizeWork[:0]
	trail := x.sizeTrail[:0]
	protos := x.sizeProtos[:0]
	seenOther := x.sizeSeen
	maxWork, maxProtos := 0, 0
	defer func() {
		for _, p := range trail {
			*markOf(p) = 0
		}
		clear(trail)
		if cap(trail) <= sizeScratchCap {
			x.sizeTrail = trail[:0]
		} else {
			x.sizeTrail = nil
		}
		clear(work[:maxWork])
		if cap(work) <= sizeScratchCap {
			x.sizeWork = work[:0]
		} else {
			x.sizeWork = nil
		}
		clear(protos[:maxProtos])
		if cap(protos) <= sizeScratchCap {
			x.sizeProtos = protos[:0]
		} else {
			x.sizeProtos = nil
		}
		if seenOther != nil {
			n := len(seenOther)
			clear(seenOther)
			if n <= sizeSeenMax {
				x.sizeSeen = seenOther
			} else {
				x.sizeSeen = nil
			}
		}
	}()
	markOther := func(p unsafe.Pointer) bool {
		if seenOther == nil {
			seenOther = make(map[unsafe.Pointer]struct{}, 32)
		}
		if _, ok := seenOther[p]; ok {
			return false
		}
		seenOther[p] = struct{}{}
		return true
	}
	pushWork := func(v Value) {
		work = append(work, v)
		if len(work) > maxWork {
			maxWork = len(work)
		}
	}
	add := func(v Value) {
		switch v.kind() {
		case KString:
			mp := markOf(v.p)
			if *mp == sizeMark || *mp == sharedMark {
				return
			}
			*mp = sizeMark
			trail = append(trail, v.p)
			size += int64(unsafe.Sizeof(strObj{})) + int64(len(v.str()))
		case KTable, KLuaFn, KUserdata, KThread:
			mp := markOf(v.p)
			if *mp == sizeMark || *mp == sharedMark {
				return
			}
			*mp = sizeMark
			trail = append(trail, v.p)
			pushWork(v)
		case KGoFn:
			if markOther(v.p) {
				pushWork(v)
			}
		}
	}
	addTable := func(t *Table) {
		if t != nil {
			add(mkTable(t))
		}
	}
	addThread := func(t *Thread) {
		if t != nil {
			add(mkThread(t))
		}
	}
	addTable(g.registry)
	addTable(g.globals)
	for _, m := range g.mt {
		addTable(m)
	}
	addThread(g.main)
	addThread(g.cur)
	for len(work) > 0 {
		v := work[len(work)-1]
		work = work[:len(work)-1]
		switch v.kind() {
		case KTable:
			t := v.tab()
			size += int64(unsafe.Sizeof(*t)) + int64(cap(t.arr))*16
			addTable(t.meta)
			for _, e := range t.arr {
				add(e)
			}
			for _, e := range t.slots() {
				size += int64(unsafe.Sizeof(e))
				add(e)
			}
			if ns := t.nodes(); len(ns) > 0 {
				size += int64(len(ns)) * int64(unsafe.Sizeof(node{}))
				for i := range ns {
					if !ns[i].val.isNil() {
						add(ns[i].key)
						add(ns[i].val)
					}
				}
			}
		case KLuaFn:
			c := v.lfn()
			size += int64(unsafe.Sizeof(*c)) + int64(len(c.ups()))*8
			for _, u := range c.ups() {
				if u == nil {
					continue
				}
				if markOther(unsafe.Pointer(u)) {
					size += int64(unsafe.Sizeof(*u))
					if u.v != nil {
						add(*u.v)
					}
				}
			}
			protos = append(protos[:0], c.p)
			if len(protos) > maxProtos {
				maxProtos = len(protos)
			}
			for len(protos) > 0 {
				p := protos[len(protos)-1]
				protos = protos[:len(protos)-1]
				if p == nil || !markOther(unsafe.Pointer(p)) {
					continue
				}
				size += int64(unsafe.Sizeof(*p)) + int64(len(p.Code))*12 + int64(len(p.K))*16 + int64(len(p.Shapes))*128
				for _, ks := range p.ShapeKeys {
					size += int64(len(ks)) * 16
				}
				for _, k := range p.K {
					add(k)
				}
				protos = append(protos, p.Protos...)
				if len(protos) > maxProtos {
					maxProtos = len(protos)
				}
			}
		case KGoFn:
			f := v.gfn()
			size += int64(unsafe.Sizeof(*f)) + int64(len(f.ups))*16
			for _, u := range f.ups {
				add(u)
			}
		case KUserdata:
			u := v.ud()
			uv := u.uvs()
			size += int64(unsafe.Sizeof(*u)) + int64(len(uv))*16
			addTable(u.meta)
			for _, e := range uv {
				add(e)
			}
			if ex, ok := u.data.(*ext); ok {
				for _, m := range ex.types {
					addTable(m)
				}
				for _, m := range ex.refs {
					addTable(m)
				}
			}
		case KThread:
			t := v.thr()
			size += int64(unsafe.Sizeof(*t)) + int64(len(t.stack))*16 + int64(cap(t.frames))*int64(unsafe.Sizeof(frame{}))
			end := t.top
			for i := range t.frames {
				f := &t.frames[i]
				if f.cl != nil {
					add(mkLua(f.cl))
					end = max(end, f.base+int32(f.cl.p.MaxStack))
				} else {
					end = max(end, f.top, f.base)
					if f.gf != nil {
						add(mkGo(f.gf))
					}
				}
			}
			for _, e := range t.stack[:min(int(end), len(t.stack))] {
				add(e)
			}
			add(t.hook)
			add(t.err)
			addThread(t.parent)
		}
	}
	return size
}
