// Translation of V12_list_tasks_from_db (wgpsec/redc TaskScheduler.ListAllTasksFromDB).
//
// RescFlow plans:
// - `rows`: category A, ROWS_GUARD — `defer rows.Close()` is a `DeferOwn` guard over the rows.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a `DeferOwn` guard at main scope.
// - `TaskScheduler` mutex: category A, MUTEX_INNER — `tasks` lives inside the `RwLock`;
//   `db` is never written and stays outside it.
//
// Times: every time in this program is UTC and formatted as RFC 3339 with a `Z` suffix, so a
// time is kept as its RFC 3339 text (which orders chronologically) and the zero time as `None`.

use rescflow_rt::sql::{self, Db, Rows, Value};
use rescflow_rt::{go, DeferOwn};
use std::collections::HashMap;
use std::sync::RwLock;

#[derive(Clone, Default)]
struct ScheduledTask {
    id: String,
    case_id: String,
    case_name: String,
    action: String,
    scheduled_at: Option<String>,
    created_at: Option<String>,
    status: String,
    error: String,
    repeat_type: String,
    repeat_interval: i64,
    completed_at: Option<String>,
    ssh_command: String,
    task_result: String,
    notify_enabled: bool,
}

struct TaskScheduler<'a> {
    db: Option<&'a Db>,
    tasks: RwLock<HashMap<String, ScheduledTask>>,
}

/// `fixedNow` (2026-03-10T12:00:00Z) and the offsets the program derives from it.
const FIXED_NOW_PLUS_1H: &str = "2026-03-10T13:00:00Z";
const FIXED_NOW_MINUS_1H: &str = "2026-03-10T11:00:00Z";
const CUTOFF: &str = "2026-03-03T12:00:00Z"; // fixedNow - 7*24h

#[derive(Clone, Default)]
struct NullString {
    string: String,
    valid: bool,
}

#[derive(Clone, Default)]
struct TaskFixture {
    id: &'static str,
    case_id: &'static str,
    case_name: &'static str,
    action: &'static str,
    scheduled_at: &'static str,
    created_at: &'static str,
    status: &'static str,
    error_str: NullString,
    repeat_type: &'static str,
    repeat_interval: i64,
    completed_at: NullString,
    ssh_command: &'static str,
    task_result: &'static str,
    notify: i64,
}

fn fixture(n: i64) -> TaskFixture {
    match n {
        1 => TaskFixture {
            id: "t-1",
            case_id: "c-9",
            case_name: "web",
            action: "start",
            scheduled_at: "2026-03-11T08:00:00Z",
            created_at: "2026-03-09T08:00:00Z",
            status: "pending",
            error_str: NullString::default(),
            repeat_type: "",
            repeat_interval: 0,
            completed_at: NullString::default(),
            ssh_command: "",
            task_result: "",
            notify: 1,
        },
        2 => TaskFixture {
            id: "t-2",
            case_id: "c-9",
            case_name: "web",
            action: "stop",
            scheduled_at: "2026-03-08T08:00:00Z",
            created_at: "2026-03-07T08:00:00Z",
            status: "failed",
            error_str: NullString { string: "ssh timeout".into(), valid: true },
            repeat_type: "daily",
            repeat_interval: 86400,
            completed_at: NullString { string: "2026-03-08T08:05:00Z".into(), valid: true },
            ssh_command: "uptime",
            task_result: "",
            notify: 0,
        },
        _ => TaskFixture::default(),
    }
}

/// Scanned column values of one row.
#[derive(Default)]
struct Scanned {
    scheduled_at: String,
    created_at: String,
    error_str: NullString,
    completed_at: NullString,
    notify: i64,
}

/// Fills the Scan destinations from the fixture row selected by the single fakedb column.
fn scan_task(rows: &Rows, task: &mut ScheduledTask, sc: &mut Scanned, mode: &str) -> go::Error {
    let mut n: i64 = 0;
    let err = if mode == "badscan" { sql::scan_n(Some(rows), 2) } else { sql::scan_int(Some(rows), &mut n) };
    if err.is_some() {
        return err;
    }
    let f = fixture(n);
    task.id = f.id.into();
    task.case_id = f.case_id.into();
    task.case_name = f.case_name.into();
    task.action = f.action.into();
    sc.scheduled_at = f.scheduled_at.into();
    sc.created_at = f.created_at.into();
    task.status = f.status.into();
    sc.error_str = f.error_str;
    task.repeat_type = f.repeat_type.into();
    task.repeat_interval = f.repeat_interval;
    sc.completed_at = f.completed_at;
    task.ssh_command = f.ssh_command.into();
    task.task_result = f.task_result.into();
    sc.notify = f.notify;
    None
}

/// `time.Parse(time.RFC3339, s)` for the `...Z` texts used here; zero time on failure.
fn parse_rfc3339(s: &str) -> Option<String> {
    let b = s.as_bytes();
    let ok = b.len() == 20
        && b[4] == b'-'
        && b[7] == b'-'
        && b[10] == b'T'
        && b[13] == b':'
        && b[16] == b':'
        && b[19] == b'Z'
        && [0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18].iter().all(|&i| b[i].is_ascii_digit());
    if ok {
        Some(s.to_string())
    } else {
        None
    }
}

fn format_time(t: &Option<String>) -> String {
    t.clone().unwrap_or_else(|| "0001-01-01T00:00:00Z".to_string())
}

impl<'a> TaskScheduler<'a> {
    /// Returns the in-memory tasks, newest schedule first.
    fn list_tasks(&self) -> Vec<ScheduledTask> {
        let guard = self.tasks.read().unwrap();
        let mut tasks: Vec<ScheduledTask> = guard.values().cloned().collect();
        tasks.sort_by(|a, b| b.scheduled_at.cmp(&a.scheduled_at));
        tasks
    }

    fn list_all_tasks_from_db(&self, mode: &str) -> Vec<ScheduledTask> {
        let db = match self.db {
            None => return self.list_tasks(),
            Some(d) => d,
        };
        let (rows, err) = sql::db_query(
            Some(db),
            "SELECT id, case_id, case_name, action, scheduled_at, created_at, status, error, COALESCE(repeat_type, 'once'), COALESCE(repeat_interval, 0), completed_at, COALESCE(ssh_command, ''), COALESCE(task_result, ''), COALESCE(notify_enabled, 0) FROM scheduled_tasks WHERE created_at > ? OR status = 'pending' ORDER BY scheduled_at DESC",
            &[Value::from(CUTOFF)],
        );
        if err.is_some() {
            return self.list_tasks();
        }
        // defer rows.Close()
        let rows = DeferOwn::new(rows, |r| {
            let _ = sql::close_rows(r);
        });
        let r = rows.as_ref().expect("query succeeded");

        let mut tasks = Vec::new();
        while sql::next(Some(r)) {
            let mut task = ScheduledTask::default();
            let mut sc = Scanned::default();
            let err = scan_task(r, &mut task, &mut sc, mode);
            if err.is_some() {
                continue;
            }
            task.notify_enabled = sc.notify != 0;
            task.scheduled_at = parse_rfc3339(&sc.scheduled_at);
            task.created_at = parse_rfc3339(&sc.created_at);
            if sc.error_str.valid {
                task.error = sc.error_str.string.clone();
            }
            if sc.completed_at.valid {
                task.completed_at = parse_rfc3339(&sc.completed_at.string);
            }
            if task.repeat_type.is_empty() {
                task.repeat_type = "once".into();
            }
            tasks.push(task);
        }
        tasks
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
        let mut mem = HashMap::new();
        mem.insert(
            "mem-1".to_string(),
            ScheduledTask {
                id: "mem-1".into(),
                status: "pending".into(),
                repeat_type: "once".into(),
                scheduled_at: Some(FIXED_NOW_PLUS_1H.into()),
                ..Default::default()
            },
        );
        mem.insert(
            "mem-2".to_string(),
            ScheduledTask {
                id: "mem-2".into(),
                status: "done".into(),
                repeat_type: "once".into(),
                scheduled_at: Some(FIXED_NOW_MINUS_1H.into()),
                ..Default::default()
            },
        );
        let mut s = TaskScheduler { db: db.as_ref(), tasks: RwLock::new(mem) };
        if mode == "nodb" {
            s.db = None;
        }
        let tasks = s.list_all_tasks_from_db(&mode);
        println!("tasks {}", tasks.len());
        for t in &tasks {
            println!(
                "{} {} {} {} {} {} {} {}",
                t.id,
                t.status,
                t.repeat_type,
                t.repeat_interval,
                format_time(&t.scheduled_at),
                format!("err={}", t.error),
                format!("completed={}", t.completed_at.is_some()),
                format!("notify={}", t.notify_enabled)
            );
        }
        println!("returned");
    });
}
