// Translation of V02_sync_result_save (adapted from liweiyi88/onedump binlog/syncer.go).
// RescFlow: resource `syncFile` is category A, plan OWNED_GUARD.

use rescflow_rt::{go, Defer, DeferClose};
use std::fs::File;
use std::io::Write;

const SYNC_RESULT_FILE: &str = "rf-v02-binlog-sync.log"; // The default binlog sync result filename

struct SyncResult {
    finished_at: &'static str, // fixedNow = 2026-01-02T03:04:05Z, as json.Marshal prints it
    files: Vec<String>,
    ok: bool,
    error: String,
}

fn new_sync_result(files: Vec<String>, err: Option<String>) -> SyncResult {
    let mut sync_error = String::new();
    let mut ok = false;
    match err {
        Some(e) => sync_error = e,
        None => ok = true,
    }
    SyncResult { files, error: sync_error, finished_at: "2026-01-02T03:04:05Z", ok }
}

/// A JSON string as encoding/json writes it (HTML-safe escaping included).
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

impl SyncResult {
    fn marshal(&self) -> Vec<u8> {
        let files: Vec<String> = self.files.iter().map(|f| json_string(f)).collect();
        format!(
            "{{\"finished_at\":{},\"files\":[{}],\"ok\":{},\"error\":{}}}",
            json_string(self.finished_at),
            files.join(","),
            self.ok,
            json_string(&self.error)
        )
        .into_bytes()
    }

    fn save(&self, dir: &str, log_file: &str) -> Option<String> {
        let encoded = self.marshal();

        let mut result_file = join(&[dir, SYNC_RESULT_FILE]);

        if !log_file.trim_matches(go_is_space).is_empty() {
            result_file = log_file.to_string();
        }

        // Ensure the directory for the result file exists
        if let Err(e) = mkdir_all(&dir_of(&result_file), 0o755) {
            return Some(format!("fail to create result log directory, error: {}", e));
        }

        let opened = {
            use std::os::unix::fs::OpenOptionsExt;
            std::fs::OpenOptions::new().append(true).create(true).mode(0o644).open(&result_file)
        };
        println!("open {} {}", base(&result_file), opened.is_ok());
        let sync_file: File = match opened {
            Ok(f) => f,
            Err(e) => {
                return Some(format!("fail to open sync result file, error: {}", path_err("open", &result_file, &e)))
            }
        };

        // defer func() { syncFile.Close() ... }(): the guard owns the file; the closure reads
        // resultFile (never reassigned after this point) when it runs at function exit.
        let rf = result_file.clone();
        let sync_file = DeferClose::with(sync_file, move |f: File| {
            let r = rescflow_rt::close(f);
            println!("close {} {}", base(&rf), r.is_ok());
            if let Err(e) = r {
                println!("fail to close sync file {} {}", rf, path_err("close", &rf, &e));
            }
        });

        let mut data = encoded;
        data.extend_from_slice(b"\n");
        let err = (&*sync_file).write_all(&data).err().map(|e| path_err("write", &result_file, &e));

        err
    }
}

fn real_main() {
    let argv = go::args();
    if argv.len() < 2 {
        go::panic("pass input file path".to_string());
    }
    let path = argv[1].clone();
    let mode = if argv.len() > 2 { argv[2].clone() } else { String::new() };
    let dir = dir_of(&path);
    let mut log_file = String::new();
    let mut sync_err: Option<String> = None;
    let mut remove_v02: Option<String> = None;
    match mode.as_str() {
        "logfile" => {
            log_file = format!("{}.v02/custom.log", path);
            remove_v02 = Some(format!("{}.v02", path));
        }
        "baddir" => log_file = join(&[&path, "under-a-file.log"]),
        "failed" => sync_err = Some("upload interrupted".to_string()),
        _ => {}
    }
    let _remove_v02 = remove_v02.map(|p| Defer::new(move || remove_all(&p)));
    let mut target = join(&[&dir, SYNC_RESULT_FILE]);
    if !log_file.is_empty() {
        target = log_file.clone();
    }
    let t = target.clone();
    let _remove_target = Defer::new(move || {
        let _ = go::remove(&t);
    });

    let res = new_sync_result(vec!["binlog.000002".to_string(), "binlog.000001".to_string()], sync_err);
    for i in 0..2 {
        let err = res.save(&dir, &log_file);
        println!("save {} err {}", i, err.is_some());
        if let Some(e) = err {
            println!("{}", e);
        }
    }
    if let Ok(data) = std::fs::read(&target) {
        let text = String::from_utf8_lossy(&data).into_owned();
        for line in text.trim_matches(go_is_space).split('\n') {
            println!("logged {}", line);
        }
    }
    println!("returned");
}

fn main() {
    go::main(real_main);
}

// ------------------------------------------------------------------ Go library helpers

/// The text Go prints for a syscall errno (`syscall.Errno.Error()`): the C strerror text with
/// a lowercase first letter, without Rust's " (os error N)" suffix.
#[allow(dead_code)]
fn errno_text(e: &std::io::Error) -> String {
    let s = e.to_string();
    let s = match s.rfind(" (os error ") {
        Some(i) if e.raw_os_error().is_some() => s[..i].to_string(),
        _ => s,
    };
    let mut c = s.chars();
    match c.next() {
        Some(f) => f.to_lowercase().collect::<String>() + c.as_str(),
        None => s,
    }
}

/// Go's `*PathError` text: "op path: errno".
#[allow(dead_code)]
fn path_err(op: &str, path: &str, e: &std::io::Error) -> String {
    format!("{} {}: {}", op, path, errno_text(e))
}

/// `filepath.Clean`
#[allow(dead_code)]
fn clean(p: &str) -> String {
    if p.is_empty() {
        return ".".to_string();
    }
    let rooted = p.starts_with('/');
    let mut out: Vec<&str> = Vec::new();
    for comp in p.split('/') {
        match comp {
            "" | "." => {}
            ".." => {
                if let Some(l) = out.last() {
                    if *l != ".." {
                        out.pop();
                        continue;
                    }
                }
                if !rooted {
                    out.push("..");
                }
            }
            c => out.push(c),
        }
    }
    let s = out.join("/");
    if rooted {
        format!("/{}", s)
    } else if s.is_empty() {
        ".".to_string()
    } else {
        s
    }
}

/// `filepath.Join`
#[allow(dead_code)]
fn join(elems: &[&str]) -> String {
    let parts: Vec<&str> = elems.iter().copied().filter(|e| !e.is_empty()).collect();
    if parts.is_empty() {
        return String::new();
    }
    clean(&parts.join("/"))
}

/// `filepath.Dir`
#[allow(dead_code)]
fn dir_of(p: &str) -> String {
    match p.rfind('/') {
        Some(i) => clean(&p[..i + 1]),
        None => ".".to_string(),
    }
}

/// `filepath.Base`
#[allow(dead_code)]
fn base(p: &str) -> String {
    if p.is_empty() {
        return ".".to_string();
    }
    let t = p.trim_end_matches('/');
    if t.is_empty() {
        return "/".to_string();
    }
    match t.rfind('/') {
        Some(i) => t[i + 1..].to_string(),
        None => t.to_string(),
    }
}

/// `os.WriteFile(path, data, perm)`: open (create, truncate), write, close.
#[allow(dead_code)]
fn write_file(p: &str, data: &[u8], perm: u32) -> std::io::Result<()> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    let mut f = std::fs::OpenOptions::new().write(true).create(true).truncate(true).mode(perm).open(p)?;
    let w = f.write_all(data);
    let c = rescflow_rt::close(f);
    w.and(c)
}

/// `os.MkdirAll(path, perm)`, following Go's algorithm so that the error names the same path.
#[allow(dead_code)]
fn mkdir_all(path: &str, perm: u32) -> Result<(), String> {
    use std::os::unix::fs::DirBuilderExt;
    if let Ok(m) = std::fs::metadata(path) {
        if m.is_dir() {
            return Ok(());
        }
        return Err(format!("mkdir {}: not a directory", path));
    }
    let b = path.as_bytes();
    let mut i = b.len();
    while i > 0 && b[i - 1] == b'/' {
        i -= 1;
    }
    let mut j = i;
    while j > 0 && b[j - 1] != b'/' {
        j -= 1;
    }
    if j > 1 {
        mkdir_all(&path[..j - 1], perm)?;
    }
    match std::fs::DirBuilder::new().mode(perm).create(path) {
        Ok(()) => Ok(()),
        Err(e) => {
            if let Ok(m) = std::fs::symlink_metadata(path) {
                if m.is_dir() {
                    return Ok(());
                }
            }
            Err(path_err("mkdir", path, &e))
        }
    }
}

/// `os.RemoveAll(path)` (result ignored by every caller here).
#[allow(dead_code)]
fn remove_all(path: &str) {
    match std::fs::symlink_metadata(path) {
        Ok(m) if m.is_dir() => {
            let _ = std::fs::remove_dir_all(path);
        }
        Ok(_) => {
            let _ = std::fs::remove_file(path);
        }
        Err(_) => {}
    }
}

/// `os.ReadDir(dir)`: entry names sorted by name; an error yields no entries.
#[allow(dead_code)]
fn read_dir_names(dir: &str) -> Vec<String> {
    let mut names: Vec<String> = match std::fs::read_dir(dir) {
        Ok(rd) => rd.filter_map(|e| e.ok()).map(|e| e.file_name().to_string_lossy().into_owned()).collect(),
        Err(_) => Vec::new(),
    };
    names.sort();
    names
}

/// Go's `unicode.IsPrint`, approximated for non-ASCII (control and format characters are
/// not printable).
#[allow(dead_code)]
fn go_is_print(c: char) -> bool {
    let u = c as u32;
    if u < 0x80 {
        return (0x20..0x7f).contains(&u);
    }
    if c.is_control() || (c.is_whitespace() && u != 0x20) {
        return false;
    }
    !matches!(u, 0xAD | 0x600..=0x605 | 0x61C | 0x6DD | 0x70F | 0x180E | 0x200B..=0x200F | 0x2028..=0x202E
        | 0x2060..=0x206F | 0xD800..=0xDFFF | 0xE000..=0xF8FF | 0xFEFF | 0xFFF9..=0xFFFB | 0xFFFE | 0xFFFF)
}

/// `strconv.Quote` (Go's `%q` of a string), over raw bytes so invalid UTF-8 becomes `\xNN`.
#[allow(dead_code)]
fn go_quote(b: &[u8]) -> String {
    let mut out = String::from("\"");
    let mut rest = b;
    while !rest.is_empty() {
        let (c, n) = match std::str::from_utf8(rest) {
            Ok(s) => {
                let c = s.chars().next().unwrap();
                (Some(c), c.len_utf8())
            }
            Err(e) if e.valid_up_to() > 0 => {
                let s = std::str::from_utf8(&rest[..e.valid_up_to()]).unwrap();
                let c = s.chars().next().unwrap();
                (Some(c), c.len_utf8())
            }
            Err(_) => (None, 1),
        };
        match c {
            None => out.push_str(&format!("\\x{:02x}", rest[0])),
            Some(c) => match c {
                '"' => out.push_str("\\\""),
                '\\' => out.push_str("\\\\"),
                '\u{7}' => out.push_str("\\a"),
                '\u{8}' => out.push_str("\\b"),
                '\u{c}' => out.push_str("\\f"),
                '\n' => out.push_str("\\n"),
                '\r' => out.push_str("\\r"),
                '\t' => out.push_str("\\t"),
                '\u{b}' => out.push_str("\\v"),
                c if go_is_print(c) => out.push(c),
                c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
                c if (c as u32) < 0x10000 => out.push_str(&format!("\\u{:04x}", c as u32)),
                c => out.push_str(&format!("\\U{:08x}", c as u32)),
            },
        }
        rest = &rest[n..];
    }
    out.push('"');
    out
}

/// Go's `unicode.IsSpace`.
#[allow(dead_code)]
fn go_is_space(c: char) -> bool {
    matches!(c, '\t' | '\n' | '\u{b}' | '\u{c}' | '\r' | ' ' | '\u{85}' | '\u{a0}') || ((c as u32) > 0xff && c.is_whitespace())
}

/// `strings.TrimSpace` over raw bytes.
#[allow(dead_code)]
fn trim_space(b: &[u8]) -> &[u8] {
    match std::str::from_utf8(b) {
        Ok(s) => s.trim_matches(go_is_space).as_bytes(),
        Err(_) => {
            let is_sp = |x: &u8| matches!(*x, b'\t' | b'\n' | 0x0b | 0x0c | b'\r' | b' ');
            let mut s = 0;
            let mut e = b.len();
            while s < e && is_sp(&b[s]) {
                s += 1;
            }
            while e > s && is_sp(&b[e - 1]) {
                e -= 1;
            }
            &b[s..e]
        }
    }
}

/// `os.CreateTemp(dir, pattern)`: O_RDWR|O_CREATE|O_EXCL, mode 0600, random part in place of
/// the last "*", retried while the name exists.
#[allow(dead_code)]
fn create_temp(dir: &str, pattern: &str) -> Result<(std::fs::File, String), String> {
    use std::os::unix::fs::OpenOptionsExt;
    let dir = if dir.is_empty() { std::env::temp_dir().to_string_lossy().into_owned() } else { dir.to_string() };
    let (prefix, suffix) = match pattern.rfind('*') {
        Some(i) => (&pattern[..i], &pattern[i + 1..]),
        None => (pattern, ""),
    };
    let jp = |name: String| if dir.ends_with('/') { format!("{}{}", dir, name) } else { format!("{}/{}", dir, name) };
    let mut seed = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_nanos() as u64).unwrap_or(1)
        ^ ((std::process::id() as u64) << 32);
    let mut tries = 0;
    loop {
        seed = seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
        let r = (seed >> 32) as u32;
        let name = jp(format!("{}{}{}", prefix, r, suffix));
        match std::fs::OpenOptions::new().read(true).write(true).create_new(true).mode(0o600).open(&name) {
            Ok(f) => return Ok((f, name)),
            Err(e) => {
                tries += 1;
                if e.kind() == std::io::ErrorKind::AlreadyExists && tries < 10000 {
                    continue;
                }
                return Err(path_err("createtemp", &jp(format!("{}*{}", prefix, suffix)), &e));
            }
        }
    }
}
