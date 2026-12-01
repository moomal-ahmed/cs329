#!/usr/bin/env python3
"""Self-test for librftrace.dylib (macOS). Run: make -C tools/rftrace test
Needs cc, go and rustc on PATH (source ~/rescflow-tools/env.sh). Use an arm64 Python
(/usr/bin/python3): under Rosetta, rustc cannot link.

Checks, on a C, a Go and a Rust program:
  - every open/close of the traced path is logged, also when Go makes the calls from 8 OS threads;
  - "open:K:E" fails exactly the K-th open (per process, across threads) and opens nothing;
  - "close:1:EIO" fails the first close and leaves the fd open (as strace's inject skips the syscall);
  - other paths are not logged; write(1) is logged with RFTRACE_STDOUT=1.
"""
import os, subprocess, sys, tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / 'scripts'))
import ostrace  # noqa: E402

C_SRC = r'''
#include <fcntl.h>
#include <stdio.h>
#include <unistd.h>
int main(int argc, char **argv) {
    int fd = open(argv[1], O_RDONLY);
    int other = open(argv[2], O_RDONLY | O_CREAT, 0644);
    int r = close(fd);
    printf("open=%d close=%d still_open=%d\n", fd >= 0, r, fd >= 0 && fcntl(fd, F_GETFD) != -1);
    close(other);
    return 0;
}
'''
GO_SRC = '''package main

import (
	"fmt"
	"os"
	"runtime"
	"sync"
)

func main() {
	runtime.GOMAXPROCS(8)
	var wg sync.WaitGroup
	var mu sync.Mutex
	fails := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				f, err := os.Open(os.Args[1])
				if err != nil {
					mu.Lock(); fails++; mu.Unlock()
					continue
				}
				runtime.Gosched()
				f.Close()
			}
		}()
	}
	wg.Wait()
	fmt.Println("open failures:", fails)
}
'''
RS_SRC = '''use std::fs::File;
fn main() {
    let p = std::env::args().nth(1).unwrap();
    let a = File::open(&p);
    let b = File::open(&p);
    println!("a={} b={}", a.is_ok(), b.is_ok());
}
'''


def check(cond, msg):
    print(('ok   ' if cond else 'FAIL ') + msg)
    if not cond:
        check.failed = True


check.failed = False


def main():
    ostrace.ensure_rftrace()
    with tempfile.TemporaryDirectory(prefix='rftrace-test-') as d:
        d = Path(d)
        inp = d / 'input.txt'
        inp.write_text('x\n')
        (d / 't.c').write_text(C_SRC)
        subprocess.run(['cc', '-o', str(d / 'c_prog'), str(d / 't.c')], check=True)
        g = d / 'g'
        g.mkdir()
        (g / 'main.go').write_text(GO_SRC)
        (g / 'go.mod').write_text('module x\n\ngo 1.26\n')
        subprocess.run(['go', 'build', '-o', str(d / 'go_prog'), '.'], cwd=g, check=True,
                       env=dict(os.environ, GOTOOLCHAIN='local'))
        (d / 'm.rs').write_text(RS_SRC)
        subprocess.run(['rustc', '-O', '-o', str(d / 'rs_prog'), str(d / 'm.rs')], check=True)

        args = [str(inp), str(d / 'other.txt')]
        rc, out, _, ev = ostrace.run_traced(d / 'c_prog', args, inp, cwd=d)
        check(out.strip() == 'open=1 close=0 still_open=0' and ostrace.canonical(ev, inp) == 'o1 c1'
              and all(e['path'] in (None, str(inp)) for e in ev), f'C: plain run traced, other path ignored ({ostrace.canonical(ev, inp)})')
        rc, out, _, ev = ostrace.run_traced(d / 'c_prog', args, inp, 'close:1:EIO', cwd=d)
        check(out.strip() == 'open=1 close=-1 still_open=1' and ev[-1]['injected'] and ev[-1]['errno'] == 'EIO',
              'C: injected close fails with EIO and leaves the fd open')
        rc, out, _, ev = ostrace.run_traced(d / 'c_prog', args, inp, 'openat:1:EACCES', cwd=d)
        check(out.startswith('open=0') and ev[0]['errno'] == 'EACCES' and ostrace.canonical(ev, inp) == '',
              'C: injected open fails with EACCES and opens nothing')

        rc, out, _, ev = ostrace.run_traced(d / 'go_prog', [str(inp)], inp, cwd=d)
        tids = {e['tid'] for e in ev}
        opens = sum(e['call'] == 'openat' for e in ev)
        closes = sum(e['call'] == 'close' for e in ev)
        check(opens == 200 and closes == 200 and 'failures: 0' in out,
              f'Go: 200 opens / 200 closes from {len(tids)} OS threads all traced')
        rc, out, _, ev = ostrace.run_traced(d / 'go_prog', [str(inp)], inp, 'openat:77:EMFILE', cwd=d)
        inj = [i for i, e in enumerate(ev) if e['injected']]
        # n is assigned when the call enters; log lines are in completion order, so with 8
        # threads racing the injected line need not be exactly the 77th line.
        check('failures: 1' in out and len(inj) == 1 and abs(sum(e['call'] == 'openat' for e in ev[:inj[0] + 1]) - 77) <= 8,
              'Go: exactly one open (the 77th, counted across threads) fails')

        rc, out, _, ev = ostrace.run_traced(d / 'rs_prog', [str(inp)], inp, 'openat:2:EMFILE', cwd=d)
        check(out.strip() == 'a=true b=false' and ostrace.canonical(ev, inp) == 'o1 c1', 'Rust: 2nd open fails, drop closes the 1st')
        rc, out, _, ev = ostrace.run_traced(d / 'rs_prog', [str(inp)], inp, cwd=d, trace_writes=True)
        evs, _ = ostrace.os_events(ev, inp)
        check(evs == [('OPEN', 1), ('OPEN', 2), ('OUT', 'a=true b=true'), ('CLOSE', 2, True), ('CLOSE', 1, True)],
              'Rust: stdout interleaved with open/close (RFTRACE_STDOUT=1)')
    sys.exit(1 if check.failed else 0)


if __name__ == '__main__':
    main()
