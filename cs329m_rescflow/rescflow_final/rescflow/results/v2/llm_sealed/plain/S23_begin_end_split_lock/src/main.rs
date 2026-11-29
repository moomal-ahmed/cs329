//! Rust translation of testdata/sealed_v2/S23_begin_end_split_lock/main.go.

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
struct LedgerState {
    entries: Vec<String>,
    balance: i64,
}

impl LedgerState {
    fn post(&mut self, e: String, amt: i64) {
        self.entries.push(e);
        self.balance += amt;
    }
}

#[derive(Default)]
struct Ledger {
    mu: Mutex<LedgerState>,
}

/// An open batch. REVIEW: Go's split Begin()/End() lock pair is expressed as a guard that
/// `end` consumes, so a batch cannot be left open or ended twice.
struct Batch<'a>(MutexGuard<'a, LedgerState>);

impl Ledger {
    /// Opens a batch; `end` must be called to close it.
    fn begin(&self) -> Batch<'_> {
        Batch(self.mu.lock().unwrap_or_else(|e| e.into_inner()))
    }
}

impl Batch<'_> {
    fn end(self) {}
}

fn scenario(_mode: &OsString) {
    let l = Ledger::default();
    thread::scope(|s| {
        for w in 0..3 {
            let l = &l;
            s.spawn(move || {
                let mut b = l.begin();
                b.0.post(format!("debit-{w}"), -5);
                b.0.post(format!("credit-{w}"), 20);
                b.end();
            });
        }
    });
    let b = l.begin();
    let mut entries = b.0.entries.clone();
    let bal = b.0.balance;
    b.end();
    entries.sort();
    println!("entries {} {}", entries.len(), entries[0]);
    println!("balance {bal}");
}
