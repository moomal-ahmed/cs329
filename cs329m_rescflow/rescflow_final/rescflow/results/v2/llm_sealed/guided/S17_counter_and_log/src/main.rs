// Translation of testdata/sealed_v2/S17_counter_and_log/main.go
//
// Tracker: category A, MUTEX_INNER. Both fields (hits, seen) are guarded by mu on every access,
// so they move into Mutex<TrackerInner>; the deferred Unlock is the guard's drop.

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::{Mutex, OnceLock};

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

#[derive(Default)]
struct TrackerInner {
    hits: i64,
    seen: Vec<String>,
}

#[derive(Default)]
struct Tracker {
    mu: Mutex<TrackerInner>,
}

impl Tracker {
    fn record(&self, name: String) {
        let mut g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D1 L
        g.hits += 1;
        g.seen.push(name);
    }

    fn snapshot(&self) -> (i64, Vec<String>) {
        let g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D2 L
        let out = g.seen.clone();
        (g.hits, out)
    }
}

fn scenario() {
    let mut workers = 4;
    if mode() == "wide" {
        workers = 8;
    }
    let t = Tracker::default();
    std::thread::scope(|s| {
        for w in 0..workers {
            let t = &t;
            s.spawn(move || {
                for i in 0..3 {
                    t.record(format!("w{}-{}", w, i));
                }
            });
        }
    }); // wg.Wait()
    let (hits, mut seen) = t.snapshot();
    seen.sort();
    println!("hits {}", hits);
    println!("seen {} {} {}", seen.len(), seen[0], seen[seen.len() - 1]);
}

fn main() {
    let args: Vec<OsString> = std::env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    PATH.set(args[1].clone()).unwrap();
    let mode = if args.len() > 2 { args[2].to_string_lossy().into_owned() } else { String::new() };
    MODE.set(mode).unwrap();
    scenario();
    println!("returned");
}
