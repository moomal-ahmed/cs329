// Translation of V16_integration_save (nginx-ignition integration repository.Save).
//
// RescFlow plans:
// - `tx`: category C, REVIEW — kept exactly as Go behaves: the transaction sits in a cell and
//   `defer transaction.Rollback()` is a `Defer` that rolls back whatever the cell still holds
//   at function exit (after Commit it holds nothing, and Rollback returns ErrTxDone silently,
//   as in Go). REVIEW comments mark the returns the analysis asked about.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.
//
// `QueryRowContext(...).Scan(&found)` is not in rescflow_rt; it is spelled out as database/sql
// does it (query, Next, Scan, then Close of the rows inside Row.Scan).

use rescflow_rt::sql::{self, Db, Tx, Value};
use rescflow_rt::{go, Defer, DeferOwn};
use std::cell::RefCell;
use std::collections::BTreeMap;
use std::io;
use std::rc::Rc;

fn go_err(msg: &str) -> go::Error {
    Some(Rc::new(io::Error::other(msg.to_string())))
}

struct Integration {
    id: i64,
    driver: String,
    enabled: bool,
    /// map[string]any holding strings only in this program
    parameters: BTreeMap<String, String>,
}

struct IntegrationModel {
    id: i64,
    driver: String,
    enabled: bool,
    parameters: String,
}

/// Go's `json.Marshal` of a string (HTML-safe escaping, as encoding/json does).
fn json_string(s: &str) -> String {
    let mut out = String::from("\"");
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '<' | '>' | '&' | '\u{2028}' | '\u{2029}' => out.push_str(&format!("\\u{:04x}", c as u32)),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// `json.Marshal(map[string]any{...})` with string values: keys sorted.
fn json_marshal_map(m: &BTreeMap<String, String>) -> String {
    let parts: Vec<String> = m.iter().map(|(k, v)| format!("{}:{}", json_string(k), json_string(v))).collect();
    format!("{{{}}}", parts.join(","))
}

fn to_model(values: &Integration) -> (Option<IntegrationModel>, go::Error) {
    if values.driver.trim().is_empty() {
        return (None, go_err("integration driver is required"));
    }
    let params = json_marshal_map(&values.parameters);
    (
        Some(IntegrationModel {
            id: values.id,
            driver: values.driver.to_uppercase(),
            enabled: values.enabled,
            parameters: params,
        }),
        None,
    )
}

/// Stand-in for bun.Tx.
struct BunTx {
    tx: Tx,
}

struct Database<'a> {
    db: &'a Db,
}

impl<'a> Database<'a> {
    fn begin(&self) -> (Option<BunTx>, go::Error) {
        let (tx, err) = sql::begin(Some(self.db));
        if err.is_some() {
            return (None, err);
        }
        (Some(BunTx { tx: tx.expect("begin succeeded") }), None)
    }
}

/// `sql.ErrNoRows`
fn err_no_rows() -> go::Error {
    go_err("sql: no rows in result set")
}

/// `tx.QueryRowContext(ctx, q, args...).Scan(&n)` with an int destination.
fn tx_query_row_scan_int(t: &Tx, q: &str, args: &[Value], n: &mut i64) -> go::Error {
    let (rows, err) = sql::query(Some(t), q, args);
    if err.is_some() {
        return err;
    }
    // Row.Scan: defer r.rows.Close()
    let rows = DeferOwn::new(rows, |r| {
        let _ = sql::close_rows(r);
    });
    let r = rows.as_ref().expect("query succeeded");
    if !sql::next(Some(r)) {
        let e = sql::rows_err(Some(r));
        if e.is_some() {
            return e;
        }
        return err_no_rows();
    }
    let e = sql::scan_int(Some(r), n);
    if e.is_some() {
        return e;
    }
    sql::close_rows(rows.into_inner())
}

impl BunTx {
    /// Stands in for NewSelect().Model(...).Where(ByIDFilter, id).Exists(ctx): fakedb's first
    /// row holds 1, so only ID 1 exists.
    fn exists(&self, id: i64) -> (bool, go::Error) {
        let mut found: i64 = 0;
        let err = tx_query_row_scan_int(&self.tx, "SELECT id FROM integrations WHERE id = ?", &[Value::from(id)], &mut found);
        if err.is_some() {
            return (false, err);
        }
        (found == id, None)
    }

    fn update(&self, m: &IntegrationModel) -> ((), go::Error) {
        sql::exec(
            Some(&self.tx),
            "UPDATE integrations SET driver = ?, enabled = ?, parameters = ? WHERE id = ?",
            &[Value::from(m.driver.clone()), Value::from(m.enabled), Value::from(m.parameters.clone()), Value::from(m.id)],
        )
    }

    fn insert(&self, m: &IntegrationModel) -> ((), go::Error) {
        sql::exec(
            Some(&self.tx),
            "INSERT INTO integrations (id, driver, enabled, parameters) VALUES (?, ?, ?, ?)",
            &[Value::from(m.id), Value::from(m.driver.clone()), Value::from(m.enabled), Value::from(m.parameters.clone())],
        )
    }
}

struct Repository<'a> {
    database: Database<'a>,
}

impl<'a> Repository<'a> {
    fn save(&self, values: &Integration) -> go::Error {
        let (transaction, err) = self.database.begin();
        if err.is_some() {
            return err;
        }
        // The transaction lives in a cell; Commit takes it out. Rollback of an empty cell is
        // Go's Rollback after Commit: ErrTxDone, nothing reaches the driver.
        let transaction: RefCell<Option<BunTx>> = RefCell::new(transaction);

        // defer transaction.Rollback()  (error discarded, //nolint:errcheck)
        let _rollback = Defer::new(|| {
            let _ = sql::rollback(transaction.borrow_mut().take().map(|b| b.tx));
        });

        let (model, err) = to_model(values);
        if err.is_some() {
            // REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 101 (state Open)); is that intended?
            return err;
        }
        let model = model.expect("toModel succeeded");

        let (exists, err) = transaction.borrow().as_ref().expect("transaction is open").exists(values.id);
        if err.is_some() {
            // REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 106 (state Open)); is that intended?
            return err;
        }

        let err = if exists {
            transaction.borrow().as_ref().expect("transaction is open").update(&model).1
        } else {
            transaction.borrow().as_ref().expect("transaction is open").insert(&model).1
        };

        if err.is_some() {
            // REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 116 (state Open)); is that intended?
            return err;
        }

        // REVIEW: a path leaves the transaction unfinished (neither committed nor rolled back) (may still be open when V16_integration_save.(*repository).Save returns at line 119 (state Open)); is that intended?
        let taken = transaction.borrow_mut().take();
        sql::commit(taken.map(|b| b.tx))
    }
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
        let r = Repository { database: Database { db: db.as_ref().expect("sql.Open succeeded") } };
        let mut params = BTreeMap::new();
        params.insert("url".to_string(), "https://nas.local".to_string());
        let mut values = Integration { id: 1, driver: "truenas".into(), enabled: true, parameters: params };
        match mode.as_str() {
            "new" => values.id = 7,
            "invalid" => values.driver = "  ".into(),
            _ => {}
        }
        let err = r.save(&values);
        println!("save err {}", err.is_some());
        if let Some(e) = &err {
            println!("{}", e);
        }
        println!("returned");
    });
}
