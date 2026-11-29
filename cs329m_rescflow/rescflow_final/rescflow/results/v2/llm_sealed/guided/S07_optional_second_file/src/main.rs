// Translation of testdata/sealed_v2/S07_optional_second_file/main.go
//
// a: category A, OWNED_GUARD.  b: category A, OWNED_GUARD. Go's `defer closeFile("B", b)` sits
// inside the `if`, but runs at function exit, so b's guard slot is declared at function scope
// (after a's, so that B is closed first, as Go's LIFO order requires).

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

type Guard = DeferClose<Box<dyn FnOnce(File)>>;

fn guard(id: &'static str, f: File) -> Guard {
    DeferClose::with(f, Box::new(move |f| {
        let _ = close_file(id, f);
    }))
}

// scenario always reads the primary file and, in pair mode, a companion file.
fn scenario() -> io::Result<()> {
    let a = File::open(path());
    if !record_open("A", a.is_ok()) {
        return Err(a.unwrap_err());
    }
    let a = guard("A", a.unwrap()); // RF:defer D1 A
    let _b_guard: Option<Guard>;
    if mode() == "pair" {
        let b = File::open(path());
        if !record_open("B", b.is_ok()) {
            return Err(b.unwrap_err());
        }
        let b = guard("B", b.unwrap()); // RF:defer D2 B
        use_file("B", &b);
        _b_guard = Some(b);
    } else {
        _b_guard = None;
    }
    use_file("A", &a);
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
