package oboro

import (
	"math"
	"os"
	"time"
)

type strTab struct {
	base  *strTab
	slots []*strObj
	n     int
	spare []strObj
}

const (
	strTabInit = 64
	strBlock   = 16
)

func (t *strTab) lookupHash(s string, h uint32) *strObj {
	if b := t.base; b != nil {
		mask := uint32(len(b.slots) - 1)
		for i := h & mask; b.slots[i] != nil; i = (i + 1) & mask {
			if p := b.slots[i]; p.hash == h && p.s == s {
				return p
			}
		}
	}
	if t.slots == nil {
		return nil
	}
	mask := uint32(len(t.slots) - 1)
	for i := h & mask; t.slots[i] != nil; i = (i + 1) & mask {
		if p := t.slots[i]; p.hash == h && p.s == s {
			return p
		}
	}
	return nil
}

func (g *State) intern(s string) *strObj {
	t := &g.strings
	key := strObj{s: s}
	h := strHash(&key)
	if b := t.base; b != nil {
		mask := uint32(len(b.slots) - 1)
		for i := h & mask; b.slots[i] != nil; i = (i + 1) & mask {
			if p := b.slots[i]; p.hash == h && p.s == s {
				return p
			}
		}
	}
	if t.slots == nil {
		t.slots = make([]*strObj, strTabInit)
		g.noteAlloc(int64(strTabInit) * ptrBytes)
	}
	mask := uint32(len(t.slots) - 1)
	i := h & mask
	for ; t.slots[i] != nil; i = (i + 1) & mask {
		if p := t.slots[i]; p.hash == h && p.s == s {
			return p
		}
	}
	if len(t.spare) == 0 {
		t.spare = make([]strObj, strBlock)
		g.noteAlloc(int64(strBlock) * strObjBytes)
	}
	p := &t.spare[0]
	t.spare = t.spare[1:]
	p.kind, p.hash, p.s = KString, h, s
	t.slots[i] = p
	g.noteAlloc(int64(len(s)))
	if t.n++; t.n > len(t.slots)/4*3 {
		t.grow()
		g.noteAlloc(int64(len(t.slots)) * ptrBytes)
	}
	return p
}

func (t *strTab) grow() {
	old := t.slots
	t.slots = make([]*strObj, 2*len(old))
	mask := uint32(len(t.slots) - 1)
	for _, p := range old {
		if p == nil {
			continue
		}
		i := p.hash & mask
		for t.slots[i] != nil {
			i = (i + 1) & mask
		}
		t.slots[i] = p
	}
}

func newState(base bool) *State {
	w := shared()
	if base {
		return emptyState(w, copyLib(w.globals))
	}
	return emptyState(w, newTable(0, 64))
}

func emptyState(w *template, globals *Table) *State {
	g := &State{
		budget:  math.MaxInt64,
		stdout:  os.Stdout,
		memNext: math.MaxInt64,
		seed:    uint64(time.Now().UnixNano()),
	}
	if w != nil {
		g.strings.base, g.mmNames = w.strings, w.mmNames
	} else {
		for i, s := range mmNameList {
			g.mmNames[i] = g.intern(s)
		}
	}
	L := &Thread{hdr: hdr{KThread}, status: tsRunning, g: g}
	L.initThread(g, 64)
	g.main, g.cur = L, L
	g.registry = newTable(2, 8)
	g.globals = globals
	g.registry.setInt(L, 1, mkThread(L))
	g.registry.setInt(L, 2, mkTable(g.globals))
	g.registry.setStr(L, g.intern("_LOADED"), mkTable(newTable(0, 16)))
	return g
}

func mkGoFn(name string, f GoFn, ups ...Value) Value {
	return mkGo(&goFunc{hdr: hdr{KGoFn}, name: name, fn: f, ups: ups})
}

type libFn struct {
	name string
	fn   GoFn
}

func (L *Thread) newLib(fs []libFn) *Table {
	t := newTable(0, len(fs))
	L.setFns(t, fs)
	return t
}

func (L *Thread) setFns(t *Table, fs []libFn) {
	fns := make([]goFunc, len(fs))
	for i := range fs {
		f := &fns[i]
		f.kind, f.name, f.fn = KGoFn, fs[i].name, fs[i].fn
		t.setStr(L, L.g.intern(f.name), mkGo(f))
	}
}

func (L *Thread) setGlobal(name string, v Value) {
	L.g.globals.setStr(L, L.g.intern(name), v)
}
