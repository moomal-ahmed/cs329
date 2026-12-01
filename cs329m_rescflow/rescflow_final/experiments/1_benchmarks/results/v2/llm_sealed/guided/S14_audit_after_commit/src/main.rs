// Translation of testdata/sealed_v2/S14_audit_after_commit/main.go
//
// tx: category C (REVIEW, use after commit). Kept as Go behaves: the Tx lives in its deferred
// Rollback guard as Option<Tx>; Commit takes it out, so the later audit Exec sees a finished
// transaction and fails with ErrTxDone (without reaching the driver), and the deferred
// Rollback also returns ErrTxDone.
// db: category A, OWNED_GUARD.

use rescflow_rt::sql::{self, Db};
use rescflow_rt::{go, go_panic, DeferOwn};
use std::ffi::OsString;
use std::sync::OnceLock;

static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

// scenario saves a record and then writes an audit entry.
fn scenario(db: Option<&Db>) -> go::Error {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return err;
    }
    // RF:defer D1 T
    let mut tx = DeferOwn::new(tx, |t| {
        let _ = sql::rollback(t);
    });
    let (_, err) = sql::exec(tx.as_ref(), "UPDATE users SET name = ? WHERE id = ?", &["ada".into(), 1i64.into()]);
    if !exec_ok("T", &err) {
        return err;
    }
    let err = sql::commit(tx.take());
    report_end("T", "commit", &err);
    if err.is_some() {
        return err;
    }
    // REVIEW: the transaction is used after it was committed (Go line 29); which side should
    // own it (should the audit row go in its own transaction or before the commit)? Kept as
    // Go behaves: the Exec fails with ErrTxDone.
    let (_, err) = sql::exec(tx.as_ref(), "INSERT INTO audit VALUES (?)", &["rename".into()]);
    exec_ok("audit", &err);
    None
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
