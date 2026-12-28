package oboro

import (
	"errors"
	"slices"
	"strings"

	"github.com/corrupt952/oboro/internal/syntax"
	"github.com/corrupt952/oboro/internal/sys"
)

// CompiledChunk holds an immutable compiled Lua chunk that can be safely loaded
// into multiple concurrent States via State.LoadChunk or State.LoadChunkEnv.
type CompiledChunk struct {
	p *proto
}

func internSharedChunk(s string) *strObj {
	so := &strObj{hdr: hdr{KString}, s: s}
	so.share()
	return so
}

// Compile compiles Lua source text without creating a State. Binary chunks are rejected.
// The returned CompiledChunk is safe for concurrent use across States.
func Compile(src, name string) (*CompiledChunk, error) {
	if strings.HasPrefix(src, "\x1b") {
		return nil, &Error{
			Value:   mkStr("attempt to load a binary chunk (only text chunks are supported)"),
			msg:     "attempt to load a binary chunk (only text chunks are supported)",
			hasText: true,
		}
	}
	tr, err := syntax.Parse(name, src)
	if err != nil {
		return nil, &Error{Value: mkStr(err.Error()), msg: err.Error(), hasText: true, cause: ErrSyntax}
	}
	p, err := compile(nil, tr, name)
	if err != nil {
		var le *Error
		if errors.As(err, &le) {
			le.cause = ErrSyntax
			return nil, le
		}
		return nil, &Error{Value: mkStr(err.Error()), msg: err.Error(), hasText: true, cause: ErrSyntax}
	}
	return &CompiledChunk{p: p}, nil
}

// CompileNamed compiles Lua source text using file as the chunk name ("@" + file).
func CompileNamed(src, file string) (*CompiledChunk, error) {
	return Compile(src, "@"+file)
}

// CompileFile reads and compiles a Lua source file, skipping a leading '#' line.
func CompileFile(path string) (*CompiledChunk, error) {
	b, err := sys.ReadFile(path)
	if err != nil {
		return nil, err
	}
	src := syntax.StripShebang(string(b))
	if strings.HasPrefix(src, "\n\x1b") {
		return nil, &Error{
			Value:   mkStr("attempt to load a binary chunk (only text chunks are supported)"),
			msg:     "attempt to load a binary chunk (only text chunks are supported)",
			hasText: true,
		}
	}
	return Compile(src, "@"+path)
}

// LoadChunk binds a pre-compiled chunk to g using g's global table as _ENV.
func (g *State) LoadChunk(c *CompiledChunk) (Function, error) {
	if c == nil || c.p == nil {
		return Function{}, errors.New("lua: nil CompiledChunk")
	}
	return g.bindChunk(c, mkTable(g.globals))
}

// LoadChunkEnv binds a pre-compiled chunk to g with env as _ENV.
func (g *State) LoadChunkEnv(c *CompiledChunk, env *Table) (Function, error) {
	if c == nil || c.p == nil {
		return Function{}, errors.New("lua: nil CompiledChunk")
	}
	if env == nil {
		return Function{}, errors.New("lua: nil environment table")
	}
	return g.bindChunk(c, mkTable(env))
}

func (g *State) bindChunk(c *CompiledChunk, env Value) (fn Function, err error) {
	x := g.ext()
	checked := x.depth > 0 || g.limits.steps > 0 || g.limits.memory > 0 || x.timeout > 0 || x.ctx != nil || x.intr.Load() != nil
	if !checked {
		p := cloneProto(g, nil, c.p, nil)
		return Function{g, g.hold(mkLua(newMainClosure(p, env)))}, nil
	}
	L := g.cur
	if L == nil {
		L = g.main
	}
	if x.depth == 0 {
		g.arm(x)
	}
	x.depth++
	defer func() {
		x.depth--
		if x.depth == 0 {
			x.releaseCallCtx()
		}
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				e.msg = g.errText(g.hold(e.Value))
				fn, err = Function{}, e
				return
			}
			panic(r)
		}
	}()
	L.work(0)
	var alloc int64
	p := cloneProto(g, L, c.p, &alloc)
	return Function{g, g.hold(mkLua(newMainClosure(p, env)))}, nil
}

func cloneProto(g *State, L *Thread, src *proto, alloc *int64) *proto {
	need := int64(160) + int64(len(src.Code))*8 + int64(len(src.K))*int64(valueSize) + int64(len(src.loops))*8 + int64(len(src.Protos))*8 + int64(len(src.ShapeKeys))*128
	for _, v := range src.K {
		if v.isStr() {
			need += int64(len(v.str())) + 32
		}
	}
	for _, ks := range src.ShapeKeys {
		need += int64(len(ks)) * 16
	}
	if L != nil && alloc != nil {
		*alloc += need
		if g.limits.memory > 0 && (*alloc >= 1<<16 || need >= 1<<16) {
			L.checkAlloc(*alloc)
		}
	}
	g.allocated += need
	p := *src
	p.Code = slices.Clone(src.Code)
	if len(src.loops) > 0 {
		p.loops = make([]*numLoop, len(src.loops))
	}
	if len(src.K) > 0 {
		k := make([]Value, len(src.K))
		for i, v := range src.K {
			if v.isStr() {
				k[i] = mkStrObj(g.intern(v.str()))
			} else {
				k[i] = v
			}
		}
		p.K = k
	}
	if len(src.ShapeKeys) > 0 {
		p.Shapes = make([]*shape, len(src.ShapeKeys))
		for i, ks := range src.ShapeKeys {
			strs := make([]*strObj, len(ks))
			for j, k := range ks {
				strs[j] = p.K[k].strObj()
			}
			p.Shapes[i] = newShape(strs)
		}
	}
	if len(src.Protos) > 0 {
		ps := make([]*proto, len(src.Protos))
		for i, q := range src.Protos {
			ps[i] = cloneProto(g, L, q, alloc)
		}
		p.Protos = ps
	}
	return &p
}
