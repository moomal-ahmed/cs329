// Translation of testdata/sealed_v2/S21_string_reads_unlocked/main.go
//
// Server: category C (REVIEW). conns and up are written under mu in Connect but read without it
// in String; name is never written after construction (immutable field, outside the lock).

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::{Mutex, OnceLock};

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

struct ServerInner {
    conns: i64,
    up: bool,
}

struct Server {
    name: String,
    mu: Mutex<ServerInner>,
}

impl Server {
    fn connect(&self) {
        let mut g = self.mu.lock().unwrap(); // RF:acquire L, RF:defer D1 L
        g.conns += 1;
        g.up = true;
    }

    // REVIEW: Go's String reads conns and up without holding mu (a data race when it runs
    // concurrently with Connect, as in "watch" mode): deliberate unsynchronized access, or a
    // missing lock? Rust cannot read them unlocked, so String takes the lock; the printed
    // result (after wg.Wait) is the same.
    fn string(&self) -> String {
        let g = self.mu.lock().unwrap();
        format!("{} conns={} up={}", self.name, g.conns, g.up)
    }
}

fn scenario() {
    let s = Server { name: "api".to_string(), mu: Mutex::new(ServerInner { conns: 0, up: false }) };
    std::thread::scope(|sc| {
        for _ in 0..5 {
            let s = &s;
            sc.spawn(move || s.connect());
        }
        if mode() == "watch" {
            let s = &s;
            sc.spawn(move || {
                let _ = s.string();
            });
        }
    }); // wg.Wait()
    println!("{}", s.string());
}

fn main() {
    let args: Vec<OsString> = std::env::args_os().collect();
    if args.len() < 2 {
        go_panic("pass input file path");
    }
    PATH.set(args[1].clone()).unwrap();
    let mode = if args.len() > 2 { args[2].to_string_lossy().into_owned() } else { String::new() };
    MODE.set(mode).unwrap();
    scenario();
    println!("returned");
}
