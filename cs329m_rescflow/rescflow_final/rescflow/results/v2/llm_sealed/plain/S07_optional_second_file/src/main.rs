//! Rust translation of testdata/sealed_v2/S07_optional_second_file/main.go.

use std::env;
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::fs::{File, Metadata};
use std::io;
use std::os::raw::c_int;
use std::os::unix::io::IntoRawFd;
use std::process;

/// Mirrors Go's `panic("...")` in main: the message on stderr and exit status 2.
fn go_panic(msg: &str) -> ! {
    eprintln!("panic: {msg}\n\ngoroutine 1 [running]:\nmain.main()");
    process::exit(2);
}

/// Errors with the distinctions Go's `*os.File` makes.
#[derive(Debug)]
#[allow(dead_code)]
enum FileError {
    /// An OS-level failure (open, close, stat, read, ...).
    Io(io::Error),
    /// `os.ErrClosed`: the file was already closed, no system call was made.
    Closed,
    /// A validation error produced by the program itself.
    Invalid(&'static str),
}

impl From<io::Error> for FileError {
    fn from(e: io::Error) -> Self {
        FileError::Io(e)
    }
}

impl fmt::Display for FileError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            FileError::Io(e) => write!(f, "{e}"),
            FileError::Closed => write!(f, "file already closed"),
            FileError::Invalid(s) => write!(f, "{s}"),
        }
    }
}

extern "C" {
    fn close(fd: c_int) -> c_int;
}

/// An open file with Go's `*os.File` semantics:
/// * `close` issues exactly one close(2) and reports its result (std's `Drop` would
///   silently discard a failing close);
/// * after `close` (successful or not) the handle stays usable as a value and every
///   further operation fails with `Closed` without reaching the OS;
/// * dropping a handle that was never closed does NOT close the descriptor, exactly like
///   a Go `*os.File` that is simply forgotten (Go only closes it from a GC finalizer).
struct GoFile {
    file: Option<File>,
}

#[allow(dead_code)]
impl GoFile {
    fn open(path: &OsStr) -> Result<GoFile, FileError> {
        Ok(GoFile { file: Some(File::open(path)?) })
    }

    fn stat(&self) -> Result<Metadata, FileError> {
        match &self.file {
            Some(f) => Ok(f.metadata()?),
            None => Err(FileError::Closed),
        }
    }

    fn close(&mut self) -> Result<(), FileError> {
        let fd = self.file.take().ok_or(FileError::Closed)?.into_raw_fd();
        // SAFETY: `fd` was just released by an owned `File`, so nobody else owns it and it
        // is closed exactly once, here.
        if unsafe { close(fd) } == 0 {
            Ok(())
        } else {
            Err(FileError::Io(io::Error::last_os_error()))
        }
    }
}

impl Drop for GoFile {
    fn drop(&mut self) {
        // REVIEW: deliberately leaks a never-closed descriptor to match Go, where a file
        // that is not closed explicitly stays open until the process exits.
        if let Some(f) = self.file.take() {
            let _ = f.into_raw_fd();
        }
    }
}

fn record_open(id: &str, res: &Result<GoFile, FileError>) -> bool {
    println!("acquire {} {}", id, res.is_ok());
    res.is_ok()
}

fn close_file(id: &str, f: &mut GoFile) -> Result<(), FileError> {
    let res = f.close();
    println!("close {} {}", id, res.is_ok());
    res
}

#[allow(dead_code)]
fn use_file(id: &str, f: &GoFile) {
    println!("use {} {}", id, f.stat().is_ok());
}

/// Command-line configuration shared by the scenario (Go's package-level `path`, `mode`).
struct Config {
    path: OsString,
    #[allow(dead_code)]
    mode: OsString,
}

fn main() {
    let args: Vec<OsString> = env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    let mut path = args[1].clone();
    let mode = args.get(2).cloned().unwrap_or_default();
    if mode == "missing" {
        path.push(".missing");
    }
    let cfg = Config { path, mode };
    let res = scenario(&cfg);
    println!("result-error {}", res.is_err());
    println!("returned");
}

/// Always reads the primary file and, in pair mode, a companion file.
fn scenario(cfg: &Config) -> Result<(), FileError> {
    let res = GoFile::open(&cfg.path);
    if !record_open("A", &res) {
        return res.map(|_| ());
    }
    let mut a = res?;
    let ret = with_primary(cfg, &a);
    let _ = close_file("A", &mut a); // deferred close of A
    ret
}

fn with_primary(cfg: &Config, a: &GoFile) -> Result<(), FileError> {
    if cfg.mode == "pair" {
        let res = GoFile::open(&cfg.path);
        if !record_open("B", &res) {
            return res.map(|_| ());
        }
        let mut b = res?;
        use_file("B", &b);
        use_file("A", a);
        let _ = close_file("B", &mut b); // deferred close of B runs first (LIFO)
        return Ok(());
    }
    use_file("A", a);
    Ok(())
}
