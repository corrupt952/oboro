package oboro

// Superinstructions rewrite only the leading opcode; the original length, PCs,
// line info, and trailing instructions stay intact so jumps and fallbacks remain valid.
// Callers outside the VM loop must use instr.op().
const (
	fuseModKEqKJ = opCount + iota
	fuseVarargCall
	fuseVarargReturn

	fuseMoveCall
	fuseGetUpCall
	fuseLoadICall
	fuseAddKCall
	fuseSubKCall
	fuseSelfCall
	fuseMoveMoveCall
	fuseGetUpImmCall
	fuseGetUpArgCall
	fuseMoveArgCall
	fuseAddRet
	fuseSubRet
	fuseMulRet
	fuseAddKRet
	fuseSubKRet
	fuseModKRet
	fuseGetUpRet
	fuseGetFieldRet
	fuseLtKJRet
	fuseEqKJRet
	fuseFieldArith
	fuseNumFor
	fuseNumLoop
	fuseShlKBXor
	fuseShrKBXor
	fuseShrKBAndK
	fuseBAndKEqKJ
	fuseFieldArithK
	fuseUpAdd
	fuseUpAddK
	fuseUpMul
	fuseUpIndex
	fuseUpIndexTest
	fuseIndexTest
	fuseMulAdd
	fuseMulKAdd
	fuseKDivRet
	fuseUpPlus
	fuseAddSubK
	fuseSubKMul
	fuseTFor
	fuseEnd
)

var (
	beforeCall = map[opcode]opcode{opMove: fuseMoveCall, opGetUp: fuseGetUpCall, opLoadI: fuseLoadICall,
		opAddK: fuseAddKCall, opSubK: fuseSubKCall, opSelf: fuseSelfCall}
	beforeRet = map[opcode]opcode{opAdd: fuseAddRet, opSub: fuseSubRet, opMul: fuseMulRet, opAddK: fuseAddKRet, opSubK: fuseSubKRet,
		opModK: fuseModKRet, opGetUp: fuseGetUpRet, opGetField: fuseGetFieldRet, opLtKJ: fuseLtKJRet, opEqKJ: fuseEqKJRet}
)

var baseOp = func() (t [256]opcode) {
	for i := range t {
		t[i] = opcode(i)
	}
	t[fuseModKEqKJ] = opModK
	t[fuseVarargCall] = opVararg
	t[fuseVarargReturn] = opVararg
	for _, m := range []map[opcode]opcode{beforeCall, beforeRet} {
		for op, f := range m {
			t[f] = op
		}
	}
	t[fuseFieldArith], t[fuseFieldArithK] = opGetField, opGetField
	t[fuseNumFor], t[fuseNumLoop] = opForLoop, opLoop
	t[fuseMulAdd], t[fuseMulKAdd], t[fuseKDivRet] = opMul, opMulK, opKArith
	t[fuseUpPlus], t[fuseAddSubK], t[fuseSubKMul] = opGetUp, opAdd, opSubK
	t[fuseUpIndex], t[fuseUpIndexTest], t[fuseIndexTest] = opGetUp, opGetUp, opGetIndex
	t[fuseUpAdd], t[fuseUpAddK], t[fuseUpMul] = opGetUp, opGetUp, opGetUp
	t[fuseMoveMoveCall] = opMove
	t[fuseShlKBXor], t[fuseShrKBXor], t[fuseShrKBAndK], t[fuseBAndKEqKJ] = opShlK, opShrK, opShrK, opBAndK
	t[fuseGetUpImmCall], t[fuseGetUpArgCall], t[fuseMoveArgCall] = opGetUp, opGetUp, opMove
	t[fuseTFor] = opTForCall
	return
}()

func (i instr) op() opcode  { return baseOp[uint8(i)] }
func (i instr) raw() opcode { return opcode(i) }
func (i instr) unfuse() instr {
	switch i.raw() {
	case fuseGetUpImmCall, fuseGetUpArgCall, fuseMoveArgCall:
		i = i << 32 >> 32
	}
	return i&^0xff | instr(i.op())
}

func fuseUp(c []instr) opcode {
	b := c[1]
	r := c[0].a()
	switch b.op() {
	case opGetIndex:
		if b.b() == r && b.c() != r {
			if len(c) > 2 && c[2].op() == opTest && c[2].a() == b.a() {
				return fuseUpIndexTest
			}
			return fuseUpIndex
		}
	case opAdd:
		if len(c) > 2 && b.a() == r && b.b() == r && b.c() != r && c[2].op() == opSetUp && c[2].a() == r && c[2].b() == c[0].b() {
			return fuseUpAdd
		}
		if (b.b() == r) != (b.c() == r) {
			return fuseUpPlus
		}
	}
	if b.a() != r {
		return 0
	}
	switch b.op() {
	case opGetIndex:
		if b.b() == r && b.c() != r {
			if len(c) > 2 && c[2].op() == opTest && c[2].a() == r {
				return fuseUpIndexTest
			}
			return fuseUpIndex
		}
	case opMul:
		if b.c() == r && b.b() != r {
			return fuseUpMul
		}
	case opAdd, opAddK:
		if len(c) < 3 || c[2].op() != opSetUp || b.b() != r || c[2].a() != r || c[2].b() != c[0].b() {
			break
		}
		if b.op() == opAddK {
			return fuseUpAddK
		}
		if b.c() != r {
			return fuseUpAdd
		}
	}
	return 0
}

func fuse(p *proto) *proto {
	p.room = (uint32(p.MaxStack) + 1 + stackSlack) * uint32(valueSize)
	for n := 0; n+1 < len(p.Code); n++ {
		a, b := p.Code[n], p.Code[n+1]
		var o opcode
		switch x, y := a.op(), b.op(); {
		case x == opModK && y == opEqKJ && a.a() == b.a() && p.K[b.b()&0x7fff].isInt():
			if k := p.K[a.c()]; !k.isInt() || k.int() <= 0 {
				continue
			}
			o = fuseModKEqKJ
		case x == opVararg && a.c() == 0 && y == opCall && b.b() == 0 && b.a()+2 == a.a():
			o = fuseVarargCall
		case x == opVararg && a.c() == 0 && y == opReturn && b.b() == 0 && b.c() == 0 && b.a() == a.a():
			o = fuseVarargReturn
		case x == opShlK && y == opBXor && (b.b() == a.a() || b.c() == a.a()):
			o = fuseShlKBXor
		case x == opShrK && y == opBXor && (b.b() == a.a() || b.c() == a.a()):
			o = fuseShrKBXor
		case x == opShrK && y == opBAndK && b.b() == a.a() && p.K[b.c()].isInt():
			o = fuseShrKBAndK
		case x == opBAndK && y == opEqKJ && a.a() == b.a() && p.K[a.c()].isInt() && p.K[b.b()&0x7fff].isInt():
			o = fuseBAndKEqKJ
		case x == opGetIndex && y == opTest && a.a() == b.a():
			o = fuseIndexTest
		case x == opAdd && y == opSubK && b.b() == a.a() && p.K[b.c()].isInt():
			o = fuseAddSubK
		case x == opSubK && y == opMul && (b.b() == a.a()) != (b.c() == a.a()) && p.K[a.c()].isInt():
			o = fuseSubKMul
		case x == opMul && y == opAdd && (b.b() == a.a()) != (b.c() == a.a()):
			o = fuseMulAdd
		case x == opMulK && y == opAdd && (b.b() == a.a()) != (b.c() == a.a()):
			o = fuseMulKAdd
		case x == opKArith && y == opReturn1 && mm(a.d()) == mmDiv && a.a() == b.a():
			o = fuseKDivRet
		case x == opTForCall && y == opTForLoop && a.a() == b.a():
			o = fuseTFor
		case y == opCall:
			o = beforeCall[x]
		case y == opReturn1:
			if o = beforeRet[x]; a.a() != b.a() && x != opLtKJ && x != opEqKJ {
				o = 0
			}
		case n+2 < len(p.Code) && updates(a, b, p.Code[n+2]):
			if o = fuseFieldArith; b.op() == opAddK || b.op() == opSubK {
				if !p.K[b.c()].isInt() {
					continue
				}
				o = fuseFieldArithK
			}
		case n+2 < len(p.Code) && p.Code[n+2].op() == opCall:
			if w := packCall(p, a, b, p.Code[n+2]); w != 0 {
				p.Code[n] = w
			} else if x == opMove && y == opMove {
				o = fuseMoveMoveCall
			}
		}
		if o == 0 && a.op() == opGetUp {
			o = fuseUp(p.Code[n:])
		}
		if o == 0 {
			continue
		}
		switch o {
		case fuseAddKCall, fuseSubKCall, fuseAddKRet, fuseSubKRet, fuseModKRet:
			if k := p.K[a.c()]; !k.isInt() || o == fuseModKRet && k.int() <= 0 {
				continue
			}
		case fuseShlKBXor, fuseShrKBXor, fuseShrKBAndK:
			if k := p.K[a.c()]; !k.isInt() || k.n >= 64 {
				continue
			}
		case fuseLtKJRet, fuseEqKJRet:
			if a.b()>>15 != 0 || !p.K[a.b()].isInt() {
				continue
			}
		}
		p.Code[n] = a&^0xff | instr(o)
	}
	markLoops(p)
	for _, q := range p.Protos {
		fuse(q)
	}
	return p
}

func updates(a, b, c instr) bool {
	r := a.a()
	return a.op() == opGetField && (b.op() == opAdd || b.op() == opSub || b.op() == opAddK || b.op() == opSubK) && c.op() == opSetField &&
		b.a() == r && b.b() == r && (b.c() != r || b.op() == opAddK || b.op() == opSubK) && c.c() == r && a.b() != r &&
		c.a() == a.b() && c.b() == a.c()
}

func packCall(p *proto, a, b, c instr) instr {
	if a>>24 != 0 || c.a() != a.a() || c.b() != 2 || c.c() > 0xff || b.a() != a.a()+1 || b.b() == a.a() || b.b() > 0xff {
		return 0
	}
	w := a&^0xff | instr(b.b())<<48 | instr(c.c())<<56
	switch x, y := a.op(), b.op(); {
	case x == opGetUp && y == opMove:
		return w | instr(fuseGetUpArgCall)
	case x == opMove && y == opMove:
		return w | instr(fuseMoveArgCall)
	case x == opGetUp && (y == opAddK || y == opSubK) && p.K[b.c()].isInt():
		k := p.K[b.c()].int()
		if y == opSubK {
			k = -k
		}
		if int64(int16(k)) == k {
			return w | instr(uint16(k))<<32 | instr(fuseGetUpImmCall)
		}
	}
	return 0
}
