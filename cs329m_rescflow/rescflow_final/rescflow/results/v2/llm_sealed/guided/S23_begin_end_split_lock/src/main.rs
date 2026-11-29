// Translation of testdata/sealed_v2/S23_begin_end_split_lock/main.go
//
// Ledger: category C (REVIEW). entries and balance are guarded by mu and go into
// Mutex<LedgerInner>. Go's critical section spans Begin/End; here Begin returns the guard and
// End consumes it, and post works on the held guard.

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::{Mutex, MutexGuard, OnceLock};

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

#[derive(Default)]
struct LedgerInner {
    entries: Vec<String>,
    balance: i64,
}

impl LedgerInner {
    fn post(&mut self, e: String, amt: i64) {
        self.entries.push(e);
        self.balance += amt;
    }
}

#[derive(Default)]
struct Ledger {
    mu: Mutex<LedgerInner>,
}

// REVIEW: Begin returns with Ledger.mu locked and End unlocks a lock its caller took: the
// critical section spans functions. Translated by returning the guard from begin and consuming
// it in end; is a scoped API (e.g. a closure run under the lock) preferred?
impl Ledger {
    // Begin opens a batch; End must be called to close it.
    fn begin(&self) -> MutexGuard<'_, LedgerInner> {
        self.mu.lock().unwrap() // RF:acquire L
    }

    fn end(g: MutexGuard<'_, LedgerInner>) {
        drop(g); // RF:release L
    }
}

fn scenario() {
    let l = Ledger::default();
    std::thread::scope(|s| {
        for w in 0..3 {
            let l = &l;
            s.spawn(move || {
                let mut g = l.begin();
                g.post(format!("debit-{}", w), -5);
                g.post(format!("credit-{}", w), 20);
                Ledger::end(g);
            });
        }
    }); // wg.Wait()
    let g = l.begin();
    let mut entries = g.entries.clone();
    let bal = g.balance;
    Ledger::end(g);
    entries.sort();
    println!("entries {} {}", entries.len(), entries[0]);
    println!("balance {}", bal);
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
