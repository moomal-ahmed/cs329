#!/usr/bin/env python3
"""Differential test of externally produced translations (e.g. LLM agents) against Go.

Usage: /usr/bin/python3 eval/translations_diff.py <programs dir> <translations dir> <outdir> <name> [--input=FILE]

<translations dir>/<program>/ is a Cargo project (binary target), or contains only REVIEW.md
(the translator declined). The same run matrix as eval/differential.py is used: every
`mode == "x"` literal plus the empty mode; fakedb faults (begin/exec/commit/rollback k=1..3)
for programs importing fakedb; OS-level faults on the input file for file programs (k-th open
fails, first close fails); a missing file; no arguments. Compared: stdout, exit code, first
stderr line and, for file programs, the OS open/close order. Also counted: lines of Rust,
files using `unsafe`, and `// REVIEW:` markers.
"""
import json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))
from ostrace import run_traced, canonical  # noqa: E402


def sh(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def run_os(exe, args, env, inp, inject):
    try:
        rc, out, err, ev = run_traced(str(exe), args, str(inp), inject=inject, env=env, timeout=20)
    except subprocess.TimeoutExpired:
        return {'rc': 'timeout', 'out': '', 'err1': '', 'os': None}
    return {'rc': rc, 'out': out, 'err1': (err.splitlines() or [''])[0], 'os': None if ev is None else canonical(ev, str(inp))}


def main():
    a = [x for x in sys.argv[1:] if not x.startswith('--')]
    progs, trans, outdir, name = Path(a[0]).resolve(), Path(a[1]).resolve(), Path(a[2]).resolve(), a[3]
    given = next((x.split('=', 1)[1] for x in sys.argv if x.startswith('--input=')), None)
    work = Path(tempfile.mkdtemp(prefix='rf-tdiff-')).resolve()
    inp = work / 'input.txt'
    inp.write_text(Path(given).read_text() if given else 'resource fixture\n')
    env = dict(os.environ)
    rows = []
    for pd in sorted(p for p in progs.iterdir() if (p / 'main.go').exists()):
        src = (pd / 'main.go').read_text()
        td = trans / pd.name
        row = {'program': pd.name, 'runs': []}
        rows.append(row)
        rs_files = list(td.rglob('*.rs')) if td.exists() else []
        row['rust_lines'] = sum(len(f.read_text().splitlines()) for f in rs_files)
        row['unsafe'] = any(re.search(r'\bunsafe\b', f.read_text()) for f in rs_files)
        row['review_markers'] = sum(f.read_text().count('REVIEW') for f in rs_files) + (1 if (td / 'REVIEW.md').exists() else 0)
        if not (td / 'Cargo.toml').exists():
            row['status'] = 'declined' if (td / 'REVIEW.md').exists() else 'missing'
            continue
        b = sh(['cargo', 'build', '--release', '-q'], cwd=td, env=dict(env, CARGO_TARGET_DIR=str(work / 'target' / pd.name), RUSTFLAGS='-Awarnings'))
        if b.returncode != 0:
            row['status'], row['err'] = 'compile_failed', b.stderr[-2000:]
            continue
        bins = [p for p in (work / 'target' / pd.name / 'release').iterdir() if p.is_file() and os.access(p, os.X_OK) and not p.name.endswith('.d')]
        rs = bins[0]
        gob = work / f'go_{pd.name}'
        sh(['go', 'build', '-o', str(gob), '.'], cwd=pd, env=env)
        modes = [''] + sorted(set(re.findall(r'mode == "(\w+)"', src)))
        db = 'fakedb' in src
        files = 'os.Open' in src or 'os.Create' in src
        matrix = []
        for m in modes:
            argv = [str(inp), m] if m else [str(inp)]
            matrix.append((argv, None, f"mode={m or '-'}"))
            if db:
                matrix += [(argv, f'{op}:{k}', f"mode={m or '-'} db={op}:{k}") for op in ('begin', 'exec', 'commit', 'rollback') for k in (1, 2, 3)]
            if files:
                base = run_os(gob, argv, env, inp, None)['os'] or ''
                toks = base.split()
                for k in range(1, sum(t.startswith('o') for t in toks) + 1):
                    matrix.append((argv, f'os:openat:{k}:EMFILE', f"mode={m or '-'} open#{k} fails"))
                if any(t.startswith('c') for t in toks):
                    matrix.append((argv, 'os:close:1:EIO', f"mode={m or '-'} first close fails"))
        matrix += [([str(work / 'missing.txt')], None, 'missing file'), ([], None, 'no arguments')]
        for argv, inj, label in matrix:
            e = dict(env)
            e.pop('RF_FAKEDB_FAIL', None)
            osinj = inj[3:] if inj and inj.startswith('os:') else None
            if inj and not osinj:
                e['RF_FAKEDB_FAIL'] = inj
            g, r = run_os(gob, argv, e, inp, osinj), run_os(rs, argv, e, inp, osinj)
            if not files:
                g.pop('os'), r.pop('os')
            if osinj and (g.get('os') is None or r.get('os') is None):
                continue
            row['runs'].append({'run': label, 'match': g == r, **({} if g == r else {'go': g, 'rust': r})})
        row['status'] = 'matches_go' if all(x['match'] for x in row['runs']) else 'differs'
    s = {'programs': len(rows), 'compiled': sum(r['status'] in ('matches_go', 'differs') for r in rows),
         'matches_go': sum(r['status'] == 'matches_go' for r in rows), 'declined': sum(r['status'] == 'declined' for r in rows),
         'runs': sum(len(r['runs']) for r in rows), 'runs_identical': sum(x['match'] for r in rows for x in r['runs']),
         'rust_lines': sum(r['rust_lines'] for r in rows), 'files_with_unsafe': sum(r['unsafe'] for r in rows),
         'programs_with_review_markers': sum(r['review_markers'] > 0 for r in rows)}
    outdir.mkdir(parents=True, exist_ok=True)
    (outdir / f'{name}.json').write_text(json.dumps({'summary': s, 'rows': rows}, indent=1))
    lines = [f'{name}: {s}'] + [f"  {r['program']:36s} {r['status']:14s} runs {sum(x['match'] for x in r['runs'])}/{len(r['runs'])} lines {r['rust_lines']} unsafe {r['unsafe']} review {r['review_markers']}" for r in rows]
    for r in rows:
        for x in r['runs']:
            if not x['match']:
                lines.append(f"    DIFF {r['program']} {x['run']}: go={str(x['go'])[:200]} rust={str(x['rust'])[:200]}")
    (outdir / f'{name}.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))
    shutil.rmtree(work, ignore_errors=True)


if __name__ == '__main__':
    main()
