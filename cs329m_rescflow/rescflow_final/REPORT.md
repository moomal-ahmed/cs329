# RescFlow: final report

*Team 13, CS 329M, Fall 2026. Moomal Ahmed and Rama Chunduri.*

## 1. The problem in one paragraph

Some companies are moving Go services to Rust, and so far they have done it by hand. The tricky
part is **cleanup**. A Go program opens files, starts database transactions and takes locks, and
it has to give each one back: close the file, commit or roll back the transaction, unlock the
lock. Go does this with `defer` ("do this when the function ends") and with programmers' habits.
Rust does it differently: whoever *owns* a resource releases it automatically when the owner
goes away. So a translator has to answer, for every resource, **who owns it, and when it is
released**. If it guesses wrong, the Rust can compile and still close a file too early, close it
twice, or never close it. Existing translators copy Go statement by statement or keep a garbage
collector. None of them answers that question.

## 2. What RescFlow is

RescFlow reads a Go program (it never runs it) and, for every file, transaction and lock,
works out who owns it and where it must be released. It gives each one a verdict:

| Verdict | Meaning | What RescFlow produces |
|---|---|---|
| **A** | One safe plan | Rust, from a fixed template |
| **B** | Two valid plans, plus a rule for choosing | Rust, from a fixed template |
| **C** | Something is wrong or unclear, so a person must decide | A review report: the question, the code lines, and the options |

For locks it also works out **which struct fields each mutex protects**. That tells you how to
lay out the data in Rust, where the protected fields go inside the `Mutex`. As a side effect, it
finds data that is sometimes read without the lock.

The plan can be used in three ways:
1. RescFlow writes the Rust itself (works for simple programs);
2. an LLM writes the Rust and follows RescFlow's plan;
3. a person uses the C reports as a review checklist.

## 3. How we tested it

We ran three experiments, each building on the last.

### Experiment 1: does RescFlow's Rust behave exactly like the Go?

We wrote small Go programs with known answers, kept two sets **sealed** (unopened until the tool
was frozen), and gathered 26 open-source projects. For every program RescFlow translated, we
ran the Go and the Rust side by side and compared everything visible: output, exit code, the
order of opens and closes seen by the operating system, and database calls. We also forced
failures: a file that won't open, a close that fails, a database error.

- **858 of 858 runs** of RescFlow's Rust behaved exactly like Go.
- On the sealed sets it chose the expected verdict for 8 of 10 and 17 of 24 programs. Most errors
  were **cautious**: safe code sent for review.
- It analyzed all 198 open-source packages without crashing, in about 0.3 s each, and found
  **3 real data races** (in raft and bbolt).
- But only 6 of 15 C verdicts we audited on open-source code were real problems.
- Other tools: Go2Rust's output didn't compile as emitted. Rustygo worked but keeps a garbage
  collector. An LLM working alone produced correct programs, but used `unsafe` in all 10. With
  RescFlow's plan, the LLM wrote 43% less code and no `unsafe`.

### Experiment 2: can we translate more programs?

RescFlow's own templates only understand simple Go, so it refused most programs. We tried two fixes:

| Approach | 24 small test programs | 30 programs adapted from real code (sealed) |
|---|---|---|
| RescFlow alone | 9 translated | **0** |
| RescFlow + Rustygo for the plain code | 11 translated | **0** |
| LLM following RescFlow's plan | 24 translated | **30, all 408 runs identical to Go** |

- **Rustygo hybrid:** it helped on small programs, but real code passes types like
  `context.Context` and `time.Time` across the boundary, and the bridge can't carry them.
- **LLM plus plan:** it worked, and the plan visibly shaped the code. But the LLM also copied
  RescFlow's mistakes. It kept a real temp-file leak that RescFlow had called safe.
- **Lesson:** RescFlow is most useful as a **guide** for whoever writes the code, not as the
  code writer.

### Experiment 3: real GitHub code

Small test programs can flatter a tool, so we built a realistic test.

- **The sample:** 465 real functions from GitHub that use files, databases or locks, plus 120
  real pull requests that fixed a cleanup bug.
- **Labels:** two independent labelers marked each function A, B or C and agreed 97% of the time.
- **Splits:** we tuned only on 75 "dev" functions. The other 390 functions and 96 bug fixes were
  held out and scored once at the end.

**What the original tool did:** it caught most real problems (26 of 31 on the test sets), but it
**flagged one in three correct functions**. Locks were the worst. Looking at why:

| Why correct code got flagged | How often |
|---|---|
| A lock problem anywhere in a struct flagged *every* method of that struct | 61 |
| Passing a file to an interface was treated as "it might close it" | 18 |
| Passing a file to library code we don't analyze | 18 |
| A possible leak path that the labelers didn't agree with | 16 |
| Other (calls through function values, `f.Name()` after close, …) | 15 |

**Four improvements**, all made while looking only at dev:
1. **Blame the function, not the struct.** Lock warnings land only on the code that made the mistake.
2. **Can the callee even close it?** An `io.Reader` has no `Close` method, so passing a file to one
   is a borrow, not a hand-off. Asking for a file's name after closing it is also fine.
3. **A lock protects a field only if it's usually held** when the field is used. We also respect
   Go's "…Locked" naming habit: the caller already holds the lock.
4. **New check:** opening a file and ignoring the error (`f, _ := os.Create(p)`) goes to review.

**Results on held-out code (the "final exam"):**

| | Original | Improved |
|---|---|---|
| Verdict matches label, main test set (300) | 55% | **77%** |
| Verdict matches label, recently created repos (90) | 51% | **80%** |
| Correct code wrongly flagged | 33% | **12%** |
| Lock false alarms | 52 | **7** |
| Real problems caught | **26 of 31** | 23 of 31 |

The gains we saw on dev held up on new code. The cost is three fewer real problems caught.
Two of them are harmless double closes that the original flagged only by luck, for an unrelated
reason. The third is a real data race that the improved tool now blames on a different function.

**Real bug fixes:** on the dev bug fixes, the original tool flagged 6 of 13 analyzable buggy
versions. In only 1 of them did the flag point at the actual bug and go away after the fix. Most
flags were general warnings that stayed. 7 of 24 large repositories couldn't be loaded at all.
On the 96 held-out bug fixes (64 real cleanup bugs, 32 other fixes as a control), 13 real bugs
couldn't be loaded. Of the 51 that could:

| | Original | Improved |
|---|---|---|
| Buggy version flagged | 19 | 18 |
| Flag points at the bug (gone after the fix) | **9** | **9** |
| Control fixes (not cleanup bugs) flagged | 3 of 22 | 3 of 22 |

So the improvements cut false alarms without losing any precise catch. The one bug the original
flagged and the improved tool didn't was a general lock warning that stayed after the fix anyway.
Overall, RescFlow points at the actual bug in about 1 of 6 real cleanup bugs it can load.

## 4. What we learned

**What worked**
- The ownership plans are correct: every program RescFlow translated behaved exactly like Go,
  including under forced failures.
- As a guide, the plans let an LLM translate all 30 real-code programs correctly and safely.
- Working out what each lock protects gives the Rust data layout, and finds real races.
- Testing on real, independently labeled code showed exactly where the noise came from. Fixing
  one design choice removed about half of it.

**What didn't**
- RescFlow's own code writer is too narrow for real code (0 of 30).
- As a bug finder on real fixes, its flags point at the bug that was actually fixed in only 9 of 51.
- Big projects often fail to load (missing CGO, platform-specific code, dependency errors).
- Cutting false alarms cost a few real catches. Every change has a trade-off.

**What surprised us**
- Toy benchmarks made the tool look much better than it was on real code.
- An LLM follows the plan faithfully, mistakes included, so the quality of the analysis caps
  the quality of the translation.

## 5. Limitations

- **AI labelers:** the labels came from two independent AI labeling agents, not experienced Go
  developers. 13 function and 11 bug-fix labels are proposed settlements that still need a
  human OK.
- **Small numbers:** the test sets hold only about 31 real problems, so one or two cases move
  the "caught" numbers noticeably.
- **One LLM run:** the LLM experiments used one model, one run each. We never measured whether
  RescFlow saves real engineers time.
- **Limited coverage:** RescFlow knows `os.File`, `database/sql` and `sync` locks only. Other
  database libraries (pgx, GORM, ent) are invisible to it.
- **No proof:** an "A" verdict is not a proof of safety, so tests are still needed.

## 6. Next steps

1. Load large projects more robustly: name the failing dependency, keep the packages that did
   load, and try CGO and other platforms.
2. Let users describe new resource types (acquire/release pairs) in a config file.
3. Add the missing checks: double close via `defer` plus an explicit `Close`, and guarded data
   touched after `Unlock`.
4. Run a human-labeled study and a trial on a real migration.

## Where to find everything

`tool/` holds the tool. `experiments/1_benchmarks`, `2_translation` and `3_real_code` hold the
results and how they were produced. `sample/` holds the real-code sample and labels.
