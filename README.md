# 朧(oboro)

[![CI](https://github.com/corrupt952/oboro/actions/workflows/ci.yaml/badge.svg)](https://github.com/corrupt952/oboro/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/corrupt952/oboro.svg)](https://pkg.go.dev/github.com/corrupt952/oboro)
[![Go Report Card](https://goreportcard.com/badge/github.com/corrupt952/oboro)](https://goreportcard.com/report/github.com/corrupt952/oboro)

oboro is a pure Go Lua 5.5 interpreter and embeddable VM with no external dependencies. Run Lua from Go or use the [standalone CLI](#standalone-cli).

## Features

- Run Lua 5.5 scripts with `global` declarations, named vararg tables, `<const>`, `<close>`, coroutines, weak tables, and `__gc` finalizers. See [differences from PUC-Rio Lua](#differences-from-puc-rio-lua-55).
- [Call Go functions from Lua](#go-functions-and-struct-conversion) and convert Lua tables to Go structs, slices, and maps.
- [Compile a script once](#pre-compiled-chunks) and share the compiled chunk across independent VMs.
- [Restrict libraries and resources](#sandboxing-and-limits), set deadlines, and cancel calls through `context.Context`.
- [Measure Lua calls](#measuring-lua-calls) and trace Go callbacks with `meter`. Follow a failed price lookup and a retry in the [OpenTelemetry example](examples/otel/README.md).

---

## Quick start

### Installation

Run this command in a Go module using Go 1.27 or later.

```sh
go get github.com/corrupt952/oboro
```

### Run Lua from Go

Use `DoString` for multiple return values or `Eval[T]` for a single typed result.

```go
package main

import (
	"fmt"
	"log"

	"github.com/corrupt952/oboro"
)

func main() {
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
}
```

---

## Embedding

The [embedding examples](example_readme_test.go) use [`check(err)`](example_test.go) to panic on unexpected errors.

### Go functions and struct conversion

Register a Go function with `State.Set`. Lua can catch errors from the function with `pcall`. When converting a table to a struct, oboro matches fields by their `snake_case` names or `lua` tags. It also converts duration strings such as `"1.5s"` to `time.Duration`.

```go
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
```

See the [Go API reference](https://pkg.go.dev/github.com/corrupt952/oboro) for typed access with `Get[T]`, type registration with `RegisterType`, strict conversion with `ConvertStrict`, lazy slices with `SliceView`, and mutable references with `ToRef` and `Scope`.

The [lint plugin example](examples/plugin/README.md) runs a Lua rule in a sandbox to find hardcoded colors in Swift code.

### Pre-compiled chunks

Use `Compile`, `CompileNamed`, or `CompileFile` to create an immutable `*CompiledChunk`. Call `LoadChunk` once per state, then reuse the resulting function.

```go
chunk, err := oboro.Compile(`local x = ...; return x * 2`, "double")
check(err)

g := oboro.New(oboro.WithLibs(oboro.LibSafe))
defer g.Close()
fn, err := g.LoadChunk(chunk)
check(err)
n, err := oboro.Call1[int](g, fn, 21)
fmt.Println(n, err)
```

### Sandboxing and limits

Use `WithLibs(LibSafe)` to restrict the standard libraries. This example also limits execution to 10 million steps, 64 MiB of estimated live Lua memory, and one second.

```go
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
```

| Condition | Can Lua catch it with `pcall` or `xpcall`? |
| --- | --- |
| The VM detects a step limit, timeout, or context cancellation | No |
| The VM raises `ErrMemoryLimit` | Yes |
| A Go callback returns an error, including `ctx.Err()` | Yes |
| Another goroutine calls `State.Interrupt` | Yes |

Timeouts are cooperative. A Go callback can wait on `Thread.Context().Done()`. When a callback returns normally, the VM checks for expiry before returning to Go. Use `State.SetMemoryLimit` to change the memory limit after creating the state.

### Concurrency

Use each `State` and its values from one goroutine at a time. Keep each `Value`, `Table`, `Function`, and `Coroutine` in the state that created it. For parallel execution, give each worker its own state and share only the compiled chunk.

You can call `State.Interrupt` from another goroutine. To cancel a call even if Lua handles errors, pass a cancellable context to `CallContext`.

```go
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
```

---

## Measuring Lua calls

To time every call to a loaded `fn`, create `r := &meter.Recorder{Every: 1}` and bind it once with `run := meter.Bind(fn, r)`. Call `run(21)` and read `r.Recent()` for the duration and failure status.

Run `go test -count=1 -v ./examples/meter` from the repository root to print the first sample. To try your own script, copy [`measure_test.go`](examples/meter/measure_test.go) into your module and adjust the package name, Lua source, and arguments.

```go
package meter_test

import (
	"testing"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

func TestMeasureLua(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	fn, err := g.Load("local x = ...; return x * 2", "=double")
	if err != nil {
		t.Fatal(err)
	}

	r := &meter.Recorder{Every: 1, Emit: meter.Trace}
	run := meter.BindTrace(fn, r)
	_, err = run(t.Context(), 21)
	for _, e := range r.Recent() {
		t.Logf("call=%d elapsed=%s failed=%t", e.Sequence, e.Elapsed, e.Failed)
	}
	if err != nil {
		t.Fatal(err)
	}
}
```

To see the call on a timeline, open **User-defined tasks** and select `oboro.lua` in the Go trace viewer.

```sh
go test -trace=oboro.trace ./examples/meter
go tool trace oboro.trace
```

Access each recorder from one goroutine at a time. The [meter examples](examples/meter/README.md) show how to sample calls, trace Go callbacks, and inspect Lua frames and local variables.

---

## Standalone CLI

Build the interpreter from the repository root.

```sh
make build
./lua -e 'print(_VERSION, 6 * 7)'
./lua script.lua a b
./lua -i
```

The CLI supports `-e`, `-l`, `-i`, `-v`, `-E`, and `-W`.

## Differences from PUC-Rio Lua 5.5

- oboro has no C API and cannot load dynamic C modules. `package.loadlib` returns `nil, msg, "absent"`.
- `string.dump` produces oboro bytecode, which is incompatible with `luac`.
- Go's garbage collector manages memory. `collectgarbage("count")` reports an estimate.
- `pairs` iteration order can differ. Each process uses a random string hash seed.
- Floating-point exponentiation (`^`) can differ from glibc `pow` by one unit in the last place for some inputs.
- Recursive Lua calls reach `stack overflow` at about 200,000 frames compared with about 500,000 in C Lua. The `C stack overflow` limit matches C Lua.

---

## Development

[mise](https://mise.jdx.dev) supplies the Go and golangci-lint versions pinned in [`mise.toml`](mise.toml).

| Command | Purpose |
| --- | --- |
| `make test` | Run the test suite |
| `make test-race` | Run short tests with the race detector |
| `make test-checkptr` | Run short tests with pointer checks |
| `make diff` | Run differential tests against PUC-Rio Lua 5.5.1 reference results |
| `make lint` | Run golangci-lint |
| `make build` | Build the `lua` executable |

## License

[MIT](LICENSE)
