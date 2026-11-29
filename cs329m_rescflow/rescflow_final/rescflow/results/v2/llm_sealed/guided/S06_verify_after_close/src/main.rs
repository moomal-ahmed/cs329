// Translation of testdata/sealed_v2/S06_verify_after_close/main.go
//
// f: category C (REVIEW, use after close). Kept as Go behaves with rescflow_rt::OsFile: in
// verify mode the Stat after Close fails ("file already closed") instead of being rejected at
// compile time.

use rescflow_rt::{go_panic, OsFile};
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

// scenario processes the input and optionally re-checks it afterwards.
fn scenario() -> io::Result<()> {
    let f = File::open(path());
    if !record_open("A", f.is_ok()) {
        return Err(f.unwrap_err());
    }
    let f = OsFile::new(f.unwrap());
    use_file("A", &f);
    close_file("A", &f)?;
    if mode() == "verify" {
        // REVIEW: the file is used after it was closed (Go line 21); which side should own
        // the file? Kept as Go behaves: the use fails at run time.
        use_file("A", &f);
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
