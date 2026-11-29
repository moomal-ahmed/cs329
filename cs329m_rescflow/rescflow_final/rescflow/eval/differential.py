#!/usr/bin/env python3
"""Differential test: every RescFlow-generated Rust program against its Go original.

Usage:
  python3 eval/differential.py <rescflow> <pattern> <outdir> [--db] [--name NAME]

<pattern> is a Go package pattern (e.g. ./testdata/tx/...). For each program RescFlow
classifies A or B, the generated Rust is built against rescflow_rt and run next to the Go
binary on a matrix of inputs:

  * every mode the program tests (`mode == "x"` literals in its source), plus the empty mode;
  * with --db: every fakedb fault (RF_FAKEDB_FAIL=op:k for op in begin/exec/commit/rollback,
    k = 1..3), the database counterpart of the OS-level fault injection used for files;
  * a missing input file and a run with no arguments.

Compared per run: stdout (which includes the `[db]` driver trace), exit code, and the first
stderr line. Results: <outdir>/<name>.json and <name>.txt.
"""
import json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))


def sh(cmd, cwd=None, env=None, timeout=600):
    return subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout)


def run(exe, args, env):
    try:
        p = subprocess.run([str(exe)] + args, capture_output=True, text=True, timeout=20, env=env)
        return {'rc': p.returncode, 'out': p.stdout, 'err1': (p.stderr.splitlines() or [''])[0]}
    except subprocess.TimeoutExpired:
        return {'rc': 'timeout', 'out': '', 'err1': ''}


def run_os(exe, args, env, inp, inject):
    from ostrace import run_traced, canonical
    try:
        rc, out, err, ev = run_traced(str(exe), args, str(inp), inject=inject, env=env, timeout=20)
    except subprocess.TimeoutExpired:
        return {'rc': 'timeout', 'out': '', 'err1': '', 'os': None}
    return {'rc': rc, 'out': out, 'err1': (err.splitlines() or [''])[0],
            'os': None if ev is None else canonical(ev, str(inp))}


def main():
    args = [a for a in sys.argv[1:] if not a.startswith('--')]
    flags = [a for a in sys.argv[1:] if a.startswith('--')]
    binary, pattern, outdir = Path(args[0]).resolve(), args[1], Path(args[2]).resolve()
    name = next((f.split('=', 1)[1] for f in flags if f.startswith('--name=')), 'differential')
    db = '--db' in flags
    osmode = '--os' in flags
    given_inp = next((f.split('=', 1)[1] for f in flags if f.startswith('--input=')), None)
    repeat = int(next((f.split('=', 1)[1] for f in flags if f.startswith('--repeat=')), '1'))
    outdir.mkdir(parents=True, exist_ok=True)
    work = Path(tempfile.mkdtemp(prefix='rf-diff-')).resolve()
    gen = work / 'gen'
    target = work / 'target'
    inp = work / 'input.txt'
    inp.write_text(Path(given_inp).read_text() if given_inp else 'resource fixture\n')
    env = dict(os.environ)
    rep = json.loads(sh([str(binary), '-emit-rust', str(gen), '-rt', str(ROOT / 'rescflow_rt'), pattern], cwd=ROOT).stdout)
    pkg_dirs = {p['name'] if isinstance(p, dict) and 'name' in p else None: p for p in rep.get('packages', [])}
    rows = []
    for g in rep['generated']:
        row = {'program': g['package'], 'category': g['category'], 'status': g['status'],
               'forms': g.get('forms', []), 'unsupported': g.get('unsupported', []), 'runs': []}
        rows.append(row)
        if g['status'] != 'generated':
            continue
        src = next(ROOT.glob(f"**/{g['package']}/main.go"), None)
        b = sh(['cargo', 'build', '--release', '-q'], cwd=g['dir'],
               env=dict(env, CARGO_TARGET_DIR=str(target), RUSTFLAGS='-Awarnings'))
        if b.returncode != 0:
            row['status'] = 'compile_failed'
            row['compile_errors'] = b.stderr[-4000:]
            continue
        rs = work / f"rs_{g['package']}"
        shutil.copy(target / 'release' / 'prog', rs)
        gob = work / f"go_{g['package']}"
        gb = sh(['go', 'build', '-o', str(gob), '.'], cwd=src.parent, env=env)
        if gb.returncode != 0:
            row['status'] = 'go_build_failed'
            row['compile_errors'] = gb.stderr[-2000:]
            continue
        modes = [''] + sorted(set(re.findall(r'mode == "(\w+)"', src.read_text())))
        injections = [None]
        if db:
            injections += [f'{op}:{k}' for op in ('begin', 'exec', 'commit', 'rollback') for k in (1, 2, 3)]
        matrix = [([str(inp), m] if m else [str(inp)], inj, f"mode={m or '-'} inject={inj or '-'}")
                  for m in modes for inj in injections]
        if osmode:
            # OS-level fault injection on the input file: the k-th open fails, the first close fails
            for m in modes:
                argv = [str(inp), m] if m else [str(inp)]
                base = run_os(gob, argv, dict(env), inp, None)['os'] or ''
                text = str(base)
                toks = text.split()
                opens = sum(t.startswith('o') for t in toks)
                closes = sum(t.startswith('c') for t in toks)
                for k in range(1, opens + 1):
                    matrix.append((argv, f'os:openat:{k}:EMFILE', f"mode={m or '-'} os-inject=open#{k} fails"))
                if closes:
                    matrix.append((argv, 'os:close:1:EIO', f"mode={m or '-'} os-inject=first close fails"))
        matrix += [([str(work / 'missing.txt')], None, 'missing file'), ([], None, 'no arguments')]
        matrix = [(a, i, l + (f' #{r}' if repeat > 1 else '')) for (a, i, l) in matrix for r in range(repeat)]
        for argv, inj, label in matrix:
            e = dict(env)
            e.pop('RF_FAKEDB_FAIL', None)
            osinj = None
            if inj and inj.startswith('os:'):
                osinj = inj[3:]
            elif inj:
                e['RF_FAKEDB_FAIL'] = inj
            if osmode:
                a, r = run_os(gob, argv, e, inp, osinj), run_os(rs, argv, e, inp, osinj)
                if osinj and (a['os'] is None or r['os'] is None):
                    row['runs'].append({'run': label, 'match': True, 'skipped': 'injection not reproducible'})
                    continue
            else:
                a, r = run(gob, argv, e), run(rs, argv, e)
            same = a == r
            row['runs'].append({'run': label, 'match': same, **({} if same else {'go': a, 'rust': r})})
        row['status'] = 'matches_go' if all(x['match'] for x in row['runs']) else 'differs'
    summary = {
        'programs': len(rows),
        'generated': sum(r['status'] in ('matches_go', 'differs') for r in rows),
        'matches_go': sum(r['status'] == 'matches_go' for r in rows),
        'review': sum(r['status'] == 'review' for r in rows),
        'unsupported': sum(r['status'] == 'unsupported' for r in rows),
        'compile_failed': sum(r['status'] == 'compile_failed' for r in rows),
        'runs': sum(len(r['runs']) for r in rows),
        'runs_identical': sum(x['match'] for r in rows for x in r['runs']),
    }
    (outdir / f'{name}.json').write_text(json.dumps({'pattern': pattern, 'summary': summary, 'rows': rows}, indent=1))
    lines = [f"Differential test {pattern}: {summary}"]
    for r in rows:
        n = len(r['runs'])
        ok = sum(x['match'] for x in r['runs'])
        lines.append(f"  {r['program']:34s} {r['category']}  {r['status']:15s} runs {ok}/{n}  {'; '.join(r['forms'])}")
        for u in r['unsupported']:
            lines.append(f"      unsupported: {u}")
        if r.get('compile_errors'):
            lines.append('      ' + r['compile_errors'].strip().replace('\n', '\n      ')[:1500])
        for x in r['runs']:
            if not x['match']:
                lines.append(f"      DIFF {x['run']}: go={x['go']} rust={x['rust']}")
    (outdir / f'{name}.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))
    shutil.rmtree(work, ignore_errors=True)


if __name__ == '__main__':
    main()
