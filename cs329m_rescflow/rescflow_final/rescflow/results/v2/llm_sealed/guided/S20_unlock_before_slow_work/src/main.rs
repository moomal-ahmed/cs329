// Translation of testdata/sealed_v2/S20_unlock_before_slow_work/main.go
//
// Pool: category C (REVIEW). next, done and sum are guarded by mu and go into Mutex<PoolInner>.
// limit is written once without the lock (in scenario, before any worker starts) and read under
// it in step.

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::{Mutex, OnceLock};
use std::time::Duration;

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

struct PoolInner {
    next: i64,
    // REVIEW: Go writes `limit` without holding mu (scenario, before the workers start) and
    // reads it under mu in step: data race, or a deliberate unsynchronized initialisation?
    // Kept inside the lock and set at construction, before the Pool is shared, which is the
    // same order of events as Go's.
    limit: i64,
    done: i64,
    sum: i64,
}

struct Pool {
    mu: Mutex<PoolInner>,
}

fn slow_square(x: i64) -> i64 {
    std::thread::sleep(Duration::from_millis(1));
    x * x
}

impl Pool {
    // step claims a job under the lock, computes it unlocked, and records the result.
    fn step(&self) -> bool {
        let job = {
            let mut g = self.mu.lock().unwrap(); // RF:acquire L
            if g.next >= g.limit {
                return false; // RF:release L (guard drop)
            }
            let job = g.next;
            g.next += 1;
            job
        }; // RF:release L

        let r = slow_square(job);

        let mut g = self.mu.lock().unwrap(); // RF:acquire L
        g.sum += r;
        g.done += 1;
        drop(g); // RF:release L
        true
    }

    fn result(&self) -> (i64, i64) {
        let g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D1 L
        (g.done, g.sum)
    }
}

fn scenario() {
    let mut limit = 10;
    if mode() == "large" {
        limit = 40;
    }
    let p = Pool { mu: Mutex::new(PoolInner { next: 0, limit, done: 0, sum: 0 }) };
    std::thread::scope(|s| {
        for _ in 0..4 {
            let p = &p;
            s.spawn(move || while p.step() {});
        }
    }); // wg.Wait()
    let (done, sum) = p.result();
    println!("done {}", done);
    println!("sum {}", sum);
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
