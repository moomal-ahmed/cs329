// Translation of V19_dashboard_window_rows (kiji-proxy DashboardWindowRows, scanMetricsSeedRows).
//
// RescFlow plans:
// - both `rows` (one per QueryContext branch): category C, REVIEW — kept exactly as Go
//   behaves: whichever branch ran, its rows go into the `defer rows.Close()` guard, which
//   closes them at function exit. REVIEW comments mark the returns the analysis asked about.
// - `db`: category A, OWNED_GUARD — `defer db.Close()` is a guard at main scope.
//
// Times: the only times are UTC, kept as (date, time) text; RFC 3339 output is built from it.

use rescflow_rt::sql::{self, Db, Rows, Value};
use rescflow_rt::{go, DeferOwn};
use std::io;
use std::rc::Rc;

struct LogEntry {
    pii_type: String,
    confidence: f64,
}

struct MetricsSeedRow {
    /// "YYYY-MM-DD HH:MM:SS", already validated by `parse_sqlite_time`
    timestamp: String,
    model: String,
    types: Vec<String>,
    confidences: Vec<f64>,
}

struct SqlitePiiMappingDb<'a> {
    db: &'a Db,
}

#[derive(Clone, Default)]
struct NullString {
    string: String,
    valid: bool,
}

#[derive(Clone, Default)]
struct LogFixture {
    timestamp: String,
    model: NullString,
    detected: String,
}

/// The fixture table, with main's per-mode edits applied.
fn fixture(n: i64, mode: &str) -> LogFixture {
    let mut f = match n {
        1 => LogFixture {
            timestamp: "2026-02-01 08:15:00".into(),
            model: NullString { string: "gpt-4o".into(), valid: true },
            detected: r#"[{"pii_type":"EMAIL","confidence":0.98},{"pii_type":"PHONE","confidence":0.7}]"#.into(),
        },
        2 => LogFixture {
            timestamp: "2026-02-02 19:40:00".into(),
            model: NullString::default(),
            detected: r#"[{"pii_type":"SSN","confidence":0.91}]"#.into(),
        },
        _ => LogFixture::default(),
    };
    match (mode, n) {
        ("badts", 2) => f.timestamp = "02/02/2026 7pm".into(),
        ("badjson", 1) => f.detected = "{not json".into(),
        _ => {}
    }
    f
}

fn scan_log_row(rows: &Rows, timestamp: &mut String, model: &mut NullString, detected: &mut String, mode: &str) -> go::Error {
    let mut n: i64 = 0;
    let err = if mode == "badscan" { sql::scan_n(Some(rows), 2) } else { sql::scan_int(Some(rows), &mut n) };
    if err.is_some() {
        return err;
    }
    let f = fixture(n, mode);
    *timestamp = f.timestamp;
    *model = f.model;
    *detected = f.detected;
    None
}

/// `fmt.Errorf("<prefix>: %w", err)`
fn wrap(prefix: &str, e: &go::Error) -> go::Error {
    let inner = e.as_ref().map(|e| e.to_string()).unwrap_or_else(|| "%!w(<nil>)".to_string());
    Some(Rc::new(io::Error::other(format!("{prefix}: {inner}"))))
}

// ------------------------------------------------------------------ minimal JSON

enum Json {
    Null,
    Bool(bool),
    Num(f64),
    Str(String),
    Arr(Vec<Json>),
    Obj(Vec<(String, Json)>),
}

struct Parser<'a> {
    b: &'a [u8],
    i: usize,
}

impl<'a> Parser<'a> {
    fn ws(&mut self) {
        while self.i < self.b.len() && matches!(self.b[self.i], b' ' | b'\t' | b'\n' | b'\r') {
            self.i += 1;
        }
    }
    fn value(&mut self) -> Option<Json> {
        self.ws();
        match *self.b.get(self.i)? {
            b'[' => {
                self.i += 1;
                let mut v = Vec::new();
                self.ws();
                if self.b.get(self.i) == Some(&b']') {
                    self.i += 1;
                    return Some(Json::Arr(v));
                }
                loop {
                    v.push(self.value()?);
                    self.ws();
                    match *self.b.get(self.i)? {
                        b',' => self.i += 1,
                        b']' => {
                            self.i += 1;
                            return Some(Json::Arr(v));
                        }
                        _ => return None,
                    }
                }
            }
            b'{' => {
                self.i += 1;
                let mut v = Vec::new();
                self.ws();
                if self.b.get(self.i) == Some(&b'}') {
                    self.i += 1;
                    return Some(Json::Obj(v));
                }
                loop {
                    self.ws();
                    let k = match self.value()? {
                        Json::Str(s) => s,
                        _ => return None,
                    };
                    self.ws();
                    if self.b.get(self.i) != Some(&b':') {
                        return None;
                    }
                    self.i += 1;
                    let val = self.value()?;
                    v.push((k, val));
                    self.ws();
                    match *self.b.get(self.i)? {
                        b',' => self.i += 1,
                        b'}' => {
                            self.i += 1;
                            return Some(Json::Obj(v));
                        }
                        _ => return None,
                    }
                }
            }
            b'"' => {
                self.i += 1;
                let mut s = String::new();
                loop {
                    let c = *self.b.get(self.i)?;
                    self.i += 1;
                    match c {
                        b'"' => return Some(Json::Str(s)),
                        b'\\' => {
                            let e = *self.b.get(self.i)?;
                            self.i += 1;
                            match e {
                                b'"' => s.push('"'),
                                b'\\' => s.push('\\'),
                                b'/' => s.push('/'),
                                b'n' => s.push('\n'),
                                b't' => s.push('\t'),
                                b'r' => s.push('\r'),
                                b'b' => s.push('\u{8}'),
                                b'f' => s.push('\u{c}'),
                                b'u' => {
                                    let h = std::str::from_utf8(self.b.get(self.i..self.i + 4)?).ok()?;
                                    let cp = u32::from_str_radix(h, 16).ok()?;
                                    self.i += 4;
                                    s.push(char::from_u32(cp).unwrap_or('\u{fffd}'));
                                }
                                _ => return None,
                            }
                        }
                        c if c < 0x20 => return None,
                        _ => {
                            // copy one UTF-8 sequence
                            let start = self.i - 1;
                            let mut end = self.i;
                            while end < self.b.len() && (self.b[end] & 0xC0) == 0x80 {
                                end += 1;
                            }
                            s.push_str(&String::from_utf8_lossy(&self.b[start..end]));
                            self.i = end;
                        }
                    }
                }
            }
            b't' if self.b[self.i..].starts_with(b"true") => {
                self.i += 4;
                Some(Json::Bool(true))
            }
            b'f' if self.b[self.i..].starts_with(b"false") => {
                self.i += 5;
                Some(Json::Bool(false))
            }
            b'n' if self.b[self.i..].starts_with(b"null") => {
                self.i += 4;
                Some(Json::Null)
            }
            b'-' | b'0'..=b'9' => {
                let start = self.i;
                while self.i < self.b.len() && matches!(self.b[self.i], b'-' | b'+' | b'.' | b'e' | b'E' | b'0'..=b'9') {
                    self.i += 1;
                }
                let t = std::str::from_utf8(&self.b[start..self.i]).ok()?;
                t.parse::<f64>().ok().map(Json::Num)
            }
            _ => None,
        }
    }
}

/// `json.Unmarshal(data, &[]LogEntry)`: Err on any syntax or type error.
fn unmarshal_log_entries(data: &str) -> Result<Vec<LogEntry>, ()> {
    let mut p = Parser { b: data.as_bytes(), i: 0 };
    let v = p.value().ok_or(())?;
    p.ws();
    if p.i != p.b.len() {
        return Err(());
    }
    let items = match v {
        Json::Null => return Ok(Vec::new()),
        Json::Arr(a) => a,
        _ => return Err(()),
    };
    let mut out = Vec::new();
    let mut type_err = false;
    for it in items {
        let mut e = LogEntry { pii_type: String::new(), confidence: 0.0 };
        match it {
            Json::Null => {}
            Json::Obj(fields) => {
                for (k, val) in fields {
                    if k.eq_ignore_ascii_case("pii_type") {
                        match val {
                            Json::Str(s) => e.pii_type = s,
                            Json::Null => {}
                            _ => type_err = true,
                        }
                    } else if k.eq_ignore_ascii_case("confidence") {
                        match val {
                            Json::Num(n) => e.confidence = n,
                            Json::Null => {}
                            _ => type_err = true,
                        }
                    }
                }
            }
            _ => type_err = true,
        }
        out.push(e);
    }
    if type_err {
        Err(())
    } else {
        Ok(out)
    }
}

// ------------------------------------------------------------------ time

/// `time.Parse("2006-01-02 15:04:05", s)` (ranges checked as Go does).
fn parse_sqlite_time(s: &str) -> Option<String> {
    let b = s.as_bytes();
    if b.len() != 19 || b[4] != b'-' || b[7] != b'-' || b[10] != b' ' || b[13] != b':' || b[16] != b':' {
        return None;
    }
    let num = |r: std::ops::Range<usize>| -> Option<u32> {
        let t = &s[r];
        if t.bytes().all(|c| c.is_ascii_digit()) {
            t.parse().ok()
        } else {
            None
        }
    };
    let y = num(0..4)?;
    let mo = num(5..7)?;
    let d = num(8..10)?;
    let h = num(11..13)?;
    let mi = num(14..16)?;
    let se = num(17..19)?;
    let leap = (y % 4 == 0 && y % 100 != 0) || y % 400 == 0;
    let dim = match mo {
        1 | 3 | 5 | 7 | 8 | 10 | 12 => 31,
        4 | 6 | 9 | 11 => 30,
        2 => {
            if leap {
                29
            } else {
                28
            }
        }
        _ => return None,
    };
    if d < 1 || d > dim || h > 23 || mi > 59 || se > 59 {
        return None;
    }
    Some(s.to_string())
}

fn rfc3339(ts: &str) -> String {
    format!("{}T{}Z", &ts[0..10], &ts[11..19])
}

/// Go's `%v` of a `[]float64`.
fn fmt_floats(v: &[f64]) -> String {
    let parts: Vec<String> = v.iter().map(|f| format!("{f}")).collect();
    format!("[{}]", parts.join(" "))
}

/// Go's `%q` for a string (ASCII cases).
fn go_quote(s: &str) -> String {
    let mut out = String::from("\"");
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

impl<'a> SqlitePiiMappingDb<'a> {
    /// Returns the privacy-safe projection of every proxied ("request_masked") request at or
    /// after `since` (None = zero time = full history), ordered oldest first.
    fn dashboard_window_rows(&self, since: Option<&str>, mode: &str) -> (Vec<MetricsSeedRow>, go::Error) {
        const BASE: &str = "SELECT timestamp, model, detected_pii FROM logs WHERE direction = 'request_masked'";

        let (rows, err) = match since {
            None => sql::db_query(Some(self.db), &format!("{BASE} ORDER BY timestamp ASC"), &[]),
            // Stored timestamps use SQLite datetime('now') (UTC "YYYY-MM-DD HH:MM:SS"); compare
            // against the same fixed-width format so the string compare is chronological.
            Some(since) => sql::db_query(Some(self.db), &format!("{BASE} AND timestamp >= ? ORDER BY timestamp ASC"), &[Value::from(since)]),
        };
        if err.is_some() {
            // REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?  [rows from the since.IsZero() query]
            // REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 83 (state MaybeOpen)); is that intended?  [rows from the `since` query]
            return (Vec::new(), wrap("failed to query dashboard window rows", &err));
        }
        // defer rows.Close()
        let rows = DeferOwn::new(rows, |r| {
            let _ = sql::close_rows(r);
        });

        // REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?  [rows from the since.IsZero() query]
        // REVIEW: a path leaves the rows open (may still be open when V19_dashboard_window_rows.(*SQLitePIIMappingDB).DashboardWindowRows returns at line 87 (state Open|Closed|Failed)); is that intended?  [rows from the `since` query]
        scan_metrics_seed_rows(rows.as_ref().expect("query succeeded"), mode)
    }
}

/// Scans rows of (timestamp, model, detected_pii) into the privacy-safe projection.
fn scan_metrics_seed_rows(rows: &Rows, mode: &str) -> (Vec<MetricsSeedRow>, go::Error) {
    let mut out = Vec::new();
    while sql::next(Some(rows)) {
        let mut timestamp = String::new();
        let mut model = NullString::default();
        let mut detected_json = String::new();

        let err = scan_log_row(rows, &mut timestamp, &mut model, &mut detected_json, mode);
        if err.is_some() {
            return (Vec::new(), wrap("failed to scan metrics seed row", &err));
        }

        let mut detected = Vec::new();
        if !detected_json.is_empty() {
            match unmarshal_log_entries(&detected_json) {
                Ok(d) => detected = d,
                // Skip a malformed row rather than failing the whole query.
                Err(()) => continue,
            }
        }

        let types: Vec<String> = detected.iter().map(|e| e.pii_type.clone()).collect();
        let confs: Vec<f64> = detected.iter().map(|e| e.confidence).collect();

        let parsed = match parse_sqlite_time(&timestamp) {
            Some(t) => t,
            None => {
                println!("[SQLiteDB] Skipping metrics seed row with unparseable timestamp {}", go_quote(&timestamp));
                continue;
            }
        };

        let mut row = MetricsSeedRow { timestamp: parsed, model: String::new(), types, confidences: confs };
        if model.valid {
            row.model = model.string;
        }
        out.push(row);
    }

    let err = sql::rows_err(Some(rows));
    if err.is_some() {
        return (Vec::new(), wrap("failed to iterate metrics seed rows", &err));
    }
    (out, None)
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
        // since = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), formatted "2006-01-02 15:04:05"
        let since = if mode == "since" { Some("2026-02-01 00:00:00") } else { None };
        let s = SqlitePiiMappingDb { db: db.as_ref().expect("sql.Open succeeded") };
        let (out, err) = s.dashboard_window_rows(since, &mode);
        println!("rows {} err {}", out.len(), err.is_some());
        for r in &out {
            println!("{} {} {} {}", rfc3339(&r.timestamp), format!("model={}", r.model), r.types.join(","), fmt_floats(&r.confidences));
        }
        println!("returned");
    });
}
