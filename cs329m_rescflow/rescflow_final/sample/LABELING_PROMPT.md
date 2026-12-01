# Labeling prompt

Give this prompt to the labeling agent. Run it **twice, with two different models, in separate
sessions**: once as `labeler1`, once as `labeler2`. Neither may see the other's labels or any
RescFlow output. Replace `<LABELER>` below with `labeler1` or `labeler2`. A person then settles
every row where the two disagree, and spot-checks about 10% of the rows where they agree.

---

You are labeling real Go code for a research evaluation. Your labels are the answer key that a
Go→Rust translation tool will be scored against, so accuracy matters more than speed. Be
skeptical, read the actual code, and say when you are unsure.

## Rules

- **Do not look at any tool output.** Do not open anything under `rescflow/`, `hybrid/`, `results/`
  or any `analysis.md`, and do not read the other labeler's columns. Work only from the source
  code on GitHub.
- **Do not run any code from these repositories.** Read it only. You may shallow-clone a repo at the
  pinned commit (`git clone --filter=blob:none`, then `git checkout <commit>`) or fetch raw files.
- Fill in **only** the `<LABELER>` columns. Keep every row, every other column and the row order
  unchanged. Write the result as a new file (`function_labels_<LABELER>.csv`,
  `bugfix_labels_<LABELER>.csv`) next to the original.
- Put your confidence in the `notes` column as `conf=high`, `conf=med` or `conf=low`, followed by
  anything a person should check.

## Task 1: function labels (`function_labels.csv`, 465 rows)

Each row gives a function at a pinned commit (`url`, `func`). The line range in the URL may cover
only part of the function: always read the **whole function**, and also whatever it calls or
whatever calls it when that is needed to see who closes a resource.

Find every **resource** the function acquires or receives:

- **file:** `os.Open`, `os.Create`, `os.OpenFile`, and similar values that must be closed;
- **db:** `*sql.DB`, `*sql.Tx` (must end in exactly one `Commit` or `Rollback`), `*sql.Rows`,
  `*sql.Stmt` (must be closed), including sqlx and similar wrappers;
- **lock:** `sync.Mutex` / `sync.RWMutex` locks (every `Lock`/`RLock` must be released exactly once
  on every path, and the data the mutex guards should only be touched while it is held).

Then give the **function** one category: the worst category among its resources (C over B over A).

### A: one clear owner, cleaned up correctly on every path

There is a single correct way to translate it. Examples:
- `f, err := os.Open(p); if err != nil { return err }; defer f.Close()`
- explicit close on every path, including every error return
- the resource is returned to the caller (or stored in a returned struct) and the function itself
  never closes it
- `tx, err := db.Begin(); ...; defer tx.Rollback(); ...; return tx.Commit()` (rollback after a
  commit is a harmless no-op)
- `rows, err := q(); if err != nil {...}; defer rows.Close()`
- `mu.Lock(); defer mu.Unlock()`, or `Lock` … `Unlock` with no return in between, and the guarded
  fields accessed only under the lock

### B: correct, but ownership differs by path

The code is correct, but the resource leaves the function on one path (returned, written to an
out-parameter or global) **and** is closed inside the function on another path, so the
translation has to choose between two valid designs. Example: a function that returns the open
file on success but has a `defer` that closes it when an error occurs. Also a lock taken in one
function and released in another by design (for example, a helper documented as "caller must hold
mu").

### C: a person must review it

Use C if **any** of these hold for any resource:
- a path leaks it (an early return before `Close`/`Rollback`/`Unlock`; a `Stat` or other error after
  a successful open that returns without closing; rows never closed when the loop breaks);
- it is closed or unlocked twice, used after close, or `Close` is called on a failed open;
- a transaction can end with neither `Commit` nor `Rollback`, or with both called where the second
  one matters;
- guarded data is read or written without the lock somewhere, a mutex is copied (a value receiver
  or passed by value), or a lock order could deadlock;
- ownership cannot be determined from the code: the resource is stored in a map, slice, channel,
  struct field or global and closed somewhere you cannot pin down; it is handed to a goroutine; or
  it is closed through an interface or callback you cannot resolve.

If the function does not actually acquire or receive any of these resources (the scanner that
found it is purely syntactic), write `X` and say why.

### Reason column

One or two sentences: name each resource, the category for each, and for C the exact path or
line that causes it. Example: `f (os.Open L22): leaks if f.Stat() fails at L25, returns without
Close -> C`.

## Task 2: bug-fix pairs (`bugfix_labels.csv`, 120 rows)

Each row is a merged pull request with a `buggy_commit` (the parent) and a `fixed_commit` (the
merge). Read the PR's diff (`git diff <buggy_commit> <fixed_commit>`, non-test `.go` files) and
the code around it at the buggy commit.

- `<LABELER>_real_cleanup_bug(y/n)`: `y` only if the buggy commit really has a cleanup bug of the
  kinds above **and** the change fixes it. `n` if the PR is a refactor, a test-only change, a
  feature, a bug of a different kind, or the "fix" does not actually fix it.
- `<LABELER>_kind` (for `y`, one of these): `file-leak`, `rows-not-closed`, `stmt-not-closed`,
  `tx-not-ended`, `double-close`, `use-after-close`, `missing-unlock`, `double-unlock`,
  `unguarded-access`, `deadlock`, `other-cleanup`. For `n`, write `none` and give the reason in
  `notes`.

## When you finish

Report: rows labeled, counts per category (A/B/C/X) and per y/n, the number of `conf=low` rows, and
any rows you could not label (for example, the link no longer resolves).
