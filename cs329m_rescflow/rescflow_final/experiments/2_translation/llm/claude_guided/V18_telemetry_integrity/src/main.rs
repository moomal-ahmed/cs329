// Translation of V18_telemetry_integrity (Sylve checkTelemetryDatabaseIntegrity).
//
// RescFlow plans:
// - `rows`: category A, ROWS_GUARD — `defer rows.Close()` is a `DeferOwn` guard over the rows.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.

use rescflow_rt::sql::{self, Db, Rows};
use rescflow_rt::{go, DeferOwn};
use std::fmt;
use std::io;
use std::rc::Rc;

/// An error built with `fmt.Errorf("...%w...")`; `wraps_corrupt` records whether
/// `errTelemetryDatabaseCorrupt` is in its chain, which is what `errors.Is` checks.
#[derive(Debug)]
struct WrappedError {
    msg: String,
    wraps_corrupt: bool,
}

impl fmt::Display for WrappedError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.msg)
    }
}

impl std::error::Error for WrappedError {}

const ERR_TELEMETRY_DATABASE_CORRUPT: &str = "telemetry database is corrupt";

fn is_corrupt(e: &go::Error) -> bool {
    match e {
        None => false,
        Some(e) => e.get_ref().and_then(|x| x.downcast_ref::<WrappedError>()).map(|w| w.wraps_corrupt).unwrap_or(false),
    }
}

/// `fmt.Errorf("<prefix>: %w", inner)`
fn wrap(prefix: &str, inner: &go::Error) -> go::Error {
    let text = inner.as_ref().map(|e| e.to_string()).unwrap_or_else(|| "%!w(<nil>)".to_string());
    Some(Rc::new(io::Error::other(WrappedError { msg: format!("{prefix}: {text}"), wraps_corrupt: is_corrupt(inner) })))
}

/// `fmt.Errorf("%w: <suffix>", errTelemetryDatabaseCorrupt)`
fn corrupt(suffix: &str) -> go::Error {
    Some(Rc::new(io::Error::other(WrappedError { msg: format!("{ERR_TELEMETRY_DATABASE_CORRUPT}: {suffix}"), wraps_corrupt: true })))
}

fn scan_result(rows: &Rows, result: &mut String, mode: &str) -> go::Error {
    let err = sql::scan_str(Some(rows), result);
    if err.is_some() {
        return err;
    }
    if mode == "ok" {
        *result = " OK ".to_string();
    }
    None
}

fn check_telemetry_database_integrity(sql_db: &Db, mode: &str) -> go::Error {
    let (rows, err) = sql::db_query(Some(sql_db), "PRAGMA quick_check(1)", &[]);
    if err.is_some() {
        return wrap("check telemetry database integrity", &err);
    }
    // defer rows.Close()
    let rows = DeferOwn::new(rows, |r| {
        let _ = sql::close_rows(r);
    });
    let r = rows.as_ref().expect("query succeeded");

    let mut checked = false;
    while sql::next(Some(r)) {
        checked = true;
        let mut result = String::new();
        let err = scan_result(r, &mut result, mode);
        if err.is_some() {
            return wrap("read telemetry database integrity result", &err);
        }
        if !result.trim().eq_ignore_ascii_case("ok") {
            return corrupt(&result);
        }
    }
    let err = sql::rows_err(Some(r));
    if err.is_some() {
        return wrap("check telemetry database integrity", &err);
    }
    if !checked {
        return corrupt("quick_check returned no result");
    }
    None
}

fn main() {
    go::main(|| {
        let args = go::args();
        if args.len() < 2 {
            go::panic("pass input file path".to_string());
        }
        let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
        let (db, err) = sql::open("fakedb", "");
        if err.is_some() {
            println!("open failed");
            std::process::exit(1);
        }
        // defer db.Close()
        let db = DeferOwn::new(db, |d| {
            let _ = sql::close_db(d);
        });
        let err = check_telemetry_database_integrity(db.as_ref().expect("sql.Open succeeded"), &mode);
        println!("integrity err {} corrupt {}", err.is_some(), is_corrupt(&err));
        if let Some(e) = &err {
            println!("{}", e);
        }
        println!("returned");
    });
}
