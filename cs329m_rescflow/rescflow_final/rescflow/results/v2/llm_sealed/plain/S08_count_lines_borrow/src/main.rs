//! Rust translation of testdata/sealed_v2/S08_count_lines_borrow/main.go.

use std::env;
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::fs::{File, Metadata};
use std::io::Read;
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

/// Go's `bufio.MaxScanTokenSize`.
const MAX_TOKEN: usize = 64 * 1024;

/// Borrows the file to count its lines with `bufio.Scanner` semantics (including
/// `bufio.ErrTooLong` for lines that do not fit the 64 KiB buffer).
fn count_lines(id: &str, f: &GoFile) -> Result<usize, FileError> {
    let res = scan_lines(f);
    println!("use {} {}", id, res.is_ok());
    res
}

fn scan_lines(f: &GoFile) -> Result<usize, FileError> {
    let mut r = f.file.as_ref().ok_or(FileError::Closed)?;
    let mut buf = [0u8; 4096];
    let mut n = 0;
    let mut cur = 0usize; // bytes of the current, unterminated line
    loop {
        let k = match r.read(&mut buf) {
            Ok(0) => break,
            Ok(k) => k,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return Err(e.into()),
        };
        for &b in &buf[..k] {
            if b == b'\n' {
                if cur + 1 > MAX_TOKEN {
                    return Err(FileError::Invalid("bufio.Scanner: token too long"));
                }
                n += 1;
                cur = 0;
            } else {
                cur += 1;
                if cur >= MAX_TOKEN {
                    // The buffer is full without a newline: Scanner reports ErrTooLong.
                    return Err(FileError::Invalid("bufio.Scanner: token too long"));
                }
            }
        }
    }
    if cur > 0 {
        n += 1;
    }
    Ok(n)
}

fn scenario(cfg: &Config) -> Result<(), FileError> {
    let res = GoFile::open(&cfg.path);
    if !record_open("A", &res) {
        return res.map(|_| ());
    }
    let mut f = res?;
    let ret = count_lines("A", &f).map(|n| println!("lines {n}"));
    let _ = close_file("A", &mut f); // deferred close
    ret
}
