package oboro

import (
	"cmp"
	"math"
	"math/bits"
	"runtime"
	"slices"
	"strings"

	"github.com/corrupt952/oboro/internal/num"
	"github.com/corrupt952/oboro/internal/sortx"
)

func openTable(L *Thread) { L.setGlobal("table", mkTable(copyLib(shared().table))) }

func tableLib(L *Thread) *Table {
	t := L.newLib([]libFn{
		{"concat", tabConcat}, {"create", tabCreate}, {"insert", tabInsert}, {"move", tabMove},
		{"pack", tabPack(L.g.intern("n"))}, {"remove", tabRemove}, {"sort", tabSort}, {"unpack", tabUnpack},
	})
	openTableFast(L, t)
	return t
}

func tabCreate(L *Thread) int {
	nseq := L.checkInt(1)
	if nseq < 0 || nseq > math.MaxInt32 {
		L.argError(1, "out of range")
	}
	nrec := L.optInt(2, 0)
	if nrec < 0 || nrec > maxTableHash {
		L.argError(2, "out of range")
	}
	var nodes int64
	if nrec > 0 {
		nodes = int64(1) << bits.Len64(uint64(nrec-1))
	}
	est := nseq*int64(valueSize) + nodes*int64(nodeSize)
	if est > maxAlloc || (L.g.limits.memory > 0 && est >= 1<<16) {
		L.checkAlloc(est)
	}
	L.g.noteAlloc(est + 80)
	var t *Table
	if nseq > 4 && nrec == 0 {
		t = &Table{hdr: hdr{KTable}, arr: makeRaw(nil, int(nseq)), raw: true}
	} else {
		t = newTable(int(nseq), int(nrec))
	}
	L.push(mkTable(t))
	return 1
}

const (
	tabR = 1 << iota
	tabW
	tabL
	tabRW = tabR | tabW
)

type tabRef struct {
	t *Table
	v Value
}

func (L *Thread) tabArg(i int, need uint8) tabRef {
	v := L.arg(i)
	if v.isTable() {
		if t := v.tab(); t.meta == nil {
			return tabRef{t, v}
		}
		return tabRef{nil, v}
	}
	if L.metaOf(v) == nil ||
		need&tabR != 0 && L.metaMethod(v, mmIndex).isNil() ||
		need&tabW != 0 && L.metaMethod(v, mmNewIndex).isNil() ||
		need&tabL != 0 && L.metaMethod(v, mmLen).isNil() {
		L.typeError(i, "table")
	}
	return tabRef{nil, v}
}

func (r tabRef) length(L *Thread) int64 {
	if r.t != nil {
		return r.t.length()
	}
	n, ok := toInteger(L.length(r.v))
	if !ok {
		L.errorf("object length is not an integer")
	}
	return n
}

func (r tabRef) get(L *Thread, i int64) Value {
	if t := r.t; t != nil {
		if k := uint64(i) - 1; k < uint64(len(t.arr)) {
			return t.arr[k]
		}
		return t.getInt(i)
	}
	return L.index(r.v, mkInt(i))
}

func (r tabRef) set(L *Thread, i int64, v Value) {
	if t := r.t; t != nil {
		if k := uint64(i) - 1; k < uint64(len(t.arr)) && !v.isNil() {
			t.fit(L, v)
			t.arr[k] = v
			return
		}
		t.setInt(L, i, v)
		return
	}
	L.setIndex(r.v, mkInt(i), v)
}

func tabInsert(L *Thread) int {
	r := L.tabArg(1, tabRW|tabL)
	e := int64(uint64(r.length(L)) + 1)
	switch L.nargs() {
	case 2:
		r.set(L, e, L.arg(2))
	case 3:
		pos := L.checkInt(2)
		if uint64(pos)-1 >= uint64(e) {
			L.argError(2, "position out of bounds")
		}
		r.insertAt(L, e, pos, L.arg(3))
	default:
		L.errorf("wrong number of arguments to 'insert'")
	}
	return 0
}

func (r tabRef) insertAt(L *Thread, e, pos int64, v Value) {
	if r.t != nil && pos < e && e-1 <= int64(len(r.t.arr)) {
		r.set(L, e, r.t.arr[e-2])
		if e-1 <= int64(len(r.t.arr)) {
			L.g.charge(16 * int(e-1-pos))
			r.t.arrMove(int(pos), int(pos-1), int(e-1-pos))
			e = pos
		}
	}
	for n := 1; e > pos; e-- {
		if n++; n%workEvery == 0 {
			L.work(workEvery)
		}
		r.set(L, e, r.get(L, e-1))
	}
	r.set(L, pos, v)
}

func tabRemove(L *Thread) int {
	r := L.tabArg(1, tabRW|tabL)
	size := r.length(L)
	pos := size
	if L.nargs() > 1 {
		pos = L.optInt(2, size)
		if pos != size && uint64(pos)-1 > uint64(size) {
			L.argError(2, "position out of bounds")
		}
	}
	L.push(r.removeAt(L, pos, size))
	return 1
}

func (r tabRef) removeAt(L *Thread, pos, size int64) Value {
	v := r.get(L, pos)
	if r.t != nil && 1 <= pos && pos < size && size <= int64(len(r.t.arr)) {
		L.g.charge(16 * int(size-pos))
		r.t.arrMove(int(pos-1), int(pos), int(size-pos))
		pos = size
	}
	for n := 1; pos < size; pos++ {
		if n++; n%workEvery == 0 {
			L.work(workEvery)
		}
		r.set(L, pos, r.get(L, pos+1))
	}
	r.set(L, pos, Nil)
	return v
}

func tabMove(L *Thread) int {
	f, e, t := L.checkInt(2), L.checkInt(3), L.checkInt(4)
	to := 1
	if !L.arg(5).isNil() {
		to = 5
	}
	src, dst := L.tabArg(1, tabR), L.tabArg(to, tabW)
	if e >= f {
		if f <= 0 && e >= math.MaxInt64+f {
			L.argError(3, "too many elements to move")
		}
		n := e - f + 1
		if t > math.MaxInt64-n+1 {
			L.argError(4, "destination wrap around")
		}
		switch {
		case src.t != nil && dst.t != nil && f >= 1 && t >= 1 &&
			e <= int64(len(src.t.arr)) && t+n-1 <= int64(len(dst.t.arr)):
			L.g.charge(16 * int(n))
			dst.t.arrPut(L, int(t-1), src.t.arr[f-1:e])
		case t > e || t <= f || to != 1 && !L.equal(src.v, dst.v):
			for i := int64(0); i < n; i++ {
				if i%workEvery == workEvery-1 {
					L.work(workEvery)
				}
				dst.set(L, t+i, src.get(L, f+i))
			}
		default:
			for i := n - 1; i >= 0; i-- {
				if i%workEvery == workEvery-1 {
					L.work(workEvery)
				}
				dst.set(L, t+i, src.get(L, f+i))
			}
		}
	}
	L.push(dst.v)
	return 1
}

func tabPack(nKey *strObj) GoFn {
	return func(L *Thread) int {
		f := &L.frames[len(L.frames)-1]
		n := int(f.nva)
		var t *Table
		if n > 0 && n <= 4 {
			x := &struct {
				t Table
				n [1]node
				a [4]Value
			}{}
			t = x.t.withNodes(x.n[:])
			t.arr = x.a[:n]
		} else {
			t = newTable(n, 1)
			t.arr = t.arr[:n]
		}
		copy(t.arr, L.stack[f.base:])
		L.g.noteAlloc(int64(n)*16 + 128)
		t.setStr(L, nKey, mkInt(int64(n)))
		L.push(mkTable(t))
		return 1
	}
}

func (L *Thread) tabRoom(n uint64, msg string) {
	top := uint64(L.frames[len(L.frames)-1].top)
	if n >= maxStackLen || top+n+stackSlack > maxStackLen {
		L.errorf("%s", msg)
	}
	L.grow(int(top + n))
}

func tabUnpack(L *Thread) int {
	r := tabRef{nil, L.arg(1)}
	if r.v.isTable() && r.v.tab().meta == nil {
		r.t = r.v.tab()
	}
	i := L.optInt(2, 1)
	var e int64
	if L.arg(3).isNil() {
		e = r.length(L)
	} else {
		e = L.checkInt(3)
	}
	if i > e {
		return 0
	}
	d := uint64(e) - uint64(i)
	if d < math.MaxUint64 {
		d++
	}
	L.tabRoom(d, "too many results to unpack")
	n := int(d)
	L.g.charge(16 * n)
	if r.t != nil && i >= 1 && e <= int64(len(r.t.arr)) {
		fr := &L.frames[len(L.frames)-1]
		copy(L.stack[fr.top:], r.t.arr[i-1:e])
		fr.top += int32(n)
		return n
	}
	for k := 0; k < n; k++ {
		L.push(r.get(L, i+int64(k)))
	}
	return n
}

const concatLook = 1 << 18

func tabConcat(L *Thread) int {
	r := L.tabArg(1, tabR|tabL)
	last := r.length(L)
	sep := L.optStr(2, "")
	i := L.optInt(3, 1)
	last = L.optInt(4, last)
	if i > last {
		L.pushStr("")
		return 1
	}
	var vals []Value
	if r.t != nil && i >= 1 && last <= int64(len(r.t.arr)) {
		vals = r.t.arr[i-1 : last]
	} else {
		for k := i; ; k++ {
			if len(vals)%workEvery == workEvery-1 {
				L.work(workEvery)
				L.checkAlloc(int64(len(vals)) * 16)
			}
			v := r.get(L, k)
			if !v.isStr() && !v.isNum() {
				tabBadConcat(L, v, k)
			}
			vals = append(vals, v)
			if k == last {
				break
			}
		}
	}
	if len(vals) >= workEvery {
		L.work(len(vals))
	}
	size := int64(len(sep)) * int64(len(vals)-1)
	for k, v := range vals {
		if k%concatLook == concatLook-1 {
			L.work(0)
		}
		switch {
		case v.isStr():
			size += int64(len(v.str()))
		case v.isInt():
			size += int64(tabIntLen(v.int()))
		case v.isFloat():
			var tmp [48]byte
			size += int64(len(num.AppendFloat(tmp[:0], v.flt())))
		default:
			tabBadConcat(L, v, i+int64(k))
		}
	}
	if size == 0 {
		L.pushStr("")
		return 1
	}
	L.g.charge(int(size))
	L.checkAlloc(size)
	L.g.noteAlloc(size + 32)
	if size <= strInline {
		so, b := newStrBuf(int(size))
		b = b[:0]
		for k, v := range vals {
			if k > 0 {
				b = append(b, sep...)
			}
			switch {
			case v.isStr():
				b = append(b, v.str()...)
			case v.isInt():
				b = num.AppendInt(b, v.int())
			default:
				b = num.AppendFloat(b, v.flt())
			}
		}
		L.push(mkStrObj(so))
		return 1
	}
	var sb strings.Builder
	sb.Grow(int(size))
	var tmp [48]byte
	seen := 0
	for k, v := range vals {
		if sb.Len()-seen > scanPart || k%concatLook == concatLook-1 {
			seen = sb.Len()
			L.work(0)
		}
		if k > 0 {
			sb.WriteString(sep)
		}
		switch {
		case v.isStr():
			sb.WriteString(v.str())
		case v.isInt():
			sb.Write(num.AppendInt(tmp[:0], v.int()))
		default:
			sb.Write(num.AppendFloat(tmp[:0], v.flt()))
		}
	}
	L.push(mkStr(sb.String()))
	return 1
}

func tabBadConcat(L *Thread, v Value, i int64) {
	L.errorf("invalid value (%s) at index %d in table for 'concat'", typeName(v), i)
}

func tabIntLen(i int64) int {
	n, u := 1, uint64(i)
	if i < 0 {
		n, u = 2, -u
	}
	for ; u >= 10; u /= 10 {
		n++
	}
	return n
}

func tabSort(L *Thread) int {
	r := L.tabArg(1, tabRW|tabL)
	n := r.length(L)
	if n < 2 {
		return 0
	}
	if n >= math.MaxInt32 {
		L.argError(1, "array too big")
	}
	f := L.arg(2)
	if k := f.kind(); k != KNil && k != KLuaFn && k != KGoFn {
		L.typeError(2, "function")
	}
	var lc luaCall
	var cost sortCost
	less := func(a, b Value) (bool, error) {
		cost.add(L, a, b)
		if a.isTable() || b.isTable() {
			if cl := L.g.metaFn(&a, &b, mmLt); cl != nil {
				if lc.L == nil {
					lc.begin(L, mkLua(cl))
				}
				lc.cl = cl
				return lc.call2(a, b), nil
			}
		}
		return L.lessThan(a, b), nil
	}
	if lc.begin(L, f) {
		less = func(a, b Value) (bool, error) { return lc.call2(a, b), nil }
	} else if !f.isNil() {
		less = func(a, b Value) (bool, error) {
			cost.add(L, Nil, Nil)
			fr := &L.frames[len(L.frames)-1]
			top := int(fr.top)
			if top+3 > len(L.stack) {
				L.grow(top + 3)
			}
			s := L.stack[top : top+3]
			s[0], s[1], s[2] = f, a, b
			fr.top += 3
			L.callAt(2, 1)
			fr = &L.frames[len(L.frames)-1]
			fr.top--
			return !L.stack[fr.top].falsy(), nil
		}
	}
	var err error
	inArr := r.t != nil && n <= int64(len(r.t.arr))
	L.g.chargeVals(n)
	switch {
	case inArr && f.isNil() && tabSortSame(L, r.t.arr[:n]):
	case inArr || r.t != nil && n <= 1<<24:
		err = tabSortCopy(L, r.t, int(n), less)
	default:
		if n <= sortx.MaxIndexed {
			L.checkAlloc(4 * n)
		}
		L.work(0)
		err = sortx.Sort(&tabSorter{L, r, less, &cost}, int(n))
	}
	if lc.L != nil {
		lc.end()
	}
	if err != nil {
		L.errorf("%s", err.Error())
	}
	return 0
}

type sortCost int

func (c *sortCost) add(L *Thread, a, b Value) {
	*c += 2
	if a.isStr() && b.isStr() {
		*c += sortCost(min(len(a.str()), len(b.str())) >> 6)
	}
	if *c >= workEvery {
		L.work(int(*c))
		*c = 0
	}
}

func tabSortCopy(L *Thread, t *Table, n int, less func(a, b Value) (bool, error)) error {
	if n > len(t.arr) {
		L.checkAlloc(16 * int64(n))
	}
	L.work(0)
	s := make([]Value, n)
	for i := copy(s, t.arr); i < n; i++ {
		if i%workEvery == 0 {
			L.work(0)
		}
		s[i] = t.getInt(int64(i + 1))
	}
	defer func() {
		if n <= len(t.arr) {
			t.arrPut(L, 0, s)
			return
		}
		for i, v := range s {
			t.setInt(L, int64(i+1), v)
		}
	}()
	if n >= sortFar && s[0].isTable() {
		var sum uint32
		err := sortx.FuncAhead(s, less, func(a, b Value) { sum += sortTouch(a) + sortTouch(b) })
		runtime.KeepAlive(sum)
		return err
	}
	return sortx.Func(s, less)
}

const sortFar = 1 << 14

func sortTouch(v Value) uint32 {
	if v.p == nil || (*hdr)(v.p).kind != KTable {
		return 0
	}
	if n := (*Table)(v.p).node; n != nil {
		return (*node)(n).h
	}
	return 0
}

type tabSorter struct {
	L    *Thread
	r    tabRef
	less func(a, b Value) (bool, error)
	cost *sortCost
}

func (s *tabSorter) Less(i, j int) (bool, error) {
	return s.less(s.r.get(s.L, int64(i+1)), s.r.get(s.L, int64(j+1)))
}

func (s *tabSorter) Swap(i, j int) error {
	s.cost.add(s.L, Nil, Nil)
	a, b := s.r.get(s.L, int64(i+1)), s.r.get(s.L, int64(j+1))
	s.r.set(s.L, int64(i+1), b)
	s.r.set(s.L, int64(j+1), a)
	return nil
}

func tabSortSame(L *Thread, a []Value) bool {
	k := a[0].kind()
	if k != KInt && k != KFloat && k != KString {
		return false
	}
	for _, v := range a[1:] {
		if v.kind() != k {
			return false
		}
	}
	L.work(0)
	switch k {
	case KInt:
		s := make([]int64, len(a))
		for i, v := range a {
			s[i] = v.int()
		}
		sortx.IntsTick(s, L.work)
		for i, x := range s {
			a[i].n = uint64(x)
		}
	case KFloat:
		s := make([]float64, len(a))
		for i, v := range a {
			s[i] = v.flt()
		}
		_ = sortx.FloatsTick(s, L.work)
		for i, x := range s {
			a[i] = mkFloat(x)
		}
	default:
		tabSortStrings(L, a)
	}
	return true
}

type tabStrKey struct {
	key uint64
	s   *strObj
}

func tabSortStrings(L *Thread, a []Value) {
	cost := 0
	s := make([]tabStrKey, len(a))
	for i, v := range a {
		o := v.strObj()
		s[i] = tabStrKey{tabPrefix(o.s), o}
	}
	slices.SortFunc(s, func(x, y tabStrKey) int {
		if cost++; cost >= workEvery {
			L.work(cost)
			cost = 0
		}
		if x.key != y.key {
			if x.key < y.key {
				return -1
			}
			return 1
		}
		cost += min(len(x.s.s), len(y.s.s)) >> 6
		return cmp.Compare(x.s.s, y.s.s)
	})
	for i, x := range s {
		a[i] = mkStrObj(x.s)
	}
}

func tabPrefix(s string) (k uint64) {
	if len(s) >= 8 {
		return uint64(s[0])<<56 | uint64(s[1])<<48 | uint64(s[2])<<40 | uint64(s[3])<<32 |
			uint64(s[4])<<24 | uint64(s[5])<<16 | uint64(s[6])<<8 | uint64(s[7])
	}
	for i := 0; i < len(s); i++ {
		k |= uint64(s[i]) << (56 - 8*i)
	}
	return k
}
