# Experiment 1: does RescFlow's Rust behave exactly like the Go?

Small purpose-built programs, sealed test sets, and open-source packages. This is the evaluation
from before the real-code work. The tool was frozen at that point; the checksums are in
`SHA256SUMS_frozen_tool`.

**"Behaves like Go"** means that for the same input, the Rust gives the same printed output and
exit code, the same opens and closes as seen by the operating system, and the same database
calls. This also holds when we force failures: a file that fails to open, a close that fails, or
an injected database error.

## Headline results

| What | Result |
|---|---|
| Runs of RescFlow-generated Rust identical to Go, all program sets | **858 / 858** (transactions 131/131, locks 450/450, sealed 75/75) |
| First sealed set (10 programs): category matches label | 8/10. Both errors were cautious: safe code sent to review. |
| First sealed set: real problems surfaced for review | 3/3 |
| Second sealed set (24 programs): category matches label | 17/24 (3 cautious, 3 picked a plan where the label wanted a documented choice, 1 real miss) |
| Open-source corpus: 26 repos, 159k lines, 198 packages | 198/198 analyzed, no crashes, median 0.3 s per package |
| Audit of 65 findings on the corpus | 15/15 A decisions correct, but only 6 of 15 C decisions were real problems. **3 real data races found** (raft, bbolt). |

## Compared with other tools (first sealed set, 10 programs)

| Tool | Programs identical to Go | Real problems surfaced |
|---|---|---|
| RescFlow | 5/10 (the other 5 sent to review), 28/28 runs | 3/3 |
| Go2Rust, as emitted | 0/10 (doesn't compile) | 0/3 |
| Go2Rust, with 2 patches | 0/10 | 0/3 |
| Rustygo | 10/10 (keeps a garbage collector) | 0/3 |
| LLM, plain prompt | 10/10 (`unsafe` in 10/10 programs) | 0/3 |
| LLM + RescFlow analysis | 10/10 (no `unsafe`, 43% less code) | 3/3, plus 2 false |

On the second sealed set, an LLM got 210/210 runs right with and without RescFlow's analysis. With
the analysis its code was shorter (2,150 vs 3,929 lines) and had no `unsafe` (0 vs 8 files). It
also copied RescFlow's mistakes.

## Where things are

- `docs/final_evaluation.md`: the full sealed-set evaluation and LLM comparison.
- `docs/translation_evaluation.md`: running Go2Rust and Rustygo on the benchmarks.
- `docs/label_review*.md`, `docs/research_register.json`: label reviews and the sources used.
- `results/`: raw outputs. `results/final_evaluation.*` is the first sealed set; `results/v2/` holds
  the transaction, lock, second sealed set, corpus and performance runs.

Main scripts (in `../../tool/`): `scripts/final_evaluation.py`, `eval/differential.py`,
`eval/sealed_eval.py`, `eval/corpus_v2.py`, `eval/perf.py`, `scripts/check_generated.py`.
