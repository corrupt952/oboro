// Package syntax parses Lua 5.5 source into a flat, resolved syntax tree.
package syntax

import (
	"math"
	"sync"
)

type (
	NodeID  uint32
	ListID  uint32
	StrID   uint32
	LocalID uint32
	FuncID  uint32
	LabelID uint32
)

type Node struct {
	Kind Kind
	Op   Op
	Line int32
	A    uint32
	B    uint32
	C    uint32
}

type Kind uint8

const (
	KindNone Kind = iota

	KindNil
	KindTrue
	KindFalse
	KindInt
	KindFloat
	KindString
	KindVararg

	KindFunction
	KindLocal
	KindUpvalue
	KindGlobal

	KindIndex
	KindField
	KindCall
	KindMethod

	KindUnary
	KindBinary
	KindConcat
	KindAnd
	KindOr
	KindParen

	KindTable
	KindPair
	KindNamed
)

const (
	KindLocalStat Kind = iota + 64
	KindLocalFunc
	KindAssign
	KindFuncStat
	KindCallStat
	KindDo
	KindWhile
	KindRepeat
	KindIf
	KindNumFor
	KindGenFor
	KindReturn
	KindBreak
	KindGoto
	KindLabel
)

type Op uint8

const (
	OpNone Op = iota
	OpAdd
	OpSub
	OpMul
	OpMod
	OpPow
	OpDiv
	OpIDiv
	OpBAnd
	OpBOr
	OpBXor
	OpShl
	OpShr
	OpEq
	OpNe
	OpLt
	OpLe
	OpGt
	OpGe
	OpNeg
	OpBNot
	OpNot
	OpLen
	EnvUpvalue
	EnvLocal
)

type Attr uint8

const (
	AttrNone Attr = iota
	AttrConst
	AttrClose
)

type Local struct {
	Name  StrID
	Func  FuncID
	Line  int32
	Depth int32
	Outer LocalID

	Attr     Attr
	Captured bool
	Assigned bool
	Inlined  bool
}

type Upvalue struct {
	Name      StrID
	FromLocal bool
	Index     uint32
	Root      LocalID
}

type Func struct {
	Parent     FuncID
	Line       int32
	EndLine    int32
	Params     ListID
	Body       ListID
	Upvalues   []Upvalue
	MaxLocals  int32
	VarargName LocalID
	IsVararg   bool
	HasClose   bool
	HasFuncs   bool
}

type Label struct {
	Name  StrID
	Func  FuncID
	Line  int32
	Depth int32
}

type Tree struct {
	Chunk   string
	Nodes   []Node
	Extra   []uint32
	Strings []string
	Locals  []Local
	Labels  []Label
	Funcs   []Func

	arena []Upvalue
}

var treePool = sync.Pool{New: func() any { return new(Tree) }}

func (t *Tree) Free() {
	if cap(t.Nodes) > 1<<14 || cap(t.Extra) > 1<<15 || cap(t.Strings) > 1<<12 || cap(t.Locals) > 1<<12 ||
		cap(t.Labels) > 1<<12 || cap(t.Funcs) > 1<<10 {
		return
	}
	clear(t.Strings)
	clear(t.Funcs)
	*t = Tree{Nodes: t.Nodes[:0], Extra: t.Extra[:0], Strings: t.Strings[:0], Locals: t.Locals[:0],
		Labels: t.Labels[:0], Funcs: t.Funcs[:0], arena: t.arena[:0]}
	treePool.Put(t)
}

func atLeast[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, 0, n)
	}
	return s
}

func (t *Tree) List(id ListID) []uint32 {
	if id == 0 {
		return nil
	}
	n := ListID(t.Extra[id])
	return t.Extra[id+1 : id+1+n : id+1+n]
}

func (t *Tree) LastLine(id ListID) int32 {
	return int32(t.Extra[id+1+ListID(t.Extra[id])])
}

func (t *Tree) Int(id NodeID) int64 {
	n := &t.Nodes[id]
	return int64(uint64(n.A) | uint64(n.B)<<32)
}

func (t *Tree) Float(id NodeID) float64 {
	n := &t.Nodes[id]
	return math.Float64frombits(uint64(n.A) | uint64(n.B)<<32)
}

type Error struct {
	Chunk string
	Line  int
	Msg   string
	EOF   bool
	near  int
}
