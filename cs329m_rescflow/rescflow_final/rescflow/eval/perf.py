#!/usr/bin/env python3
"""Performance of RescFlow-generated Rust vs the Go original (proposal experiment 3).

Usage: /usr/bin/python3 eval/perf.py <rescflow> [--runs=15]

Only programs whose generated Rust prints exactly what Go prints are timed (behaviour first).
Each binary runs `runs` times, Go and Rust interleaved to spread machine noise; stdout goes to
/dev/null for the timing runs. Measured: wall-clock time (time.perf_counter around the process),
peak RSS (/usr/bin/time -l "maximum resident set size"), and for Go the number of GC cycles
(GODEBUG=gctrace=1). Reported: median and interquartile range. Results: results/v2/perf.{json,txt}.
"""
import json, os, re, shutil, statistics, subprocess, sys, tempfile, time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def sh(cmd, **kw):
    return subprocess.run(cmd, capture_output=True, text=True, **kw)


def timed(exe, args, env):
    t0 = time.perf_counter()
    p = subprocess.run(['/usr/bin/time', '-l', str(exe)] + args, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE,
                       text=True, env=env)
    dt = time.perf_counter() - t0
    m = re.search(r'(\d+)\s+maximum resident set size', p.stderr)
    return dt, int(m.group(1)) if m else None


def q(xs):
    xs = sorted(xs)
    n = len(xs)
    return {'median': statistics.median(xs), 'q1': xs[n // 4], 'q3': xs[(3 * n) // 4], 'min': xs[0], 'max': xs[-1]}


def main():
    binary = Path(sys.argv[1]).resolve()
    runs = int(next((a.split('=')[1] for a in sys.argv if a.startswith('--runs=')), '15'))
    work = Path(tempfile.mkdtemp(prefix='rf-perf-')).resolve()
    inp = work / 'input.txt'
    inp.write_text('resource fixture\n')
    env = dict(os.environ)
    rep = json.loads(sh([str(binary), '-emit-rust', str(work / 'gen'), '-rt', str(ROOT / 'rescflow_rt'),
                         './testdata/perf/...'], cwd=ROOT).stdout)
    rows = []
    for g in rep['generated']:
        if g['status'] != 'generated':
            rows.append({'program': g['package'], 'status': g['status']})
            continue
        src = ROOT / 'testdata' / 'perf' / g['package']
        b = sh(['cargo', 'build', '--release', '-q'], cwd=g['dir'],
               env=dict(env, CARGO_TARGET_DIR=str(work / 'target'), RUSTFLAGS='-Awarnings'))
        if b.returncode != 0:
            rows.append({'program': g['package'], 'status': 'compile_failed', 'err': b.stderr[-2000:]})
            continue
        rs = work / f"rs_{g['package']}"
        shutil.copy(work / 'target' / 'release' / 'prog', rs)
        gob = work / f"go_{g['package']}"
        sh(['go', 'build', '-o', str(gob), '.'], cwd=src, env=env)
        args = [str(inp)]
        go_out, rs_out = sh([str(gob)] + args, env=env), sh([str(rs)] + args, env=env)
        same = (go_out.stdout, go_out.returncode) == (rs_out.stdout, rs_out.returncode)
        row = {'program': g['package'], 'status': 'timed' if same else 'differs', 'forms': g.get('forms', []),
               'output': go_out.stdout.strip()[-200:]}
        if not same:
            row['go'], row['rust'] = go_out.stdout[-300:], rs_out.stdout[-300:]
            rows.append(row)
            continue
        gc = sh([str(gob)] + args, env=dict(env, GODEBUG='gctrace=1'))
        row['go_gc_cycles'] = len([l for l in gc.stderr.splitlines() if l.startswith('gc ')])
        gt, gm, rt, rm = [], [], [], []
        for _ in range(runs):
            t, m = timed(gob, args, env)
            gt.append(t)
            gm.append(m)
            t, m = timed(rs, args, env)
            rt.append(t)
            rm.append(m)
        row['go_time_s'], row['rust_time_s'] = q(gt), q(rt)
        row['go_rss_mb'], row['rust_rss_mb'] = q([m / 2**20 for m in gm]), q([m / 2**20 for m in rm])
        row['speedup_median'] = row['go_time_s']['median'] / row['rust_time_s']['median']
        rows.append(row)
    out = ROOT / 'results' / 'v2'
    out.mkdir(parents=True, exist_ok=True)
    meta = {'runs': runs, 'machine': sh(['sysctl', '-n', 'machdep.cpu.brand_string']).stdout.strip(),
            'cores': sh(['sysctl', '-n', 'hw.ncpu']).stdout.strip(), 'go': sh(['go', 'version']).stdout.strip(),
            'rustc': sh(['rustc', '-V']).stdout.strip()}
    (out / 'perf.json').write_text(json.dumps({'meta': meta, 'rows': rows}, indent=1))
    lines = [f"Performance: Go vs RescFlow-generated Rust ({runs} interleaved runs each; median [IQR]); {meta}"]
    for r in rows:
        if r['status'] != 'timed':
            lines.append(f"  {r['program']}: {r['status']}")
            continue
        f = lambda d, u: f"{d['median']:.3f}{u} [{d['q1']:.3f}-{d['q3']:.3f}]"
        lines.append(f"  {r['program']:10s} output {r['output']!r}")
        lines.append(f"      time  Go {f(r['go_time_s'], 's')}   Rust {f(r['rust_time_s'], 's')}   Go/Rust {r['speedup_median']:.2f}x")
        lines.append(f"      RSS   Go {f(r['go_rss_mb'], 'MB')}   Rust {f(r['rust_rss_mb'], 'MB')}   Go GC cycles {r['go_gc_cycles']}")
    (out / 'perf.txt').write_text('\n'.join(lines) + '\n')
    print('\n'.join(lines))
    shutil.rmtree(work, ignore_errors=True)


if __name__ == '__main__':
    main()
