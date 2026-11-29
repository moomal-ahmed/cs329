//! Rust translation of testdata/sealed_v2/S18_rwmutex_config_readers/main.go.

use std::env;
use std::ffi::OsString;
use std::process;
use std::sync::RwLock;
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

#[derive(Default)]
struct ConfigState {
    version: usize,
    tags: Vec<String>,
}

#[derive(Default)]
struct Config {
    mu: RwLock<ConfigState>,
}

impl Config {
    fn add_tag(&self, tag: String) {
        let mut st = self.mu.write().unwrap_or_else(|e| e.into_inner());
        st.tags.push(tag);
        st.version += 1;
    }

    fn view(&self) -> (usize, usize) {
        let st = self.mu.read().unwrap_or_else(|e| e.into_inner());
        (st.version, st.tags.len())
    }
}

fn scenario(_mode: &OsString) {
    let c = Config::default();
    let readers = 3;
    let consistent: Vec<bool> = thread::scope(|s| {
        for w in 0..3 {
            let c = &c;
            s.spawn(move || {
                for i in 0..5 {
                    c.add_tag(format!("t{w}.{i}"));
                }
            });
        }
        let handles: Vec<_> = (0..readers)
            .map(|_| {
                let c = &c;
                s.spawn(move || {
                    let mut ok = true;
                    for _ in 0..20 {
                        let (v, n) = c.view();
                        ok = ok && v == n;
                    }
                    ok
                })
            })
            .collect();
        handles.into_iter().map(|h| h.join().unwrap_or(false)).collect()
    });
    let (v, n) = c.view();
    println!("version {v}");
    println!("tags {n}");
    println!("consistent {}", consistent.iter().all(|&ok| ok));
}
