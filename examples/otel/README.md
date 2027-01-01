# Tracing Lua calls with OpenTelemetry

Run the example from the repository root to print a pricing request trace locally. The example uses your local checkout of oboro and keeps its OpenTelemetry dependencies in a [separate Go module](go.mod).

```sh
go -C examples/otel run .
```

## Reading the trace

The request previews a price, then calculates the total with tax. The base price is initially missing. Follow the three Lua spans in order.

| Lua span | What happened | What to look for |
| --- | --- | --- |
| `pricing.preview` | Lua catches the failed base price lookup with `pcall`. | The child `lookup.base_price` reports an error. The preview records `lua.pcall.caught` and returns normally. |
| `pricing.calculate` · attempt 1 | The same lookup fails and the error reaches Go. | Both the lookup and the calculation report an error. No tax lookup runs. |
| `pricing.calculate` · attempt 2 | Go fills in the missing price and retries the same calculation. | The `pricing.retry` event marks the retry. A span link points to attempt 1. Both `lookup.base_price` and `lookup.tax` succeed. |

### Distinguishing two calls on one line

Line 3 of the `pricing` chunk calls the same Go function twice.

```lua
local base, tax = lookup("base"), lookup("tax")
```

Both lookups have `lua.source=pricing`, `lua.line=3` and `lua.op=CALL`. The base price lookup has the same `lua.pc` on both attempts. The tax lookup has a different one. This program counter is the zero-based instruction index within a compiled function. Compare it within the same build and function because changes to the code can move instructions.

## Instrument your own calls

In [lua.go](lua.go), `meter.BindContext` passes the active span's context into Lua. The registered Go callback receives that context as its first argument and starts a child span. For recording spans, `recordCaller` walks `oboro.Frames` to find the nearest Lua caller, even across `pcall`, and records its source label, line, PC and opcode.

The application supplies the operation names, events and retry link. This preview returns the result of `pcall` directly, so Go can check its success flag before adding `lua.pcall.caught`. For scripts that handle errors internally, report the catch explicitly from the handler. Use a fixed set of span names to keep user input out of traces.

With `Every: 1`, `Recorder.Emit` runs on every completed call. It records the sequence number and elapsed nanoseconds on the active Lua span and marks returned errors. The sample omits argument values and results.

Reuse your application's tracer and request context when adapting this code. [main.go](main.go) keeps all eight spans in memory so the example can print them together. For a long-running service, use your application's span processor and sampling policy.

## Export to a local collector

With an OTLP/HTTP receiver listening on port 4318, run the following from the repository root. Search for the printed `trace_id` in your trace viewer.

```sh
OTEL_SERVICE_NAME=oboro-example \
OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces \
go -C examples/otel run . -otlp
```

The `-otlp` flag enables the [OpenTelemetry HTTP exporter](https://pkg.go.dev/go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp). Run `go -C examples/otel test ./...` to check span relationships, statuses, attributes, events and the retry link locally.
