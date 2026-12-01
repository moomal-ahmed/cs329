// Translation of testdata/sealed_v2/S02_open_validate_helper/main.go
//
// f: category A, OWNERSHIP_RETURN + OWNED_GUARD. openNonEmpty returns the owned File to its
// caller (or closes it itself on the validation-failure path); scenario guards it with the
// deferred closeFile("A", f).

use rescflow_rt::{close, go_panic, DeferClose};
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

// openNonEmpty hands back an open file only if it passes validation.
fn open_non_empty(p: &OsString) -> io::Result<File> {
    let f = File::open(p);
    if !record_open("A", f.is_ok()) {
        return Err(f.unwrap_err());
    }
    let f = f.unwrap();
    let mut err: Option<io::Error> = None;
    match f.metadata() {
        Ok(st) => {
            if st.len() == 0 {
                err = Some(io::Error::other("empty input"));
            }
        }
        Err(e) => err = Some(e),
    }
    if err.is_none() && mode() == "reject" {
        err = Some(io::Error::other("rejected by policy"));
    }
    if let Some(e) = err {
        let _ = close_file("A", f);
        return Err(e);
    }
    Ok(f) // ownership transfer to the caller
}

fn scenario() -> io::Result<()> {
    let f = open_non_empty(path())?;
    // RF:defer D1 A -- OWNED_GUARD
    let f = DeferClose::with(f, |f| {
        let _ = close_file("A", f);
    });
    use_file("A", &f);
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

fn use_file(id: &str, f: &File) {
    println!("use {} {}", id, f.metadata().is_ok());
}
