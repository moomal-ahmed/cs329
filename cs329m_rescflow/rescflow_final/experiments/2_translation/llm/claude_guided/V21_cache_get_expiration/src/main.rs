// Translation of V21_cache_get_expiration (fluxcd/source-controller cache expiration).
// RescFlow: struct `cache` is category A, plan MUTEX_INNER: `Items` moves inside the RwLock.
use std::collections::HashMap;
use std::sync::RwLock;

const NANOSECOND: i64 = 1;
const MICROSECOND: i64 = 1000 * NANOSECOND;
const MILLISECOND: i64 = 1000 * MICROSECOND;
const SECOND: i64 = 1000 * MILLISECOND;
const MINUTE: i64 = 60 * SECOND;
const HOUR: i64 = 60 * MINUTE;

// clock stands in for time.Now().UnixNano().
const CLOCK: i64 = 1_000_000_000_000;

fn now_nano() -> i64 {
    CLOCK
}

/// Go's time.Duration.String().
fn duration_string(d: i64) -> String {
    fn fmt_frac(buf: &mut Vec<u8>, mut v: u64, prec: usize) -> u64 {
        let mut print = false;
        for _ in 0..prec {
            let digit = v % 10;
            print = print || digit != 0;
            if print {
                buf.push(b'0' + digit as u8);
            }
            v /= 10;
        }
        if print {
            buf.push(b'.');
        }
        v
    }
    fn fmt_int(buf: &mut Vec<u8>, mut v: u64) {
        if v == 0 {
            buf.push(b'0');
        } else {
            while v > 0 {
                buf.push(b'0' + (v % 10) as u8);
                v /= 10;
            }
        }
    }
    // buf is built in reverse
    let mut buf: Vec<u8> = Vec::new();
    let neg = d < 0;
    let mut u = if neg { (d as u64).wrapping_neg() } else { d as u64 };
    if u < SECOND as u64 {
        buf.push(b's');
        let prec;
        if u == 0 {
            return "0s".to_string();
        } else if u < MICROSECOND as u64 {
            prec = 0;
            buf.push(b'n');
        } else if u < MILLISECOND as u64 {
            prec = 3;
            // "µ" reversed bytes
            let m = "µ".as_bytes();
            buf.push(m[1]);
            buf.push(m[0]);
        } else {
            prec = 6;
            buf.push(b'm');
        }
        u = fmt_frac(&mut buf, u, prec);
        fmt_int(&mut buf, u);
    } else {
        buf.push(b's');
        u = fmt_frac(&mut buf, u, 9);
        fmt_int(&mut buf, u % 60);
        u /= 60;
        if u > 0 {
            buf.push(b'm');
            fmt_int(&mut buf, u % 60);
            u /= 60;
            if u > 0 {
                buf.push(b'h');
                fmt_int(&mut buf, u);
            }
        }
    }
    if neg {
        buf.push(b'-');
    }
    buf.reverse();
    String::from_utf8(buf).unwrap()
}

#[derive(Clone)]
#[allow(dead_code)]
struct Item {
    object: &'static str,
    expiration: i64,
}

struct CacheInner {
    items: HashMap<String, Item>,
}

struct Cache {
    mu: RwLock<CacheInner>,
}

impl Cache {
    /// SetExpiration sets the expiration for the given key.
    /// Does nothing if the key is not in the cache.
    fn set_expiration(&self, key: &str, expiration: i64) {
        let mut g = self.mu.write().unwrap();
        if let Some(item) = g.items.get(key) {
            let mut item = item.clone();
            item.expiration = now_nano() + expiration;
            g.items.insert(key.to_string(), item);
        }
        drop(g);
    }

    /// GetExpiration returns the expiration for the given key.
    /// Returns zero if the key is not in the cache or the item has already expired.
    fn get_expiration(&self, key: &str) -> i64 {
        let g = self.mu.read().unwrap();
        let item = match g.items.get(key) {
            Some(i) => i.clone(),
            None => {
                drop(g);
                return 0;
            }
        };
        if item.expiration > 0 && item.expiration < now_nano() {
            drop(g);
            return 0;
        }
        drop(g);
        item.expiration - now_nano()
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let mut items = HashMap::new();
    items.insert("index-a".to_string(), Item { object: "a", expiration: 0 });
    items.insert("index-b".to_string(), Item { object: "b", expiration: 0 });
    items.insert("index-c".to_string(), Item { object: "c", expiration: 0 });
    let c = Cache { mu: RwLock::new(CacheInner { items }) };
    c.set_expiration("index-a", 5 * MINUTE);
    c.set_expiration("index-b", -SECOND);
    c.set_expiration("missing", HOUR);
    if mode == "writers" {
        std::thread::scope(|s| {
            for _ in 1..=4 {
                s.spawn(|| c.set_expiration("index-c", 10 * MINUTE));
            }
        });
    }
    let keys = ["index-a", "index-b", "index-c", "missing"];
    let results: Vec<i64> = std::thread::scope(|s| {
        let hs: Vec<_> = keys.iter().map(|k| {
            let c = &c;
            s.spawn(move || c.get_expiration(k))
        }).collect();
        hs.into_iter().map(|h| h.join().unwrap()).collect()
    });
    for (i, k) in keys.iter().enumerate() {
        println!("{} {}", k, duration_string(results[i]));
    }
    println!("returned");
}
