// Translation of testdata/sealed_v2/S03_retry_open_loop/main.go
//
// f: category C (REVIEW). Go's behaviour is kept: up to three open attempts, the deferred
// closeFile("A", f) is registered only after a successful open.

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

// scenario retries a flaky open a bounded number of times.
fn scenario() -> io::Result<()> {
    let mut f: Option<File> = None;
    let mut err: Option<io::Error> = None;
    for _attempt in 0..3 {
        // Each reassignment replaces a nil file (we break on the first success), so no
        // descriptor is dropped here.
        match File::open(path()) {
            Ok(x) => {
                f = Some(x);
                err = None;
            }
            Err(e) => {
                f = None;
                err = Some(e);
            }
        }
        if record_open("A", err.is_none()) {
            break;
        }
    }
    if let Some(e) = err {
        // REVIEW: RescFlow reports that this return (Go line 21) may leave the file open. On
        // this path every open attempt failed, so `f` is nil and nothing is open; is that the
        // intended reading, or should a file from an earlier attempt be closed here?
        debug_assert!(f.is_none());
        return Err(e);
    }
    // RF:defer D1 A
    let f = DeferClose::with(f.unwrap(), |f| {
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
