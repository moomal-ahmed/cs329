# RescFlow: the tool

A static analysis for Go. It never runs the code it analyzes.

## Build

Requires Go 1.26+ (tested with 1.27.4) and golang.org/x/tools v0.50.0, which `go.mod` pins.

```sh
go build -o rescflow ./cmd/rescflow
(cd rescflow_rt && cargo test)        # the Rust runtime that generated code uses
```

## Use

```sh
./rescflow [flags] <package patterns>
```

| Flag | What it does |
|---|---|
| `-format json` (default) | every resource's decision, plus lock reports, as JSON |
| `-format text` | the same, readable |
| `-format review` | a markdown review report for every category-C resource |
| `-emit-rust DIR` | write a Rust project per program. A and B get Rust; C gets `REVIEW.md` instead. |
| `-C DIR` | resolve the package patterns in another directory |
| `-explain` | print each function's SSA annotated with the analysis state |
| `-traces` | also predict the open/close order of every path (used by `scripts/check_traces.py`) |
| `-hybrid PATH` | hand the plain computation RescFlow can't write to Rustygo at PATH (see `rescflow-hybrid`) |

Resources covered: `os.File`; `database/sql` `Tx`, `Rows` and `Stmt`; and `sync.Mutex` and
`sync.RWMutex`, including which struct fields each mutex guards.

## How it works

1. **Load** the packages with `go/packages` and build SSA. CGO is off; GOOS is tried as linux,
   then darwin, then windows. (`internal/analysis/load.go`)
2. **Track** every acquisition through every path: defers, helpers (with function summaries),
   closures, struct fields and returns. (`analyze.go`, `state.go`, `model.go`)
3. **Locks**: infer which fields each mutex guards, and check every access. (`locks.go`)
4. **Rules** turn each resource's facts into A, B or C. (`rules.go`, documented in `docs/rules.md`)
5. **Output**: Rust from fixed templates (`gen.go`, `gen_locks.go`, `hybrid.go`), or review
   reports (`review.go`).

## Changes for real code (v2–v4, tuned on the dev split only)

- **Per-function lock verdicts.** Each lock report now has a `functions` list. A function is C
  only if a lock problem was found in *that* function. Before, one bad field anywhere made every
  method of the struct C.
- **Interfaces that can't close a resource borrow it.** Passing a file to an `io.Reader`, or to any
  interface with no `Close`/`Commit`/`Rollback` method, is a use, not a hand-off. This also
  applies to library functions outside the analyzed module, and to wrappers like
  `yaml.NewDecoder(f)`.
- **`f.Name()` after `f.Close()`** is no longer a use after close.
- **A field counts as guarded only if most of its accesses hold the lock.** The `…Locked` /
  `…_locked` naming convention means the caller holds the lock.
- **New check:** an acquisition whose error is ignored (`f, _ := os.Create(p)`) goes to review.

## Folders

| Path | What |
|---|---|
| `cmd/rescflow/` | command-line entry point |
| `internal/analysis/` | the analysis, rules and code generation |
| `rescflow_rt/` | Rust runtime library used by generated code |
| `benchmarks/`, `heldout/`, `testdata/` | test programs: development sets, held-out and sealed sets (`testdata/final_unseen`, `sealed_v2`, `sealed_v3`, with checksums), transactions, locks |
| `generated/` | Rust that RescFlow generated for the benchmark sets |
| `scripts/`, `eval/` | the scripts behind every experiment (see each `experiments/*/README.md`) |
| `eval/real_eval.py`, `bugfix_eval.py`, `score_real.py` | the real-code evaluation |
| `corpus/` | the open-source corpus list and builder |
| `models/` | a small executable model of Go's defer semantics |
| `docs/` | design, analysis layer, rules, code generation |

The scripts write to `tool/results/`, which is not committed. The committed results are in
`../experiments/`. The real-code scripts expect the Go toolchain and frozen binaries under
`~/rescflow-tools/` (see the top of `eval/real_eval.py`).
