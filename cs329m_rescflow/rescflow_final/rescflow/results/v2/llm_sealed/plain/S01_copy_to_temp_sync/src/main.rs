//! Rust translation of testdata/sealed_v2/S01_copy_to_temp_sync/main.go.

use std::collections::hash_map::RandomState;
use std::env;
use std::ffi::{OsStr, OsString};
use std::fmt;
use std::fs::{File, Metadata};
use std::fs::{self, OpenOptions};
use std::hash::{BuildHasher, Hasher};
use std::io::{Read, Write};
use std::io;
use std::os::raw::c_int;
use std::os::unix::fs::OpenOptionsExt;
use std::os::unix::io::IntoRawFd;
use std::path::PathBuf;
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

/// Go's `os.CreateTemp("", pattern)`: O_RDWR|O_CREAT|O_EXCL, mode 0600, in the temp dir,
/// with the `*` replaced by a random number; retries on name collisions.
fn create_temp(pattern: &str) -> Result<(GoFile, PathBuf), FileError> {
    let (prefix, suffix) = pattern.split_once('*').unwrap_or((pattern, ""));
    let dir = env::temp_dir();
    let mut tries = 0;
    loop {
        let rand = RandomState::new().build_hasher().finish() as u32;
        let name = dir.join(format!("{prefix}{rand}{suffix}"));
        match OpenOptions::new().read(true).write(true).create_new(true).mode(0o600).open(&name) {
            Ok(f) => return Ok((GoFile { file: Some(f) }, name)),
            Err(e) if e.kind() == io::ErrorKind::AlreadyExists && tries < 10000 => tries += 1,
            Err(e) => return Err(e.into()),
        }
    }
}

/// `io.Copy(dst, src)`: returns the number of bytes copied and the first error.
fn copy(dst: &GoFile, src: &GoFile) -> (u64, Result<(), FileError>) {
    let (Some(mut s), Some(mut d)) = (src.file.as_ref(), dst.file.as_ref()) else {
        return (0, Err(FileError::Closed));
    };
    let mut buf = vec![0u8; 32 * 1024];
    let mut n = 0u64;
    loop {
        let k = match s.read(&mut buf) {
            Ok(0) => return (n, Ok(())),
            Ok(k) => k,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return (n, Err(e.into())),
        };
        if let Err(e) = d.write_all(&buf[..k]) {
            return (n, Err(e.into()));
        }
        n += k as u64;
    }
}

/// Go's `os.Remove`: unlink, falling back to rmdir; the error is ignored by the caller.
fn remove(p: &PathBuf) {
    if fs::remove_file(p).is_err() {
        let _ = fs::remove_dir(p);
    }
}

/// Copies the input into a scratch file and makes the copy durable.
fn scenario(cfg: &Config) -> Result<(), FileError> {
    let src = GoFile::open(&cfg.path);
    if !record_open("A", &src) {
        return src.map(|_| ());
    }
    let mut src = src?;
    let res = with_src(&src);
    let _ = close_file("A", &mut src); // deferred close of A (error ignored, as in Go)
    res
}

fn with_src(src: &GoFile) -> Result<(), FileError> {
    let created = create_temp("rf-sealed-*");
    let (mut dst, name) = match created {
        Ok(v) => {
            println!("acquire B true");
            v
        }
        Err(e) => {
            println!("acquire B false");
            return Err(e);
        }
    };
    let mut res = with_dst(&dst, src);
    // Deferred (LIFO): close B, keeping its error only if nothing failed before; then remove.
    let cres = close_file("B", &mut dst);
    if res.is_ok() {
        res = cres;
    }
    remove(&name);
    res
}

fn with_dst(dst: &GoFile, src: &GoFile) -> Result<(), FileError> {
    let (n, res) = copy(dst, src);
    println!("copied {} {}", n, res.is_ok());
    res?;
    use_file("B", dst);
    match &dst.file {
        Some(f) => Ok(f.sync_all()?),
        None => Err(FileError::Closed),
    }
}
