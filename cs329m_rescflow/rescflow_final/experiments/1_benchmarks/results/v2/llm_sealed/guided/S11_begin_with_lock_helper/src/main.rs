// Translation of testdata/sealed_v2/S11_begin_with_lock_helper/main.go
//
// tx: category A, OWNERSHIP_RETURN + TX_GUARD. beginLocked returns the owned Tx (or rolls it
// back itself when the lock statement fails); scenario guards it with the deferred Rollback,
// and Commit moves it out of the guard.
// db: category A, OWNED_GUARD.

use rescflow_rt::sql::{self, Db, Tx};
use rescflow_rt::{go, go_panic, DeferOwn};
use std::ffi::OsString;
use std::sync::OnceLock;

static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

// beginLocked starts a transaction and takes an advisory lock inside it.
fn begin_locked(db: Option<&Db>) -> (Option<Tx>, go::Error) {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return (None, err);
    }
    let (_, err) = sql::exec(tx.as_ref(), "SELECT pg_advisory_xact_lock(?)", &[42i64.into()]);
    if !exec_ok("T", &err) {
        report_end("T", "rollback", &sql::rollback(tx));
        return (None, err);
    }
    (tx, None) // ownership transfer to the caller
}

fn scenario(db: Option<&Db>) -> go::Error {
    let (tx, err) = begin_locked(db);
    if err.is_some() {
        return err;
    }
    // RF:defer D1 T -- TX_GUARD
    let mut tx = DeferOwn::new(tx, |t| {
        let _ = sql::rollback(t);
    });
    let (_, err) = sql::exec(tx.as_ref(), "INSERT INTO jobs VALUES (?)", &[7i64.into()]);
    if !exec_ok("T", &err) {
        return err;
    }
    let err = sql::commit(tx.take());
    report_end("T", "commit", &err);
    err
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
