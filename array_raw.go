package oboro

import "unsafe"

// Invariant: when Table.raw is true, t.arr is backed by noscan memory ([]rawValue)
// and every Value.p up to cap(t.arr) is nil or a non-heap sentinel (hInt, hFloat,
// hTrue, hFalse). Call unraw before storing any heap pointer, or Go GC may reclaim
// live objects. Use []rawValue for copy/clear so Go does not read missing GC
// pointer bitmaps during bulk write barriers.

type rawValue struct {
	p uintptr
	n uint64
}

func rawOf(a []Value) []rawValue {
	return unsafe.Slice((*rawValue)(unsafe.Pointer(unsafe.SliceData(a))), cap(a))[:len(a)]
}

func scalar(v Value) bool { return v.p == nil || (*hdr)(v.p).kind <= KFloat }

func scalars(a []Value) bool {
	for i := range a {
		if !scalar(a[i]) {
			return false
		}
	}
	return true
}

// Passing n-1 to append avoids Go's ~1.2x over-allocation at exact 2x growth.
func makeRaw(old []Value, c int) []Value {
	n := len(old)
	if n == 0 {
		return unsafe.Slice((*Value)(unsafe.Pointer(unsafe.SliceData(make([]rawValue, c)))), c)[:0]
	}
	o := rawOf(old)
	r := append(o[:n-1:n-1], make([]rawValue, c-n+1)...)
	r[n-1] = o[n-1]
	return unsafe.Slice((*Value)(unsafe.Pointer(unsafe.SliceData(r))), c)[:n]
}

func (t *Table) fit(L *Thread, v Value) {
	if t.raw && !scalar(v) {
		t.unraw(L)
	}
}

func (t *Table) fitAll(L *Thread, vs []Value) {
	if t.raw && !scalars(vs) {
		t.unraw(L)
	}
}

//go:noinline
func (t *Table) unraw(L *Thread) {
	bytes := int64(cap(t.arr)) * int64(valueSize)
	t.preBill(L, bytes)
	a := make([]Value, len(t.arr), cap(t.arr))
	copy(a, t.arr)
	t.arr, t.raw = a, false
	t.postBill(L, bytes)
}

func (t *Table) arrMove(to, from, n int) {
	if t.raw {
		r := rawOf(t.arr)
		copy(r[to:to+n], r[from:from+n])
		return
	}
	copy(t.arr[to:to+n], t.arr[from:from+n])
}

func (t *Table) arrPut(L *Thread, to int, vs []Value) {
	if t.fitAll(L, vs); t.raw {
		copy(rawOf(t.arr)[to:], rawOf(vs))
		return
	}
	copy(t.arr[to:], vs)
}
