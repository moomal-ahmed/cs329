// Translation of testdata/sealed_v2/S15_batch_loop_per_tx/main.go
//
// tx: category A, TX_GUARD, one guard per writeBatch call (the defer is in the helper, not in
// the loop). db: category A, OWNED_GUARD.

use rescflow_rt::sql::{self, Db};
use rescflow_rt::{go, go_panic, DeferOwn};
use std::ffi::OsString;
use std::sync::OnceLock;

static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

// writeBatch writes one batch in its own transaction.
fn write_batch(db: Option<&Db>, i: i64) -> go::Error {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return err;
    }
    // RF:defer D1 T -- TX_GUARD
    let mut tx = DeferOwn::new(tx, |t| {
        let _ = sql::rollback(t);
    });
    let (_, err) = sql::exec(tx.as_ref(), "INSERT INTO batch VALUES (?)", &[i.into()]);
    if !exec_ok("T", &err) {
        return err;
    }
    let err = sql::commit(tx.take());
    report_end("T", "commit", &err);
    err
}

fn scenario(db: Option<&Db>) -> go::Error {
    let mut failed = 0;
    for i in 1..=3i64 {
        if write_batch(db, i).is_some() {
            println!("batch {} failed", i);
            failed += 1;
        }
    }
    println!("failed {}", failed);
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
