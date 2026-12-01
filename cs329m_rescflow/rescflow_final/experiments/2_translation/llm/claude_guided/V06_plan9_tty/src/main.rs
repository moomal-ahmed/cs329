// Translation of V06_plan9_tty (adapted from gdamore/tcell tty/tty_plan9.go).
// The Plan 9 device files are replaced by ordinary files next to the input path.
// RescFlow: `cons`, `consctl`, `wctl` are category A, plan OWNERSHIP_RETURN: the opened files
// move into the returned `P9Tty`, which owns them until its `close` consumes them.

use rescflow_rt::{go, Defer};
use std::fs::{File, OpenOptions};
use std::io::Write;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::OnceLock;

/// devDir stands in for /dev.
static DEV_DIR: OnceLock<String> = OnceLock::new();

fn dev(name: &str) -> String {
    join(&[DEV_DIR.get().map(|s| s.as_str()).unwrap_or(""), name])
}

struct P9Tty {
    cons: Option<File>,    // /dev/cons (read+write)
    consctl: Option<File>, // /dev/consctl (write "rawon"/"rawoff")
    wctl: Option<File>,    // /dev/wctl (resize notifications)

    closed: AtomicBool,
    #[allow(dead_code)]
    started: bool,

    stop_ch_closed: bool, // stopCh: make(chan struct{}); closed by Close
}

fn new_plan9_tty() -> Result<P9Tty, String> {
    let cons = OpenOptions::new().read(true).write(true).open(dev("cons"));
    println!("open cons {}", cons.is_ok());
    let cons = match cons {
        Ok(f) => f,
        Err(e) => return Err(format!("open /dev/cons: {}", path_err("open", &dev("cons"), &e))),
    };
    let consctl = OpenOptions::new().write(true).open(dev("consctl"));
    println!("open consctl {}", consctl.is_ok());
    let consctl = match consctl {
        Ok(f) => f,
        Err(e) => {
            let cerr = rescflow_rt::close(cons);
            println!("close cons {}", cerr.is_ok());
            return Err(format!("open /dev/consctl: {}", path_err("open", &dev("consctl"), &e)));
        }
    };
    // /dev/wctl may not exist (console without rio); best-effort.
    let wctl = OpenOptions::new().read(true).write(true).open(dev("wctl"));
    println!("open wctl {}", wctl.is_ok());

    // Ownership of all three files moves to the caller.
    Ok(P9Tty {
        cons: Some(cons),
        consctl: Some(consctl),
        wctl: wctl.ok(),
        closed: AtomicBool::new(false),
        started: false,
        stop_ch_closed: false,
    })
}

impl P9Tty {
    fn close(&mut self) -> Option<String> {
        if self.closed.swap(true, Ordering::SeqCst) {
            return None;
        }

        if !self.stop_ch_closed {
            self.stop_ch_closed = true;
        }
        if let Some(mut c) = self.consctl.as_ref() {
            let _ = c.write_all(b"rawoff");
        }

        let err = self.cons.take().map(rescflow_rt::close);
        println!("close cons {}", matches!(err, Some(Ok(()))));
        let err = self.consctl.take().map(rescflow_rt::close);
        println!("close consctl {}", matches!(err, Some(Ok(()))));
        if let Some(w) = self.wctl.take() {
            let err = rescflow_rt::close(w);
            println!("close wctl {}", err.is_ok());
        }

        // t.wg.Wait(): no goroutines were started.
        None
    }
}

fn real_main() {
    let argv = go::args();
    if argv.len() < 2 {
        go::panic("pass input file path".to_string());
    }
    let path = argv[1].clone();
    let mode = if argv.len() > 2 { argv[2].clone() } else { String::new() };
    let dev_dir = format!("{}.dev", path);
    let _ = DEV_DIR.set(dev_dir.clone());
    let _ = mkdir_all(&dev_dir, 0o755);
    let _remove = Defer::new(move || remove_all(&dev_dir));
    let _ = write_file(&dev("cons"), b"", 0o644);
    if mode != "noconsctl" {
        let _ = write_file(&dev("consctl"), b"", 0o644);
    }
    if mode != "nowctl" && mode != "noconsctl" {
        let _ = write_file(&dev("wctl"), b"", 0o644);
    }
    if mode == "nocons" {
        let _ = go::remove(&dev("cons"));
    }

    let t = new_plan9_tty();
    println!("tty err {}", t.is_err());
    let mut t = match t {
        Ok(t) => t,
        Err(e) => {
            println!("{}", !e.is_empty());
            println!("returned");
            return;
        }
    };
    println!("has wctl {}", t.wctl.is_some());
    let werr = match t.cons.as_ref() {
        Some(mut c) => c.write_all(b"hello").is_ok(),
        None => false,
    };
    println!("write cons {}", werr);
    println!("close1 {}", t.close().is_none());
    println!("close2 {}", t.close().is_none());
    let data = std::fs::read(dev("consctl")).unwrap_or_default();
    println!("consctl {}", String::from_utf8_lossy(&data));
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
