//! Rust translation of testdata/sealed_v2/S22_ordered_account_locks/main.go.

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

struct Account {
    balance: Mutex<i64>,
}

struct Bank {
    accts: Vec<Account>,
}

impl Bank {
    /// Locks both accounts in index order to avoid deadlock.
    fn transfer(&self, from: usize, to: usize, amt: i64) {
        let (lo, hi) = if from <= to { (from, to) } else { (to, from) };
        let mut lo_bal = self.accts[lo].balance.lock().unwrap_or_else(|e| e.into_inner());
        let mut hi_bal = self.accts[hi].balance.lock().unwrap_or_else(|e| e.into_inner());
        let (from_bal, to_bal) = if from == lo { (&mut *lo_bal, &mut *hi_bal) } else { (&mut *hi_bal, &mut *lo_bal) };
        *from_bal -= amt;
        *to_bal += amt;
        // Guards drop in reverse order (hi, then lo), like Go's deferred unlocks.
    }

    fn balance(&self, i: usize) -> i64 {
        *self.accts[i].balance.lock().unwrap_or_else(|e| e.into_inner())
    }
}

fn scenario(_mode: &OsString) {
    let b = Bank { accts: (0..3).map(|_| Account { balance: Mutex::new(100) }).collect() };
    thread::scope(|s| {
        for i in 0..6usize {
            let b = &b;
            s.spawn(move || b.transfer(i % 3, (i + 1) % 3, 10 * (i as i64 + 1)));
        }
    });
    println!("balances {} {} {}", b.balance(0), b.balance(1), b.balance(2));
}
