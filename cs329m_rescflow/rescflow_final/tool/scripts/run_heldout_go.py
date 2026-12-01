#!/usr/bin/env python3
"""Run the held-out Go programs on every labelled input (including fault injection: strace on
Linux, tools/rftrace on macOS, see scripts/ostrace.py) and compare with the expected traces in
heldout/labels.json.

Usage: python3 scripts/run_heldout_go.py [GOROOT] [--labels=final_unseen/labels.json] [--out-dir=DIR]
Writes results/heldout_go_runs.json (or into DIR). Exits non-zero if any input disagrees with its label.
"""
import json, os, shutil, subprocess, sys, tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import ostrace  # noqa: E402
from check_rt_ports import out_dir  # noqa: E402

ROOT = Path(__file__).resolve().parents[1]


def run_input(binary, inp, spec, cwd, attempts=25):
    """Run once; with an inject spec 'syscall:N:ERRNO', fail the Nth syscall on the input file.

    strace counts `when=N` per thread and Go may make the file syscalls from more than one OS
    thread, so an injected run is accepted only if strace reports the injection and all
    syscalls on the input file came from one thread; otherwise it is retried."""
    args = [str(inp), spec['mode']]
    if not spec.get('inject'):
        p = subprocess.run([str(binary)] + args, cwd=cwd, capture_output=True, text=True, timeout=60)
        return dict(returncode=p.returncode, stdout=p.stdout, stderr=p.stderr, attempts=1)
    rc, stdout, stderr, events = ostrace.run_traced(binary, args, inp, spec['inject'], cwd=cwd, attempts=attempts)
    # as before, a run whose injection never became reliable is still reported
    return dict(returncode=rc, stdout=stdout, stderr=stderr, attempts=ostrace.last_attempts)


def main():
    env = dict(os.environ, GOTOOLCHAIN='local')
    od, argv = out_dir(sys.argv[1:])
    args = [a for a in argv if not a.startswith('--labels=')]
    labels_file = next((a.split('=', 1)[1] for a in sys.argv[1:] if a.startswith('--labels=')), 'heldout/labels.json')
    if args:
        env['PATH'] = f"{args[0]}/bin:{env['PATH']}"
    labels = json.loads((ROOT / labels_file).read_text())
    out_name = 'heldout_go_runs.json' if labels_file == 'heldout/labels.json' else Path(labels_file).parent.name + '_go_runs.json'
    tmp = Path(tempfile.mkdtemp(prefix='rescflow-heldout-'))
    inp = tmp / 'input.txt'
    inp.write_text('resource fixture\n')
    rows, bad = [], 0
    for c in labels:
        w = tmp / c['id']
        w.mkdir()
        shutil.copy(ROOT / c['file'], w / 'main.go')
        (w / 'go.mod').write_text('module x\n\ngo 1.26\n')
        b = subprocess.run(['go', 'build', '-o', 'prog', '.'], cwd=w, env=env, capture_output=True, text=True)
        row = dict(id=c['id'], name=c['name'], build_stderr=b.stderr, runs=[])
        if b.returncode != 0:
            row['status'] = 'go_build_failed'; bad += 1; rows.append(row); print(c['id'], 'BUILD FAILED', b.stderr); continue
        for spec in c['inputs']:
            r = run_input(w / 'prog', inp, spec, tmp)
            r.update(mode=spec['mode'], inject=spec['inject'])
            r['label_match'] = (r['stdout'].splitlines() == spec['expected_stdout'] and
                                r['returncode'] == spec['expected_exit'] and not r['stderr'])
            bad += not r['label_match']
            row['runs'].append(r)
            if not r['label_match']:
                print(c['id'], c['name'], repr(spec['mode']), spec['inject'], 'MISMATCH\n  expected', spec['expected_stdout'],
                      '\n  got     ', r['stdout'].splitlines(), r['returncode'], r['stderr'][:300])
        row['status'] = 'pass' if all(x['label_match'] for x in row['runs']) else 'mismatch'
        rows.append(row)
    go = subprocess.run(['go', 'version'], env=env, capture_output=True, text=True).stdout.strip()
    (od / out_name).write_text(json.dumps(dict(go=go, programs=rows), indent=2) + '\n')
    n = sum(len(r['runs']) for r in rows)
    print(f"{go}: {n - bad}/{n} inputs match labels")
    shutil.rmtree(tmp, ignore_errors=True)
    return 1 if bad else 0


if __name__ == '__main__':
    sys.exit(main())
