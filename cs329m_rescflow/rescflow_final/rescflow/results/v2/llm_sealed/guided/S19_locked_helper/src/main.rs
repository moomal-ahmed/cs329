// Translation of testdata/sealed_v2/S19_locked_helper/main.go
//
// Queue: category B, MUTEX_INNER + LOCKED_HELPER. items and total move into Mutex<QueueInner>;
// pushLocked ("the caller must hold q.mu") becomes a method on the inner data, so it can only
// be called through a held guard.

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
struct QueueInner {
    items: Vec<i64>,
    total: i64,
}

impl QueueInner {
    // pushLocked appends one item. Reachable only through a held lock (&mut QueueInner).
    fn push_locked(&mut self, v: i64) {
        self.items.push(v);
        self.total += v;
    }
}

#[derive(Default)]
struct Queue {
    mu: Mutex<QueueInner>,
}

impl Queue {
    fn push(&self, v: i64) {
        let mut g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D1 L
        g.push_locked(v);
    }

    fn push_all(&self, vs: &[i64]) {
        let mut g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D2 L
        for &v in vs {
            g.push_locked(v);
        }
    }
}

fn scenario() {
    let q = Queue::default();
    std::thread::scope(|s| {
        for w in 1..=3i64 {
            let q = &q;
            s.spawn(move || q.push(w));
            s.spawn(move || q.push_all(&[w * 10, w * 100]));
        }
    }); // wg.Wait()
    let g = q.mu.lock().unwrap(); // RF:acquire L
    let (n, total) = (g.items.len(), g.total);
    drop(g); // RF:release L
    println!("items {}", n);
    println!("total {}", total);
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
