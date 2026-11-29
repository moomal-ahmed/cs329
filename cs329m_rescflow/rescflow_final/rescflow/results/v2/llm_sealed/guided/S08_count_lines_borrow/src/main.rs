// Translation of testdata/sealed_v2/S08_count_lines_borrow/main.go
//
// f: category A, OWNED_GUARD. countLines borrows the file (&File); the guard in scenario owns it.

use rescflow_rt::{close, go_panic, DeferClose};
use std::ffi::OsString;
use std::fs::File;
use std::io::{self, Read};
use std::sync::OnceLock;

static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

fn path() -> &'static OsString {
    PATH.get().unwrap()
}

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

/// bufio.Scanner with ScanLines over a borrowed file: counts tokens; a line longer than the
/// default 64 KiB token limit yields bufio.ErrTooLong, a read error is reported as Err.
fn scan_lines(mut r: &File) -> (i64, Option<io::Error>) {
    const MAX: usize = 64 * 1024;
    let mut n = 0i64;
    let mut cur = 0usize; // bytes of the current (unterminated) line
    let mut buf = [0u8; 4096];
    loop {
        let k = match r.read(&mut buf) {
            Ok(0) => break,
            Ok(k) => k,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return (n, Some(e)),
        };
        for &b in &buf[..k] {
            if b == b'\n' {
                n += 1;
                cur = 0;
            } else {
                cur += 1;
                if cur >= MAX {
                    return (n, Some(io::Error::other("bufio.Scanner: token too long")));
                }
            }
        }
    }
    if cur > 0 {
        n += 1;
    }
    (n, None)
}

// countLines borrows the file to scan it.
fn count_lines(id: &str, f: &File) -> io::Result<i64> {
    let (n, err) = scan_lines(f);
    println!("use {} {}", id, err.is_none());
    match err {
        None => Ok(n),
        Some(e) => Err(e),
    }
}

fn scenario() -> io::Result<()> {
    let f = File::open(path());
    if !record_open("A", f.is_ok()) {
        return Err(f.unwrap_err());
    }
    // RF:defer D1 A -- OWNED_GUARD
    let f = DeferClose::with(f.unwrap(), |f| {
        let _ = close_file("A", f);
    });
    let n = count_lines("A", &f)?;
    println!("lines {}", n);
    Ok(())
}

fn main() {
    let args: Vec<OsString> = std::env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    let mut p = args[1].clone();
    let mode = if args.len() > 2 { args[2].to_string_lossy().into_owned() } else { String::new() };
    if mode == "missing" {
        p.push(".missing");
    }
    PATH.set(p).unwrap();
    MODE.set(mode).unwrap();
    let err = scenario();
    println!("result-error {}", err.is_err());
    println!("returned");
}

fn record_open(id: &str, ok: bool) -> bool {
    println!("acquire {} {}", id, ok);
    ok
}

fn close_file(id: &str, f: File) -> io::Result<()> {
    let r = close(f);
    println!("close {} {}", id, r.is_ok());
    r
}
