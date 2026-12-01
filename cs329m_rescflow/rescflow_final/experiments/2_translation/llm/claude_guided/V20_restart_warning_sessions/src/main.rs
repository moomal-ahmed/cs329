// Translation of V20_restart_warning_sessions (clawbench sessionsEndingOnRestartWarning).
//
// RescFlow plans:
// - `rows`: category A, ROWS_GUARD — `defer func() { _ = rows.Close() }()` is a `DeferOwn`
//   guard over the rows (they are never reassigned, so reading them at exit is the same value).
// - `db`: category B, GLOBAL_OWNER | OWNED_GUARD — the handle is stored in the package-level
//   `readDB`, which owns it; main's `defer db.Close()` is a guard registered before the store
//   that takes the handle out of the global and closes it at main's exit.

use rescflow_rt::sql::{self, Db, Value};
use rescflow_rt::{go, Defer, DeferOwn};
use std::cell::{Cell, RefCell};

/// model stand-in.
struct Model {
    chat_restart_resume_window_minutes: Cell<i64>,
    default_restart_resume_window_minutes: Cell<i64>,
}

thread_local! {
    static MODEL: Model = Model {
        chat_restart_resume_window_minutes: Cell::new(30),
        default_restart_resume_window_minutes: Cell::new(120),
    };
    /// store stand-in: `var readDB *sql.DB` (the global owner of the handle).
    static READ_DB: RefCell<Option<Db>> = const { RefCell::new(None) };
}

fn sessions_ending_on_restart_warning(mode: &str) -> Vec<String> {
    let mut window_minutes = MODEL.with(|m| m.chat_restart_resume_window_minutes.get());
    // A negative value is unrepresentable (PATCH rejects it); treat it as the default rather
    // than letting it invert the comparison.
    if window_minutes < 0 {
        window_minutes = MODEL.with(|m| m.default_restart_resume_window_minutes.get());
    }

    let mut query = String::from("SELECT h.session_id FROM chat_history h JOIN (SELECT session_id, MAX(id) AS last_id FROM chat_history WHERE role = 'assistant' GROUP BY session_id) last ON last.session_id = h.session_id AND last.last_id = h.id JOIN chat_sessions s ON s.id = h.session_id AND s.archived = 0 WHERE h.content LIKE '%\"reason\":\"restart\"%' AND h.session_id IS NOT NULL AND h.session_id <> ''");
    let mut args: Vec<Value> = Vec::new();
    if window_minutes > 0 {
        query.push_str(" AND COALESCE(h.completed_at, h.created_at) > datetime('now', ?)");
        args.push(Value::from(format!("-{window_minutes} minutes")));
    }
    // store.ReadDB().Query(query, args...)
    let (rows, err) = READ_DB.with(|g| sql::db_query(g.borrow().as_ref(), &query, &args));
    if err.is_some() {
        // A failed scan must not abort startup: the streaming=1 signal above is already
        // recorded, and this is the secondary path.
        println!("restart resume: could not scan restart warnings {}", err.is_some());
        return Vec::new();
    }
    // defer func() { _ = rows.Close() }()
    let rows = DeferOwn::new(rows, |r| {
        let _ = sql::close_rows(r);
    });
    let r = rows.as_ref().expect("query succeeded");

    let mut out = Vec::new();
    while sql::next(Some(r)) {
        let mut session_id = String::new();
        let err = if mode == "badscan" { sql::scan_n(Some(r), 2) } else { sql::scan_str(Some(r), &mut session_id) };
        if err.is_some() {
            continue;
        }
        out.push(session_id);
    }
    let err = sql::rows_err(Some(r));
    if err.is_some() {
        println!("restart resume: restart-warning scan was partial {}", err.is_some());
        return Vec::new();
    }
    out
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
        // defer db.Close(): the handle moves into the global owner just below and is never
        // replaced there, so closing what the global holds at exit closes this same db.
        let _close_db = Defer::new(|| {
            let d = READ_DB.with(|g| g.borrow_mut().take());
            let _ = sql::close_db(d);
        });
        // readDB = db
        READ_DB.with(|g| *g.borrow_mut() = db);
        match mode.as_str() {
            "nowindow" => MODEL.with(|m| m.chat_restart_resume_window_minutes.set(0)),
            "negative" => MODEL.with(|m| m.chat_restart_resume_window_minutes.set(-5)),
            _ => {}
        }
        let ids = sessions_ending_on_restart_warning(&mode);
        println!("sessions {} {}", ids.len(), ids.join(","));
        println!("returned");
    });
}
