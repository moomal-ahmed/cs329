#!/usr/bin/env python3
"""Run RescFlow on the buggy and fixed commit of every bug-fix pair (sample/bugfix_labels_settled.csv).

Usage: /usr/bin/python3 eval/bugfix_eval.py <rescflow binary> <tag> [--split=dev,test] [--jobs=2]
       [--also=<binary2>:<tag2>]   (analyze each clone with a second binary too; one clone, two results)

For each pair: the non-test .go files the PR changes, and the functions whose bodies contain a
changed line (on each side of the diff), are found by parsing (eval/funcspans). RescFlow analyzes
each changed package at both commits (static analysis only, CGO off; GOOS linux, then darwin,
then windows). For each side we record every C decision/lock report attributed to a changed
function (same attribution as eval/real_eval.py). Outcomes per pair:
  flag_buggy  - RescFlow reports C for a changed function at the buggy commit
  flag_fixed  - same at the fixed commit
  NA          - no changed package could be analyzed at the buggy commit
Writes results/real/<tag>/bugfix.jsonl.
"""
import csv, json, re, shutil, subprocess, sys, tempfile, threading, time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import real_eval as R

SPANS = str(R.TOOLS / 'funcspans')


def changed(clone, a, b):
    """{file: (old_lines, new_lines)} for non-test .go files."""
    out = subprocess.run(['git', 'diff', '-U0', '--no-renames', a, b, '--', '*.go'], cwd=clone, capture_output=True, text=True).stdout
    res, cur = {}, None
    for ln in out.splitlines():
        if ln.startswith('diff --git'):
            m = re.search(r' b/(.+)$', ln)
            cur = m.group(1) if m else None
            if cur and (cur.endswith('_test.go') or '/vendor/' in cur or cur.startswith('vendor/')):
                cur = None
            if cur:
                res.setdefault(cur, (set(), set()))
        elif cur and ln.startswith('@@'):
            m = re.match(r'@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@', ln)
            o, oc, n, nc = int(m.group(1)), int(m.group(2) or 1), int(m.group(3)), int(m.group(4) or 1)
            res[cur][0].update(range(o, o + max(oc, 1)))
            res[cur][1].update(range(n, n + max(nc, 1)))
    return res


def funcs_touched(clone, files_lines):
    paths = [f for f in files_lines if (clone / f).exists()]
    if not paths:
        return []
    out = subprocess.run([SPANS] + paths, cwd=clone, capture_output=True, text=True).stdout
    res = []
    for ln in out.splitlines():
        f, recv, name, s, e = ln.split('\t')
        if any(int(s) <= x <= int(e) for x in files_lines[f]):
            res.append({'file': f, 'recv': recv, 'name': name})
    return res


def side(binary, clone, commit, ch, idx, outdir, repo, group):
    subprocess.run(['git', 'checkout', '-q', '-f', commit], cwd=clone, capture_output=True)
    fl = {f: v[idx] for f, v in ch.items()}
    fns = funcs_touched(clone, fl)
    pkgs = sorted({str(Path(f['file']).parent) for f in fns})
    flags, analyzed, why = [], False, []
    for pd in pkgs:
        key = re.sub(r'[^\w.-]', '_', f"bf_{repo}@{commit[:10]}@{pd}")
        res = R.analyze_pkg(binary, clone, pd if pd != '.' else '', outdir, key)
        if not res.get('analyzed'):
            why.append(res.get('why', ''))
            continue
        analyzed = True
        for fn in [f for f in fns if str(Path(f['file']).parent) == pd]:
            for d in res['decisions']:
                rec = res['records'].get(d['resource'], {})
                funcs = {d['func'], rec.get('func', '')} | set(rec.get('event_funcs', []))
                if d['category'] == 'C' and any(R.fn_match(q, '', fn['name'], fn['recv']) for q in funcs if q):
                    flags.append(f"{fn['name']}: {d['var']} ({rec.get('kind')}) {'; '.join(d.get('review') or [])[:250]}")
            if group == 'lock' and fn['recv']:
                for l in res['locks']:
                    if l['type'] == fn['recv'] and l['category'] == 'C':
                        flags.append(f"{fn['name']}: lock {l['type']} {'; '.join(l.get('review') or [])[:250]}")
    return {'funcs': [f"{f['recv']+'.' if f['recv'] else ''}{f['name']}" for f in fns], 'analyzed': analyzed,
            'flags': sorted(set(flags)), 'why': why}


def run_pair(binary, outdir, row, log, also=None):
    work = Path(tempfile.mkdtemp(prefix='bf_', dir=outdir / 'clones'))
    clone = work / 'r'
    repo = row['url'].split('github.com/')[1].split('/pull/')[0]
    try:
        ok = subprocess.run(['git', 'clone', '-q', '--filter=blob:none', '--no-checkout', f'https://github.com/{repo}', str(clone)],
                            capture_output=True, timeout=1800, env=R.env('linux')).returncode == 0
        if ok:
            for c in (row['buggy_commit'], row['fixed_commit']):
                subprocess.run(['git', 'fetch', '-q', '--filter=blob:none', 'origin', c], cwd=clone, capture_output=True, timeout=900)
        if not ok:
            return {**row, 'outcome': 'NA', 'why': 'clone failed'}
        ch = changed(clone, row['buggy_commit'], row['fixed_commit'])
        outs = []
        for bin_, od in [(binary, outdir)] + ([also] if also else []):
            b = side(bin_, clone, row['buggy_commit'], ch, 0, od, repo, row['group'])
            f = side(bin_, clone, row['fixed_commit'], ch, 1, od, repo, row['group'])
            out = {**row, 'buggy': b, 'fixed': f,
                   'outcome': 'NA' if not b['analyzed'] else ('flag' if b['flags'] else 'noflag'),
                   'flag_fixed': bool(f['flags']) if f['analyzed'] else None}
            log(f"{od.name:<9}{row['split']:<4} {row['group']:<4} bug={row['final_bug']} {repo} -> buggy:{out['outcome']} fixed_flag:{out['flag_fixed']}")
            outs.append(out)
        return outs
    finally:
        shutil.rmtree(work, ignore_errors=True)


def main():
    binary = str(Path(sys.argv[1]).resolve())
    tag = sys.argv[2]
    splits = next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--split=')), 'dev,test').split(',')
    jobs = int(next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--jobs=')), '2'))
    outdir = R.ROOT / 'results' / 'real' / tag
    (outdir / 'pkgs').mkdir(parents=True, exist_ok=True)
    (outdir / 'clones').mkdir(exist_ok=True)
    also = next((a.split('=', 1)[1] for a in sys.argv if a.startswith('--also=')), None)
    if also:
        b2, t2 = also.rsplit(':', 1)
        od2 = R.ROOT / 'results' / 'real' / t2
        (od2 / 'pkgs').mkdir(parents=True, exist_ok=True)
        also = (str(Path(b2).resolve()), od2)
    rows = [r for r in csv.DictReader(open(R.SAMPLE / 'bugfix_labels_settled.csv')) if r['split'] in splits]
    path = outdir / 'bugfix.jsonl'
    done = {json.loads(l)['url'] for l in path.read_text().splitlines()} if path.exists() else set()
    rows = [r for r in rows if r['url'] not in done]
    lock = threading.Lock()
    logf = open(outdir / 'bugfix.log', 'a')

    def log(s):
        with lock:
            print(s, flush=True)
            logf.write(s + '\n')
            logf.flush()

    def task(r):
        try:
            res = run_pair(binary, outdir, r, log, also)
        except Exception as e:
            res = [{**r, 'outcome': 'NA', 'why': f'error: {e}'}] * (2 if also else 1)
        if not isinstance(res, list):
            res = [res] * (2 if also else 1)
        with lock:
            for od, x in zip([outdir] + ([also[1]] if also else []), res):
                with open(od / 'bugfix.jsonl', 'a') as fh:
                    fh.write(json.dumps(x) + '\n')
        if jobs == 1:  # cleaning is only safe when nothing else is loading packages
            mc = R.TOOLS / 'gopath' / 'pkg' / 'mod'
            out_du = subprocess.run(['du', '-sk', str(mc)], capture_output=True, text=True).stdout.split() if mc.exists() else []
            size = int(out_du[0]) if out_du else 0
            if size > 5 * 1024 * 1024:
                log(f'module cache {size // 1024} MB: cleaning')
                subprocess.run(['go', 'clean', '-modcache'], env=R.env('linux'), capture_output=True)
                subprocess.run(['go', 'clean', '-cache'], env=R.env('linux'), capture_output=True)

    log(f'start {time.ctime()} pairs={len(rows)}')
    with ThreadPoolExecutor(jobs) as ex:
        list(ex.map(task, rows))
    log(f'done {time.ctime()}')


if __name__ == '__main__':
    main()
