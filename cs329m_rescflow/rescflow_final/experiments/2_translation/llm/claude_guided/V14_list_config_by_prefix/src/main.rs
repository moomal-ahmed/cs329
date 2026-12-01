// Translation of V14_list_config_by_prefix (openilink-hub DB.ListConfigByPrefix, GetConfig).
//
// RescFlow plans:
// - `rows` in ListConfigByPrefix: category A, ROWS_GUARD — `defer rows.Close()` is a guard.
// - `sqlDB`: category A, OWNED_GUARD — `defer sqlDB.Close()` is a guard at main scope.
//
// `db.QueryRow(...).Scan(&n)` is not in rescflow_rt; it is spelled out as database/sql does it
// (query, Next, Scan, then Close of the rows inside Row.Scan).

use rescflow_rt::sql::{self, Db, Value};
use rescflow_rt::{go, DeferOwn};
use std::collections::HashMap;
use std::io;
use std::rc::Rc;

struct DB<'a> {
    db: &'a Db,
}

fn fixture(n: i64) -> (&'static str, &'static str) {
    match n {
        1 => ("smtp.host", "mail.example.org"),
        2 => ("smtp.port", "587"),
        _ => ("", ""),
    }
}

fn scan_kv(rows: &sql::Rows, k: &mut String, v: &mut String, mode: &str) -> go::Error {
    let mut n: i64 = 0;
    let err = if mode == "badscan" { sql::scan_n(Some(rows), 2) } else { sql::scan_int(Some(rows), &mut n) };
    if err.is_some() {
        return err;
    }
    let f = fixture(n);
    *k = f.0.to_string();
    *v = f.1.to_string();
    None
}

/// `sql.ErrNoRows`
fn err_no_rows() -> go::Error {
    Some(Rc::new(io::Error::other("sql: no rows in result set")))
}

/// `db.QueryRow(q, args...).Scan(&n)` with an int destination.
fn query_row_scan_int(db: &Db, q: &str, args: &[Value], n: &mut i64) -> (go::Error, bool) {
    let (rows, err) = sql::db_query(Some(db), q, args);
    if err.is_some() {
        return (err, false);
    }
    // Row.Scan: defer r.rows.Close()
    let rows = DeferOwn::new(rows, |r| {
        let _ = sql::close_rows(r);
    });
    let r = rows.as_ref().expect("query succeeded");
    if !sql::next(Some(r)) {
        let e = sql::rows_err(Some(r));
        if e.is_some() {
            return (e, false);
        }
        return (err_no_rows(), true);
    }
    let e = sql::scan_int(Some(r), n);
    if e.is_some() {
        return (e, false);
    }
    (sql::close_rows(rows.into_inner()), false)
}

impl<'a> DB<'a> {
    fn get_config(&self, key: &str) -> (String, go::Error) {
        let mut n: i64 = 0;
        let (err, no_rows) = query_row_scan_int(self.db, "SELECT value FROM system_config WHERE key = ?", &[Value::from(key)], &mut n);
        if no_rows {
            return (String::new(), None);
        }
        (fixture(n).1.to_string(), err)
    }

    fn list_config_by_prefix(&self, prefix: &str, mode: &str) -> (HashMap<String, String>, go::Error) {
        let (rows, err) = sql::db_query(Some(self.db), "SELECT key, value FROM system_config WHERE key LIKE ?", &[Value::from(format!("{prefix}%"))]);
        if err.is_some() {
            return (HashMap::new(), err);
        }
        // defer rows.Close()
        let rows = DeferOwn::new(rows, |r| {
            let _ = sql::close_rows(r);
        });
        let r = rows.as_ref().expect("query succeeded");
        let mut result = HashMap::new();
        while sql::next(Some(r)) {
            let mut k = String::new();
            let mut v = String::new();
            let err = scan_kv(r, &mut k, &mut v, mode);
            if err.is_some() {
                return (HashMap::new(), err);
            }
            result.insert(k, v);
        }
        (result, sql::rows_err(Some(r)))
    }
}

fn main() {
    go::main(|| {
        let args = go::args();
        if args.len() < 2 {
            go::panic("pass input file path".to_string());
        }
        let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
        let (sql_db, err) = sql::open("fakedb", "");
        if err.is_some() {
            println!("open failed");
            std::process::exit(1);
        }
        // defer sqlDB.Close()
        let sql_db = DeferOwn::new(sql_db, |d| {
            let _ = sql::close_db(d);
        });
        let db = DB { db: sql_db.as_ref().expect("sql.Open succeeded") };
        let (cfg, err) = db.list_config_by_prefix("smtp.", &mode);
        println!("list err {} entries {}", err.is_some(), cfg.len());
        let mut keys: Vec<&String> = cfg.keys().collect();
        keys.sort();
        for k in keys {
            println!("{} = {}", k, cfg[k]);
        }
        if mode == "get" {
            let (v, err) = db.get_config("smtp.host");
            println!("get {} {}", v, err.is_some());
        }
        println!("returned");
    });
}
