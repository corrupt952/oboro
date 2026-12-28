package oboro

import "sync"

// Standard library names and stateless Go functions are built once and shared
// read-only across States (which may run on separate goroutines). Functions
// with upvalues must be created per State because debug.setupvalue mutates them.

// sharedMark is reserved for shared strings and never used as a GC epoch.
const sharedMark = 1<<16 - 1

type template struct {
	strings *strTab
	mmNames [mmCount]*strObj
	globals *Table

	table, math, utf8, coroutine, os, debug *Table
}

var shared = sync.OnceValue(func() *template {
	g := emptyState(nil, newTable(0, 64))
	L := g.main
	g.registry.setStr(L, g.intern("LUA_NOENV"), mkBool(true))
	w := &template{strings: &g.strings, mmNames: g.mmNames, globals: g.globals}
	for i := range oneByte {
		oneByte[i].kind, oneByte[i].s = KString, allBytes[i:i+1]
		oneByte[i].share()
	}
	noBytes.kind = KString
	noBytes.share()

	openBase(L)
	openString(L)
	w.table, w.math, w.utf8 = tableLib(L), mathLib(L), utf8Lib(L)
	w.coroutine, w.os, w.debug = coroutineLib(L), osLib(L), debugLib(L)
	openIO(L)
	openPackage(L)
	for _, n := range [...]string{"table", "math", "utf8", "coroutine", "os", "debug"} {
		L.setGlobal(n, mkBool(true))
	}

	for i, ns := 0, w.globals.nodes(); i < len(ns); i++ {
		if v := ns[i].val; v.kind() != KGoFn || len(v.gfn().ups) > 0 || v.gfn().name == "tostring" {
			ns[i].val = Value{}
		}
	}
	for _, t := range [...]*Table{w.globals, w.table, w.math, w.utf8, w.coroutine, w.os, w.debug} {
		for _, n := range t.nodes() {
			if n.val.isStr() {
				n.val.strObj().share()
			}
		}
	}
	for _, s := range g.strings.slots {
		if s != nil {
			s.share()
		}
	}
	return w
})

func (s *strObj) share() {
	strHash(s)
	s.mark = sharedMark
}

func copyLib(t *Table) *Table {
	c := &Table{hdr: hdr{KTable}, lnode: t.lnode, marks: t.marks, mask: t.mask, free: t.free}
	ns := make([]node, len(t.nodes()))
	copy(ns, t.nodes())
	c.setNodes(ns)
	return c
}
