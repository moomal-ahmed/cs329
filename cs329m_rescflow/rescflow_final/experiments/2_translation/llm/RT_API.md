# rescflow_rt API (generated from rescflow_rt/src/lib.rs)

Rust runtime crate for RescFlow translations. Go `*os.File` = `Option<File>`, Go `error` = `go::Error` (`Option<Rc<io::Error>>`, None = nil).
`sql` mirrors Go database/sql over the fakedb driver and prints the same `[db] ...` trace lines; use it for every database program.

- `pub fn close(f: File) -> io::Result<()>` — Close a file and report the result. `Drop for File` closes too, but discards the error; Go's `Close` returns it. Like Go, `EINTR` counts as success (the descriptor is gone).
- `pub fn err_closed() -> io::Error` — The error a second `Close` returns in Go (`os.ErrClosed`'s text).
- `pub struct Defer<F: FnOnce()>(Option<F>);` — Runs a closure when dropped: Go's `defer func() { ... }()`.  Whatever the closure reads is read when it runs, not when the guard is created, so a closure that reads a `RefCell` sees the value the cell holds at function exit (plan `CELL_CLOSURE_GUARD`).
- `pub fn new(f: F) -> Self`
- `pub fn cancel(mut self)` — Do not run the deferred closure.
- `pub struct DeferClose<F: FnOnce(File) = fn(File)>` — An owned file plus the cleanup that runs when the guard drops: Go's `defer closeFile(f)`.  The file (and anything the cleanup captures) is moved in when the guard is created, which is when Go evaluates a deferred call's arguments. Guards drop in reverse declaration order, which is Go's LIFO defer order. Declare the guard at function scope even when Go's `defer` is inside a block: Go runs it at function exit, Rust would drop it at block exit.
- `pub fn new(f: File) -> Self` — Close with [`close`] at drop; the close error is discarded, as Go discards a deferred call's results.
- `pub fn with(f: File, cleanup: F) -> Self` — Run `cleanup(file)` at drop (e.g. the program's own `closeFile` helper).
- `pub fn into_inner(mut self) -> File` — Cancel the deferred cleanup and take the file back, for a path where ownership moves elsewhere (plan B: transfer on one path, guard on another).
- `pub struct DeferOwn<T, F: FnOnce(T)>` — Owns a value (typically `Option<File>`, Go's nil-able `*os.File`) and runs `cleanup(value)` when dropped. The generator uses it for `OWNED_GUARD`: the deferred call's arguments are evaluated at the `defer`, the resource moves in, and later uses read it through `Deref`.
- `pub fn new(value: T, cleanup: F) -> Self`
- `pub fn into_inner(mut self) -> T` — Cancel the cleanup and take the value back (ownership moves elsewhere).
- `pub struct DeferStack<'a>` — Deferred actions registered in a loop, run last-first when the stack drops: Go's `defer` inside a `for`. A plain `Vec` of guards would drop first-to-last, the reverse of Go.
- `pub fn new() -> Self`
- `pub fn defer(&mut self, f: impl FnOnce() + 'a)` — Register any deferred action.
- `pub fn push_file(&mut self, f: Option<File>, cleanup: impl FnOnce(Option<File>) + 'a) -> usize` — Register a deferred cleanup that owns a (nil-able) file; returns a slot to read the file through while it is pending (Go code may keep using it after the `defer`).
- `pub fn file(&self, slot: usize) -> Option<&File>` — The file a pending `push_file` entry owns.
- `pub fn push<F: FnOnce(File) + 'a>(&mut self, g: DeferClose<F>)` — Register a guard; it drops (runs its cleanup) when its turn comes.
- `pub fn len(&self) -> usize`
- `pub fn is_empty(&self) -> bool`
- `pub struct OsFile` — A shared, run-time-checked handle for the cases RescFlow classifies C but keeps as Go behaves (use after close, double close, returning a closed handle). A second `close` returns [`err_closed`], and every use after close fails, as `*os.File` does in Go. Prefer an owned `File` everywhere else: there, use after close does not compile.
- `pub fn new(f: File) -> Self`
- `pub fn close(&self) -> io::Result<()>`
- `pub fn is_closed(&self) -> bool`
- `pub fn with<R>(&self, op: impl FnOnce(&File) -> io::Result<R>) -> io::Result<R>` — Use the open file; fails with [`err_closed`] after close.
- `pub fn stat(&self) -> io::Result<std::fs::Metadata>`
- `pub fn recover<R>(body: impl FnOnce() -> R) -> Result<R, Box<dyn Any + Send>>` — Run `body`, stopping a panic the way a Go deferred `recover()` does: guards inside `body` drop while the panic unwinds, then `Err(payload)` is returned. The default panic message is suppressed meanwhile, because a recovered Go panic prints nothing. Requires `panic = "unwind"`. The panic hook is process-global: do not call this from several threads at once.
- `pub fn go_panic(msg: &str) -> !` — Go's unrecovered `panic(msg)`: the message on stderr and exit status 2 (Rust's own `panic!` exits with 101, a different observable result).

## mod go

- `pub type Error = Option<Rc<io::Error>>;` — Go `error`: `None` is nil. `Rc` because Go copies error values freely.
- `pub fn open(path: &str) -> (Option<File>, Error)` — `os.Open(path)`
- `pub fn close(f: Option<File>) -> Error` — `f.Close()`; the descriptor is closed with [`super::close`] so its error is reported.
- `pub fn stat(f: Option<&File>) -> (Option<std::fs::Metadata>, Error)` — `f.Stat()`
- `pub fn create(path: &str) -> (Option<File>, Error)` — `os.Create(path)`: create or truncate, read-write.
- `pub fn open_file(path: &str, flag: i64, perm: i64) -> (Option<File>, Error)` — `os.OpenFile(path, flag, perm)`; flag carries the host's O_* values (Go and Rust agree on them for one platform; the generator passes the constant Go computed).
- `pub fn write_string(f: Option<&File>, s: &str) -> (i64, Error)` — `f.WriteString(s)` / `f.Write([]byte(s))`
- `pub fn sync(f: Option<&File>) -> Error` — `f.Sync()`
- `pub fn copy(dst: Option<&File>, src: Option<&File>) -> (i64, Error)` — `io.Copy(dst, src)` between two files.
- `pub fn remove(path: &str) -> Error` — `os.Remove(path)`
- `pub fn file_size(m: &Option<std::fs::Metadata>) -> i64` — `fi.Size()` on the result of `f.Stat()` (nil FileInfo panics as in Go).
- `pub fn file_is_dir(m: &Option<std::fs::Metadata>) -> bool` — `fi.IsDir()`
- `pub struct Scanner<'a>` — `bufio.NewScanner(f)` with the default line splitting: borrows the file.
- `pub fn new_scanner(f: Option<&File>) -> Scanner<'_>`
- `pub fn scan(&mut self) -> bool` — `sc.Scan()`: the next line without its "\n" (and a trailing "\r").
- `pub fn text(&self) -> String` — `sc.Text()`
- `pub fn err(&self) -> Error` — `sc.Err()`: nil at end of input.
- `pub struct Reader<'a>` — `bufio.NewReader(f)`: borrows the file (a wrapper does not own what it reads from; closing the file stays the job of whoever owns it).
- `pub fn new_reader(f: Option<&File>) -> Reader<'_>`
- `pub fn read_string(&mut self, delim: u8) -> (String, Error)` — `r.ReadString(delim)`: the data up to and including delim; io.EOF if it ends first.
- `pub fn args() -> Vec<String>` — `os.Args`
- `pub fn panic(msg: String) -> !` — `panic(msg)`: unwinds, so deferred guards run and an enclosing [`super::recover`] can stop it.
- `pub fn main(body: impl FnOnce())` — Runs Go's `main`: an unrecovered panic prints `panic: <msg>` and exits with status 2, as Go does (Rust's default would print its own message and exit with 101).

## mod sql

- `pub fn err_tx_done() -> go::Error` — `sql.ErrTxDone`
- `pub enum Value` — A query argument, printed as Go's `fmt.Sprint` prints it.
- `pub struct Db` — `*sql.DB` (the fakedb handle).
- `pub struct Tx` — `*sql.Tx`. Dropping a `Tx` that was neither committed nor rolled back does nothing: the end of a transaction is always an explicit [`commit`] / [`rollback`], placed by the generator where Go's code (or its deferred call) put it.
- `pub struct Rows` — `*sql.Rows` over fakedb's result: every query yields two rows, column `v` = 1, 2.
- `pub fn open(driver: &str, _dsn: &str) -> (Option<Db>, go::Error)` — `sql.Open(driver, dsn)`: does not reach the driver.
- `pub fn close_db(d: Option<Db>) -> go::Error` — `db.Close()`
- `pub fn begin(d: Option<&Db>) -> (Option<Tx>, go::Error)` — `db.Begin()`
- `pub fn exec(t: Option<&Tx>, q: &str, args: &[Value]) -> ((), go::Error)` — `tx.Exec(q, args...)`; the `sql.Result` is not modeled (unit).
- `pub fn db_exec(_d: Option<&Db>, q: &str, args: &[Value]) -> ((), go::Error)` — `db.Exec(q, args...)` outside a transaction.
- `pub fn query(t: Option<&Tx>, q: &str, args: &[Value]) -> (Option<Rows>, go::Error)` — `tx.Query(q, args...)`
- `pub fn db_query(_d: Option<&Db>, q: &str, args: &[Value]) -> (Option<Rows>, go::Error)` — `db.Query(q, args...)`
- `pub fn next(r: Option<&Rows>) -> bool` — `rows.Next()`: false (and the rows close themselves) after the last row.
- `pub fn scan_int(r: Option<&Rows>, dst: &mut i64) -> go::Error` — `rows.Scan(&v)` into an int.
- `pub fn scan_str(r: Option<&Rows>, dst: &mut String) -> go::Error` — `rows.Scan(&s)` into a string (database/sql converts the int64 column).
- `pub fn scan_n(r: Option<&Rows>, n: usize) -> go::Error` — `rows.Scan(...)` with `n` destinations of other shapes: only the error is modeled.
- `pub fn rows_err(r: Option<&Rows>) -> go::Error` — `rows.Err()`
- `pub fn close_rows(r: Option<Rows>) -> go::Error` — `rows.Close()`: closes once; again is a no-op returning nil.
- `pub fn commit(t: Option<Tx>) -> go::Error` — `tx.Commit()`: ends the transaction (also when the driver reports a failure).
- `pub fn rollback(t: Option<Tx>) -> go::Error` — `tx.Rollback()`; on a transaction that already ended: `ErrTxDone`, nothing printed.

## mod rg

- `pub struct Enc`
- `pub fn new() -> Self`
- `pub fn bytes(&self) -> &[u8]`
- `pub fn int(&mut self, v: &i64)`
- `pub fn bool(&mut self, v: &bool)`
- `pub fn string(&mut self, s: &str)`
- `pub fn strings(&mut self, xs: &[String])`
- `pub fn ints(&mut self, xs: &[i64])`
- `pub fn error(&mut self, e: &go::Error)`
- `pub struct Dec<'a>`
- `pub fn new(b: &'a [u8]) -> Self`
- `pub fn int(&mut self) -> i64`
- `pub fn bool(&mut self) -> bool`
- `pub fn string(&mut self) -> String`
- `pub fn strings(&mut self) -> Vec<String>`
- `pub fn ints(&mut self) -> Vec<i64>`
- `pub fn error(&mut self) -> go::Error`
