package oboro

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"
)

type rT struct {
	Name string
	N    int
	Sub  *rT
	List []int
	M    map[string]any
	Any  any
	F    func(int) (int, error)
	D    time.Duration
}

func (r *rT) Add(n int) int       { r.N += n; return r.N }
func (r *rT) Fail(s string) error { return errors.New(s) }
func (r *rT) Kids(f func(int) int) []int {
	if f == nil {
		return nil
	}
	return []int{f(1), f(2)}
}

type apiFuzz struct {
	r    *rand.Rand
	g    *State
	vals []Value
	fns  []Function
	cos  []*Coroutine
	tabs []*Table
	deep int
	ops  int
	bad  string
}

func (a *apiFuzz) any() any {
	r := a.r
	switch r.IntN(30) {
	case 0:
		return nil
	case 1:
		return r.IntN(10) - 2
	case 2:
		return math.NaN()
	case 3:
		return []int{1, 2, 3}[:r.IntN(4)]
	case 4:
		return map[string]any{"a": 1, "b": []any{nil, 2}}
	case 5:
		return &rT{Name: "x", List: []int{4}}
	case 6:
		return rT{Name: "y", Sub: &rT{}}
	case 7:
		return errors.New("E")
	case 8:
		return func(x int) int { return x + 1 }
	case 9:
		return func(s string, xs ...any) (int, error) {
			if len(s) > 3 {
				return 0, errors.New("long")
			}
			return len(xs), nil
		}
	case 10:
		return []byte("bytes")
	case 11:
		return math.Inf(1)
	case 12:
		return uint64(math.MaxUint64)
	case 13:
		return time.Duration(r.Int64())
	case 14:
		return map[any]any{1: "x", 2.5: true}
	case 15:
		return int64(math.MinInt64)
	case 16, 17:
		if len(a.fns) > 0 {
			return a.fns[r.IntN(len(a.fns))]
		}
	case 18, 19, 20:
		if len(a.tabs) > 0 {
			return a.tabs[r.IntN(len(a.tabs))]
		}
	case 21, 22, 23, 24:
		if len(a.vals) > 0 {
			return a.vals[r.IntN(len(a.vals))]
		}
	case 25:
		if len(a.cos) > 0 {
			return a.cos[r.IntN(len(a.cos))]
		}
	case 26:
		return func(f func(any) (any, error)) (any, error) {
			if f == nil {
				return nil, nil
			}
			return f(1)
		}
	case 27:
		return func(L *Thread) int { L.Push(L.Arg(1)); return 1 }
	case 28:
		return (*rT)(nil)
	}
	return []string{"a", "b", "name", "", "n", "1", "x.y"}[r.IntN(7)]
}

func (a *apiFuzz) args() []any {
	out := make([]any, a.r.IntN(4))
	for i := range out {
		out[i] = a.any()
	}
	return out
}

func (a *apiFuzz) keep(vs []Value, err error) error {
	for _, v := range vs {
		if len(a.vals) < 60 {
			a.vals = append(a.vals, v)
		} else {
			a.vals[a.r.IntN(60)] = v
		}
		if t, ok := v.Table(); ok && len(a.tabs) < 40 {
			a.tabs = append(a.tabs, t)
		}
	}
	return err
}

var rSrc = []string{
	"return ...",
	"local a,b=... return type(a),b",
	"g1=... return g1",
	"local t={...} t.n=select('#',...) t[t]=t return t",
	"return function(...) return coroutine.yield(...) end",
	"return coroutine.wrap(function(...) while true do coroutine.yield(...) end end)",
	"local f=... return f(1)",
	"local f=... return pcall(f,1,2)",
	"return callback(...)",
	"return pcall(callback,...)",
	"local x=... for i=1,3 do x=coroutine.yield(x) end return x",
	"error((...),0)",
	"error({...})",
	"local u=... return u.name,u.n,u:add(2),u.list,u.sub",
	"local u=... u.name='q' u.n=u.n+1 u.list={1,2} u.any=u u.m={a=1} return u",
	"local u=... return u:kids(function(x) return x*2 end)",
	"local u=... return u:fail('zz')",
	"local s=0 for k,v in pairs(...) do s=s+1 end return s,#(...)",
	"local t=... t[#t+1]=1 t[1]=nil return t",
	"return setmetatable({...},{__gc=function(o) fin=(fin or 0)+1 callback(o) end,__close=function() callback() end,__index=callback})",
	"local c<close> = setmetatable({},{__close=function(_,e) callback(e) end}) return callback(...)",
	"local c<close> = setmetatable({},{__close=function(_,e) coroutine.yield(e) end}) return callback(...)",
	"collectgarbage() return fin",
	"while true do end",
	"local function f(n) return f(n+1)+1 end return f(1)",
	"return string.rep('x',1e9):rep(1e9)",
	"table.sort({3,1,2},callback)",
	"return ('abc'):gsub('.',callback)",
	"return require('nope')",
	"x = = 1",
	"return debug.traceback('m'),debug.getinfo(1,'nSlutfL')",
	"weak=setmetatable(weak or {},{__mode='kv'}) weak[#weak+1]={} weak[{}]=... return weak",
}

func (a *apiFuzz) step() (name string, err error) {
	defer func() {
		if err != nil && strings.Contains(err.Error(), "internal error") && !strings.Contains(err.Error(), "USERPANIC") {
			a.bad = name + ": " + err.Error()
			if e, ok := err.(*Error); ok {
				a.bad += "\n" + trimStack(e.Traceback)
			}
		}
	}()
	r, g := a.r, a.g
	a.ops++
	op := r.IntN(34)
	name = fmt.Sprint(op)
	switch op {
	case 0, 1, 2, 3, 4, 5:
		s := rSrc[r.IntN(len(rSrc))]
		name = s
		vs, e := g.DoString(s, a.args()...)
		return s, a.keep(vs, e)
	case 6, 7:
		f, e := g.Load(rSrc[r.IntN(len(rSrc))], "=r")
		if e == nil && len(a.fns) < 40 {
			a.fns = append(a.fns, f)
		}
		return name, e
	case 8, 9, 10:
		return "Call", a.keep(g.Call(a.any(), a.args()...))
	case 11:
		if len(a.fns) > 0 {
			return "FnCall", a.keep(a.fns[r.IntN(len(a.fns))].Call(a.args()...))
		}
	case 12, 13:
		c, e := g.NewCoroutine(a.any())
		if e == nil {
			a.cos = append(a.cos, c)
			if len(a.cos) > 20 {
				a.cos = a.cos[1:]
			}
		}
		return "NewCo", e
	case 14, 15, 16, 17:
		if len(a.cos) > 0 {
			return "Resume", a.keep(a.cos[r.IntN(len(a.cos))].Resume(a.args()...))
		}
	case 18:
		if len(a.cos) > 0 {
			ctx, c := context.WithTimeout(context.Background(), time.Duration(r.IntN(200))*time.Microsecond)
			defer c()
			return "ResumeCtx", a.keep(a.cos[r.IntN(len(a.cos))].ResumeContext(ctx, a.args()...))
		}
	case 19:
		return "Set", g.Set([]string{"g1", "g2", "x"}[r.IntN(3)], a.any())
	case 20:
		return "SetRef", g.SetRef("ref", a.any())
	case 21:
		v := a.any()
		x, e := g.ToValue(v)
		if e == nil {
			_ = x.String()
			a.keep([]Value{x}, nil)
		}
		return "ToValue", e
	case 22, 23:
		var v Value
		if len(a.vals) > 0 {
			v = a.vals[r.IntN(len(a.vals))]
		}
		var (
			e  error
			s  rT
			m  map[any]any
			m2 map[string]rT
			f  func(any) (any, error)
			p  *rT
			i  int8
			l  []any
			x  any
			ff func(...any) ([]any, *Table, error)
		)
		switch r.IntN(10) {
		case 0:
			e = g.Convert(v, &s)
		case 1:
			e = g.Convert(v, &m)
		case 2:
			e = g.Convert(v, &m2)
		case 3:
			if e = g.Convert(v, &f); e == nil && f != nil {
				_, e = f(a.any())
			}
		case 4:
			e = g.Convert(v, &p)
		case 5:
			e = g.Convert(v, &i)
		case 6:
			e = g.Convert(v, &l)
		case 7:
			e = g.Convert(v, &x)
		case 8:
			e = g.ConvertStrict(v, &s)
		case 9:
			if e = g.Convert(v, &ff); e == nil && ff != nil {
				_, _, e = ff(1, "a")
			}
		}
		return "Convert", e
	case 24, 25:
		if len(a.tabs) > 0 {
			t := a.tabs[r.IntN(len(a.tabs))]
			switch r.IntN(7) {
			case 0:
				return "TSet", t.Set(a.any(), a.any())
			case 1:
				return "TApp", t.Append(a.any())
			case 2:
				t.Get(a.any())
				return "TGet", nil
			case 3:
				n := 0
				for k, v := range t.All() {
					_, _ = k, v
					if n++; n > 100 {
						break
					}
					if r.IntN(4) == 0 {
						t.Set(k, nil)
					}
				}
				return "TAll", nil
			case 4:
				return "SetIn", g.SetIn(t, a.any(), a.any())
			case 5:
				g.SetMetatable(t, a.tabs[r.IntN(len(a.tabs))])
				return "TMeta", nil
			case 6:
				g.SetMetatable(t, nil)
				return "TMeta0", nil
			}
		}
	case 26:
		return "Scope", g.Scope(func(s *Scope) error {
			if e := s.Set("sc", &rT{Name: "s"}); e != nil {
				return e
			}
			s.Set("sf", func(x any) any { return x })
			vs, e := g.DoString("sc.n=3 old=sc return sf(sc.name),sc.list")
			return a.keep(vs, e)
		})
	case 27:
		g.Interrupt("INT")
		return "Interrupt", nil
	case 28:
		n := r.IntN(3)
		g.SetHook(HookEvent(1<<r.IntN(4)), 1+r.IntN(20), func(HookInfo) error {
			if a.deep < 2 && a.r.IntN(50) == 0 {
				a.deep++
				defer func() { a.deep-- }()
				a.step()
			}
			if n == 1 && a.r.IntN(200) == 0 {
				return errors.New("hook")
			}
			return nil
		})
		return "SetHook", nil
	case 29, 30:
		g.RemoveHook()
		return "RemoveHook", nil
	case 31:
		_, e := Eval[rT](g, "g1")
		return "Eval", e
	case 32:
		_, e := Get[any](g, "g1.a")
		return "Get", e
	case 33:
		if n := g.UsedMemory(); n <= 0 {
			return "Used", fmt.Errorf("internal error: used %d", n)
		}
	}
	return name, nil
}

func (a *apiFuzz) callback(L *Thread) int {
	if a.deep < 4 && a.r.IntN(3) > 0 {
		a.deep++
		defer func() { a.deep-- }()
		for range a.r.IntN(3) {
			a.step()
		}
	}
	switch a.r.IntN(12) {
	case 0:
		L.Errorf("cb %d", 1)
	case 1:
		panic("USERPANIC")
	case 2:
		panic(errors.New("USERPANIC2"))
	case 3:
		return 0
	}
	n := L.NumArgs()
	for i := 1; i <= n; i++ {
		L.Push(L.Arg(i))
	}
	L.Push(a.any())
	return n + 1
}

func apiRound(seed uint64, steps int) (ops int, fail string) {
	a := &apiFuzz{r: rand.New(rand.NewPCG(seed, 7))}
	opts := []Option{WithStepLimit(5000), WithMemoryLimit(8 << 20), WithNoOut()}
	if seed%5 == 0 {
		opts = opts[2:]
		opts = append(opts, WithTimeout(3*time.Millisecond))
	}
	a.g = New(opts...)
	a.g.Set("callback", GoFn(a.callback))
	last := ""
	defer func() {
		ops = a.ops
		if r := recover(); r != nil {
			fail = fmt.Sprintf("seed %d after %q: PANIC %v\n%s", seed, last, r, stackOf())
		}
	}()
	for i := range steps {
		var err error
		a.deep = 0
		last, err = a.step()
		if err != nil {
			s := err.Error()
			if strings.Contains(s, "internal error") && !strings.Contains(s, "USERPANIC") {
				e, _ := err.(*Error)
				tb := ""
				if e != nil {
					tb = trimStack(e.Traceback)
				}
				return a.ops, fmt.Sprintf("seed %d step %d %q: %s\n%.3000s", seed, i, last, s, tb)
			}
		}
		if a.bad != "" {
			return a.ops, fmt.Sprintf("seed %d nested %s", seed, a.bad)
		}
		if err := idle(a.g); err != nil {
			return a.ops, fmt.Sprintf("seed %d step %d %q: %v", seed, i, last, err)
		}
	}
	last = "Close"
	a.g.Close()
	last = "after Close"
	a.step()
	a.g.Close()
	return
}

func TestRandomAPI(t *testing.T) {
	base := envInt("SEED", 0)
	end := time.Now().Add(time.Duration(envInt("SEC", 1)) * time.Second)
	var mu sync.Mutex
	rounds, ops, bad := 0, 0, 0
	var wg sync.WaitGroup
	next := uint64(base)
	for range envInt("PAR", 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(end) {
				mu.Lock()
				seed := next
				next++
				if bad >= 6 {
					mu.Unlock()
					return
				}
				mu.Unlock()
				n, f := apiRound(seed, 60)
				mu.Lock()
				rounds++
				ops += n
				if f != "" {
					bad++
					t.Error(f)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	t.Log("rounds", rounds, "ops", ops, "next", next)
}

func stackOf() string { return trimStack(string(debug.Stack())) }

func trimStack(s string) string {
	var out []string
	ls := strings.Split(s, "\n")
	for i := range ls {
		if i > 0 && strings.HasPrefix(ls[i], "\t") && strings.Contains(ls[i], "/oboro/") && !strings.Contains(ls[i], "zrand_test") {
			f := ls[i-1]
			out = append(out, f[:min(len(f), 60)]+"  "+ls[i][strings.LastIndex(ls[i], "/"):])
		}
	}
	return strings.Join(out[:min(len(out), 14)], "\n")
}

func WithNoOut() Option { return WithStdout(io.Discard) }
