// Translation of V15_sqlite_order (wakatime-cli genericAISQLiteOrder).
//
// RescFlow plans:
// - both `rows`: category A, EXPLICIT_CLOSE — the rows are owned and moved into `close_rows`
//   exactly where Go calls `rows.Close()`; no guard.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.

use rescflow_rt::sql::{self, Db, Rows, Value};
use rescflow_rt::{go, DeferOwn};

fn ai_sqlite_quote(name: &str) -> String {
    format!("\"{}\"", name.replace('"', "\"\""))
}

/// `rows.Columns()` on open fakedb rows: the single column `v`.
fn rows_columns(_r: &Rows) -> (Vec<String>, go::Error) {
    (vec!["v".to_string()], None)
}

/// WITHOUT ROWID tables are stored in primary-key order. Explicitly order all other fallback
/// scans as well so OFFSET resumes deterministically.
fn generic_ai_sqlite_order(db: &Db, table: &str, row_id: &str, mode: &str) -> (String, Vec<String>, go::Error) {
    if !row_id.is_empty() {
        return (row_id.to_string(), Vec::new(), None);
    }

    let (rows, err) = sql::db_query(Some(db), "SELECT name FROM pragma_table_info(?) WHERE pk > 0 ORDER BY pk", &[Value::from(table)]);
    if err.is_some() {
        return (String::new(), Vec::new(), err);
    }

    let mut keys: Vec<String> = Vec::new();

    while sql::next(rows.as_ref()) {
        let mut key = String::new();
        let err = if mode == "badscan" { sql::scan_n(rows.as_ref(), 2) } else { sql::scan_str(rows.as_ref(), &mut key) };
        if err.is_some() {
            let _ = sql::close_rows(rows);
            return (String::new(), Vec::new(), err);
        }
        keys.push(key);
    }

    let err = sql::rows_err(rows.as_ref());
    let _ = sql::close_rows(rows);

    if err.is_some() {
        return (String::new(), Vec::new(), err);
    }

    let mut columns = keys.clone();
    if columns.is_empty() {
        // All rowid aliases can be shadowed even without a declared primary key.
        let (rows, err) = sql::db_query(Some(db), &format!("SELECT * FROM {} LIMIT 0", ai_sqlite_quote(table)), &[]);
        if err.is_some() {
            return (String::new(), Vec::new(), err);
        }
        let (cols, err) = rows_columns(rows.as_ref().expect("query succeeded"));
        columns = cols;
        let _ = sql::close_rows(rows);
        if err.is_some() {
            return (String::new(), Vec::new(), err);
        }
    }

    for c in columns.iter_mut() {
        *c = ai_sqlite_quote(c);
    }

    (columns.join(", "), keys, None)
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
        let row_id = if mode == "rowid" { "rowid" } else { "" };
        let (order, keys, err) = generic_ai_sqlite_order(db.as_ref().expect("sql.Open succeeded"), "chat \"messages\"", row_id, &mode);
        println!("order {}", order);
        println!("keys {} {}", keys.join(","), keys.len());
        println!("err {}", err.is_some());
        println!("returned");
    });
}
