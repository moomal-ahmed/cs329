//! Rust translation of testdata/sealed_v2/S21_string_reads_unlocked/main.go.

use std::env;
use std::ffi::OsString;
use std::fmt;
use std::process;
use std::sync::Mutex;
use std::thread;

/// Mirrors Go's `panic("...")` in main: the message on stderr and exit status 2.
fn go_panic(msg: &str) -> ! {
    eprintln!("panic: {msg}\n\ngoroutine 1 [running]:\nmain.main()");
    process::exit(2);
}

fn main() {
    let args: Vec<OsString> = env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    // Arg 1 is an input path, unused (kept for a uniform harness); arg 2 an optional mode.
    let mode = args.get(2).cloned().unwrap_or_default();
    scenario(&mode);
    println!("returned");
}

struct ServerState {
    conns: usize,
    up: bool,
}

struct Server {
    name: String,
    mu: Mutex<ServerState>,
}

impl Server {
    fn connect(&self) {
        let mut st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        st.conns += 1;
        st.up = true;
    }
}

impl fmt::Display for Server {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        // REVIEW: Go's String() reads conns/up without holding mu (a data race with
        // Connect in "watch" mode). Rust cannot express that unsynchronised read safely, so
        // the lock is taken here; the printed result is identical.
        let st = self.mu.lock().unwrap_or_else(|e| e.into_inner());
        write!(f, "{} conns={} up={}", self.name, st.conns, st.up)
    }
}

fn scenario(mode: &OsString) {
    let s = Server { name: "api".to_string(), mu: Mutex::new(ServerState { conns: 0, up: false }) };
    thread::scope(|sc| {
        for _ in 0..5 {
            sc.spawn(|| s.connect());
        }
        if mode == "watch" {
            sc.spawn(|| {
                let _ = s.to_string();
            });
        }
    });
    println!("{s}");
}
