# Two ways to give RescFlow more vocabulary: results

*2026-11-29. The step-by-step log, with every bug found and every fix, is `LOG.md`. The code is in
`../../tool/` (`internal/analysis/hybrid.go`, `rescflow-hybrid`, `eval/sealed_eval.py`, `eval/sealed_eval_v3.py`).
Raw results are in `results/`; the LLM tasks, instructions and translations are in `llm/`.*

## The question

RescFlow translates cleanup (files, database transactions, locks) correctly, but it refuses most
programs because its code writer knows too little Go. Can a general-purpose translator handle
the ordinary code while RescFlow handles the cleanup?

- **Approach 1:** Rustygo (a Go→Rust compiler) handles the ordinary code; RescFlow writes the
  cleanup.
- **Approach 2:** an LLM translates the whole program, following RescFlow's cleanup plan, and
  RescFlow's tests check the result. You asked for ChatGPT here. Chrome was not connected at any
  of four tries, so I ran the identical pipeline with Claude agents as a stand-in. Everything
  ChatGPT needs is ready in `llm/`.

## Test sets

- **sealed_v2:** 24 small programs written for testing (used for development, since it was
  already opened).
- **sealed_v3:** 30 programs adapted from **real functions** drawn from the new sample, 10 each
  for files, databases and locks. An independent agent wrote and labeled them and sealed them
  with checksums. They were opened only after the tool was frozen, and the seal checked intact.
- Development sets used for tuning: benchmarks, held-out, final_unseen, tx, locks, dev_v3 (12
  real-code programs from the sample's development split).

## Results

| Approach | sealed_v2 (small, written for testing) | sealed_v3 (adapted from real code) |
|---|---|---|
| RescFlow alone, after tuning | 9/24 translated, all 181 runs identical to Go | **0/30** |
| RescFlow + Rustygo | 11/24, all 254 runs identical | **0/30** |
| LLM (Claude stand-in) + RescFlow plan | earlier study: 24/24 | **30/30 compiled, all 408 runs identical to Go, no `unsafe`** |
| ChatGPT + RescFlow plan | not run (Chrome not connected) | not run |

"Translated" means the Rust compiled and behaved like Go on every test run, including forced
failures: files that fail to open or close, and injected database errors.

### Approach 1 (Rustygo): works, but cannot reach real code

- **It works where it applies.** On sealed_v2 it took RescFlow from 9 to 11 of 24, with every run
  identical to Go. The bridge sends plain calls such as `fmt.Sprintf`, `fmt.Errorf`,
  `errors.New`, `strings.*` and helper functions to Rustygo, and it handles goroutines.
- **On real code it removes half the blockers but finishes no program.** Across the 30 sealed
  programs, blockers that are calls fell from 208 to 102 and all blockers from 511 to 403. Every
  program still had at least 5 left: types RescFlow cannot represent (`context.Context`, `byte`,
  `interface{}`, `int32`, `sql.NullString`, `time.Time`, pointers), expressions, and file
  operations like `os.ReadFile`.
- **Why it hits a ceiling:** values crossing between the two halves must be simple (numbers,
  strings, lists of them, errors). Passing real types across would mean RescFlow producing
  Rustygo's own data layout, which amounts to becoming Rustygo.
- **Platform limit:** on macOS Rustygo cannot do real I/O. I/O silently does nothing, so the
  hybrid only ever gives it pure computation. Its own docs confirm the macOS gap.

### Approach 2 (LLM + RescFlow): works on real code, with caveats

- **30/30 programs were translated and matched Go on all 408 runs**, checked independently with
  RescFlow's differential harness, including database fault injection. The Rust totals 8,985
  lines, with no `unsafe`.
- **RescFlow's plan reached the code.** Review comments sit where RescFlow raised questions, and
  database transactions and mutex-protected data follow its plans.
- **RescFlow's mistakes reached the code too:**
  - **missed problem:** V04 has a real temp-file leak that RescFlow judged safe. The LLM kept the
    leak, as instructed, and **did not flag it**.
  - **false alarms:** 5 programs got review comments where the labels say the code is fine (V16,
    V19, V24, V27, V28).
  - **net:** RescFlow's categories matched the labels on 20/30 programs, flagging 2 of the 3 real
    problems (V01, V25), with 7 over-cautious calls and 3 in the dangerous direction.
- **Caveats:**
  - Some programs got only 3 to 5 test runs.
  - The OS trace follows only the input file, so V01's extra directory open is not checked.
  - The LLM hand-wrote small stand-ins (JSON, SHA-256, time parsing, Go formatting) that are
    proven only on these programs' inputs.
  - The LLM could run the Go original.
  - One model, one run, and it is Claude rather than ChatGPT.

## What changed in RescFlow along the way (usable by any approach)

- **New runtime models**, each checked against real Go:
  - database result sets (`Query`, `Rows`), including Go's close-before-commit behaviour;
  - more file operations: `Create`, `OpenFile`, `Remove`, `WriteString`, `Sync`, `io.Copy`,
    `bufio.Scanner`, `FileInfo.Size`.
- **New language support:** `for … range`, `switch`, maps, `append`, conversions, and writing
  into a slice element.
- **Bugs fixed:**
  - a wrong result: a named result shadowed by an inner `err`;
  - a compile failure: a conditional `defer` inside a block;
  - a crash on package-level `const` that also aborted the whole batch;
  - two hybrid build bugs: Rustygo is bound to one thread, and Cargo artifacts were shared
    between programs.
- **Regression check:** every development set re-run after each step, with no regressions.

## Recommendation

1. **Go with approach 2: the LLM translates, RescFlow plans and checks.** It is the only
   approach that reached real code. RescFlow's value moves from writing Rust to (a) the cleanup
   plan and review questions and (b) checking the result under forced failures.
2. **Improve RescFlow's analysis next.** Its errors carry straight into the LLM's output (the
   missed V04 leak, and the 5 false alarms).
3. **Measure what RescFlow adds.** Run a plain LLM with no RescFlow plan on sealed_v3, and run
   ChatGPT with the prepared bundle.
4. **Strengthen the checks.** Add more runs per program, trace every file (not only the input),
   and run the sampled real projects' own tests in a sandbox.
