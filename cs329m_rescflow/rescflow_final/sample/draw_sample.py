#!/usr/bin/env python3
"""Step 3: draw the function-level and package-level samples from the scanned, eligible repos.

Function level (analysis accuracy):
  per group (file, db, lock): 100 test + 25 dev functions from the main frame, 30 test functions
  from the fresh (post-cutoff) frame; seeded shuffle; at most 4 functions per repo per group;
  a function enters at most one group.
Package level (end-to-end translation):
  per group: 8 test repos from the main frame + 2 from the fresh frame, and 3 dev repos.
  Candidates need >= 3 functions of that group. Groups are filled rarest first (db, lock, file);
  each repo is used once. A candidate is accepted only if, at its pinned commit and with no
  network services, `go build ./...` succeeds AND its tests compile:
  `go test -count=1 -exec /usr/bin/true ./...` (test binaries are built but never executed;
  running third-party tests belongs in a sandbox during the evaluation itself).
Output: sample_functions.json, sample_packages.json, function_labels.csv
Usage: /usr/bin/python3 draw_sample.py <scratch dir>
"""
import csv, json, os, random, shutil, subprocess, sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SEED = 329
GROUPS = ['db', 'lock', 'file']  # rarest first
FUNC_N = {('main', 'test'): 100, ('main', 'dev'): 25, ('fresh', 'test'): 30}
PKG_N = {('main', 'test'): 8, ('fresh', 'test'): 2, ('main', 'dev'): 3}
CAP = 4
GO = '/Users/moomalahmed/rescflow-tools/go1.27.4/go/bin'


def load(name):
    p = HERE / f'scan_{name}.json'
    return [x for x in json.loads(p.read_text()) if x['eligible']] if p.exists() else []


def draw_functions(repos, frame, split, n, taken):
    out = {}
    for g in GROUPS:
        pool = [(r['repo'], r['commit'], f) for r in repos if r['split'] == split for f in r['funcs'] if g in f['groups']]
        pool.sort(key=lambda x: (x[0], x[2]['file'], x[2]['line']))
        rng = random.Random(f'{SEED}:{frame}:{split}:{g}')
        per_repo, picked = {}, []
        for repo, commit, f in rng.sample(pool, len(pool)):
            key = (repo, f['file'], f['line'])
            if key in taken or per_repo.get(repo, 0) >= CAP:
                continue
            taken.add(key)
            per_repo[repo] = per_repo.get(repo, 0) + 1
            picked.append({'group': g, 'frame': frame, 'split': split, 'repo': repo, 'commit': commit,
                           'file': f['file'], 'line': f['line'], 'end': f['end'], 'func': f['name'],
                           'lines': f['lines'], 'has_defer': f['has_defer'], 'calls': sorted(f['calls']),
                           'url': f"https://github.com/{repo}/blob/{commit}/{f['file']}#L{f['line']}-L{f['end']}"})
            if len(picked) == n:
                break
        out[g] = {'pool_size': len(pool), 'repos_in_pool': len({p[0] for p in pool}), 'drawn': picked}
    return out


def compiles(repo, commit, scratch):
    d = scratch / 'pkg' / repo.replace('/', '__')
    shutil.rmtree(d, ignore_errors=True)
    env = {**os.environ, 'PATH': f'{GO}:/usr/bin:/bin:/opt/homebrew/bin', 'GOTOOLCHAIN': 'local',
           'GOMODCACHE': str(scratch / 'modcache'), 'GOCACHE': str(scratch / 'gocache'),
           'GOFLAGS': '-mod=mod', 'GIT_TERMINAL_PROMPT': '0', 'CGO_ENABLED': '1'}
    try:
        subprocess.run(['git', 'init', '-q', str(d)], check=True)
        subprocess.run(['git', '-C', str(d), 'fetch', '-q', '--depth=1', f'https://github.com/{repo}.git', commit],
                       check=True, timeout=300, capture_output=True, env=env)
        subprocess.run(['git', '-C', str(d), 'checkout', '-q', 'FETCH_HEAD'], check=True, capture_output=True)
        b = subprocess.run(['go', 'build', './...'], cwd=d, capture_output=True, text=True, timeout=900, env=env)
        if b.returncode != 0:
            return False, 'E6 go build failed: ' + b.stderr.strip()[-300:]
        t = subprocess.run(['go', 'test', '-count=1', '-exec', '/usr/bin/true', './...'], cwd=d,
                           capture_output=True, text=True, timeout=1200, env=env)
        if t.returncode != 0:
            return False, 'E7 tests do not compile: ' + (t.stdout + t.stderr).strip()[-300:]
        pk = subprocess.run(['go', 'list', './...'], cwd=d, capture_output=True, text=True, env=env).stdout.split()
        return True, f'{len(pk)} packages build, test binaries compile'
    except subprocess.TimeoutExpired:
        return False, 'E6 build/test compile timed out'
    except subprocess.CalledProcessError as e:
        return False, f'fetch failed: {e}'
    finally:
        shutil.rmtree(d, ignore_errors=True)
        subprocess.run(['go', 'clean', '-modcache'], env=env, capture_output=True)  # keep disk use bounded
        shutil.rmtree(scratch / 'gocache', ignore_errors=True)


def load_checks():
    seen = {}
    for f in ('pkg_checks_seed.json', 'sample_packages.partial.json'):
        p = HERE / f
        if p.exists():
            for v in json.loads(p.read_text()).values():
                for r in v.get('accepted', []):
                    seen[(r['repo'], r['commit'])] = (True, r['check'])
                for r in v.get('rejected', []):
                    if 'timed out' not in r['check']:
                        seen[(r['repo'], r['commit'])] = (False, r['check'])
    return seen


def draw_packages(main, fresh, scratch, log):
    used, out = set(), {}
    seen = load_checks()
    for (frame, split), n in PKG_N.items():
        repos = main if frame == 'main' else fresh
        for g in GROUPS:
            cands = sorted([r for r in repos if r['split'] == split and r['n_funcs'][g] >= 3], key=lambda r: r['repo'])
            rng = random.Random(f'{SEED}:pkg:{frame}:{split}:{g}')
            acc, rej = [], []
            for r in rng.sample(cands, len(cands)):
                if len(acc) == n:
                    break
                if r['repo'] in used:
                    continue
                ok, why = seen.get((r['repo'], r['commit'])) or compiles(r['repo'], r['commit'], scratch)
                print(frame, split, g, r['repo'], ok, why[:120], flush=True)
                (acc if ok else rej).append({'repo': r['repo'], 'commit': r['commit'], 'stars': r['stars'],
                                             'created': r['created'], 'license': r['license'], 'go_lines': r['go_lines'],
                                             'n_funcs': r['n_funcs'], 'test_files': r['test_files'], 'check': why})
                if ok:
                    used.add(r['repo'])
                log.write_text(json.dumps(out | {f'{frame}/{split}/{g}': {'accepted': acc, 'rejected': rej}}, indent=1))
            out[f'{frame}/{split}/{g}'] = {'candidates': len(cands), 'accepted': acc, 'rejected': rej}
    return out


def main():
    scratch = Path(sys.argv[1]).resolve()
    main_r, fresh_r = load('main'), load('fresh')
    taken = set()
    funcs = {f'{fr}/{sp}': draw_functions(main_r if fr == 'main' else fresh_r, fr, sp, n, taken)
             for (fr, sp), n in FUNC_N.items()}
    (HERE / 'sample_functions.json').write_text(json.dumps({'seed': SEED, 'cap_per_repo': CAP, 'sets': funcs}, indent=1))
    with open(HERE / 'function_labels.csv', 'w', newline='') as fh:
        w = csv.writer(fh)
        w.writerow(['set', 'group', 'url', 'func', 'expected_category(A/B/C)_labeler1', 'reason_labeler1',
                    'expected_category(A/B/C)_labeler2', 'reason_labeler2', 'notes'])
        for k, s in funcs.items():
            for g, v in s.items():
                for f in v['drawn']:
                    w.writerow([k, g, f['url'], f['func'], '', '', '', '', ''])
    for k, s in funcs.items():
        print(k, {g: (len(v['drawn']), v['pool_size'], v['repos_in_pool']) for g, v in s.items()})
    if '--no-packages' not in sys.argv:
        pk = draw_packages(main_r, fresh_r, scratch, HERE / 'sample_packages.partial.json')
        (HERE / 'sample_packages.json').write_text(json.dumps({'seed': SEED, 'sets': pk}, indent=1))
        (HERE / 'sample_packages.partial.json').unlink(missing_ok=True)
        for k, v in pk.items():
            print(k, 'accepted', len(v['accepted']), 'of', len(v['accepted']) + len(v['rejected']), 'tried')


if __name__ == '__main__':
    main()
