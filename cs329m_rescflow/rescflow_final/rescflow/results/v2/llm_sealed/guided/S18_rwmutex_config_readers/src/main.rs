// Translation of testdata/sealed_v2/S18_rwmutex_config_readers/main.go
//
// Config: category A, MUTEX_INNER over an RWMutex: version and tags are guarded on every
// access, so they move into RwLock<ConfigInner>; AddTag takes the write lock, View the read lock.

use rescflow_rt::go_panic;
use std::ffi::OsString;
use std::sync::{OnceLock, RwLock};

// Arg 1 is an input path (unused, kept for a uniform harness), arg 2 an optional mode.
static PATH: OnceLock<OsString> = OnceLock::new();
static MODE: OnceLock<String> = OnceLock::new();

#[allow(dead_code)]
fn mode() -> &'static str {
    MODE.get().unwrap()
}

#[derive(Default)]
struct ConfigInner {
    version: i64,
    tags: Vec<String>,
}

#[derive(Default)]
struct Config {
    mu: RwLock<ConfigInner>,
}

impl Config {
    fn add_tag(&self, tag: String) {
        let mut g = self.mu.write().unwrap(); // RF:acquire L, RF:defer D1 L
        g.tags.push(tag);
        g.version += 1;
    }

    fn view(&self) -> (i64, i64) {
        let g = self.mu.read().unwrap(); // RF:acquire R, RF:defer D2 R
        (g.version, g.tags.len() as i64)
    }
}

fn scenario() {
    let c = Config::default();
    const READERS: usize = 3;
    let mut consistent = [false; READERS];
    std::thread::scope(|s| {
        for w in 0..3 {
            let c = &c;
            s.spawn(move || {
                for i in 0..5 {
                    c.add_tag(format!("t{}.{}", w, i));
                }
            });
        }
        for slot in consistent.iter_mut() {
            let c = &c;
            s.spawn(move || {
                let mut ok = true;
                for _ in 0..20 {
                    let (v, n) = c.view();
                    ok = ok && v == n;
                }
                *slot = ok;
            });
        }
    }); // wg.Wait()
    let (v, n) = c.view();
    println!("version {}", v);
    println!("tags {}", n);
    println!("consistent {}", consistent[0] && consistent[1] && consistent[2]);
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
