// Translation of V17_list_accounts (JoyCode2Api Store.ListAccounts).
//
// RescFlow plans:
// - `rows`: category A, ROWS_GUARD — `defer rows.Close()` is a `DeferOwn` guard over the rows.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.

use rescflow_rt::sql::{self, Db, Rows};
use rescflow_rt::{go, DeferOwn};

#[derive(Clone, Default)]
struct AccountInfo {
    user_id: String,
    nickname: String,
    remark: String,
    api_token: String,
    is_default: bool,
    default_model: String,
    created_at: String,
    credential_valid: bool,
    credential_refresh_at: String,
    credential_checked_at: String,
    display_order: i64,
}

struct Store<'a> {
    db: &'a Db,
}

#[derive(Default)]
struct AccountFixture {
    user_id: &'static str,
    nickname: &'static str,
    remark: &'static str,
    token: &'static str,
    is_def: i64,
    model: &'static str,
    created: &'static str,
    valid: bool,
    refreshed: &'static str,
    order: i64,
}

fn fixture(n: i64) -> AccountFixture {
    match n {
        1 => AccountFixture {
            user_id: "u-100",
            nickname: "main",
            remark: "",
            token: "tok-a",
            is_def: 1,
            model: "gpt-4o",
            created: "2026-01-01 10:00:00",
            valid: true,
            refreshed: "2026-02-01 09:00:00",
            order: 1,
        },
        2 => AccountFixture {
            user_id: "u-200",
            nickname: "backup",
            remark: "spare key",
            token: "tok-b",
            is_def: 0,
            model: "",
            created: "2026-01-05 11:30:00",
            valid: false,
            refreshed: "",
            order: 2,
        },
        _ => AccountFixture::default(),
    }
}

fn scan_account(rows: &Rows, a: &mut AccountInfo, is_def: &mut i64, mode: &str) -> go::Error {
    let mut n: i64 = 0;
    let err = if mode == "badscan" { sql::scan_n(Some(rows), 2) } else { sql::scan_int(Some(rows), &mut n) };
    if err.is_some() {
        return err;
    }
    let f = fixture(n);
    a.user_id = f.user_id.into();
    a.nickname = f.nickname.into();
    a.remark = f.remark.into();
    a.api_token = f.token.into();
    *is_def = f.is_def;
    a.default_model = f.model.into();
    a.created_at = f.created.into();
    a.credential_valid = f.valid;
    a.credential_refresh_at = f.refreshed.into();
    a.display_order = f.order;
    None
}

/// Go's `%q` for a string.
fn go_quote(s: &str) -> String {
    let mut out = String::from("\"");
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '\u{7}' => out.push_str("\\a"),
            '\u{8}' => out.push_str("\\b"),
            '\u{c}' => out.push_str("\\f"),
            '\u{b}' => out.push_str("\\v"),
            c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

impl<'a> Store<'a> {
    fn list_accounts(&self, mode: &str) -> (Vec<AccountInfo>, go::Error) {
        let (rows, err) = sql::db_query(
            Some(self.db),
            "SELECT user_id, nickname, remark, api_token, is_default, default_model, created_at, credential_valid, credential_refreshed_at, COALESCE(display_order, 0) FROM accounts ORDER BY display_order, created_at",
            &[],
        );
        if let Some(e) = &err {
            println!("store: list accounts query failed error {}", e);
            return (Vec::new(), err);
        }
        // defer rows.Close()
        let rows = DeferOwn::new(rows, |r| {
            let _ = sql::close_rows(r);
        });
        let r = rows.as_ref().expect("query succeeded");

        let mut accounts = Vec::new();
        while sql::next(Some(r)) {
            let mut a = AccountInfo::default();
            let mut is_def: i64 = 0;
            let err = scan_account(r, &mut a, &mut is_def, mode);
            if err.is_some() {
                println!("store: list accounts scan failed error {}", err.is_some());
                return (Vec::new(), err);
            }
            a.is_default = is_def == 1;
            a.credential_checked_at = a.credential_refresh_at.clone();
            accounts.push(a);
        }
        (accounts, sql::rows_err(Some(r)))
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
        let s = Store { db: db.as_ref().expect("sql.Open succeeded") };
        let (accounts, err) = s.list_accounts(&mode);
        println!("accounts {} err {}", accounts.len(), err.is_some());
        for a in &accounts {
            println!(
                "{} {} default={} model={} valid={} checked={} order={}",
                a.user_id,
                go_quote(&a.nickname),
                a.is_default,
                go_quote(&a.default_model),
                a.credential_valid,
                go_quote(&a.credential_checked_at),
                a.display_order
            );
        }
        println!("returned");
    });
}
