//! Rust translation of testdata/sealed_v2/S24_counter_under_rlock/main.go.

use std::env;
use std::ffi::OsString;
use std::process;
use std::sync::RwLock;
use std::sync::atomic::{AtomicI64, Ordering};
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
struct Entries {
    keys: Vec<String>,
    vals: Vec<i64>,
}

#[derive(Default)]
struct Cache {
    mu: RwLock<Entries>,
    // REVIEW: Go increments hits/misses while holding only the read lock (a data race if
    // Get ran concurrently). A read guard gives no mutable access in Rust, so the counters
    // are atomics; the single-reader result printed is identical.
    hits: AtomicI64,
    misses: AtomicI64,
}

impl Cache {
    fn put(&self, k: String, v: i64) {
        let mut e = self.mu.write().unwrap_or_else(|e| e.into_inner());
        e.keys.push(k);
        e.vals.push(v);
    }

    /// Looks a key up under the read lock and tracks hit statistics.
    fn get(&self, k: &str) -> Option<i64> {
        let e = self.mu.read().unwrap_or_else(|e| e.into_inner());
        match e.keys.iter().position(|key| key == k) {
            Some(i) => {
                self.hits.fetch_add(1, Ordering::Relaxed);
                Some(e.vals[i])
            }
            None => {
                self.misses.fetch_add(1, Ordering::Relaxed);
                None
            }
        }
    }
}

fn scenario(_mode: &OsString) {
    let c = Cache::default();
    thread::scope(|s| {
        for i in 0..4i64 {
            let c = &c;
            s.spawn(move || c.put(format!("k{i}"), i * i));
        }
    });
    let sum: i64 = thread::scope(|s| {
        s.spawn(|| ["k1", "k3", "k9", "k2", "k7"].iter().filter_map(|k| c.get(k)).sum())
            .join()
            .unwrap_or(0)
    });
    println!("sum {sum}");
    println!("hits {} misses {}", c.hits.load(Ordering::Relaxed), c.misses.load(Ordering::Relaxed));
}
