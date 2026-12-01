// Translation of V01_du (adapted from nyaosorg/nyagos internal/commands/du.go).
// RescFlow: resource `fd` is category C (REVIEW): a path leaves the file open. Go's behaviour
// is kept as is.

use rescflow_rt::{go, Defer};
use std::cell::Cell;
use std::fs::File;

/// Go `error` values this program distinguishes: `context.Canceled` and everything else.
#[derive(Clone)]
enum GoErr {
    Canceled,
    Other(String),
}

impl GoErr {
    fn msg(&self) -> String {
        match self {
            GoErr::Canceled => "context canceled".to_string(),
            GoErr::Other(s) => s.clone(),
        }
    }
    fn is_canceled(e: &Option<GoErr>) -> bool {
        matches!(e, Some(GoErr::Canceled))
    }
}

/// `context.WithCancel(context.Background())`
struct Ctx {
    cancelled: Cell<bool>,
}

impl Ctx {
    fn err(&self) -> Option<GoErr> {
        if self.cancelled.get() {
            Some(GoErr::Canceled)
        } else {
            None
        }
    }
}

fn format_by_humanize(size: i64) -> String {
    if size >= 1024 * 1024 {
        return format!("{}M", size / (1024 * 1024));
    }
    if size >= 1024 {
        return format!("{}K", size / 1024);
    }
    format!("{}B", size)
}

fn print_du_1_line(name: &str, size: i64) {
    println!("{:>7} {}", format_by_humanize(size), name);
}

/// `closeFile(fd)`: takes ownership, so the file cannot be used after it is closed.
fn close_file(fd: File, name: &str) -> Option<GoErr> {
    let r = rescflow_rt::close(fd);
    println!("close {} {}", name, r.is_ok());
    r.err().map(|e| GoErr::Other(path_err("close", name, &e)))
}

type Output<'a> = &'a dyn Fn(&str, i64) -> Option<GoErr>;

/// `_du` returns the sum (bytes) of path.
fn du(path: &str, output: Output, blocksize: i64) -> (i64, Option<GoErr>) {
    let opened = File::open(path);
    println!("open {} {}", path, opened.is_ok());
    let fd = match opened {
        Ok(f) => f,
        Err(e) => return (0, Some(GoErr::Other(path_err("open", path, &e)))),
    };
    let stat = match fd.metadata() {
        Ok(m) => m,
        Err(e) => {
            // REVIEW: a path leaves the file open (may still be open when V01_du._du returns at line 45 (state Open)); is that intended?
            // Go returns here without closing `fd`; the descriptor stays open (until the
            // process exits), which `forget` reproduces.
            std::mem::forget(fd);
            return (0, Some(GoErr::Other(path_err("stat", path, &e))));
        }
    };
    if !stat.is_dir() {
        close_file(fd, path);
        return (((stat.len() as i64 + blocksize - 1) / blocksize) * blocksize, None);
    }
    // fd.Readdir(-1). std has no way to list a directory through an already open `File`
    // without raw descriptor calls, so the entries are read by path (an extra opendir of the same path
    // while `fd` is open; `fd` itself is opened and closed exactly where Go does).
    let entries = match std::fs::read_dir(path) {
        Ok(rd) => rd,
        Err(e) => {
            close_file(fd, path);
            return (0, Some(GoErr::Other(path_err("readdirent", path, &e))));
        }
    };
    let mut diskuse: i64 = 0;
    let mut dirs: Vec<String> = Vec::new();
    for ent in entries.flatten() {
        let md = match ent.metadata() {
            Ok(m) => m,
            Err(_) => continue,
        };
        if md.is_dir() {
            dirs.push(ent.file_name().to_string_lossy().into_owned());
        } else {
            diskuse += ((md.len() as i64 + blocksize - 1) / blocksize) * blocksize;
        }
    }
    if let Some(err) = close_file(fd, path) {
        return (diskuse, Some(err));
    }
    for dir1 in &dirs {
        let fullpath = join(&[path, dir1]);
        let (diskuse1, mut err) = du(&fullpath, output, blocksize);
        if GoErr::is_canceled(&err) {
            return (diskuse, err);
        }
        if err.is_none() {
            err = output(&fullpath, diskuse1);
            if err.is_none() {
                diskuse += diskuse1;
                continue;
            } else if GoErr::is_canceled(&err) {
                return (diskuse1, err);
            }
        }
        println!("{}: {}", fullpath, err.map(|e| e.msg()).unwrap_or_default());
    }
    (diskuse, None)
}

/// `cmdDiskUsed`: one `_du` per argument, printing a line per result.
fn cmd_disk_used(ctx: &Ctx, args: &[String]) -> (i32, Option<GoErr>) {
    let printing = |name: &str, size: i64| -> Option<GoErr> {
        print_du_1_line(name, size);
        ctx.err()
    };
    let quiet = |_: &str, _: i64| -> Option<GoErr> { ctx.err() };
    let mut output: Output = &printing;
    let mut count = 0;
    for arg1 in args {
        if arg1 == "-s" {
            output = &quiet;
            continue;
        }
        let (size, err) = du(arg1, output, 4096);
        count += 1;
        if let Some(e) = err {
            println!("{}: {}", arg1, e.msg());
            if matches!(e, GoErr::Canceled) {
                return (0, Some(e));
            }
            continue;
        }
        print_du_1_line(arg1, size);
    }
    let _ = count;
    (0, None)
}

fn make_tree(root: &str) {
    let _ = mkdir_all(&join(&[root, "sub"]), 0o755);
    let _ = write_file(&join(&[root, "a.txt"]), b"0123456789", 0o644);
    let _ = write_file(&join(&[root, "b.txt"]), "x".repeat(5000).as_bytes(), 0o644);
    let _ = write_file(&join(&[root, "sub", "c.txt"]), b"c", 0o644);
}

fn real_main() {
    let argv = go::args();
    if argv.len() < 2 {
        go::panic("pass input file path".to_string());
    }
    let path = argv[1].clone();
    let mode = if argv.len() > 2 { argv[2].clone() } else { String::new() };
    let ctx = Ctx { cancelled: Cell::new(false) };
    let _cancel = Defer::new(|| ctx.cancelled.set(true));
    let mut args = vec![path.clone()];
    let mut remove_root: Option<String> = None;
    match mode.as_str() {
        "missing" => args = vec![format!("{}.missing", path)],
        "dir" | "summary" | "cancel" => {
            let root = format!("{}.du", path);
            make_tree(&root);
            remove_root = Some(root.clone());
            args = vec![root.clone()];
            if mode == "summary" {
                args = vec!["-s".to_string(), root.clone()];
            }
            if mode == "cancel" {
                ctx.cancelled.set(true);
            }
        }
        _ => {}
    }
    // defer os.RemoveAll(root): registered after `defer cancel()`, so it runs first.
    let _remove = remove_root.map(|r| Defer::new(move || remove_all(&r)));
    let (code, err) = cmd_disk_used(&ctx, &args);
    println!("code {} err {}", code, err.is_some());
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
