# Approach 2: an LLM translates, RescFlow supplies the cleanup plan

These instructions are identical for every LLM (ChatGPT project "rescflow", or a stand-in agent).
Each task folder `tasks/<program>/` holds `main.go` (the Go program) and `analysis.md`
(RescFlow's analysis: for every resource and mutex, its category, plan, and facts; category C
items carry a REVIEW question).

## What to produce

For each program, a Cargo project `<translations>/<program>/` with `Cargo.toml` and
`src/main.rs` (edition 2021) whose binary behaves exactly like the Go program:

- the same stdout, the same exit code, and the same first line of stderr;
- the same order of file opens and closes at the OS level, including when an open or close
  fails, the input file is missing, or no arguments are given;
- for database programs, the same `[db] ...` trace lines, including under injected faults
  (`RF_FAKEDB_FAIL=op:k`, where op is begin, exec, query, commit or rollback).

Run it as `prog <input file> [mode]`, like the Go program.

## Rules

1. **Follow RescFlow's analysis.**
   - Category A or B: implement the plan it names (OWNED_GUARD, TX_GUARD, MUTEX_INNER, ...).
     Release each resource exactly where Go does, and prefer ownership, so that use after close
     does not compile.
   - Category C: keep Go's behaviour exactly (do not fix the bug). Put a `// REVIEW: <question>`
     comment where the analysis raised it, so a person decides.
2. **Database programs:** use the `rescflow_rt` crate (`sql` module), which reproduces Go's
   database/sql over the fakedb driver, trace included. Add it as
   `rescflow_rt = { path = "<absolute path given to you>" }`.
3. **File programs:** use `std::fs` and `rescflow_rt` helpers (`go::open`, `go::close`, guards).
   Do not write `unsafe`.
4. **Plain logic** (strings, formatting, maps, parsing, sorting): translate it so the output is
   byte-for-byte what Go prints, for example Go's `fmt` formatting of values and Go's error
   message texts (`open x: no such file or directory`).
5. **Goroutines:** use `std::thread::scope` (or threads plus join) so the printed output stays
   deterministic, as in Go.
6. If you cannot translate a program faithfully, write `REVIEW.md` in its folder explaining
   why, instead of guessing.

The API of `rescflow_rt` is summarised in `RT_API.md`. The source is `rescflow_rt/src/lib.rs`.
You may compile and run both the Go original and your Rust to compare them.
