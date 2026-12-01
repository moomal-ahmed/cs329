// Translation of testdata/sealed_v2/S01_copy_to_temp_sync/main.go
//
// src: category A, OWNED_GUARD   (defer closeFile("A", src), value fixed at registration)
// dst: category A, RESULT_SLOT_GUARD (deferred closure reads dst and the named result err at exit;
//      the close error flows into err when err is still nil)

use rescflow_rt::{close, go_panic, Defer, DeferClose};
use std::cell::RefCell;
use std::ffi::OsString;
use std::fs::{File, OpenOptions};
use std::io::{self, Read, Write};
use std::path::PathBuf;
use std::sync::OnceLock;

static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

fn path() -> &'static OsString {
    PATH.get().unwrap()
}

/// os.CreateTemp("", pattern): O_RDWR|O_CREATE|O_EXCL, 0600, in os.TempDir(); retries on EEXIST.
fn create_temp(prefix: &str) -> io::Result<(File, PathBuf)> {
    use std::collections::hash_map::RandomState;
    use std::hash::{BuildHasher, Hasher};
    use std::os::unix::fs::OpenOptionsExt;
    let dir = match std::env::var_os("TMPDIR") {
        Some(d) if !d.is_empty() => d,
        _ => OsString::from("/tmp"),
    };
    let mut try_ = 0;
    loop {
        let mut h = RandomState::new().build_hasher();
        h.write_u32(try_);
        let r = h.finish() as u32;
        let mut name = dir.clone();
        if !name.to_string_lossy().ends_with('/') {
            name.push("/");
        }
        name.push(format!("{prefix}{r}"));
        let p = PathBuf::from(name);
        match OpenOptions::new().read(true).write(true).create_new(true).mode(0o600).open(&p) {
            Ok(f) => return Ok((f, p)),
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists && try_ < 10000 => {
                try_ += 1;
                continue;
            }
            Err(e) => return Err(e),
        }
    }
}

/// io.Copy(dst, src) with Go's 32 KiB buffer; returns the byte count and the first error.
fn copy(dst: &File, src: &File) -> (u64, Option<io::Error>) {
    let mut buf = vec![0u8; 32 * 1024];
    let mut n: u64 = 0;
    let (mut s, mut d) = (src, dst);
    loop {
        let r = match s.read(&mut buf) {
            Ok(0) => return (n, None),
            Ok(r) => r,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return (n, Some(e)),
        };
        if let Err(e) = d.write_all(&buf[..r]) {
            return (n, Some(e));
        }
        n += r as u64;
    }
}

// scenario copies the input into a scratch file and makes the copy durable.
fn scenario() -> io::Result<()> {
    let src = File::open(path());
    if !record_open("A", src.is_ok()) {
        return Err(src.unwrap_err());
    }
    // RF:defer D1 A -- OWNED_GUARD
    let src = DeferClose::with(src.unwrap(), |f| {
        let _ = close_file("A", f);
    });
    let dst = create_temp("rf-sealed-");
    if !record_open("B", dst.is_ok()) {
        return Err(dst.unwrap_err());
    }
    let (dst, dst_name) = dst.unwrap();
    // defer os.Remove(dst.Name())
    let _remove = Defer::new(move || {
        let _ = std::fs::remove_file(&dst_name);
    });
    // RF:defer D2 B -- RESULT_SLOT_GUARD: the named result `err` and `dst` are cells read at exit.
    let err: RefCell<Option<io::Error>> = RefCell::new(None);
    let dst = RefCell::new(Some(dst));
    {
        let _d2 = Defer::new(|| {
            if let Some(f) = dst.borrow_mut().take() {
                let cerr = close_file("B", f);
                let mut e = err.borrow_mut();
                if e.is_none() {
                    *e = cerr.err();
                }
            }
        });
        let body = || -> io::Result<()> {
            let d = dst.borrow();
            let d = d.as_ref().unwrap();
            let (n, cerr) = copy(d, &src);
            println!("copied {} {}", n, cerr.is_none());
            if let Some(e) = cerr {
                return Err(e);
            }
            use_file("B", d);
            d.sync_all()
        };
        *err.borrow_mut() = body().err();
    }
    match err.into_inner() {
        None => Ok(()),
        Some(e) => Err(e),
    }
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
