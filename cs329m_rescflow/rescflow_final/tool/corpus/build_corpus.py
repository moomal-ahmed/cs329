#!/usr/bin/env python3
"""Fetch the RescFlow real-world corpus and write corpus/manifest.json.

    python3 corpus/build_corpus.py fetch      # clone every repo (at the manifest SHA if one is recorded)
    python3 corpus/build_corpus.py manifest   # go mod download / list / build, count LOC, write manifest.json

Requires `source ~/rescflow-tools/env.sh` (Go 1.26). Repos live in $RESCFLOW_CORPUS/repos/<owner>__<name>
(default ~/rescflow-tools/corpus). All go commands run with CGO_ENABLED=0.

LOC = non-test Go lines of code: in every non-test (*_test.go excluded), non-generated
("Code generated ... DO NOT EDIT"), non-vendored, non-testdata .go file of the packages matched by
`./...` in the repo root (files excluded by GOOS/GOARCH build constraints are included, files with
`//go:build ignore` are not), the number of lines that contain at least one Go token other than a
comment (go/scanner). Computed by tools/patternscan.
"""
import json
import os
import subprocess
import sys
import time

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
CORPUS = os.environ.get("RESCFLOW_CORPUS", os.path.expanduser("~/rescflow-tools/corpus"))
REPOS = os.path.join(CORPUS, "repos")
MANIFEST = os.path.join(ROOT, "corpus", "manifest.json")
SCANNER = os.path.join(CORPUS, "patternscan")
# /usr/bin/git is an xcrun shim that fails when called from an x86_64 (Rosetta) Python such as
# Anaconda's; call the Command Line Tools binary directly when it exists.
_CLT_GIT = "/Library/Developer/CommandLineTools/usr/bin/git"
GIT = _CLT_GIT if os.path.exists(_CLT_GIT) else "git"


def env():
    e = dict(os.environ)
    e["CGO_ENABLED"] = "0"
    # VCS stamping shells out to git and fails for some shallow clones when run from a subprocess;
    # it does not affect type checking, so it is disabled.
    if "-buildvcs" not in e.get("GOFLAGS", ""):
        e["GOFLAGS"] = (e.get("GOFLAGS", "") + " -buildvcs=false").strip()
    return e


def run(cmd, cwd, timeout=1200):
    t = time.time()
    p = subprocess.run(cmd, cwd=cwd, env=env(), capture_output=True, text=True, timeout=timeout)
    return p.returncode, p.stdout, p.stderr, round(time.time() - t, 1)


def ensure_scanner():
    """(Re)build tools/patternscan into $RESCFLOW_CORPUS/patternscan."""
    subprocess.run(["go", "build", "-o", SCANNER, "./tools/patternscan"], cwd=ROOT, env=env(), check=True)


def selection():
    with open(os.path.join(ROOT, "corpus", "repos.json")) as f:
        return json.load(f)


def repo_dir(r):
    return os.path.join(REPOS, f"{r['owner']}__{r['name']}")


def fetch():
    os.makedirs(REPOS, exist_ok=True)
    pinned = {}
    if os.path.exists(MANIFEST):
        pinned = {m["repo"]: m["sha"] for m in json.load(open(MANIFEST))["repos"]}
    for r in selection()["repos"]:
        d, url = repo_dir(r), f"https://github.com/{r['owner']}/{r['name']}.git"
        if os.path.isdir(d):
            print("exists", d)
            continue
        sha = pinned.get(f"{r['owner']}/{r['name']}")
        if sha:  # reproduce the recorded commit
            os.makedirs(d)
            for c in ([GIT, "init", "-q"], [GIT, "remote", "add", "origin", url],
                      [GIT, "fetch", "-q", "--depth", "1", "origin", sha], [GIT, "checkout", "-q", "FETCH_HEAD"]):
                subprocess.run(c, cwd=d, check=True)
        else:
            subprocess.run([GIT, "clone", "-q", "--depth", "1", url, d], check=True)
        print("fetched", d)


def spdx(d):
    """SPDX id(s) read from the repo's license file text."""
    names = [n for n in os.listdir(d) if n.upper().startswith(("LICENSE", "LICENCE", "COPYING"))]
    if not names:
        return None, None
    name = sorted(names)[0]
    text = open(os.path.join(d, name), errors="replace").read()
    low = " ".join(text.split()).lower()
    ids = []
    if "mozilla public license" in low and ("version 2.0" in low or "version, 2.0" in low or ", version 2.0" in low):
        ids.append("MPL-2.0")
    if "apache license" in low and "version 2.0" in low:
        ids.append("Apache-2.0")
    if "permission is hereby granted, free of charge" in low:
        ids.append("MIT")
    if "redistribution and use in source and binary forms" in low:
        ids.append("BSD-3-Clause" if ("neither the name" in low or "names of its contributors may be used" in low
                                       or "name of the copyright holder nor" in low) else "BSD-2-Clause")
    return " AND ".join(ids) if ids else "UNKNOWN", name


def manifest():
    ensure_scanner()
    out = []
    sel = selection()
    gover = subprocess.run(["go", "version"], capture_output=True, text=True).stdout.strip()
    for r in sel["repos"]:
        d = repo_dir(r)
        full = f"{r['owner']}/{r['name']}"
        m = {"repo": full, "dir": d, "url": f"https://github.com/{full}", "category": r["category"]}
        m["sha"] = subprocess.run([GIT, "rev-parse", "HEAD"], cwd=d, capture_output=True, text=True).stdout.strip()
        br = subprocess.run([GIT, "ls-remote", "--symref", "origin", "HEAD"], cwd=d, capture_output=True, text=True).stdout
        m["default_branch"] = next((l.split()[1].replace("refs/heads/", "") for l in br.splitlines() if l.startswith("ref:")), None)
        m["license"], m["license_file"] = spdx(d)
        gomod = open(os.path.join(d, "go.mod")).read()
        m["module"] = gomod.split("\n", 1)[0].replace("module", "").strip()
        m["go_directive"] = next((l.split()[1] for l in gomod.splitlines() if l.startswith("go ")), None)
        nested = []
        for dp, dn, fn in os.walk(d):
            dn[:] = [x for x in dn if x not in (".git", "vendor", "testdata")]
            if "go.mod" in fn and dp != d:
                nested.append(os.path.relpath(dp, d))
        m["nested_modules_excluded"] = sorted(nested)
        rc_dl, _, e_dl, t_dl = run(["go", "mod", "download"], d)
        rc_ls, o_ls, e_ls, _ = run(["go", "list", "./..."], d)
        rc_b, _, e_b, t_b = run(["go", "build", "./..."], d)
        m["packages"] = len([l for l in o_ls.splitlines() if l.strip()]) if rc_ls == 0 else None
        m["go_mod_download_ok"] = rc_dl == 0
        m["go_list_ok"] = rc_ls == 0
        m["builds"] = rc_b == 0
        m["build_seconds"] = t_b
        if rc_b != 0:
            m["build_error"] = (e_b or e_ls or e_dl)[-2000:]
        rc, o, e, _ = run([SCANNER, "-dir", d], d)
        if rc == 0:
            t = json.loads(o)["totals"]
            m["loc_non_test"] = t["loc"]
            m["go_files_non_test"] = t["files"]
            m["go_files_other_platform"] = t["files_untyped"]
        else:
            m["loc_non_test"] = None
            m["loc_error"] = e[-1000:]
        if "database_sql_tx" in r:
            m["database_sql_tx"] = r["database_sql_tx"]
        if "replaces" in r:
            m["replaces"] = r["replaces"]
        out.append(m)
        print(f"{full:30} {m['sha'][:12]} {m['license']:14} loc={m['loc_non_test']} pkgs={m['packages']} builds={m['builds']}", flush=True)
    doc = {
        "schema": "rescflow-corpus/v1",
        "created": time.strftime("%Y-%m-%d"),
        "toolchain": gover,
        "build_env": {"CGO_ENABLED": "0", "GOTOOLCHAIN": "local", "GOFLAGS": env()["GOFLAGS"]},
        "corpus_dir": CORPUS,
        "scope": "root module of each repo only (`go list ./...` in the repo root); nested modules excluded",
        "loc_method": __doc__.split("LOC = ", 1)[1].strip(),
        "packages_method": "number of import paths printed by `go list ./...` in the repo root (CGO_ENABLED=0, host GOOS/GOARCH)",
        "license_method": "SPDX id(s) matched from the text of the repo's top-level LICENSE/COPYING file",
        "builds_method": "`go mod download`, `go list ./...` and `go build ./...` all exit 0 with CGO_ENABLED=0",
        "considered_and_rejected": sel.get("considered_and_rejected", []),
        "totals": {
            "repos": len(out),
            "builds": sum(1 for m in out if m["builds"]),
            "loc_non_test": sum(m["loc_non_test"] or 0 for m in out),
            "packages": sum(m["packages"] or 0 for m in out),
        },
        "repos": out,
    }
    with open(MANIFEST, "w") as f:
        json.dump(doc, f, indent=2)
        f.write("\n")
    print("wrote", MANIFEST)


if __name__ == "__main__":
    {"fetch": fetch, "manifest": manifest}[sys.argv[1] if len(sys.argv) > 1 else "manifest"]()
