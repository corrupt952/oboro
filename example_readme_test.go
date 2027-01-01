package oboro_test

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/corrupt952/oboro"
)

func Example_readmeQuickStart() {
	g := oboro.New()
	defer g.Close()

	res, err := g.DoString(`
		print("hello from Lua")
		return 6 * 7, "ok"`)
	if err != nil {
		log.Fatal(err)
	}
	n, _ := res[0].Int()
	s, _ := res[1].Str()
	fmt.Println(n, s)

	sum, err := oboro.Eval[int](g, "local a, b = ...; return a + b", 1, 2)
	fmt.Println(sum, err)
	// Output:
	// hello from Lua
	// 42 ok
	// 3 <nil>
}

func Example_readmeEmbedding() {
	type Server struct {
		Host    string
		Port    int
		Tags    []string
		Timeout time.Duration
		Env     map[string]string `lua:"environment"`
	}
	g := oboro.New()
	defer g.Close()
	check(g.Set("div", func(a, b int) (int, error) {
		if b == 0 {
			return 0, errors.New("division by zero")
		}
		return a / b, nil
	}))
	_, err := g.DoString(`
		server = {
			host = "example.com", tags = {"a", "b"}, timeout = "1.5s",
			environment = {LANG = "C"},
		}
		print(div(7, 2))
		print(pcall(div, 1, 0))`)
	check(err)

	s := Server{Port: 80}
	check(g.Convert(g.Get("server"), &s))
	fmt.Println(s.Host, s.Port, s.Tags, s.Timeout, s.Env)
	// Output:
	// 3
	// false	division by zero
	// example.com 80 [a b] 1.5s map[LANG:C]
}

func Example_readmeCompiledChunk() {
	chunk, err := oboro.Compile(`local x = ...; return x * 2`, "double")
	check(err)

	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	defer g.Close()
	fn, err := g.LoadChunk(chunk)
	check(err)
	n, err := oboro.Call1[int](g, fn, 21)
	fmt.Println(n, err)
	// Output: 42 <nil>
}

func Example_readmeSandbox() {
	var out strings.Builder
	g := oboro.New(
		oboro.WithLibs(oboro.LibSafe),
		oboro.WithStepLimit(10_000_000),
		oboro.WithMemoryLimit(64<<20),
		oboro.WithTimeout(time.Second),
		oboro.WithStdout(&out),
	)
	defer g.Close()
	_, err := g.DoString(`
		print(io, os, require, debug, dofile)
		print(load(string.dump(function() end)))`)
	check(err)
	check(g.Flush())
	fmt.Print(out.String())
	// Output:
	// nil	nil	nil	nil	nil
	// nil	binary string: binary chunks are not allowed
}

func Example_readmeInterrupt() {
	g := oboro.New()
	defer g.Close()
	sent := make(chan bool, 1)
	timer := time.AfterFunc(10*time.Millisecond, func() { g.Interrupt("stopped"); sent <- true })
	_, err := g.DoString(`while true do end`)
	if !timer.Stop() {
		<-sent
	}
	g.Interrupt("")
	fmt.Println(strings.HasSuffix(err.Error(), "stopped"))
	// Output: true
}

func TestREADME(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.ReadFile("example_readme_test.go")
	if err != nil {
		t.Fatal(err)
	}
	measure, err := os.ReadFile("examples/meter/measure_test.go")
	if err != nil {
		t.Fatal(err)
	}
	src, _, _ := strings.Cut(string(self), "\nfunc TestREADME(")
	flat := func(s string) string {
		lines := strings.Split(strings.TrimSpace(s), "\n")
		for i := range lines {
			lines[i] = strings.TrimSpace(lines[i])
		}
		return "\n" + strings.Join(lines, "\n") + "\n"
	}
	src = flat(src + "\n" + string(measure))
	blocks := strings.Split(string(readme), "```go\n")[1:]
	if want := strings.Count(src, "\nfunc Example") + strings.Count(src, "\nfunc Test"); len(blocks) != want {
		t.Errorf("README has %d Go blocks, want %d", len(blocks), want)
	}
	for _, b := range blocks {
		b, _, _ = strings.Cut(b, "```")
		if _, body, ok := strings.Cut(b, "func main() {\n"); ok {
			b = strings.TrimSuffix(strings.TrimSpace(body), "}")
		}
		if !strings.Contains(src, flat(b)) {
			t.Errorf("missing README example in tests:\n%s", b)
		}
	}
}

type readmeCounter struct{ Total int }

func (c *readmeCounter) Add(n int) { c.Total += n }

func TestREADMEStatesInParallel(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			g := oboro.New(oboro.WithStdout(io.Discard))
			defer g.Close()
			c := &readmeCounter{}
			if err := g.Set("c", c); err != nil {
				t.Error(err)
			}
			_, err := g.DoString(`
				local t = {}
				for i = 1, 500 do t[i] = {i .. ""} c:add(1) end
				table.sort(t, function(a, b) return a[1] < b[1] end)
				for k, v in pairs(t) do next(v) end
				print(("abc"):gsub("%w", string.upper), string.format("%5.2f", 2 ^ 0.5), os.date())
				local co = coroutine.wrap(function() coroutine.yield(load("return 1")()) end)
				co() pcall(error, {}) collectgarbage()`)
			if err != nil {
				t.Error(err)
			}
			if c.Total != 500 {
				t.Errorf("got c.Total=%d, want 500", c.Total)
			}
		})
	}
	wg.Wait()
}
