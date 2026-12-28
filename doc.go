// Package oboro implements a Lua 5.5 interpreter in pure Go with zero external
// dependencies and no cgo.
//
// Create an isolated VM with [New], run Lua code with [State.DoString] or
// [Eval], and release resources (running pending __gc finalizers) with
// [State.Close]:
//
//	g := oboro.New()
//	defer g.Close()
//	sum, err := oboro.Eval[int](g, "local a, b = ...; return a + b", 1, 2)
//
// # Pre-compiled Chunks
//
// Use [Compile], [CompileNamed], or [CompileFile] to compile Lua source once
// into an immutable [*CompiledChunk] that can be safely loaded into multiple
// concurrent States with [State.LoadChunk] or [State.LoadChunkEnv].
//
// # Sandboxing and Limits
//
// Untrusted scripts can be restricted with [WithLibs]([LibSafe]),
// [WithStepLimit], [WithMemoryLimit], [State.SetMemoryLimit], [WithTimeout],
// [WithContext], and [State.CallContext]. Step, timeout, and context limits
// cannot be caught by Lua's pcall or xpcall.
//
// # Concurrency
//
// A [State] (and any [Value], [Table], [Function], or [Coroutine] obtained from
// it) is not safe for concurrent use by multiple goroutines, except for
// [State.Interrupt], and must never be shared across States. Independent States
// may run concurrently in parallel goroutines.
package oboro
