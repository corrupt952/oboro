package oboro

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/corrupt952/oboro/internal/errinfo"
)

// Error returns the error message, preferring __tostring output for non-string Lua errors.
func (e *Error) Error() string {
	if e.msg != "" || e.hasText {
		return e.msg
	}
	return errText(e.Value)
}

func (L *Thread) explain(e *Error) {
	if e.Traceback == "" {
		e.Traceback = L.traceback("", 0)
	}
	if v := e.Value; !v.isStr() && !v.isNum() && !L.metaMethod(v, mmToString).isNil() {
		if r := L.handleErr(mkGoFn("", e.describe), v); r.isStr() {
			e.text, e.hasText, e.described, e.Traceback = r.str(), true, false, ""
		}
	}
}

func (e *Error) describe(L *Thread) int {
	v := L.arg(1)
	e.hasText, e.described = true, false
	if m := L.metaMethod(v, mmToString); !v.isStr() && !v.isNum() && !m.isNil() {
		if r := L.call(m, v); len(r) > 0 && r[0].isStr() {
			e.text, e.described = r[0].str(), true
			L.push(Nil)
			return 1
		}
	}
	e.text = errText(v)
	e.Traceback = L.traceback("", 1)
	L.push(Nil)
	return 1
}

func init() {
	errinfo.Described = func(err error) bool { e, ok := err.(*Error); return ok && e.described }
}

func errText(v Value) string {
	switch v.kind() {
	case KString:
		return v.str()
	case KInt, KFloat:
		return numString(v)
	}
	return fmt.Sprintf("(error object is a %s value)", typeName(v))
}

func (L *Thread) throw(v Value) {
	L.g.chargeKey(&v)
	panic(&Error{Value: v})
}

func (L *Thread) chargeNames(p *proto, pc int) { L.g.chargeVals(int64(pc) + int64(len(p.Locals))) }

func (L *Thread) errorf(format string, a ...any) {
	msg := format
	if len(a) > 0 || strings.Contains(format, "%%") {
		msg = fmt.Sprintf(format, a...)
	}
	n := len(L.frames)
	if n > 0 && L.frames[n-1].cl != nil {
		if strings.HasPrefix(format, "attempt to ") && !strings.HasSuffix(msg, ")") {
			msg += L.operandInfo(format)
		}
		L.throw(mkStr(L.where(0) + msg))
	}
	L.throw(mkStr(L.where(1) + msg))
}

func (L *Thread) argError(i int, msg string) {
	what, name := L.funcNameAt(len(L.frames) - 1)
	if name == "" {
		name = "?"
		if n := len(L.frames); n > 0 && L.frames[n-1].cl == nil && L.frames[n-1].gf != nil {
			if s := cStr(L.globalFuncName(mkGo(L.frames[n-1].gf))); s != "" {
				name = s
			}
		}
	}
	extra := 0
	if n := len(L.frames); n > 0 && L.frames[n-1].cl == nil {
		extra = int(L.frames[n-1].pc)
	}
	if extra > 0 {
		if i <= extra {
			L.errorf("bad extra argument #%d to '%s' (%s)", i, name, msg)
		}
		i -= extra
	}
	if what == "method" {
		i--
		if i == 0 {
			L.errorf("calling '%s' on bad self (%s)", name, msg)
		}
	}
	L.errorf("bad argument #%d to '%s' (%s)", i, name, msg)
}

func (L *Thread) typeError(i int, expected string) {
	got := "no value"
	if i <= L.nargs() {
		v := L.arg(i)
		got = L.argTypeName(v)
	}
	L.argError(i, expected+" expected, got "+got)
}

func (L *Thread) where(level int) string {
	i := len(L.frames) - 1 - level
	if i < 1 || L.frames[i].cl == nil {
		return ""
	}
	f := &L.frames[i]
	if line := f.lineAt(L.framePC(f)); line > 0 {
		return chunkID(L.frames[i].cl.p.Source) + ":" + strconv.Itoa(line) + ": "
	}
	if level > 0 && len(f.cl.p.Lines) == 0 { // stripped chunk: omit location when reported from a Go callee
		return ""
	}
	return chunkID(L.frames[i].cl.p.Source) + ":?: "
}

func (L *Thread) located(level int, msg string) Value {
	i := len(L.frames) - 1 - level
	if i < 1 || L.frames[i].cl == nil {
		return mkStr(msg)
	}
	f := &L.frames[i]
	src := f.cl.p.Source
	line := f.lineAt(L.framePC(f))
	if line <= 0 || src == "" || src[0] != '=' && src[0] != '@' || len(src) > 60 {
		return mkStr(L.where(level) + msg)
	}
	var tmp [24]byte
	num := strconv.AppendInt(append(tmp[:0], ':'), int64(line), 10)
	num = append(num, ": "...)
	n := len(src) - 1 + len(num) + len(msg)
	if n > strInline {
		return mkStr(src[1:] + string(num) + msg)
	}
	s, b := newStrBuf(n)
	k := copy(b, src[1:])
	k += copy(b[k:], num)
	copy(b[k:], msg)
	return mkStrObj(s)
}

func (L *Thread) framePC(f *frame) int {
	pc := int(f.pc)
	if f.cl != nil && pc < len(f.cl.p.Code) {
		switch in := f.cl.p.Code[pc]; in.op() {
		case opTailCall: // opTailCall is not emitted with live <close> vars, so hasTBC marks retry
			if f.hasTBC {
				return pc
			}
		case opConcat:
			if L.stack[f.base+int32(in.b())].isSkip() {
				return pc
			}
		}
	}
	return pc - 1
}

func (f *frame) lineAt(pc int) int {
	if f.cl == nil {
		return -1
	}
	ls := f.cl.p.Lines
	if pc < 0 {
		pc = 0
	}
	if pc >= len(ls) {
		return -1
	}
	return int(ls[pc])
}

func chunkID(src string) string {
	const size = 59
	if src == "" {
		return `[string ""]`
	}
	switch src[0] {
	case '=':
		return src[1:min(len(src), size+1)]
	case '@':
		if s := src[1:]; len(s) <= size {
			return s
		} else {
			return "..." + s[len(s)-(size-3):]
		}
	}
	const pre, post, dots = `[string "`, `"]`, "..."
	line, _, more := strings.Cut(src, "\n")
	room := size - len(pre) - len(post) - len(dots)
	if !more && len(line) <= room {
		return pre + line + post
	}
	if len(line) > room {
		line = line[:room]
	}
	return pre + line + dots + post
}

func (L *Thread) callError(v Value, cont contKind) {
	info := ""
	if f := &L.frames[len(L.frames)-1]; f.cl != nil && cont != contPcall {
		L.chargeNames(f.cl.p, int(f.pc))
		what, name := calledName(f.cl.p, L.framePC(f))
		if what != "" && (cont == contCall) == (what != "metamethod") {
			info = fmt.Sprintf(" (%s '%s')", what, name)
		}
	}
	msg := fmt.Sprintf("attempt to call a %s value%s", L.objTypeName(v), info)
	if L.frames[len(L.frames)-1].cl != nil {
		L.throw(mkStr(L.where(0) + msg))
	}
	L.throw(mkStr(msg)) // direct calls from Go functions (e.g. pcall) omit location
}

func (L *Thread) funcNameAt(i int) (what, name string) {
	if i < 1 || L.frames[i].tail || L.frames[i].entry {
		return "", ""
	}
	f := &L.frames[i-1]
	if f.cl == nil {
		return "", ""
	}
	L.chargeNames(f.cl.p, int(f.pc))
	return calledName(f.cl.p, L.framePC(f))
}

func calledName(p *proto, pc int) (what, name string) {
	if pc < 0 || pc >= len(p.Code) {
		return "", ""
	}
	in := p.Code[pc]
	op := in.op()
	m := mmCount
	switch {
	case op == opCall || op == opTailCall:
		what, name = regName(p, pc, int(in.a()), 0)
		return what, cStr(name)
	case op == opTForCall:
		return "for iterator", "for iterator"
	case op == opGetGlobal || op == opGetField || op == opGetIndex || op == opGetInt || op == opSelf || op == opCheckGlobal:
		m = mmIndex
	case op >= opSetGlobal && op <= opSetInt:
		m = mmNewIndex
	case op >= opAdd && op <= opShr:
		m = arithMM[op-opAdd]
	case op >= opAddK && op <= opShrK:
		m = arithMM[op-opAddK]
	case op == opKArith:
		m = mm(in.d())
	case op == opUnm:
		m = mmUnm
	case op == opBNot:
		m = mmBNot
	case op == opLen:
		m = mmLen
	case op == opConcat:
		m = mmConcat
	case op == opEqJ || op == opEqKJ:
		m = mmEq
	case op == opLtJ || op == opLtKJ || op == opGtKJ:
		m = mmLt
	case op == opLeJ || op == opLeKJ || op == opGeKJ:
		m = mmLe
	case op == opClose || op == opReturn:
		m = mmClose
	}
	if m >= mmCount {
		return "", ""
	}
	return "metamethod", mmNameList[m][2:]
}

var arithMM = [...]mm{mmAdd, mmSub, mmMul, mmDiv, mmMod, mmPow, mmIDiv, mmBAnd, mmBOr, mmBXor, mmShl, mmShr}

func localName(p *proto, pc, reg int) string {
	name := ""
	for i := range p.Locals {
		l := &p.Locals[i]
		if int(l.Reg) == reg && int(l.StartPC) <= pc && pc < int(l.EndPC) {
			name = l.Name
		}
	}
	return name
}

func setsReg(in instr, reg int) bool {
	a := int(in.a())
	op := in.op()
	switch {
	case op == opLoadNil:
		return reg >= a && reg <= a+int(in.b())
	case op == opCall || op == opVararg:
		return reg >= a
	case op == opTForCall:
		return reg >= a+4
	case op == opForPrep || op == opForLoop:
		return reg >= a && reg <= a+3
	case op == opTForLoop:
		return reg == a+2
	case op == opSelf:
		return reg == a || reg == a+1
	case op == opSetUp || (op >= opSetGlobal && op <= opSetGlobalK) || op == opSetField || op == opSetFieldK ||
		op == opSetIndex || op == opSetIndexK || op == opSetInt || op == opSetList:
		return false
	case op <= opConcat || op == opTestSet:
		return reg == a
	}
	return false
}

func jumps(op opcode) bool {
	return op >= opJmp && op <= opGeKJ || op == opForPrep || op == opTForPrep
}

func findSet(p *proto, pc, reg int) int {
	set, limit := -1, 0
	for i := 0; i < pc && i < len(p.Code); i++ {
		in := p.Code[i]
		if jumps(in.op()) {
			if to := i + 1 + int(in.sj()); to > limit && to <= pc {
				limit = to
			}
		}
		if setsReg(in, reg) {
			if i < limit {
				set = -1
			} else {
				set = i
			}
		}
	}
	return set
}

func upName(p *proto, i int) string {
	if i < len(p.Upvals) && p.Upvals[i].Name != "" {
		return p.Upvals[i].Name
	}
	return "?"
}

func constStr(p *proto, i int) string {
	if i < len(p.K) && p.K[i].isStr() {
		return p.K[i].str()
	}
	return "?"
}

func regName(p *proto, pc, reg, depth int) (what, name string) {
	if s := localName(p, pc, reg); s != "" {
		if s[0] == '(' {
			return "", ""
		}
		return "local", s
	}
	i := findSet(p, pc, reg)
	if i < 0 || depth > 10 {
		return "", ""
	}
	in := p.Code[i]
	b, c := int(in.b()), int(in.c())
	switch in.op() {
	case opMove:
		if b < int(in.a()) {
			return regName(p, i, b, depth+1)
		}
	case opGetUp:
		return "upvalue", upName(p, b)
	case opGetGlobal:
		if upName(p, b) == "_ENV" {
			return "global", constStr(p, c)
		}
		return "field", constStr(p, c)
	case opGetField:
		if w, n := regName(p, i, b, depth+1); n == "_ENV" && (w == "local" || w == "upvalue") {
			return "global", constStr(p, c)
		}
		return "field", constStr(p, c)
	case opGetIndex:
		if w, n := regName(p, i, c, depth+1); w == "constant" {
			return "field", n
		}
		return "field", "?"
	case opGetInt:
		return "field", "integer index"
	case opSelf:
		if reg == int(in.a()) {
			return "method", constStr(p, c)
		}
	case opLoadK:
		if k := int(in.sj()); k < len(p.K) && p.K[k].isStr() {
			return "constant", p.K[k].str()
		}
	}
	return "", ""
}

func (L *Thread) operandInfo(format string) string {
	f := &L.frames[len(L.frames)-1]
	p, pc := f.cl.p, int(f.pc)-1
	if pc < 0 || pc >= len(p.Code) {
		return ""
	}
	L.chargeNames(p, pc)
	in := p.Code[pc]
	op, a, b, c := in.op(), int(in.a()), int(in.b()), int(in.c())
	reg := func(r int) Value { return L.stack[int(f.base)+r] }
	k, r := -1, -1
	switch {
	case strings.HasPrefix(format, "attempt to index"):
		switch op {
		case opGetField, opGetIndex, opGetInt, opSelf:
			r = b
		case opSetField, opSetFieldK, opSetIndex, opSetIndexK, opSetInt:
			r = a
		case opGetGlobal:
			return " (upvalue '" + upName(p, b) + "')"
		case opSetGlobal, opSetGlobalK:
			return " (upvalue '" + upName(p, b) + "')"
		case opCheckGlobal:
			if b == 0 {
				return " (upvalue '" + upName(p, a) + "')"
			}
			r = a
		}
		if r >= 0 && reg(r).isTable() { // came from __index target, omit name
			return ""
		}
	case strings.HasPrefix(format, "attempt to perform arithmetic"), strings.HasPrefix(format, "attempt to perform bitwise"):
		bad := func(v Value) bool {
			if strings.HasPrefix(format, "attempt to perform bitwise") {
				return !v.isNum()
			}
			_, ok := toNumber(v)
			return !ok
		}
		switch {
		case op >= opAdd && op <= opShr:
			if r = b; !bad(reg(b)) {
				r = c
			}
		case op >= opAddK && op <= opShrK:
			if r = b; !bad(reg(b)) {
				r, k = -1, c
			}
		case op == opKArith:
			if r = c; b < len(p.K) && bad(p.K[b]) {
				r, k = -1, b
			}
		case op == opUnm || op == opBNot:
			r = b
		}
	case strings.HasPrefix(format, "attempt to concatenate"):
		if op == opConcat {
			for i := c; i >= b; i-- {
				if !concatible(reg(i)) {
					r = i
					break
				}
			}
		}
	case strings.HasPrefix(format, "attempt to get length"):
		if op == opLen {
			r = b
		}
	}
	if k >= 0 && k < len(p.K) && p.K[k].isStr() {
		return " (constant '" + cStr(p.K[k].str()) + "')"
	}
	if r < 0 {
		return ""
	}
	if w, n := regName(p, pc, r, 0); w != "" {
		return " (" + w + " '" + cStr(n) + "')"
	}
	return ""
}

func (L *Thread) globalFuncName(fn Value) string {
	ld := L.g.registry.getStr(L.g.intern("_LOADED"))
	if !ld.isTable() {
		return ""
	}
	best := ""
	mk, mv, ok, _ := ld.tab().next(Nil)
	for ok {
		if mk.isStr() && mv.isTable() {
			L.g.chargeVals(int64(len(mv.tab().arr)) + int64(mv.tab().mask))
			k, v, ok2, _ := mv.tab().next(Nil)
			for ok2 {
				if k.isStr() && v == fn {
					if mk.str() == "_G" {
						return k.str()
					}
					if s := mk.str() + "." + k.str(); best == "" || s < best {
						best = s
					}
				}
				k, v, ok2, _ = mv.tab().next(k)
			}
		}
		mk, mv, ok, _ = ld.tab().next(mk)
	}
	return best
}

func (L *Thread) traceback(msg string, level int) string {
	return dbgTrace(L, msg, msg != "", int64(level))
}
