package oboro

import (
	"math/bits"
	"math/rand/v2"
	"unsafe"
)

const nodeSize = unsafe.Sizeof(node{})

func tableAllocBytes(narr, nhash int) int64 {
	var nodes int64
	if nhash > 0 {
		nodes = int64(1) << bits.Len(uint(nhash-1))
	}
	return tableBytes + int64(narr)*int64(valueSize) + nodes*int64(nodeSize)
}

func (t *Table) preBill(L *Thread, n int64) {
	if L != nil && n >= 1<<16 {
		L.checkAlloc(n)
	}
}

func (t *Table) postBill(L *Thread, n int64) {
	if n <= 0 {
		return
	}
	if L != nil {
		L.g.noteAlloc(n)
		return
	}
	if t.owner() != 0 {
		t.billHost(n)
	}
}

// arrBits caps array length so byte sizes fit in int on 32-bit platforms.
const arrBits = 28 + 12*int(^uint(0)>>63)

var hTomb = hdr{KNil}
var hDead = hdr{KNil}

func mkDead(m uint64) Value { return Value{unsafe.Pointer(&hDead), m} }

const (
	topDead = 1 << 31
	lnInt   = 1
	lnFull  = 2
	bigStr  = 1024
)

func (t *Table) at(i int32) *node {
	return (*node)(unsafe.Add(t.node, uintptr(uint32(i))*nodeSize))
}

func newTable(narr, nhash int) *Table {
	if narr == 0 {
		switch nhash {
		case 1:
			x := &struct {
				t Table
				n [1]node
			}{}
			return x.t.withNodes(x.n[:])
		case 2:
			x := &struct {
				t Table
				n [2]node
			}{}
			return x.t.withNodes(x.n[:])
		case 3, 4:
			x := &struct {
				t Table
				n [4]node
			}{}
			return x.t.withNodes(x.n[:])
		}
	} else if nhash == 0 {
		switch narr {
		case 1, 2:
			x := &struct {
				t Table
				a [2]Value
			}{}
			x.t.kind, x.t.arr = KTable, x.a[:0]
			return &x.t
		case 3, 4:
			x := &struct {
				t Table
				a [4]Value
			}{}
			x.t.kind, x.t.arr = KTable, x.a[:0]
			return &x.t
		}
	}
	if narr > 0 && nhash > 0 && narr <= 4 && nhash <= 4 {
		return newMixed(narr, nhash)
	}
	t := &Table{hdr: hdr{KTable}}
	if narr > 0 {
		t.arr = make([]Value, 0, narr)
	}
	if nhash > 0 {
		t.allocNodes(nhash)
	}
	return t
}

func (t *Table) withNodes(ns []node) *Table {
	t.kind = KTable
	for i := range ns {
		ns[i].next = -1
	}
	t.node = unsafe.Pointer(unsafe.SliceData(ns))
	t.mask, t.free = uint32(len(ns)-1), int32(len(ns))
	return t
}

func (t *Table) allocNodes(n int) {
	t.top, t.lnode, t.marks = 0, 0, 0
	if n <= 0 {
		t.node, t.mask, t.free = nil, 0, 0
		return
	}
	size := 1
	if n > 1 {
		size = 1 << bits.Len(uint(n-1))
	}
	ns := make([]node, size)
	for i := range ns {
		ns[i].next = -1
	}
	t.node = unsafe.Pointer(&ns[0])
	t.mask = uint32(size - 1)
	t.free = int32(size)
}

const (
	hmul1 = 0x9E3779B97F4A7C15
	hmul2 = 0xD6E8FEB86659FD93
)

// strMark picks a bloom bit from upper hash bits unused by node indexing.
func strMark(h uint32) uint32 { return 1 << (h >> 27) }

func strHash(s *strObj) uint32 {
	if s.hash != 0 {
		return s.hash
	}
	return strHashSlow(s)
}

var hashSeed = rand.Uint64()

func strHashSlow(s *strObj) uint32 {
	str := s.s
	n := len(str)
	h := uint64(n)*hmul2 ^ hashSeed
	p := unsafe.Pointer(unsafe.StringData(str))
	for n >= 8 {
		hi, lo := bits.Mul64(h^*(*uint64)(p), hmul1)
		h = hi ^ lo ^ hmul2
		n -= 8
		if n > 0 {
			p = unsafe.Add(p, 8)
		}
	}
	var w uint64
	for i := 0; i < n; i++ {
		w = w<<8 | uint64(*(*byte)(unsafe.Add(p, i)))
	}
	hi, lo := bits.Mul64(h^w, hmul2)
	h = hi ^ lo
	r := uint32(h ^ h>>32)
	if r == 0 {
		r = 1
	}
	s.hash = r
	return r
}

func hashInt(i int64) uint32 { return uint32(uint64(i) * hmul1 >> 32) }

func hashKey(k Value) uint32 {
	if k.isInt() {
		return hashInt(int64(k.n))
	}
	if k.isStr() {
		return strHash(k.strObj())
	}
	return uint32((uint64(uintptr(k.p))>>3 ^ k.n ^ k.n>>32) * hmul1 >> 32)
}

func floatKey(f float64) (int64, bool) {
	if f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
		i := int64(f)
		return i, float64(i) == f
	}
	return 0, false
}

func rawEq(a, b Value) bool {
	if a.p == b.p {
		if a.p == unsafe.Pointer(&hFloat) {
			return a.flt() == b.flt()
		}
		return a.n == b.n
	}
	if a.p == nil || b.p == nil {
		return false
	}
	switch (*hdr)(a.p).kind {
	case KString:
		return (*hdr)(b.p).kind == KString && a.str() == b.str()
	case KInt:
		if b.isFloat() {
			i, ok := floatKey(b.flt())
			return ok && i == a.int()
		}
	case KFloat:
		if b.isInt() {
			i, ok := floatKey(a.flt())
			return ok && i == b.int()
		}
	}
	return false
}

func (t *Table) findStrNode(s *strObj) int32 {
	if t.node == nil {
		return t.findSlot(s)
	}
	h := s.hash
	if h == 0 {
		h = strHashSlow(s)
	}
	if t.marks&strMark(h) == 0 {
		return -1
	}
	i := int32(h & t.mask)
	for {
		n := t.at(i)
		if n.key.p == unsafe.Pointer(s) {
			return i
		}
		if n.h == h && (*strObj)(n.key.p).s == s.s {
			return i
		}
		if i = n.next; i < 0 {
			return -1
		}
	}
}

func (t *Table) getStrPtr(s *strObj) *Value {
	if i := t.findStrNode(s); i >= 0 {
		return t.valAt(i)
	}
	return nil
}

func (t *Table) getStr(s *strObj) Value {
	if t.node == nil {
		return t.getSlot(s)
	}
	h := s.hash
	if h == 0 {
		h = strHashSlow(s)
	}
	if t.marks&strMark(h) == 0 {
		return Value{}
	}
	n := t.at(int32(h & t.mask))
	for {
		if n.key.p == unsafe.Pointer(s) {
			return n.val
		}
		if n.h == h && (*strObj)(n.key.p).s == s.s {
			return n.val
		}
		if n.next < 0 {
			return Value{}
		}
		n = t.at(n.next)
	}
}

func (t *Table) metaIndex(name *strObj) Value {
	if t.node != nil && t.idx <= t.mask {
		if n := nodeAt(t.node, t.idx); n.key.p == unsafe.Pointer(name) {
			return n.val
		}
	}
	return t.metaIndexSlow(name)
}

func (t *Table) metaIndexSlow(name *strObj) Value {
	if j := t.findStrNode(name); j >= 0 {
		t.idx = uint32(j)
		return *t.valAt(j)
	}
	return Value{}
}

func (t *Table) findRaw(k Value, h uint32) int32 {
	if t.node == nil {
		return -1
	}
	i := int32(h & t.mask)
	for {
		n := t.at(i)
		if n.key.n == k.n && n.key.p == k.p {
			return i
		}
		if i = n.next; i < 0 {
			return -1
		}
	}
}

func (t *Table) find(k Value) int32 {
	if k.isStr() {
		return t.findStrNode(k.strObj())
	}
	return t.findRaw(k, hashKey(k))
}

func (t *Table) getInt(i int64) Value {
	if uint64(i-1) < uint64(len(t.arr)) {
		return t.arr[i-1]
	}
	return t.getIntSlow(i)
}

func (t *Table) getIntSlow(i int64) Value {
	if t.lnode&lnInt == 0 {
		return Value{}
	}
	if j := t.findRaw(mkInt(i), hashInt(i)); j >= 0 {
		return t.at(j).val
	}
	return Value{}
}

func (t *Table) get(k Value) Value {
	switch k.kind() {
	case KNil:
		return Value{}
	case KString:
		return t.getStr(k.strObj())
	case KInt:
		return t.getInt(k.int())
	case KFloat:
		if i, ok := floatKey(k.flt()); ok {
			return t.getInt(i)
		}
	}
	if j := t.findRaw(k, hashKey(k)); j >= 0 {
		return t.at(j).val
	}
	return Value{}
}

func (t *Table) set(L *Thread, k, v Value) {
	switch k.kind() {
	case KNil:
		L.errorf("table index is nil")
	case KString:
		t.setStr(L, k.strObj(), v)
		return
	case KInt:
		t.setInt(L, k.int(), v)
		return
	case KFloat:
		f := k.flt()
		if i, ok := floatKey(f); ok {
			t.setInt(L, i, v)
			return
		}
		if f != f {
			L.errorf("table index is NaN")
		}
	}
	h := hashKey(k)
	if j := t.findRaw(k, h); j >= 0 {
		t.at(j).val = v
		if v.p == nil && k.kind() > KString && k.kind() != KLight {
			t.kill(j)
		}
	} else if v.p != nil && !(t.top&topDead != 0 && t.revive(k, h, v)) {
		if t.insert(L, k, h, v); int32(t.site) > 0 {
			t.grown(L)
		}
	}
}

func (t *Table) setStr(L *Thread, s *strObj, v Value) {
	t.flags = 0
	if len(s.s) >= chargeMin && L != nil {
		L.g.charge(len(s.s))
	}
	if j := t.findStrNode(s); j >= 0 {
		*t.valAt(j) = v
		if v.p == nil && len(s.s) >= bigStr {
			t.kill(j)
		}
	} else if v.p != nil {
		h := strHash(s)
		if len(s.s) >= bigStr && t.top&topDead != 0 && t.revive(mkStrObj(s), h, v) {
			return
		}
		if t.insert(L, mkStrObj(s), h, v); int32(t.site) > 0 {
			t.grown(L)
		}
	}
}

func (t *Table) setInt(L *Thread, i int64, v Value) {
	t.fit(L, v)
	if n := len(t.arr); uint64(i-1) < uint64(n) {
		t.arr[i-1] = v
		if v.p == nil && int(i) == n {
			t.arr = t.arr[:n-1]
			if uint32(n) > t.top&^topDead {
				t.top = t.top&topDead | uint32(n)
			}
		}
		return
	}
	t.setIntSlow(L, i, v)
}

func (t *Table) setIntSlow(L *Thread, i int64, v Value) {
	n := len(t.arr)
	if v.p != nil {
		if i == int64(n)+1 {
			if t.lnode&lnInt != 0 {
				if j := t.findRaw(mkInt(i), hashInt(i)); j >= 0 && t.at(j).val.p != nil {
					t.at(j).val = v // keep in place in case iteration is active
					return
				}
			}
			switch t.room(L, v) {
			case growOK:
				if t.lnode&lnInt != 0 {
					t.take(i)
				}
				if t.push(v); int32(t.site) > 0 {
					t.grown(L)
				}
				if t.lnode&lnInt != 0 {
					t.pull(L)
				}
				return
			case growPack:
				t.rehash(L, mkInt(i), true)
				t.setInt(L, i, v)
				return
			}
		}
		if i > 0 && t.lnode&(lnInt|lnFull) == 0 && i <= int64(t.limit()) {
			t.arr = t.arr[:i]
			t.arr[i-1] = v
			return
		}
	}
	k, h := mkInt(i), hashInt(i)
	if j := t.findRaw(k, h); j >= 0 {
		t.at(j).val = v
	} else if v.p != nil {
		if t.insert(L, k, h, v); int32(t.site) > 0 {
			t.grown(L)
		}
	}
}

const packNodes = 8

const (
	growOK = iota
	growNo
	growPack
)

func (t *Table) room(L *Thread, v Value) int {
	n := len(t.arr)
	if n < t.limit() {
		return growOK
	}
	if n >= 32 {
		if t.lnode&lnFull != 0 {
			return growNo
		}
		if used := t.used(n/2 + 1); used <= n/2 {
			t.lnode |= lnFull
			if used < n/8 && (t.node == nil || int(t.mask) < packNodes*n) {
				return growPack
			}
			return growNo
		}
		if n == cap(t.arr) {
			t.jump(L)
		}
		if t.site&siteSized != 0 {
			t.lim = uint8(bits.Len(uint(n)))
		}
	}
	if n == cap(t.arr) {
		t.grow(L, v)
	}
	return growOK
}

func (t *Table) grow(L *Thread, v Value) {
	n := len(t.arr)
	oldCap := cap(t.arr)
	c := max(4, 2*n)
	delta := int64(c-oldCap) * int64(valueSize)
	t.preBill(L, delta)
	if t.raw || scalar(v) && scalars(t.arr) {
		t.arr, t.raw = makeRaw(t.arr, c), true
		t.postBill(L, delta)
		return
	}
	a := make([]Value, n, c)
	copy(a, t.arr)
	if n <= 4 {
		clear(t.arr)
	}
	t.arr = a
	t.postBill(L, delta)
}

func (t *Table) used(enough int) int {
	c, a := 0, t.arr
	for ; len(a) >= 8 && c < enough; a = a[8:] {
		b := (*[8]Value)(a)
		if b[0].p != nil && b[1].p != nil && b[2].p != nil && b[3].p != nil &&
			b[4].p != nil && b[5].p != nil && b[6].p != nil && b[7].p != nil {
			c += 8
			continue
		}
		for i := range b {
			if b[i].p != nil {
				c++
			}
		}
	}
	if c >= enough {
		return c
	}
	for i := range a {
		if a[i].p != nil {
			c++
		}
	}
	return c
}

func (t *Table) push(v Value) {
	n := len(t.arr)
	t.arr = t.arr[:n+1]
	t.arr[n] = v
}

func (t *Table) take(i int64) Value {
	j := t.findRaw(mkInt(i), hashInt(i))
	if j < 0 {
		return Value{}
	}
	n := t.at(j)
	v := n.val
	n.key, n.val, n.h = Value{unsafe.Pointer(&hTomb), 0}, Value{}, 0
	return v
}

func (t *Table) pull(L *Thread) {
	for {
		i := int64(len(t.arr)) + 1
		j := t.findRaw(mkInt(i), hashInt(i))
		if j < 0 || t.at(j).val.p == nil {
			return
		}
		v := t.at(j).val
		t.fit(L, v)
		if t.room(L, v) != growOK {
			return
		}
		t.take(i)
		t.push(v)
	}
}

func (t *Table) insert(L *Thread, k Value, h uint32, v Value) {
	if t.node != nil {
		homeIdx := int32(h & t.mask)
		home := t.at(homeIdx)
		if home.key.p == nil {
			home.key, home.val = k, v
			t.added(home, k, h)
			return
		}
		if home.val.p == nil {
			home.key, home.val, home.h = k, v, 0
			t.added(home, k, h)
			return
		}
		for t.free > 0 {
			t.free--
			if n := t.at(t.free); n.key.p == nil {
				oh := home.h
				if oh == 0 {
					oh = hashKey(home.key)
				}
				if other := int32(oh & t.mask); other != homeIdx {
					prev := t.at(other)
					for prev.next != homeIdx {
						prev = t.at(prev.next)
					}
					*n = *home
					prev.next = t.free
					home.key, home.val, home.h, home.next = k, v, 0, -1
					t.added(home, k, h)
				} else {
					n.key, n.val = k, v
					n.next = home.next
					home.next = t.free
					t.added(n, k, h)
				}
				return
			}
		}
	} else if t.isShaped() {
		t.plain(L)
		t.insert(L, k, h, v)
		return
	}
	t.rehash(L, k, false)
	if k.isInt() {
		t.setInt(L, k.int(), v)
		return
	}
	t.insert(L, k, h, v)
}

func (t *Table) added(n *node, k Value, h uint32) {
	if k.isInt() {
		t.lnode |= lnInt
	} else if k.isStr() {
		n.h = h
		t.marks |= strMark(h)
	}
}

func (t *Table) rehash(L *Thread, k Value, count bool) {
	if t.isShaped() {
		t.plain(L)
	}
	oldNode, oldN := t.node, 0
	if oldNode != nil {
		oldN = int(t.mask) + 1
	}
	old := unsafe.Slice((*node)(oldNode), oldN)
	hadInt, full := t.lnode&lnInt != 0, t.lnode&lnFull
	live := 1
	arrLen := len(t.arr)
	var hist [65]int
	for i := range old {
		if n := &old[i]; n.val.p != nil {
			live++
			if n.key.isInt() && n.key.int() > 0 {
				hist[bits.Len64(uint64(n.key.int()-1))]++
			}
		}
	}
	churn := oldN-live >= oldN/4 && oldN >= 8
	want := 0
	shrinkArr := false
	var oldArr []Value
	if k.isInt() && k.int() > 0 {
		hist[bits.Len64(uint64(k.int()-1))]++
		hadInt = true
	}
	if count {
		hadInt = true
	} else if hadInt {
		hadInt = false
		sum := 0
		for b := 0; b < arrBits && !hadInt; b++ {
			sum += hist[b]
			hadInt = 1<<b > arrLen && sum > 0 && sum*16 >= arrLen && sum+arrLen > 1<<b/2
		}
	}
	if hadInt {
		full = 0
		sum, used := 0, 0
		for i := range t.arr {
			if t.arr[i].p != nil {
				used++
			}
		}
		if arrLen >= 32 && used < arrLen/8 {
			for i := range t.arr {
				if t.arr[i].p != nil {
					hist[bits.Len64(uint64(i))]++
				}
			}
			live += used
			shrinkArr = true
			oldArr, arrLen, used = t.arr, 0, 0
		}
		for b := 0; b < arrBits; b++ {
			sum += hist[b]
			size := 1 << b
			if size > arrLen && sum+used > size/2 {
				want = size
			}
		}
	}
	top, moved := int64(arrLen), 0
	if want > 0 {
		note := func(x Value) {
			if x.isInt() && x.int() > int64(arrLen) && x.int() <= int64(want) {
				moved++
				if x.int() > top {
					top = x.int()
				}
			}
		}
		for i := range old {
			if old[i].val.p != nil {
				note(old[i].key)
			}
		}
		for i := range oldArr {
			if oldArr[i].p != nil {
				note(mkInt(int64(i) + 1))
			}
		}
		note(k)
		if moved > 0 {
			live -= moved
		}
	}
	if churn && live <= 64 {
		live *= 3
	} else if churn {
		live *= 2
	} else if live > 4 {
		live += live / 4
	}
	if oldNode == nil && t.site&siteSized != 0 && !k.isInt() {
		live = max(live, int(t.free))
	}
	newN := 0
	if live > 0 {
		newN = 1
		if live > 1 {
			newN = 1 << bits.Len(uint(live-1))
		}
	}
	curArrCap := cap(t.arr)
	if shrinkArr {
		curArrCap = 0
	}
	var arrDelta int64
	if moved > 0 && want > curArrCap {
		arrDelta = int64(want-curArrCap) * int64(valueSize)
	}
	var nodeDelta int64
	if newN > oldN {
		nodeDelta = int64(newN-oldN) * int64(nodeSize)
	}
	t.preBill(L, arrDelta+nodeDelta)
	if shrinkArr {
		t.lim = 0
		t.arr = nil
		t.raw = false
	}
	if moved > 0 {
		if t.raw {
			t.unraw(L)
		}
		if want > cap(t.arr) {
			a := make([]Value, top, want)
			copy(a, t.arr)
			t.arr = a
			t.postBill(L, arrDelta)
		} else {
			t.arr = t.arr[:top]
		}
	}
	t.allocNodes(live)
	t.postBill(L, int64(newN)*int64(nodeSize))
	t.lnode = full
	for i := range old {
		n := &old[i]
		if n.val.p == nil {
			continue
		}
		if n.key.isInt() && uint64(n.key.int()-1) < uint64(len(t.arr)) {
			t.arr[n.key.int()-1] = n.val
			continue
		}
		h := n.h
		if h == 0 {
			h = hashKey(n.key)
		}
		t.insert(L, n.key, h, n.val)
	}
	for i, v := range oldArr {
		if v.p == nil {
			continue
		}
		if i < len(t.arr) {
			t.arr[i] = v
		} else {
			t.insert(L, mkInt(int64(i)+1), hashInt(int64(i)+1), v)
		}
	}
	if t.lnode != 0 {
		t.pull(L)
	}
	if len(old) <= 4 {
		clear(old)
	}
}

func (t *Table) length() int64 {
	n := len(t.arr)
	if n > 0 && t.arr[n-1].p == nil {
		lo, hi := 0, n
		for hi-lo > 1 {
			m := int(uint(lo+hi) >> 1)
			if t.arr[m-1].p == nil {
				hi = m
			} else {
				lo = m
			}
		}
		return int64(lo)
	}
	if t.lnode == 0 {
		return int64(n)
	}
	lo := int64(n)
	for step := int64(1); ; step *= 2 {
		hi := lo + step
		if hi < lo {
			for t.getInt(lo+1).p != nil {
				lo++
				if lo == 1<<63-1 {
					break
				}
			}
			return lo
		}
		if t.getInt(hi).p == nil {
			for hi-lo > 1 {
				m := lo + (hi-lo)/2
				if t.getInt(m).p == nil {
					hi = m
				} else {
					lo = m
				}
			}
			return lo
		}
		lo = hi
	}
}

func (t *Table) nextDead(k Value) int32 {
	if t.top&topDead == 0 || k.kind() < KString || k.kind() == KLight {
		return -1
	}
	return t.findDead(k, hashKey(k))
}

func (t *Table) next(k Value) (nk, nv Value, ok bool, valid bool) {
	nk, nv, ok, valid, _ = t.nextSteps(k)
	return
}

func (t *Table) nextSteps(k Value) (nk, nv Value, ok bool, valid bool, steps int) {
	i := 0
	j := int32(0)
	if k.p != nil {
		if k.isFloat() {
			if x, isInt := floatKey(k.flt()); isInt {
				k = mkInt(x)
			}
		}
		if k.isInt() && uint64(k.int()-1) < uint64(len(t.arr)) {
			i = int(k.int())
		} else {
			i = len(t.arr)
			if t.node != nil && t.idx <= t.mask && nodeAt(t.node, t.idx).key == k {
				j = int32(t.idx) + 1
			} else if f := t.find(k); f >= 0 {
				j = f + 1
			} else if k.isInt() && uint64(k.int()-1) < uint64(t.top&^topDead) {
				j = 0 // array shrank after tail deletion during iteration; resume at node 0
			} else if f = t.nextDead(k); f >= 0 {
				j = f + 1
			} else {
				return Value{}, Value{}, false, false, 0
			}
		}
	}
	start := i + int(j)
	for ; i < len(t.arr); i++ {
		if v := t.arr[i]; v.p != nil {
			return mkInt(int64(i) + 1), v, true, true, i + 1 - start
		}
	}
	if t.node != nil {
		for ; uint32(j) <= t.mask; j++ {
			if n := nodeAt(t.node, uint32(j)); n.val.p != nil {
				t.idx = uint32(j)
				return n.key, n.val, true, true, len(t.arr) + int(j) + 1 - start
			}
		}
		return Value{}, Value{}, false, true, len(t.arr) + int(t.mask) + 1 - start
	} else if t.isShaped() {
		if j = t.nextSlot(j); j >= 0 {
			return mkStrObj(t.shape().keys[j]), *t.slotAt(uint32(j)), true, true, len(t.arr) + int(j) + 1 - start
		}
	}
	return Value{}, Value{}, false, true, len(t.arr) + 1 - start
}

func (t *Table) setNodes(ns []node) { t.node = unsafe.Pointer(unsafe.SliceData(ns)) }

type tabWith[A, N any] struct {
	t Table
	a A
	n N
}

func newMixed(narr, nhash int) *Table {
	switch {
	case narr <= 2 && nhash <= 2:
		x := new(tabWith[[2]Value, [2]node])
		return x.t.withBoth(x.a[:], x.n[:])
	case narr <= 2:
		x := new(tabWith[[2]Value, [4]node])
		return x.t.withBoth(x.a[:], x.n[:])
	case nhash <= 2:
		x := new(tabWith[[4]Value, [2]node])
		return x.t.withBoth(x.a[:], x.n[:])
	}
	x := new(tabWith[[4]Value, [4]node])
	return x.t.withBoth(x.a[:], x.n[:])
}

func (t *Table) withBoth(a []Value, ns []node) *Table {
	t.arr = a[:0]
	return t.withNodes(ns)
}

var nilSlot Value

//go:noinline
func (t *Table) lookup(key *Value) *Value {
	if key.isInt() {
		if x := key.n - 1; x < uint64(len(t.arr)) {
			if v := &t.arr[x]; v.p != nil {
				return v
			}
		} else if t.lnode&lnInt != 0 {
			h := hashInt(int64(key.n))
			n := nodeAt(t.node, h&t.mask)
			if n.key.n != key.n || n.key.p != key.p {
				n = nil
				if j := t.findRaw(*key, h); j >= 0 {
					n = t.at(j)
				}
			}
			if n != nil && n.val.p != nil {
				return &n.val
			}
		}
	} else if key.isStr() {
		s := key.strObj()
		if len(s.s) >= chargeMin {
			return nil
		}
		if v := t.getStrPtr(s); v != nil && v.p != nil {
			return v
		}
	} else {
		return nil
	}
	if t.meta != nil {
		return nil
	}
	return &nilSlot
}

func objKey(k *Value) bool { return k.p != nil && (*hdr)(k.p).kind > KString }

func objHash(k *Value) uint32 {
	return uint32((uint64(uintptr(k.p))>>3 ^ k.n ^ k.n>>32) * hmul1 >> 32)
}

func (t *Table) objPtr(k *Value, h uint32) *Value {
	if t.node == nil {
		return nil
	}
	n := nodeAt(t.node, h&t.mask)
	for n.key.p != k.p || n.key.n != k.n {
		if n.next < 0 {
			return nil
		}
		n = nodeAt(t.node, uint32(n.next))
	}
	return &n.val
}

func (t *Table) getObj(k *Value) *Value { return t.objPtr(k, objHash(k)) }

func (L *Thread) setObj(t *Table, k, v *Value) bool {
	if v.p == nil {
		return false
	}
	h := objHash(k)
	p := t.objPtr(k, h)
	if p != nil && p.p != nil {
		setSlot(p, v)
		return true
	}
	if t.meta != nil && L.tm(t.meta, mmNewIndex).p != nil {
		return false
	}
	if p != nil {
		*p = *v
		return true
	}
	if t.top&topDead != 0 {
		return false
	}
	if t.insert(L, *k, h, *v); int32(t.site) > 0 {
		t.grown(L)
	}
	return true
}
