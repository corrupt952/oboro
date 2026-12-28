# Mutation Testing

A mutation testing tool built with only the Go standard library. Source files are left untouched (mutations are applied via Go `-overlay`).

```sh
go run ./tools/mutate -out /tmp/mut numloop.go                   # all mutants
go run ./tools/mutate -out /tmp/mut -limit 300 table.go call.go  # deterministic sample of 300 per file
go run ./tools/mutate -out /tmp/mut2 -again /tmp/mut table.go    # rerun previously survived mutants
go run ./tools/mutate -list vm.go                                # list mutant count only
```

- All mutants for a file are compiled in a single build and activated individually via the `OBORO_MUTANT` environment variable.
- Mutation kinds: fixed true/false conditions, dropping one side of `&&`/`||`, comparison boundaries, constant `+/- 1`, operator swaps, unary/binary sign flips, and removal of assignments, calls, `return`, `break`, `continue`, and `defer`.
- Each mutant runs only tests covering that line (`go test`, `testdata/diff`, and conformance tests), ordered fastest/highest-kill first, stopping once total time exceeds `-sum` (10s). Tests matching `-focus REGEX` run first. Any survivor with non-zero `skipped` should be rechecked with higher `-sum` or `-focus`.
- Results are written as per-file `.jsonl` with `status`: `killed`, `survived`, `uncovered`, or `equivalent` (listed in `known.txt`).
- Only add entries to `known.txt` after verifying equivalence one by one with a rationale; overly broad patterns hide real gaps.
- Pure performance regressions are not detected by mutation testing.
