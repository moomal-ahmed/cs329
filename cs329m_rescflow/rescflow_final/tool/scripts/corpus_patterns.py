#!/usr/bin/env python3
"""Count defer / resource-management patterns over the real-world corpus.

    source ~/rescflow-tools/env.sh && python3 scripts/corpus_patterns.py

Reads corpus/manifest.json (written by corpus/build_corpus.py), builds tools/patternscan (a go/ast
scanner that also uses go/types where cheap), runs it on the root module of every repo, and writes
results/corpus_patterns.json and results/corpus_patterns.txt.

Scope per repo: the non-test, non-generated, non-vendored, non-testdata .go files of the packages
matched by `./...` (CGO_ENABLED=0). Files excluded by GOOS/GOARCH constraints are parsed and scanned
without type information (counted in `files_untyped`); `//go:build ignore` files are skipped.
"""
import json
import os
import subprocess
import sys
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CORPUS = os.environ.get("RESCFLOW_CORPUS", os.path.expanduser("~/rescflow-tools/corpus"))
SCANNER = os.path.join(CORPUS, "patternscan")
OUT_JSON = os.path.join(ROOT, "results", "corpus_patterns.json")
OUT_TXT = os.path.join(ROOT, "results", "corpus_patterns.txt")

# column key, short header, definition
COLUMNS = [
    ("loc", "LOC", "non-test Go lines with a non-comment token"),
    ("funcs", "funcs", "function bodies (FuncDecl + FuncLit)"),
    ("defers", "defer", "all defer statements"),
    ("defer_close", "dClose", "defer X.Close()"),
    ("defer_close_closure", "dCloseFn", "defer func(){ ... X.Close() ... }()"),
    ("defer_resp_body_close", "dBody", "subset of the two above closing X.Body with X *http.Response"),
    ("defer_unlock", "dUnlock", "defer X.Unlock() / X.RUnlock()"),
    ("defer_unlock_closure", "dUnlkFn", "defer func(){ ... X.Unlock()/RUnlock() ... }()"),
    ("lock_calls", "Lock", "X.Lock() / X.RLock() calls"),
    ("lock_without_defer_unlock", "LkNoDef", "Lock/RLock with no deferred matching Unlock/RUnlock on the same receiver expression in the same function"),
    ("defer_rollback", "dRollbk", "defer X.Rollback() or deferred closure calling X.Rollback()"),
    ("defer_rollback_sql_tx", "dRbSQL", "subset of dRollbk with X a *database/sql.Tx (typed)"),
    ("commit_calls", "Commit", "X.Commit() calls"),
    ("commit_calls_sql_tx", "CmtSQL", "subset of Commit with X a *database/sql.Tx (typed)"),
    ("acq_os_open", "osOpen", "os.Open / os.Create / os.OpenFile calls"),
    ("acq_sql_open", "sqlOpen", "sql.Open / sql.OpenDB calls"),
    ("acq_sql_begin", "sqlBegin", "(*sql.DB).Begin/BeginTx, (*sql.Conn).BeginTx calls"),
    ("acq_net_dial", "netDial", "net.Dial* / (*net.Dialer).Dial[Context] calls"),
    ("acq_http", "httpReq", "http.Get/Head/Post/PostForm, (*http.Client).Do/Get/Head/Post/PostForm calls"),
    ("resp_body_refs", "resp.Body", "X.Body selections with X *http.Response (typed)"),
    ("defer_in_loop", "dInLoop", "defer lexically inside a for/range loop of the same function"),
    ("defer_closure_captures_reassigned", "dCapRe", "deferred closure reads a local/param that the enclosing function assigns after the defer"),
    ("defer_closure_writes_named_result", "dNamed", "deferred closure assigns a named result of the enclosing function"),
]


def env():
    e = dict(os.environ)
    e["CGO_ENABLED"] = "0"
    if "-buildvcs" not in e.get("GOFLAGS", ""):
        e["GOFLAGS"] = (e.get("GOFLAGS", "") + " -buildvcs=false").strip()
    return e


def main():
    manifest = json.load(open(os.path.join(ROOT, "corpus", "manifest.json")))
    subprocess.run(["go", "build", "-o", SCANNER, "./tools/patternscan"], cwd=ROOT, env=env(), check=True)
    repos, totals = [], {}
    for m in manifest["repos"]:
        if not m.get("builds"):
            continue
        t0 = time.time()
        p = subprocess.run([SCANNER, "-dir", m["dir"], "-per-package", "-sites"], env=env(), capture_output=True, text=True)
        if p.returncode != 0:
            repos.append({"repo": m["repo"], "error": p.stderr[-2000:]})
            print("FAIL", m["repo"], p.stderr[-300:], file=sys.stderr)
            continue
        d = json.loads(p.stdout)
        row = {"repo": m["repo"], "sha": m["sha"], "category": m["category"], "packages": d["packages"],
               "load_errors": d["load_errors"], "seconds": round(time.time() - t0, 2),
               "counts": d["totals"], "by_package": d["by_package"],
               # file:line (relative to the repo root) for the less common patterns
               "sites": d.get("sites") or {}}
        repos.append(row)
        for k, v in d["totals"].items():
            totals[k] = totals.get(k, 0) + v
        print(f"{m['repo']:30} defers={d['totals']['defers']}", flush=True)
    kloc = totals.get("loc", 0) / 1000.0
    doc = {
        "schema": "rescflow-corpus-patterns/v1",
        "created": time.strftime("%Y-%m-%d %H:%M"),
        "toolchain": subprocess.run(["go", "version"], capture_output=True, text=True).stdout.strip(),
        "scanner": "tools/patternscan (go/ast + go/types via golang.org/x/tools/go/packages)",
        "scope": __doc__.split("Scope per repo: ", 1)[1].strip(),
        "columns": {k: d for k, _, d in COLUMNS},
        "repos_with_database_sql_tx": [r["repo"] for r in repos if r.get("counts", {}).get("acq_sql_begin", 0) > 0
                                       and (r["counts"].get("commit_calls_sql_tx", 0) + r["counts"].get("defer_rollback_sql_tx", 0)) > 0],
        "totals": totals,
        "per_kloc": {k: round(v / kloc, 3) for k, v in totals.items() if k not in ("loc", "files", "files_untyped")} if kloc else {},
        "repos": repos,
    }
    os.makedirs(os.path.dirname(OUT_JSON), exist_ok=True)
    with open(OUT_JSON, "w") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")
    write_txt(doc)
    print("wrote", OUT_JSON, "and", OUT_TXT)


def write_txt(doc):
    hdr = ["repo"] + [h for _, h, _ in COLUMNS]
    rows = []
    for r in doc["repos"]:
        if "counts" not in r:
            rows.append([r["repo"]] + ["ERR"] * len(COLUMNS))
            continue
        rows.append([r["repo"]] + [str(r["counts"].get(k, 0)) for k, _, _ in COLUMNS])
    tot = ["TOTAL"] + [str(doc["totals"].get(k, 0)) for k, _, _ in COLUMNS]
    per = ["per KLOC"] + ["" if k == "loc" else f"{doc['per_kloc'].get(k, 0):.2f}" for k, _, _ in COLUMNS]
    widths = [max(len(x[i]) for x in [hdr] + rows + [tot, per]) for i in range(len(hdr))]

    def line(cells):
        return "  ".join(c.ljust(widths[0]) if i == 0 else c.rjust(widths[i]) for i, c in enumerate(cells))

    out = [f"RescFlow corpus pattern counts ({doc['created']}, {doc['toolchain']})",
           f"Scope: {doc['scope']}", "", line(hdr), "-" * len(line(hdr))]
    out += [line(r) for r in rows]
    out += ["-" * len(line(hdr)), line(tot), line(per), "", "Columns:"]
    out += [f"  {h:10} {d}" for _, h, d in COLUMNS]
    t = doc["totals"]
    out += ["", f"Files scanned: {t.get('files', 0)} ({t.get('files_untyped', 0)} other-platform files scanned without types)",
            "Repos using database/sql transactions (sql Begin/BeginTx and *sql.Tx Commit or deferred Rollback): "
            + ", ".join(doc["repos_with_database_sql_tx"])]
    errs = [(r["repo"], len(r.get("load_errors", []))) for r in doc["repos"] if r.get("load_errors")]
    if errs:
        out.append("Repos with package load errors (counts still include parsed files): " + ", ".join(f"{a} ({b})" for a, b in errs))
    with open(OUT_TXT, "w") as f:
        f.write("\n".join(out) + "\n")


if __name__ == "__main__":
    main()
