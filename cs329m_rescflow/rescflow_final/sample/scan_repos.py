#!/usr/bin/env python3
"""Step 2: walk the frame in a seeded random order and check each repo's eligibility.

For each repo (order = random.Random(329).sample(frame)):
  shallow-clone the default branch, pin the commit, run funcscan, then delete the clone.
Eligibility (all must hold):
  E1 repo size <= 300 MB          E2 go.mod at the repo root
  E3 has _test.go files            E4 500 <= non-test, non-generated Go lines <= 300,000
  E5 at least one function that opens a file, uses database/sql, or takes a lock
Each repo is assigned dev (20%) or test (80%) by a hash of its name, independent of order.
Scanning stops when every group has >= TARGET eligible test repos (or the frame runs out).
Results: scan_<frame>.json (resumable).
Usage: /usr/bin/python3 scan_repos.py main|fresh
"""
import hashlib, json, os, random, shutil, subprocess, sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SCAN_TMP = Path(sys.argv[2]) if len(sys.argv) > 2 else HERE / '_clones'
SEED = 329
TARGET = {'main': 40, 'fresh': 15}
MAX_SCAN = {'main': 450, 'fresh': 400}


def split(repo):
    h = int(hashlib.sha256(f'{SEED}:{repo}'.encode()).hexdigest(), 16)
    return 'dev' if h % 5 == 0 else 'test'


def scan(rec):
    repo = rec['repo']
    r = {'repo': repo, 'split': split(repo), 'stars': rec['stars'], 'created': rec['created'], 'license': rec['license']}
    if rec['size_kb'] > 300_000:
        return {**r, 'eligible': False, 'reason': 'E1 repo larger than 300 MB'}
    d = SCAN_TMP / repo.replace('/', '__')
    shutil.rmtree(d, ignore_errors=True)
    try:
        c = subprocess.run(['git', 'clone', '-q', '--depth=1', '--no-tags', f'https://github.com/{repo}.git', str(d)],
                           capture_output=True, text=True, timeout=300, env={**os.environ, 'GIT_TERMINAL_PROMPT': '0'})
        if c.returncode != 0:
            return {**r, 'eligible': False, 'reason': 'clone failed: ' + c.stderr.strip()[-200:]}
        r['commit'] = subprocess.run(['git', '-C', str(d), 'rev-parse', 'HEAD'], capture_output=True, text=True).stdout.strip()
        if not (d / 'go.mod').exists():
            return {**r, 'eligible': False, 'reason': 'E2 no go.mod at repo root'}
        r['module'] = next((l.split()[1] for l in (d / 'go.mod').read_text(errors='replace').splitlines() if l.startswith('module ')), '')
        s = json.loads(subprocess.run([str(HERE / 'funcscan' / 'funcscan'), str(d)], capture_output=True, text=True, timeout=600).stdout)
        funcs = s['funcs'] or []
        r.update(go_files=s['go_files'], test_files=s['test_files'], go_lines=s['go_lines'])
        r['n_funcs'] = {g: sum(g in f['groups'] for f in funcs) for g in ('file', 'db', 'lock')}
        r['funcs'] = funcs
        if s['test_files'] == 0:
            return {**r, 'eligible': False, 'reason': 'E3 no test files'}
        if not 500 <= s['go_lines'] <= 300_000:
            return {**r, 'eligible': False, 'reason': f"E4 {s['go_lines']} Go lines outside 500..300000"}
        if not funcs:
            return {**r, 'eligible': False, 'reason': 'E5 no file/db/lock functions'}
        return {**r, 'eligible': True}
    except Exception as e:  # timeouts, bad JSON
        return {**r, 'eligible': False, 'reason': f'error: {type(e).__name__}: {str(e)[:200]}'}
    finally:
        shutil.rmtree(d, ignore_errors=True)


def main():
    name = sys.argv[1]
    frame = json.loads((HERE / f'frame_{name}.json').read_text())['repos']
    order = random.Random(SEED).sample(frame, len(frame))
    out_f = HERE / f'scan_{name}.json'
    done = json.loads(out_f.read_text()) if out_f.exists() else []
    seen = {x['repo'] for x in done}
    SCAN_TMP.mkdir(parents=True, exist_ok=True)

    def counts():
        return {g: sum(1 for x in done if x['eligible'] and x['split'] == 'test' and x['n_funcs'][g] > 0)
                for g in ('file', 'db', 'lock')}

    for i, rec in enumerate(order):
        if all(v >= TARGET[name] for v in counts().values()) or len(done) >= MAX_SCAN[name]:
            break
        if rec['repo'] in seen:
            continue
        x = scan(rec)
        x['order'] = i
        done.append(x)
        out_f.write_text(json.dumps(done))
        print(i, x['repo'], x['eligible'], x.get('reason', x.get('n_funcs')), counts(), flush=True)
    print('scanned', len(done), 'eligible', sum(x['eligible'] for x in done), 'test-repo counts', counts())


if __name__ == '__main__':
    main()
