//! Rust translation of testdata/sealed_v2/S20_unlock_before_slow_work/main.go.

use std::env;
use std::ffi::OsString;
use std::process;
use std::sync::Mutex;
use std::thread;
use std::time::Duration;

/// Mirrors Go's `panic("...")` in main: the message on stderr and exit status 2.
fn go_panic(msg: &str) -> ! {
    eprintln!("panic: {msg}\n\ngoroutine 1 [running]:\nmain.main()");
    process::exit(2);
}

fn main() {
    let args: Vec<OsString> = env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    // Arg 1 is an input path, unused (kept for a uniform harness); arg 2 an optional mode.
    let mode = args.get(2).cloned().unwrap_or_default();
    scenario(&mode);
    println!("returned");
}

struct PoolState {
    next: i64,
    limit: i64,
    done: i64,
    sum: i64,
}

struct Pool {
    mu: Mutex<PoolState>,
}

fn slow_square(x: i64) -> i64 {
    thread::sleep(Duration::from_millis(1));
    x * x
}

impl Pool {
    /// Claims a job under the lock, computes it unlocked, and records the result.
    fn step(&self) -> bool {
        let job = {
            let mut st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
            if st.next >= st.limit {
                return false;
            }
            let job = st.next;
            st.next += 1;
            job
        }; // lock released here

        let r = slow_square(job);

        let mut st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        st.sum += r;
        st.done += 1;
        true
    }

    fn result(&self) -> (i64, i64) {
        let st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        (st.done, st.sum)
    }
}

fn scenario(mode: &OsString) {
    let limit = if mode == "large" { 40 } else { 10 };
    let p = Pool { mu: Mutex::new(PoolState { next: 0, limit, done: 0, sum: 0 }) };
    thread::scope(|s| {
        for _ in 0..4 {
            s.spawn(|| while p.step() {});
        }
    });
    let (done, sum) = p.result();
    println!("done {done}");
    println!("sum {sum}");
}
