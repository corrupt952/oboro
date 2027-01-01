package oboro

import (
	"math"
	"unsafe"
)

// Kind identifies the type of a Lua value.
type Kind uint8

const (
	KNil Kind = iota
	KFalse
	KTrue
	KInt
	KFloat
	KString
	KTable
	KLuaFn
	KGoFn
	KUserdata
	KThread
	KLight
)

type hdr struct{ kind Kind }

// Value represents a Lua value.
type Value struct {
	p unsafe.Pointer
	n uint64
}

var (
	hInt   = hdr{KInt}
	hFloat = hdr{KFloat}
	hTrue  = hdr{KTrue}
	hFalse = hdr{KFalse}
)

// Nil is the Lua nil value, equivalent to the zero Value.
var Nil = Value{}

func mkInt(i int64) Value     { return Value{unsafe.Pointer(&hInt), uint64(i)} }
func mkFloat(f float64) Value { return Value{unsafe.Pointer(&hFloat), math.Float64bits(f)} }
func mkBool(b bool) Value {
	if b {
		return Value{unsafe.Pointer(&hTrue), 0}
	}
	return Value{unsafe.Pointer(&hFalse), 0}
}
func mkStr(s string) Value     { return Value{unsafe.Pointer(&strObj{hdr: hdr{KString}, s: s}), 0} }
func mkStrObj(s *strObj) Value { return Value{unsafe.Pointer(s), 0} }
func mkTable(t *Table) Value   { return Value{unsafe.Pointer(t), 0} }
func mkLua(c *closure) Value   { return Value{unsafe.Pointer(c), 0} }
func mkGo(f *goFunc) Value     { return Value{unsafe.Pointer(f), 0} }
func mkUD(u *userdata) Value   { return Value{unsafe.Pointer(u), 0} }
func mkThread(t *Thread) Value { return Value{unsafe.Pointer(t), 0} }

func (v Value) kind() Kind {
	if v.p == nil {
		return KNil
	}
	return (*hdr)(v.p).kind
}
func (v Value) isNil() bool     { return v.p == nil }
func (v Value) isInt() bool     { return v.p == unsafe.Pointer(&hInt) }
func (v Value) isFloat() bool   { return v.p == unsafe.Pointer(&hFloat) }
func (v Value) isNum() bool     { return v.isInt() || v.isFloat() }
func (v Value) falsy() bool     { return v.p == nil || v.p == unsafe.Pointer(&hFalse) }
func (v Value) isStr() bool     { return v.p != nil && (*hdr)(v.p).kind == KString }
func (v Value) isTable() bool   { return v.p != nil && (*hdr)(v.p).kind == KTable }
func (v Value) int() int64      { return int64(v.n) }
func (v Value) flt() float64    { return math.Float64frombits(v.n) }
func (v Value) strObj() *strObj { return (*strObj)(v.p) }
func (v Value) str() string     { return (*strObj)(v.p).s }
func (v Value) tab() *Table     { return (*Table)(v.p) }
func (v Value) lfn() *closure   { return (*closure)(v.p) }
func (v Value) gfn() *goFunc    { return (*goFunc)(v.p) }
func (v Value) ud() *userdata   { return (*userdata)(v.p) }
func (v Value) thr() *Thread    { return (*Thread)(v.p) }

type strObj struct {
	hdr
	mark uint16 // mark offset must remain at byte 2 across all heap object types
	hash uint32
	s    string
}

// Table represents a Lua table.
type Table struct {
	hdr
	flags uint8
	mark  uint16
	lnode uint8
	weak  uint8
	held  bool
	raw   bool
	arr   []Value
	node  unsafe.Pointer
	meta  *Table
	marks uint32
	site  uint32
	mask  uint32
	free  int32
	top   uint32
	idx   uint32
	id    uint32
	lim   uint8
	own   [3]uint8
}

type node struct {
	key, val Value
	next     int32
	h        uint32
}

type upvalDesc struct {
	Name    string
	InStack bool
	Idx     uint8
}

type locVar struct {
	Name           string
	Reg            uint8
	StartPC, EndPC int32
}

type proto struct {
	Code      []instr // Code..MaxStack fit in 64 bytes for call/return locality
	K         []Value
	NumParams uint8
	IsVararg  bool
	MaxStack  uint8
	room      uint32
	Protos    []*proto
	Upvals    []upvalDesc
	Lines     []int32
	Locals    []locVar
	Source    string
	LineDef   int32
	LastLine  int32
	loops     []*numLoop
	Shapes    []*shape
	ShapeKeys [][]uint16
	shortSrc  string
}

// While open, closed holds the stack index (n) and next open upvalue (p).
type upval struct {
	v      *Value
	closed Value
}

func (u *upval) next() *upval { return (*upval)(u.closed.p) }

// Followed in memory by nup *upval pointers; allocate only via makeClosure.
type closure struct {
	hdr
	nup  uint8
	mark uint16
	id   uint32
	p    *proto
}

func (c *closure) up(i uint32) *upval {
	return *(**upval)(unsafe.Add(unsafe.Pointer(c), unsafe.Sizeof(closure{})+uintptr(i)*unsafe.Sizeof(uintptr(0))))
}

func (c *closure) ups() []*upval {
	if c.nup == 0 {
		return nil
	}
	return unsafe.Slice((**upval)(unsafe.Add(unsafe.Pointer(c), unsafe.Sizeof(closure{}))), int(c.nup))
}

// GoFn is the low-level Go function signature callable from Lua.
type GoFn func(L *Thread) int

type goFunc struct {
	hdr
	id   uint32
	name string
	fn   GoFn
	ups  []Value
	fast fastFn
	quick
}

type quick struct {
	multi  multiFn
	refIdx bool
	prot   uint8
	choose bool
}

type multiFn func(L *Thread, fn, n int32, nret int16) bool

type fastFn func(r *Value, n int32) bool

// Uservalues are allocated inline via udN so plain userdata stays at 32 bytes.
type userdata struct {
	hdr
	nuv  uint8
	mark uint16
	id   uint32
	meta *Table
	data any
}

type udN[A any] struct {
	u  userdata
	uv A
}

func newUserdataUV(meta *Table, data any, uv ...Value) *userdata {
	switch len(uv) {
	case 0:
		return &userdata{hdr: hdr{KUserdata}, meta: meta, data: data}
	case 1:
		x := &udN[[1]Value]{u: userdata{hdr: hdr{KUserdata}, nuv: 1, meta: meta, data: data}}
		x.uv[0] = uv[0]
		return &x.u
	case 2:
		x := &udN[[2]Value]{u: userdata{hdr: hdr{KUserdata}, nuv: 2, meta: meta, data: data}}
		x.uv[0], x.uv[1] = uv[0], uv[1]
		return &x.u
	default:
		panic("oboro: unsupported uservalue count")
	}
}

func (u *userdata) uvs() []Value {
	if u.nuv == 0 {
		return nil
	}
	return unsafe.Slice((*Value)(unsafe.Add(unsafe.Pointer(u), unsafe.Sizeof(*u))), u.nuv)
}

type contKind uint8

const (
	contCall contKind = iota
	contStore
	contCond
	contDrop
	contConcat
)

type frame struct {
	cl     *closure
	gf     *goFunc
	pc     int32
	base   int32
	fn     int32
	top    int32
	nret   int16
	cont   contKind
	want   bool
	prot   uint8
	entry  bool
	hasTBC bool
	tail   bool
	dst    int32
	nva    int32
}

const quickRet = 1<<31 - 2

// nret..tail are contiguous for fast writes.
var _ [32 + 2*unsafe.Sizeof(uintptr(0))]byte = [unsafe.Sizeof(frame{})]byte{}

type threadStatus uint8

const (
	tsSuspended threadStatus = iota
	tsRunning
	tsNormal
	tsDead
)

// Thread represents a Lua coroutine (or the main thread) without using goroutines.
type Thread struct {
	hdr
	status    threadStatus
	mark      uint16
	skipped   uint16
	bare      bool
	g         *State
	stack     []Value
	top       int32
	frames    []frame
	openUps   *upval
	tbc       []int32
	parent    *Thread
	from      int32
	loopFrame int32
	nGo       int32
	hook      Value
	err       Value
	hs        *hookState
	trace     bool
	fin       bool
	leaving   bool
	inline    uint8
	id        uint32
	nC        int32
	stackEnd  uintptr
	lastFrame uintptr
}

// State represents a single Lua VM instance; not safe for concurrent use.
type State struct {
	main, cur *Thread
	registry  *Table
	globals   *Table
	strings   strTab
	mt        [16]*Table
	mmNames   [mmCount]*strObj
	binary    bool
	atLoop    bool
	budget    int64
	limits    limits
	stdout    writer
	allocated int64
	memNext   int64
	seed      uint64
	coFree    []coBuf
	sites     []tabSite
	loading   *Thread
	loaded    uint32
	coDead    []frame
	strs      *strReuse
	extCache  *ext
	refCursor *userdata
}
type writer interface{ Write([]byte) (int, error) }

// First 8 metamethods have absence cached in Table.flags.
type mm uint8

const (
	mmIndex mm = iota
	mmNewIndex
	mmGC
	mmMode
	mmLen
	mmEq
	mmCall
	mmClose
	mmAdd
	mmSub
	mmMul
	mmMod
	mmPow
	mmDiv
	mmIDiv
	mmBAnd
	mmBOr
	mmBXor
	mmShl
	mmShr
	mmUnm
	mmBNot
	mmLt
	mmLe
	mmConcat
	mmToString
	mmName
	mmPairs
	mmMetatable
	mmCount
)

var mmNameList = [mmCount]string{"__index", "__newindex", "__gc", "__mode", "__len", "__eq", "__call", "__close",
	"__add", "__sub", "__mul", "__mod", "__pow", "__div", "__idiv", "__band", "__bor", "__bxor", "__shl", "__shr",
	"__unm", "__bnot", "__lt", "__le", "__concat", "__tostring", "__name", "__pairs", "__metatable"}

// Error carries a Lua error value. Go functions panic with *Error.
type Error struct {
	Value     Value
	Traceback string
	text      string
	msg       string
	hasText   bool
	described bool
	cause     error
}

type instr uint64

func (i instr) a() uint32 { return uint32(uint8(i >> 8)) }
func (i instr) b() uint32 { return uint32(uint16(i >> 16)) }
func (i instr) c() uint32 { return uint32(uint16(i >> 32)) }
func (i instr) d() uint32 { return uint32(i >> 48) }
func (i instr) sj() int32 { return int32(i >> 32) }

func mkABC(op opcode, a, b, c int) instr {
	return instr(op) | instr(uint8(a))<<8 | instr(uint16(b))<<16 | instr(uint16(c))<<32
}
func mkABJ(op opcode, a, b int, j int32) instr {
	return instr(op) | instr(uint8(a))<<8 | instr(uint16(b))<<16 | instr(uint32(j))<<32
}

type opcode uint8

const (
	opMove opcode = iota
	opLoadI
	opLoadK
	opLoadNil
	opLoadBool
	opGetUp
	opSetUp
	opGetGlobal
	opSetGlobal
	opSetGlobalK
	opGetField
	opSetField
	opSetFieldK
	opGetIndex
	opSetIndex
	opSetIndexK
	opGetInt
	opSetInt
	opSelf
	opNewTable
	opSetList
	opClosure
	opVararg
	opAdd
	opSub
	opMul
	opDiv
	opMod
	opPow
	opIDiv
	opBAnd
	opBOr
	opBXor
	opShl
	opShr
	opAddK
	opSubK
	opMulK
	opDivK
	opModK
	opPowK
	opIDivK
	opBAndK
	opBOrK
	opBXorK
	opShlK
	opShrK
	opKArith
	opUnm
	opBNot
	opNot
	opLen
	opConcat
	opJmp
	opLoop
	opTest
	opTestSet
	opEqJ
	opLtJ
	opLeJ
	opEqKJ
	opLtKJ
	opLeKJ
	opGtKJ
	opGeKJ
	opCall
	opTailCall
	opReturn
	opReturn0
	opReturn1
	opForPrep
	opForLoop
	opTForPrep
	opTForCall
	opTForLoop
	opClose
	opTBC
	opVarargPrep
	opCheckGlobal
	opCount
)

type limits struct {
	steps    int64
	deadline int64
	memory   int64
}

var dbgLight = hdr{KLight}

func upvalIDValue(f Value, k int64, v *Value) Value {
	if v == nil {
		return Nil
	}
	id := unsafe.Pointer(v)
	if f.kind() == KLuaFn {
		id = unsafe.Pointer(f.lfn().ups()[k-1])
	}
	return Value{unsafe.Pointer(&dbgLight), uint64(uintptr(id))}
}
