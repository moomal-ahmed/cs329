//! `rescflow_rt`: the small runtime that RescFlow's generated Rust uses to express Go's
//! deferred resource cleanup with Rust ownership.
//!
//! Extracted from the LLM-written translations of the RescFlow benchmarks
//! (`Claude_translations/`), where each file carried its own copy of these types, and
//! generalized so that a guard runs any cleanup (the copies hard-wired the benchmarks' trace
//! printing). One type per step-3 plan:
//!
//! | Plan (step 3)          | Type                                   | Go behaviour it keeps                              |
//! |------------------------|----------------------------------------|----------------------------------------------------|
//! | `OWNED_GUARD`          | [`DeferClose`]                         | cleanup at function exit; arguments fixed at `defer`; LIFO via reverse drop order |
//! | `OPTION_GUARD`         | `Option<DeferClose>`                   | a defer registered on some paths only             |
//! | `DEFER_STACK`          | [`DeferStack`]                         | a defer inside a loop: every registration runs, last first |
//! | `CELL_CLOSURE_GUARD`   | [`Defer`] + `RefCell<Option<File>>`    | a deferred closure reads a variable when it runs  |
//! | `RESULT_SLOT_GUARD`    | [`Defer`] + [`close`]                  | the close error is observed (written to a result) |
//! | `DYN_GUARD`            | [`Defer`] over a `Box<dyn ...>`        | a deferred interface call                          |
//! | review (C) cases kept  | [`OsFile`]                             | use after close / double close fail at run time, as in Go |
//! | `+ CATCH_UNWIND`       | [`recover`]                            | guards run during a panic; `recover()` stops it   |
//!
//! Unix only: [`close`] calls `close(2)` directly, because `Drop for File` discards close errors.

use std::any::Any;
use std::cell::RefCell;
use std::fs::File;
use std::io;
use std::ops::{Deref, DerefMut};

// ------------------------------------------------------------------ closing

/// Close a file and report the result. `Drop for File` closes too, but discards the error;
/// Go's `Close` returns it. Like Go, `EINTR` counts as success (the descriptor is gone).
#[cfg(unix)]
pub fn close(f: File) -> io::Result<()> {
    use std::os::fd::IntoRawFd;
    use std::os::raw::c_int;
    extern "C" {
        #[link_name = "close"]
        fn c_close(fd: c_int) -> c_int;
    }
    let fd = f.into_raw_fd();
    // SAFETY: `into_raw_fd` transferred ownership of `fd` to us; it is closed exactly once here.
    if unsafe { c_close(fd) } == 0 {
        return Ok(());
    }
    let e = io::Error::last_os_error();
    if e.kind() == io::ErrorKind::Interrupted {
        Ok(())
    } else {
        Err(e)
    }
}

/// The error a second `Close` returns in Go (`os.ErrClosed`'s text).
pub fn err_closed() -> io::Error {
    io::Error::other("file already closed")
}

fn close_discarding(f: File) {
    // A deferred call's results are discarded in Go.
    let _ = close(f);
}

// ------------------------------------------------------------------ Defer

/// Runs a closure when dropped: Go's `defer func() { ... }()`.
///
/// Whatever the closure reads is read when it runs, not when the guard is created, so a
/// closure that reads a `RefCell` sees the value the cell holds at function exit
/// (plan `CELL_CLOSURE_GUARD`).
#[must_use = "a Defer runs when it is dropped; `let _ = Defer::new(..)` drops it at once, use `let _g = ..`"]
pub struct Defer<F: FnOnce()>(Option<F>);

impl<F: FnOnce()> Defer<F> {
    pub fn new(f: F) -> Self {
        Defer(Some(f))
    }
    /// Do not run the deferred closure.
    pub fn cancel(mut self) {
        self.0 = None;
    }
}

impl<F: FnOnce()> Drop for Defer<F> {
    fn drop(&mut self) {
        if let Some(f) = self.0.take() {
            f()
        }
    }
}

// ------------------------------------------------------------------ DeferClose

/// An owned file plus the cleanup that runs when the guard drops: Go's `defer closeFile(f)`.
///
/// The file (and anything the cleanup captures) is moved in when the guard is created, which
/// is when Go evaluates a deferred call's arguments. Guards drop in reverse declaration order,
/// which is Go's LIFO defer order. Declare the guard at function scope even when Go's `defer`
/// is inside a block: Go runs it at function exit, Rust would drop it at block exit.
#[must_use = "the cleanup runs when the guard is dropped"]
pub struct DeferClose<F: FnOnce(File) = fn(File)> {
    file: Option<File>,
    cleanup: Option<F>,
}

impl DeferClose<fn(File)> {
    /// Close with [`close`] at drop; the close error is discarded, as Go discards a deferred
    /// call's results.
    pub fn new(f: File) -> Self {
        DeferClose { file: Some(f), cleanup: Some(close_discarding) }
    }
}

impl<F: FnOnce(File)> DeferClose<F> {
    /// Run `cleanup(file)` at drop (e.g. the program's own `closeFile` helper).
    pub fn with(f: File, cleanup: F) -> Self {
        DeferClose { file: Some(f), cleanup: Some(cleanup) }
    }
    /// Cancel the deferred cleanup and take the file back, for a path where ownership moves
    /// elsewhere (plan B: transfer on one path, guard on another).
    pub fn into_inner(mut self) -> File {
        self.cleanup = None;
        self.file.take().expect("DeferClose holds its file until dropped")
    }
}

impl<F: FnOnce(File)> Deref for DeferClose<F> {
    type Target = File;
    fn deref(&self) -> &File {
        self.file.as_ref().expect("DeferClose holds its file until dropped")
    }
}

impl<F: FnOnce(File)> DerefMut for DeferClose<F> {
    fn deref_mut(&mut self) -> &mut File {
        self.file.as_mut().expect("DeferClose holds its file until dropped")
    }
}

impl<F: FnOnce(File)> Drop for DeferClose<F> {
    fn drop(&mut self) {
        if let (Some(f), Some(c)) = (self.file.take(), self.cleanup.take()) {
            c(f)
        }
    }
}

// ------------------------------------------------------------------ DeferOwn

/// Owns a value (typically `Option<File>`, Go's nil-able `*os.File`) and runs `cleanup(value)`
/// when dropped. The generator uses it for `OWNED_GUARD`: the deferred call's arguments are
/// evaluated at the `defer`, the resource moves in, and later uses read it through `Deref`.
#[must_use = "the cleanup runs when the guard is dropped"]
pub struct DeferOwn<T, F: FnOnce(T)> {
    value: Option<T>,
    cleanup: Option<F>,
}

impl<T, F: FnOnce(T)> DeferOwn<T, F> {
    pub fn new(value: T, cleanup: F) -> Self {
        DeferOwn { value: Some(value), cleanup: Some(cleanup) }
    }
    /// Cancel the cleanup and take the value back (ownership moves elsewhere).
    pub fn into_inner(mut self) -> T {
        self.cleanup = None;
        self.value.take().expect("DeferOwn holds its value until dropped")
    }
}

impl<T, F: FnOnce(T)> Deref for DeferOwn<T, F> {
    type Target = T;
    fn deref(&self) -> &T {
        self.value.as_ref().expect("DeferOwn holds its value until dropped")
    }
}

impl<T, F: FnOnce(T)> DerefMut for DeferOwn<T, F> {
    fn deref_mut(&mut self) -> &mut T {
        self.value.as_mut().expect("DeferOwn holds its value until dropped")
    }
}

impl<T, F: FnOnce(T)> Drop for DeferOwn<T, F> {
    fn drop(&mut self) {
        if let (Some(v), Some(c)) = (self.value.take(), self.cleanup.take()) {
            c(v)
        }
    }
}

// ------------------------------------------------------------------ DeferStack

/// Deferred actions registered in a loop, run last-first when the stack drops: Go's `defer`
/// inside a `for`. A plain `Vec` of guards would drop first-to-last, the reverse of Go.
#[must_use = "the deferred actions run when the stack is dropped"]
#[derive(Default)]
pub struct DeferStack<'a> {
    pending: Vec<Pending<'a>>,
}

enum Pending<'a> {
    Action(Box<dyn FnOnce() + 'a>),
    File(Option<File>, Box<dyn FnOnce(Option<File>) + 'a>),
}

impl<'a> DeferStack<'a> {
    pub fn new() -> Self {
        DeferStack { pending: Vec::new() }
    }
    /// Register any deferred action.
    pub fn defer(&mut self, f: impl FnOnce() + 'a) {
        self.pending.push(Pending::Action(Box::new(f)));
    }
    /// Register a deferred cleanup that owns a (nil-able) file; returns a slot to read the
    /// file through while it is pending (Go code may keep using it after the `defer`).
    pub fn push_file(&mut self, f: Option<File>, cleanup: impl FnOnce(Option<File>) + 'a) -> usize {
        self.pending.push(Pending::File(f, Box::new(cleanup)));
        self.pending.len() - 1
    }
    /// The file a pending `push_file` entry owns.
    pub fn file(&self, slot: usize) -> Option<&File> {
        match self.pending.get(slot) {
            Some(Pending::File(f, _)) => f.as_ref(),
            _ => None,
        }
    }
    /// Register a guard; it drops (runs its cleanup) when its turn comes.
    pub fn push<F: FnOnce(File) + 'a>(&mut self, g: DeferClose<F>) {
        self.defer(move || drop(g));
    }
    pub fn len(&self) -> usize {
        self.pending.len()
    }
    pub fn is_empty(&self) -> bool {
        self.pending.is_empty()
    }
}

impl Drop for DeferStack<'_> {
    fn drop(&mut self) {
        while let Some(p) = self.pending.pop() {
            match p {
                Pending::Action(f) => f(),
                Pending::File(file, f) => f(file),
            }
        }
    }
}

// ------------------------------------------------------------------ OsFile

/// A shared, run-time-checked handle for the cases RescFlow classifies C but keeps as Go
/// behaves (use after close, double close, returning a closed handle). A second `close`
/// returns [`err_closed`], and every use after close fails, as `*os.File` does in Go.
/// Prefer an owned `File` everywhere else: there, use after close does not compile.
pub struct OsFile {
    file: RefCell<Option<File>>,
}

impl OsFile {
    pub fn new(f: File) -> Self {
        OsFile { file: RefCell::new(Some(f)) }
    }
    pub fn close(&self) -> io::Result<()> {
        match self.file.borrow_mut().take() {
            Some(f) => close(f),
            None => Err(err_closed()),
        }
    }
    pub fn is_closed(&self) -> bool {
        self.file.borrow().is_none()
    }
    /// Use the open file; fails with [`err_closed`] after close.
    pub fn with<R>(&self, op: impl FnOnce(&File) -> io::Result<R>) -> io::Result<R> {
        match self.file.borrow().as_ref() {
            Some(f) => op(f),
            None => Err(err_closed()),
        }
    }
    pub fn stat(&self) -> io::Result<std::fs::Metadata> {
        self.with(|f| f.metadata())
    }
}

// ------------------------------------------------------------------ panics

/// Run `body`, stopping a panic the way a Go deferred `recover()` does: guards inside `body`
/// drop while the panic unwinds, then `Err(payload)` is returned. The default panic message is
/// suppressed meanwhile, because a recovered Go panic prints nothing. Requires `panic = "unwind"`.
/// The panic hook is process-global: do not call this from several threads at once.
pub fn recover<R>(body: impl FnOnce() -> R) -> Result<R, Box<dyn Any + Send>> {
    let prev = std::panic::take_hook();
    std::panic::set_hook(Box::new(|_| {}));
    let r = std::panic::catch_unwind(std::panic::AssertUnwindSafe(body));
    std::panic::set_hook(prev);
    r
}

/// Go's unrecovered `panic(msg)`: the message on stderr and exit status 2 (Rust's own `panic!`
/// exits with 101, a different observable result).
pub fn go_panic(msg: &str) -> ! {
    eprintln!("panic: {msg}");
    std::process::exit(2)
}

// ------------------------------------------------------------------ Go library shims

/// Shims for the parts of Go's standard library the generator maps directly. A Go `*os.File`
/// is `Option<File>` (nil-able); an `error` is [`go::Error`] (`None` = nil). `Close` and `Stat`
/// on a nil file fail instead of panicking, as in Go.
pub mod go {
    use std::fs::File;
    use std::io;
    use std::rc::Rc;

    /// Go `error`: `None` is nil. `Rc` because Go copies error values freely.
    pub type Error = Option<Rc<io::Error>>;

    fn invalid() -> Error {
        Some(Rc::new(io::Error::from(io::ErrorKind::InvalidInput)))
    }

    /// `os.Open(path)`
    pub fn open(path: &str) -> (Option<File>, Error) {
        match File::open(path) {
            Ok(f) => (Some(f), None),
            Err(e) => (None, Some(Rc::new(e))),
        }
    }

    /// `f.Close()`; the descriptor is closed with [`super::close`] so its error is reported.
    pub fn close(f: Option<File>) -> Error {
        match f {
            Some(f) => super::close(f).err().map(Rc::new),
            None => invalid(),
        }
    }

    /// `f.Stat()`
    pub fn stat(f: Option<&File>) -> (Option<std::fs::Metadata>, Error) {
        match f {
            Some(f) => match f.metadata() {
                Ok(m) => (Some(m), None),
                Err(e) => (None, Some(Rc::new(e))),
            },
            None => (None, invalid()),
        }
    }

    /// `os.Create(path)`: create or truncate, read-write.
    pub fn create(path: &str) -> (Option<File>, Error) {
        match std::fs::OpenOptions::new().read(true).write(true).create(true).truncate(true).open(path) {
            Ok(f) => (Some(f), None),
            Err(e) => (None, Some(Rc::new(e))),
        }
    }

    /// `os.OpenFile(path, flag, perm)`; flag carries the host's O_* values (Go and Rust agree on
    /// them for one platform; the generator passes the constant Go computed).
    pub fn open_file(path: &str, flag: i64, perm: i64) -> (Option<File>, Error) {
        #[cfg(target_os = "macos")]
        let (APPEND, CREATE, TRUNC, EXCL): (i64, i64, i64, i64) = (0x8, 0x200, 0x400, 0x800);
        #[cfg(not(target_os = "macos"))]
        let (APPEND, CREATE, TRUNC, EXCL): (i64, i64, i64, i64) = (0x400, 0x40, 0x200, 0x80);
        let acc = flag & 3;
        let mut o = std::fs::OpenOptions::new();
        o.read(acc == 0 || acc == 2).write(acc == 1 || acc == 2);
        if flag & APPEND != 0 {
            o.append(true);
        }
        if flag & CREATE != 0 {
            if flag & EXCL != 0 {
                o.create_new(true);
            } else {
                o.create(true);
            }
        }
        if flag & TRUNC != 0 {
            o.truncate(true);
        }
        #[cfg(unix)]
        {
            use std::os::unix::fs::OpenOptionsExt;
            o.mode(perm as u32);
        }
        match o.open(path) {
            Ok(f) => (Some(f), None),
            Err(e) => (None, Some(Rc::new(e))),
        }
    }

    /// `f.WriteString(s)` / `f.Write([]byte(s))`
    pub fn write_string(f: Option<&File>, s: &str) -> (i64, Error) {
        use std::io::Write;
        match f {
            Some(mut f) => match f.write_all(s.as_bytes()) {
                Ok(()) => (s.len() as i64, None),
                Err(e) => (0, Some(Rc::new(e))),
            },
            None => (0, invalid()),
        }
    }

    /// `f.Sync()`
    pub fn sync(f: Option<&File>) -> Error {
        match f {
            Some(f) => f.sync_all().err().map(Rc::new),
            None => invalid(),
        }
    }

    /// `io.Copy(dst, src)` between two files.
    pub fn copy(dst: Option<&File>, src: Option<&File>) -> (i64, Error) {
        match (dst, src) {
            (Some(mut d), Some(mut s)) => match io::copy(&mut s, &mut d) {
                Ok(n) => (n as i64, None),
                Err(e) => (0, Some(Rc::new(e))),
            },
            _ => (0, invalid()),
        }
    }

    /// `os.Remove(path)`
    pub fn remove(path: &str) -> Error {
        let r = match std::fs::symlink_metadata(path) {
            Ok(m) if m.is_dir() => std::fs::remove_dir(path),
            _ => std::fs::remove_file(path),
        };
        r.err().map(Rc::new)
    }

    /// `fi.Size()` on the result of `f.Stat()` (nil FileInfo panics as in Go).
    pub fn file_size(m: &Option<std::fs::Metadata>) -> i64 {
        match m {
            Some(m) => m.len() as i64,
            None => panic("runtime error: invalid memory address or nil pointer dereference".to_string()),
        }
    }

    /// `fi.IsDir()`
    pub fn file_is_dir(m: &Option<std::fs::Metadata>) -> bool {
        match m {
            Some(m) => m.is_dir(),
            None => panic("runtime error: invalid memory address or nil pointer dereference".to_string()),
        }
    }

    /// `bufio.NewScanner(f)` with the default line splitting: borrows the file.
    pub struct Scanner<'a> {
        f: Option<&'a File>,
        buf: Vec<u8>,
        pos: usize,
        loaded: bool,
        tok: String,
        err: Error,
        done: bool,
    }

    pub fn new_scanner(f: Option<&File>) -> Scanner<'_> {
        Scanner { f, buf: Vec::new(), pos: 0, loaded: false, tok: String::new(), err: None, done: false }
    }

    impl<'a> Scanner<'a> {
        /// `sc.Scan()`: the next line without its "\n" (and a trailing "\r").
        pub fn scan(&mut self) -> bool {
            use std::io::Read;
            if self.done {
                return false;
            }
            if !self.loaded {
                self.loaded = true;
                match self.f {
                    Some(mut f) => {
                        if let Err(e) = f.read_to_end(&mut self.buf) {
                            self.err = Some(Rc::new(e));
                            self.done = true;
                            return false;
                        }
                    }
                    None => {
                        self.err = invalid();
                        self.done = true;
                        return false;
                    }
                }
            }
            if self.pos >= self.buf.len() {
                self.done = true;
                self.tok.clear();
                return false;
            }
            let rest = &self.buf[self.pos..];
            let (line, adv) = match rest.iter().position(|&b| b == b'\n') {
                Some(i) => (&rest[..i], i + 1),
                None => (rest, rest.len()),
            };
            let line = line.strip_suffix(b"\r").unwrap_or(line);
            self.tok = String::from_utf8_lossy(line).into_owned();
            self.pos += adv;
            true
        }
        /// `sc.Text()`
        pub fn text(&self) -> String {
            self.tok.clone()
        }
        /// `sc.Err()`: nil at end of input.
        pub fn err(&self) -> Error {
            self.err.clone()
        }
    }

    /// `bufio.NewReader(f)`: borrows the file (a wrapper does not own what it reads from;
    /// closing the file stays the job of whoever owns it).
    pub struct Reader<'a> {
        f: Option<&'a File>,
        buf: Vec<u8>,
        eof: bool,
    }

    pub fn new_reader(f: Option<&File>) -> Reader<'_> {
        Reader { f, buf: Vec::new(), eof: false }
    }

    impl<'a> Reader<'a> {
        /// `r.ReadString(delim)`: the data up to and including delim; io.EOF if it ends first.
        pub fn read_string(&mut self, delim: u8) -> (String, Error) {
            use std::io::Read;
            loop {
                if let Some(i) = self.buf.iter().position(|&b| b == delim) {
                    let rest = self.buf.split_off(i + 1);
                    let line = std::mem::replace(&mut self.buf, rest);
                    return (String::from_utf8_lossy(&line).into_owned(), None);
                }
                if self.eof {
                    let line = std::mem::take(&mut self.buf);
                    return (String::from_utf8_lossy(&line).into_owned(), Some(Rc::new(io::Error::new(io::ErrorKind::UnexpectedEof, "EOF"))));
                }
                let f = match self.f {
                    Some(f) => f,
                    None => return (String::new(), invalid()),
                };
                let mut chunk = [0u8; 4096];
                let mut r: &File = f;
                match r.read(&mut chunk) {
                    Ok(0) => self.eof = true,
                    Ok(n) => self.buf.extend_from_slice(&chunk[..n]),
                    Err(e) => return (String::new(), Some(Rc::new(e))),
                }
            }
        }
    }

    /// `os.Args`
    pub fn args() -> Vec<String> {
        std::env::args().collect()
    }

    /// `panic(msg)`: unwinds, so deferred guards run and an enclosing [`super::recover`] can stop it.
    pub fn panic(msg: String) -> ! {
        std::panic::panic_any(msg)
    }

    /// Runs Go's `main`: an unrecovered panic prints `panic: <msg>` and exits with status 2,
    /// as Go does (Rust's default would print its own message and exit with 101).
    pub fn main(body: impl FnOnce()) {
        let prev = std::panic::take_hook();
        std::panic::set_hook(Box::new(|_| {}));
        let r = std::panic::catch_unwind(std::panic::AssertUnwindSafe(body));
        std::panic::set_hook(prev);
        if let Err(p) = r {
            let msg = p
                .downcast_ref::<String>()
                .cloned()
                .or_else(|| p.downcast_ref::<&str>().map(|s| s.to_string()))
                .unwrap_or_else(|| "panic".to_string());
            eprintln!("panic: {msg}");
            std::process::exit(2)
        }
    }
}

// ------------------------------------------------------------------ database/sql

/// The database side of RescFlow's runtime: Go's `database/sql` over the `fakedb` driver
/// (`internal/fakedb`), reproduced line for line so that a Go program and its translation print
/// the same `[db] ...` trace. A Go `*sql.Tx` is `Option<Tx>`, exactly like `*os.File` is
/// `Option<File>`: the generator keeps the transaction in a guard (`DeferOwn`) whose drop runs the
/// deferred `Rollback`, and an explicit `Commit` moves it out of the guard, so the deferred
/// Rollback finds nothing to do. In Go that second call returns `sql.ErrTxDone` and never
/// reaches the driver; here [`rollback`] of `None` returns the same error and prints nothing.
///
/// Fault injection mirrors the Go driver: `RF_FAKEDB_FAIL=op:k,...` makes the k-th call of op
/// (begin, exec, query, commit, rollback) fail.
pub mod sql {
    use super::go;
    use std::cell::RefCell;
    use std::collections::HashMap;
    use std::fmt;
    use std::io;
    use std::rc::Rc;

    struct State {
        counts: HashMap<String, u32>,
        fails: HashMap<String, u32>,
        next_tx: u64,
    }

    thread_local! {
        static ST: RefCell<State> = RefCell::new(State {
            counts: HashMap::new(),
            fails: parse_fails(&std::env::var("RF_FAKEDB_FAIL").unwrap_or_default()),
            next_tx: 0,
        });
    }

    fn parse_fails(s: &str) -> HashMap<String, u32> {
        let mut m = HashMap::new();
        for part in s.split(',') {
            if let Some((op, k)) = part.trim().split_once(':') {
                if let Ok(n) = k.parse() {
                    m.insert(op.to_string(), n);
                }
            }
        }
        m
    }

    /// Counts one call of `op`; true if it is the injected failure.
    fn step(op: &str) -> bool {
        ST.with(|s| {
            let mut s = s.borrow_mut();
            let c = s.counts.entry(op.to_string()).or_insert(0);
            *c += 1;
            let c = *c;
            s.fails.get(op) == Some(&c)
        })
    }

    fn err(msg: &str) -> go::Error {
        Some(Rc::new(io::Error::other(msg.to_string())))
    }

    /// `sql.ErrTxDone`
    pub fn err_tx_done() -> go::Error {
        err("sql: transaction has already been committed or rolled back")
    }

    /// A query argument, printed as Go's `fmt.Sprint` prints it.
    #[derive(Clone, Debug)]
    pub enum Value {
        Int(i64),
        Str(String),
        Bool(bool),
    }
    impl fmt::Display for Value {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match self {
                Value::Int(i) => write!(f, "{i}"),
                Value::Str(s) => write!(f, "{s}"),
                Value::Bool(b) => write!(f, "{b}"),
            }
        }
    }
    impl From<i64> for Value {
        fn from(v: i64) -> Self {
            Value::Int(v)
        }
    }
    impl From<String> for Value {
        fn from(v: String) -> Self {
            Value::Str(v)
        }
    }
    impl From<&str> for Value {
        fn from(v: &str) -> Self {
            Value::Str(v.to_string())
        }
    }
    impl From<bool> for Value {
        fn from(v: bool) -> Self {
            Value::Bool(v)
        }
    }

    fn fmt_args(args: &[Value]) -> String {
        if args.is_empty() {
            return String::new();
        }
        let v: Vec<String> = args.iter().map(|a| a.to_string()).collect();
        format!(" [{}]", v.join(", "))
    }

    /// `*sql.DB` (the fakedb handle).
    #[derive(Debug)]
    pub struct Db {
        _p: (),
    }

    /// `*sql.Tx`. Dropping a `Tx` that was neither committed nor rolled back does nothing:
    /// the end of a transaction is always an explicit [`commit`] / [`rollback`], placed by the
    /// generator where Go's code (or its deferred call) put it.
    #[derive(Debug)]
    pub struct Tx {
        id: u64,
        /// rows opened by tx.Query and not yet closed: database/sql closes them (and cancels
        /// their context) before Commit or Rollback reaches the driver
        rows: RefCell<Vec<Rc<RowsState>>>,
    }

    #[derive(Debug, Default)]
    struct RowsState {
        closed: std::cell::Cell<bool>,
        canceled: std::cell::Cell<bool>,
    }

    impl RowsState {
        fn close(&self) {
            if !self.closed.get() {
                self.closed.set(true);
                println!("[db] rows closed");
            }
        }
    }

    /// `*sql.Rows` over fakedb's result: every query yields two rows, column `v` = 1, 2.
    #[derive(Debug)]
    pub struct Rows {
        i: std::cell::Cell<i64>,
        cur: std::cell::Cell<i64>,
        st: Rc<RowsState>,
    }

    fn end_tx_rows(t: &Tx) {
        for r in t.rows.borrow_mut().drain(..) {
            if !r.closed.get() {
                r.canceled.set(true);
                r.close();
            }
        }
    }

    /// `sql.Open(driver, dsn)`: does not reach the driver.
    pub fn open(driver: &str, _dsn: &str) -> (Option<Db>, go::Error) {
        if driver != "fakedb" {
            return (None, err(&format!("sql: unknown driver \"{driver}\" (forgotten import?)")));
        }
        (Some(Db { _p: () }), None)
    }

    /// `db.Close()`
    pub fn close_db(d: Option<Db>) -> go::Error {
        drop(d);
        None
    }

    /// `db.Begin()`
    pub fn begin(d: Option<&Db>) -> (Option<Tx>, go::Error) {
        if d.is_none() {
            go::panic("runtime error: invalid memory address or nil pointer dereference".to_string());
        }
        if step("begin") {
            println!("[db] begin failed");
            return (None, err("fakedb: begin failed"));
        }
        let id = ST.with(|s| {
            let mut s = s.borrow_mut();
            s.next_tx += 1;
            s.next_tx
        });
        println!("[db] begin T{id}");
        (Some(Tx { id, rows: RefCell::new(Vec::new()) }), None)
    }

    fn exec_inner(q: &str, args: &[Value]) -> go::Error {
        if step("exec") {
            println!("[db] exec failed: {q}");
            return err("fakedb: exec failed");
        }
        println!("[db] exec: {q}{}", fmt_args(args));
        None
    }

    /// `tx.Exec(q, args...)`; the `sql.Result` is not modeled (unit).
    pub fn exec(t: Option<&Tx>, q: &str, args: &[Value]) -> ((), go::Error) {
        match t {
            Some(_) => ((), exec_inner(q, args)),
            None => ((), err_tx_done()),
        }
    }

    /// `db.Exec(q, args...)` outside a transaction.
    pub fn db_exec(_d: Option<&Db>, q: &str, args: &[Value]) -> ((), go::Error) {
        ((), exec_inner(q, args))
    }

    fn query_inner(q: &str, args: &[Value]) -> (Option<Rows>, go::Error) {
        if step("query") {
            println!("[db] query failed: {q}");
            return (None, err("fakedb: query failed"));
        }
        println!("[db] query: {q}{}", fmt_args(args));
        let st = Rc::new(RowsState::default());
        (Some(Rows { i: 0.into(), cur: 0.into(), st }), None)
    }

    /// `tx.Query(q, args...)`
    pub fn query(t: Option<&Tx>, q: &str, args: &[Value]) -> (Option<Rows>, go::Error) {
        match t {
            None => (None, err_tx_done()),
            Some(t) => {
                let r = query_inner(q, args);
                if let Some(rows) = &r.0 {
                    t.rows.borrow_mut().push(rows.st.clone());
                }
                r
            }
        }
    }

    /// `db.Query(q, args...)`
    pub fn db_query(_d: Option<&Db>, q: &str, args: &[Value]) -> (Option<Rows>, go::Error) {
        query_inner(q, args)
    }

    fn nil_rows() -> ! {
        go::panic("runtime error: invalid memory address or nil pointer dereference".to_string())
    }

    /// `rows.Next()`: false (and the rows close themselves) after the last row.
    pub fn next(r: Option<&Rows>) -> bool {
        let r = r.unwrap_or_else(|| nil_rows());
        if r.st.closed.get() {
            return false;
        }
        if r.i.get() < 2 {
            r.i.set(r.i.get() + 1);
            r.cur.set(r.i.get());
            true
        } else {
            r.cur.set(0);
            r.st.close();
            false
        }
    }

    fn scan_check(r: &Rows, n: usize) -> go::Error {
        if r.st.closed.get() {
            return err("sql: Rows are closed");
        }
        if r.cur.get() == 0 {
            return err("sql: Scan called without calling Next");
        }
        if n != 1 {
            return err(&format!("sql: expected 1 destination arguments in Scan, not {n}"));
        }
        None
    }

    /// `rows.Scan(&v)` into an int.
    pub fn scan_int(r: Option<&Rows>, dst: &mut i64) -> go::Error {
        let r = r.unwrap_or_else(|| nil_rows());
        let e = scan_check(r, 1);
        if e.is_none() {
            *dst = r.cur.get();
        }
        e
    }

    /// `rows.Scan(&s)` into a string (database/sql converts the int64 column).
    pub fn scan_str(r: Option<&Rows>, dst: &mut String) -> go::Error {
        let r = r.unwrap_or_else(|| nil_rows());
        let e = scan_check(r, 1);
        if e.is_none() {
            *dst = r.cur.get().to_string();
        }
        e
    }

    /// `rows.Scan(...)` with `n` destinations of other shapes: only the error is modeled.
    pub fn scan_n(r: Option<&Rows>, n: usize) -> go::Error {
        scan_check(r.unwrap_or_else(|| nil_rows()), n)
    }

    /// `rows.Err()`
    pub fn rows_err(r: Option<&Rows>) -> go::Error {
        let r = r.unwrap_or_else(|| nil_rows());
        if r.st.canceled.get() {
            return err("context canceled");
        }
        None
    }

    /// `rows.Close()`: closes once; again is a no-op returning nil.
    pub fn close_rows(r: Option<Rows>) -> go::Error {
        match r {
            None => nil_rows(),
            Some(r) => {
                r.st.close();
                None
            }
        }
    }

    /// `tx.Commit()`: ends the transaction (also when the driver reports a failure).
    pub fn commit(t: Option<Tx>) -> go::Error {
        match t {
            None => err_tx_done(),
            Some(t) => {
                end_tx_rows(&t);
                if step("commit") {
                    println!("[db] commit T{} failed", t.id);
                    return err("fakedb: commit failed");
                }
                println!("[db] commit T{}", t.id);
                None
            }
        }
    }

    /// `tx.Rollback()`; on a transaction that already ended: `ErrTxDone`, nothing printed.
    pub fn rollback(t: Option<Tx>) -> go::Error {
        match t {
            None => err_tx_done(),
            Some(t) => {
                end_tx_rows(&t);
                if step("rollback") {
                    println!("[db] rollback T{} failed", t.id);
                    return err("fakedb: rollback failed");
                }
                println!("[db] rollback T{}", t.id);
                None
            }
        }
    }
}

// ------------------------------------------------------------------ hybrid bridge codec

/// Byte codec for values crossing the bridge to Rustygo-compiled Go (hybrid mode); mirrors the
/// Go package `rgshim`. int: 8 bytes LE; bool: 1 byte; string: 4-byte LE length + bytes;
/// slice: 4-byte LE count + items; error: 0 (nil) or 1 + message.
pub mod rg {
    use super::go;
    use std::io;
    use std::rc::Rc;

    #[derive(Default)]
    pub struct Enc {
        b: Vec<u8>,
    }

    impl Enc {
        pub fn new() -> Self {
            Enc { b: Vec::new() }
        }
        pub fn bytes(&self) -> &[u8] {
            &self.b
        }
        fn u32(&mut self, n: usize) {
            self.b.extend((n as u32).to_le_bytes());
        }
        pub fn int(&mut self, v: &i64) {
            self.b.extend(v.to_le_bytes());
        }
        pub fn bool(&mut self, v: &bool) {
            self.b.push(*v as u8);
        }
        pub fn string(&mut self, s: &str) {
            self.u32(s.len());
            self.b.extend(s.as_bytes());
        }
        pub fn strings(&mut self, xs: &[String]) {
            self.u32(xs.len());
            for x in xs {
                self.string(x);
            }
        }
        pub fn ints(&mut self, xs: &[i64]) {
            self.u32(xs.len());
            for x in xs {
                self.int(x);
            }
        }
        pub fn error(&mut self, e: &go::Error) {
            match e {
                None => self.b.push(0),
                Some(err) => {
                    self.b.push(1);
                    self.string(&err.to_string());
                }
            }
        }
    }

    pub struct Dec<'a> {
        b: &'a [u8],
        i: usize,
    }

    impl<'a> Dec<'a> {
        pub fn new(b: &'a [u8]) -> Self {
            Dec { b, i: 0 }
        }
        fn u32(&mut self) -> usize {
            let n = u32::from_le_bytes(self.b[self.i..self.i + 4].try_into().unwrap()) as usize;
            self.i += 4;
            n
        }
        pub fn int(&mut self) -> i64 {
            let v = i64::from_le_bytes(self.b[self.i..self.i + 8].try_into().unwrap());
            self.i += 8;
            v
        }
        pub fn bool(&mut self) -> bool {
            let v = self.b[self.i] != 0;
            self.i += 1;
            v
        }
        pub fn string(&mut self) -> String {
            let n = self.u32();
            let s = String::from_utf8_lossy(&self.b[self.i..self.i + n]).into_owned();
            self.i += n;
            s
        }
        pub fn strings(&mut self) -> Vec<String> {
            let n = self.u32();
            (0..n).map(|_| self.string()).collect()
        }
        pub fn ints(&mut self) -> Vec<i64> {
            let n = self.u32();
            (0..n).map(|_| self.int()).collect()
        }
        pub fn error(&mut self) -> go::Error {
            if self.bool() {
                Some(Rc::new(io::Error::other(self.string())))
            } else {
                None
            }
        }
    }
}
