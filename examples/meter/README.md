# Measuring and tracing Lua calls

Run [`TestMeasureLua`](measure_test.go) from the repository root. The test calls a Lua function once and logs its sequence number, duration, and failure flag. `-count=1` forces a fresh measurement.

```sh
go test -count=1 -v ./examples/meter
```

## Choose what to record

Bind the loaded function once and call the returned `run` function. Direct calls to `fn` bypass the recorder.

| Binding | Call | Use it to |
| --- | --- | --- |
| `run := meter.Bind(fn, r)` | `run(21)` | Collect counts and sampled timings |
| `run := meter.BindContext(fn, r)` | `run(ctx, 21)` | Pass the caller's context into Lua |
| `run := meter.BindTrace(fn, r)` | `run(ctx, 21)` | Create an `oboro.lua` task per sampled call in an active Go execution trace |

The zero value of `meter.Recorder` and `Every: 1` both time every call. Set `Every: 64` to time calls 64, 128, and so on. `r.Stats()` counts all calls, returned errors, and samples. `r.Recent()` copies up to 256 recent samples in completion order.

Use the recorder from one goroutine at a time, including when reading it. Passing a nil recorder to a binding returns `fn.Call` or `fn.CallContext` directly. Both `Stats` and `Recent` accept a nil receiver. Bind again to change recorders.

The [flight recorder test](../../meter/meter_test.go) sets `Clock` to replace `time.Now` and uses `Emit: meter.Trace` to write `oboro.call` events. `Emit` runs synchronously after each sample. Each event includes the sequence number, elapsed nanoseconds, and failure flag. It omits arguments, results, and error text. With tracing off, `meter.Trace` returns without allocating.

## Trace a Go callback

The [callback recovery test](../../meter/inspect_test.go) wraps a Go function with `meter.TraceHost(callback, r)` and calls Lua through `meter.BindTrace(fn, r)` using the same recorder. Run these commands from the repository root, then open **User-defined tasks** and select `oboro.lua`.

```sh
go test -run '^TestTraceHostRecovery$' -trace=callbacks.trace ./meter
go tool trace callbacks.trace
```

| Call | What happens | Trace |
| --- | --- | --- |
| 1 | Lua catches a missing key with `pcall` and returns normally | `failed=false` |
| 2 | The same error reaches Go | `failed=true` and an `oboro.failure` event with the reason and line |
| 3 | Go supplies the key and Lua returns 42 | `failed=false` |

Each callback runs in an `oboro.host` region. The `oboro.caller` events identify Lua callers among the top eight frames by definition line, current line, program counter (PC), and opcode.

After the three calls, `meter.TraceMemory(ctx, g)` logs the state's estimated live Lua bytes as `oboro.memory`. Samples can miss short-lived peaks. With tracing off, this call skips the `g.UsedMemory()` scan.

## Distinguish branches on one line

The [branch test](../../meter/inspect_test.go) runs `if flag then n = 11 else n = 22 end` with `true`, `false`, and `true`. Compare the three `pcs` lists in the test log. The first and third match. The second follows different instructions on the same line.

```sh
go test -count=1 -v -run '^TestHistoryBranch$' ./meter
```

The test starts each call with an empty `meter.History` and calls `h.Record(g)` from a count hook. An interval of 1 runs the hook on every instruction, so use it for short investigations. `h.Recent()` returns up to 256 top frames in order. `h.Stack()` returns up to eight frames from the latest observation.

Inspect the stack on the goroutine running Lua. From a Go callback, use `g := thread.State()`. Both functions work with `LibSafe` and return the number of entries written to the supplied slice.

- `oboro.Frames(g, buf)` writes `oboro.Frame` values starting at level 0. Level 0 is the current Go callback or, in a `State.SetHook` callback, the observed function.
- `oboro.Locals(g, level, buf)` copies named Lua locals in declaration order. The branch test reads `n` at level 1 from the Go callback. Tables still refer to the original objects. Clear reused buffers to release references.

The PC is the zero-based instruction index within a compiled function. Go frames use PC −1. Literal chunks appear as `[string]`. Names are best effort, and missing lines appear as zero. A tail call can replace its caller.
