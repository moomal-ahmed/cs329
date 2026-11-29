// Translation of testdata/sealed_v2/S09_transfer_guarded_rollback/main.go
//
// tx: category A, TX_GUARD. The deferred closure reads `err` (the named result) and `tx` when
// it runs, so both are cells; Rollback runs only if err != nil at exit. Commit moves the Tx out
// of its cell, so a Rollback after a failed Commit returns ErrTxDone without reaching the driver.
// db: category A, OWNED_GUARD.

use rescflow_rt::sql::{self, Db, Tx};
use rescflow_rt::{go, go_panic, Defer, DeferOwn};
use std::cell::RefCell;
use std::ffi::OsString;
use std::sync::OnceLock;

static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

// scenario moves money between two accounts and returns the commit error.
fn scenario(db: Option<&Db>) -> go::Error {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return err;
    }
    let tx: RefCell<Option<Tx>> = RefCell::new(tx);
    let err: RefCell<go::Error> = RefCell::new(None);
    {
        // RF:defer D1 T
        let _d1 = Defer::new(|| {
            if err.borrow().is_some() {
                let _ = sql::rollback(tx.borrow_mut().take());
            }
        });
        let body = || -> go::Error {
            let (_, e) = sql::exec(tx.borrow().as_ref(), "UPDATE acct SET bal = bal - ? WHERE id = ?", &[50i64.into(), 1i64.into()]);
            if !exec_ok("T", &e) {
                return e;
            }
            let (_, e) = sql::exec(tx.borrow().as_ref(), "UPDATE acct SET bal = bal + ? WHERE id = ?", &[50i64.into(), 2i64.into()]);
            if !exec_ok("T", &e) {
                return e;
            }
            let e = sql::commit(tx.borrow_mut().take());
            report_end("T", "commit", &e);
            e
        };
        let r = body();
        *err.borrow_mut() = r;
    }
    err.into_inner()
}

fn main() {
    let args: Vec<OsString> = std::env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].to_string_lossy().into_owned() } else { String::new() };
    MODE.set(mode).unwrap();
    let (db, err) = sql::open("fakedb", "");
    if err.is_some() {
        println!("open failed");
        std::process::exit(1);
    }
    // defer db.Close() -- OWNED_GUARD
    let db = DeferOwn::new(db, |d| {
        let _ = sql::close_db(d);
    });
    let err = scenario(db.as_ref());
    println!("result-error {}", err.is_some());
    println!("returned");
}

fn record_begin(id: &str, err: &go::Error) -> bool {
    println!("begin {} {}", id, err.is_none());
    err.is_none()
}

fn exec_ok(id: &str, err: &go::Error) -> bool {
    println!("exec {} {}", id, err.is_none());
    err.is_none()
}

fn report_end(id: &str, how: &str, err: &go::Error) {
    println!("{} {} {}", how, id, err.is_none());
}
