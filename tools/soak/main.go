package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/corrupt952/oboro"
)

var (
	dur      = flag.Duration("dur", time.Minute, "run duration")
	workers  = flag.Int("workers", 4, "number of concurrent workers")
	every    = flag.Duration("every", 30*time.Second, "metrics reporting interval")
	seed     = flag.Uint64("seed", 1, "random seed")
	heapPath = flag.String("heap", "", "path to write heap profile on each report")
	csvPath  = flag.String("csv", "", "path to write CSV metrics (stdout if empty)")
	renew    = flag.Int("renew", 0, "recreate persistent State every N rounds (0 keeps one State)")
)

type counters struct{ rounds, states, errs, stops, made, gone atomic.Int64 }

var (
	total counters
	lateM sync.Mutex
	late  []float64
)

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "corrupted: "+format+"\n%s", append(a, debug.Stack())...)
	os.Exit(1)
}

func must(err error) {
	if err != nil {
		fail("unexpected error: %v", err)
	}
}

func check(ok bool, format string, a ...any) {
	if !ok {
		fail(format, a...)
	}
}

type Item struct {
	ID    int
	Name  string
	Tags  []string
	Score map[string]float64
	Next  *Item
}

func (it *Item) Double() int { return it.ID * 2 }

type Plain struct {
	ID    int
	Name  string
	Tags  []string
	Score map[string]float64
}

const plugin = `
local weak, live = setmetatable({}, {__mode = "k"}), setmetatable({}, {__mode = "v"})
local function object(id)
	local o = setmetatable({id = id}, {__gc = function(o) gone(o.id) end, __tostring = function(o) return "obj" .. o.id end})
	made(id)
	o.self = o
	weak[o] = {o, id = id}
	live[id % 64] = o
	return o
end
function new_object(id) return object(id) end
function churn(n, seed)
	local t, x = {}, seed
	for i = 1, n do
		x = (x * 1103515245 + 12345) % 2147483648
		t[i] = {key = x, name = ("k%d"):format(x), get = function() return x end}
	end
	table.sort(t, function(a, b) return a.key < b.key end)
	local sum = 0
	for i = 1, n do
		assert(i == 1 or t[i - 1].key <= t[i].key)
		assert(t[i].name == "k" .. t[i].key)
		sum = (sum * 31 + t[i].key) % 1000000007
	end
	return sum
end
function items(list)
	local out = {}
	for i, it in ipairs(list) do
		out[i] = {id = it.id + 1, name = it.name:upper(), tags = {#it.tags, table.unpack(it.tags)}, score = {n = it.score.n * 2}}
	end
	return out
end
function shape(list)
	local keep = {}
	for i, it in ipairs(list) do
		local n, name = it.id, it.name
		local t = it
		if i % 5 == 1 then t.extra = n * 3
		elseif i % 5 == 2 then t.name = nil t.name = name
		elseif i % 5 == 3 then for k in pairs(t) do t[k] = nil end t.id, t.name = n, name
		elseif i % 5 == 4 then t = setmetatable(t, {__index = {extra = n * 3}, __mode = "k"}) t[t] = i
		else for j = 1, 40 do t[j] = n + j end end
		keep[i] = {t, n, name}
	end
	local sum = 0
	for i, e in ipairs(keep) do
		local t, seen = e[1], 0
		assert(t.id == e[2] and t.name == e[3])
		assert((i % 5 == 1 or i % 5 == 4) == (t.extra == e[2] * 3))
		for k, v in pairs(t) do assert(rawget(t, k) == v) seen = seen + 1 end
		if i % 5 == 3 then assert(seen == 2 and t.tags == nil) end
		if i % 5 == 0 then assert(#t == 40 and t[40] == e[2] + 40) end
		sum = sum + t.id
	end
	return sum, list
end
function edit(r)
	for i = 1, #r do r[i].id = r[i].id + 1 r[i].score.n = r[i].id end
	table.insert(r, {id = -1, name = "new"})
	table.remove(r, 1)
	return #r
end
function gen(n) return function() for i = 1, n do coroutine.yield(i, tostring(i)) end return "end" end end
function nest(n)
	local log = {}
	local function f(i)
		local c <close> = setmetatable({}, {__close = function(_, e) log[#log + 1] = i end})
		if i == n then error({code = n}) end
		local co = coroutine.create(f)
		local ok, e = coroutine.resume(co, i + 1)
		coroutine.close(co)
		error(e, 0)
	end
	local ok, e = pcall(f, 1)
	assert(not ok and e.code == n and #log == n and log[1] == n and log[n] == 1)
	return #log
end
function text(s)
	local n = 0
	local r = s:gsub("%a+", function(w) n = n + 1 return w:reverse() end)
	for w in r:gmatch("%a+") do n = n - 1 end
	assert(n == 0 and #r == #s)
	return r, (s:find("needle", 1, true))
end
function files(n)
	for i = 1, n do
		local f = assert(io.tmpfile())
		f:write("line ", i, "\n") f:seek("set")
		assert(f:read("l") == "line " .. i)
		if i % 2 == 0 then f:close() end
	end
end
function spin() while true do end end
function eat() local t = {} for i = 1, math.huge do t[i] = ("x"):rep(1000) .. i end end
function boom(how) if how == 1 then error("e1") elseif how == 2 then error({how = 2}) elseif how == 3 then go_error() elseif how == 4 then go_panic() else local x = nil; return x.y end end
function leftovers() local n = 0 for k, v in pairs(weak) do assert(v[1] == k and v.id == k.id) n = n + 1 end return n end
`

var errGo = errors.New("go side error")

type worker struct {
	id    int
	rnd   *rand.Rand
	g     *oboro.State
	n     int
	held  []oboro.Value
	ids   []int64
	made  atomic.Int64
	gone  atomic.Int64
	alive map[int64]bool
	next  int64
	coros []*oboro.Coroutine
	upto  []int
}

func (w *worker) setup(g *oboro.State) {
	must(g.Set("made", func(id int64) { w.alive[id] = true; w.made.Add(1); total.made.Add(1) }))
	must(g.Set("gone", func(id int64) {
		check(w.alive[id], "__gc called twice: %d", id)
		delete(w.alive, id)
		w.gone.Add(1)
		total.gone.Add(1)
	}))
	must(g.Set("go_error", func() error { return errGo }))
	must(g.Set("go_panic", func() { panic("go side panic") }))
	must(oboro.RegisterType[Item](g))
	f, err := g.LoadNamed(plugin, "plugin.lua")
	must(err)
	_, err = f.Call()
	must(err)
}

func (w *worker) open() {
	w.g = oboro.New(oboro.WithStdout(io.Discard), oboro.WithoutEnv())
	w.alive, w.held, w.ids, w.coros, w.upto = map[int64]bool{}, nil, nil, nil, nil
	w.made.Store(0)
	w.gone.Store(0)
	w.setup(w.g)
}

func (w *worker) close() {
	w.held, w.coros = nil, nil
	w.g.Close()
	check(w.made.Load() == w.gone.Load(), "after Close: made %d, __gc %d", w.made.Load(), w.gone.Load())
	must(w.g.Flush())
}

func sum(n, seed int64) int64 {
	ks, x := make([]int64, n), seed
	for i := range ks {
		x = (x*1103515245 + 12345) % 2147483648
		ks[i] = x
	}
	sort.Slice(ks, func(i, j int) bool { return ks[i] < ks[j] })
	s := int64(0)
	for _, k := range ks {
		s = (s*31 + k) % 1000000007
	}
	return s
}

func (w *worker) item(i int) Item {
	return Item{ID: i, Name: fmt.Sprintf("name%d", i), Tags: strings.Split(strings.Repeat("t,", i%5)+"z", ","), Score: map[string]float64{"n": float64(i)}}
}

func (w *worker) round() {
	g, r := w.g, w.rnd
	switch k := r.IntN(12); k {
	case 0, 1:
		n, s := int64(50+r.IntN(400)), int64(r.IntN(1<<30))
		got, err := oboro.Call1[int64](g, "churn", n, s)
		must(err)
		check(got == sum(n, s), "churn(%d, %d) = %d", n, s, got)
	case 2:
		in := make([]Item, 1+r.IntN(20))
		for i := range in {
			in[i] = w.item(r.IntN(1000))
		}
		type back struct {
			ID    int
			Name  string
			Tags  []any
			Score map[string]float64
		}
		out, err := oboro.Call1[[]back](g, "items", in)
		must(err)
		check(len(out) == len(in), "items len %d", len(out))
		for i, o := range out {
			it := in[i]
			check(o.ID == it.ID+1 && o.Name == strings.ToUpper(it.Name) && len(o.Tags) == len(it.Tags)+1 && o.Tags[len(it.Tags)] == "z" && o.Score["n"] == 2*it.Score["n"],
				"items[%d]: %+v -> %+v", i, it, o)
		}
		want, plain := 0, make([]Plain, len(in))
		for i, it := range in {
			want += it.ID
			plain[i] = Plain{it.ID, it.Name, it.Tags, it.Score}
		}
		res, err := g.Call("shape", plain)
		must(err)
		got, _ := res[0].Int()
		check(int(got) == want, "shape = %d, want %d", got, want)
		var again []Plain
		must(g.Convert(res[1], &again))
		check(len(again) == len(in), "shape len %d", len(again))
		for i, it := range again {
			check(it.ID == in[i].ID && it.Name == in[i].Name, "shape[%d]: %+v -> %+v", i, in[i], it)
			if i%5 != 2 {
				check(len(it.Tags) == len(in[i].Tags) && it.Score["n"] == in[i].Score["n"], "shape[%d]: %+v -> %+v", i, in[i], it)
			}
		}
	case 3:
		list := []Item{w.item(1), w.item(2), w.item(3)}
		must(g.Scope(func(s *oboro.Scope) error {
			v, err := s.ToRef(&list)
			must(err)
			n, err := oboro.Call1[int](g, "edit", v)
			check(n == 3, "edit = %d", n)
			return err
		}))
		check(len(list) == 3 && list[0].ID == 3 && list[1].Score["n"] == 4 && list[2].Name == "new", "ref %+v", list)
	case 4, 5:
		for range 1 + r.IntN(30) {
			w.next++
			v, err := g.Call("new_object", w.next)
			must(err)
			if r.IntN(4) == 0 {
				if len(w.held) < 50 {
					w.held, w.ids = append(w.held, v[0]), append(w.ids, w.next)
				} else {
					i := r.IntN(50)
					w.held[i], w.ids[i] = v[0], w.next
				}
			}
		}
		for i, v := range w.held {
			t, ok := v.Table()
			id, _ := t.Get("id").Int()
			check(ok && id == w.ids[i] && w.alive[id], "held %d got %d (alive: %v)", w.ids[i], id, w.alive[id])
		}
	case 6:
		if len(w.coros) < 40 {
			f, err := g.Call("gen", 30)
			must(err)
			co, err := g.NewCoroutine(f[0])
			must(err)
			w.coros, w.upto = append(w.coros, co), append(w.upto, 0)
		}
		for i := 0; i < len(w.coros); i++ {
			out, err := w.coros[i].Resume()
			must(err)
			w.upto[i]++
			if w.upto[i] > 30 {
				s, _ := out[0].Str()
				check(s == "end" && w.coros[i].Done(), "coroutine end %v", out)
				last := len(w.coros) - 1
				w.coros[i], w.upto[i] = w.coros[last], w.upto[last]
				w.coros[last] = nil
				w.coros, w.upto = w.coros[:last], w.upto[:last]
				i--
				continue
			}
			n, _ := out[0].Int()
			s, _ := out[1].Str()
			check(int(n) == w.upto[i] && s == fmt.Sprint(n), "coroutine %v", out)
			if r.IntN(200) == 0 {
				last := len(w.coros) - 1
				w.coros[i], w.upto[i] = w.coros[last], w.upto[last]
				w.coros[last] = nil
				w.coros, w.upto = w.coros[:last], w.upto[:last]
				i--
			}
		}
	case 7:
		n := 1 + r.IntN(60)
		got, err := oboro.Call1[int](g, "nest", n)
		must(err)
		check(got == n, "nest(%d) = %d", n, got)
	case 8:
		s := strings.Repeat("abc def-", r.IntN(3000)) + "needle"
		out, err := g.Call("text", s)
		must(err)
		at, _ := out[1].Int()
		rev, _ := out[0].Str()
		check(int(at) == len(s)-5 && strings.HasSuffix(rev, "eldeen"), "text: %d", at)
	case 9:
		_, err := g.Call("files", 1+r.IntN(6))
		must(err)
	case 10:
		how := 1 + r.IntN(5)
		_, err := g.Call("boom", how)
		var le *oboro.Error
		check(err != nil, "boom(%d) did not return an error", how)
		switch how {
		case 1:
			check(errors.As(err, &le) && strings.HasSuffix(err.Error(), "e1") && le.Line() > 0, "boom(1): %v", err)
		case 3:
			check(errors.Is(err, errGo), "boom(3): %v", err)
		case 4:
			check(strings.Contains(err.Error(), "go side panic"), "boom(4): %v", err)
		}
		total.errs.Add(1)
	case 11:
		w.stop(g, r.IntN(3))
	}
	if w.n++; w.n%2000 == 0 {
		for range 3 {
			_, err := g.DoString("collectgarbage()")
			must(err)
		}
		n, err := oboro.Call1[int](g, "leftovers")
		must(err)
		alive := w.made.Load() - w.gone.Load()
		check(int(alive) == len(w.held) && n == len(w.held), "held %d, alive %d, weak entries %d", len(w.held), alive, n)
	}
}

func (w *worker) stop(g *oboro.State, how int) {
	wait := time.Duration(w.rnd.IntN(3000)) * time.Microsecond
	var at time.Time
	var err error
	if how == 0 {
		done := make(chan time.Time, 1)
		time.AfterFunc(wait, func() { t := time.Now(); g.Interrupt("stopped"); done <- t })
		_, err = g.Call("spin")
		end := time.Now()
		at = <-done
		note(end.Sub(at))
		check(err != nil && strings.Contains(err.Error(), "stopped"), "Interrupt: %v", err)
	} else {
		fn := "spin"
		if how == 2 {
			fn = "eat"
		}
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		at, _ = ctx.Deadline()
		_, err = g.CallContext(ctx, fn)
		note(time.Since(at))
		cancel()
		check(errors.Is(err, context.DeadlineExceeded), "context: %v", err)
	}
	total.stops.Add(1)
}

func note(d time.Duration) {
	lateM.Lock()
	late = append(late, float64(d)/1e6)
	lateM.Unlock()
}

func (w *worker) once() {
	total.states.Add(1)
	r := w.rnd
	var out strings.Builder
	g := oboro.New(oboro.WithLibs(oboro.LibSafe), oboro.WithStdout(&out), oboro.WithStepLimit(200_000), oboro.WithMemoryLimit(4<<20))
	switch r.IntN(4) {
	case 0:
		n := 1 + r.IntN(100)
		_, err := g.DoString(`local n = ... for i = 1, n do print(i, i * i) end`, n)
		must(err)
		must(g.Flush())
		check(strings.HasSuffix(out.String(), fmt.Sprintf("%d\t%d\n", n, n*n)), "print: %q", out.String())
	case 1:
		_, err := g.DoString(`while true do end`)
		check(errors.Is(err, oboro.ErrStepLimit), "step limit: %v", err)
	case 2:
		_, err := g.DoString(`local t = {} for i = 1, 1e9 do t[i] = ("x"):rep(5000) .. i end`)
		check(errors.Is(err, oboro.ErrMemoryLimit), "memory limit: %v", err)
		v, err := g.DoString(`return 1 + 1`)
		must(err)
		n, _ := v[0].Int()
		check(n == 2, "after limit: %v", v)
	case 3:
		_, err := g.DoString(`co = coroutine.wrap(function() local t = setmetatable({}, {__gc = function() end}) t.t = t coroutine.yield() end) co()`)
		must(err)
	}
	if r.IntN(2) == 0 {
		g.Close()
	}
}

func fds() int {
	d, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(d)
}

func rss() int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return -1
	}
	var size, res int64
	fmt.Sscan(string(b), &size, &res)
	return res * int64(os.Getpagesize())
}

func quant(xs []float64, q float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sort.Float64s(xs)
	return xs[min(len(xs)-1, int(q*float64(len(xs))))]
}

func pauseMax() float64 {
	s := []metrics.Sample{{Name: "/sched/pauses/total/gc:seconds"}}
	metrics.Read(s)
	h := s[0].Value.Float64Histogram()
	for i := len(h.Counts) - 1; i >= 0; i-- {
		if h.Counts[i] > 0 {
			return h.Buckets[i] * 1000
		}
	}
	return 0
}

func profile() {
	if *heapPath == "" {
		return
	}
	f, err := os.Create(*heapPath)
	must(err)
	must(pprof.Lookup("heap").WriteTo(f, 0))
	must(f.Close())
}

func main() {
	flag.Parse()
	out := os.Stdout
	if *csvPath != "" {
		f, err := os.Create(*csvPath)
		must(err)
		defer f.Close()
		out = f
	}
	fmt.Fprintln(out, "sec,rounds,states,errors,stops,made,gone,heap_mb,rss_mb,goroutines,fds,gc_pause_max_ms,stop_p50_ms,stop_p99_ms,stop_max_ms")
	begin := time.Now()
	line := func() {
		defer profile()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		lateM.Lock()
		l := late
		late = nil
		lateM.Unlock()
		fmt.Fprintf(out, "%.0f,%d,%d,%d,%d,%d,%d,%.1f,%.1f,%d,%d,%.2f,%.2f,%.2f,%.2f\n", time.Since(begin).Seconds(),
			total.rounds.Load(), total.states.Load(), total.errs.Load(), total.stops.Load(), total.made.Load(), total.gone.Load(),
			float64(m.HeapAlloc)/(1<<20), float64(rss())/(1<<20), runtime.NumGoroutine(), fds(), pauseMax(),
			quant(l, .5), quant(l, .99), quant(l, 1))
	}
	ctx, cancel := context.WithTimeout(context.Background(), *dur)
	defer cancel()
	var wg sync.WaitGroup
	for i := range *workers {
		w := &worker{id: i, rnd: rand.New(rand.NewPCG(*seed, uint64(i)))}
		wg.Go(func() {
			w.open()
			for ctx.Err() == nil {
				if w.rnd.IntN(8) == 0 {
					w.once()
				} else {
					w.round()
				}
				total.rounds.Add(1)
				if *renew > 0 && w.n >= *renew {
					w.close()
					w.n = 0
					w.open()
				}
			}
			w.close()
		})
	}
	done := make(chan bool)
	go func() { wg.Wait(); close(done) }()
	t := time.NewTicker(*every)
	defer t.Stop()
	for running := true; running; {
		select {
		case <-t.C:
			line()
		case <-done:
			running = false
		}
	}
	for range 5 {
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
	}
	line()
	fmt.Fprintln(os.Stderr, "soak passed")
}
