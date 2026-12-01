// Translation of V22_dir_info_cache_store (golang/tools DirInfoCache).
// RescFlow: struct `DirInfoCache` is category A, plan MUTEX_INNER: `dirs` and `listeners`
// move inside the Mutex.
use std::collections::HashMap;
use std::sync::{Arc, Mutex};

#[allow(dead_code)]
const DIRECTORY_SCANNED: i64 = 1;
const NAME_LOADED: i64 = 2;
#[allow(dead_code)]
const EXPORTS_LOADED: i64 = 3;

#[derive(Clone, Default)]
#[allow(dead_code)]
struct DirectoryPackageInfo {
    status: i64,
    dir: String,
    root_type: String,
    package_name: String,
}

type CacheListener = Arc<dyn Fn(DirectoryPackageInfo) + Send + Sync>;

struct DirInfoInner {
    // dirs stores information about packages in directories, keyed by absolute path.
    dirs: HashMap<String, DirectoryPackageInfo>,
    listeners: HashMap<u64, CacheListener>,
    next_cookie: u64,
}

struct DirInfoCache {
    mu: Mutex<DirInfoInner>,
}

impl DirInfoCache {
    fn new() -> Arc<DirInfoCache> {
        Arc::new(DirInfoCache {
            mu: Mutex::new(DirInfoInner { dirs: HashMap::new(), listeners: HashMap::new(), next_cookie: 0 }),
        })
    }

    /// addListener registers a listener and returns a function that removes it.
    fn add_listener(self: &Arc<Self>, l: CacheListener) -> impl Fn() {
        let mut g = self.mu.lock().unwrap();
        // cookie := new(int): a fresh identity per registration.
        g.next_cookie += 1;
        let cookie = g.next_cookie;
        g.listeners.insert(cookie, l);
        drop(g);
        let d = Arc::clone(self);
        move || {
            let mut g = d.mu.lock().unwrap();
            g.listeners.remove(&cookie);
            drop(g);
        }
    }

    /// Store stores the package info for dir.
    fn store(&self, dir: &str, info: DirectoryPackageInfo) {
        let mut g = self.mu.lock().unwrap();
        let old = g.dirs.contains_key(dir);
        g.dirs.insert(dir.to_string(), info.clone());
        let listeners: Vec<CacheListener> = g.listeners.values().cloned().collect();
        drop(g);

        if !old {
            for l in &listeners {
                l(info.clone());
            }
        }
    }

    /// Load returns a copy of the directoryPackageInfo for absolute directory dir.
    fn load(&self, dir: &str) -> (DirectoryPackageInfo, bool) {
        let g = self.mu.lock().unwrap();
        match g.dirs.get(dir) {
            None => (DirectoryPackageInfo::default(), false),
            Some(info) => (info.clone(), true),
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let d = DirInfoCache::new();
    let seen: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
    let record = {
        let seen = Arc::clone(&seen);
        move |tag: &str| -> CacheListener {
            let seen = Arc::clone(&seen);
            let tag = tag.to_string();
            Arc::new(move |info: DirectoryPackageInfo| {
                let mut s = seen.lock().unwrap();
                s.push(format!("{}:{}", tag, info.dir));
            })
        }
    };
    let remove_a = d.add_listener(record("A"));
    let remove_b = d.add_listener(record("B"));
    if mode == "reentrant" {
        // A listener that calls back into the cache: fine because Store releases d.mu first.
        let dd = Arc::clone(&d);
        let rec = record.clone();
        let _ = d.add_listener(Arc::new(move |info: DirectoryPackageInfo| {
            if dd.load(&info.dir).1 {
                rec("R")(info);
            }
        }));
    }
    let dirs = ["/go/src/fmt", "/go/src/os", "/mod/x/tools", "/go/src/fmt"];
    std::thread::scope(|s| {
        for dir in dirs.iter() {
            let d = &d;
            s.spawn(move || {
                let name = &dir[dir.rfind('/').map(|i| i + 1).unwrap_or(0)..];
                d.store(
                    dir,
                    DirectoryPackageInfo {
                        status: NAME_LOADED,
                        dir: dir.to_string(),
                        root_type: "GOROOT".to_string(),
                        package_name: name.to_string(),
                    },
                );
            });
        }
    });
    remove_b();
    d.store(
        "/mod/y",
        DirectoryPackageInfo { status: DIRECTORY_SCANNED, dir: "/mod/y".into(), root_type: "Module".into(), package_name: String::new() },
    );
    remove_a();
    d.store(
        "/mod/z",
        DirectoryPackageInfo { status: DIRECTORY_SCANNED, dir: "/mod/z".into(), root_type: String::new(), package_name: String::new() },
    );
    let mut seen_v = seen.lock().unwrap().clone();
    seen_v.sort();
    for s in &seen_v {
        println!("notified {}", s);
    }
    for dir in ["/go/src/fmt", "/mod/z", "/nope"] {
        let (info, ok) = d.load(dir);
        println!("load {} {} {} {}", dir, ok, info.package_name, info.status);
    }
    println!("returned");
}
