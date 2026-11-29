# macOS re-run of the OS-trace checks (rftrace instead of strace)

Machine: macOS 27.2 (Darwin 27.2.0) arm64, go1.26.11 darwin/arm64, rustc/cargo 1.100.1.
The Linux results in `results/` came from go1.26.5 linux/amd64 under `strace`. They are not modified.

## How the tracing works on macOS

`tools/rftrace/librftrace.dylib` (source `tools/rftrace/rftrace.c`, built by `make -C tools/rftrace`)
is loaded with `DYLD_INSERT_LIBRARIES`. Through the `__DATA,__interpose` section it replaces `open`, `openat`,
`close` and `write` in libSystem, plus their `$NOCANCEL` variants. Go binaries on darwin import `_open`, `_close` and
`_write` from libSystem (`nm -u`), and so does Rust std. `rescflow_rt::close` links `close`. So every open and close
of the traced file passes through the interposer. Go and Rust binaries built on this machine are ad-hoc,
linker-signed and have no hardened runtime, so dyld honours the variable. If the library does not load,
`scripts/ostrace.py` raises an error instead of returning an empty trace.

`scripts/ostrace.py` is used by all the scripts. Its `run_traced(binary, args, path, inject=None, ...)` runs strace on
Linux, with the same command lines as before, and rftrace on darwin. Injection specs are the ones in `labels.json`:
- `openat:K:EMFILE` makes the K-th open of the input fail.
- `close:1:EIO` makes the first close of a fd opened on the input fail.

As with strace's `inject=…:error=…`, the injected call is **not executed**. An injected close therefore leaves the fd
open; `tools/rftrace/test_rftrace.py` checks this with `fcntl(F_GETFD)`.

## Reproduce

```sh
source ~/rescflow-tools/env.sh
cd rescflow                                   # project root
make -C tools/rftrace && make -C tools/rftrace test
go build -o /tmp/rescflow ./cmd/rescflow       # any output path
PY=/usr/bin/python3                            # arm64 Python: see "Rosetta" below
$PY scripts/check_traces.py   /tmp/rescflow "$GOROOT" --out-dir=results/macos
$PY scripts/check_traces.py   /tmp/rescflow "$GOROOT" --mutant-fifo --out-dir=results/macos
$PY scripts/check_generated.py /tmp/rescflow "$GOROOT" --out-dir=results/macos --gen-dir=/tmp/rf-generated
$PY scripts/check_rt_ports.py "$GOROOT" --out-dir=results/macos
$PY scripts/run_heldout_go.py "$GOROOT" --out-dir=results/macos
$PY scripts/os_trace.py --goroot "$GOROOT" --out results/macos/os_traces.json      # Rustygo skipped
$PY scripts/final_evaluation.py /tmp/rescflow "$GOROOT" - - \
    --llm-plain results/llm_comparison/plain --llm-guided results/llm_comparison/guided \
    --out-dir=results/macos --gen-dir=/tmp/rf-generated                              # Go2Rust/Rustygo skipped
```
Use `--gen-dir` so that `check_generated.py` and `final_evaluation.py` do not delete and rewrite the committed
`generated/`. `rescflow_rt` has no dependencies, so `cargo build --offline` needs no fetch. Go2Rust and Rustygo are
not installed. Pass `-` for them, and the scripts skip those rows with a message.

## Results vs Linux

| Check | Linux (`results/`) | macOS (this dir) |
|---|---|---|
| `trace_check` benchmarks | MATCH 111 | MATCH 111. The `.txt` and `.json` are byte-identical |
| `trace_check` heldout | MATCH 98, not-covered 2 (H13) | same, byte-identical |
| `trace_check_mutant_fifo` | — | byte-identical to Linux |
| `generated_check` | 71/71, 76/76 | 71/71, 76/76. The `.txt` is byte-identical. In the `.json`, all 1176 compared fields match once the temp-dir path in `stderr1` is normalised |
| `rt_ports_check` | 28/28 | 28/28, identical `.txt` |
| `heldout_go_runs` | 27/27 match labels | 27/27. rc, stdout and stderr are identical for every run |
| `os_traces` (go, go2rust_patched columns) | — | identical to Linux, including stdout interleaving. The Rustygo column is skipped |
| `final_evaluation` with the **committed** analyzer (`committed_analyzer/`) | RescFlow 5/10, 28/28, categories 8/10; LLM plain 59/59; guided 59/59 | identical. The RescFlow, LLM rows and analysis are JSON-equal |
| `final_evaluation` with the **current working-tree** analyzer (top-level files) | — | RescFlow 7/10, 41/41, categories 10/10 |

### Differences and their causes

- **`final_evaluation` RescFlow 7/10 vs 5/10.** This is not a platform effect. The working-tree
  `internal/analysis/*.go` is being changed concurrently: as of 2026-11-28 00:28, the source sha256 prefix is
  `ef23f985…` and `rescflow_rt/src` is `2fc81957…`. With those changes, U03 and U04 are now decided A rather than C,
  and both are generated and identical to Go. The control in `committed_analyzer/` uses the analyzer from git HEAD
  (`cs329_complete_v2/rescflow_s3/rescflow_files/rescflow`), built on this Mac. It reproduces the Linux numbers exactly.
  Note that one intermediate working-tree build, at about 00:17, generated U04 Rust that did not compile (E0382). The
  rebuild at 00:28 compiles it.
- **Go2Rust and Rustygo rows/columns are missing.** The tools are not installed, so the scripts skip them.
- **No injection retries.** strace counts `when=N` per thread, so on Linux injected runs were retried until all
  syscalls came from one thread. For example, `heldout_go_runs.json` H02 `openat:3:EMFILE` needed 2 attempts on Linux.
  rftrace counts per process, which is what that retry loop enforced, so a single run suffices (`attempts` is 1
  everywhere). In 250 extra repeated labelled runs on macOS, every traced call came from a single thread. The self-test
  shows that Go programs issuing opens from 8 OS threads are traced completely.
- **Platform text that did not matter.** errno numbers and Go/Rust messages for EMFILE (24), EIO (5) and ENOENT (2)
  are the same on darwin and Linux. Go opens files with `open(2)` on darwin and with `openat(2)` on Linux; ostrace
  normalises both to `openat`. Files the Go runtime or dyld open are filtered out by the exact-path match, as `-P`
  does on Linux. The temp dir is `/var/folders/...`, which only appears in `stderr1` of missing-file runs, and it is
  the same for Go and Rust.
- **Rosetta.** The default `python3` here, Anaconda, is x86_64 under Rosetta. When it is used, `cargo build` from the
  scripts fails to link with "xcrun: unable to load libxcrun … need 'x86_64'", and every generated program shows
  `compile_failed`. `ostrace.py` prints a warning in that case. Run the scripts with `/usr/bin/python3`, which is
  native arm64. The dylib is built universal (arm64 + x86_64), so it also loads into x86_64 targets.
