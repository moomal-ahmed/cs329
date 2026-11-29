//! Rust translation of testdata/sealed_v2/S10_sum_rows_helper/main.go.

use std::cell::RefCell;
use std::collections::HashMap;
use std::env;
use std::fmt::{self, Display};
use std::process;

/// Mirrors Go's `panic("...")` in main: the message on stderr and exit status 2.
fn go_panic(msg: &str) -> ! {
    eprintln!("panic: {msg}\n\ngoroutine 1 [running]:\nmain.main()");
    process::exit(2);
}

/// An in-process stand-in for the `fakedb` driver plus the parts of Go's `database/sql`
/// bookkeeping that are observable: every call that reaches the driver prints a `[db]`
/// line, and `RF_FAKEDB_FAIL=op:k[,op:k...]` makes the k-th call of `op` fail.
mod fakedb {
    use super::*;

    #[derive(Debug)]
    #[allow(dead_code)]
    pub enum DbError {
        /// The driver call failed (injected fault).
        Driver(&'static str),
        /// `sql.ErrTxDone`: the transaction already ended; the driver was not called.
        TxDone,
    }

    impl Display for DbError {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match self {
                DbError::Driver(s) => write!(f, "{s}"),
                DbError::TxDone => write!(f, "sql: transaction has already been committed or rolled back"),
            }
        }
    }

    struct Driver {
        counts: HashMap<&'static str, i64>,
        fails: HashMap<String, i64>,
        next_tx: u64,
    }

    impl Driver {
        /// Counts one call of `op` and reports whether it is the injected failure.
        fn step(&mut self, op: &'static str) -> bool {
            let c = self.counts.entry(op).or_insert(0);
            *c += 1;
            self.fails.get(op) == Some(c)
        }
    }

    fn parse_fails(s: &str) -> HashMap<String, i64> {
        let mut m = HashMap::new();
        for part in s.split(',') {
            let Some((op, k)) = part.trim().split_once(':') else { continue };
            if let Ok(n) = k.parse::<i64>() {
                m.insert(op.to_string(), n);
            }
        }
        m
    }

    fn fmt_args(args: &[&dyn Display]) -> String {
        if args.is_empty() {
            return String::new();
        }
        let parts: Vec<String> = args.iter().map(|a| a.to_string()).collect();
        format!(" [{}]", parts.join(", "))
    }

    pub struct Db {
        drv: RefCell<Driver>,
    }

    impl Db {
        pub fn open() -> Db {
            let spec = env::var_os("RF_FAKEDB_FAIL").map(|v| v.to_string_lossy().into_owned()).unwrap_or_default();
            Db { drv: RefCell::new(Driver { counts: HashMap::new(), fails: parse_fails(&spec), next_tx: 0 }) }
        }

        pub fn begin(&self) -> Result<Tx<'_>, DbError> {
            let mut d = self.drv.borrow_mut();
            if d.step("begin") {
                println!("[db] begin failed");
                return Err(DbError::Driver("fakedb: begin failed"));
            }
            d.next_tx += 1;
            println!("[db] begin T{}", d.next_tx);
            Ok(Tx { db: self, id: d.next_tx, done: false })
        }
    }

    /// A transaction. Unlike an idiomatic Rust API, ending it does not consume it: Go's
    /// `*sql.Tx` stays usable after Commit/Rollback and then answers `ErrTxDone`.
    /// Dropping it does nothing (no implicit rollback), as in Go.
    pub struct Tx<'a> {
        db: &'a Db,
        id: u64,
        done: bool,
    }

    #[allow(dead_code)]
    impl<'a> Tx<'a> {
        pub fn exec(&mut self, q: &str, args: &[&dyn Display]) -> Result<(), DbError> {
            if self.done {
                return Err(DbError::TxDone);
            }
            let mut d = self.db.drv.borrow_mut();
            if d.step("exec") {
                println!("[db] exec failed: {q}");
                return Err(DbError::Driver("fakedb: exec failed"));
            }
            println!("[db] exec: {q}{}", fmt_args(args));
            Ok(())
        }

        pub fn query(&mut self, q: &str, args: &[&dyn Display]) -> Result<Rows<'a>, DbError> {
            if self.done {
                return Err(DbError::TxDone);
            }
            let mut d = self.db.drv.borrow_mut();
            if d.step("query") {
                println!("[db] query failed: {q}");
                return Err(DbError::Driver("fakedb: query failed"));
            }
            println!("[db] query: {q}{}", fmt_args(args));
            Ok(Rows { _db: self.db, i: 0, n: 2, closed: false })
        }

        pub fn commit(&mut self) -> Result<(), DbError> {
            self.end("commit")
        }

        pub fn rollback(&mut self) -> Result<(), DbError> {
            self.end("rollback")
        }

        /// A failing commit or rollback still ends the transaction.
        fn end(&mut self, op: &'static str) -> Result<(), DbError> {
            if self.done {
                return Err(DbError::TxDone);
            }
            self.done = true;
            let mut d = self.db.drv.borrow_mut();
            if d.step(op) {
                println!("[db] {op} T{} failed", self.id);
                return Err(DbError::Driver(if op == "commit" { "fakedb: commit failed" } else { "fakedb: rollback failed" }));
            }
            println!("[db] {op} T{}", self.id);
            Ok(())
        }
    }

    /// A result set; like `*sql.Rows` it closes itself once iteration is exhausted, and
    /// closing twice reaches the driver only once.
    pub struct Rows<'a> {
        _db: &'a Db,
        i: i64,
        n: i64,
        closed: bool,
    }

    #[allow(dead_code)]
    impl Rows<'_> {
        pub fn close(&mut self) {
            if !self.closed {
                self.closed = true;
                println!("[db] rows closed");
            }
        }

        pub fn err(&self) -> Result<(), DbError> {
            Ok(())
        }
    }

    impl Iterator for Rows<'_> {
        type Item = i64;
        fn next(&mut self) -> Option<i64> {
            if self.closed {
                return None;
            }
            if self.i >= self.n {
                self.close();
                return None;
            }
            self.i += 1;
            Some(self.i)
        }
    }
}

use fakedb::{Db, DbError, Tx};

fn record_begin(id: &str, res: &Result<Tx<'_>, DbError>) -> bool {
    println!("begin {} {}", id, res.is_ok());
    res.is_ok()
}

fn exec_ok(id: &str, res: &Result<(), DbError>) -> bool {
    println!("exec {} {}", id, res.is_ok());
    res.is_ok()
}

fn report_end(id: &str, how: &str, res: &Result<(), DbError>) {
    println!("{} {} {}", how, id, res.is_ok());
}

fn main() {
    let args: Vec<_> = env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    // Arg 2 (mode) is parsed by the Go program but no DB scenario consults it.
    let db = Db::open();
    let res = scenario(&db);
    println!("result-error {}", res.is_err());
    println!("returned");
}

/// Borrows the transaction and owns the result set it opens.
fn sum_rows(tx: &mut Tx<'_>, id: &str) -> Result<i64, DbError> {
    let res = tx.query("SELECT v FROM t", &[]);
    println!("query {} {}", id, res.is_ok());
    let mut rows = res?;
    let total: i64 = rows.by_ref().sum();
    let ret = rows.err().map(|_| total);
    rows.close(); // deferred close (a no-op once iteration has closed the rows)
    ret
}

fn scenario(db: &Db) -> Result<(), DbError> {
    let res = db.begin();
    if !record_begin("T", &res) {
        return res.map(|_| ());
    }
    let mut tx = res?;
    let ret = body(&mut tx);
    let _ = tx.rollback(); // deferred rollback (ErrTxDone after a commit)
    ret
}

fn body(tx: &mut Tx<'_>) -> Result<(), DbError> {
    let total = sum_rows(tx, "R")?;
    println!("total {total}");
    let r = tx.exec("INSERT INTO totals VALUES (?)", &[&total]);
    if !exec_ok("T", &r) {
        return r;
    }
    let r = tx.commit();
    report_end("T", "commit", &r);
    r
}
