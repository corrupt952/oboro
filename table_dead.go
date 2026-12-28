package oboro

import "sync/atomic"

// Deleted nodes release object and long-string keys so memory can be reclaimed,
// while leaving a non-pointer stamp so next can resume iteration after deletion.
// Raw addresses cannot be used because Go GC may reuse them for new objects:
//   - Objects get a monotonically assigned non-zero ID on first release.
//   - Long strings store hash and length; duplicates are never stamped twice in
//     the same table so iteration cannot jump to another key's node.

const deadStr = 1 << 63

var lastID atomic.Uint32

func idOf(k Value) *uint32 {
	switch k.kind() {
	case KTable:
		return &k.tab().id
	case KLuaFn:
		return &k.lfn().id
	case KGoFn:
		return &k.gfn().id
	case KUserdata:
		return &k.ud().id
	case KThread:
		return &k.thr().id
	}
	return nil
}

func deadMark(k Value, h uint32) uint64 {
	if k.isStr() {
		return deadStr | uint64(len(k.str()))<<32 | uint64(h)
	}
	if p := idOf(k); p != nil {
		return uint64(atomic.LoadUint32(p))
	}
	return 0
}

func (t *Table) kill(j int32) {
	n := t.at(j)
	k := n.key
	if !k.isStr() {
		// Assign atomically because standard functions are shared across States; 0 means unassigned.
		if p := idOf(k); atomic.LoadUint32(p) == 0 {
			id := lastID.Add(1)
			if id == 0 {
				id = lastID.Add(1)
			}
			atomic.CompareAndSwapUint32(p, 0, id)
		}
	}
	dead := mkDead(deadMark(k, n.h))
	if k.isStr() && t.top&topDead != 0 && t.findRaw(dead, n.h) >= 0 {
		return
	}
	n.key, n.h = dead, 0
	t.top |= topDead
}

func (t *Table) findDead(k Value, h uint32) int32 {
	m := deadMark(k, h)
	if m == 0 {
		return -1
	}
	return t.findRaw(mkDead(m), h)
}

func (t *Table) revive(k Value, h uint32, v Value) bool {
	j := t.findDead(k, h)
	if j < 0 {
		return false
	}
	n := t.at(j)
	n.key, n.val = k, v
	t.added(n, k, h)
	return true
}
