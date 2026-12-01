// Translation of testdata/sealed_v2/S22_ordered_account_locks/main.go
//
// Account: category C (REVIEW). Each account's balance is protected by its own mutex, so an
// Account is Mutex<i64>; transfer locks the two accounts in index order (deadlock avoidance),
// and the guards drop in reverse order, as Go's two deferred Unlocks run.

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

// REVIEW: RescFlow could not tie the dynamically indexed locks (b.accts[lo].mu,
// b.accts[hi].mu) to the balance accesses (b.accts[from], b.accts[to]), so it reports balance
// as unguarded and the deferred Unlocks as unmatched. Reading of the Go code kept here: the
// account at index lo/hi is the one at from/to, so each balance is accessed under its own
// account's lock. Is that the intended locking discipline?
struct Account {
    mu: Mutex<i64>, // balance
}

struct Bank {
    accts: Vec<Account>,
}

impl Bank {
    // transfer locks both accounts in index order to avoid deadlock.
    fn transfer(&self, from: usize, to: usize, amt: i64) {
        let (mut lo, mut hi) = (from, to);
        if lo > hi {
            std::mem::swap(&mut lo, &mut hi);
        }
        let mut g_lo = self.accts[lo].mu.lock().unwrap(); // RF:acquire L1, RF:defer D1 L1
        // Go would self-deadlock if from == to; never the case here (i%3 != (i+1)%3).
        let mut g_hi = self.accts[hi].mu.lock().unwrap(); // RF:acquire L2, RF:defer D2 L2
        let (bal_from, bal_to): (&mut i64, &mut i64) =
            if from == lo { (&mut *g_lo, &mut *g_hi) } else { (&mut *g_hi, &mut *g_lo) };
        *bal_from -= amt;
        *bal_to += amt;
        drop(g_hi); // D2 runs first (LIFO)
        drop(g_lo);
    }

    fn balance(&self, i: usize) -> i64 {
        let g = self.accts[i].mu.lock().unwrap(); // RF:acquire L, RF:defer D3 L
        *g
    }
}

fn scenario() {
    let mut b = Bank { accts: Vec::new() };
    for _ in 0..3 {
        b.accts.push(Account { mu: Mutex::new(100) });
    }
    std::thread::scope(|s| {
        for i in 0..6usize {
            let b = &b;
            s.spawn(move || b.transfer(i % 3, (i + 1) % 3, 10 * (i as i64 + 1)));
        }
    }); // wg.Wait()
    println!("balances {} {} {}", b.balance(0), b.balance(1), b.balance(2));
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
