package oboro

import (
	"encoding/binary"
	"errors"
	"hash/crc64"
	"math"
	"strings"
	"sync"
)

const (
	dumpHeader = "\x1bLua\x55\x00\x19\x93\r\n\x1a\n\x04\x08\x08" +
		"\x78\x56\x00\x00\x00\x00\x00\x00" + "\x00\x00\x00\x00\x00\x28\x77\x40"
	dumpMagic    = "LGO2"
	dumpPrefix   = len(dumpHeader) + len(dumpMagic) + 4 + 8
	dumpMaxDepth = 250
)

var dumpCRC = sync.OnceValue(func() *crc64.Table { return crc64.MakeTable(crc64.ECMA) })

func clearHint(i instr) instr {
	i = i.unfuse()
	switch i.op() {
	case opGetGlobal, opSetGlobal, opSetGlobalK, opGetField, opSetField, opSetFieldK, opSelf, opTForCall, opNewTable:
		return i << 16 >> 16
	case opForLoop, opLoop:
		return i &^ 0xffff0000
	}
	return i
}

type dumper struct {
	L     *Thread
	room  growth
	b     []byte
	strip bool
	ticks int
}

func (d *dumper) check(n int) {
	if d.L == nil {
		return
	}
	d.ticks += n
	if d.ticks >= workEvery {
		d.L.work(d.ticks)
		d.ticks = 0
	}
	d.room.want(d.L, len(d.b))
}

func (d *dumper) uint(n uint64) { d.b = binary.AppendUvarint(d.b, n) }
func (d *dumper) int(n int64)   { d.b = binary.AppendVarint(d.b, n) }
func (d *dumper) str(s string) {
	d.uint(uint64(len(s)))
	d.b = append(d.b, s...)
	d.check(1 + len(s)>>6)
}
func (d *dumper) byte(c ...byte) { d.b = append(d.b, c...) }

func boolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func dumpCRCBytes(L *Thread, b []byte) uint64 {
	if L == nil || len(b) < scanPart {
		return crc64.Checksum(b, dumpCRC())
	}
	h := crc64.New(dumpCRC())
	L.parts(len(b), func(lo, hi int) bool {
		_, _ = h.Write(b[lo:hi])
		return true
	})
	return h.Sum64()
}

func dumpCRCStr(L *Thread, s string) uint64 {
	if L == nil || len(s) < scanPart {
		return crc64.Checksum([]byte(s), dumpCRC())
	}
	h := crc64.New(dumpCRC())
	L.parts(len(s), func(lo, hi int) bool {
		_, _ = h.Write([]byte(s[lo:hi]))
		return true
	})
	return h.Sum64()
}

func dumpProto(p *proto, strip bool) []byte {
	return dumpProtoWith(nil, p, strip)
}

func dumpProtoWith(L *Thread, p *proto, strip bool) []byte {
	initCap := dumpPrefix + 64 + 8*len(p.Code)
	if L != nil && initCap >= 1<<16 {
		L.checkAlloc(int64(initCap))
	}
	d := dumper{L: L, b: make([]byte, dumpPrefix, initCap), strip: strip}
	d.proto(p, nil)
	copy(d.b, dumpHeader+dumpMagic)
	at := len(dumpHeader) + len(dumpMagic)
	binary.LittleEndian.PutUint32(d.b[at:], uint32(len(d.b)-dumpPrefix))
	binary.LittleEndian.PutUint64(d.b[at+4:], dumpCRCBytes(L, d.b[dumpPrefix:]))
	return d.b
}

func (d *dumper) proto(p, parent *proto) {
	switch {
	case d.strip:
		d.byte(0)
	case parent != nil && parent.Source == p.Source:
		d.byte(1)
	default:
		d.byte(2)
		d.str(p.Source)
	}
	d.int(int64(p.LineDef))
	d.int(int64(p.LastLine))
	d.byte(p.NumParams, boolByte(p.IsVararg), p.MaxStack)
	d.uint(uint64(len(p.Code)))
	for _, i := range p.Code {
		i = clearHint(i)
		d.byte(byte(i), byte(i>>8))
		d.uint(uint64(i.b()))
		d.int(int64(i.sj()))
		d.check(1)
	}
	d.uint(uint64(len(p.K)))
	for _, v := range p.K {
		k := v.kind()
		d.byte(byte(k))
		switch k {
		case KInt:
			d.int(v.int())
		case KFloat:
			d.b = binary.LittleEndian.AppendUint64(d.b, v.n)
		case KString:
			d.str(v.str())
		}
		d.check(1)
	}
	d.uint(uint64(len(p.Upvals)))
	for _, u := range p.Upvals {
		d.byte(boolByte(u.InStack), u.Idx)
		if !d.strip {
			d.str(u.Name)
		}
	}
	d.uint(uint64(len(p.ShapeKeys)))
	for _, ks := range p.ShapeKeys {
		d.uint(uint64(len(ks)))
		for _, k := range ks {
			d.uint(uint64(k))
		}
		d.check(1)
	}
	d.uint(uint64(len(p.Protos)))
	for _, q := range p.Protos {
		d.proto(q, p)
	}
	if d.strip {
		return
	}
	d.uint(uint64(len(p.Lines)))
	prev := int64(p.LineDef)
	for _, n := range p.Lines {
		d.int(int64(n) - prev)
		prev = int64(n)
	}
	d.uint(uint64(len(p.Locals)))
	for _, v := range p.Locals {
		d.str(v.Name)
		d.byte(v.Reg)
		d.uint(uint64(uint32(v.StartPC)))
		d.uint(uint64(uint32(v.EndPC)))
	}
}

type undumper struct {
	g     *State
	L     *Thread
	b     string
	err   error
	alloc int64
	ticks int
}

func (u *undumper) want(bytes int64, work int) {
	if u.L == nil {
		return
	}
	if bytes > 0 {
		u.alloc += bytes
		u.g.allocated += bytes
		if u.g.limits.memory > 0 && u.alloc >= 1<<16 {
			u.L.checkAlloc(u.alloc)
		}
	}
	u.ticks += work
	if u.ticks >= workEvery {
		u.L.work(u.ticks)
		u.ticks = 0
	}
}

const (
	dumpTruncated = "truncated chunk"
	dumpCorrupted = "corrupted chunk"
)

func dumpError(why string) error { return errors.New("bad binary format (" + why + ")") }

func (u *undumper) fail(why string) {
	if u.err == nil {
		u.err = dumpError(why)
	}
	u.b = ""
}

func (u *undumper) take(n int) string {
	if n < 0 || n > len(u.b) {
		u.fail(dumpTruncated)
		return ""
	}
	s := u.b[:n]
	u.b = u.b[n:]
	return s
}

func (u *undumper) byte() byte {
	if s := u.take(1); s != "" {
		return s[0]
	}
	return 0
}

func (u *undumper) flag() bool {
	c := u.byte()
	if c > 1 {
		u.fail(dumpCorrupted)
	}
	return c == 1
}

func (u *undumper) uint() uint64 {
	var x uint64
	for s := uint(0); s < 64; s += 7 {
		c := u.byte()
		x |= uint64(c&0x7f) << s
		if c < 0x80 {
			return x
		}
	}
	u.fail(dumpCorrupted)
	return 0
}

func (u *undumper) int() int64 {
	x := u.uint()
	return int64(x>>1) ^ -int64(x&1)
}

func (u *undumper) int32() int32 {
	n := u.int()
	if n != int64(int32(n)) {
		u.fail(dumpCorrupted)
		return 0
	}
	return int32(n)
}

func (u *undumper) count(size int) int {
	n := u.uint()
	if n > uint64(len(u.b)/size) {
		u.fail(dumpTruncated)
		return 0
	}
	return int(n)
}

func (u *undumper) str() string {
	n := u.count(1)
	u.want(int64(n)+32, 1+n>>6)
	return strings.Clone(u.take(n))
}

func undump(g *State, src string) (*proto, error) {
	if !g.binary {
		return nil, errors.New("binary chunks are not allowed")
	}
	n := min(len(src), 4)
	if src[:n] != dumpHeader[:n] {
		return nil, dumpError("not a binary chunk")
	}
	at := 0
	for _, f := range []struct {
		size int
		why  string
	}{{4, "not a binary chunk"}, {1, "version mismatch"}, {1, "format mismatch"}, {6, dumpCorrupted},
		{1, "Instruction size mismatch"}, {1, "lua_Integer size mismatch"}, {1, "lua_Number size mismatch"},
		{8, "integer format mismatch"}, {8, "float format mismatch"}} {
		if len(src) < at+f.size {
			return nil, dumpError(dumpTruncated)
		}
		if src[at:at+f.size] != dumpHeader[at:at+f.size] {
			return nil, dumpError(f.why)
		}
		at += f.size
	}
	if len(src) < dumpPrefix {
		return nil, dumpError(dumpTruncated)
	}
	if src[at:at+len(dumpMagic)] != dumpMagic {
		return nil, dumpError("version mismatch")
	}
	pre := []byte(src[at+len(dumpMagic) : dumpPrefix])
	size, sum := uint64(binary.LittleEndian.Uint32(pre)), binary.LittleEndian.Uint64(pre[4:])
	if uint64(len(src)-dumpPrefix) < size {
		return nil, dumpError(dumpTruncated)
	}
	var L *Thread
	if x := g.ext(); x.limited || x.intr.Load() != nil || g.limits.memory > 0 {
		L = g.cur
		if L == nil {
			L = g.main
		}
	}
	body := src[dumpPrefix : dumpPrefix+int(size)] // trailing bytes are ignored, matching PUC-Rio Lua 5.5
	if dumpCRCStr(L, body) != sum {
		return nil, dumpError(dumpCorrupted)
	}
	u := undumper{g: g, L: L, b: body}
	p := u.proto(nil, 0)
	if u.err == nil && u.b != "" {
		u.fail(dumpCorrupted)
	}
	if u.err != nil {
		return nil, u.err
	}
	return fuse(p), nil
}

func (u *undumper) proto(parent *proto, depth int) *proto {
	if depth > dumpMaxDepth {
		u.fail(dumpCorrupted)
		return nil
	}
	u.want(160, 1)
	p := &proto{Source: "=?"}
	debug := true
	switch c := u.byte(); {
	case c == 0:
		debug = false
	case c == 1 && parent != nil:
		p.Source = parent.Source
	case c == 2:
		p.Source = u.str()
	default:
		u.fail(dumpCorrupted)
	}
	p.LineDef, p.LastLine = u.int32(), u.int32()
	p.NumParams, p.IsVararg, p.MaxStack = u.byte(), u.flag(), u.byte()
	nCode := u.count(4)
	u.want(int64(nCode)*8, 1)
	p.Code = make([]instr, nCode)
	for i := range p.Code {
		op, a, b, j := u.byte(), u.byte(), u.uint(), u.int32()
		if op >= byte(opCount) || b > math.MaxUint16 {
			u.fail(dumpCorrupted)
			return nil
		}
		p.Code[i] = clearHint(mkABJ(opcode(op), int(a), int(b), j))
		u.want(0, 1)
	}
	nK := u.count(1)
	u.want(int64(nK)*int64(valueSize), 1)
	p.K = make([]Value, nK)
	for i := range p.K {
		switch Kind(u.byte()) {
		case KNil:
		case KFalse:
			p.K[i] = mkBool(false)
		case KTrue:
			p.K[i] = mkBool(true)
		case KInt:
			p.K[i] = mkInt(u.int())
		case KFloat:
			if s := u.take(8); s != "" {
				p.K[i] = mkFloat(math.Float64frombits(binary.LittleEndian.Uint64([]byte(s))))
			}
		case KString:
			p.K[i] = mkStrObj(u.g.intern(u.str()))
		default:
			u.fail(dumpCorrupted)
		}
		u.want(0, 1)
	}
	nUp := u.count(2)
	u.want(int64(nUp)*24, 1)
	p.Upvals = make([]upvalDesc, nUp)
	for i := range p.Upvals {
		d := &p.Upvals[i]
		d.InStack, d.Idx = u.flag(), u.byte()
		if debug {
			d.Name = u.str()
		}
		if parent != nil && (d.InStack && d.Idx >= parent.MaxStack || !d.InStack && int(d.Idx) >= len(parent.Upvals)) {
			u.fail(dumpCorrupted)
		}
		u.want(0, 1)
	}
	nShapes := u.count(2)
	if nShapes >= shapeBit {
		u.fail(dumpCorrupted)
		return nil
	}
	if nShapes > 0 {
		u.want(int64(nShapes)*48, 1)
		p.Shapes = make([]*shape, nShapes)
		p.ShapeKeys = make([][]uint16, nShapes)
		for i := range nShapes {
			nKeys := u.count(1)
			if nKeys == 0 || nKeys > shapeMax {
				u.fail(dumpCorrupted)
				return nil
			}
			u.want(int64(nKeys)*16+128, nKeys)
			ks := make([]uint16, nKeys)
			strs := make([]*strObj, nKeys)
			for j := range nKeys {
				k := u.uint()
				if k >= uint64(len(p.K)) || k > math.MaxUint16 || !p.K[k].isStr() {
					u.fail(dumpCorrupted)
					return nil
				}
				ks[j] = uint16(k)
				strs[j] = p.K[k].strObj()
			}
			sh := newShape(strs)
			if sh == nil {
				u.fail(dumpCorrupted)
				return nil
			}
			p.Shapes[i] = sh
			p.ShapeKeys[i] = ks
		}
	}
	nProto := u.count(8)
	u.want(int64(nProto)*8, 1)
	p.Protos = make([]*proto, nProto)
	for i := range p.Protos {
		if p.Protos[i] = u.proto(p, depth+1); u.err != nil {
			return nil
		}
	}
	if debug {
		nLines := u.count(1)
		u.want(int64(nLines)*4, 1)
		p.Lines = make([]int32, nLines)
		if len(p.Lines) != 0 && len(p.Lines) != len(p.Code) {
			u.fail(dumpCorrupted)
		}
		prev := int64(p.LineDef)
		for i := range p.Lines {
			prev += u.int()
			p.Lines[i] = int32(prev)
			u.want(0, 1)
		}
		nLocals := u.count(4)
		u.want(int64(nLocals)*32, 1)
		p.Locals = make([]locVar, nLocals)
		for i := range p.Locals {
			p.Locals[i] = locVar{Name: u.str(), Reg: u.byte(), StartPC: int32(u.uint()), EndPC: int32(u.uint())}
			if p.Locals[i].Reg >= p.MaxStack {
				u.fail(dumpCorrupted)
			}
			u.want(0, 1)
		}
	}
	if u.err == nil && !validCode(p) {
		u.fail(dumpCorrupted)
	}
	return p
}

func validCode(p *proto) bool {
	if len(p.Code) == 0 || p.MaxStack == 0 || p.NumParams > p.MaxStack {
		return false
	}
	switch p.Code[len(p.Code)-1].op() {
	case opReturn, opReturn0, opReturn1, opJmp, opLoop:
	default:
		return false
	}
	reg := func(n uint32) bool { return n < uint32(p.MaxStack) }
	kst := func(n uint32) bool { return n < uint32(len(p.K)) }
	name := func(n uint32) bool { return kst(n) && p.K[n].isStr() }
	num := func(n uint32) bool { return kst(n) && p.K[n].isNum() }
	up := func(n uint32) bool { return n < uint32(len(p.Upvals)) }
	for pc, i := range p.Code {
		a, b, c := i.a(), i.b(), i.c()
		to := int64(pc) + 1 + int64(i.sj())
		jmp := to >= 0 && to < int64(len(p.Code))
		ok := true
		switch op := i.op(); op {
		case opMove, opUnm, opBNot, opNot, opLen:
			ok = reg(a) && reg(b)
		case opLoadI, opLoadBool, opTBC, opClose, opReturn1:
			ok = reg(a)
		case opNewTable:
			ok = reg(a) && (b&shapeBit == 0 || b&^shapeBit < uint32(len(p.Shapes)))
		case opLoadK:
			ok = reg(a) && kst(uint32(i.sj()))
		case opLoadNil:
			ok = reg(a + b)
		case opGetUp, opSetUp:
			ok = reg(a) && up(b)
		case opGetGlobal, opSetGlobal:
			ok = reg(a) && up(b) && name(c)
		case opSetGlobalK:
			ok = kst(a) && up(b) && name(c)
		case opGetField:
			ok = reg(a) && reg(b) && name(c)
		case opSetField:
			ok = reg(a) && name(b) && reg(c)
		case opSetFieldK:
			ok = reg(a) && name(b) && kst(c)
		case opGetIndex, opSetIndex:
			ok = reg(a) && reg(b) && reg(c)
		case opSetIndexK:
			ok = reg(a) && reg(b) && kst(c)
		case opGetInt:
			ok = reg(a) && reg(b)
		case opSetInt:
			ok = reg(a) && reg(c)
		case opSelf:
			ok = reg(a+1) && reg(b) && name(c)
		case opSetList:
			ok = reg(a + b)
		case opClosure:
			ok = reg(a) && uint32(i.sj()) < uint32(len(p.Protos))
		case opVararg:
			ok = reg(a) && (c < 2 || reg(a+c-2))
		case opKArith:
			ok = reg(a) && num(b) && reg(c) && i.d() >= uint32(mmAdd) && i.d() <= uint32(mmShr)
		case opConcat:
			ok = reg(a) && b <= c && reg(c)
		case opJmp, opLoop:
			ok = jmp
		case opTest:
			ok = reg(a) && jmp
		case opTestSet, opEqJ, opLtJ, opLeJ:
			ok = reg(a) && reg(b&0xff) && jmp
		case opEqKJ:
			ok = reg(a) && kst(b&0x7fff) && jmp
		case opLtKJ, opLeKJ, opGtKJ, opGeKJ:
			ok = reg(a) && num(b&0x7fff) && jmp
		case opCall:
			ok = reg(a) && (b == 0 || reg(a+b-1)) && (c < 2 || reg(a+c-2))
		case opTailCall:
			ok = reg(a) && (b == 0 || reg(a+b-1))
		case opReturn:
			ok = b == 1 || reg(a) && (b == 0 || reg(a+b-2))
		case opForPrep, opForLoop, opTForPrep:
			ok = reg(a+3) && jmp
		case opTForCall:
			ok = reg(a+4) && reg(a+3+c)
		case opTForLoop:
			ok = reg(a+4) && jmp
		case opReturn0:
		case opVarargPrep:
			ok = b == 0 || (b == 1 && reg(a))
		case opCheckGlobal:
			ok = (b == 0 && up(a) || b == 1 && reg(a)) && name(uint32(i.sj()))
		default:
			switch {
			case op >= opAdd && op <= opShr:
				ok = reg(a) && reg(b) && reg(c)
			case op >= opAddK && op <= opShrK:
				ok = reg(a) && reg(b) && num(c)
			default:
				ok = false
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func newMainClosure(p *proto, env Value) *closure {
	c := makeClosure(p)
	for i := range c.ups() {
		u := &upval{}
		u.v = &u.closed
		c.ups()[i] = u
	}
	if len(c.ups()) > 0 {
		c.ups()[0].closed = env
	}
	return c
}
