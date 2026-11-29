// Translation of testdata/sealed_v2/S10_sum_rows_helper/main.go
//
// rows: category A, ROWS_GUARD (deferred rows.Close, value fixed at registration).
// tx: category A, TX_GUARD (deferred tx.Rollback; Commit moves the Tx out of the guard, so the
//     deferred Rollback then returns ErrTxDone without reaching the driver).
// db: category A, OWNED_GUARD.
//
// rescflow_rt::sql does not model Query/Rows, so they are reproduced here from fakedb and
// database/sql: the driver returns two rows (1, 2); database/sql closes the result set itself
// when Next reaches the end, so the deferred Close is then a no-op. RF_FAKEDB_FAIL=query:k makes
// the k-th query fail, as in the Go driver (counters are per operation).

use rescflow_rt::sql::{self, Db, Tx};
use rescflow_rt::{go, go_panic, DeferOwn};
use std::cell::Cell;
use std::ffi::OsString;
use std::io;
use std::rc::Rc;
use std::sync::OnceLock;

static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

thread_local! {
    static QUERY_COUNT: Cell<u32> = const { Cell::new(0) };
}

fn query_fail_at() -> Option<u32> {
    let s = std::env::var("RF_FAKEDB_FAIL").unwrap_or_default();
    let mut r = None;
    for part in s.split(',') {
        if let Some((op, k)) = part.trim().split_once(':') {
            if let Ok(n) = k.parse::<u32>() {
                if op == "query" {
                    r = Some(n);
                }
            }
        }
    }
    r
}

/// `*sql.Rows` over fakedb's two-row result.
struct Rows {
    i: i64,
    n: i64,
    closed: bool,
}

impl Rows {
    /// rows.Next(): at the end, database/sql closes the rows (the driver prints "rows closed").
    fn next(&mut self) -> Option<i64> {
        if self.i < self.n {
            self.i += 1;
            return Some(self.i);
        }
        self.close();
        None
    }
    /// rows.Close(): reaches the driver only once.
    fn close(&mut self) {
        if !self.closed {
            self.closed = true;
            println!("[db] rows closed");
        }
    }
    /// rows.Err(): io.EOF is not an error.
    fn err(&self) -> go::Error {
        None
    }
}

/// tx.Query(q)
fn query(tx: Option<&Tx>, q: &str) -> (Option<Rows>, go::Error) {
    if tx.is_none() {
        return (None, sql::err_tx_done());
    }
    let c = QUERY_COUNT.with(|c| {
        c.set(c.get() + 1);
        c.get()
    });
    if query_fail_at() == Some(c) {
        println!("[db] query failed: {q}");
        return (None, Some(Rc::new(io::Error::other("fakedb: query failed"))));
    }
    println!("[db] query: {q}");
    (Some(Rows { i: 0, n: 2, closed: false }), None)
}

// sumRows borrows the transaction and owns the result set it opens.
fn sum_rows(tx: Option<&Tx>, id: &str) -> (i64, go::Error) {
    let (rows, err) = query(tx, "SELECT v FROM t");
    println!("query {} {}", id, err.is_none());
    if err.is_some() {
        return (0, err);
    }
    // RF:defer D2 R -- ROWS_GUARD
    let mut rows = DeferOwn::new(rows.unwrap(), |mut r: Rows| r.close());
    let mut total = 0i64;
    while let Some(v) = rows.next() {
        total += v;
    }
    (total, rows.err())
}

fn scenario(db: Option<&Db>) -> go::Error {
    let (tx, err) = sql::begin(db);
    if !record_begin("T", &err) {
        return err;
    }
    // RF:defer D1 T -- TX_GUARD
    let mut tx = DeferOwn::new(tx, |t| {
        let _ = sql::rollback(t);
    });
    let (total, err) = sum_rows(tx.as_ref(), "R");
    if err.is_some() {
        return err;
    }
    println!("total {}", total);
    let (_, err) = sql::exec(tx.as_ref(), "INSERT INTO totals VALUES (?)", &[total.into()]);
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
