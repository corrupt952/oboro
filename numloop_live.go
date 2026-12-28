package oboro

type nSet256 [4]uint64

func (s *nSet256) has(r uint32) bool { return r > 255 || s[r>>6]>>(r&63)&1 != 0 }
func (s *nSet256) add(r uint32) {
	if r < 256 {
		s[r>>6] |= 1 << (r & 63)
	}
}
func (s *nSet256) del(r uint32) {
	if r < 256 {
		s[r>>6] &^= 1 << (r & 63)
	}
}
func (s *nSet256) or(t *nSet256) {
	for i := range s {
		s[i] |= t[i]
	}
}

var allRegs = nSet256{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}

func liveRegs(p *proto) []nSet256 {
	var keep nSet256
	for _, i := range p.Code {
		switch i.op() {
		case opClosure:
			for _, u := range p.Protos[i.sj()].Upvals {
				if u.InStack {
					keep.add(uint32(u.Idx))
				}
			}
		case opTBC:
			keep.add(i.a())
		case opTForPrep:
			keep.add(i.a() + 3)
		}
	}
	// Propagate named locals back to their writes so values computed before scope entry stay live.
	seen := make([]nSet256, len(p.Code)+1)
	for _, v := range p.Locals {
		for n := v.StartPC; n < v.EndPC && int(n) < len(seen); n++ {
			seen[n].add(uint32(v.Reg))
		}
	}
	in := make([]nSet256, len(p.Code)+1)
	in[len(p.Code)] = allRegs
	for ch := true; ch; {
		ch = false
		for n := len(p.Code) - 1; n >= 0; n-- {
			s := liveAt(p, in, n)
			if s.or(&seen[n]); s != in[n] {
				in[n], ch = s, true
			}
		}
	}
	for n := range in {
		in[n].or(&keep)
	}
	return in
}

func liveAt(p *proto, in []nSet256, n int) nSet256 {
	i := p.Code[n]
	a, b, c := i.a(), i.b(), i.c()
	s := in[n+1]
	to := func() *nSet256 {
		if t := n + 1 + int(i.sj()); t >= 0 && t < len(in) {
			return &in[t]
		}
		return &allRegs
	}
	switch i.op() {
	case opMove, opGetField, opGetInt, opUnm, opBNot, opNot, opLen,
		opAddK, opSubK, opMulK, opDivK, opModK, opPowK, opIDivK, opBAndK, opBOrK, opBXorK, opShlK, opShrK:
		s.del(a)
		s.add(b)
	case opLoadI, opLoadK, opLoadBool, opGetUp, opGetGlobal, opNewTable:
		s.del(a)
	case opLoadNil:
		for r := a; r <= a+b; r++ {
			s.del(r)
		}
	case opSetUp, opSetGlobal, opSetFieldK:
		s.add(a)
	case opSetGlobalK, opVarargPrep, opVararg, opClosure:
	case opSetField, opSetInt:
		s.add(a)
		s.add(c)
	case opGetIndex, opAdd, opSub, opMul, opDiv, opMod, opPow, opIDiv, opBAnd, opBOr, opBXor, opShl, opShr:
		s.del(a)
		s.add(b)
		s.add(c)
	case opKArith:
		s.del(a)
		s.add(c)
	case opSetIndex:
		s.add(a)
		s.add(b)
		s.add(c)
	case opSetIndexK:
		s.add(a)
		s.add(b)
	case opSelf:
		s.add(b)
	case opSetList:
		if b == 0 {
			return allRegs
		}
		for r := a; r <= a+b; r++ {
			s.add(r)
		}
	case opConcat:
		for r := b; r <= c; r++ {
			s.add(r)
		}
	case opJmp, opLoop:
		return *to()
	case opTest, opEqKJ, opLtKJ, opLeKJ, opGtKJ, opGeKJ:
		s.or(to())
		s.add(a)
	case opTestSet:
		s.or(to())
		s.add(a)
		s.add(b & 0xff)
	case opEqJ, opLtJ, opLeJ:
		s.or(to())
		s.add(a)
		s.add(b & 0xff)
	case opCall:
		if b == 0 {
			return allRegs
		}
		for r := a; r < a+b; r++ {
			s.add(r)
		}
	case opReturn:
		if b == 0 || c != 0 {
			return allRegs
		}
		s = nSet256{}
		for r := a; r+1 < a+b; r++ {
			s.add(r)
		}
	case opReturn0:
		return nSet256{}
	case opReturn1:
		s = nSet256{}
		s.add(a)
	case opForLoop, opForPrep:
		in, out := *to(), s
		if i.op() == opForPrep {
			in, out = out, in
		}
		in.del(a + 3)
		s = in
		s.or(&out)
		for r := a; r < a+3; r++ {
			s.add(r)
		}
	case opTForPrep:
		s = *to()
		for r := a; r < a+4; r++ {
			s.add(r)
		}
	case opTForCall, opTForLoop:
		if i.op() == opTForLoop {
			s.or(to())
		}
		for r := a; r < a+5; r++ {
			s.add(r)
		}
	default:
		return allRegs
	}
	return s
}
