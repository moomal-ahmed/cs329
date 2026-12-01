# Experiment 3: RescFlow on real GitHub code

## Setup

- **Sample** (see `../../sample/`): 465 real Go functions that use files, databases or locks, and
  120 merged pull requests that fixed a cleanup bug (plus a few that weren't cleanup bugs, as a
  control). Two independent labelers marked each function A, B or C, and agreed 97% of the time.
  Disagreements were settled; 13 function rows and 11 bug-fix rows carry a *proposed*
  settlement that still needs a human OK.
- **Splits:**
  - **main/dev** (75 functions, 24 bug fixes) is the only data used to tune the tool.
  - **main/test** (300 functions) and **fresh/test** (90 functions from repos created recently)
    are held out, along with the 96 test bug fixes. They were scored once, with the frozen
    improved tool.
- **Tools:** `baseline` is RescFlow as it stood after experiment 1. `v4` is the improved tool
  (`../../tool/`, changes listed in its README).
- **Judging:** a function's category is the worst category among the RescFlow decisions and lock
  reports attributed to it. On a bug fix, a *flag* means category C on a function the PR changed,
  checked at the buggy commit and again at the fixed commit.

## Results: functions

| | Original (baseline) | Improved (v4) |
|---|---|---|
| main/dev: category matches label | 33/70 (47%) | 51/70 (72%) |
| main/dev: false alarms | 23/60 | 7/60 |
| **main/test: category matches label** | 142/257 (55%) | **198/257 (77%)** |
| **fresh/test: category matches label** | 46/89 (51%) | **72/89 (80%)** |
| Test sets: false alarms (correct code flagged) | 101/305 (33%) | **37/305 (12%)** |
| Test sets: lock false alarms | 52/111 | **7/111** |
| Test sets: real problems caught | **26/31** | 23/31 |

Scoring only the rows where both labelers agreed gives nearly the same numbers
(`score_agreed.txt`).

**The cost.** On fresh/test, v4 missed 3 problems the baseline caught:
- **Two harmless double closes** (whip): `sql.Rows` closed twice. The baseline flagged them only
  for an unrelated reason, an interface call, which v4 correctly treats as a borrow. RescFlow
  has no double-close check for `Rows`. One labeler called both of these A, so they are among the
  proposed settlements.
- **One real data race** (devvm `rotating.Close`): v4 now attributes the race to `rotating.open`,
  not to the labeled function.

**Not analyzed:** 49 functions failed to load. In 28, a dependency failed to type-check; in 17,
the type errors came from CGO being off or from platform-specific code; 3 had empty
`//go:embed` patterns; 1 timed out.

## Results: bug fixes

| | Original | Improved |
|---|---|---|
| dev: real bugs flagged at the buggy commit (of 13 analyzed) | 6 | (not run on dev) |
| dev: flag that also disappears after the fix | 1 | |
| **test: real bugs analyzed** (of 64; 13 failed to load) | 51 | 51 |
| test: real bugs flagged at the buggy commit | 19 | 18 |
| test: flag still there at the fixed commit | 10 | 9 |
| **test: flag at the buggy commit that disappears after the fix** | **9** | **9** |
| test: not-cleanup-bug controls flagged (of 22 analyzed) | 3 | 3 |

The only pair where the tools differ is a data race in Surge (PR 577). The original flagged it
through a struct-wide lock warning that was still there after the fix; v4 no longer counts a field
as guarded when only 3 of its 23 accesses hold the lock, so it stays silent. Every precise catch
(flag gone after the fix) is kept.

On dev, most flags were generic warnings that stayed after the fix, and 7 of 24 repos (etcd,
datadog-agent, …) could not be loaded at all.

## Files and commands

`results/<tool>/functions.jsonl` (one row per function, with RescFlow's reasons),
`score*.txt|json`, `bugfix.jsonl`.

```sh
cd ../../tool
python3 eval/real_eval.py <rescflow binary> <tag> --sets=main/dev        # functions
python3 eval/bugfix_eval.py <rescflow binary> <tag> --split=test         # bug-fix pairs
python3 eval/score_real.py <tag> [--agreed-only]
```
