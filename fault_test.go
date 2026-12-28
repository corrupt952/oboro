package oboro

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

const faultSrc = `
local out = {}
local function p(...) local t = table.pack(...) for i=1,t.n do t[i]=tostring(t[i]) end out[#out+1]=table.concat(t,",") end
keep = keep or {}
local mt = {}
mt.__index=function(t,k) return k.."!" end
mt.__newindex=function(t,k,v) rawset(t,k,v*2) end
mt.__add=function(a,b) local s=0 for i=1,2 do s=s+i end return s end
mt.__concat=function(a,b) return "cc" end
mt.__lt=function(a,b) return true end
mt.__le=function(a,b) return false end
mt.__eq=function(a,b) return true end
mt.__len=function() return 7 end
mt.__call=function(self,...) return select('#',...),... end
mt.__unm=function() return -1 end
mt.__tostring=function() return "obj" end
mt.__pairs=function(t) return function(_,k) if not k then return 1,2 end end,t,nil end
mt.__close=function(o,e) local x={} x[1]=e closed=(closed or 0)+1 end
mt.__gc=function() gced=(gced or 0)+1 end
local a,b=setmetatable({},mt),setmetatable({},mt)
p(a.foo,a+b,a..b,"x"..a,a<b,a<=b,a==b,#a,a(1,nil,3),-a,tostring(a))
a.z=4 p(rawget(a,"z"))
for k,v in pairs(a) do p(k,v) end
do local c <close> = a local d <close> = b p("in") end
p(pcall(function() local c <close> = a error(setmetatable({},{__tostring=function() return "EO" end})) end))
p(pcall(function() local c <close> = a error("x",0) end))
p(xpcall(function() local z=nil; return z.x end,function(m) return "H"..#m end))
local co=coroutine.wrap(function(...) local c <close> = a
  local n=select('#',...)
  for i=1,3 do n=n+coroutine.yield(i,n) end
  pcall(function() coroutine.yield("inp") error("q") end)
  for _,x in ipairs{3,2,1} do coroutine.yield(x) end return "end" end)
p(co(1,2)) for i=1,3 do p(co(i)) end for i=1,4 do p(co()) end
local c2=coroutine.create(function() local c <close> = a coroutine.yield(1) end)
coroutine.resume(c2) p(coroutine.close(c2)) p(coroutine.status(c2))
local c3=coroutine.create(function() while true do coroutine.yield(pcall(coroutine.yield,1)) end end)
keep[#keep+1]=c3 if #keep>20 then keep={} end
for i=1,4 do p(coroutine.resume(c3,i)) end
local nest=coroutine.wrap(function() for i=1,2 do local w=coroutine.wrap(function() coroutine.yield(i) return i*2 end) coroutine.yield(w()) coroutine.yield(w()) end end)
for i=1,4 do p(nest()) end
local t={} for i=1,30 do t[i]=(i*17)%31 end
table.sort(t,function(x,y) return x>y end) p(table.concat(t," "))
p(pcall(table.sort,t,function(x,y) if x==5 then error("s") end return x<y end))
p((("hello world"):gsub("o",function(s) return s..s end)))
p((("hello world"):gsub("%w+",setmetatable({},{__index=function(_,k) return #k end}))))
p(string.format("%s|%5d|%q|%-5s|",a,3,"q\n","z"))
local parts={"return ","1","+2",nil} local pi=0
p(load(function() pi=pi+1 return parts[pi] end)())
p(load("return ...","c","t",{})(9))
local s=0 for i=1,50 do s=s+i%7 if i%3==0 then goto cont end s=s~i ::cont:: end p(s)
local f=0.5 for i=10,1,-1 do f=f*1.5+i end p(f)
local ar={} for i=1,40 do ar[i]=i*i end local q=0 for i=1,#ar do q=q+ar[i] end p(q)
local function fib(n) if n<2 then return n end return fib(n-1)+fib(n-2) end p(fib(8))
local function va(...) local n=select('#',...) if n>5 then return ... end return va(n,...) end p(va(1,2))
local up=0 local fs={} for i=1,3 do fs[i]=function() up=up+i return up end end p(fs[1](),fs[2](),fs[3]())
if hostcb then p(hostcb(function(x) return x+1 end)) p(pcall(hostcb,function() error("cb",0) end)) p(hostco()) end
p(utf8.char(228,8364),#("x"):rep(100,","))
table.move(ar,1,5,3) p(table.unpack(ar,1,6)) table.insert(ar,1,0) p(table.remove(ar))
setmetatable({},mt) collectgarbage()
p(next({}),type(next),math.max(1,2.5))
return table.concat(out,"\n")
`

func faultState(opts ...Option) *State {
	g := New(append([]Option{WithLibs(LibAll)}, opts...)...)
	g.Set("hostcb", func(f Function) (int, error) {
		r, err := f.Call(41)
		if err != nil {
			return 0, err
		}
		return As[int](r[0])
	})
	g.Set("hostco", func(g *State) (int, error) {
		f, err := g.Load("local a=... for i=1,3 do a=a+coroutine.yield(a) end return a", "=co")
		if err != nil {
			return 0, err
		}
		c, err := g.NewCoroutine(f)
		if err != nil {
			return 0, err
		}
		n := 0
		for !c.Done() {
			r, err := c.Resume(1)
			if err != nil {
				return 0, err
			}
			x, _ := r[0].Int()
			n += int(x)
		}
		return n, nil
	})
	return g
}

func idle(g *State) error {
	L := g.main
	switch {
	case g.cur != L:
		return errors.New("cur != main")
	case len(L.frames) != 1:
		return fmt.Errorf("frames %d", len(L.frames))
	case L.frames[0].top != 1:
		return fmt.Errorf("top %d", L.frames[0].top)
	case L.nGo != 0 || L.nC != 0:
		return fmt.Errorf("nGo %d nC %d", L.nGo, L.nC)
	case L.status != tsRunning:
		return fmt.Errorf("status %d", L.status)
	case len(L.tbc) != 0:
		return fmt.Errorf("tbc %d", len(L.tbc))
	case L.openUps != nil:
		return errors.New("openUps")
	case L.bare, L.leaving, L.inline != 0, L.trace && L.hs == nil:
		return fmt.Errorf("bare %v leaving %v inline %d trace %v", L.bare, L.leaving, L.inline, L.trace)
	case L.frames[0].tail:
		return errors.New("tail (handler) left")
	case g.ext().depth != 0:
		return fmt.Errorf("depth %d", g.ext().depth)
	}
	return nil
}

func envInt(k string, d int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return d
}

func after(g *State, want string) error {
	if err := idle(g); err != nil {
		return err
	}
	l, m, x := g.limits, g.ext().ctx, g.ext().timeout
	g.limits, g.ext().ctx, g.ext().timeout = limits{}, nil, 0
	g.ext().intr.Store(nil)
	defer func() { g.limits, g.ext().ctx, g.ext().timeout = l, m, x }()
	_, err := g.DoString(`for _,c in ipairs(keep or {}) do for i=1,3 do local ok,e=coroutine.resume(c,i) if not ok and coroutine.status(c)~="dead" then error("resume "..tostring(e)) end end end keep={}`)
	if err != nil {
		return fmt.Errorf("keep: %w", err)
	}
	r, err := g.DoString(faultSrc)
	if err != nil {
		return fmt.Errorf("rerun: %w", err)
	}
	if s := r[0].String(); s != want {
		return fmt.Errorf("rerun differs: %s", firstDiff(s, want))
	}
	return idle(g)
}

func firstDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := range x {
		if i >= len(y) || x[i] != y[i] {
			return fmt.Sprintf("line %d: %q / %q", i+1, x[i], y[min(i, len(y)-1)])
		}
	}
	return "short"
}

func faultWant(t *testing.T) string {
	g := faultState()
	defer g.Close()
	r, err := g.DoString(faultSrc)
	if err != nil {
		t.Fatal(err)
	}
	return r[0].String()
}

func guard(t *testing.T, what string, f func() error) (bad bool) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: PANIC %v\n%s", what, r, debug.Stack())
			bad = true
		}
	}()
	if err := f(); err != nil {
		t.Errorf("%s: %v", what, err)
		return true
	}
	return false
}

func shard() (int, int) { return envInt("SHARD", 0), envInt("SHARDS", 25) }

func TestFaultSteps(t *testing.T) {
	want := faultWant(t)
	s, k := shard()
	bad := 0
	g := faultState()
	n := 1 + s
	for ; bad < 5; n += k {
		var err error
		if guard(t, fmt.Sprint("steps ", n), func() error {
			g.limits = limits{steps: int64(n)}
			_, err = g.DoString(faultSrc)
			if err != nil && !errors.Is(err, ErrStepLimit) {
				return fmt.Errorf("other error %w", err)
			}
			return after(g, want)
		}) {
			bad++
			g = faultState()
			continue
		}
		if err == nil {
			break
		}
	}
	t.Log("points", (n-1-s)/k, "last", n)
}

func TestFaultInterrupt(t *testing.T) {
	want := faultWant(t)
	s, k := shard()
	bad, n := 0, 1+s
	g := faultState()
	fired := 0
	for ; bad < 5 && n < 1000; n += k {
		hit := false
		if guard(t, fmt.Sprint("intr ", n), func() error {
			g.limits = limits{}
			g.Set("armit", GoFn(func(L *Thread) int { L.g.budget = int64(n); L.g.Interrupt("INTR"); return 0 }))
			_, err := g.DoString("armit() " + faultSrc)
			hit = g.ext().intr.Load() == nil
			if err != nil && !strings.Contains(err.Error(), "INTR") {
				if !strings.Contains(err.Error(), "attempt") && !strings.Contains(err.Error(), "dead") && !strings.Contains(err.Error(), "bad arg") {
					return fmt.Errorf("other: %w", err)
				}
			}
			return after(g, want)
		}) {
			bad++
			g = faultState()
			continue
		}
		if !hit {
			break
		}
		fired++
	}
	t.Log("points", fired, "last", n)
}

func TestFaultMemory(t *testing.T) {
	want := faultWant(t)
	s, k := shard()
	bad, runs, hits := 0, 0, 0
	g := faultState()
	base := g.UsedMemory()
	for i := s; bad < 5 && i < envInt("MEMN", 100); i += k {
		runs++
		if guard(t, fmt.Sprint("mem ", i), func() error {
			lim := base + int64(i)*97
			g.limits = limits{memory: lim}
			x := g.ext()
			x.memNext, x.heapRoom, x.heapLow = lim, 0, 0
			g.budget = 0
			_, err := g.DoString(`local s="" for i=1,60 do s=s..("x"):rep(i) end ` + faultSrc)
			if err != nil {
				hits++
				if !errors.Is(err, ErrMemoryLimit) && !strings.Contains(err.Error(), "not enough memory") {
					return fmt.Errorf("other: %w", err)
				}
			}
			return after(g, want)
		}) {
			bad++
			g = faultState()
		}
	}
	t.Log("runs", runs, "hits", hits)
}

func TestFaultCancel(t *testing.T) {
	want := faultWant(t)
	g := faultState()
	hits, bad := 0, 0
	N := envInt("CANN", 20)
	for i := 0; i < N && bad < 5; i++ {
		if guard(t, fmt.Sprint("cancel ", i), func() error {
			ctx, cancel := context.WithCancel(context.Background())
			tm := time.AfterFunc(time.Duration(i)*5*time.Microsecond, cancel)
			defer tm.Stop()
			defer cancel()
			_, err := g.CallContext(ctx, func(g *State) error { _, err := g.DoString(faultSrc); return err })
			if err != nil {
				hits++
				if !errors.Is(err, context.Canceled) {
					return fmt.Errorf("other: %w", err)
				}
			}
			return after(g, want)
		}) {
			bad++
			g = faultState()
		}
	}
	t.Log("runs", N, "hits", hits)
}

var errHook = errors.New("HK")

func TestFaultHook(t *testing.T) {
	want := faultWant(t)
	s, k := shard()
	bad, pts, hits := 0, 0, 0
	step := envInt("HSTEP", 1)
	g := faultState()
	for n := 1 + s; bad < 5; n += k * step {
		cnt := 0
		var err error
		if guard(t, fmt.Sprint("hook ", n), func() error {
			g.limits = limits{}
			g.SetHook(HookEvent(255), 1, func(HookInfo) error {
				if cnt++; cnt == n {
					return errHook
				}
				return nil
			})
			_, err = g.DoString(faultSrc)
			g.RemoveHook()
			if err != nil {
				hits++
				if !errors.Is(err, errHook) && !strings.Contains(err.Error(), "HK") && !strings.Contains(err.Error(), "attempt") && !strings.Contains(err.Error(), "dead") {
					return fmt.Errorf("other: %w", err)
				}
			}
			return after(g, want)
		}) {
			bad++
			g = faultState()
			continue
		}
		if cnt < n {
			break
		}
		pts++
	}
	t.Log("points", pts, "err", hits)
}

func TestFaultGrow(t *testing.T) {
	want := faultWant(t)
	s, k := shard()
	bad, pts := 0, 0
	for n := s; bad < 5 && n < envInt("PADN", 400); n += k {
		pts++
		if guard(t, fmt.Sprint("pad ", n), func() error {
			g := faultState()
			defer g.Close()
			f, err := g.Load(faultSrc, faultSrc)
			if err != nil {
				return err
			}
			g.Set("body", f)
			r, err := g.DoString(`local n,co=...
			local function pad(...) local r=body() return r,select('#',...) end
			local function deep(d) if d==0 then return pad(table.unpack({},1,n)) end local r,m=deep(d-1) return r,m end
			if co then return coroutine.wrap(function() return deep(n%11) end)() end
			return deep(n%7)`, n, n%2 == 1)
			if err != nil {
				return err
			}
			if r[0].String() != want {
				return errors.New(firstDiff(r[0].String(), want))
			}
			return idle(g)
		}) {
			bad++
		}
	}
	t.Log("points", pts)
}

func TestFaultMoveStack(t *testing.T) {
	want := faultWant(t)
	g := faultState()
	n := 0
	g.SetHook(HookEvent(255), 1, func(HookInfo) error {
		n++
		for L := g.cur; L != nil; L = L.parent {
			old := L.stack
			L.moveStack(len(L.stack), len(L.stack))
			for i := range old {
				old[i] = mkInt(0xdead)
			}
			fr := append(make([]frame, 0, cap(L.frames)), L.frames...)
			clear(L.frames)
			L.frames = fr
			L.setBounds()
		}
		return nil
	})
	r, err := g.DoString(faultSrc)
	g.RemoveHook()
	if err != nil {
		t.Fatal(err)
	}
	if r[0].String() != want {
		t.Error(firstDiff(r[0].String(), want))
	}
	t.Log("moves", n)
}

func TestFaultMoveInCalls(t *testing.T) {
	g := faultState()
	moves := 0
	mv := func(L *Thread) int {
		moves++
		for c := g.cur; c != nil; c = c.parent {
			old := c.stack
			c.moveStack(len(old)+moves%3*8, len(old))
			for i := range old {
				old[i] = mkInt(0xdead)
			}
		}
		return 0
	}
	g.Set("mv", GoFn(mv))
	r, err := g.DoString(withCalls("mv()"))
	if err != nil {
		t.Fatal(err)
	}
	want := faultWant(t)
	if r[0].String() != want {
		t.Error(firstDiff(r[0].String(), want))
	}
	t.Log("moves", moves)
}

func TestFaultGo(t *testing.T) {
	want := faultWant(t)
	pts := 0
	for _, mode := range []string{"err", "panic"} {
		s, k := shard()
		for n := 1 + s; ; n += k {
			cnt := 0
			ok := !guard(t, fmt.Sprint(mode, n), func() error {
				g := faultState()
				defer g.Close()
				caught := false
				g.Set("mv", func(L *Thread) error {
					if cnt++; cnt == n {
						caught = L.fin || L.nGo > 1
						if mode == "panic" {
							panic("GP")
						}
						return errors.New("GE")
					}
					return nil
				})
				_, err := g.DoString(withCalls("mv()"))
				if mode == "panic" && cnt >= n && !caught && (err == nil || !strings.Contains(err.Error(), "GP")) {
					return fmt.Errorf("panic lost: %v", err)
				}
				g.Set("mv", func() {})
				return after(g, want)
			})
			if cnt < n || !ok && n > 2000 {
				break
			}
			pts++
		}
	}
	t.Log("points", pts)
}

var funcHead = regexp.MustCompile(`\bfunction( [\w.]+)?\([^()]*\)`)

func withCalls(call string) string { return funcHead.ReplaceAllString(faultSrc, "$0 "+call+" ") }

var longOps = []string{
	`return #string.find(("a"):rep(28), ("a*"):rep(12) .. "b")`,
	`return (big:gsub("(.-)b", "%1"))`,
	`return big:gsub(".", function(c) n = (n or 0) + 1 end)`,
	`return big:gsub("a", {a = "zz"})`,
	`return big:find("b", 1, true)`,
	`return big:match(".-b")`,
	`for w in big:gmatch("a") do end`,
	`return big:gmatch("a-b")()`,
	`return big:rep(20)`,
	`return big:reverse():upper():lower()`,
	`return big:byte(1, -1)`,
	`return ("%q"):format(big)`,
	`return ("%s"):format(big) .. big`,
	`return string.pack("s4", big):len(), string.unpack("z", big .. "\0")`,
	`return utf8.len(big), utf8.offset(big, #big), utf8.codepoint(big, 1, -1)`,
	`for _ in utf8.codes(big) do end`,
	`local t = table.move(arr, 1, #arr, 1, {}) table.sort(t, function(a, b) return a > b end)`,
	`local t = table.move(arr, 1, #arr, 1, {}) table.sort(t)`,
	`return table.concat(arr, ",")`,
	`return table.unpack(arr)`,
	`for i = 1, 300 do table.insert(arr, 1, 0) end for i = 1, 300 do table.remove(arr, 1) end`,
	`return table.concat(setmetatable({}, {__len = function() return 1 << 40 end, __index = function() return "" end}))`,
	`return table.move(setmetatable({}, {__index = function() return 1 end}), 1, 1 << 40, 1, setmetatable({}, {__newindex = function() end}))`,
	`table.sort(setmetatable({}, {__len = function() return 1 << 30 end, __index = function() return 1 end, __newindex = function() end}))`,
	`return table.remove(setmetatable({}, {__len = function() return 1 << 40 end, __index = function() return 1 end, __newindex = function() end}), 1)`,
	`return table.insert(setmetatable({}, {__len = function() return 1 << 40 end, __newindex = function() end}), 1, 1)`,
	`return table.move({}, 1, 1 << 40, 2)`,
	`return load(function() return "local x = 1 " end)`,
	`return load("return " .. ("("):rep(150) .. "1" .. (")"):rep(150) .. ("+1"):rep(1e6))`,
	`return tostring(tonumber(("9"):rep(1e6))), tonumber(("1"):rep(1e6), 2), tonumber("0x" .. ("f"):rep(1e6))`,
	`return select("#", select(-1, table.unpack(arr, 1, #arr)))`,
	`local s = "" for i = 1, 1e9 do s = s .. "xxxxxxxxxxxxxxxx" end`,
	`return next(setmetatable(arr, {__pairs = function() return function(_, k) return (k or 0) + 1 end end})), (function() for _ in pairs(arr) do end end)()`,
	`return string.format(("%d"):rep(#arr), table.unpack(arr, 1, #arr))`,
	`return big == big .. "", big < big .. "x", #(big .. big)`,
	`local t = {} for i = 1, 1e6 do t[big:sub(i, i + 60)] = i end`,
	`return #string.dump(load(("local x = 'abc' "):rep(150) .. ("x = x "):rep(2e5)))`,
}

func longState(t *testing.T, opts ...Option) *State {
	g := New(append([]Option{WithLibs(LibSafe)}, opts...)...)
	bigDef, arrDef := 1<<20, 200000
	if testing.Short() {
		bigDef, arrDef = 1<<17, 20000
	}
	if _, err := g.DoString(fmt.Sprintf(`big = ("a"):rep(%d) arr = {} for i = 1, %d do arr[i] = i * 7919 %% 100003 end`, envInt("BIG", bigDef), envInt("ARR", arrDef))); err != nil {
		t.Fatal(err)
	}
	return g
}

func alive(g *State) error {
	if err := idle(g); err != nil {
		return err
	}
	g.limits, g.ext().ctx, g.ext().timeout = limits{}, nil, 0
	g.ext().intr.Store(nil)
	r, err := g.DoString(`local t = {3, 1, 2} table.sort(t) return table.concat(t), (("abc"):gsub("%w", "%0%0")), select(2, pcall(error, "e"))`)
	if err != nil {
		return err
	}
	if s := joinVals(r); s != "123 aabbcc e" {
		return errors.New(s)
	}
	return nil
}

func TestLongOpsStop(t *testing.T) {
	slack := 1500 * time.Millisecond
	show := envInt("SHOW", 0) != 0
	s, k := shard()
	if k == 25 {
		s, k = 0, 1
	}
	for i := s; i < len(longOps); i += k {
		src := longOps[i]
		for _, how := range []string{"steps", "timeout", "interrupt", "cancel"} {
			g := longState(t)
			guard(t, how+": "+src, func() error {
				start := time.Now()
				var err error
				want := func(err error) bool { return true }
				switch how {
				case "steps":
					g.limits.steps = 20000
					_, err = g.DoString(src)
					want = func(err error) bool { return errors.Is(err, ErrStepLimit) }
				case "timeout":
					g.ext().timeout = 5 * time.Millisecond
					_, err = g.DoString(src)
					want = func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }
				case "interrupt":
					sent := make(chan bool, 1)
					tm := time.AfterFunc(5*time.Millisecond, func() { g.Interrupt("INT"); sent <- true })
					_, err = g.DoString(src)
					if !tm.Stop() {
						<-sent
						if err == nil || !strings.Contains(err.Error(), "INT") {
							g.ext().intr.Store(nil)
						}
					}
					want = func(err error) bool { return strings.Contains(err.Error(), "INT") }
				case "cancel":
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
					_, err = g.CallContext(ctx, "load", src)
					if err == nil {
						_, err = g.CallContext(ctx, func(g *State) error { _, err := g.DoString(src); return err })
					}
					cancel()
					want = func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }
				}
				d := time.Since(start)
				if show {
					t.Logf("%8.1fms %-9s %.70s -> %.60v", float64(d)/1e6, how, src, err)
				}
				if d > slack {
					return fmt.Errorf("took %v (%.80v)", d, err)
				}
				if err != nil && !want(err) && !strings.Contains(err.Error(), "too large") && !strings.Contains(err.Error(), "unpack") && !strings.Contains(err.Error(), "stack overflow") && !strings.Contains(err.Error(), "string slice too long") {
					return fmt.Errorf("other: %.200v", err)
				}
				return alive(g)
			})
		}
	}
}
