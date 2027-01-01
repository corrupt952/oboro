package oboro

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"math"
	"math/bits"
	"os"
	"reflect"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/corrupt952/oboro/internal/syntax"
	"github.com/corrupt952/oboro/internal/sys"
)

// Lib selects standard libraries to open. Combine with |.
type Lib uint32

const (
	LibBase Lib = 1 << iota // base (print, pairs, pcall, load, etc.)
	LibString
	LibTable
	LibMath
	LibUTF8
	LibCoroutine
	LibOS
	LibIO
	LibDebug
	LibPackage // require and package

	// LibAll opens all standard libraries.
	LibAll = LibBase | LibString | LibTable | LibMath | LibUTF8 | LibCoroutine | LibOS | LibIO | LibDebug | LibPackage
	// LibSafe opens libraries without file or process access. When none of LibOS,
	// LibIO, or LibPackage is selected, dofile and loadfile are also omitted.
	LibSafe = LibBase | LibString | LibTable | LibMath | LibUTF8 | LibCoroutine
)

type config struct {
	binary  bool
	noEnv   bool
	libs    Lib
	stdout  io.Writer
	steps   int64
	memory  int64
	timeout time.Duration
	ctx     context.Context
}

// Option configures New.
type Option func(*config)

// WithLibs selects which standard libraries to open (default LibAll).
func WithLibs(libs Lib) Option { return func(c *config) { c.libs = libs } }

// WithStdout sets the writer for print and io.write. If it implements
// Flush() error, it is flushed when needed. A nil writer is ignored.
func WithStdout(w io.Writer) Option {
	return func(c *config) {
		if w != nil {
			c.stdout = w
		}
	}
}

// WithStepLimit sets the maximum execution steps per Go-to-Lua call. Loop
// back-edges and calls count as one step each; large standard library, concat,
// pattern, and table operations charge extra proportional to work done.
func WithStepLimit(n int64) Option { return func(c *config) { c.steps = n } }

// WithTimeout sets the maximum duration per Go-to-Lua call.
func WithTimeout(d time.Duration) Option { return func(c *config) { c.timeout = d } }

// WithMemoryLimit sets the approximate live Lua memory limit in bytes.
func WithMemoryLimit(bytes int64) Option { return func(c *config) { c.memory = bytes } }

// WithContext attaches a context applied to all calls on the State.
func WithContext(ctx context.Context) Option { return func(c *config) { c.ctx = ctx } }

// WithBinaryChunks allows loading string.dump bytecode. Validation only checks
// corruption, not malicious input; do not enable for untrusted code.
func WithBinaryChunks() Option { return func(c *config) { c.binary = true } }

// WithoutEnv ignores environment variables such as LUA_PATH.
func WithoutEnv() Option { return func(c *config) { c.noEnv = true } }

const initStateLive = 128 << 10

type ext struct {
	gc          gcState
	types       map[reflect.Type]*Table
	refs        map[reflect.Type]*Table
	errMeta     *Table
	viewMeta    *Table
	seqMeta     *Table
	seqClose    *Table
	ctx         context.Context
	timeout     time.Duration
	depth       int
	limited     bool
	inWith      bool
	intr        atomic.Pointer[string]
	intrMu      sync.Mutex
	activeC     context.CancelCauseFunc
	intrCtx     context.Context
	intrCan     context.CancelCauseFunc
	intrBase    context.Context
	callCtx     context.Context
	callCan     context.CancelCauseFunc
	callBase    context.Context
	callDead    int64
	warn        *goFunc
	slice       int64
	stepsUse    int64
	finOn       bool
	finRun      int64
	finUse      int64
	memLim      int64
	lastLive    int64
	lastLiveAt  int64
	shapes      map[*fieldSet]*shape
	lastSet     *fieldSet
	lastForm    *shape
	strsBuf     strReuse
	strCache    [64]*strObj
	rvBuf       []reflect.Value
	sizeWork    []Value
	sizeTrail   []unsafe.Pointer
	sizeSeen    map[unsafe.Pointer]struct{}
	sizeProtos  []*proto
	ctxCaught   bool
	goCalled    bool
	inSample    bool
	sampleFn    func(SampleInfo) error
	sampleEvery int64
	sampleLeft  int64
	sampleSlice int64
}

var errInterrupted = errors.New("oboro: interrupted")

var extKey = &strObj{hdr: hdr{KString}, s: "oboro.ext"}

func init() { extKey.share() }

func (g *State) ext() *ext {
	if g.extCache != nil {
		return g.extCache
	}
	v := g.registry.getStr(extKey)
	if v.kind() == KUserdata {
		x := v.ud().data.(*ext)
		g.extCache = x
		return x
	}
	x := &ext{lastLive: initStateLive}
	g.registry.setStr(g.main, extKey, mkUD(&userdata{hdr: hdr{KUserdata}, data: x}))
	g.extCache = x
	return x
}

func (x *ext) setType(t reflect.Type, m *Table) {
	if x.types == nil {
		x.types = map[reflect.Type]*Table{}
	}
	x.types[t] = m
}

// New creates a new Lua State. A State must not be used concurrently by multiple goroutines.
func New(opts ...Option) *State {
	c := config{libs: LibAll, stdout: os.Stdout}
	for _, o := range opts {
		o(&c)
	}
	g := newState(c.libs&LibBase != 0)
	g.stdout = c.stdout
	g.limits = limits{steps: c.steps, memory: c.memory}
	x := g.ext()
	x.ctx, x.timeout = c.ctx, c.timeout
	g.budget = freeBudget
	g.binary = c.binary
	L := g.main
	if c.noEnv {
		g.registry.setStr(L, g.intern("LUA_NOENV"), mkBool(true))
	}
	for _, l := range []struct {
		bit  Lib
		open func(*Thread)
	}{
		{LibBase, openBaseOwn}, {LibString, openString}, {LibTable, openTable},
		{LibMath, openMath}, {LibUTF8, openUTF8}, {LibCoroutine, openCoroutine}, {LibOS, openOS},
		{LibIO, openIO}, {LibDebug, openDebug}, {LibPackage, openPackage},
	} {
		if c.libs&l.bit != 0 {
			l.open(L)
		}
	}
	if c.libs&(LibOS|LibIO|LibPackage) == 0 {
		for _, name := range []string{"dofile", "loadfile"} {
			g.globals.setStr(L, g.intern(name), Nil)
		}
	}
	if c.memory > 0 {
		g.SetMemoryLimit(c.memory)
	}
	return g
}

// Flush flushes open files and stdout. Call before exiting.
func (g *State) Flush() error {
	g.main.flushFiles()
	return flushStdout(g)
}

func (g *State) loadChunk(src, name string, env Value) (*closure, error) {
	x := g.ext()
	checked := x.depth > 0 || g.limits.steps > 0 || g.limits.memory > 0 || x.timeout > 0 || x.ctx != nil || x.intr.Load() != nil
	if strings.HasPrefix(src, "\x1b") {
		if !g.binary {
			return nil, g.newError(mkStr("attempt to load a binary chunk (only text chunks are supported)"))
		}
		if checked {
			return g.loadChunkChecked(src, name, env, x)
		}
		cl, err := g.main.loadChunk(src, name, env)
		if err != nil {
			return nil, g.newError(mkStr(err.Error()))
		}
		return cl, nil
	}
	if checked {
		return g.loadChunkChecked(src, name, env, x)
	}
	tr, err := syntax.Parse(name, src)
	if err != nil {
		return nil, g.syntaxError(err)
	}
	p, err := compile(g, tr, name)
	if err != nil {
		var le *Error
		if errors.As(err, &le) {
			le.cause = ErrSyntax
			return nil, le
		}
		return nil, g.syntaxError(err)
	}
	cl := makeClosure(p)
	g.noteAlloc(closureBytes + int64(len(cl.ups()))*(ptrBytes+upvalBytes))
	for i := range cl.ups() {
		u := &upval{}
		u.v = &u.closed
		cl.ups()[i] = u
	}
	if len(cl.ups()) > 0 {
		cl.ups()[0].closed = env
	}
	return cl, nil
}

func (g *State) loadChunkChecked(src, name string, env Value, x *ext) (cl *closure, err error) {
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
				cl, err = nil, e
				return
			}
			panic(r)
		}
	}()
	g.chargeSrc(len(src))
	L.work(0)
	if strings.HasPrefix(src, "\x1b") {
		cl, err = L.loadChunk(src, name, env)
		if err != nil {
			return nil, g.newError(mkStr(err.Error()))
		}
		return cl, nil
	}
	cl, err = L.compileInput(&syntax.Input{Src: src, Done: true}, name, env)
	if err != nil {
		var le *Error
		if errors.As(err, &le) {
			le.cause = ErrSyntax
			return nil, le
		}
		return nil, g.syntaxError(err)
	}
	return cl, nil
}

func (g *State) syntaxError(err error) *Error {
	e := g.newError(mkStr(err.Error()))
	e.cause = ErrSyntax
	return e
}

func (g *State) newError(v Value) *Error {
	e := &Error{Value: g.hold(v)}
	e.msg = g.errText(v)
	return e
}

// Function is a Lua function bound to a State.
type Function struct {
	g *State
	v Value
}

// Value returns the function as a Lua Value. Convert to a Go func with State.Convert.
func (f Function) Value() Value { return f.v }

// Call invokes the function.
func (f Function) Call(args ...any) ([]Value, error) {
	if f.g == nil {
		return nil, errZeroFunc
	}
	return f.g.callValue(f.v, args)
}

var errZeroFunc = errors.New("lua: call of a zero Function")

// CallContext invokes the function, aborting when ctx is done.
func (f Function) CallContext(ctx context.Context, args ...any) ([]Value, error) {
	if f.g == nil {
		return nil, errZeroFunc
	}
	return f.g.withContext(ctx, func() ([]Value, error) { return f.g.callValue(f.v, args) })
}

// Load compiles src into a Function without executing it. name follows Lua's
// chunkname rules ("@file", "=label", or literal code); use LoadNamed for files.
func (g *State) Load(src, name string) (Function, error) {
	cl, err := g.loadChunk(src, name, mkTable(g.globals))
	if err != nil {
		return Function{}, err
	}
	return Function{g, g.hold(mkLua(cl))}, nil
}

// LoadNamed compiles src with chunkname "@"+file.
func (g *State) LoadNamed(src, file string) (Function, error) { return g.Load(src, "@"+file) }

// LoadEnv compiles src using env as its global environment (_ENV).
func (g *State) LoadEnv(src, name string, env *Table) (Function, error) {
	if env == nil {
		return Function{}, errors.New("lua: env table is nil")
	}
	cl, err := g.loadChunk(src, name, mkTable(env))
	if err != nil {
		return Function{}, err
	}
	return Function{g, g.hold(mkLua(cl))}, nil
}

// LoadFile reads and compiles a file, skipping a leading '#' line.
func (g *State) LoadFile(path string) (Function, error) {
	b, err := sys.ReadFile(path)
	if err != nil {
		return Function{}, err
	}
	src := syntax.StripShebang(string(b))
	if strings.HasPrefix(src, "\n\x1b") {
		return g.Load(src[1:], "@"+path)
	}
	return g.Load(src, "@"+path)
}

// DoString compiles and executes src.
func (g *State) DoString(src string, args ...any) ([]Value, error) {
	f, err := g.Load(src, src)
	if err != nil {
		return nil, err
	}
	return f.Call(args...)
}

// DoFile reads, compiles, and executes path.
func (g *State) DoFile(path string, args ...any) ([]Value, error) {
	f, err := g.LoadFile(path)
	if err != nil {
		return nil, err
	}
	return f.Call(args...)
}

// Call invokes fn (Function, Value, Go func, or dotted global name) and returns
// all results. Lua errors are returned as *Error.
func (g *State) Call(fn any, args ...any) ([]Value, error) {
	var f Value
	switch x := fn.(type) {
	case Function:
		f = x.v
	case Value:
		f = x
	case string:
		v, err := GetIn[Value](g, g.globals, x)
		if err != nil {
			return nil, err
		}
		if v.isNil() {
			return nil, fmt.Errorf("lua: function %q is not defined", x)
		}
		f = v
	default:
		v, err := toValue(g, fn, 0)
		if err != nil {
			return nil, err
		}
		f = v
	}
	return g.callValue(f, args)
}

// Interrupt stops running Lua code with msg from any goroutine or signal
// handler. It is catchable by pcall. Passing "" clears a pending interrupt.
// An interrupt delivered after a call returns persists for the next call until cleared.
func (g *State) Interrupt(msg string) {
	x := g.ext()
	if msg == "" {
		x.intr.Store(nil)
		return
	}
	x.intr.Store(&msg)
	x.intrMu.Lock()
	c := x.activeC
	x.intrMu.Unlock()
	if c != nil {
		c(errInterrupted)
	}
}

// CallContext runs Call and aborts when ctx is done, returning an error matching ctx.Err().
func (g *State) CallContext(ctx context.Context, fn any, args ...any) ([]Value, error) {
	return g.withContext(ctx, func() ([]Value, error) { return g.Call(fn, args...) })
}

type mergedCtx struct {
	context.Context
	parent context.Context
}

func (m mergedCtx) Deadline() (time.Time, bool) {
	d1, ok1 := m.Context.Deadline()
	d2, ok2 := m.parent.Deadline()
	if !ok1 {
		return d2, ok2
	}
	if !ok2 || d1.Before(d2) {
		return d1, true
	}
	return d2, true
}

func (m mergedCtx) Value(key any) any {
	if v := m.Context.Value(key); v != nil {
		return v
	}
	return m.parent.Value(key)
}

func (g *State) withContext(ctx context.Context, run func() ([]Value, error)) ([]Value, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	x := g.ext()
	old := x.ctx
	var stopOld func() bool
	var cancelMerged context.CancelCauseFunc
	if old != nil {
		if err := old.Err(); err != nil {
			return nil, err
		}
		var base context.Context
		base, cancelMerged = context.WithCancelCause(ctx)
		stopOld = context.AfterFunc(old, func() { cancelMerged(context.Cause(old)) })
		ctx = mergedCtx{Context: base, parent: old}
	}
	oldSlice, oldBudget := x.slice, g.budget
	oldInWith := x.inWith
	oldCallCtx, oldCallCan, oldCallBase, oldCallDead := x.callCtx, x.callCan, x.callBase, x.callDead
	x.intrMu.Lock()
	oldActive := x.activeC
	x.activeC = nil
	x.intrMu.Unlock()
	x.ctx, x.inWith = ctx, true
	x.callCtx, x.callCan, x.callBase, x.callDead = nil, nil, nil, 0
	if x.depth > 0 {
		if x.limited {
			g.settle(x)
		} else if x.sampleFn != nil && !x.finOn {
			if d := x.sampleSlice - g.budget; d > 0 {
				x.sampleLeft -= d
			}
		}
		x.limited = true
		g.refill(x)
	}
	defer func() {
		if x.callCan != nil {
			x.callCan(nil)
		}
		if stopOld != nil {
			stopOld()
			cancelMerged(nil)
		}
		x.ctx, x.inWith = old, oldInWith
		x.callCtx, x.callCan, x.callBase, x.callDead = oldCallCtx, oldCallCan, oldCallBase, oldCallDead
		x.intrMu.Lock()
		x.activeC = oldActive
		x.intrMu.Unlock()
		x.limited = g.limits.steps > 0 || g.limits.memory > 0 || x.timeout > 0 || x.ctx != nil
		if x.depth > 0 {
			g.settle(x)
			if x.limited {
				g.refill(x)
			} else if x.sampleFn != nil && !x.finOn {
				n := int64(freeBudget)
				if x.gc.active {
					n = gcSlice
				}
				n = min(n, sampleBudget(x.sampleLeft))
				x.sampleSlice, g.budget = n, n
			} else {
				x.slice, g.budget = oldSlice, oldBudget
			}
		}
	}()
	return run()
}

func (x *ext) releaseCallCtx() {
	if x.callCan != nil {
		x.callCan(nil)
		x.callCtx, x.callCan, x.callBase, x.callDead = nil, nil, nil, 0
		x.intrMu.Lock()
		x.activeC = x.intrCan
		x.intrMu.Unlock()
	}
}

func (x *ext) closeContexts() {
	x.intrMu.Lock()
	x.activeC = nil
	x.intrMu.Unlock()
	if x.callCan != nil {
		x.callCan(nil)
		x.callCtx, x.callCan, x.callBase, x.callDead = nil, nil, nil, 0
	}
	if x.intrCan != nil {
		x.intrCan(nil)
		x.intrCtx, x.intrCan, x.intrBase = nil, nil, nil
	}
}

func (x *ext) leave(L *Thread) {
	if x.depth--; x.depth == 0 {
		if x.sampleFn != nil && !x.finOn {
			g := L.g
			if x.limited {
				g.settle(x)
			} else if d := x.sampleSlice - g.budget; d > 0 {
				x.sampleLeft -= d
			}
		}
		x.releaseCallCtx()
		L.forget()
	}
}

func (g *State) callValue(f Value, args []any) ([]Value, error) {
	var few [8]Value
	var vals []Value
	if len(args) <= len(few) {
		vals = few[:len(args)]
	} else {
		vals = make([]Value, len(args))
	}
	for i, a := range args {
		v, err := toValue(g, a, 0)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", i+1, err)
		}
		vals[i] = v
	}

	x := g.ext()
	if x.depth == 0 {
		if !x.inWith && x.ctx != nil {
			if err := x.ctx.Err(); err != nil {
				return nil, g.newError(g.errorValue(err))
			}
		}
		g.arm(x)
	}
	x.depth++
	L := g.cur
	defer x.leave(L)
	start := L.frames[len(L.frames)-1].top
	if e := L.room(len(vals)); e != nil {
		return nil, e
	}
	L.push(f)
	for _, a := range vals {
		L.push(a)
	}
	if e := L.pcallAt(len(vals), -1); e != nil {
		L.frames[len(L.frames)-1].top = start
		g.hold(e.Value)
		if e.msg = e.text; !e.hasText {
			e.msg = g.errText(e.Value)
		}
		return nil, e
	}
	fr := &L.frames[len(L.frames)-1]
	var res []Value
	if fr.top > start {
		res = append(res, L.stack[start:fr.top]...)
	}
	fr.top = start
	if x.depth == 1 && !x.ctxCaught && x.limited && (g.limits.deadline != 0 || x.goCalled && x.ctx != nil) {
		if err := g.returnExpiredErr(x); err != nil {
			return nil, g.newError(g.errorValue(err))
		}
	}
	return g.holdAll(res), nil
}

func (L *Thread) room(n int) *Error {
	if int(L.frames[len(L.frames)-1].top)+n+stackSlack > maxStackLen {
		return L.g.newError(mkStr("stack overflow (too many arguments)"))
	}
	return nil
}

// Globals returns the global environment table.
func (g *State) Globals() *Table { return g.hold(mkTable(g.globals)).tab() }

// NewTable creates an empty table.
func (g *State) NewTable() *Table {
	g.noteAlloc(tableBytes)
	return g.hold(mkTable(newTable(0, 0))).tab()
}

// NewTableCap creates an empty table pre-sized for narr sequence elements and nhash hash entries.
func (g *State) NewTableCap(narr, nhash int) *Table {
	if narr < 0 {
		narr = 0
	}
	if nhash < 0 {
		nhash = 0
	} else if nhash > maxTableHash {
		nhash = maxTableHash
	}
	var nodes int64
	if nhash > 0 {
		nodes = int64(1) << bits.Len64(uint64(nhash-1))
	}
	g.noteAlloc(int64(narr)*int64(valueSize) + nodes*int64(nodeSize) + tableBytes)
	return g.hold(mkTable(newTable(narr, nhash))).tab()
}

const maxTableHash = 1 << 29

// SetMemoryLimit sets or clears the State's memory limit in bytes (<= 0 disables it).
// It may be called between calls to adjust the per-call budget on a reused State.
func (g *State) SetMemoryLimit(bytes int64) {
	if bytes < 0 {
		bytes = 0
	}
	g.limits.memory = bytes
	x := g.ext()
	if x.gc.given != nil {
		x.gc.given.mem = bytes
	}
	g.drainHostAlloc(x)
	g.syncMemLimit(x)
	if x.depth > 0 {
		if x.limited {
			g.settle(x)
		} else if x.sampleFn != nil && !x.finOn {
			if d := x.sampleSlice - g.budget; d > 0 {
				x.sampleLeft -= d
			}
			x.sampleSlice = 0
		}
	}
	x.limited = g.limits.steps > 0 || g.limits.memory > 0 || x.timeout > 0 || x.ctx != nil
	if x.depth > 0 {
		if x.limited {
			g.refill(x)
			if bytes > 0 && g.allocated > g.memNext {
				g.hurry()
			}
		} else {
			n := int64(freeBudget)
			if x.gc.active {
				n = gcSlice
			}
			if x.sampleFn != nil && !x.finOn {
				n = min(n, sampleBudget(x.sampleLeft))
				x.sampleSlice, g.budget = n, n
			} else {
				g.budget = n
			}
		}
	}
}

// Set assigns a Go value to a global variable.
func (g *State) Set(name string, v any) error { return g.SetIn(g.globals, name, v) }

// Get returns a global variable.
func (g *State) Get(name string) Value {
	return g.hold(g.globals.getStr(&strObj{hdr: hdr{KString}, s: name}))
}

// SetIn assigns any Go value (including funcs and registered types) into table t.
func (g *State) SetIn(t *Table, key, v any) error {
	if t == nil {
		return errors.New("lua: table is nil")
	}
	val, err := g.toValueNamed(v, key)
	if err != nil {
		return err
	}
	k, err := toValue(g, key, 0)
	if err != nil {
		return err
	}
	return t.putChecked(k, val)
}

func (t *Table) putChecked(k, v Value) error {
	if k.isNil() {
		return errors.New("lua: table key is nil")
	}
	if k.isFloat() && math.IsNaN(k.flt()) {
		return errors.New("lua: table key is NaN")
	}
	t.set(nil, k, v)
	return nil
}

// Get performs a raw table lookup, returning Nil for missing or invalid keys.
func (t *Table) Get(key any) Value {
	switch k := key.(type) {
	case string:
		return holdFrom(t, t.getStr(&strObj{hdr: hdr{KString}, s: k}))
	case int:
		return holdFrom(t, t.getInt(int64(k)))
	}
	k, err := toValue(nil, key, 0)
	if err != nil || k.isNil() {
		return Nil
	}
	return holdFrom(t, t.get(k))
}

func needState(err error, v any, instead string) error {
	if errors.Is(err, errNeedState) {
		return fmt.Errorf("lua: a table alone cannot hold a Go %T; use %s", v, instead)
	}
	return err
}

// Set performs a raw table assignment. Values requiring a State (funcs,
// registered types, pointers) need g.SetIn(t, key, v).
func (t *Table) Set(key, v any) error {
	k, err := toValue(nil, key, 0)
	if err != nil {
		return err
	}
	val, err := toValue(nil, v, 0)
	if err != nil {
		return needState(err, v, "g.SetIn(t, key, value) instead of t.Set(key, value)")
	}
	return t.putChecked(k, val)
}

// RawGet returns the value stored at key without invoking metamethods or Go reflection.
func (t *Table) RawGet(key Value) Value {
	if key.isNil() {
		return Nil
	}
	return holdFrom(t, t.get(key))
}

// RawGetInt returns the value stored at integer key i without invoking metamethods.
func (t *Table) RawGetInt(i int64) Value {
	return holdFrom(t, t.getInt(i))
}

// RawSet stores v at key without invoking metamethods or Go reflection.
func (t *Table) RawSet(key, v Value) error {
	return t.putChecked(key, v)
}

// RawSetInt stores v at integer key i without invoking metamethods or Go reflection.
func (t *Table) RawSetInt(i int64, v Value) {
	t.setInt(nil, i, v)
}

// Append appends v to the table.
func (t *Table) Append(v any) error {
	val, err := toValue(nil, v, 0)
	if err != nil {
		return needState(err, v, "g.SetIn(t, t.Len()+1, value) instead of t.Append(value)")
	}
	return t.putChecked(mkInt(t.length()+1), val)
}

// Len returns the raw # length of the table without invoking metamethods.
func (t *Table) Len() int { return int(t.length()) }

// All iterates over all key-value pairs in the table.
func (t *Table) All() iter.Seq2[Value, Value] {
	return func(yield func(Value, Value) bool) {
		t.each()(func(k, v Value) bool { return yield(holdFrom(t, k), holdFrom(t, v)) })
	}
}

func (t *Table) each() iter.Seq2[Value, Value] {
	return func(yield func(Value, Value) bool) {
		k := Nil
		for {
			nk, v, ok, valid := t.next(k)
			if !ok || !valid || !yield(nk, v) {
				return
			}
			k = nk
		}
	}
}

// Value returns the table as a Lua Value.
func (t *Table) Value() Value { return mkTable(t) }

// Metatable returns the table's metatable, or nil.
func (t *Table) Metatable() *Table {
	if t.meta != nil {
		holdFrom(t, mkTable(t.meta))
	}
	return t.meta
}

// Kind returns the value's Kind.
func (v Value) Kind() Kind { return v.kind() }

// IsNil reports whether v is nil.
func (v Value) IsNil() bool { return v.p == nil }

// Truthy reports whether v is truthy in Lua.
func (v Value) Truthy() bool { return !v.falsy() }

// Type returns the Lua type() name of v.
func (v Value) Type() string { return v.kind().String() }

// Int returns v as an int64 if it is an integer or equal float.
func (v Value) Int() (int64, bool) {
	if v.isInt() {
		return v.int(), true
	}
	if v.isFloat() {
		return toInteger(v)
	}
	return 0, false
}

// Float returns v as a float64 if it is a number.
func (v Value) Float() (float64, bool) {
	if v.isFloat() {
		return v.flt(), true
	}
	if v.isInt() {
		return float64(v.int()), true
	}
	return 0, false
}

// Str returns v as a string if it is a string.
func (v Value) Str() (string, bool) {
	if v.isStr() {
		return v.str(), true
	}
	return "", false
}

// Table returns v as a *Table if it is a table.
func (v Value) Table() (*Table, bool) {
	if v.isTable() {
		return v.tab(), true
	}
	return nil, false
}

// UserData returns the Go value held by a userdata.
func (v Value) UserData() (any, bool) {
	if v.kind() == KUserdata {
		u := v.ud()
		if isRefUD(u) {
			if _, err := refResolve(nil, u); err != nil {
				return nil, false
			}
		}
		return u.data, true
	}
	return nil, false
}

// String formats v for display without calling metamethods.
func (v Value) String() string {
	switch v.kind() {
	case KNil:
		return "nil"
	case KFalse:
		return "false"
	case KTrue:
		return "true"
	case KInt, KFloat:
		return numString(v)
	case KString:
		return v.str()
	case KUserdata:
		if e, ok := v.ud().data.(error); ok {
			return e.Error()
		}
	}
	return fmt.Sprintf("%s: %p", v.kind(), v.p)
}

// String returns the Lua type() name for k.
func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

// Coroutine is a Lua coroutine driven from Go.
type Coroutine struct {
	g *State
	t *Thread
}

// NewCoroutine creates a coroutine whose body is fn.
func (g *State) NewCoroutine(fn any) (*Coroutine, error) {
	v, err := toValue(g, fn, 0)
	if err != nil {
		return nil, err
	}
	if k := v.kind(); k != KLuaFn && k != KGoFn {
		return nil, fmt.Errorf("lua: function expected, got %s", k)
	}
	t := newCoroutine(g, v)
	g.hold(mkThread(t))
	return &Coroutine{g, t}, nil
}

var errZeroCo = errors.New("lua: resume of a nil or zero Coroutine")

// ResumeContext runs Resume and aborts if ctx is done. If ctx is already done
// before resuming, it returns ctx.Err() without changing the coroutine's status;
// canceling mid-execution aborts and marks the coroutine dead.
func (c *Coroutine) ResumeContext(ctx context.Context, args ...any) ([]Value, error) {
	if c == nil || c.g == nil || c.t == nil {
		return nil, errZeroCo
	}
	return c.g.withContext(ctx, func() ([]Value, error) { return c.Resume(args...) })
}

// Resume advances the coroutine until yield or return. Step and time limits
// apply per Resume call.
func (c *Coroutine) Resume(args ...any) (out []Value, err error) {
	if c == nil || c.g == nil || c.t == nil {
		return nil, errZeroCo
	}
	g := c.g
	vals := make([]Value, len(args))
	for i, a := range args {
		v, err := toValue(g, a, 0)
		if err != nil {
			return nil, fmt.Errorf("argument %d: %w", i+1, err)
		}
		vals[i] = v
	}
	x := g.ext()
	if x.depth == 0 {
		if !x.inWith && x.ctx != nil {
			if err := x.ctx.Err(); err != nil {
				return nil, g.newError(g.errorValue(err))
			}
		}
		g.arm(x)
	}
	x.depth++
	L := g.cur
	defer func() {
		if x.leave(L); x.depth == 0 && len(c.t.frames) > 0 && len(c.t.stack) > 0 {
			c.t.forget()
		}
	}()
	start := L.frames[len(L.frames)-1].top
	if e := L.room(len(vals)); e != nil {
		return nil, e
	}
	for _, v := range vals {
		L.push(v)
	}
	nf, ngo, status := len(L.frames), L.nGo, L.status
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		L.dropResumed()
		L.cut(nf)
		L.frames[nf-1].top = start
		L.nGo, L.status, g.cur = ngo, status, L
		e, ok := r.(*Error)
		if !ok {
			ip, ok := r.(*internalPanic)
			if !ok {
				ip = &internalPanic{r, debug.Stack()}
			}
			e = &Error{Value: mkStr(ip.Error()), Traceback: string(ip.stack)}
		}
		e.msg = g.errText(g.hold(e.Value))
		out, err = nil, e
	}()
	wasDead := c.Done()
	ok, n := L.resume(c.t, len(vals))
	fr := &L.frames[len(L.frames)-1]
	res := g.holdAll(append([]Value(nil), L.stack[fr.top-int32(n):fr.top]...))
	fr.top = start
	if !ok {
		e := Nil
		if len(res) > 0 {
			e = res[0]
		}
		le := g.newError(e)
		if !wasDead && c.Done() {
			le.Traceback = c.t.traceback("", 0)
		}
		return nil, le
	}
	if x.depth == 1 && !x.ctxCaught && x.limited && (g.limits.deadline != 0 || x.goCalled && x.ctx != nil) {
		if err := g.returnExpiredErr(x); err != nil {
			if c.t.status != tsDead {
				c.t.closeUps(0)
				c.t.tbc = c.t.tbc[:0]
				c.t.frames = c.t.frames[:1]
				c.t.status = tsDead
				c.t.recycle()
			}
			return nil, g.newError(g.errorValue(err))
		}
	}
	return res, nil
}

// Done reports whether the coroutine has finished.
func (c *Coroutine) Done() bool { return c == nil || c.t == nil || c.t.status == tsDead }

// Status returns the same status string as coroutine.status.
func (c *Coroutine) Status() string {
	if c == nil || c.t == nil {
		return "dead"
	}
	return [...]string{"suspended", "running", "normal", "dead"}[c.t.status]
}

// Sentinel errors matched via errors.Is. Timeouts return context.DeadlineExceeded
// and cancellations return context.Canceled.
var (
	// ErrSyntax is returned for syntax errors from Load and similar calls.
	ErrSyntax = errors.New("lua: syntax error")
	// ErrStepLimit is returned when WithStepLimit is exceeded.
	ErrStepLimit = errors.New("lua: step limit exceeded")
	// ErrMemoryLimit is returned when WithMemoryLimit is exceeded.
	ErrMemoryLimit = errors.New("lua: memory limit exceeded")
)

var memLimitErr = func() Value {
	s := &strObj{hdr: hdr{KString}, s: "not enough memory"}
	s.share()
	return mkStrObj(s)
}()

// Is matches ErrMemoryLimit for errors.Is.
func (e *Error) Is(target error) bool {
	return target == ErrMemoryLimit && e.Value.p == memLimitErr.p
}

// Unwrap returns the underlying Go error, ErrSyntax, or ErrStepLimit.
func (e *Error) Unwrap() error {
	if e.Value.kind() == KUserdata {
		if err, ok := e.Value.ud().data.(error); ok {
			return err
		}
	}
	return e.cause
}

// Line returns the first line number found in the error message or traceback, or 0.
func (e *Error) Line() int {
	if e.Value.isStr() {
		if n := lineIn(e.Value.str()); n > 0 {
			return n
		}
	}
	for _, l := range strings.Split(e.Traceback, "\n") {
		if n := lineIn(strings.TrimSpace(l)); n > 0 {
			return n
		}
	}
	return 0
}

func lineIn(s string) int {
	for i := 0; i < len(s) && s[i] != '\n'; i++ {
		if s[i] != ':' {
			continue
		}
		j := i + 1
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if j > i+1 && j < len(s) && s[j] == ':' {
			n, _ := strconv.Atoi(s[i+1 : j])
			return n
		}
	}
	return 0
}

func (g *State) errText(v Value) string {
	switch v.kind() {
	case KString, KInt, KFloat:
		return v.String()
	case KUserdata:
		if e, ok := v.ud().data.(error); ok {
			return e.Error()
		}
	}
	L := g.cur
	if !L.metaMethod(v, mmToString).isNil() {
		start := L.frames[len(L.frames)-1].top
		L.push(mkGoFn("tostring", func(L *Thread) int { L.push(mkStr(L.tostring(L.arg(1)))); return 1 }))
		L.push(v)
		e := L.pcallAt(1, 1)
		r := L.stack[start]
		L.frames[len(L.frames)-1].top = start
		if e == nil && r.isStr() {
			return r.str()
		}
	}
	return fmt.Sprintf("(error object is a %s value)", v.kind())
}

func (L *Thread) throwGo(err error) {
	if le, ok := err.(*Error); ok {
		if le.cause == ErrStepLimit {
			L.throwLimit(le.Value, le.cause)
		}
		panic(&Error{Value: le.Value, cause: le.cause})
	}
	L.throw(L.g.errorValue(err))
}

func (g *State) errorValue(err error) Value {
	x := g.ext()
	if x.errMeta == nil {
		m := newTable(0, 4)
		str := mkGoFn("tostring", func(L *Thread) int {
			if e, ok := L.arg(1).UserData(); ok {
				if e, ok := e.(error); ok {
					L.push(mkStr(e.Error()))
					return 1
				}
			}
			L.push(mkStr("error"))
			return 1
		})
		_ = m.putChecked(mkStr("__tostring"), str)
		_ = m.putChecked(mkStr("__concat"), mkGoFn("concat", func(L *Thread) int {
			L.pushStr(L.tostring(L.arg(1)) + L.tostring(L.arg(2)))
			return 1
		}))
		_ = m.putChecked(mkStr("__name"), mkStr("error"))
		_ = m.putChecked(mkStr("__metatable"), mkBool(false))
		x.errMeta = m
	}
	return mkUD(&userdata{hdr: hdr{KUserdata}, meta: x.errMeta, data: err})
}

// State returns the State owning L.
func (L *Thread) State() *State { return L.g }

func sameCtx(a, b context.Context) bool {
	if a == nil || b == nil {
		return a == b
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb {
		return false
	}
	if ta.Comparable() {
		return a == b
	}
	return reflect.DeepEqual(a, b)
}

// Context returns the context active for the current Lua call.
// It inherits WithContext, CallContext, and ResumeContext, honors WithTimeout's
// remaining deadline, and is canceled when State.Interrupt is called.
func (L *Thread) Context() context.Context {
	g := L.g
	x := g.ext()
	base := x.ctx
	if base == nil {
		base = context.Background()
	}
	dead := g.limits.deadline
	pending := x.intr.Load() != nil
	if dead == 0 && !x.inWith {
		if x.intrCtx != nil && sameCtx(x.intrBase, base) && (context.Cause(x.intrCtx) == errInterrupted) == pending {
			return x.intrCtx
		}
		if x.intrCan != nil {
			x.intrCan(nil)
		}
		ctx, cancel := context.WithCancelCause(base)
		x.intrMu.Lock()
		x.activeC = cancel
		hit := x.intr.Load()
		x.intrMu.Unlock()
		if hit != nil {
			cancel(errInterrupted)
		}
		x.intrCtx, x.intrCan, x.intrBase = ctx, cancel, base
		return ctx
	}
	if x.callCtx != nil && sameCtx(x.callBase, base) && x.callDead == dead && (context.Cause(x.callCtx) == errInterrupted) == pending {
		return x.callCtx
	}
	if x.callCan != nil {
		x.callCan(nil)
	}
	var ctx context.Context
	var cancel context.CancelCauseFunc
	var cleanup context.CancelCauseFunc
	if dead > 0 {
		cctx, ccan := context.WithCancelCause(base)
		dctx, dcan := context.WithDeadline(cctx, time.Unix(0, dead))
		ctx = dctx
		cancel = ccan
		cleanup = func(cause error) {
			dcan()
			ccan(cause)
		}
	} else {
		ctx, cancel = context.WithCancelCause(base)
		cleanup = cancel
	}
	x.intrMu.Lock()
	x.activeC = cancel
	hit := x.intr.Load()
	x.intrMu.Unlock()
	if hit != nil {
		cancel(errInterrupted)
	}
	x.callCtx, x.callCan, x.callBase, x.callDead = ctx, cleanup, base, dead
	return ctx
}

// NumArgs returns the number of arguments passed to the Go function.
func (L *Thread) NumArgs() int { return L.nargs() }

// Arg returns the i-th argument (1-based), or Nil.
func (L *Thread) Arg(i int) Value { return L.g.hold(L.arg(i)) }

// Push converts and pushes a result onto the stack like State.ToValue.
func (L *Thread) Push(v any) {
	x, err := toValue(L.g, v, 0)
	if err != nil {
		L.throwGo(err)
	}
	L.push(x)
}

// Errorf raises a Lua error with the caller's source location. It does not return.
func (L *Thread) Errorf(format string, a ...any) { L.errorf("%s", fmt.Sprintf(format, a...)) }
