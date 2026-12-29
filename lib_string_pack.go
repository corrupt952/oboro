package oboro

import (
	"math"
	"strings"
)

const maxStrSize = 1<<31 - 1

type packOp uint8

const (
	pkInt packOp = iota
	pkUint
	pkFloat
	pkDouble
	pkChar
	pkString
	pkZstr
	pkPad
	pkAlign
	pkNop
)

type packState struct {
	a      *Thread
	fmt    string
	pos    int
	little bool
	max    int
	look   int
}

const packLook = 1 << 14

func newPackState(a *Thread) packState {
	f := a.checkStr(1)
	if k := strings.IndexByte(f, 0); k >= 0 {
		f = f[:k]
	}
	a.g.charge(16 * len(f))
	return packState{a: a, fmt: f, little: true, max: 1, look: packLook}
}

func (p *packState) tick() {
	p.look = p.pos + packLook
	p.a.work(0)
}

func (p *packState) num(def int) int {
	if p.pos >= len(p.fmt) || p.fmt[p.pos]-'0' > 9 {
		return def
	}
	v := 0
	for {
		v = v*10 + int(p.fmt[p.pos]-'0')
		if p.pos++; p.pos >= p.look {
			p.tick()
		}
		if p.pos >= len(p.fmt) || p.fmt[p.pos]-'0' > 9 || v > (maxStrSize-9)/10 {
			return v
		}
	}
}

func (p *packState) intSize(def int) int {
	n := p.num(def)
	if n > 16 || n <= 0 {
		p.a.errorf("integral size (%d) out of limits [1,16]", n)
	}
	return n
}

func (p *packState) option() (op packOp, size int) {
	if p.pos >= p.look {
		p.tick()
	}
	c := p.fmt[p.pos]
	p.pos++
	switch c {
	case 'b':
		return pkInt, 1
	case 'B':
		return pkUint, 1
	case 'h':
		return pkInt, 2
	case 'H':
		return pkUint, 2
	case 'i':
		return pkInt, p.intSize(4)
	case 'I':
		return pkUint, p.intSize(4)
	case 'l', 'j':
		return pkInt, 8
	case 'L', 'J', 'T':
		return pkUint, 8
	case 'f':
		return pkFloat, 4
	case 'd', 'n':
		return pkDouble, 8
	case 's':
		return pkString, p.intSize(8)
	case 'c':
		n := p.num(-1)
		if n < 0 {
			p.a.errorf("missing size for format option 'c'")
		}
		return pkChar, n
	case 'z':
		return pkZstr, 0
	case 'x':
		return pkPad, 1
	case 'X':
		return pkAlign, 0
	case ' ':
	case '<', '=':
		p.little = true
	case '>':
		p.little = false
	case '!':
		p.max = p.intSize(8)
	default:
		p.a.errorf("invalid format option '%c'", c)
	}
	return pkNop, 0
}

func (p *packState) next(total int) (op packOp, size, pad int) {
	op, size = p.option()
	align := size
	kind := op
	if op == pkAlign {
		align = 0
		if p.pos < len(p.fmt) {
			kind, align = p.option()
		}
		if kind == pkChar || align == 0 {
			p.a.argError(1, "invalid next option for option 'X'")
		}
	}
	if align > 1 && kind != pkChar {
		if align > p.max {
			align = p.max
		}
		if align&(align-1) != 0 {
			p.a.argError(1, "format asks for alignment not power of 2")
		}
		pad = -total & (align - 1)
	}
	return op, size, pad
}

func (p *packState) appendInt(b []byte, v uint64, size int, fill byte) []byte {
	n := len(b)
	for k := 0; k < size; k++ {
		if k < 8 {
			b = append(b, byte(v>>(8*uint(k))))
		} else {
			b = append(b, fill)
		}
	}
	if !p.little {
		for i, j := n, len(b)-1; i < j; i, j = i+1, j-1 {
			b[i], b[j] = b[j], b[i]
		}
	}
	return b
}

func packGrow(b []byte, n int) []byte {
	if cap(b)-len(b) >= n {
		return b
	}
	c := rawBytes(max(len(b)+n, 2*len(b)))
	return c[:copy(c, b)]
}

func strPack(a *Thread) int {
	p := newPackState(a)
	var tmp [128]byte
	b := tmp[:0]
	var room growth
	arg := 1
	for p.pos < len(p.fmt) {
		op, size, pad := p.next(len(b))
		if pad > 0 {
			room.want(a, len(b)+pad)
		}
		for ; pad > 0; pad-- {
			b = append(b, 0)
		}
		if op < pkPad {
			arg++
			if arg == a.nargs()+1 {
				want := "number"
				if op >= pkChar {
					want = "string"
				}
				a.argError(arg, want+" expected, got nil")
			}
		}
		switch op {
		case pkInt:
			n := a.checkInt(arg)
			if size < 8 {
				if lim := int64(1) << (size*8 - 1); n < -lim || n >= lim {
					a.argError(arg, "integer overflow")
				}
			}
			var fill byte
			if n < 0 {
				fill = 0xff
			}
			room.want(a, len(b)+size)
			b = p.appendInt(b, uint64(n), size, fill)
		case pkUint:
			n := uint64(a.checkInt(arg))
			if size < 8 && n >= 1<<(size*8) {
				a.argError(arg, "unsigned overflow")
			}
			room.want(a, len(b)+size)
			b = p.appendInt(b, n, size, 0)
		case pkFloat:
			room.want(a, len(b)+4)
			b = p.appendInt(b, uint64(math.Float32bits(float32(a.checkNum(arg)))), 4, 0)
		case pkDouble:
			room.want(a, len(b)+8)
			b = p.appendInt(b, math.Float64bits(a.checkNum(arg)), 8, 0)
		case pkChar:
			s := a.checkStr(arg)
			if len(s) > size {
				a.argError(arg, "string longer than given size")
			}
			room.want(a, len(b)+size)
			b = append(packGrow(b, size), s...)
			at := len(b)
			b = b[:at+size-len(s)]
			a.parts(len(b)-at, func(lo, hi int) bool { clear(b[at+lo : at+hi]); return true })
		case pkString:
			s := a.checkStr(arg)
			if size < 8 && uint64(len(s)) >= 1<<(size*8) {
				a.argError(arg, "string length does not fit in given size")
			}
			room.want(a, len(b)+size+len(s))
			b = p.appendInt(b, uint64(len(s)), size, 0)
			b = append(b, s...)
		case pkZstr:
			s := a.checkStr(arg)
			if strings.IndexByte(s, 0) >= 0 {
				a.argError(arg, "string contains zeros")
			}
			room.want(a, len(b)+len(s)+1)
			b = append(b, s...)
			b = append(b, 0)
		case pkPad:
			room.want(a, len(b)+1)
			b = append(b, 0)
		}
	}
	strAlloc(a, len(b))
	if len(b) > strInline && len(b) > cap(b)/2 {
		a.push(mkStr(string(b)))
	} else {
		a.push(bytesValue(b))
	}
	return 1
}

func strPackSize(a *Thread) int {
	p := newPackState(a)
	total := 0
	for p.pos < len(p.fmt) {
		op, size, pad := p.next(total)
		if op == pkString || op == pkZstr {
			a.argError(1, "variable-length format")
		}
		if total > maxStrSize-size-pad {
			a.argError(1, "format result too large")
		}
		total += size + pad
	}
	a.push(mkInt(int64(total)))
	return 1
}

func (p *packState) readInt(s string, signed bool) int64 {
	size := len(s)
	var v uint64
	if size == 8 {
		if p.little {
			return int64(uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
				uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56)
		}
		return int64(uint64(s[0])<<56 | uint64(s[1])<<48 | uint64(s[2])<<40 | uint64(s[3])<<32 |
			uint64(s[4])<<24 | uint64(s[5])<<16 | uint64(s[6])<<8 | uint64(s[7]))
	}
	at := func(k int) byte {
		if p.little {
			return s[k]
		}
		return s[size-1-k]
	}
	for k := min(size, 8) - 1; k >= 0; k-- {
		v = v<<8 | uint64(at(k))
	}
	if size < 8 {
		if signed {
			sh := uint(64 - size*8)
			return int64(v<<sh) >> sh
		}
		return int64(v)
	}
	var fill byte
	if signed && int64(v) < 0 {
		fill = 0xff
	}
	for k := 8; k < size; k++ {
		if at(k) != fill {
			p.a.errorf("%d-byte integer does not fit into Lua Integer", size)
		}
	}
	return int64(v)
}

func strUnpack(a *Thread) int {
	p := newPackState(a)
	s := a.checkStr(2)
	a.g.charge(len(s))
	init := a.optInt(3, 1)
	pos := startPos(init, len(s)) - 1
	if init > int64(len(s))+1 {
		a.argError(3, "initial position out of string")
	}
	nres := 0
	for p.pos < len(p.fmt) {
		op, size, pad := p.next(pos)
		if pad+size > len(s)-pos {
			a.argError(2, "data string too short")
		}
		pos += pad
		if op < pkPad {
			nres++
			if nres%1024 == 0 {
				a.tabRoom(1024, "stack overflow (too many results)")
			}
		}
		switch op {
		case pkInt, pkUint:
			a.push(mkInt(p.readInt(s[pos:pos+size], op == pkInt)))
		case pkFloat:
			v := uint32(p.readInt(s[pos:pos+4], false))
			a.push(mkFloat(float64(math.Float32frombits(v))))
		case pkDouble:
			a.push(mkFloat(math.Float64frombits(uint64(p.readInt(s[pos:pos+8], false)))))
		case pkChar:
			a.g.noteAlloc(int64(size) + 32)
			a.push(mkStr(s[pos : pos+size]))
		case pkString:
			n := uint64(p.readInt(s[pos:pos+size], false))
			if n > uint64(len(s)-pos-size) {
				a.argError(2, "data string too short")
			}
			pos += size
			a.g.noteAlloc(int64(n) + 32)
			a.push(mkStr(s[pos : pos+int(n)]))
			pos += int(n)
			size = 0
		case pkZstr:
			n := strings.IndexByte(s[pos:], 0)
			if n < 0 {
				a.argError(2, "unfinished string for format 'z'")
			}
			a.g.noteAlloc(int64(n) + 32)
			a.push(mkStr(s[pos : pos+n]))
			pos += n + 1
		}
		pos += size
	}
	a.push(mkInt(int64(pos + 1)))
	return nres + 1
}
