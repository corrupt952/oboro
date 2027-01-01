# Running Lua lint rules from Go

From the repository root, run the [color rule](no_hardcoded_color.lua) against two Swift snippets embedded in [main.go](main.go).

```sh
go run ./examples/plugin
```

The rule allows `Color.clear` and reports two other colors. The program exits with status 1 when it finds violations.

```text
View.swift:1:14: Use a design-system color token instead of `Color.red`. [no-hardcoded-color]
View.swift:3:12: Use a design-system color token instead of `UIColor.systemBlue`. [no-hardcoded-color]
```

## How Go runs a rule

1. Go registers `norm` in a state with `LibSafe`, a two-second timeout, and a 64 MiB memory limit.
2. Lua calls `norm { ... }`. oboro converts the table into a Go `Norm` struct, including the Lua functions.
3. Go calls `setup` once per rule when present, then passes its result to `check(file, state)` for each matching file.
4. Lua calls `file:exprs("member")` to inspect expressions and `file:report` to send findings back to Go.

## Reuse setup across files

The color rule turns `options.types` into a lookup table in `setup`. Both files share that table, so `check` can look up `state.types[base.name]` for each member expression. Keep file-specific data local to `check` and rebuild the table when the options change.

This example runs in one VM. For parallel checks, [compile the rule once](../../README.md#pre-compiled-chunks) and load the chunk into each worker's own `State`. Run registration and setup inside each worker so the callbacks and tables stay in the VM that created them.

## Filter files by keyword

The built-in rule checks `file.text` in Lua. To skip files in Go before calling `check`, copy the rule to `color.lua` and add this field inside `norm { ... }`.

```lua
keywords = { "Color" },
```

```sh
go run ./examples/plugin color.lua
```

The command loads `color.lua` and checks the same two snippets. The substring `Color` matches both `Color` and `UIColor` in `View.swift`. Go skips `Theme.swift` and the rule reports the same two findings.

Use this filter only if every possible violation contains a keyword. For example, if you add `Tint` to `options.types`, add `"Tint"` to the keywords too. Otherwise Go would skip a file containing only `Tint.red`.

The host uses [`keywords.Compile`](../../keywords/example_test.go) to process up to 64 rules per batch. Each rule supplies one group of strings. `Match` sets bit `i` when any string in group `i` occurs in the file. Matching is bytewise and case-sensitive. An omitted group, an empty group, or a group containing `""` matches every file.

Run `go test ./examples/plugin` to check [filtering and rule order across batches](keywords_test.go).
