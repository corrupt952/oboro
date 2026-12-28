package oboro

import (
	"math"
	"unsafe"

	"github.com/corrupt952/oboro/internal/num"
)

var numLoopSeen func(l *numLoop, x uint16, base unsafe.Pointer)

type nIn struct {
	op      uint8
	want    uint8
	a, b, c uint8
	_       uint8
	exit    uint16
	imm     uint64
	jmp     int64
}

const (
	nInSize = unsafe.Sizeof(nIn{})
	valueN  = unsafe.Offsetof(Value{}.n)
)

const (
	numLoopMin = 6
	numLoopTry = 32
)

const (
	nExit = iota
	nMov
	nSet
	nI2F
	nJmp
	nLoop
	nForI
	nForF
	nPrepI
	nPrepF
	nAddI
	nAddIK
	nSubI
	nRSubIK
	nMulI
	nMulIK
	nModI
	nModIK
	nDivI
	nDivIK
	nAnd
	nAndK
	nOr
	nOrK
	nXor
	nXorK
	nShlK
	nShrK
	nNot
	nNegI
	nAddF
	nAddFK
	nSubF
	nRSubFK
	nMulF
	nMulFK
	nDivF
	nDivFK
	nRDivFK
	nFloorF
	nFloorFK
	nNegF
	nLtI
	nLeI
	nEqI
	nLtIK
	nLeIK
	nGtIK
	nGeIK
	nEqIK
	nLtF
	nLeF
	nEqF
	nLtFK
	nLeFK
	nGtFK
	nGeFK
	nEqFK
	nMovP
	nTest
	nNotB
	nGet
	nGetB
	nGetT
	nPut
	nPutB
	nPutK
	nUp
	nUpT
	nLen

	nMulFAddF
	nMulFAddFL
	nMulFKAddF
	nMulFKAddFK
	nMulFKSubF
	nI2FDivF
	nI2FFloorFK
	nDivFAddF
	nAddFForI
	nAddIForI
	nAddIModIK
	nMulIAddI
	nMulIKAddI
	nGetAddI
	nGetMulF
	nGetTGet
	nPutKForI
	nEnd
)

type nTag struct {
	r, t uint8
	out  bool
}
type nOut struct {
	pc      int32
	op      opcode
	natural bool
	tags    []nTag
}

const (
	tNone = iota
	tInt
	tFloat
	tMix
	tBool
	tTab
	tNil
)

type numLoop struct {
	need []nTag
	code []nIn
	outs []nOut
	fail uint8
	runs uint8
	iter int64
	key  int32
}

func nR(b unsafe.Pointer, r uint8) *uint64 {
	return (*uint64)(unsafe.Add(b, uintptr(r)*valueSize+valueN))
}
func nF(b unsafe.Pointer, r uint8) *float64 {
	return (*float64)(unsafe.Add(b, uintptr(r)*valueSize+valueN))
}

func floorDiv(x, y float64) float64 {
	q := x / y
	if q > -1<<52 && q < 1<<52 {
		t := float64(int64(q))
		if t > q {
			t--
		}
		if t == 0 {
			return math.Copysign(t, q)
		}
		return t
	}
	return q
}

var nPairs = map[[2]uint8]uint8{
	{nMulF, nAddF}: nMulFAddF, {nMulFK, nAddF}: nMulFKAddF, {nMulFK, nAddFK}: nMulFKAddFK, {nMulFK, nSubF}: nMulFKSubF,
	{nI2F, nDivF}: nI2FDivF, {nI2F, nFloorFK}: nI2FFloorFK, {nDivF, nAddF}: nDivFAddF, {nAddF, nForI}: nAddFForI,
	{nAddI, nForI}: nAddIForI, {nAddI, nModIK}: nAddIModIK, {nMulI, nAddI}: nMulIAddI, {nMulIK, nAddI}: nMulIKAddI,
	{nGet, nAddI}: nGetAddI, {nGet, nMulF}: nGetMulF, {nGetT, nGet}: nGetTGet, {nPutK, nForI}: nPutKForI,
}

func pair(i, j *nIn) uint8 {
	o := nPairs[[2]uint8{i.op, j.op}]
	switch o {
	case nMulFAddF:
		if j.c == i.a && j.b != i.a {
			return o
		} else if j.b == i.a && j.c != i.a {
			return nMulFAddFL
		}
		return 0
	case nMulFKAddF, nMulFKSubF, nI2FDivF, nDivFAddF:
		if j.c != i.a || j.b == i.a {
			return 0
		}
	case nMulFKAddFK, nI2FFloorFK:
		if j.b != i.a {
			return 0
		}
	}
	return o
}

func slot(t *Table, k uint64) *Value {
	if k--; k < uint64(len(t.arr)) {
		return (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(k)*valueSize))
	}
	return nil
}

func (l *numLoop) run(b unsafe.Pointer, cl *closure, budget int64) (uint16, int64) {
	p := unsafe.Pointer(unsafe.SliceData(l.code))
	for {
		i := (*nIn)(p)
		p = unsafe.Add(p, nInSize)
		var r bool
		switch i.op {
		case nExit:
			return i.exit, budget
		case nMov:
			*nR(b, i.a) = *nR(b, i.b)
			continue
		case nSet:
			*nR(b, i.a) = i.imm
			continue
		case nI2F:
			*nF(b, i.a) = float64(int64(*nR(b, i.b)))
			continue
		case nJmp:
			p = unsafe.Add(p, i.jmp)
			continue
		case nLoop:
			if budget <= 0 {
				return i.exit, budget
			}
			budget--
			p = unsafe.Add(p, i.jmp)
			continue
		case nForI:
			if budget <= 0 {
				return i.exit, budget
			}
			n := nR(b, i.a+1)
			if *n == 0 {
				continue
			}
			*n--
			x := *nR(b, i.a) + *nR(b, i.a+2)
			*nR(b, i.a) = x
			*nR(b, i.a+3) = x
			budget--
			p = unsafe.Add(p, i.jmp)
			continue
		case nForF:
			if budget <= 0 {
				return i.exit, budget
			}
			step, lim := *nF(b, i.a+2), *nF(b, i.a+1)
			x := *nF(b, i.a) + step
			if step > 0 {
				if !(x <= lim) {
					continue
				}
			} else if !(lim <= x) {
				continue
			}
			*nF(b, i.a) = x
			*nF(b, i.a+3) = x
			budget--
			p = unsafe.Add(p, i.jmp)
			continue
		case nPrepI:
			x, lim, step := int64(*nR(b, i.a)), int64(*nR(b, i.a+1)), int64(*nR(b, i.a+2))
			if step == 0 {
				return i.exit, budget
			}
			var n uint64
			if step > 0 {
				if x > lim {
					p = unsafe.Add(p, i.jmp)
					continue
				}
				n = uint64(lim) - uint64(x)
				if step != 1 {
					n /= uint64(step)
				}
			} else {
				if x < lim {
					p = unsafe.Add(p, i.jmp)
					continue
				}
				n = (uint64(x) - uint64(lim)) / (uint64(-(step + 1)) + 1)
			}
			*nR(b, i.a+1) = n
			*nR(b, i.a+3) = uint64(x)
			continue
		case nPrepF:
			var x, lim, step float64
			if i.want&1 != 0 {
				x = float64(int64(*nR(b, i.a)))
			} else {
				x = *nF(b, i.a)
			}
			if i.want&2 != 0 {
				lim = float64(int64(*nR(b, i.a+1)))
			} else {
				lim = *nF(b, i.a+1)
			}
			if i.want&4 != 0 {
				step = float64(int64(*nR(b, i.a+2)))
			} else {
				step = *nF(b, i.a+2)
			}
			if step == 0 {
				return i.exit, budget
			}
			if step > 0 && lim < x || !(step > 0) && x < lim {
				p = unsafe.Add(p, i.jmp)
				continue
			}
			*nF(b, i.a) = x
			*nF(b, i.a+1) = lim
			*nF(b, i.a+2) = step
			*nF(b, i.a+3) = x
			continue
		case nAddI:
			*nR(b, i.a) = *nR(b, i.b) + *nR(b, i.c)
			continue
		case nAddIK:
			*nR(b, i.a) = *nR(b, i.b) + i.imm
			continue
		case nSubI:
			*nR(b, i.a) = *nR(b, i.b) - *nR(b, i.c)
			continue
		case nRSubIK:
			*nR(b, i.a) = i.imm - *nR(b, i.b)
			continue
		case nMulI:
			*nR(b, i.a) = *nR(b, i.b) * *nR(b, i.c)
			continue
		case nMulIK:
			*nR(b, i.a) = *nR(b, i.b) * i.imm
			continue
		case nModI, nModIK, nDivI, nDivIK:
			y := i.imm
			if i.op == nModI || i.op == nDivI {
				y = *nR(b, i.c)
			}
			x := *nR(b, i.b)
			if int64(y) <= 0 {
				return i.exit, budget
			}
			if i.op <= nModIK {
				if (x|y)>>32 == 0 {
					*nR(b, i.a) = uint64(uint32(x) % uint32(y))
					continue
				}
				m := int64(x) % int64(y)
				if m < 0 {
					m += int64(y)
				}
				*nR(b, i.a) = uint64(m)
				continue
			}
			if (x|y)>>32 == 0 {
				*nR(b, i.a) = uint64(uint32(x) / uint32(y))
				continue
			}
			q := int64(x) / int64(y)
			if int64(x) < 0 && q*int64(y) != int64(x) {
				q--
			}
			*nR(b, i.a) = uint64(q)
			continue
		case nAnd:
			*nR(b, i.a) = *nR(b, i.b) & *nR(b, i.c)
			continue
		case nAndK:
			*nR(b, i.a) = *nR(b, i.b) & i.imm
			continue
		case nOr:
			*nR(b, i.a) = *nR(b, i.b) | *nR(b, i.c)
			continue
		case nOrK:
			*nR(b, i.a) = *nR(b, i.b) | i.imm
			continue
		case nXor:
			*nR(b, i.a) = *nR(b, i.b) ^ *nR(b, i.c)
			continue
		case nXorK:
			*nR(b, i.a) = *nR(b, i.b) ^ i.imm
			continue
		case nShlK:
			*nR(b, i.a) = *nR(b, i.b) << (i.imm & 63)
			continue
		case nShrK:
			*nR(b, i.a) = *nR(b, i.b) >> (i.imm & 63)
			continue
		case nNot:
			*nR(b, i.a) = ^*nR(b, i.b)
			continue
		case nNegI:
			*nR(b, i.a) = -*nR(b, i.b)
			continue
		case nAddF:
			*nF(b, i.a) = *nF(b, i.b) + *nF(b, i.c)
			continue
		case nAddFK:
			*nF(b, i.a) = *nF(b, i.b) + math.Float64frombits(i.imm)
			continue
		case nSubF:
			*nF(b, i.a) = *nF(b, i.b) - *nF(b, i.c)
			continue
		case nRSubFK:
			*nF(b, i.a) = math.Float64frombits(i.imm) - *nF(b, i.b)
			continue
		case nMulF:
			*nF(b, i.a) = *nF(b, i.b) * *nF(b, i.c)
			continue
		case nMulFK:
			*nF(b, i.a) = *nF(b, i.b) * math.Float64frombits(i.imm)
			continue
		case nDivF:
			*nF(b, i.a) = *nF(b, i.b) / *nF(b, i.c)
			continue
		case nDivFK:
			*nF(b, i.a) = *nF(b, i.b) / math.Float64frombits(i.imm)
			continue
		case nRDivFK:
			*nF(b, i.a) = math.Float64frombits(i.imm) / *nF(b, i.b)
			continue
		case nFloorF:
			*nF(b, i.a) = floorDiv(*nF(b, i.b), *nF(b, i.c))
			continue
		case nFloorFK:
			*nF(b, i.a) = floorDiv(*nF(b, i.b), math.Float64frombits(i.imm))
			continue
		case nNegF:
			*nF(b, i.a) = -*nF(b, i.b)
			continue
		case nMovP:
			*atR(b, i.a) = *atR(b, i.b)
			continue
		case nNotB:
			*nR(b, i.a) = *nR(b, i.b) ^ 1
			continue
		case nGet, nGetB, nGetT:
			t := (*Table)(atR(b, i.b).p)
			x := *nR(b, i.c) - 1
			if x >= uint64(len(t.arr)) {
				return i.exit, budget
			}
			v := (*Value)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
			if i.op == nGet {
				if uint64(uintptr(v.p)) != i.imm {
					return i.exit, budget
				}
				*nR(b, i.a) = v.n
				continue
			}
			if i.op == nGetB {
				if v.p == unsafe.Pointer(&hTrue) {
					*nR(b, i.a) = 1
				} else if v.p == unsafe.Pointer(&hFalse) {
					*nR(b, i.a) = 0
				} else {
					return i.exit, budget
				}
				continue
			}
			if v.p == nil || (*hdr)(v.p).kind != KTable {
				return i.exit, budget
			}
			if d := atR(b, i.a); d.p == v.p {
				d.n = 0
			} else {
				*d = Value{p: v.p}
			}
			continue
		case nPut, nPutB, nPutK:
			t := (*Table)(atR(b, i.a).p)
			x := *nR(b, i.b) - 1
			n, tag := i.imm, uintptr(i.jmp)
			if i.op == nPut {
				n, tag = *nR(b, i.c), uintptr(i.imm)
			} else if i.op == nPutB {
				tag = uintptr(unsafe.Pointer(&hFalse))
				if n = 0; *nR(b, i.c) != 0 {
					tag = uintptr(unsafe.Pointer(&hTrue))
				}
			}
			if x >= uint64(len(t.arr)) {
				if x != uint64(len(t.arr)) || x >= uint64(cap(t.arr)) || !t.raw || t.lnode != 0 || t.meta != nil {
					return i.exit, budget
				}
				t.arr = t.arr[:x+1]
			}
			v := (*rawValue)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(t.arr)), uintptr(x)*valueSize))
			if v.p == tag {
				v.n = n
				continue
			}
			if !t.raw || t.meta != nil {
				return i.exit, budget
			}
			*v = rawValue{tag, n}
			continue
		case nUp:
			v := cl.up(uint32(i.b)).v
			if uint64(uintptr(v.p)) != i.imm {
				return i.exit, budget
			}
			*nR(b, i.a) = v.n
			continue
		case nUpT:
			v := cl.up(uint32(i.b)).v
			if v.p == nil || (*hdr)(v.p).kind != KTable {
				return i.exit, budget
			}
			*atR(b, i.a) = Value{p: v.p}
			continue
		case nLen:
			t := (*Table)(atR(b, i.b).p)
			n := uint64(len(t.arr))
			if t.meta != nil || t.lnode != 0 || n == 0 || t.arr[n-1].p == nil {
				return i.exit, budget
			}
			*nR(b, i.a) = n
			continue
		case nTest:
			r = *nR(b, i.b) != 0
		case nMulFAddF:
			j := (*nIn)(p)
			x := float64(*nF(b, i.b) * *nF(b, i.c))
			y := *nF(b, j.b) + x
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nMulFAddFL:
			j := (*nIn)(p)
			x := float64(*nF(b, i.b) * *nF(b, i.c))
			y := x + *nF(b, j.c)
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nMulFKAddF:
			j := (*nIn)(p)
			x := float64(*nF(b, i.b) * math.Float64frombits(i.imm))
			y := *nF(b, j.b) + x
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nMulFKAddFK:
			j := (*nIn)(p)
			x := float64(*nF(b, i.b) * math.Float64frombits(i.imm))
			y := x + math.Float64frombits(j.imm)
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nMulFKSubF:
			j := (*nIn)(p)
			x := float64(*nF(b, i.b) * math.Float64frombits(i.imm))
			y := *nF(b, j.b) - x
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nI2FDivF:
			j := (*nIn)(p)
			x := float64(int64(*nR(b, i.b)))
			y := *nF(b, j.b) / x
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nI2FFloorFK:
			j := (*nIn)(p)
			x := float64(int64(*nR(b, i.b)))
			*nF(b, i.a) = x
			*nF(b, j.a) = floorDiv(x, math.Float64frombits(j.imm))
			p = unsafe.Add(p, nInSize)
			continue
		case nDivFAddF:
			j := (*nIn)(p)
			x := *nF(b, i.b) / *nF(b, i.c)
			y := *nF(b, j.b) + x
			*nF(b, i.a) = x
			*nF(b, j.a) = y
			p = unsafe.Add(p, nInSize)
			continue
		case nAddFForI:
			j := (*nIn)(p)
			*nF(b, i.a) = *nF(b, i.b) + *nF(b, i.c)
			if n := nR(b, j.a+1); *n != 0 && budget > 0 {
				*n--
				x := *nR(b, j.a) + *nR(b, j.a+2)
				*nR(b, j.a) = x
				*nR(b, j.a+3) = x
				budget--
				p = unsafe.Add(p, int64(nInSize)+j.jmp)
			}
			continue
		case nAddIForI:
			j := (*nIn)(p)
			*nR(b, i.a) = *nR(b, i.b) + *nR(b, i.c)
			if n := nR(b, j.a+1); *n != 0 && budget > 0 {
				*n--
				x := *nR(b, j.a) + *nR(b, j.a+2)
				*nR(b, j.a) = x
				*nR(b, j.a+3) = x
				budget--
				p = unsafe.Add(p, int64(nInSize)+j.jmp)
			}
			continue
		case nAddIModIK:
			j := (*nIn)(p)
			x := *nR(b, i.b) + *nR(b, i.c)
			*nR(b, i.a) = x
			if y := *nR(b, j.b); (y|j.imm)>>32 == 0 {
				*nR(b, j.a) = uint64(uint32(y) % uint32(j.imm))
			} else {
				m := int64(y) % int64(j.imm)
				if m < 0 {
					m += int64(j.imm)
				}
				*nR(b, j.a) = uint64(m)
			}
			p = unsafe.Add(p, nInSize)
			continue
		case nMulIAddI:
			j := (*nIn)(p)
			*nR(b, i.a) = *nR(b, i.b) * *nR(b, i.c)
			*nR(b, j.a) = *nR(b, j.b) + *nR(b, j.c)
			p = unsafe.Add(p, nInSize)
			continue
		case nMulIKAddI:
			j := (*nIn)(p)
			*nR(b, i.a) = *nR(b, i.b) * i.imm
			*nR(b, j.a) = *nR(b, j.b) + *nR(b, j.c)
			p = unsafe.Add(p, nInSize)
			continue
		case nGetAddI:
			j := (*nIn)(p)
			v := slot((*Table)(atR(b, i.b).p), *nR(b, i.c))
			if v == nil || uint64(uintptr(v.p)) != i.imm {
				return i.exit, budget
			}
			*nR(b, i.a) = v.n
			*nR(b, j.a) = *nR(b, j.b) + *nR(b, j.c)
			p = unsafe.Add(p, nInSize)
			continue
		case nGetMulF:
			j := (*nIn)(p)
			v := slot((*Table)(atR(b, i.b).p), *nR(b, i.c))
			if v == nil || uint64(uintptr(v.p)) != i.imm {
				return i.exit, budget
			}
			*nR(b, i.a) = v.n
			*nF(b, j.a) = *nF(b, j.b) * *nF(b, j.c)
			p = unsafe.Add(p, nInSize)
			continue
		case nGetTGet:
			j := (*nIn)(p)
			v := slot((*Table)(atR(b, i.b).p), *nR(b, i.c))
			if v == nil || v.p == nil || (*hdr)(v.p).kind != KTable {
				return i.exit, budget
			}
			if d := atR(b, i.a); d.p == v.p {
				d.n = 0
			} else {
				*d = Value{p: v.p}
			}
			w := slot((*Table)(atR(b, j.b).p), *nR(b, j.c))
			if w == nil || uint64(uintptr(w.p)) != j.imm {
				continue
			}
			*nR(b, j.a) = w.n
			p = unsafe.Add(p, nInSize)
			continue
		case nPutKForI:
			j := (*nIn)(p)
			t := (*Table)(atR(b, i.a).p)
			v := (*rawValue)(unsafe.Pointer(slot(t, *nR(b, i.b))))
			if v == nil || !t.raw || t.meta != nil {
				p = unsafe.Pointer(i)
				i.op = nPutK
				continue
			}
			*v = rawValue{uintptr(i.jmp), i.imm}
			if n := nR(b, j.a+1); *n != 0 && budget > 0 {
				*n--
				x := *nR(b, j.a) + *nR(b, j.a+2)
				*nR(b, j.a) = x
				*nR(b, j.a+3) = x
				budget--
				p = unsafe.Add(p, int64(nInSize)+j.jmp)
			}
			continue
		case nLtI:
			r = int64(*nR(b, i.b)) < int64(*nR(b, i.c))
		case nLeI:
			r = int64(*nR(b, i.b)) <= int64(*nR(b, i.c))
		case nEqI:
			r = *nR(b, i.b) == *nR(b, i.c)
		case nLtIK:
			r = int64(*nR(b, i.b)) < int64(i.imm)
		case nLeIK:
			r = int64(*nR(b, i.b)) <= int64(i.imm)
		case nGtIK:
			r = int64(*nR(b, i.b)) > int64(i.imm)
		case nGeIK:
			r = int64(*nR(b, i.b)) >= int64(i.imm)
		case nEqIK:
			r = *nR(b, i.b) == i.imm
		case nLtF:
			r = *nF(b, i.b) < *nF(b, i.c)
		case nLeF:
			r = *nF(b, i.b) <= *nF(b, i.c)
		case nEqF:
			r = *nF(b, i.b) == *nF(b, i.c)
		case nLtFK:
			r = *nF(b, i.b) < math.Float64frombits(i.imm)
		case nLeFK:
			r = *nF(b, i.b) <= math.Float64frombits(i.imm)
		case nGtFK:
			r = *nF(b, i.b) > math.Float64frombits(i.imm)
		case nGeFK:
			r = *nF(b, i.b) >= math.Float64frombits(i.imm)
		case nEqFK:
			r = *nF(b, i.b) == math.Float64frombits(i.imm)
		}
		if r == (i.want != 0) {
			p = unsafe.Add(p, i.jmp)
		}
	}
}

func numeric(o opcode) bool {
	switch o {
	case opMove, opLoadI, opLoadK, opJmp, opLoop, opForPrep, opForLoop, opUnm, opBNot, opKArith,
		opAdd, opSub, opMul, opDiv, opMod, opIDiv, opBAnd, opBOr, opBXor,
		opAddK, opSubK, opMulK, opDivK, opModK, opIDivK, opPowK, opBAndK, opBOrK, opBXorK, opShlK, opShrK,
		opEqJ, opLtJ, opLeJ, opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ,
		opGetIndex, opGetInt, opSetIndex, opSetIndexK, opSetInt, opGetUp, opLen, opTest, opTestSet, opNot, opLoadBool:
		return true
	}
	return false
}

func markLoops(p *proto) {
	if !numLoopOn || p.MaxStack > 253 {
		return
	}
	lastBad := -1
	for n, i := range p.Code {
		o := i.op()
		if !numeric(o) {
			lastBad = n
			continue
		}
		if o != opForLoop && o != opLoop {
			continue
		}
		t := n + 1 + int(i.sj())
		if t >= 0 && t <= n && lastBad < t && len(p.loops) < math.MaxUint16 {
			f := opcode(fuseNumFor)
			if o == opLoop {
				f = fuseNumLoop
			}
			p.Code[n] = i&^0xffff00ff | instr(f) | instr(len(p.loops))<<16
			p.loops = append(p.loops, nil)
		}
	}
}

func tagOf(v *Value) uint8 {
	switch v.p {
	case unsafe.Pointer(&hInt):
		return tInt
	case unsafe.Pointer(&hFloat):
		return tFloat
	case unsafe.Pointer(&hTrue), unsafe.Pointer(&hFalse):
		return tBool
	}
	if v.isTable() {
		return tTab
	}
	return tNone
}

func tagAddr(t uint8) uint64 {
	if t == tFloat {
		return uint64(uintptr(unsafe.Pointer(&hFloat)))
	}
	return uint64(uintptr(unsafe.Pointer(&hInt)))
}

// Pass at as int rather than int32: Go 1.27.5 arm64 left stale upper bits in slice indexing.
func (L *Thread) numLoop(cl *closure, at int, i instr, base unsafe.Pointer) int32 {
	if L.trace {
		return -1
	}
	p := cl.p
	l := p.loops[i.b()]
	for try := 0; ; try++ {
		if l != nil && l.code != nil {
			ok := true
			for _, t := range l.need {
				if tagOf(atR(base, t.r)) != t.t {
					ok = false
					break
				}
			}
			if ok {
				break
			}
		}
		if l == nil {
			l = &numLoop{key: int32(at)}
			p.loops[i.b()] = l
		}
		if l.fail++; try > 0 || l.fail > 4 {
			p.Code[at] = p.Code[at].unfuse()
			return -1
		}
		if !l.build(cl, base) {
			l.code = nil
			return -1
		}
		l.code = append(l.code, nIn{}) // sentinel so run's pre-increment stays in bounds
	}
	for _, t := range l.need {
		if v := atR(base, t.r); t.t == tBool {
			v.n = 0
			if v.p == unsafe.Pointer(&hTrue) {
				v.n = 1
			}
		}
	}
	x, n := l.run(base, cl, L.g.budget)
	l.runs++
	if l.iter += L.g.budget - n; l.runs == numLoopTry {
		if l.iter < numLoopTry*numLoopMin {
			p.Code[at] = p.Code[at].unfuse()
		}
		l.runs, l.iter = 0, 0
	}
	L.g.budget = n
	*nR(base, p.MaxStack), *nR(base, p.MaxStack+1) = 0, 0
	o := &l.outs[x]
	if numLoopSeen != nil {
		defer numLoopSeen(l, x, base)
	}
	for _, t := range o.tags {
		q := unsafe.Pointer(&hInt)
		v := atR(base, t.r)
		switch t.t {
		case tFloat:
			q = unsafe.Pointer(&hFloat)
		case tTab:
			continue
		case tNil:
			*v = Value{}
			continue
		case tBool:
			if q = unsafe.Pointer(&hFalse); v.n != 0 {
				q = unsafe.Pointer(&hTrue)
			}
			v.n = 0
		}
		if v.p != q {
			v.p = q
		}
	}
	return o.pc
}

func atR(b unsafe.Pointer, r uint8) *Value { return (*Value)(unsafe.Add(b, uintptr(r)*valueSize)) }

type nState [256]uint8

type nBuild struct {
	l       *numLoop
	p       *proto
	lo, hi  int
	base    unsafe.Pointer
	in      []*nState
	entry   nState
	written [256]bool
	again   bool
	bad     bool
	emit    bool
	at      int
	cur     nState
	live    []nSet256
	first   []int32
	cl      *closure
	smp     [256]*Table
}

func (b *nBuild) need(r uint8, out bool) {
	if b.again {
		return
	}
	if b.entry[r] == tNone {
		t := tagOf(atR(b.base, r))
		if t == tNone {
			b.bad = true
			return
		}
		b.entry[r] = t
		b.l.need = append(b.l.need, nTag{r, t, out})
		if t == tBool {
			b.written[r] = true // converted to 0/1 on entry; must restore on exit
		} else if t == tTab {
			b.smp[r] = atR(b.base, r).tab()
		}
		b.again = true
		return
	}
	b.bad = true
}

func (b *nBuild) typ(r uint32) uint8 {
	t := b.cur[uint8(r)]
	if t == tNone || t == tMix {
		b.need(uint8(r), false)
		return tInt
	}
	return t
}

func (b *nBuild) set(r uint32, t uint8) {
	b.cur[uint8(r)] = t
	b.written[uint8(r)] = true
}

func (b *nBuild) flow(to int) {
	if to < b.lo || to > b.hi {
		return
	}
	s := b.in[to-b.lo]
	if s == nil {
		s = new(nState)
		*s = b.cur
		b.in[to-b.lo] = s
		b.at |= 1 << 30
		return
	}
	for r, t := range b.cur {
		if s[r] != t && s[r] != tMix {
			s[r] = tMix
			b.at |= 1 << 30
		}
	}
}

func (b *nBuild) out(pc int, s *nState) uint16 {
	o := nOut{pc: int32(pc), op: b.p.Code[b.at&^(1<<30)].op(), natural: s == &b.cur}
	for r := range s {
		if !b.written[r] {
			continue
		}
		switch s[r] {
		case tInt, tFloat, tBool, tTab:
			o.tags = append(o.tags, nTag{r: uint8(r), t: s[r]})
		case tMix:
			if b.again {
				continue
			}
			if b.live == nil {
				b.live = liveRegs(b.p)
			}
			if !b.live[pc].has(uint32(r)) {
				o.tags = append(o.tags, nTag{r: uint8(r), t: tNil})
			} else if b.entry[r] == tNone && tagOf(atR(b.base, uint8(r))) != tNone {
				b.need(uint8(r), true)
			} else {
				b.bad = true
			}
		}
	}
	if len(b.l.outs) >= math.MaxUint16 {
		b.bad = true
		return 0
	}
	b.l.outs = append(b.l.outs, o)
	return uint16(len(b.l.outs) - 1)
}

func (l *numLoop) build(cl *closure, base unsafe.Pointer) bool {
	p := cl.p
	hi := int(l.key)
	lo := hi + 1 + int(p.Code[hi].sj())
	l.need, l.code = nil, nil
	b := &nBuild{l: l, cl: cl, p: p, lo: lo, hi: hi, base: base, first: make([]int32, hi-lo+1)}
	for {
		b.again = false
		b.in = make([]*nState, hi-lo+1)
		b.in[0] = new(nState)
		*b.in[0] = b.entry
		l.code, l.outs, b.emit = nil, make([]nOut, 1), false
		for ch := true; ch && !b.again && !b.bad; {
			ch = false
			for n := lo; n <= hi; n++ {
				if s := b.in[n-lo]; s != nil {
					b.at = n
					b.cur = *s
					b.step(n)
					ch = ch || b.at&(1<<30) != 0
				}
				if b.again || b.bad {
					break
				}
			}
		}
		if b.again {
			b.bad = false
			continue
		}
		if b.bad {
			return false
		}
		b.emit = true
		for n := lo; n <= hi && !b.bad && !b.again; n++ {
			b.first[n-lo], b.at = int32(len(l.code)), n
			if s := b.in[n-lo]; s != nil {
				b.cur = *s
				b.step(n)
			}
		}
		if b.again {
			b.bad = false
			continue
		}
		if b.bad {
			return false
		}
		break
	}
	n := len(l.code)
	for j := 0; j < n; j++ {
		i := &l.code[j]
		if !i.jumps() {
			continue
		}
		to := int(i.jmp)
		var t int
		if to >= lo && to <= hi {
			t = int(b.first[to-lo])
		} else {
			t = len(l.code)
			l.code = append(l.code, nIn{op: nExit, exit: l.code[j].exit})
			i = &l.code[j]
		}
		i.jmp = int64(t-j-1) * int64(nInSize)
	}
	for j := 0; j+1 < n; j++ {
		if o := pair(&l.code[j], &l.code[j+1]); o != 0 {
			l.code[j].op = o
		}
	}
	l.code = append(l.code, nIn{op: nExit})
	return !b.bad
}

func (i *nIn) jumps() bool {
	return i.op >= nJmp && i.op <= nPrepF || i.op >= nLtI && i.op <= nEqFK || i.op == nTest
}

func (b *nBuild) put(i nIn) {
	if b.emit {
		b.l.code = append(b.l.code, i)
	}
}

func (b *nBuild) here(n int) uint16 {
	if !b.emit {
		return 0
	}
	return b.out(n, b.in[n-b.lo])
}

func (b *nBuild) leave(to int) uint16 {
	if !b.emit || to >= b.lo && to <= b.hi {
		return 0
	}
	return b.out(to, &b.cur)
}

func (b *nBuild) flt(r uint32, k uint8) uint8 {
	switch b.typ(r) {
	case tFloat:
		return uint8(r)
	case tBool, tTab:
		b.bad = true
	}
	t := b.p.MaxStack + k
	b.put(nIn{op: nI2F, a: t, b: uint8(r)})
	return t
}

func (b *nBuild) step(n int) {
	i := b.p.Code[n]
	A, B, C := i.a(), i.b(), i.c()
	a := uint8(A)
	k := func(x uint32) Value { return b.p.K[x] }
	fk := func(v Value) uint64 { return math.Float64bits(toFloat(v)) }
	next := n + 1
	switch o := i.op(); o {
	case opMove:
		if x := (nIn{op: nMov, a: a, b: uint8(B)}); b.typ(B) == tTab {
			x.op, b.smp[a] = nMovP, b.smp[uint8(B)]
			b.put(x)
		} else {
			b.put(x)
		}
		b.set(A, b.cur[uint8(B)])
	case opLoadI:
		b.put(nIn{op: nSet, a: a, imm: uint64(int64(i.sj()))})
		b.set(A, tInt)
	case opLoadK:
		v := k(uint32(i.sj()))
		if !v.isNum() {
			b.bad = true
			return
		}
		b.put(nIn{op: nSet, a: a, imm: v.n})
		b.set(A, tagOf(&v))
	case opUnm, opBNot:
		x := nIn{op: nNegI, a: a, b: uint8(B)}
		if t := b.typ(B); t > tFloat {
			b.bad = true
		} else if t == tFloat {
			x.op = nNegF
			if o == opBNot {
				b.bad = true
			}
		} else if o == opBNot {
			x.op = nNot
		}
		b.put(x)
		b.set(A, b.cur[uint8(B)])
	case opAdd, opSub, opMul, opDiv, opIDiv, opMod, opBAnd, opBOr, opBXor:
		t, u := b.typ(B), b.typ(C)
		if t == tInt && u == tInt && o != opDiv {
			x := nIn{a: a, b: uint8(B), c: uint8(C)}
			switch o {
			case opAdd:
				x.op = nAddI
			case opSub:
				x.op = nSubI
			case opMul:
				x.op = nMulI
			case opIDiv:
				x.op, x.exit = nDivI, b.here(n)
			case opMod:
				x.op, x.exit = nModI, b.here(n)
			case opBAnd:
				x.op = nAnd
			case opBOr:
				x.op = nOr
			case opBXor:
				x.op = nXor
			}
			b.put(x)
			b.set(A, tInt)
			break
		}
		x := nIn{a: a, b: b.flt(B, 0), c: b.flt(C, 1)}
		switch o {
		case opAdd:
			x.op = nAddF
		case opSub:
			x.op = nSubF
		case opMul:
			x.op = nMulF
		case opDiv:
			x.op = nDivF
		case opIDiv:
			x.op = nFloorF
		default:
			b.bad = true
		}
		b.put(x)
		b.set(A, tFloat)
	case opAddK, opSubK, opMulK, opDivK, opIDivK, opModK, opPowK, opBAndK, opBOrK, opBXorK, opShlK, opShrK:
		v := k(C)
		if t := b.typ(B); t > tFloat {
			b.bad = true
			return
		} else if t == tInt && v.isInt() && o != opDivK && o != opPowK {
			x := nIn{a: a, b: uint8(B), imm: v.n}
			switch o {
			case opAddK:
				x.op = nAddIK
			case opSubK:
				x.op, x.imm = nAddIK, -v.n
			case opMulK:
				x.op = nMulIK
			case opIDivK:
				x.op, x.exit = nDivIK, b.here(n)
			case opModK:
				x.op, x.exit = nModIK, b.here(n)
			case opBAndK:
				x.op = nAndK
			case opBOrK:
				x.op = nOrK
			case opBXorK:
				x.op = nXorK
			case opShlK:
				x.op = nShlK
			case opShrK:
				x.op = nShrK
			}
			if (o == opShlK || o == opShrK) && v.n > 63 || (o == opIDivK || o == opModK) && v.int() <= 0 {
				b.bad = true
			}
			b.put(x)
			b.set(A, tInt)
			break
		}
		x := nIn{a: a, b: b.flt(B, 0), imm: fk(v)}
		switch o {
		case opAddK:
			x.op = nAddFK
		case opSubK:
			x.op, x.imm = nAddFK, x.imm^1<<63
			if v.isInt() && v.n == 0 { // PUC-Rio turns -0.0 - 0 into +0.0
				x.imm = 0
			}
		case opMulK:
			x.op = nMulFK
		case opDivK:
			x.op = nDivFK
		case opIDivK:
			x.op = nFloorFK
		case opPowK:
			x.op, x.c = nMulF, x.b
			b.bad = b.bad || toFloat(v) != 2
		default:
			b.bad = true
		}
		b.put(x)
		b.set(A, tFloat)
	case opKArith:
		v, m := k(B), mm(i.d())
		if t := b.typ(C); t > tFloat {
			b.bad = true
			return
		} else if t == tInt && v.isInt() && m != mmDiv {
			x := nIn{a: a, b: uint8(C), imm: v.n}
			switch m {
			case mmAdd:
				x.op = nAddIK
			case mmSub:
				x.op = nRSubIK
			case mmMul:
				x.op = nMulIK
			default:
				b.bad = true
			}
			b.put(x)
			b.set(A, tInt)
			break
		}
		x := nIn{a: a, b: b.flt(C, 0), imm: fk(v)}
		switch m {
		case mmAdd:
			x.op = nAddFK
		case mmSub:
			x.op = nRSubFK
		case mmMul:
			x.op = nMulFK
		case mmDiv:
			x.op = nRDivFK
		default:
			b.bad = true
		}
		b.put(x)
		b.set(A, tFloat)
	case opEqJ, opLtJ, opLeJ:
		r := B & 0xff
		t, u := b.typ(A), b.typ(r)
		if t != u || t == tTab || t == tBool && o != opEqJ {
			b.bad = true
			return
		}
		x := nIn{b: a, c: uint8(r), want: uint8(B >> 8)}
		x.op = map[opcode]uint8{opEqJ: nEqI, opLtJ: nLtI, opLeJ: nLeI}[o]
		if t == tFloat {
			x.op += nLtF - nLtI
		}
		b.branch(x, n)
	case opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ:
		v := k(B & 0x7fff)
		t := b.typ(A)
		if !v.isNum() {
			if o != opEqKJ {
				b.bad = true
				return
			}
			if s := tagOf(&v); s == tBool && t == tBool {
				b.branch(nIn{op: nEqIK, b: a, want: uint8(B >> 15), imm: uint64(b2i(v.p == unsafe.Pointer(&hTrue)))}, n)
				break
			}
			b.always(B>>15 == 0, n)
			return
		}
		if t > tFloat {
			if o != opEqKJ {
				b.bad = true
				return
			}
			b.always(B>>15 == 0, n)
			return
		}
		x := nIn{b: a, want: uint8(B >> 15), imm: v.n}
		x.op = map[opcode]uint8{opEqKJ: nEqIK, opLtKJ: nLtIK, opLeKJ: nLeIK, opGtKJ: nGtIK, opGeKJ: nGeIK}[o]
		if t == tFloat {
			if v.isInt() && v.n+1<<53 > 1<<54 {
				b.bad = true
			}
			x.op += nLtF - nLtI
			x.imm = fk(v)
		} else if v.isFloat() {
			w, ok := num.FloatToInt(v.flt())
			if !ok {
				b.bad = true
			}
			x.imm = uint64(w)
		}
		b.branch(x, n)
	case opLoadBool:
		b.put(nIn{op: nSet, a: a, imm: uint64(b2i(B != 0))})
		b.set(A, tBool)
	case opNot:
		if b.typ(B) == tBool {
			b.put(nIn{op: nNotB, a: a, b: uint8(B)})
		} else {
			b.put(nIn{op: nSet, a: a})
		}
		b.set(A, tBool)
	case opTest:
		if b.typ(A) != tBool {
			b.always(B != 0, n)
			return
		}
		b.branch(nIn{op: nTest, b: a, want: uint8(b2i(B != 0))}, n)
	case opTestSet:
		r := B & 0xff
		t := b.typ(r)
		if t == tBool || t == tTab {
			b.bad = true
			return
		}
		if B>>8 == 0 {
			break
		}
		b.put(nIn{op: nMov, a: a, b: uint8(r)})
		b.set(A, t)
		b.always(true, n)
		return
	case opGetIndex, opGetInt:
		x := nIn{op: nGet, a: a, b: uint8(B), c: uint8(C), exit: b.here(n)}
		if b.typ(B) != tTab {
			b.bad = true
			return
		}
		if o == opGetInt {
			x.c = b.p.MaxStack
			b.put(nIn{op: nSet, a: x.c, imm: uint64(C)})
		} else if b.typ(C) != tInt {
			b.bad = true
			return
		}
		t := b.smp[uint8(B)]
		if b.again {
			return
		}
		if t == nil || len(t.arr) == 0 {
			b.bad = true
			return
		}
		b.load(&x, &t.arr[len(t.arr)/2], nGetB, nGetT)
	case opGetUp:
		x := nIn{op: nUp, a: a, b: uint8(B), exit: b.here(n)}
		b.load(&x, b.cl.up(B).v, nEnd, nUpT)
	case opLen:
		if b.typ(B) != tTab {
			b.bad = true
			return
		}
		b.put(nIn{op: nLen, a: a, b: uint8(B), exit: b.here(n)})
		b.set(A, tInt)
	case opSetIndex, opSetIndexK, opSetInt:
		x := nIn{op: nPut, a: a, b: uint8(B), c: uint8(C), exit: b.here(n)}
		if b.typ(A) != tTab {
			b.bad = true
			return
		}
		if o == opSetInt {
			x.b = b.p.MaxStack
			b.put(nIn{op: nSet, a: x.b, imm: uint64(B)})
		} else if b.typ(B) != tInt {
			b.bad = true
			return
		}
		if o == opSetIndexK {
			v := k(C)
			if t := tagOf(&v); t == tNone || t == tTab {
				b.bad = true
				return
			}
			x.op, x.imm, x.jmp = nPutK, v.n, int64(uintptr(v.p))
		} else {
			switch t := b.typ(C); t {
			case tTab:
				b.bad = true
				return
			case tBool:
				x.op = nPutB
			default:
				x.imm = tagAddr(t)
			}
		}
		b.put(x)
	case opJmp:
		next += int(i.sj())
		b.put(nIn{op: nJmp, jmp: int64(next), exit: b.leave(next)})
		b.flow(next)
		return
	case opLoop:
		to := next + int(i.sj())
		if to < b.lo {
			b.bad = true
			return
		}
		b.put(nIn{op: nLoop, jmp: int64(to), exit: b.here(n)})
		b.flow(to)
		return
	case opForLoop:
		to := next + int(i.sj())
		t := b.typ(A)
		if to < b.lo || t > tFloat || b.typ(A+1) != t || b.typ(A+2) != t {
			b.bad = true
			return
		}
		x := nIn{op: nForI, a: a, jmp: int64(to), exit: b.here(n)}
		if t == tFloat {
			x.op = nForF
		}
		b.put(x)
		s := b.cur
		b.set(A, t)
		b.set(A+1, t)
		b.set(A+3, t)
		b.flow(to)
		b.cur = s
	case opForPrep:
		t0, t1, t2 := b.typ(A), b.typ(A+1), b.typ(A+2)
		if t0 > tFloat || t1 > tFloat || t2 > tFloat {
			b.bad = true
			return
		}
		to := next + int(i.sj())
		if to > b.hi {
			b.bad = true
			return
		}
		if t0 == tInt && t2 == tInt && t1 != tInt {
			b.bad = true
			return
		}
		if t0 == tInt && t1 == tInt && t2 == tInt {
			b.put(nIn{op: nPrepI, a: a, jmp: int64(to), exit: b.here(n)})
			b.flow(to)
			b.set(A+1, tInt)
			b.set(A+3, tInt)
		} else {
			var w uint8
			if t0 == tInt {
				w |= 1
			}
			if t1 == tInt {
				w |= 2
			}
			if t2 == tInt {
				w |= 4
			}
			b.put(nIn{op: nPrepF, want: w, a: a, jmp: int64(to), exit: b.here(n)})
			b.flow(to)
			b.set(A, tFloat)
			b.set(A+1, tFloat)
			b.set(A+2, tFloat)
			b.set(A+3, tFloat)
		}
	default:
		b.bad = true
		return
	}
	if next > b.hi {
		b.put(nIn{op: nExit, exit: b.leave(next)})
		return
	}
	b.flow(next)
}

func (b *nBuild) always(jump bool, n int) {
	to := n + 1
	if jump {
		to += int(b.p.Code[n].sj())
	}
	b.put(nIn{op: nJmp, jmp: int64(to), exit: b.leave(to)})
	b.flow(to)
}

func (b *nBuild) load(x *nIn, v *Value, asBool, asTab uint8) {
	t := tagOf(v)
	switch t {
	case tInt, tFloat:
		x.imm = tagAddr(t)
	case tBool:
		x.op = asBool
	case tTab:
		x.op, b.smp[x.a] = asTab, v.tab()
	}
	if t == tNone || x.op == nEnd {
		b.bad = true
		return
	}
	b.put(*x)
	b.set(uint32(x.a), t)
}

func (b *nBuild) branch(x nIn, n int) {
	to := n + 1 + int(b.p.Code[n].sj())
	x.jmp, x.exit = int64(to), b.leave(to)
	b.put(x)
	b.flow(to)
}
