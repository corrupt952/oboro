//go:build linux || darwin

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/build"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/corrupt952/oboro/internal/txtar"
)

func goFiles(dir string) ([]string, error) {
	p, err := build.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	return p.GoFiles, nil
}

type probe struct {
	Name  string
	Kind  string
	Bin   int
	Time  time.Duration
	want  []byte
	kills atomic.Int64
	cov   map[string]map[int]bool
}

type result struct {
	mutant
	Status  string `json:"status"`
	By      string `json:"by,omitempty"`
	Probes  int    `json:"probes"`
	Skipped int    `json:"skipped,omitempty"`
}

type batch struct {
	ps    []*probe
	time  time.Duration
	score float64
}

type tester struct {
	root, work string
	pkgs       []string
	probes     []*probe
	max, sum   time.Duration
	known      []knownRule
	focus      func(file, name string) bool
}

type knownRule [6]string

func readKnown(f string) (ks []knownRule, err error) {
	b, err := os.ReadFile(f)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	for i, l := range strings.Split(string(b), "\n") {
		if l == "" || l[0] == '#' {
			continue
		}
		c := strings.Split(l, "\t")
		if len(c) != 6 || c[5] == "" {
			return nil, fmt.Errorf("%s:%d: expected 6 fields", f, i+1)
		}
		ks = append(ks, knownRule(c))
	}
	return ks, err
}

func parseFocus(s string) (func(file, name string) bool, error) {
	m := map[string]*regexp.Regexp{}
	for _, f := range strings.Split(s, ";") {
		if f == "" {
			continue
		}
		file, re, ok := strings.Cut(f, "=")
		if !ok {
			file, re = "", f
		}
		x, err := regexp.Compile(re)
		if err != nil {
			return nil, err
		}
		m[file] = x
	}
	return func(file, name string) bool {
		x := m[file]
		if x == nil {
			x = m[""]
		}
		return x != nil && x.MatchString(name)
	}, nil
}

func (k *knownRule) match(m *mutant) bool {
	return m.File == k[0] && (k[1] == "" || k[1] == m.Func) && strings.HasPrefix(m.Kind, k[2]) && strings.Contains(m.Src, k[3]) && strings.Contains(m.Text, k[4])
}

func (t *tester) goRun(env []string, args ...string) error {
	c := exec.Command("go", args...)
	c.Dir = t.root
	c.Env = append(os.Environ(), env...)
	b, err := c.CombinedOutput()
	if err != nil {
		return fmt.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, b)
	}
	return nil
}

func run(dir string, env []string, limit time.Duration, stdin bool, argv ...string) (out []byte, code int, timeout bool) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	c := exec.CommandContext(ctx, "bash", append([]string{"-c", `ulimit -d 3000000 -f 400000 -c 0; exec "$0" "$@"`}, argv...)...)
	c.Dir = dir
	c.Env = append(os.Environ(), env...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = time.Second
	var b, e limited // keep separate to avoid nondeterministic interleaving
	c.Stdout, c.Stderr = &b, &e
	defer func() { out = append(out, e.Bytes()...) }()
	if stdin {
		c.Stdin = strings.NewReader("")
	}
	err := c.Run()
	if c.Process != nil {
		syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
	}
	if ctx.Err() != nil {
		return b.Bytes(), -1, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return b.Bytes(), ee.ExitCode(), false
	} else if err != nil {
		return b.Bytes(), -1, false
	}
	return b.Bytes(), 0, false
}

type limited struct{ bytes.Buffer }

func (l *limited) Write(p []byte) (int, error) {
	if l.Len() < 64<<20 {
		l.Buffer.Write(p)
	}
	return len(p), nil
}

func (t *tester) exec1(bins, w string, ps []*probe, env []string, limit time.Duration) string {
	p := ps[0]
	switch p.Kind {
	case "go":
		var ns []string
		for _, q := range ps {
			ns = append(ns, regexp.QuoteMeta(q.Name))
		}
		out, code, late := run(filepath.Join(t.root, t.pkgs[p.Bin]), env, limit, false,
			filepath.Join(bins, fmt.Sprintf("t%d.test", p.Bin)), "-test.failfast", "-test.run", "^("+strings.Join(ns, "|")+")$")
		if late {
			return "timeout " + p.Name
		}
		if code != 0 {
			if m := regexp.MustCompile(`--- FAIL: (\S+)`).FindSubmatch(out); m != nil {
				return string(m[1])
			}
			return "crash " + firstLine(out)
		}
	case "diff":
		dir := filepath.Join(w, "cases", filepath.Dir(p.Name))
		out, code, late := run(dir, append(env, "LC_ALL=C", "TZ=UTC"), limit, true, filepath.Join(bins, "lua"), filepath.Base(p.Name))
		if late {
			return "timeout " + p.Name
		}
		out = append(bytes.ReplaceAll(out, []byte(bins), nil), byte(code))
		if p.want == nil {
			p.want = out
		} else if !bytes.Equal(out, p.want) {
			return p.Name
		}
	case "official":
		out, code, late := run(filepath.Join(w, "testes"), env, limit, true, filepath.Join(bins, "lua"), "_driver.lua", p.Name, "@@n ", "0", "0", "0")
		if late {
			return "timeout " + p.Name
		}
		if code != 0 || !bytes.Contains(out, []byte("@@n DONE")) {
			return "official " + p.Name
		}
	}
	return ""
}

func firstLine(b []byte) string {
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "fatal error:") || strings.HasPrefix(l, "SIG") {
			return l
		}
	}
	return ""
}

func copyDir(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	return exec.Command("cp", "-r", from, to).Run()
}

func extractDiffCases(srcRoot, dstRoot string) error {
	archives, err := filepath.Glob(filepath.Join(srcRoot, "*.txtar"))
	if err != nil {
		return err
	}
	for _, p := range archives {
		ar, err := txtar.ParseFile(p)
		if err != nil {
			return err
		}
		topic := strings.TrimSuffix(filepath.Base(p), ".txtar")
		for _, entry := range ar.Files {
			name := ""
			switch {
			case strings.HasSuffix(entry.Name, ".lua"):
				name = entry.Name
			case strings.HasSuffix(entry.Name, ".lua.hex"):
				name = strings.TrimSuffix(entry.Name, ".hex")
			default:
				continue
			}
			b, ok, err := txtar.DecodeFile(ar, name)
			if err != nil || !ok {
				return fmt.Errorf("missing %s in %s: %v", name, p, err)
			}
			out := filepath.Join(dstRoot, topic, name)
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(out, b, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *tester) worker(i int) (string, error) {
	w := filepath.Join(t.work, fmt.Sprintf("w%d", i))
	os.RemoveAll(w)
	if err := extractDiffCases(filepath.Join(t.root, "testdata/diff"), filepath.Join(w, "cases")); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(t.root, "test/official/testes")); err == nil {
		if err := copyDir(filepath.Join(t.root, "test/official/testes"), filepath.Join(w, "testes")); err != nil {
			return "", err
		}
		os.MkdirAll(filepath.Join(w, "testes/libs/P1"), 0o755)
		return w, copyDir(filepath.Join(t.root, "test/official/driver.lua"), filepath.Join(w, "testes/_driver.lua"))
	}
	return w, nil
}

func parallel[T any](n int, xs []T, f func(w int, x T)) {
	ch := make(chan T)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for x := range ch {
				f(i, x)
			}
		}()
	}
	for _, x := range xs {
		ch <- x
	}
	close(ch)
	wg.Wait()
}

func (t *tester) build(out string, extra ...string) error {
	os.MkdirAll(out, 0o755)
	for i, p := range t.pkgs {
		args := append([]string{"test", "-c", "-o", filepath.Join(out, fmt.Sprintf("t%d.test", i))}, extra...)
		if err := t.goRun(nil, append(args, "./"+p)...); err != nil {
			return err
		}
	}
	return t.goRun(nil, append(append([]string{"build", "-o", filepath.Join(out, "lua")}, extra...), "./cmd/lua")...)
}

var skipOfficial = map[string]bool{"all.lua": true, "api.lua": true, "code.lua": true, "heavy.lua": true, "tracegc.lua": true, "bwcoercion.lua": true, "main.lua": true}

func (t *tester) discover(j int) error {
	bins := filepath.Join(t.work, "cover")
	if err := t.build(bins, "-cover", "-coverpkg=./..."); err != nil {
		return err
	}
	for i := range t.pkgs {
		out, _, _ := run(t.root, nil, time.Minute, false, filepath.Join(bins, fmt.Sprintf("t%d.test", i)), "-test.list", ".")
		for _, l := range strings.Fields(string(out)) {
			if strings.HasPrefix(l, "Test") || strings.HasPrefix(l, "Example") {
				t.probes = append(t.probes, &probe{Name: l, Kind: "go", Bin: i})
			}
		}
	}
	archives, _ := filepath.Glob(filepath.Join(t.root, "testdata/diff/*.txtar"))
	for _, p := range archives {
		ar, err := txtar.ParseFile(p)
		if err != nil {
			continue
		}
		topic := strings.TrimSuffix(filepath.Base(p), ".txtar")
		for _, entry := range ar.Files {
			name := ""
			switch {
			case strings.HasSuffix(entry.Name, ".lua"):
				name = entry.Name
			case strings.HasSuffix(entry.Name, ".lua.hex"):
				name = strings.TrimSuffix(entry.Name, ".hex")
			default:
				continue
			}
			t.probes = append(t.probes, &probe{Name: filepath.Join(topic, name), Kind: "diff"})
		}
	}
	of, _ := filepath.Glob(filepath.Join(t.root, "test/official/testes/*.lua"))
	for _, p := range of {
		if b := filepath.Base(p); !skipOfficial[b] {
			t.probes = append(t.probes, &probe{Name: b, Kind: "official"})
		}
	}
	ws := make([]string, j)
	for i := range ws {
		var err error
		if ws[i], err = t.worker(i); err != nil {
			return err
		}
	}
	var mu sync.Mutex
	var bad []string
	parallel(j, t.probes, func(w int, p *probe) {
		dir := filepath.Join(ws[w], "cov")
		os.RemoveAll(dir)
		os.MkdirAll(dir, 0o755)
		t0 := time.Now()
		var fail string
		prof := filepath.Join(dir, "p.txt")
		if p.Kind == "go" {
			_, code, late := run(filepath.Join(t.root, t.pkgs[p.Bin]), nil, 3*time.Minute, false,
				filepath.Join(bins, fmt.Sprintf("t%d.test", p.Bin)), "-test.run", "^"+regexp.QuoteMeta(p.Name)+"$", "-test.coverprofile", prof)
			if code != 0 || late {
				fail = p.Name
			}
		} else {
			fail = t.exec1(bins, ws[w], []*probe{p}, []string{"GOCOVERDIR=" + dir}, 3*time.Minute)
			exec.Command("go", "tool", "covdata", "textfmt", "-i="+dir, "-o="+prof).Run()
		}
		p.Time = time.Since(t0)
		p.want = nil
		p.cov = readProfile(prof)
		if fail != "" || len(p.cov) == 0 {
			mu.Lock()
			bad = append(bad, p.Kind+" "+p.Name)
			mu.Unlock()
			p.cov = nil
		}
	})
	if len(bad) > 0 {
		sort.Strings(bad)
		fmt.Println("skipping probes (failed without mutation or no coverage):", strings.Join(bad, ", "))
	}
	return nil
}

func readProfile(f string) map[string]map[int]bool {
	b, err := os.Open(f)
	if err != nil {
		return nil
	}
	defer b.Close()
	r := map[string]map[int]bool{}
	s := bufio.NewScanner(b)
	for s.Scan() {
		l := s.Text()
		c := strings.LastIndexByte(l, ':')
		var a, ac, z, zc, n, hit int
		if c < 0 {
			continue
		}
		if k, _ := fmt.Sscanf(l[c+1:], "%d.%d,%d.%d %d %d", &a, &ac, &z, &zc, &n, &hit); k != 6 {
			continue
		}
		name := strings.TrimPrefix(l[:c], "github.com/corrupt952/oboro/")
		if name == l[:c] {
			_, name, _ = strings.Cut(l[:c], "/")
		}
		if r[name] == nil {
			r[name] = map[int]bool{}
		}
		for ; a <= z; a++ {
			r[name][a] = r[name][a] || hit > 0
		}
	}
	return r
}

func (p *probe) ran(file string) bool {
	for _, hit := range p.cov[file] {
		if hit {
			return true
		}
	}
	return false
}

func (p *probe) at(file string, line int) bool {
	for ; line > 0; line-- {
		if hit, ok := p.cov[file][line]; ok {
			return hit
		}
	}
	return false
}

func (t *tester) mutate(file, out string, j, limit int, only map[string]bool) error {
	t0 := time.Now()
	pkgName, text, muts, dropped, err := instrument(t.root, filepath.Join(t.root, file))
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	dir := filepath.Join(t.work, "m")
	os.RemoveAll(dir)
	os.MkdirAll(dir, 0o755)
	w := func(n, s string) string {
		p := filepath.Join(dir, n)
		os.WriteFile(p, []byte(s), 0o644)
		return p
	}
	abs := filepath.Join(t.root, file)
	ov, _ := json.Marshal(map[string]any{"Replace": map[string]string{
		abs: w("mutated.go", text), filepath.Join(filepath.Dir(abs), "mutate_rt.go"): w("rt.go", fmt.Sprintf(runtimeSrc, pkgName))}})
	if err := t.build(dir, "-overlay", w("overlay.json", string(ov))); err != nil {
		return err
	}
	ws := make([]string, j)
	for i := range ws {
		if ws[i], err = t.worker(i); err != nil {
			return err
		}
	}
	var use []*probe
	var mu sync.Mutex
	var bad []string
	parallel(j, t.probes, func(w int, p *probe) {
		if !p.ran(file) {
			return
		}
		q := &probe{Name: p.Name, Kind: p.Kind, Bin: p.Bin, cov: p.cov}
		t1 := time.Now()
		fail := t.exec1(dir, ws[w], []*probe{q}, nil, 2*time.Minute)
		q.Time = time.Since(t1)
		if fail == "" && q.Kind == "diff" { // run twice to drop nondeterministic diff probes
			fail = t.exec1(dir, ws[w], []*probe{q}, nil, 2*time.Minute)
		}
		mu.Lock()
		defer mu.Unlock()
		if fail != "" || q.Time > t.max {
			bad = append(bad, q.Name)
			return
		}
		use = append(use, q)
	})
	sort.Slice(use, func(a, b int) bool { return use[a].Time < use[b].Time })
	if only != nil {
		k := muts[:0]
		for _, m := range muts {
			if only[m.key()] {
				k = append(k, m)
			}
		}
		muts = k
	}
	total := len(muts)
	if limit > 0 && len(muts) > limit {
		rand.New(rand.NewPCG(1, uint64(limit))).Shuffle(len(muts), func(a, b int) { muts[a], muts[b] = muts[b], muts[a] })
		muts = muts[:limit]
		sort.Slice(muts, func(a, b int) bool { return muts[a].ID < muts[b].ID })
	}
	fmt.Printf("%s: %d mutants (%d total), %d dropped, %d probes, skipped %v, setup %.0fs\n", file, len(muts), total, dropped, len(use), bad, time.Since(t0).Seconds())
	ids := make([]int, len(muts))
	for i := range ids {
		ids[i] = i
	}
	f, err := os.Create(filepath.Join(out, strings.ReplaceAll(file, "/", "_")+".jsonl"))
	if err != nil {
		return err
	}
	defer f.Close()
	n := map[string]int{}
	parallel(j, ids, func(w int, i int) {
		m := muts[i]
		r := result{mutant: m, Status: "survived"}
		env := []string{"OBORO_MUTANT=" + strconv.Itoa(m.ID)}
		var ps []*probe
		for _, p := range use {
			if p.at(file, m.Line) {
				ps = append(ps, p)
			}
		}
		r.Probes = len(ps)
		if len(ps) == 0 {
			r.Status = "uncovered"
		}
		var batches []*batch
		group := map[int]*batch{}
		for _, p := range ps {
			g := group[p.Bin]
			if p.Kind != "go" || p.Time > 150*time.Millisecond || g == nil {
				g = &batch{}
				batches = append(batches, g)
				if p.Kind == "go" && p.Time <= 150*time.Millisecond {
					group[p.Bin] = g
				}
			}
			g.ps = append(g.ps, p)
			g.time += p.Time
		}
		for _, b := range batches {
			n := 0.5
			for _, p := range b.ps {
				n += float64(p.kills.Load())
				if t.focus(file, p.Name) {
					n += 1e9
				}
			}
			b.score = n / (b.time.Seconds() + 0.01)
		}
		sort.SliceStable(batches, func(a, b int) bool { return batches[a].score > batches[b].score })
		for k := range t.known {
			if t.known[k].match(&m) {
				r.Status, r.By, batches = "equivalent", t.known[k][5], nil
				break
			}
		}
		var spent time.Duration
		for _, b := range batches {
			if spent += b.time; spent > t.sum && b.score < 1e6 {
				r.Skipped += len(b.ps)
				continue
			}
			by := t.exec1(dir, ws[w], b.ps, env, 3*b.time+3*time.Second)
			if by == "" {
				continue
			}
			r.Status, r.By = "killed", by
			for _, p := range b.ps {
				if len(b.ps) == 1 || strings.HasPrefix(by, p.Name) {
					p.kills.Add(1)
				}
			}
			break
		}
		b, _ := json.Marshal(r)
		mu.Lock()
		defer mu.Unlock()
		n[r.Status]++
		f.Write(append(b, '\n'))
	})
	fmt.Printf("%s: killed %d, survived %d, uncovered %d, equivalent %d, %.0fs\n", file, n["killed"], n["survived"], n["uncovered"], n["equivalent"], time.Since(t0).Seconds())
	return nil
}

func main() {
	out := flag.String("out", "", "output directory for per-file .jsonl results")
	work := flag.String("work", filepath.Join(os.TempDir(), "oboro-mutate"), "working directory")
	j := flag.Int("j", runtime.NumCPU(), "number of parallel workers")
	known := flag.String("known", "tools/mutate/known.txt", "file listing verified equivalent mutants")
	limit := flag.Int("limit", 0, "randomly sample at most N mutants per file (0 for all)")
	again := flag.String("again", "", "re-run only non-killed mutants from a previous output directory")
	max := flag.Duration("max", 20*time.Second, "skip probes slower than this duration")
	sum := flag.Duration("sum", 10*time.Second, "max total probe time per mutant")
	focus := flag.String("focus", "", "regex of probes to run first (or per-file: \"table.go=Table;call.go=close\")")
	list := flag.Bool("list", false, "list mutant counts without running tests")
	flag.Parse()
	fail := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	root, err := os.Getwd()
	fail(err)
	if *list {
		for _, f := range flag.Args() {
			_, text, muts, d, err := instrument(root, filepath.Join(root, f))
			fail(err)
			fmt.Println(f, len(muts), "dropped", d, "len", len(text))
		}
		return
	}
	if *out == "" {
		fail(errors.New("-out is required"))
	}
	fail(os.MkdirAll(*out, 0o755))
	fail(os.MkdirAll(*work, 0o755))
	t := &tester{root: root, work: *work, pkgs: []string{"."}, max: *max, sum: *sum}
	seen := map[string]bool{".": true}
	for _, f := range flag.Args() {
		if d := filepath.Dir(f); !seen[d] {
			seen[d] = true
			if g, _ := filepath.Glob(filepath.Join(root, d, "*_test.go")); len(g) > 0 {
				t.pkgs = append(t.pkgs, d)
			}
		}
	}
	t.focus, err = parseFocus(*focus)
	fail(err)
	t.known, err = readKnown(filepath.Join(root, *known))
	fail(err)
	t0 := time.Now()
	fail(t.discover(*j))
	fmt.Printf("%d probes, coverage discovery %.0fs\n", len(t.probes), time.Since(t0).Seconds())
	for _, f := range flag.Args() {
		var only map[string]bool
		if *again != "" {
			only = map[string]bool{}
			b, err := os.ReadFile(filepath.Join(*again, strings.ReplaceAll(f, "/", "_")+".jsonl"))
			fail(err)
			for _, l := range bytes.Split(b, []byte("\n")) {
				var r result
				if json.Unmarshal(l, &r) == nil && r.Status != "killed" {
					only[r.key()] = true
				}
			}
		}
		if err := t.mutate(f, *out, *j, *limit, only); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
}
