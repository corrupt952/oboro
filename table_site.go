package oboro

import (
	"math/bits"
)

type tabSize struct {
	arr, node int32
	raw       bool
}

type tabSite struct {
	hint tabSize
	seen tabSize
	prev tabSize
	left int32
}

const (
	siteEvery = 7
	siteMax   = 512
	siteJump  = 32
	siteTop   = 1 << 24
	siteSized = 1 << 31
	shapeBit  = 1 << 15
)

func (g *State) newTableAt(code *instr, shapes []*shape) *Table {
	i := *code
	if b := i.b(); b&shapeBit != 0 {
		sh := shapes[b&^shapeBit]
		return g.newShapedAt(code, sh)
	}
	if i<<16>>32 != 0 {
		return g.newGrown(code, int(i.b()), int(i.c()))
	}
	return g.newSited(code)
}

func (g *State) newShapedAt(code *instr, sh *shape) *Table {
	d := code.d()
	if d == 0 {
		if len(g.sites) >= 65535 {
			g.noteAlloc(int64(shapedSize(len(sh.keys))))
			return newShaped(sh)
		}
		g.sites = append(g.sites, tabSite{})
		d = uint32(len(g.sites))
		*code = *code<<16>>16 | instr(d)<<48
	}
	st := &g.sites[d-1]
	if st.left > 0 {
		st.left--
		if st.hint.node > 0 {
			nh := max(len(sh.keys), int(st.hint.node))
			g.noteAlloc(tableAllocBytes(0, nh))
			return newTable(0, nh)
		}
		g.noteAlloc(int64(shapedSize(len(sh.keys))))
		return newShaped(sh)
	}
	st.hint = tabSize{node: min(st.prev.node, st.seen.node)}
	st.left = siteEvery
	st.prev, st.seen = st.seen, tabSize{}
	g.noteAlloc(int64(shapedSize(len(sh.keys))))
	t := newShaped(sh)
	t.site = d
	return t
}

func (g *State) newSited(code *instr) *Table {
	d := code.d()
	if d == 0 {
		if len(g.sites) >= 65535 {
			g.noteAlloc(tableBytes)
			return newTable(0, 0)
		}
		g.sites = append(g.sites, tabSite{})
		d = uint32(len(g.sites))
		*code = *code<<16>>16 | instr(d)<<48
	}
	st := &g.sites[d-1]
	if st.left > 0 {
		st.left--
		if st.hint == (tabSize{}) {
			g.noteAlloc(tableBytes)
			return &Table{hdr: hdr{KTable}}
		}
		if h := st.hint; h.arr == 0 && h.node <= 4 {
			g.noteAlloc(tableAllocBytes(0, int(h.node)))
			t := newTable(0, int(h.node))
			t.site = d | siteSized
			return t
		}
		// Defer hash allocation until the first key; store the hinted size in free for rehash.
		t := &Table{hdr: hdr{KTable}, site: d | siteSized, free: st.hint.node}
		c := int(min(st.hint.arr, siteMax))
		if c > 0 {
			if t.raw = st.hint.raw; t.raw {
				t.arr = makeRaw(nil, c)
			} else {
				t.arr = make([]Value, 0, c)
			}
		}
		g.noteAlloc(tableBytes + int64(c)*int64(valueSize))
		return t
	}
	st.hint = tabSize{min(st.prev.arr, st.seen.arr), min(st.prev.node, st.seen.node), st.prev.raw && st.seen.raw}
	if st.hint != (tabSize{}) {
		st.left = siteEvery
	} else if st.prev == (tabSize{}) && st.seen == (tabSize{}) {
		st.left = siteEvery / 2
	}
	st.prev, st.seen = st.seen, tabSize{}
	g.noteAlloc(tableBytes)
	return &Table{hdr: hdr{KTable}, site: d}
}

func (t *Table) grown(L *Thread) {
	if t.site&siteSized == 0 && L != nil && int(t.site) <= len(L.g.sites) {
		st := &L.g.sites[t.site-1]
		st.seen.raw = t.raw
		st.seen.arr = max(st.seen.arr, int32(min(cap(t.arr), siteTop)))
		if t.node != nil {
			st.seen.node = max(st.seen.node, int32(min(t.mask+1, siteMax)))
		}
	}
}

func (t *Table) limit() int {
	if t.site&siteSized == 0 {
		return cap(t.arr)
	}
	n := len(t.arr)
	if n == 0 && t.lim == 0 {
		return 0
	}
	return min(cap(t.arr), max(4, 1<<t.lim, 1<<bits.Len(uint(max(n, 1)-1))))
}

func (t *Table) jump(L *Thread) {
	n := len(t.arr)
	if t.site&siteSized == 0 || L == nil || n < siteMax {
		return
	}
	d := t.site &^ siteSized
	if int(d) > len(L.g.sites) {
		return
	}
	c := min(int(L.g.sites[d-1].hint.arr), n*siteJump)
	if c <= 2*n {
		return
	}
	oldCap := cap(t.arr)
	delta := int64(c-oldCap) * int64(valueSize)
	if L.g.limits.memory > 0 && delta >= 1<<16 {
		L.checkAlloc(delta)
	}
	if t.raw {
		t.arr = makeRaw(t.arr, c)
	} else {
		a := make([]Value, n, c)
		copy(a, t.arr)
		t.arr = a
	}
	L.g.noteAlloc(delta)
}

func (g *State) newGrown(code *instr, narr, nhash int) *Table {
	d := code.d()
	if d == 0 {
		if len(g.sites) >= 65535 {
			g.noteAlloc(tableAllocBytes(narr, nhash))
			return newTable(narr, nhash)
		}
		g.sites = append(g.sites, tabSite{})
		d = uint32(len(g.sites))
		*code = *code<<16>>16 | instr(d)<<48
	}
	st := &g.sites[d-1]
	if st.left > 0 {
		st.left--
		nh := max(nhash, int(st.hint.node))
		g.noteAlloc(tableAllocBytes(narr, nh))
		return newTable(narr, nh)
	}
	st.hint = tabSize{node: min(st.prev.node, st.seen.node)}
	st.left = siteEvery
	st.prev, st.seen = st.seen, tabSize{}
	g.noteAlloc(tableAllocBytes(narr, nhash))
	t := newTable(narr, nhash)
	t.site = d
	return t
}
