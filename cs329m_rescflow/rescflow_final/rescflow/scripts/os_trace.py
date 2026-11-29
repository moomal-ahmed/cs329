#!/usr/bin/env python3
"""OS-level resource trace: when is the real file descriptor opened and closed?

Builds each benchmark natively with Go, with Rustygo, and (patched, see
run_go2rust_patched.py) with Go2Rust; runs each under strace and interleaves
openat/close syscalls on the input file with the program's own stdout lines.
Output: results/os_traces.json (or --out FILE). Requires a Go 1.26 GOROOT and cargo, plus
strace on Linux or tools/rftrace on macOS (scripts/ostrace.py). Rustygo is optional: without
--rustygo (or if the binary does not exist) its column is skipped.
"""
import argparse, json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ostrace  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]
ART = ROOT / 'results/baseline_artifacts'


def sh(cmd, cwd, env, timeout=900):
    p = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout)
    if p.returncode != 0:
        raise RuntimeError(f"{cmd}: {p.stderr[-2000:]}")
    return p


def os_events(trace_text, input_path):
    """Return ordered events: ('OPEN', n) / ('CLOSE', n, ok) / ('OUT', line), from strace text.
    Kept for compatibility; the parsing lives in ostrace.py (which also reads rftrace logs)."""
    return ostrace.os_events(ostrace.parse_strace(trace_text), input_path)


def render(events):
    out = []
    for e in events:
        if e[0] == 'OPEN':
            out.append(f'[os open #{e[1]}]')
        elif e[0] == 'CLOSE':
            out.append(f'[os close #{e[1]}{"" if e[2] else " FAILED"}]')
        else:
            out.append(e[1])
    return out


def lifetimes(events):
    """For each OS handle: printed lines while it was open (normalised lifetime)."""
    life, open_ = {}, {}
    for e in events:
        if e[0] == 'OPEN':
            open_[e[1]] = []
        elif e[0] == 'CLOSE':
            life[e[1]] = open_.pop(e[1], None)
        else:
            for k in open_:
                open_[k].append(e[1])
    for k, v in open_.items():
        life[k] = v + ['<process exit>']
    return life


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--goroot', required=True)
    ap.add_argument('--rustygo')
    ap.add_argument('--only', nargs='*')
    ap.add_argument('--out', help='output JSON (default results/os_traces.json)')
    a = ap.parse_args()
    ok, msg = ostrace.available()
    if not ok:
        sys.exit(f'cannot trace: {msg}')
    if not a.rustygo or not Path(a.rustygo).exists():
        print(f'Rustygo not available ({a.rustygo or "no --rustygo given"}): skipping its column', flush=True)
        a.rustygo = None
    env = dict(os.environ, GOTOOLCHAIN='local', PATH=f"{a.goroot}/bin:{os.environ['PATH']}", RUSTFLAGS='-Awarnings')
    labels = json.loads((ROOT / 'benchmarks/labels.json').read_text())
    patched = {r['id']: r for r in json.loads((ROOT / 'results/go2rust_patched.json').read_text())['rows']}
    tmp = Path(tempfile.mkdtemp(prefix='rescflow-ostrace-'))
    inp = tmp / 'input.txt'
    inp.write_text('resource fixture\n')
    target = tmp / 'cargo-target'
    rows = []
    for c in labels:
        if a.only and c['id'] not in a.only:
            continue
        src = ROOT / c['file']
        w = tmp / c['id']
        w.mkdir()
        shutil.copy(src, w / 'main.go')
        (w / 'go.mod').write_text(f"module example.com/rescflow/benchmarks/{src.parent.name}\n\ngo 1.26\n")
        bins = {}
        sh(['go', 'build', '-o', str(tmp / f"go_{c['id']}"), '.'], w, env); bins['go'] = tmp / f"go_{c['id']}"
        if a.rustygo:
            sh([a.rustygo, 'build', '-o', str(tmp / f"rustygo_{c['id']}"), '.'], w, env); bins['rustygo'] = tmp / f"rustygo_{c['id']}"
        pr = ART / 'go2rust' / f"{c['id']}_{c['name']}"
        if (pr / 'main.patched.rs').exists():
            g = tmp / f"g2r_{c['id']}"
            g.mkdir()
            shutil.copy(pr / 'main.patched.rs', g / 'main.rs')
            shutil.copy(pr / 'Cargo.toml', g / 'Cargo.toml')
            sh(['cargo', 'build', '--release', '--quiet'], g, dict(env, CARGO_TARGET_DIR=str(target)))
            shutil.copy(target / 'release' / 'transpiled', tmp / f"go2rust_{c['id']}")
            bins['go2rust_patched'] = tmp / f"go2rust_{c['id']}"
        for spec in c['inputs']:
            row = dict(id=c['id'], name=c['name'], mode=spec['mode'], tools={})
            for tool, b in bins.items():
                _, _, _, events = ostrace.run_traced(b, [str(inp), spec['mode']], inp, cwd=tmp, trace_writes=True)
                ev, leaked = ostrace.os_events(events, str(inp))
                row['tools'][tool] = dict(trace=render(ev), handles_open_at_exit=leaked,
                                          lifetimes={str(k): v for k, v in lifetimes(ev).items()})
            g = row['tools']['go']['trace']
            for tool, t in row['tools'].items():
                t['os_trace_matches_go'] = t['trace'] == g
            rows.append(row)
            print(c['id'], c['name'], repr(spec['mode']),
                  {k: v['os_trace_matches_go'] for k, v in row['tools'].items()}, flush=True)
    shutil.rmtree(tmp, ignore_errors=True)
    out = Path(a.out) if a.out else ROOT / ('results/os_traces.json' if not a.only else 'results/os_traces_partial.json')
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(json.dumps(dict(note=__doc__, rows=rows), indent=2) + '\n')


if __name__ == '__main__':
    main()
