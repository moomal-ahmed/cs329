//! Rust translation of testdata/sealed_v2/S17_counter_and_log/main.go.

use std::env;
use std::ffi::OsString;
use std::process;
use std::sync::Mutex;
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
struct TrackerState {
    hits: usize,
    seen: Vec<String>,
}

#[derive(Default)]
struct Tracker {
    mu: Mutex<TrackerState>,
}

impl Tracker {
    fn record(&self, name: String) {
        let mut st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        st.hits += 1;
        st.seen.push(name);
    }

    fn snapshot(&self) -> (usize, Vec<String>) {
        let st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        (st.hits, st.seen.clone())
    }
}

fn scenario(mode: &OsString) {
    let workers = if mode == "wide" { 8 } else { 4 };
    let t = Tracker::default();
    thread::scope(|s| {
        for w in 0..workers {
            let t = &t;
            s.spawn(move || {
                for i in 0..3 {
                    t.record(format!("w{w}-{i}"));
                }
            });
        }
    });
    let (hits, mut seen) = t.snapshot();
    seen.sort();
    println!("hits {hits}");
    println!("seen {} {} {}", seen.len(), seen[0], seen[seen.len() - 1]);
}
