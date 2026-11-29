#!/usr/bin/env python3
"""OS-level tracing and fault injection of open/close on one file, for all evaluation scripts.

    rc, stdout, stderr, events = run_traced(binary, args, path, inject=None, cwd=None, env=None)

Linux: runs the binary under strace, exactly as the scripts always did:
    strace -f -qq -o LOG -P PATH -e trace=openat,close [-e inject=CALL:error=ERRNO:when=N]
  strace counts `when=N` per thread and Go may issue the file syscalls from more than one OS
  thread, so an injected run is accepted only if strace reports the injection AND all syscalls
  on the file came from one thread; otherwise it is retried (up to `attempts` times).
macOS: runs the binary with DYLD_INSERT_LIBRARIES=tools/rftrace/librftrace.dylib, which
  interposes open/openat/close (and write) in libSystem; see tools/rftrace/rftrace.c. It counts
  injections per process over all threads, which is the semantics the Linux retry loop
  enforces, so a run is accepted iff the injection fired. As with strace, the injected call
  is not executed (an injected close leaves the fd open).

inject: "CALL:N:ERRNO" as in labels.json, e.g. "openat:2:EMFILE" (the 2nd open of PATH fails),
"close:1:EIO" (the first close of a fd opened on PATH fails).
trace_writes=True also records write(2) on fd 1 and traces every openat/close (no -P), as
os_trace.py's `strace -s 400 -e trace=openat,close,write` did.

events: list of dicts in syscall order
    {'tid', 'call': 'openat'|'close'|'write', 'path', 'fd', 'ret', 'errno', 'injected', 'data'}
or None if the requested injection could not be made to happen reliably.
"""
import codecs, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RFTRACE_DIR = ROOT / 'tools' / 'rftrace'
RFTRACE_LIB = RFTRACE_DIR / 'librftrace.dylib'
IS_DARWIN = sys.platform == 'darwin'
BACKEND = 'rftrace' if IS_DARWIN else 'strace'

last_attempts = 0  # runs made by the most recent run_traced call (strace retries)

_STRACE_LINE = re.compile(r'^(\d+)\s+(\w+)\((.*)\)\s+=\s+(-?\d+)(?:\s+(\w+))?')


def rosetta_translated():
    """True if this Python runs under Rosetta (e.g. an x86_64 Anaconda on Apple silicon). Its
    child processes then prefer x86_64 slices, and `cargo build` fails to link (xcrun cannot
    load libxcrun for x86_64). Use an arm64 Python such as /usr/bin/python3."""
    if not IS_DARWIN:
        return False
    p = subprocess.run(['sysctl', '-n', 'sysctl.proc_translated'], capture_output=True, text=True)
    return p.stdout.strip() == '1'


if rosetta_translated():
    sys.stderr.write('warning: this Python runs under Rosetta (x86_64); Rust builds will fail to link. '
                     'Run the scripts with an arm64 Python, e.g. /usr/bin/python3.\n')


def available():
    """(ok, message): can this machine trace?"""
    if IS_DARWIN:
        try:
            ensure_rftrace()
        except Exception as e:  # noqa: BLE001
            return False, f'rftrace could not be built: {e}'
        return True, f'rftrace ({RFTRACE_LIB})'
    if shutil.which('strace') is None:
        return False, 'strace not found'
    return True, 'strace'


def ensure_rftrace():
    """Build tools/rftrace/librftrace.dylib if it is missing or older than its source."""
    src = RFTRACE_DIR / 'rftrace.c'
    if RFTRACE_LIB.exists() and RFTRACE_LIB.stat().st_mtime >= src.stat().st_mtime:
        return RFTRACE_LIB
    p = subprocess.run(['make', '-C', str(RFTRACE_DIR), 'librftrace.dylib'], capture_output=True, text=True)
    if p.returncode != 0 or not RFTRACE_LIB.exists():
        raise RuntimeError(f'building rftrace failed: {p.stderr[-2000:]}')
    return RFTRACE_LIB


# ---------------------------------------------------------------- parsing

def _strace_path(args):
    m = re.search(r'"((?:[^"\\]|\\.)*)"', args)
    return m.group(1) if m else None


def parse_strace(text):
    """strace -f -o output -> event dicts (unfinished/resumed lines are skipped, as before)."""
    out = []
    for raw in text.splitlines():
        m = _STRACE_LINE.match(raw)
        if not m:
            continue
        tid, call, args, ret = m.group(1), m.group(2), m.group(3), int(m.group(4))
        ev = dict(tid=tid, call=call, path=None, fd=None, ret=ret, errno=m.group(5) if ret < 0 else None,
                  injected='INJECTED' in raw, data=None)
        if call in ('openat', 'open'):
            ev['call'] = 'openat'
            ev['path'] = _strace_path(args)
        elif call == 'close':
            ev['fd'] = int(args.split(',')[0])
        elif call == 'write':
            ev['fd'] = int(args.split(',')[0])
            if args.startswith('1, "'):
                ev['data'] = args[4:args.rfind('"')].encode().decode('unicode_escape')
        out.append(ev)
    return out


def _unescape(s):
    return codecs.decode(s, 'unicode_escape').encode('latin-1').decode('utf-8', 'replace')


def parse_rftrace(text):
    """rftrace log (pid tid call fd str ret errno errname injected, TAB-separated) -> event dicts."""
    out = []
    for raw in text.splitlines():
        f = raw.split('\t')
        if len(f) != 9:
            continue
        _pid, tid, call, fd, s, ret, _en, errname, inj = f
        call = call.replace('_nocancel', '')
        ev = dict(tid=tid, call='openat' if call in ('open', 'openat') else call, path=None, fd=None,
                  ret=int(ret), errno=errname if int(ret) < 0 else None, injected=inj == '1', data=None)
        if ev['call'] == 'openat':
            ev['path'] = _unescape(s)
        else:
            ev['fd'] = int(fd)
            if call == 'write':
                ev['data'] = _unescape(s)
        out.append(ev)
    return out


def os_events(events, input_path):
    """Return (ordered events, leaked): ('OPEN', n) / ('CLOSE', n, ok) / ('OUT', line);
    leaked = sequence numbers of handles still open at exit. Same rules as the original
    strace-text parser: an open counts if it succeeded on a path starting with input_path;
    a close counts if its fd came from such an open (whatever the close returned)."""
    fds, seq, out = {}, 0, []
    for e in events:
        if e['call'] == 'openat':
            if e['path'] is not None and e['path'].startswith(str(input_path)) and e['ret'] >= 0:
                seq += 1
                fds[e['ret']] = seq
                out.append(('OPEN', seq))
        elif e['call'] == 'close':
            if e['fd'] in fds:
                out.append(('CLOSE', fds.pop(e['fd']), e['ret'] == 0))
        elif e['call'] == 'write' and e['fd'] == 1 and e['data'] is not None:
            out.extend(('OUT', l) for l in e['data'].splitlines())
    return out, sorted(fds.values())


def canonical(events, input_path):
    """'o1 o2 c2 c1': the open/close order on input_path, canonicalized by order of opening."""
    ev, _ = os_events(events, input_path)
    return ' '.join(f"o{e[1]}" if e[0] == 'OPEN' else f"c{e[1]}" for e in ev if e[0] in ('OPEN', 'CLOSE'))


# ---------------------------------------------------------------- running

def run_traced(binary, args, path, inject=None, cwd=None, env=None, timeout=60, attempts=25, trace_writes=False):
    """Run `binary args` tracing open/close of `path` (see module doc).
    Returns (returncode, stdout, stderr, events); events is None if `inject` was given but
    no run with a reliable injection was obtained."""
    cwd = str(cwd) if cwd is not None else None
    base_env = dict(os.environ if env is None else env)
    with tempfile.TemporaryDirectory(prefix='rescflow-ostrace-') as d:
        log = Path(d) / 'trace.log'
        global last_attempts
        for attempt in range(attempts if inject else 1):
            last_attempts = attempt + 1
            if log.exists():
                log.unlink()
            if IS_DARWIN:
                p, events = _run_rftrace(binary, args, path, inject, cwd, base_env, timeout, trace_writes, log)
                ok = not inject or any(e['injected'] for e in events)
            else:
                p, events, text = _run_strace(binary, args, path, inject, cwd, base_env, timeout, trace_writes, log)
                # checked on the raw text, exactly as the scripts did before (includes
                # <unfinished ...>/<... resumed> lines, which the event parser skips)
                ok = not inject or ('INJECTED' in text and
                                    len({l.split()[0] for l in text.splitlines() if l.strip()}) <= 1)
            if ok:
                return p.returncode, p.stdout, p.stderr, events
            if IS_DARWIN:  # deterministic: retrying cannot change the outcome
                break
        return p.returncode, p.stdout, p.stderr, None


def _run_strace(binary, args, path, inject, cwd, env, timeout, trace_writes, log):
    if trace_writes:
        cmd = ['strace', '-f', '-qq', '-s', '400', '-e', 'trace=openat,close,write', '-o', str(log)]
    else:
        cmd = ['strace', '-f', '-qq', '-o', str(log), '-P', str(path), '-e', 'trace=openat,close']
    if inject:
        call, nth, errno = inject.split(':')
        cmd += ['-e', f'inject={call}:error={errno}:when={nth}']
    p = subprocess.run(cmd + [str(binary)] + [str(a) for a in args], cwd=cwd, env=env,
                       capture_output=True, text=True, timeout=timeout)
    text = log.read_text() if log.exists() else ''
    return p, parse_strace(text), text


def _run_rftrace(binary, args, path, inject, cwd, env, timeout, trace_writes, log):
    lib = ensure_rftrace()
    env = dict(env, DYLD_INSERT_LIBRARIES=str(lib), RFTRACE_PATH=str(path), RFTRACE_OUT=str(log))
    env.pop('RFTRACE_INJECT', None)
    if inject:
        call, nth, errno = inject.split(':')
        env['RFTRACE_INJECT'] = f'{"open" if call in ("open", "openat") else call}:{int(nth)}:{errno}'
    if trace_writes:
        env['RFTRACE_STDOUT'] = '1'
    else:
        env.pop('RFTRACE_STDOUT', None)
    p = subprocess.run([str(binary)] + [str(a) for a in args], cwd=cwd, env=env,
                       capture_output=True, text=True, timeout=timeout)
    if not log.exists():
        # The library's constructor creates the log; no log means dyld did not load it
        # (SIP-protected binary, or hardened runtime without allow-dyld-environment-variables).
        raise RuntimeError(f'rftrace was not loaded into {binary} (SIP or hardened runtime?)')
    return p, parse_rftrace(log.read_text())


if __name__ == '__main__':
    # quick manual check: python3 scripts/ostrace.py PATH [INJECT] -- BINARY ARGS...
    a = sys.argv[1:]
    i = a.index('--')
    pth, inj = a[0], (a[1] if i > 1 else None)
    rc, so, se, ev = run_traced(a[i + 1], a[i + 2:], pth, inj)
    sys.stdout.write(so)
    sys.stderr.write(se)
    print('rc', rc, 'events', ev, 'canonical', None if ev is None else canonical(ev, pth))
