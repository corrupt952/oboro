package oboro

import "unsafe"

const (
	lnShape  = 4
	shapeMax = 32
)

type shape struct {
	keys  []*strObj
	idx   []uint8
	marks uint32
}

type shaped struct {
	t Table
	s *shape
}

const shapedHead = unsafe.Sizeof(shaped{})

type shapedN[A any] struct {
	shaped
	v A
}

var _ [0]struct{} = [unsafe.Offsetof(shapedN[[1]Value]{}.v) - shapedHead]struct{}{}

func newShape(keys []*strObj) *shape {
	if len(keys) == 0 || len(keys) > shapeMax {
		return nil
	}
	n := 2
	for n < 2*len(keys) {
		n *= 2
	}
	s := &shape{keys: keys, idx: make([]uint8, n)}
	for i, k := range keys {
		if len(k.s) >= bigStr || s.find(k, strHash(k)) >= 0 {
			return nil
		}
		s.marks |= strMark(k.hash)
		j := k.hash & uint32(n-1)
		for s.idx[j] != 0 {
			j = (j + 1) & uint32(n-1)
		}
		s.idx[j] = uint8(i + 1)
	}
	return s
}

func (s *shape) find(k *strObj, h uint32) int32 {
	mask := uint32(len(s.idx) - 1)
	for j := h & mask; s.idx[j] != 0; j = (j + 1) & mask {
		i := s.idx[j] - 1
		if x := s.keys[i]; x == k || x.hash == h && x.s == k.s {
			return int32(i)
		}
	}
	return -1
}

func (t *Table) isShaped() bool { return t.lnode&lnShape != 0 }

func (t *Table) shape() *shape { return (*shaped)(unsafe.Pointer(t)).s }

func (t *Table) slotAt(i uint32) *Value {
	return (*Value)(unsafe.Add(unsafe.Pointer(t), shapedHead+uintptr(i)*valueSize))
}

func (t *Table) slots() []Value {
	if !t.isShaped() {
		return nil
	}
	return unsafe.Slice(t.slotAt(0), len(t.shape().keys))
}

func slotRoom(n int) int {
	switch {
	case n <= 10:
		return n
	case n <= 32:
		return (n + 1) &^ 1
	}
	return n
}

func shapedSize(n int) int { return int(shapedHead) + slotRoom(n)*int(valueSize) }

func newShaped(s *shape) *Table {
	var h *shaped
	switch slotRoom(len(s.keys)) {
	case 1:
		h = &new(shapedN[[1]Value]).shaped
	case 2:
		h = &new(shapedN[[2]Value]).shaped
	case 3:
		h = &new(shapedN[[3]Value]).shaped
	case 4:
		h = &new(shapedN[[4]Value]).shaped
	case 5:
		h = &new(shapedN[[5]Value]).shaped
	case 6:
		h = &new(shapedN[[6]Value]).shaped
	case 7:
		h = &new(shapedN[[7]Value]).shaped
	case 8:
		h = &new(shapedN[[8]Value]).shaped
	case 9:
		h = &new(shapedN[[9]Value]).shaped
	case 10:
		h = &new(shapedN[[10]Value]).shaped
	case 12:
		h = &new(shapedN[[12]Value]).shaped
	case 14:
		h = &new(shapedN[[14]Value]).shaped
	case 16:
		h = &new(shapedN[[16]Value]).shaped
	case 18:
		h = &new(shapedN[[18]Value]).shaped
	case 20:
		h = &new(shapedN[[20]Value]).shaped
	case 22:
		h = &new(shapedN[[22]Value]).shaped
	case 24:
		h = &new(shapedN[[24]Value]).shaped
	case 26:
		h = &new(shapedN[[26]Value]).shaped
	case 28:
		h = &new(shapedN[[28]Value]).shaped
	case 30:
		h = &new(shapedN[[30]Value]).shaped
	default:
		h = &new(shapedN[[32]Value]).shaped
	}
	h.s = s
	t := &h.t
	t.kind, t.lnode, t.marks = KTable, lnShape, s.marks
	return t
}

func (t *Table) plain(L *Thread) {
	vs, keys := t.slots(), t.shape().keys
	n := 1
	for i := range vs {
		if vs[i].p != nil {
			n++
		}
	}
	top, ln := t.top, t.lnode&^lnShape
	t.allocNodes(n)
	t.postBill(L, int64(t.mask+1)*int64(nodeSize))
	t.top, t.lnode = top, ln
	for i, k := range keys {
		if vs[i].p != nil {
			t.insert(L, mkStrObj(k), k.hash, vs[i])
		}
	}
	clear(vs)
	(*shaped)(unsafe.Pointer(t)).s = nil
}

func (t *Table) valAt(j int32) *Value {
	if t.node == nil {
		return t.slotAt(uint32(j))
	}
	return &t.at(j).val
}

func (t *Table) findSlot(s *strObj) int32 {
	if !t.isShaped() {
		return -1
	}
	h := strHash(s)
	if t.marks&strMark(h) == 0 {
		return -1
	}
	return t.shape().find(s, h)
}

func (t *Table) getSlot(s *strObj) Value {
	if i := t.findSlot(s); i >= 0 {
		return *t.slotAt(uint32(i))
	}
	return Value{}
}

func (t *Table) nextSlot(i int32) int32 {
	for vs := t.slots(); int(i) < len(vs); i++ {
		if vs[i].p != nil {
			return i
		}
	}
	return -1
}
