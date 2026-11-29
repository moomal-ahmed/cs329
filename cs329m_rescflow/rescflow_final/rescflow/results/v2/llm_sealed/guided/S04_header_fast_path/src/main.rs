// Translation of testdata/sealed_v2/S04_header_fast_path/main.go
//
// f: category C (REVIEW). Go leaves the file open on the Stat-error return and on the header
// fast path; the translation keeps that (the descriptor is deliberately leaked with
// mem::forget, because dropping a Rust File would close it, which Go does not do).

use rescflow_rt::{close, go_panic};
use std::ffi::OsString;
use std::fs::File;
use std::io;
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

// scenario inspects the input, with a fast path for header-only checks.
fn scenario() -> io::Result<()> {
    let f = File::open(path());
    if !record_open("A", f.is_ok()) {
        return Err(f.unwrap_err());
    }
    let f = f.unwrap();
    let st = match f.metadata() {
        Ok(st) => st,
        Err(e) => {
            // REVIEW: Go returns here (line 18) with the file still open; is that intended?
            // Kept as Go behaves: the descriptor is not closed.
            std::mem::forget(f);
            return Err(e);
        }
    };
    if mode() == "header" && st.len() > 0 {
        use_file("A", &f);
        // REVIEW: Go's header fast path (line 22) returns without closing the file; is that
        // intended? Kept as Go behaves: the descriptor is not closed.
        std::mem::forget(f);
        return Ok(());
    }
    use_file("A", &f);
    close_file("A", f)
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

fn use_file(id: &str, f: &File) {
    println!("use {} {}", id, f.metadata().is_ok());
}
