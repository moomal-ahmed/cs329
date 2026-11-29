// Translation of testdata/sealed_v2/S16_explicit_rollback_branches/main.go
//
// tx: category A, EXPLICIT_END (every branch ends the Tx by value: Rollback or Commit).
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

// scenario ends the transaction explicitly on every branch, without defer.
fn scenario(db: Option<&Db>) -> go::Error {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return err;
    }
    let (_, err) = sql::exec(tx.as_ref(), "DELETE FROM sessions WHERE user_id = ?", &[9i64.into()]);
    if !exec_ok("T", &err) {
        report_end("T", "rollback", &sql::rollback(tx));
        return err;
    }
    let (_, err) = sql::exec(tx.as_ref(), "UPDATE users SET active = ? WHERE id = ?", &[false.into(), 9i64.into()]);
    if !exec_ok("T", &err) {
        report_end("T", "rollback", &sql::rollback(tx));
        return err;
    }
    let err = sql::commit(tx);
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
