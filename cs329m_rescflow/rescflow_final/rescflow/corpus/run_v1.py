#!/usr/bin/env python3
"""Run the frozen v1 RescFlow analyzer over every package of every corpus repo.

    source ~/rescflow-tools/env.sh && python3 corpus/run_v1.py [--workers 3] [--timeout 120] [--whole-repo]

The binary is ~/rescflow-tools/rescflow-v1, built once from the project root with
`go build -o ~/rescflow-tools/rescflow-v1 ./cmd/rescflow` (sources hashed in corpus/v1_build.json).
Each package is analyzed in its own process:
    cd <repo> && CGO_ENABLED=0 rescflow-v1 -C <repo> -format json <import path>
with a wall-clock timeout. Raw stdout/stderr go to ~/rescflow-tools/corpus/v1_out/<owner>__<name>/.
--whole-repo additionally runs `rescflow-v1 -C <repo> -format json ./...` once per repo (timeout 600 s).
Writes results/corpus_v1_summary.json and results/corpus_v1_summary.txt.
"""
import argparse
import collections
import json
import os
import re
import signal
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CORPUS = os.environ.get("RESCFLOW_CORPUS", os.path.expanduser("~/rescflow-tools/corpus"))
BIN = os.path.expanduser("~/rescflow-tools/rescflow-v1")
OUT = os.path.join(CORPUS, "v1_out")
RES_JSON = os.path.join(ROOT, "results", "corpus_v1_summary.json")
RES_TXT = os.path.join(ROOT, "results", "corpus_v1_summary.txt")


def env():
    e = dict(os.environ)
    e["CGO_ENABLED"] = "0"
    if "-buildvcs" not in e.get("GOFLAGS", ""):
        e["GOFLAGS"] = (e.get("GOFLAGS", "") + " -buildvcs=false").strip()
    return e


def safe(pkg):
    return re.sub(r"[^A-Za-z0-9._-]+", "_", pkg)


def run_one(repo_dir, pattern, out_base, timeout):
    """Run the analyzer once; returns a dict with status, time, rss, and file paths."""
    cmd = ["/usr/bin/time", "-l", BIN, "-C", repo_dir, "-format", "json", pattern]
    t0 = time.time()
    p = subprocess.Popen(cmd, cwd=repo_dir, env=env(), stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                         start_new_session=True)
    try:
        so, se = p.communicate(timeout=timeout)
        timed_out = False
    except subprocess.TimeoutExpired:
        os.killpg(p.pid, signal.SIGKILL)
        so, se = p.communicate()
        timed_out = True
    wall = round(time.time() - t0, 2)
    so, se = so.decode(errors="replace"), se.decode(errors="replace")
    with open(out_base + ".json", "w") as f:
        f.write(so)
    with open(out_base + ".err", "w") as f:
        f.write(se)
    rss = re.search(r"(\d+)\s+maximum resident set size", se)
    res = {"pattern": pattern, "seconds": wall, "exit_code": p.returncode,
           "max_rss_mb": round(int(rss.group(1)) / 2**20, 1) if rss else None,
           "raw_json": out_base + ".json", "raw_stderr": out_base + ".err"}
    if timed_out:
        res["status"] = "timeout"
        return res
    if "panic: " in se or "fatal error: " in se:
        res["status"] = "crash"
        res.update(crash_info(se))
        return res
    try:
        rep = json.loads(so)
    except Exception as e:
        res["status"] = "bad-output"
        res["error"] = f"{e}; stderr tail: {se[-500:]}"
        return res
    res.update(summarize(rep))
    res["status"] = "success" if res["packages_analyzed"] == res["packages_reported"] and res["packages_reported"] > 0 else "not-analyzed"
    return res


FRAME = re.compile(r"^(\S.*)\((?:.*)\)$|^(\S+)$")


def crash_info(se):
    """Panic message plus the top stack frames (function names with file:line)."""
    lines = se.splitlines()
    i = next((k for k, l in enumerate(lines) if l.startswith("panic: ") or l.startswith("fatal error: ")), 0)
    msg = lines[i]
    # include continuation lines of multi-line panic values, e.g. "[recovered]"
    frames = []
    for k in range(i + 1, len(lines) - 1):
        l = lines[k]
        if l and not l.startswith("\t") and not l.startswith("goroutine ") and lines[k + 1].startswith("\t"):
            fn = re.sub(r"\(.*\)$", "", l)
            loc = lines[k + 1].strip().split(" +")[0]
            frames.append({"func": fn, "at": loc})
        if len(frames) >= 12:
            break
    app = [f for f in frames if not f["func"].startswith(("runtime.", "panic", "main.main"))]
    top = app[0] if app else (frames[0] if frames else {"func": "?", "at": "?"})
    norm = re.sub(r"0x[0-9a-f]+", "0x?", msg)
    norm = re.sub(r"\d+", "N", norm)
    sig = f"{norm} @ {top['func']}"
    return {"panic": msg, "stack_top": frames[:8], "signature": sig,
            "crash_site": f"{top['func']} ({os.path.basename(top['at'].split(':')[0])}:{top['at'].rsplit(':', 1)[-1] if ':' in top['at'] else '?'})"}


def norm_reason(r):
    """Group a category-C review string into a stable reason key."""
    m = re.match(r"fact unavailable \(([^,]+), line \d+\)", r)
    if m:
        return "fact unavailable: " + m.group(1)
    if r.startswith("acquired inside a goroutine"):
        return "acquired inside a goroutine"
    if r.startswith("uses the file after it is closed"):
        return "use after close"
    if r.startswith("closes the file twice"):
        return "double close"
    if r.startswith("on some path: possible use after close"):
        return "possible use after close (some path)"
    if r.startswith("on some path: possible double close"):
        return "possible double close (some path)"
    if r.startswith("a path leaves the file open"):
        return "may still be open on some path"
    if r.startswith("Close of a failed acquisition"):
        return "Close of a failed acquisition"
    if r.startswith("released by some but not all"):
        return "released by some but not all paths"
    if r.startswith("escapes where ownership cannot be followed"):
        low = r.lower()
        for k in ["no analyzable body", "function value", "recursion", "goroutine", "channel", "map", "slice", "unknown"]:
            if k in low:
                return "escape: " + k
        return "escape: other"
    return re.sub(r"\d+", "N", r)[:120]


def summarize(rep):
    cats = collections.Counter()
    reasons = collections.Counter()
    acquire = collections.Counter()
    for d in rep.get("decisions") or []:
        cats[d.get("category", "?")] += 1
        if d.get("category") == "C":
            for k in sorted({norm_reason(x) for x in d.get("review") or []}):
                reasons[k] += 1
    for r in rep.get("records") or []:
        acquire[re.sub(r"\(.*", "", r.get("acquire", "?"))] += 1
    pk = rep.get("packages") or []
    load_issues = collections.Counter(u["kind"] for p in pk for u in p.get("load_issues") or [])
    unres = collections.Counter(u["kind"] for u in rep.get("unresolved") or [])
    return {"packages_reported": len(pk), "packages_analyzed": sum(1 for p in pk if p.get("analyzed")),
            "load_issue_kinds": dict(load_issues), "records": len(rep.get("records") or []),
            "functions": len(rep.get("functions") or []), "defers": len(rep.get("defers") or []),
            "categories": dict(cats), "c_reasons": dict(reasons), "acquire_kinds": dict(acquire),
            "unresolved_kinds": dict(unres)}


def list_packages(d):
    p = subprocess.run(["go", "list", "./..."], cwd=d, env=env(), capture_output=True, text=True, check=True)
    return [l.strip() for l in p.stdout.splitlines() if l.strip()]


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--workers", type=int, default=3)
    ap.add_argument("--timeout", type=int, default=120)
    ap.add_argument("--whole-repo", action="store_true")
    ap.add_argument("--only", default="", help="comma-separated repo names (owner/name) to run")
    ap.add_argument("--resummarize", action="store_true", help="rewrite the summary from the existing results JSON without rerunning")
    a = ap.parse_args()
    manifest = json.load(open(os.path.join(ROOT, "corpus", "manifest.json")))
    if a.resummarize:
        old = json.load(open(RES_JSON))
        a.timeout, a.workers = old["timeout_seconds"], old["workers"]
        write(old["per_package"], old["whole_repo_runs"], manifest, a, old["elapsed_seconds"])
        return
    repos = [m for m in manifest["repos"] if m.get("builds")]
    if a.only:
        repos = [m for m in repos if m["repo"] in a.only.split(",")]
    jobs = []
    for m in repos:
        od = os.path.join(OUT, os.path.basename(m["dir"]))
        os.makedirs(od, exist_ok=True)
        for pkg in list_packages(m["dir"]):
            jobs.append((m, pkg, os.path.join(od, safe(pkg))))
    print(f"{len(jobs)} packages in {len(repos)} repos, {a.workers} workers, timeout {a.timeout}s", flush=True)
    t0 = time.time()

    def work(j):
        m, pkg, base = j
        r = run_one(m["dir"], pkg, base, a.timeout)
        r["repo"], r["package"] = m["repo"], pkg
        print(f"  {r['status']:12} {r['seconds']:7.1f}s {pkg}", flush=True)
        return r

    with ThreadPoolExecutor(a.workers) as ex:
        results = list(ex.map(work, jobs))
    whole = []
    if a.whole_repo:
        for m in repos:
            base = os.path.join(OUT, os.path.basename(m["dir"]), "__all__")
            r = run_one(m["dir"], "./...", base, 600)
            r["repo"] = m["repo"]
            print(f"  whole-repo {r['status']:12} {r['seconds']:7.1f}s {m['repo']}", flush=True)
            whole.append(r)
    write(results, whole, manifest, a, round(time.time() - t0, 1))


def write(results, whole, manifest, a, elapsed):
    st = collections.Counter(r["status"] for r in results)
    n = len(results)
    cats, reasons, acq, lik = collections.Counter(), collections.Counter(), collections.Counter(), collections.Counter()
    for r in results:
        cats.update(r.get("categories", {}))
        reasons.update(r.get("c_reasons", {}))
        acq.update(r.get("acquire_kinds", {}))
        lik.update(r.get("load_issue_kinds", {}))
    crashes = collections.defaultdict(list)
    for r in results:
        if r["status"] == "crash":
            crashes[r["signature"]].append(r)
    loc = {}
    sigs = []
    for sig, rs in sorted(crashes.items(), key=lambda kv: -len(kv[1])):
        best = min(rs, key=lambda r: r["seconds"])  # fastest reproducer
        repo = next(m for m in manifest["repos"] if m["repo"] == best["repo"])
        sigs.append({
            "signature": sig, "count": len(rs), "panic": best["panic"], "crash_site": best["crash_site"],
            "stack_top": best["stack_top"], "packages": sorted(f"{r['repo']}: {r['package']}" for r in rs),
            "repro": f"cd '{repo['dir']}' && CGO_ENABLED=0 {BIN} -C . -format json {best['package']}",
        })
    per_repo = []
    for m in manifest["repos"]:
        rs = [r for r in results if r["repo"] == m["repo"]]
        if not rs:
            continue
        c = collections.Counter(r["status"] for r in rs)
        rc = collections.Counter()
        for r in rs:
            rc.update(r.get("categories", {}))
        w = next((x for x in whole if x["repo"] == m["repo"]), None)
        per_repo.append({"repo": m["repo"], "packages": len(rs), "status": dict(c),
                         "records": sum(r.get("records", 0) for r in rs), "categories": dict(rc),
                         "seconds_total": round(sum(r["seconds"] for r in rs), 1),
                         "seconds_max": max(r["seconds"] for r in rs),
                         "max_rss_mb": max((r.get("max_rss_mb") or 0) for r in rs),
                         "whole_repo": None if not w else {k: w.get(k) for k in ("status", "seconds", "records", "categories", "signature", "max_rss_mb")}})
    ok = [r for r in results if r["status"] in ("success", "not-analyzed")]
    times = sorted(r["seconds"] for r in ok)
    doc = {
        "schema": "rescflow-corpus-v1-run/v1",
        "created": time.strftime("%Y-%m-%d %H:%M"),
        "binary": BIN,
        "binary_build": json.load(open(os.path.join(ROOT, "corpus", "v1_build.json"))) if os.path.exists(os.path.join(ROOT, "corpus", "v1_build.json")) else None,
        "command": f"cd <repo> && CGO_ENABLED=0 {BIN} -C <repo> -format json <import path>  (one process per package)",
        "timeout_seconds": a.timeout, "workers": a.workers, "elapsed_seconds": elapsed,
        "raw_output_dir": OUT,
        "status_definitions": {
            "success": "exit without panic, JSON parsed, every reported package analyzed",
            "not-analyzed": "exit without panic, JSON parsed, but the package was not analyzed (load/type/ssa-build issue)",
            "crash": "Go panic or fatal error on stderr",
            "timeout": f"killed after {a.timeout} s wall clock",
            "bad-output": "exit without panic but stdout is not valid JSON",
        },
        "packages": n,
        "status_counts": dict(st),
        "status_rates": {k: round(v / n, 4) for k, v in st.items()} if n else {},
        "analysis_seconds": {"median": times[len(times) // 2] if times else None, "max": times[-1] if times else None,
                             "total": round(sum(r["seconds"] for r in results), 1)},
        "records_total": sum(r.get("records", 0) for r in results),
        "categories_total": dict(cats),
        "c_reasons_total": dict(reasons.most_common()),
        "acquire_kinds_total": dict(acq.most_common()),
        "load_issue_kinds_total": dict(lik),
        "crash_signatures": sigs,
        "coverage_vs_pattern_scan": coverage(acq),
        "per_repo": per_repo,
        "whole_repo_runs": whole,
        "per_package": results,
    }
    os.makedirs(os.path.dirname(RES_JSON), exist_ok=True)
    with open(RES_JSON, "w") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")
    write_txt(doc)
    print("wrote", RES_JSON, "and", RES_TXT)


def coverage(acq):
    """Compare v1 resource records with the syntactic acquisition counts of scripts/corpus_patterns.py."""
    pj = os.path.join(ROOT, "results", "corpus_patterns.json")
    if not os.path.exists(pj):
        return None
    t = json.load(open(pj))["totals"]
    files = sum(v for k, v in acq.items() if k.startswith("os."))
    return {
        "os_open_create_openfile_calls_syntactic": t.get("acq_os_open"),
        "v1_file_records": files,
        "v1_file_records_by_acquire": {k: v for k, v in acq.items() if k.startswith("os.")},
        "sql_open_calls_syntactic": t.get("acq_sql_open"),
        "sql_begin_calls_syntactic": t.get("acq_sql_begin"),
        "v1_database_sql_records": sum(v for k, v in acq.items() if "sql" in k),
        "lock_calls_syntactic": t.get("lock_calls"),
        "note": "v1 records only *os.File acquisitions on the corpus. model.go lists database/sql kinds, but the v1 binary "
                "produced no records for sql.Open / DB.Begin / DB.Query even on a minimal program "
                "(~/rescflow-tools/corpus/repro/sql_no_records: `cd ~/rescflow-tools/corpus/repro/sql_no_records && "
                "CGO_ENABLED=0 ~/rescflow-tools/rescflow-v1 -C . -format json .` -> 0 records). Locks are not modeled. "
                "Records count acquisition sites the analyzer could see in SSA (os.CreateTemp is included; calls in "
                "other-platform files are not).",
    }


def write_txt(doc):
    o = [f"RescFlow v1 analyzer over the corpus ({doc['created']})",
         f"binary: {doc['binary']}", f"command: {doc['command']}",
         f"timeout {doc['timeout_seconds']} s per package, {doc['workers']} parallel workers, elapsed {doc['elapsed_seconds']} s", ""]
    n = doc["packages"]
    o.append(f"Packages: {n}")
    for k in ("success", "not-analyzed", "crash", "timeout", "bad-output"):
        v = doc["status_counts"].get(k, 0)
        o.append(f"  {k:13} {v:4}  ({100.0 * v / n:.1f}%)" if n else f"  {k}: 0")
    a = doc["analysis_seconds"]
    o += ["", f"Analysis time (non-crashing, non-timeout runs): median {a['median']} s, max {a['max']} s; sum over all runs {a['total']} s",
          f"Resource records: {doc['records_total']}   categories: " + ", ".join(f"{k}={v}" for k, v in sorted(doc['categories_total'].items())), ""]
    o.append("Per repo:")
    hdr = f"  {'repo':28} {'pkgs':>4} {'ok':>4} {'notA':>4} {'crash':>5} {'tmo':>4} {'recs':>5} {'A':>4} {'B':>4} {'C':>4} {'sec':>7} {'maxRSS':>7}  whole-repo ./..."
    o.append(hdr)
    for r in doc["per_repo"]:
        s, c = r["status"], r["categories"]
        w = r["whole_repo"]
        ws = "-" if not w else f"{w['status']} {w['seconds']}s" + (f" recs={w.get('records')}" if w.get("records") is not None else "")
        o.append(f"  {r['repo']:28} {r['packages']:>4} {s.get('success', 0):>4} {s.get('not-analyzed', 0):>4} {s.get('crash', 0):>5} "
                 f"{s.get('timeout', 0):>4} {r['records']:>5} {c.get('A', 0):>4} {c.get('B', 0):>4} {c.get('C', 0):>4} "
                 f"{r['seconds_total']:>7} {r['max_rss_mb']:>7}  {ws}")
    o += ["", "Most common category-C reasons (number of C records citing each reason; a record can cite several):"]
    for k, v in list(doc["c_reasons_total"].items())[:20]:
        o.append(f"  {v:5}  {k}")
    cv = doc.get("coverage_vs_pattern_scan")
    if cv:
        o += ["", "Coverage vs the syntactic scan (results/corpus_patterns.json):",
              f"  os.Open/Create/OpenFile calls (syntactic, incl. other-platform files): {cv['os_open_create_openfile_calls_syntactic']}",
              f"  v1 file records: {cv['v1_file_records']}  {cv['v1_file_records_by_acquire']}",
              f"  sql.Open calls: {cv['sql_open_calls_syntactic']}, sql Begin/BeginTx calls: {cv['sql_begin_calls_syntactic']}, v1 database/sql records: {cv['v1_database_sql_records']}",
              f"  Lock/RLock calls: {cv['lock_calls_syntactic']} (locks not modeled by v1)",
              "  " + cv["note"]]
    if doc["load_issue_kinds_total"]:
        o += ["", "Load issues in not-analyzed packages: " + ", ".join(f"{k}={v}" for k, v in doc["load_issue_kinds_total"].items())]
    o += ["", f"Crash signatures (top 15 of {len(doc['crash_signatures'])} distinct):"]
    for i, s in enumerate(doc["crash_signatures"][:15], 1):
        o.append(f"  {i:2}. [{s['count']} pkgs] {s['panic']}")
        o.append(f"      at {s['crash_site']}")
        for f in s["stack_top"][:5]:
            o.append(f"        {f['func']}  {os.path.basename(f['at'])}")
        o.append(f"      repro: {s['repro']}")
        o.append("      packages: " + "; ".join(s["packages"][:6]) + (" ..." if len(s["packages"]) > 6 else ""))
    tmo = [r for r in doc["per_package"] if r["status"] == "timeout"]
    if tmo:
        o += ["", "Timeouts:"] + [f"  {r['repo']}: {r['package']}" for r in tmo]
    with open(RES_TXT, "w") as f:
        f.write("\n".join(o) + "\n")


if __name__ == "__main__":
    main()
