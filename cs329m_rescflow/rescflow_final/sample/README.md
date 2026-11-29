# RescFlow evaluation sample

A sample of real Go code for evaluating any Go→Rust tool that targets resource cleanup (files,
database transactions and result sets, mutex locks). Built 2026-11-28/29 by the scripts in this
folder; every draw uses a fixed seed (329 unless noted), so re-running the scripts gives the same
sample.

## What is in it

| Part | Size | What it measures | File |
|---|---|---|---|
| Function sample | 465 functions | analysis accuracy (does the tool label each resource/lock correctly?) | `sample_functions.json`, label sheet `function_labels.csv` |
| Package sample | 39 projects | end-to-end translation (does the translated project pass its own tests?) | `sample_packages.json` |
| Bug-fix pairs | 120 pairs | catching real bugs without false alarms (buggy vs fixed commit) | `bugfix_pairs.json`, label sheet `bugfix_labels.csv` |
| GoBench (reference) | 185 bugs | real Go concurrency bugs with published labels | [timmyyuan/gobench](https://github.com/timmyyuan/gobench) (not copied here: no license) |

Function sample, by split and group (file / db / lock):

| Split | Functions | Drawn from |
|---|---|---|
| main test | 100 / 100 / 100 | 1,660 / 609 / 10,175 candidate functions in 171 / 40 / 201 repos |
| main dev | 25 / 25 / 25 | separate repos (20% of repos, assigned by hash) |
| fresh test | 30 / 30 / 30 | repos created after 2026-07-01 (post LLM-cutoff code) |

At most 4 functions per repo per group, so no single project dominates.

Package sample (each builds with `go build ./...` and its tests compile, at a pinned commit):

| Split | db | lock | file |
|---|---|---|---|
| main test | 8 (of 11 tried) | 8 (of 11) | 8 (of 15) |
| fresh test | 2 | 2 | 2 |
| main dev | 3 | 3 | 3 |

Bug-fix pairs: 40 per group (32 test, 8 dev), from 5,064 candidate pull requests in 105 repos.
66 of the 120 were merged after 2026-07-01.

## How it was drawn

1. **Population** (`build_frame.py`): every Go repository on GitHub with at least 200 stars, pushed
   between 2025-11-28 and 2026-11-28, not archived, not a fork, under a permissive license (MIT,
   Apache-2.0, BSD-2/3, ISC, MPL-2.0). That gives 5,957 repos (`frame_main.json`). A separate fresh
   frame holds repos created on or after 2026-07-01 with at least 50 stars: 619 repos
   (`frame_fresh.json`).
2. **Eligibility** (`scan_repos.py`, `funcscan/`). Repos were walked in a seeded random order and
   each was shallow-cloned at a pinned commit. A repo is eligible if:
   - it is at most 300 MB;
   - it has `go.mod` at the root;
   - it has test files;
   - it has 500 to 300,000 lines of non-test Go;
   - it has at least one function that opens a file, uses `database/sql`, or takes a lock.

   427 main repos were scanned (296 eligible) and 99 fresh repos (78 eligible).
3. **Function draw** (`draw_sample.py`): a seeded shuffle within each group and split.
4. **Package draw** (`draw_sample.py`): seeded order. A candidate needs at least 3 functions of its
   group, and is accepted only if it builds and its tests compile with Go 1.27.4. Tests are
   compiled with `go test -exec /usr/bin/true`, which builds the test binaries but never runs them,
   because third-party tests should run in a sandbox. Every rejection is recorded with its reason.
5. **Bug-fix pairs** (`mine_bugfixes.py`): merged PRs whose titles match fixed phrases such as "fd
   leak", "close rows", "missing rollback" or "missing unlock". A PR is kept if:
   - its repo has at least 200 stars and a permissive license;
   - it changes 1 to 5 non-test `.go` files and at most 200 lines.

   The buggy commit is the first parent of the merge; the fixed commit is the merge itself.

## How it meets the checklist

| Criterion | Status |
|---|---|
| Real code, not written by us | yes, all parts |
| Population defined; drawn by a fixed rule before running any tool | yes (scripts + seeds) |
| Contains the target (resources/locks) | yes (eligibility rule E5; groups) |
| Hard paths (errors, early returns, defer, goroutines) | present in real code; not separately stratified |
| Correct and buggy code with known answers | bug-fix pairs + GoBench; function labels **not yet done** |
| All resource types with quotas | yes: file / db / lock quotas everywhere |
| Diverse | 296 repos across domains; per-repo caps |
| Several levels (function, package, program) | function + package; whole programs = the 39 projects' binaries |
| ~100 items per reported group | yes for functions (100/group); packages 8-10/group (end-to-end is expensive) |
| Labeled independently, labels before tool output | **to do**: two people fill `function_labels.csv` and `bugfix_labels.csv` |
| Runnable with tests / under failures | packages build and tests compile; running them is part of the evaluation (sandbox) |
| Dev and test kept apart | yes (hash-assigned repos; dev splits everywhere) |
| Post-cutoff code for LLM fairness | yes (fresh splits; 66 post-cutoff bug fixes) |
| Usable by every tool | yes: pinned commits and plain JSON |
| Reproducible | yes: pinned commits, scripts, seeds |

## Limitations

- **Labels:** none exist yet for the functions or the bug-fix pairs, so every bug-fix pair is a
  *candidate*. Two people should label independently, before seeing any tool's output.
- **Function finding:** `funcscan` is syntactic (no type checking). It was used only to build the
  sampling frame, never as ground truth.
- **Database tests:** many database projects need a live database to run their tests. The package
  check only proves that they build and that their tests compile.
- **Bug-fix search recency:** GitHub's search returns at most 1,000 results per query, newest
  first, so the lock pairs lean recent.
- **Fresh frame:** it contains many young, possibly AI-generated repositories.
- **GoBench license:** GoBench declares no license, so use it by reference only and do not
  redistribute it.
- **Coverage:** repos larger than 300 MB or 300,000 lines are out of scope.
