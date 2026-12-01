#!/usr/bin/env python3
"""Run RescFlow's analysis on the labeled real functions of the sample and record its category.

Usage: /usr/bin/python3 eval/real_eval.py <rescflow binary> <tag> [--sets=main/dev,main/test,fresh/test] [--jobs=3]

For every labeled function (sample/function_labels_labeler_{1,2}.csv), the repo is cloned at the
pinned commit, RescFlow analyzes the package that holds the function (static analysis only: no
repo code is built or run; CGO is off), and the function's category is the worst category among:
  - resource decisions whose resource is acquired in the function or has an event in it
    (closures of the function count as the function);
  - for lock-group functions, the lock report of the function's receiver type (or a package-level
    mutex report when the function has no receiver and touches one).
The package is tried with GOOS=linux, then darwin, then windows; the first that analyzes wins.
Outcomes per function: A/B/C, X (analyzed, no resource or lock found for the function),
NA (RescFlow could not analyze the package; the reason is recorded).
Writes results/real/<tag>/functions.json and one compact JSON per analyzed package.
"""
import csv, json, os, re, shutil, subprocess, sys, tempfile, threading, time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SAMPLE = ROOT.parent / 'sample'
TOOLS = Path.home() / 'rescflow-tools'
GO = TOOLS / 'go1.27.4' / 'go'
RANK = {'A': 0, 'B': 1, 'C': 2}


def env(goos):
    e = dict(os.environ)
    e.update(GOROOT=str(GO), GOPATH=str(TOOLS / 'gopath'), GOTOOLCHAIN='local', GOFLAGS='-modcacherw -mod=mod',
             CGO_ENABLED='0', GOOS=goos, GOARCH='amd64' if goos == 'windows' else 'arm64' if goos == 'darwin' else 'amd64',
             GIT_TERMINAL_PROMPT='0')
    e['PATH'] = f"{GO / 'bin'}:{e['PATH']}"
    return e


def load_labels():
    a = list(csv.reader(open(SAMPLE / 'function_labels_labeler_1.csv')))
    b = list(csv.reader(open(SAMPLE / 'function_labels_labeler_2.csv')))
    rows = []
    for r1, r2 in zip(a[1:], b[1:]):
        m = re.match(r'https://github.com/([^/]+/[^/]+)/blob/([0-9a-f]{40})/(.+)#L(\d+)(?:-L(\d+))?', r1[2])
        rows.append(dict(set=r1[0], group=r1[1], url=r1[2], func=r1[3], repo=m.group(1), commit=m.group(2),
                         file=m.group(3), line=int(m.group(4)), l1=r1[4].strip(), l2=r2[6].strip(),
                         reason1=r1[5], reason2=r2[7]))
    return rows


def receiver(src_lines, line, name):
    for i in range(max(0, line - 3), min(len(src_lines), line + 2)):
        m = re.match(r'\s*func\s*\(\s*(?:\w+\s+)?\*?\s*(\w+)(?:\[[^\]]*\])?\s*\)\s*' + re.escape(name) + r'\b', src_lines[i])
        if m:
            return m.group(1)
        if re.match(r'\s*func\s+' + re.escape(name) + r'\b', src_lines[i]):
            return ''
    return None


def fn_match(qual, pkgname, name, recv):
    """qual: RescFlow's function name, e.g. pkg.f, pkg.(*T).M, pkg.f$1, pkg.(*T).M$2. The package
    prefix is ignored (RescFlow names a main package after its directory)."""
    base = qual.split('$')[0]
    m = re.match(r'[^.(]+\.(.*)$', base)
    rest = m.group(1) if m else base
    if recv:
        return re.fullmatch(r'\(\*?' + re.escape(recv) + r'(\[[^\]]*\])?\)\.' + re.escape(name), rest) is not None
    return rest == name


def analyze_pkg(binary, clone, pkgdir, outdir, key):
    cache = outdir / 'pkgs' / (key + '.json')
    if cache.exists():
        return json.loads(cache.read_text())
    res = None
    for goos in ('linux', 'darwin', 'windows'):
        try:
            p = subprocess.run([binary, '-format', 'json', './' + pkgdir], cwd=clone, env=env(goos),
                               capture_output=True, text=True, timeout=900)
        except subprocess.TimeoutExpired:
            res = {'analyzed': False, 'why': f'timeout (900s) GOOS={goos}'}
            break
        try:
            rep = json.loads(p.stdout)
        except Exception:
            res = {'analyzed': False, 'why': f'no JSON GOOS={goos}: {p.stderr[-400:]}'}
            continue
        pk = rep['packages']
        if pk and all(x['analyzed'] for x in pk):
            recs = {r['id']: {'func': r['func'], 'kind': r['kind'], 'var': r['var'],
                              'event_funcs': sorted({e['func'] for e in r['events']})} for r in rep['records']}
            res = {'analyzed': True, 'goos': goos,
                   'decisions': [{k: d.get(k) for k in ('resource', 'var', 'func', 'category', 'plan', 'rule', 'review', 'facts')} for d in rep['decisions']],
                   'records': recs,
                   'locks': [{k: l.get(k) for k in ('type', 'package', 'mutexes', 'category', 'plan', 'review', 'facts', 'anomalies', 'locked_helpers', 'functions')} for l in (rep.get('locks') or [])],
                   'unresolved': len(rep.get('unresolved') or [])}
            break
        issues = [u.get('detail', '') or u.get('kind', '') for x in pk for u in (x.get('load_issues') or [])]
        res = {'analyzed': False, 'why': f'GOOS={goos}: ' + ('; '.join(issues)[:600] or 'package not analyzed (no load issue reported; dependency errors)')}
    cache.write_text(json.dumps(res))
    return res


def locate(clone, row):
    """(receiver, start, end) of the labeled function, from parsing (eval/funcspans)."""
    out = subprocess.run([str(TOOLS / 'funcspans'), row['file']], cwd=clone, capture_output=True, text=True).stdout
    best = None
    for ln in out.splitlines():
        _, recv, name, st, en = ln.split('\t')
        if name == row['func'].split('.')[-1]:
            d = abs(int(st) - row['line'])
            if best is None or d < best[0]:
                best = (d, recv, int(st), int(en))
    return (best[1], best[2], best[3]) if best else (None, row['line'], row['line'])


def judge(row, res, recv, body):
    """Category for the function from the package analysis. recv: receiver type ('' for none);
    body: the function's source text."""
    if not res.get('analyzed'):
        return 'NA', [res.get('why', '')]
    name = row['func'].split('.')[-1]
    cats, why = [], []
    for d in res['decisions']:
        rec = res['records'].get(d['resource'], {})
        funcs = {d['func'], rec.get('func', '')} | set(rec.get('event_funcs', []))
        if any(fn_match(f, '', name, recv) for f in funcs if f):
            cats.append(d['category'])
            why.append(f"{d['var']} ({rec.get('kind')}): {d['category']} {d['plan']} {'; '.join(d.get('review') or [])[:300]}")
    if row['group'] == 'lock' or not cats:
        for l in res['locks']:
            muts = l.get('mutexes') or []
            locks_here = any(re.search(r'\b' + re.escape(m) + r'\.(R?Lock|TryR?Lock)\(', body) for m in muts)
            if l['type'].startswith('var '):
                hit = locks_here
            else:
                hit = (recv and l['type'] == recv) or (locks_here and re.search(r'\b' + re.escape(l['type']) + r'\b', body)) or \
                      any(h and (h.endswith('.' + name) or h.endswith(')' + '.' + name)) for h in (l.get('locked_helpers') or []))
            fl = l.get('functions')
            if fl is not None:
                # per-function verdicts (tool versions after the baseline): use this function's own
                mine = [f for f in fl if fn_match(f['func'], '', name, recv)]
                if mine:
                    c = max((f['category'] for f in mine), key=RANK.get)
                    cats.append(c)
                    why.append(f"lock {l['type']} (this function): {c} {'; '.join(r for f in mine for r in (f.get('review') or []))[:300]}")
                elif hit:
                    cats.append('A')
                    why.append(f"lock {l['type']}: function neither locks it nor touches its fields; struct {l['category']}")
                continue
            if hit:
                cats.append(l['category'])
                why.append(f"lock {l['type']}: {l['category']} {l['plan']} {'; '.join(l.get('review') or [])[:300]}")
    if not cats:
        return 'X', ['analyzed; no resource or lock attributed to this function']
    return max(cats, key=RANK.get), why


def pkgname_of(src):
    for ln in src:
        m = re.match(r'\s*package\s+(\w+)', ln)
        if m:
            return m.group(1)
    return ''


def run_repo(binary, outdir, repo, commit, rows, log):
    work = Path(tempfile.mkdtemp(prefix='rf_', dir=outdir / 'clones'))
    clone = work / 'r'
    out = []
    try:
        ok = subprocess.run(['git', 'clone', '-q', '--filter=blob:none', '--no-checkout', f'https://github.com/{repo}', str(clone)],
                            capture_output=True, text=True, timeout=900, env=env('linux')).returncode == 0 and \
             subprocess.run(['git', 'checkout', '-q', commit], cwd=clone, capture_output=True, timeout=900, env=env('linux')).returncode == 0
        for row in rows:
            if not ok:
                out.append({**row, 'rescflow': 'NA', 'why': ['clone failed']})
                continue
            f = clone / row['file']
            src = f.read_text(errors='replace').splitlines() if f.exists() else []
            recv, st, en = locate(clone, row) if f.exists() else (None, row['line'], row['line'])
            body = '\n'.join(src[st - 1:en])
            pkgdir = str(Path(row['file']).parent)
            key = re.sub(r'[^\w.-]', '_', f"{repo}@{commit[:10]}@{pkgdir}")
            t = time.time()
            res = analyze_pkg(binary, clone, pkgdir if pkgdir != '.' else '', outdir, key)
            cat, why = judge(row, res, recv or '', body)
            out.append({**row, 'rescflow': cat, 'why': why, 'goos': res.get('goos'), 'secs': round(time.time() - t, 1),
                        'recv': recv, 'span': [st, en], 'pkgkey': key, 'body': body[:20000]})
            log(f"{row['set']:<10} {row['group']:<4} {repo}:{row['func']} -> {cat} (labels {row['l1']}/{row['l2']})")
    finally:
        shutil.rmtree(work, ignore_errors=True)
    return out


def main():
    binary = str(Path(sys.argv[1]).resolve())
    tag = sys.argv[2]
    sets = next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--sets=')), 'main/dev,main/test,fresh/test').split(',')
    jobs = int(next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--jobs=')), '3'))
    outdir = ROOT / 'results' / 'real' / tag
    (outdir / 'pkgs').mkdir(parents=True, exist_ok=True)
    (outdir / 'clones').mkdir(exist_ok=True)
    rows = [r for r in load_labels() if r['set'] in sets]
    done_path = outdir / 'functions.jsonl'
    done = {json.loads(l)['url'] for l in done_path.read_text().splitlines()} if done_path.exists() else set()
    byrepo = {}
    for r in rows:
        if r['url'] not in done:
            byrepo.setdefault((r['repo'], r['commit']), []).append(r)
    lock = threading.Lock()
    gate = threading.Condition()
    state = {'active': 0, 'cleaning': False}
    logf = open(outdir / 'run.log', 'a')

    def log(s):
        with lock:
            print(s, flush=True)
            logf.write(s + '\n')
            logf.flush()

    def task(item):
        (repo, commit), rs = item
        with gate:
            while state['cleaning']:
                gate.wait()
            state['active'] += 1
        try:
            res = run_repo(binary, outdir, repo, commit, rs, log)
        finally:
            with gate:
                state['active'] -= 1
                gate.notify_all()
        with lock:
            with open(done_path, 'a') as fh:
                for x in res:
                    fh.write(json.dumps(x) + '\n')
        # keep the module cache bounded
        mc = TOOLS / 'gopath' / 'pkg' / 'mod'
        try:
            size = int(subprocess.run(['du', '-sk', str(mc)], capture_output=True, text=True).stdout.split()[0])
            if size > 5 * 1024 * 1024:
                with gate:
                    if state['cleaning']:
                        return
                    state['cleaning'] = True
                    while state['active'] > 0:
                        gate.wait()
                log(f'module cache {size // 1024} MB: cleaning')
                subprocess.run(['go', 'clean', '-modcache'], env=env('linux'), capture_output=True)
                subprocess.run(['go', 'clean', '-cache'], env=env('linux'), capture_output=True)
                with gate:
                    state['cleaning'] = False
                    gate.notify_all()
        except Exception:
            pass

    log(f'start {time.ctime()} binary={binary} sets={sets} functions={len(rows)} remaining={sum(len(v) for v in byrepo.values())} repos={len(byrepo)}')
    with ThreadPoolExecutor(jobs) as ex:
        list(ex.map(task, sorted(byrepo.items())))
    log(f'done {time.ctime()}')


if __name__ == '__main__':
    main()
