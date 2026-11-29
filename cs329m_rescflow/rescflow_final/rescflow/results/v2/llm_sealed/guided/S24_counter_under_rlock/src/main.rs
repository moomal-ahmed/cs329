// Translation of testdata/sealed_v2/S24_counter_under_rlock/main.go
//
// Cache: category C (REVIEW). keys and vals are guarded (written under the write lock, read
// under the read lock) and go into RwLock<CacheInner>. hits and misses are incremented under
// the *read* lock in Get and read without any lock in scenario; a read guard cannot give
// mutable access, so they are atomics next to the lock.

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::atomic::{AtomicI64, Ordering};
use std::sync::{OnceLock, RwLock};

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

#[derive(Default)]
struct CacheInner {
    keys: Vec<String>,
    vals: Vec<i64>,
}

#[derive(Default)]
struct Cache {
    mu: RwLock<CacheInner>,
    // REVIEW: Go mutates hits/misses while holding only the read lock (a race if two Gets run
    // concurrently) and reads them unlocked after wg.Wait: should they be under the write
    // lock, or are they deliberately approximate counters? Kept as counters updated during
    // the read-locked lookup (atomics, so concurrent readers are safe).
    hits: AtomicI64,
    misses: AtomicI64,
}

impl Cache {
    fn put(&self, k: String, v: i64) {
        let mut g = self.mu.write().unwrap(); // RF:acquire L, RF:defer D1 L
        g.keys.push(k);
        g.vals.push(v);
    }

    // Get looks a key up under the read lock and tracks hit statistics.
    fn get(&self, k: &str) -> (i64, bool) {
        let g = self.mu.read().unwrap(); // RF:acquire R, RF:defer D2 R
        for (i, key) in g.keys.iter().enumerate() {
            if key == k {
                self.hits.fetch_add(1, Ordering::Relaxed);
                return (g.vals[i], true);
            }
        }
        self.misses.fetch_add(1, Ordering::Relaxed);
        (0, false)
    }
}

fn scenario() {
    let c = Cache::default();
    std::thread::scope(|s| {
        for i in 0..4i64 {
            let c = &c;
            s.spawn(move || c.put(format!("k{}", i), i * i));
        }
    }); // wg.Wait()
    let mut sum = 0i64;
    std::thread::scope(|s| {
        let c = &c;
        let sum = &mut sum;
        s.spawn(move || {
            for k in ["k1", "k3", "k9", "k2", "k7"] {
                let (v, ok) = c.get(k);
                if ok {
                    *sum += v;
                }
            }
        });
    }); // wg.Wait()
    println!("sum {}", sum);
    println!("hits {} misses {}", c.hits.load(Ordering::Relaxed), c.misses.load(Ordering::Relaxed));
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
