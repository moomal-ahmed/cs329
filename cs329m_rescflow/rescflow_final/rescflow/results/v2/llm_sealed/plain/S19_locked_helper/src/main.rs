//! Rust translation of testdata/sealed_v2/S19_locked_helper/main.go.

use std::env;
use std::ffi::OsString;
use std::process;
use std::sync::{Mutex, MutexGuard};
use std::thread;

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

#[derive(Default)]
struct QueueState {
    items: Vec<i64>,
    total: i64,
}

impl QueueState {
    /// Appends one item. Taking `&mut QueueState` (only reachable through the guard)
    /// encodes Go's "the caller must hold q.mu" in the type system.
    fn push_locked(&mut self, v: i64) {
        self.items.push(v);
        self.total += v;
    }
}

#[derive(Default)]
struct Queue {
    mu: Mutex<QueueState>,
}

impl Queue {
    fn lock(&self) -> MutexGuard<'_, QueueState> {
        self.mu.lock().unwrap_or_else(|e| e.into_inner())
    }

    fn push(&self, v: i64) {
        self.lock().push_locked(v);
    }

    fn push_all(&self, vs: &[i64]) {
        let mut st = self.lock();
        for &v in vs {
            st.push_locked(v);
        }
    }
}

fn scenario(_mode: &OsString) {
    let q = Queue::default();
    thread::scope(|s| {
        for w in 1..=3i64 {
            let q = &q;
            s.spawn(move || q.push(w));
            s.spawn(move || q.push_all(&[w * 10, w * 100]));
        }
    });
    let (n, total) = {
        let st = q.lock();
        (st.items.len(), st.total)
    };
    println!("items {n}");
    println!("total {total}");
}
