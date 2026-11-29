#!/usr/bin/env python3
"""Run the current RescFlow analyzer over the real-world corpus and summarize.

Usage: /usr/bin/python3 eval/corpus_v2.py <rescflow binary> [--workers=3] [--timeout=300]

Corpus: corpus/manifest.json (26 pinned repositories, cloned under ~/rescflow-tools/corpus/repos).
One analyzer process per package (CGO_ENABLED=0), wall-clock timeout per package. Raw JSON goes to
~/rescflow-tools/corpus/v2_out/<repo>/<pkg>.json; the summary to results/v2/corpus_v2.{json,txt},
and every finding the audit samples from to results/v2/corpus_v2_findings.json.
"""
import json, os, subprocess, sys, time
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
CORPUS = Path.home() / 'rescflow-tools' / 'corpus'
OUT = CORPUS / 'v2_out'


def env():
    e = dict(os.environ)
    e['CGO_ENABLED'] = '0'
    e['GOFLAGS'] = '-buildvcs=false -modcacherw'
    return e


def packages(repo):
    p = subprocess.run(['go', 'list', './...'], cwd=repo, capture_output=True, text=True, env=env())
    return [x for x in p.stdout.split() if x]


def run_one(binary, repo, pkg, timeout):
    t0 = time.time()
    try:
        p = subprocess.run([binary, '-C', str(repo), '-format', 'json', pkg], capture_output=True, text=True,
                           timeout=timeout, env=env())
    except subprocess.TimeoutExpired:
        return {'pkg': pkg, 'status': 'timeout', 'sec': timeout}
    sec = time.time() - t0
    if p.returncode not in (0, 2) or not p.stdout.strip().startswith('{'):
        return {'pkg': pkg, 'status': 'crash', 'sec': sec, 'stderr': p.stderr[-1500:]}
    d = OUT / repo.name
    d.mkdir(parents=True, exist_ok=True)
    (d / (pkg.replace('/', '_') + '.json')).write_text(p.stdout)
    rep = json.loads(p.stdout)
    analyzed = all(x.get('analyzed') for x in rep.get('packages', [])) if rep.get('packages') else False
    return {'pkg': pkg, 'status': 'ok' if analyzed else 'not-analyzed', 'sec': sec, 'report': rep}


def main():
    binary = os.path.abspath(sys.argv[1])
    workers = int(next((a.split('=')[1] for a in sys.argv if a.startswith('--workers=')), '3'))
    timeout = int(next((a.split('=')[1] for a in sys.argv if a.startswith('--timeout=')), '300'))
    manifest = json.loads((ROOT / 'corpus' / 'manifest.json').read_text())
    repos = manifest['repos'] if isinstance(manifest, dict) else manifest
    jobs = []
    for r in repos:
        name = Path(r['dir']).name if r.get('dir') else (r['url'].rstrip('/').split('/')[-2] + '__' + r['url'].rstrip('/').split('/')[-1])
        repo = CORPUS / 'repos' / name
        for pkg in packages(repo):
            jobs.append((r, repo, pkg))
    print(f'{len(jobs)} packages in {len(repos)} repos', flush=True)
    results = []
    with ThreadPoolExecutor(workers) as ex:
        futs = [(r, ex.submit(run_one, binary, repo, pkg, timeout)) for r, repo, pkg in jobs]
        for r, f in futs:
            res = f.result()
            res['repo'] = r.get('repo') or r['url'].split('github.com/')[-1]
            res['category_repo'] = r.get('category', '')
            results.append(res)
    status = Counter(x['status'] for x in results)
    recs, decs, locks, findings = [], [], [], []
    byrepo = defaultdict(lambda: Counter())
    creasons = Counter()
    lock_status = Counter()
    lock_creasons = Counter()
    times = sorted(x['sec'] for x in results if x['status'] in ('ok', 'not-analyzed'))
    for x in results:
        rep = x.get('report')
        if not rep:
            continue
        dec = {d['resource']: d for d in (rep.get('decisions') or [])}
        for rec in (rep.get('records') or []):
            d = dec.get(rec['id'], {})
            cat = d.get('category', '?')
            kind = rec.get('kind') or 'file'
            byrepo[x['repo']][f'{kind}:{cat}'] += 1
            recs.append((kind, cat))
            for rv in d.get('review', []):
                key = rv.split('(')[0].split(':')[0].strip()[:70]
                creasons[key] += 1
            findings.append({'type': 'resource', 'repo': x['repo'], 'pkg': x['pkg'], 'kind': kind, 'id': rec['id'],
                             'var': rec['var'], 'func': rec['func'], 'category': cat, 'plan': d.get('plan'),
                             'review': d.get('review', []), 'facts': d.get('facts', [])[:8]})
        for lr in (rep.get('locks') or []):
            byrepo[x['repo']][f"lock:{lr['category']}"] += 1
            locks.append(lr['category'])
            for f in lr['fields']:
                lock_status[f['status']] += 1
            for rv in lr.get('review', []):
                k = ('inconsistent field' if 'is accessed under' in rv else
                     'write under read lock' if 'read lock' in rv else
                     'cross-function critical section' if 'spans functions' in rv else
                     'may still be locked at return' if 'may still be locked' in rv else
                     'self-deadlock' if 'deadlock' in rv else
                     'mutex copied' if 'copied' in rv else
                     'sync.Locker interface' if 'Locker' in rv else
                     'unlock of unlocked' if 'while not locked' in rv or 'only on some paths' in rv else
                     'TryLock' if 'Try' in rv else 'other')
                lock_creasons[k] += 1
            findings.append({'type': 'lock', 'repo': x['repo'], 'pkg': x['pkg'], 'struct': lr['type'],
                             'category': lr['category'], 'plan': lr['plan'], 'review': lr.get('review', []),
                             'fields': lr['fields'], 'helpers': lr.get('locked_helpers', []), 'facts': lr['facts']})
    kc = Counter(recs)
    summary = {
        'binary': binary, 'packages': len(results), 'status': dict(status),
        'time_median_s': times[len(times) // 2] if times else None, 'time_max_s': times[-1] if times else None,
        'time_total_s': sum(times),
        'resource_records': len(recs), 'resource_by_kind_category': {f'{k}:{c}': n for (k, c), n in sorted(kc.items())},
        'resource_C_reasons': creasons.most_common(25),
        'lock_structs': len(locks), 'lock_categories': dict(Counter(locks)),
        'lock_field_status': dict(lock_status), 'lock_C_reasons': lock_creasons.most_common(),
        'per_repo': {k: dict(v) for k, v in sorted(byrepo.items())},
        'crashes': [x for x in results if x['status'] == 'crash'][:20],
        'timeouts': [x['pkg'] for x in results if x['status'] == 'timeout'],
    }
    od = ROOT / 'results' / 'v2'
    od.mkdir(parents=True, exist_ok=True)
    (od / 'corpus_v2.json').write_text(json.dumps(summary, indent=1))
    (od / 'corpus_v2_findings.json').write_text(json.dumps(findings, indent=1))
    lines = [f"RescFlow v2 over the corpus: {len(results)} packages, status {dict(status)}",
             f"time per package: median {summary['time_median_s']:.2f}s, max {summary['time_max_s']:.1f}s, total {summary['time_total_s']:.0f}s",
             f"resource records: {len(recs)}  by kind:category {summary['resource_by_kind_category']}",
             'resource C reasons:'] + [f'  {n:4d}  {k}' for k, n in creasons.most_common(25)] + [
             f"lock reports (structs/package mutexes): {len(locks)}  categories {dict(Counter(locks))}",
             f"lock field status: {dict(lock_status)}",
             'lock C reasons:'] + [f'  {n:4d}  {k}' for k, n in lock_creasons.most_common()] + ['per repo:'] + [
             f'  {k:28s} {dict(v)}' for k, v in sorted(byrepo.items())]
    if summary['crashes']:
        lines.append('crashes:')
        for c in summary['crashes']:
            lines.append(f"  {c['pkg']}: {c.get('stderr', '')[-300:]}")
    (od / 'corpus_v2.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))


if __name__ == '__main__':
    main()
