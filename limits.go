package oboro

import (
	"context"
	"errors"
	"math"
	"time"
)

const (
	// Interval for checking Interrupt when no limit is set; kept small because
	// sub-chargeMin string operations take microseconds per step.
	freeBudget = 1 << 14
	stepSlice  = 1000
)

// Mirrors PUC-Rio's C-call depth: Go nesting (nGo) plus non-nested protected,
// metamethod, and __close frames (nC). Crossing cLimit raises "C stack overflow"
// once, leaving 20 extra slots for error handlers. nC equals the count of
// active frames with cont != contCall since the current resume.
const (
	cLimit    = 198 // PUC-Rio's 200 minus lua CLI base depth
	cLimitErr = cLimit + 20
)

func (L *Thread) cDepth() int32 { return L.nGo + L.nC }

func (L *Thread) unC() {
	if L.nC > 0 {
		L.nC--
	}
}

func (L *Thread) cCheck() {
	if m := L.cFull(); m == errInHandler {
		L.throw(mkStr(m))
	} else if m != "" {
		L.throw(mkStr(L.where(0) + m))
	}
}

func (L *Thread) cFull() string {
	switch d := L.cDepth(); {
	case d == cLimit:
		return "C stack overflow"
	case d >= cLimitErr:
		return errInHandler
	}
	return ""
}

func (L *Thread) cut(n int) {
	for i := n; i < len(L.frames); i++ {
		if L.frames[i].cont != contCall {
			L.unC()
		}
	}
	L.frames = L.frames[:n]
}

func (g *State) arm(x *ext) {
	x.limited = g.limits.steps > 0 || g.limits.memory > 0 || x.timeout > 0 || x.ctx != nil
	x.ctxCaught, x.goCalled = false, false
	// Force periodic auto-GC checks when only short calls execute.
	due := false
	if x.gc.active {
		x.gc.arms++
		due = x.gc.arms%64 == 0 || len(x.gc.due) > 0
	}
	if !x.limited {
		g.budget = freeBudget
		if x.gc.active {
			g.budget = gcSlice
		}
		if x.sampleFn != nil {
			n := min(g.budget, sampleBudget(x.sampleLeft))
			x.sampleSlice, g.budget = n, n
		}
		if due {
			g.hurry()
		}
		return
	}
	x.stepsUse, x.finUse = 0, 0
	g.limits.deadline = 0
	if x.timeout > 0 {
		g.limits.deadline = time.Now().Add(x.timeout).UnixNano()
	}
	if g.limits.memory > 0 {
		g.drainHostAlloc(x)
	}
	if g.limits.memory != x.memLim {
		g.syncMemLimit(x)
	}
	g.refill(x)
	if due || g.limits.memory > 0 && g.allocated > g.memNext {
		g.hurry()
	}
}

func sampleBudget(left int64) int64 {
	if left <= 1 {
		return 0
	}
	return left - 1
}

func (g *State) refill(x *ext) {
	n := int64(stepSlice)
	if g.limits.steps > 0 {
		n = max(0, min(n, g.limits.steps-x.stepsUse))
	}
	if x.sampleFn != nil && !x.finOn {
		n = min(n, sampleBudget(x.sampleLeft))
	}
	if x.finOn {
		n = stepSlice
	}
	x.slice, g.budget = n, n
}

// Finalizer steps are accounted separately from caller steps so GC timing does
// not skew limits. Each __gc receives finGrace unstoppable steps so short
// cleanups are not aborted mid-way and lost forever.
const finGrace = 10000

func (x *ext) spare(n int) bool {
	if !x.finOn {
		return false
	}
	if n <= 1 {
		n = stepSlice
	}
	x.finRun += int64(n)
	return x.finRun <= finGrace
}

func (x *ext) taken(m *string) {
	if !x.finOn {
		x.intr.CompareAndSwap(m, nil)
	}
}

func (g *State) contextErr(x *ext) error {
	if x.ctx == nil {
		return nil
	}
	g.refCursor = nil
	return x.ctx.Err()
}

func (g *State) returnExpiredErr(x *ext) error {
	if g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline {
		return context.DeadlineExceeded
	}
	if x.goCalled {
		return g.contextErr(x)
	}
	return nil
}

func (g *State) matchesExpiredErr(x *ext, err error) bool {
	if g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline && errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if x.ctx != nil {
		if ce := x.ctx.Err(); ce != nil && errors.Is(err, ce) {
			return true
		}
	}
	return false
}

func (g *State) pressed(x *ext) bool {
	return x.intr.Load() != nil || x.limited && (g.limits.steps > 0 && x.stepsUse > g.limits.steps ||
		g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline ||
		g.contextErr(x) != nil)
}

func (g *State) finEnter(x *ext) {
	if x.limited {
		g.settle(x)
	} else if x.sampleFn != nil && !x.finOn {
		if d := x.sampleSlice - g.budget; d > 0 {
			x.sampleLeft -= d
		}
		x.sampleSlice = 0
	}
	x.finOn, x.finUse, x.stepsUse = true, x.stepsUse, x.finUse
	if x.limited {
		g.refill(x)
	} else if x.gc.active {
		g.budget = gcSlice
	} else {
		g.budget = freeBudget
	}
}

func (g *State) finLeave(x *ext) {
	g.settle(x)
	x.finOn, x.finUse, x.stepsUse = false, x.stepsUse, x.finUse
	if x.limited {
		g.refill(x)
	} else if x.sampleFn != nil {
		n := int64(freeBudget)
		if x.gc.active {
			n = gcSlice
		}
		n = min(n, sampleBudget(x.sampleLeft))
		x.sampleSlice, g.budget = n, n
	}
}

func (g *State) settle(x *ext) {
	if x.limited {
		delta := x.slice - g.budget
		x.stepsUse += delta
		x.slice = g.budget
		if x.sampleFn != nil && !x.finOn && delta > 0 {
			x.sampleLeft -= delta
		}
	}
}

func (L *Thread) checkLimits() {
	g := L.g
	x := g.ext()
	spare := x.spare(1)
	if m := x.intr.Load(); m != nil && !spare {
		if g.budget = freeBudget; x.limited {
			g.settle(x)
			g.refill(x)
		}
		x.taken(m)
		L.loopLine()
		L.throw(mkStr(L.where(1) + *m)) // attach caller location, matching PUC-Rio Lua 5.5
	}
	if !x.limited {
		if x.sampleFn != nil && !x.finOn {
			delta := x.sampleSlice - g.budget
			if delta > 0 {
				x.sampleLeft -= delta
			}
		}
		g.budget = freeBudget
		if x.gc.active {
			g.budget = gcSlice
			g.gcAuto(L, x)
		}
		if x.sampleFn != nil && !x.finOn {
			fire := x.sampleLeft <= 0 && !x.inSample
			if x.sampleLeft <= 0 {
				x.sampleLeft = x.sampleEvery
			}
			n := min(g.budget, sampleBudget(x.sampleLeft))
			x.sampleSlice, g.budget = n, n
			if fire {
				L.runSample(x)
			}
		}
		return
	}
	g.settle(x)
	fire := x.sampleFn != nil && !spare && !x.inSample && x.sampleLeft <= 0
	if x.sampleFn != nil && !spare && x.sampleLeft <= 0 {
		x.sampleLeft = x.sampleEvery
	}
	g.refill(x)
	g.gcAuto(L, x)
	if spare {
		return
	}
	if g.limits.steps > 0 && x.stepsUse > g.limits.steps {
		L.loopLine()
		L.throwLimit(mkStr(L.where(0)+"step limit exceeded"), ErrStepLimit)
	}
	if g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline {
		L.loopLine()
		L.throwLimit(g.errorValue(context.DeadlineExceeded), nil)
	}
	if err := g.contextErr(x); err != nil {
		L.loopLine()
		L.throwLimit(g.errorValue(err), nil)
	}
	if g.limits.memory > 0 {
		g.drainHostAlloc(x)
		if g.limits.memory != x.memLim {
			g.syncMemLimit(x)
		}
		if g.allocated > g.memNext {
			L.checkMemory(x)
		}
	}
	if fire {
		L.runSample(x)
	}
}

type growth struct{ next int }

func (r *growth) want(L *Thread, n int) {
	lim := L.g.limits.memory
	if n < 1<<16 || n < r.next && (lim <= 0 || int64(n) <= lim) {
		return
	}
	L.work(0)
	L.checkAlloc(int64(n))
	r.next = 2 * n
}

func (g *State) hurry() {
	if g.budget > 0 {
		if x := g.ext(); x.limited {
			x.slice -= g.budget
		} else if x.sampleFn != nil && x.sampleSlice >= g.budget {
			x.sampleSlice -= g.budget
		}
		g.budget = 0
	}
}

func addSat(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

func (g *State) noteAlloc(n int64) {
	g.allocated += n
	if g.allocated > g.memNext {
		g.hurry()
	}
}

func (g *State) drainHostAlloc(x *ext) {
	if h := x.gc.given; h != nil && h.hostAlloc.Load() != 0 {
		g.allocated += h.hostAlloc.Swap(0)
	}
}

func (g *State) syncMemLimit(x *ext) {
	lim := g.limits.memory
	x.memLim = lim
	if lim <= 0 {
		g.memNext = math.MaxInt64
		return
	}
	g.memNext = addSat(x.lastLiveAt, max(lim-x.lastLive, 0))
}

func (L *Thread) over(n int) bool {
	g := L.g
	g.budget -= int64(n)
	x := g.ext()
	if x.spare(n) {
		return false
	}
	if x.intr.Load() != nil {
		return true
	}
	return x.limited && (g.limits.steps > 0 && x.stepsUse+x.slice-g.budget > g.limits.steps ||
		g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline ||
		g.contextErr(x) != nil)
}

func (L *Thread) work(n int) {
	if !L.over(n) {
		return
	}
	g := L.g
	x := g.ext()
	level := 1
	if L.frames[len(L.frames)-1].cl != nil {
		level = 0
	}
	if m := x.intr.Load(); m != nil {
		x.taken(m)
		L.throw(mkStr(L.where(level) + *m))
	}
	if !x.limited {
		return
	}
	if g.limits.steps > 0 && x.stepsUse+x.slice-g.budget > g.limits.steps {
		L.throwLimit(mkStr(L.where(level)+"step limit exceeded"), ErrStepLimit)
	}
	if g.limits.deadline != 0 && time.Now().UnixNano() >= g.limits.deadline {
		L.throwLimit(g.errorValue(context.DeadlineExceeded), nil)
	}
	if err := g.contextErr(x); err != nil {
		L.throwLimit(g.errorValue(err), nil)
	}
}

func (g *State) charge(n int) {
	if n >= chargeMin {
		g.budget -= int64(n >> 6)
	}
}

func (g *State) chargeVals(n int64) {
	if n >= chargeMin/16 {
		g.budget -= n >> 2
	}
}

func (g *State) chargeSrc(n int) {
	if n >= 64 {
		g.budget -= int64(n >> 2)
	}
}

// bill charges without mutating budget (gc_size.go inspects budget deltas).
func (g *State) bill(n int64) {
	if x := g.ext(); x.limited {
		x.stepsUse += n >> 6
	}
}

const scanPart = 1 << 22

func (L *Thread) parts(n int, f func(lo, hi int) bool) {
	for lo := 0; ; {
		hi := lo + min(n-lo, scanPart)
		if !f(lo, hi) || hi == n {
			return
		}
		L.work(0)
		lo = hi
	}
}

func (g *State) chargeKey(k *Value) {
	if k.isStr() {
		g.charge(len(k.str()))
	}
}

func (g *State) chargeStrs(a, b Value) {
	if a.isStr() {
		g.charge(len(a.str()))
	}
	if b.isStr() {
		g.charge(len(b.str()))
	}
}

const chargeMin = 1 << 14

const workEvery = 1 << 12

// loopLine advances pc so errors raised at loop back-edges report the loop header line.
func (L *Thread) loopLine() {
	if L.g.atLoop {
		L.frames[len(L.frames)-1].pc++
	}
}

const (
	maxAlloc       = math.MaxInt >> 1
	tableBytes     = 80
	userdataBytes  = 40
	closureBytes   = 32
	upvalBytes     = 24
	threadBytes    = 200
	coMemBytes     = 832
	goFuncBytes    = 64
	strObjBytes    = 32
	protoBytes     = 160
	upvalDescBytes = 8
	locVarBytes    = 32
	ptrBytes       = 8
	luaFileBytes   = 64
	gmatchBytes    = 160
)

func (L *Thread) checkAlloc(n int64) {
	if n > maxAlloc {
		L.throw(mkStr("not enough memory"))
	}
	g := L.g
	lim := g.limits.memory
	if lim <= 0 {
		return
	}
	if n > lim {
		L.throw(memLimitErr)
	}
	x := g.ext()
	g.drainHostAlloc(x)
	if lim != x.memLim {
		g.syncMemLimit(x)
	}
	if n > g.memNext-g.allocated {
		live := g.liveSize()
		x.lastLive, x.lastLiveAt = live, g.allocated
		if live+n > lim {
			g.memNext = g.allocated
			L.throw(memLimitErr)
		}
		g.memNext = addSat(g.allocated, max(lim-live, lim/8))
	}
}

func (L *Thread) checkMemory(x *ext) {
	g := L.g
	lim := g.limits.memory
	live := g.liveSize()
	x.lastLive, x.lastLiveAt = live, g.allocated
	if live > lim {
		g.memNext = g.allocated
		L.throw(memLimitErr)
	}
	g.memNext = addSat(g.allocated, max(lim-live, lim/8))
}
