// Translation of testdata/sealed_v2/S05_strict_close/main.go
//
// f: category C (REVIEW, double close). Kept as Go behaves with rescflow_rt::OsFile: in strict
// mode the explicit close runs first and its result is returned, then the deferred close finds
// the file already closed and fails ("file already closed"), without a second close(2).

use rescflow_rt::{go_panic, Defer, OsFile};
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

// scenario keeps a safety-net deferred close, and in strict mode also
// closes explicitly so that the close error is reported.
fn scenario() -> io::Result<()> {
    let f = File::open(path());
    if !record_open("A", f.is_ok()) {
        return Err(f.unwrap_err());
    }
    let f = OsFile::new(f.unwrap());
    // RF:defer D1 A
    // REVIEW: in strict mode the file is closed twice (explicitly, then by this deferred
    // close); which one is the real end? Kept as Go behaves: the second close reports
    // "file already closed".
    let _d1 = Defer::new(|| {
        let _ = close_file("A", &f);
    });
    use_file("A", &f);
    if mode() == "strict" {
        return close_file("A", &f);
    }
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

fn close_file(id: &str, f: &OsFile) -> io::Result<()> {
    let r = f.close();
    println!("close {} {}", id, r.is_ok());
    r
}

fn use_file(id: &str, f: &OsFile) {
    println!("use {} {}", id, f.stat().is_ok());
}
