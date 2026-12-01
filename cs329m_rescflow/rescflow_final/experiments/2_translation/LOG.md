# Hybrid RescFlow: work log

Goal: RescFlow translates everything that touches a resource or lock; a generic translator handles
the plain computation RescFlow has no model for. Approach 1 uses Rustygo as the generic translator;
approach 2 uses ChatGPT. Each entry says what was tried, why, and what happened.

Code: `hybrid/rescflow/` (a copy of `rescflow_final/rescflow/`, so the evaluated version stays frozen).
Baseline for every comparison: the same source without `-hybrid` (the copy is the post-hoc version
of the tool, which already supports more than the version frozen for the sealed evaluation).

## 0. Setup and feasibility (Rustygo)

- Installed Rustygo at the commit the team's baseline used (cf2f583, MIT), built with Go 1.26.11.
- **Finding 1:** on macOS Rustygo compiles the language but not packages that reach the kernel;
  any `fmt` import pulls in `os` and fails to build.
- **Finding 2:** emitting for `GOOS=linux` and compiling the Rust natively on macOS works for pure
  computation (`fmt.Sprintf`, `fmt.Errorf`, `strings`, `sort`, `strconv`, `errors` all correct),
  because Rustygo's Linux syscall layer sits on Rust std.
- **Finding 3 (safety):** with that trick, real I/O (writing stdout through `os`, creating a file)
  *silently does nothing* and the program exits 0. So Rustygo may only ever receive pure
  computation. The hybrid enforces this with a deny-list (os, io, bufio, net, database/sql, sync,
  time, math/rand, context, runtime, reflect, fmt.Print*/Fprint*/Scan*, filepath.Walk/Glob/Abs,
  errors.Is/As/Unwrap).
- **Finding 4:** Rust can call Rustygo-compiled Go directly (exported `pub fn`), and the shims run on
  the ordinary Rust thread without Rustygo's scheduler. Prototype round-trip correct.

## 1. Design v0

- Bridge: values cross as bytes (codec in `rescflow_rt::rg` and Go package `rgshim`), copied in
  and out of Rustygo's garbage-collected heap at the call. Bridge types: int, bool, string,
  error (as its message), []string, []int.
- Call-site bridging: a call RescFlow has no model for (std-library function, builtin
  append/copy/min/max/make, or a bridged helper) becomes a per-call Go shim when all argument and
  result types are bridge types and the callee is pure. Slices passed as variables are copied back
  after the call (so `sort.Strings(xs)` mutates `xs` as in Go).
- Function bridging: a pure helper of the program (no resource, lock, goroutine, channel,
  package-level variable; bridge-typed signature) that RescFlow cannot translate natively is
  compiled by Rustygo whole. RescFlow tries native translation first (idiomatic Rust preferred).
- Programs are copied into a Go module (`package main` -> `package prog`, `init` disabled so
  side effects happen once, on the RescFlow side); a generated `main` keeps the shims reachable.
- Files: `internal/analysis/hybrid.go` (new), hooks in `gen.go` (call fallbacks, file(), driver),
  flags `-hybrid <rustygo>` and `-hybrid-goroot`, wrapper `rescflow-hybrid`.

## 2. Result v0 on sealed_v2 (development set from here on)

- Baseline (same source, no `-hybrid`) and hybrid v0 were identical: 6/24 translated, 90/90 runs
  identical to Go. Reason: sealed_v2's blockers are almost all *resource* operations (temp files,
  io.Copy, bufio.Scanner, Rows iteration) which can never be bridged (Rustygo must not do I/O).
- Decision: (a) RescFlow needs native models for those resource operations in any design;
  (b) the hybrid must be judged on programs that look like real code (plain logic mixed with
  cleanup). An independent agent was asked to write sealed_v3: 30 programs adapted from real
  functions drawn from the new sample (`sealed_v3_sources.json`, seed 3291, 10 per group). I do not
  look at sealed_v3 until tuning is frozen.

## 3. Tuning step 1 (developed on sealed_v2, benchmarks, heldout, tx, locks)

Native RescFlow models (help both baseline and hybrid; resource operations must be native):
- database/sql `Query` on tx and db, `Rows.Next/Scan/Err/Close`, with database/sql's real
  behaviour checked against Go first: two rows from fakedb, auto-close after the last row,
  Commit/Rollback close open rows first ("rows closed" before "commit"), then `Err` = "context
  canceled"; `Scan` before `Next` and wrong destination counts give Go's exact errors.
- files: `os.Create`, `os.OpenFile` (flags passed as Go's constant, mapped per OS), `os.Remove`,
  `f.WriteString`, `f.Write([]byte(s))`, `f.Sync`, `io.Copy` between files, `fmt.Fprintln(f, ...)`,
  `bufio.Scanner` (Scan/Text/Err), `FileInfo.Size/IsDir`.
- syntax: conversions (`T(nil)` = zero value, representation-preserving conversions), assignment
  to a slice element.
Hybrid only:
- `fmt.Fprintf(f, ...)`: Rustygo formats (fmt.Sprintf), RescFlow writes natively.

Generation on sealed_v2 after step 1: baseline 9 of the 13 non-review programs generate, hybrid 12
(S02 errors.New, S17 append + fmt.Sprintf, S18 fmt.Sprintf bridged). Differential results below.

Step-1 differential on sealed_v2 (binary rebuilt mid-run, so re-measured in step 2):
baseline 8/24 match Go (135/135 runs); hybrid 9/24 match (S02 via bridged errors.New), but
**S17 ran and failed** (1/28 runs): "a scoped thread panicked".

## 4. Tuning step 2

- **Bug found (hybrid):** S17 calls the bridge (fmt.Sprintf) from goroutines. Rustygo's runtime is
  bound to the thread that started it; calls from other threads panic. It failed loudly (exit 2),
  not silently. Fix: every bridge call now runs on one dedicated bridge thread (channel of encoded
  bytes in, encoded bytes out). This also makes bridging inside goroutines work.
- **Native fix:** S07 never compiled (both versions): a file opened inside an `if` with a
  conditional `defer` close — the generated RefCell lived in the block while the guard lived to
  function exit. Captured cells declared in a nested block (not a loop) are now declared at
  function scope before the guard. S07 then ran correctly in all modes (close order B then A).
- **Native:** `append` translated natively (push/extend on a copy), so the bridge is only used for
  the long tail.
- **Native (safety):** a write to a slice element inside a goroutine is refused (S18 had produced
  Rust that did not compile: Go allows disjoint writes from several goroutines; safe Rust needs a
  different shape).

## 5. Sealed set v3 received

- 30 programs (file 10, db 10, lock 10) written by an independent agent from real functions;
  expected categories file 7A/1B/2C, db 9A/1B/0C, lock 8A/1B/1C. Fingerprint of SEAL.txt saved
  in `sealed_v3_SEAL.sha256` at %Y-%m-%d %H:%M; not opened or run until tuning is frozen.

## 6. Tuning step 3

- **Native fix:** S07 still differed in 1/46 runs in both versions (second open fails under OS fault
  injection): Go's named result `err` was shadowed by an inner `b, err :=`, and the generated
  `return err` assigned to the inner variable. Named results now get a distinct Rust name.
- **Bug found (hybrid build):** in a shared Cargo target directory, two hybrid programs linked each
  other's Rustygo crates (S17 called S02's shim and panicked decoding the reply). Cause: Cargo
  hashes path dependencies by their path relative to the package, and every program used
  `rg/emit/go_bN`. Fix: per-program folder `rg/emit_<program>/`.
- sealed_v2 after step 3: **baseline 9/24 match Go (181/181 runs); hybrid 11/24 (254/254 runs)**;
  no generated program differs from Go. Other development sets unchanged and all identical
  (benchmarks 15/20, heldout 12/14, final_unseen 8/10, tx 7/10, locks 5/12, same in both modes).
- Next: a development set that looks like real code (dev_v3), adapted by an independent agent from
  the sample's *development* split (`dev_v3_sources.json`, seed 3292, 4 per group), so tuning on
  realistic code never touches sealed_v3.

## 7. Tuning step 4 (native language coverage)

- The generator had no `for ... range`, no `switch`, and no maps; real code uses all three
  constantly (the bridge can compile pure helpers that use them, but not cleanup functions).
  Added natively: range over slices, maps and integers (with break/continue); expression and
  tagless `switch` as an if-chain inside a labeled block (Go's `break` leaves the switch;
  `fallthrough` refused; a resource moved inside a case is refused); maps as HashMap (literals,
  make, read with zero default, comma-ok, write, `+=`, `++`, delete, len).
- Checked with a self-written feature program (devfeat/F01): 32/32 runs identical to Go.
- Regression run (s5): every development set unchanged and all runs identical in both modes.

## 8. Realistic development set (dev_v3) and the ceiling of the Rustygo design

- dev_v3: 12 programs adapted by an independent agent from the sample's development split
  (labels 8 A, 4 B, 0 C).
- Robustness fixes found on it (native, pre-existing): a package-level `const` crashed the
  generator and the crash aborted every other program in the batch. Constants are now skipped
  (their values are inlined), and a generator crash marks only that program unsupported.
- **Result: 0 of the 8 A programs generate, in either mode.** Each program hits 5-15 distinct
  features outside RescFlow's native subset: named non-struct types, interfaces, float64, []byte,
  package variables with initializers, struct pointers in expressions, method calls on fields,
  channels, sql.NullString, database/sql/driver interfaces, os.ReadFile/MkdirAll/Readlink/WriteFile,
  net/http. The bridge removed only call-level blockers (fmt.Errorf, filepath.Clean); it cannot
  remove type-level ones, because values crossing the bridge must have bridge types, and sharing
  arbitrary types would mean RescFlow generating Rustygo's own representation (becoming Rustygo).
- The analysis also sent 4 programs to review (D02, D05, D10, D12) that the labels mark A/B:
  false alarms on real code.
- Conclusion: the Rustygo hybrid improves coverage on small purpose-written programs (sealed_v2:
  9 -> 11 of 24, all correct) but its ceiling on real code is RescFlow's native subset. Decision:
  freeze, measure on sealed_v3, then try approach 2 (an LLM translates; RescFlow supplies the
  cleanup plan and the checks).

## 9. Final measurement of approach 1 on sealed_v3 (unsealed 2026-11-29 00:50, seal intact)

Frozen tool: `rescflow/results/FROZEN_hybrid.txt`.
- **Translation: 0/30 in both modes** (baseline and hybrid): 7 sent to review, 23 unsupported.
- **Analysis categories vs labels: 20/30** (file 8/10, db 6/10, lock 6/10); 7 conservative errors,
  3 unsafe ones (V04's real temp-file leak judged A; V06 and V11, labeled B, judged A).
- **What the bridge did:** blocker instances 511 -> 403 (21% fewer); call-level blockers
  208 -> 102 (half). Every program still had >= 5 blockers (types: context.Context, byte,
  interface{}, int32, sql.NullString, time.Time, pointers; expressions; os.ReadFile/WriteFile).
- Verdict: on real-looking code the Rustygo hybrid is limited by RescFlow's native subset, not by
  the bridge. It works and is correct where it applies (sealed_v2 9 -> 11/24, all runs identical).

## 10. Approach 2: LLM translates, RescFlow supplies the cleanup plan

- **ChatGPT step blocked:** Claude in Chrome was not connected at any retry (4 tries over several
  hours), so ChatGPT could not be driven. Everything it needs is prepared in `llm/`:
  `INSTRUCTIONS.md` (identical for any LLM), `RT_API.md` (runtime API generated from the crate),
  and `tasks/<program>/{main.go, analysis.md}` for the 30 sealed_v3 programs. To run it: create a
  ChatGPT project "rescflow", add INSTRUCTIONS.md and RT_API.md as project files, paste one task
  per chat, save each answer to `llm/chatgpt_guided/<program>/`, then evaluate with
  `eval/translations_diff.py` (same as below).
- **Stand-in run so the approach is measured now:** the same pipeline with Claude agents as the
  LLM (3 agents: file, db, lock; 10 programs each; told not to read labels or results), writing
  to `llm/claude_guided/`. This is NOT ChatGPT; results are labeled as Claude.

## 11. Result of approach 2 (Claude stand-in) on sealed_v3

- Independent check with `eval/translations_diff.py`: **30/30 compiled, 30/30 identical to Go,
  408/408 runs** (stdout, exit code, first stderr line, OS open/close order of the input file,
  fakedb faults). 8,985 lines of Rust, 0 files with `unsafe`, 7 programs with REVIEW markers.
- REVIEW markers vs labels: real problems flagged in V01 and V25; V04's real leak NOT flagged
  (RescFlow judged it A, and the LLM followed); markers on 5 programs labeled A/B (inherited
  RescFlow false alarms).
- Caveats: few runs for some file programs (3-5); OS trace covers the input file only (V01 opens
  the directory twice, unchecked); hand-written JSON/SHA-256/time/format stand-ins validated only
  on these inputs; one model, one run; Claude, not ChatGPT.
- Summary and recommendation: `RESULTS.md`.
