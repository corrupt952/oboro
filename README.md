# 朧(oboro)

[![CI](https://github.com/corrupt952/oboro/actions/workflows/ci.yaml/badge.svg)](https://github.com/corrupt952/oboro/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/corrupt952/oboro.svg)](https://pkg.go.dev/github.com/corrupt952/oboro)
[![Go Report Card](https://goreportcard.com/badge/github.com/corrupt952/oboro)](https://goreportcard.com/report/github.com/corrupt952/oboro)

A pure Go Lua 5.5 interpreter and embeddable VM with zero external dependencies.

## Features

- **Lua 5.5 conformance**: `global` declarations and attributes, named vararg tables, `<const>` / `<close>`, coroutines, weak tables, `__gc` finalizers, and the standard libraries, verified against PUC-Rio Lua 5.5.1.
- **Ergonomic Go embedding**: typed helpers (`Eval[T]`, `Get[T]`, `Call1[T]`), automatic Go function & struct conversion, `RegisterType`, lazy `SliceView`, `ToRef` / `Scope`, and `ConvertStrict`.
- **Pre-compiled chunks**: compile once into an immutable `*CompiledChunk` and load across concurrent `State` instances.
- **Sandboxing and limits**: `WithLibs(LibSafe)`, step limits, memory limits (`WithMemoryLimit` / `SetMemoryLimit`), timeouts, `context.Context` cancellation, and concurrent `Interrupt`.

## Installation

```sh
go get github.com/corrupt952/oboro
```

Requires Go 1.27 or later.

## Quick Start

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

## Embedding

### Go functions and struct conversion

Regular Go functions, structs (mapped by `lua:"name"` tags or `snake_case`), slices, maps, and `time.Duration` convert automatically. Errors returned by Go functions become Lua errors catchable by `pcall`.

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

For mutable Go references, lazy slices, strict field checks, type registration, and coroutines, see the [Go Reference](https://pkg.go.dev/github.com/corrupt952/oboro) and [`examples/plugin`](examples/plugin).

The plugin uses [`keywords`](keywords) to filter files before running Lua rules. In Go, `keywords.Compile(groups)` takes up to 64 groups of strings (`[][]string`) and returns a matcher and an error. You can share the matcher across goroutines. Bit `i` in the `uint64` returned by `matcher.Match(text)` is set when any string in group `i` occurs in the text. Matching is bytewise and case-sensitive. Empty groups and groups containing an empty string match every input.

### Pre-compiled chunks

Compile Lua source once with `Compile`, `CompileNamed`, or `CompileFile` and load the immutable `*CompiledChunk` into any number of `State` instances concurrently.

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

### Measuring Lua calls

Import [`github.com/corrupt952/oboro/meter`](meter) to measure selected calls from Go. For a loaded `fn`, create `r := &meter.Recorder{Every: 64}`, bind once with `run := meter.Bind(fn, r)`, then call `run(21)`. Use `meter.BindContext(fn, r)` for `run(ctx, 21)`. A nil recorder returns the original `fn.Call` or `fn.CallContext` method value. Only calls through the returned function are measured. Rebind to change recorders.

`r.Stats()` counts all calls and returned errors. Both `Stats()` and `Recent()` are safe to call on a nil recorder. The zero value samples every call. With `Every: 64`, calls 64, 128 and so on are timed. `r.Recent()` copies the last 256 samples in completion order, each with a sequence number, elapsed time and failure flag. Set `Clock` to supply a clock in place of `time.Now`. Use each recorder from one goroutine at a time, including when reading it.

`Emit` runs synchronously after each sample. Set `Emit: meter.Trace` to log `oboro.call` events to an active Go execution trace, including a [flight recorder](meter/meter_test.go). When tracing is disabled, `meter.Trace` is a zero-allocation no-op. The application starts and stops tracing and can take a snapshot with `FlightRecorder.WriteTo`. The events omit Lua arguments, results and error text.

### Inspecting a running call

From a Go callback, use `g := thread.State()` and pass a buffer such as `var frames [8]oboro.Frame` to `n := oboro.Frames(g, frames[:])`. The first `n` entries start with the current Go function at level 0. In a `State.SetHook` callback, level 0 is the function being observed. Stack inspection runs on the calling goroutine and works with `LibSafe`.

Lua frames report the file or label, definition line, current line, zero-based PC and base opcode. Literal chunks appear as `[string]`. Names are best effort, missing lines are zero and Go frames use PC −1. A tail call can replace its caller. Use `oboro.Locals(g, level, buf)` to copy named Lua locals in declaration order. Both functions stop at the length of the destination and return the number written. A copied table still refers to the original object. Clear reused local buffers to release references.

Use `run := meter.BindTrace(fn, r)` and register Go callbacks with `meter.TraceHost(callback, r)` using the same recorder. When Go tracing is active, each sampled call gets an `oboro.lua` task and each wrapped callback gets an `oboro.host` region. The trace logs the start, numeric caller positions and opcodes from the top eight frames, and the reason and best available line for a returned error. Set `Emit: meter.Trace` for completion events. The returned error retains its normal traceback. An error caught by Lua does not count as a failed call.

To compare a caught callback error, a failed call and a successful retry, run the following commands from the repository root. In the trace viewer, open **User-defined tasks** and select `oboro.lua`. Only the second call has an `oboro.failure` event.

```sh
go test -run '^TestTraceHostRecovery$' -trace=oboro.trace ./meter
go tool trace oboro.trace
```

For a short investigation, declare `var h meter.History` and call `h.Record(g)` in your hook. `h.Count()` counts observations, `h.Recent()` copies the last 256 top frames in order, and `h.Stack()` copies up to eight frames from the last observation. Start each investigation with an empty history. These snapshots include names and omit local values. A count hook with interval 1 can distinguish branches on the same line. Hooks change the execution path and can be expensive. At selected boundaries, `meter.TraceMemory(ctx, g)` writes the estimated live bytes to the trace. It skips the `g.UsedMemory()` scan when tracing is disabled.

### Sandboxing and limits

When the VM detects a step limit, timeout or context cancellation, Lua's `pcall` and `xpcall` cannot catch it. Memory limits raise a catchable `ErrMemoryLimit`.

Timeouts are cooperative. A Go callback can wait on `Thread.Context().Done()`. Returning `ctx.Err()` from the callback raises an ordinary error that Lua can catch. If the callback returns normally, the VM also checks for expiry before returning to the host. The `WithTimeout` deadline expires at the exact boundary.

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

### Concurrency

- A single `State` (and any `Value`, `Table`, `Function`, or `Coroutine` from it) must be used by **at most one goroutine at a time** and never shared across States.
- Separate `State` instances may run concurrently in parallel goroutines and share an immutable `*CompiledChunk`.
- `State.Interrupt` is safe to call from another goroutine (catchable); use `CallContext` for uncatchable cancellation.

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

## Standalone CLI

```sh
make build
./lua -e 'print(_VERSION, 6 * 7)'
./lua script.lua a b
./lua -i
```

Supports `-e`, `-l`, `-i`, `-v`, `-E`, and `-W`.

## Differences from PUC-Rio Lua 5.5

- No C API or dynamic C modules (`package.loadlib` returns `nil, msg, "absent"`).
- `string.dump` uses oboro's own bytecode format (incompatible with `luac`).
- Collection is performed by Go's GC; `collectgarbage("count")` is an estimate.
- `pairs` iteration order differs and string hash seeds are randomized per process.
- `^` (floating-point power) can differ in the last ULP on a small fraction of inputs compared to glibc `pow`.
- Recursive Lua call depth hits `stack overflow` earlier than C Lua (~200k frames vs ~500k frames). `C stack overflow` depth matches C Lua.

## Development

```sh
make test           # go test -count=1 ./...
make test-race      # go test -race -short -count=1 ./...
make test-checkptr  # go test -gcflags=all=-d=checkptr -short -count=1 ./...
make diff           # run 160 differential cases against Lua 5.5.1
make lint           # golangci-lint run
make build          # build ./lua CLI
```

[mise](https://mise.jdx.dev) provides `go` and `golangci-lint` at the versions pinned in [`mise.toml`](mise.toml).

## License

MIT License - see [LICENSE](LICENSE) for details.
