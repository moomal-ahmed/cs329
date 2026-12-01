// Translation of V29_batch_put (mercari/datastore boom Batch.Put / Batch.Exec).
// RescFlow: structs `Batch` and `dsBatch` are category A, plan MUTEX_INNER: `earlyErrors`
// and `puts` move inside their mutexes; `bm` and `b` are never accessed under the lock and
// stay outside. The queued handler keeps a handle to Batch's locked state (Go captures `b`),
// so that state is shared through an Arc.
use std::fmt;
use std::sync::{Arc, Mutex};

/// Go `error` values used here: plain errors and MultiError.
#[derive(Clone)]
enum GoErr {
    Msg(String),
    Multi(Vec<GoErr>),
}

impl fmt::Display for GoErr {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            GoErr::Msg(s) => write!(f, "{}", s),
            GoErr::Multi(m) => {
                let mut s: Vec<String> = m.iter().map(|e| e.to_string()).collect();
                s.sort();
                write!(f, "{}", s.join("; "))
            }
        }
    }
}

#[derive(Clone, Default)]
struct Key {
    kind: String,
    id: i64,
}

impl fmt::Display for Key {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}/{}", self.kind, self.id)
    }
}

type BatchPutHandler = Arc<dyn Fn(Key, Option<GoErr>) -> Option<GoErr> + Send + Sync>;
type QueuedHandler = Box<dyn Fn(Key, Option<GoErr>) -> Option<GoErr> + Send>;

struct Entity {
    kind: String,
    id: i64,
    name: String,
}

type EntityRef = Arc<Mutex<Entity>>;

struct QueuedPut {
    key: Key,
    src: EntityRef,
    h: Option<QueuedHandler>,
}

struct DsInner {
    puts: Vec<QueuedPut>,
}

/// dsBatch stands in for datastore.Batch: it queues puts and runs their handlers on Exec.
struct DsBatch {
    m: Mutex<DsInner>,
}

impl DsBatch {
    fn put(&self, key: Key, src: EntityRef, h: Option<QueuedHandler>) {
        let mut g = self.m.lock().unwrap();
        g.puts.push(QueuedPut { key, src, h });
    }

    fn exec(&self) -> Option<GoErr> {
        let mut g = self.m.lock().unwrap();
        let puts = std::mem::take(&mut g.puts);
        drop(g);
        let mut merr: Vec<GoErr> = Vec::new();
        for p in puts {
            let mut err: Option<GoErr> = None;
            if p.src.lock().unwrap().name == "conflict" {
                err = Some(GoErr::Msg("datastore: concurrent transaction".to_string()));
            }
            if let Some(h) = &p.h {
                if let Some(herr) = h(p.key.clone(), err) {
                    merr.push(herr);
                }
            } else if let Some(e) = err {
                merr.push(e);
            }
        }
        if !merr.is_empty() {
            return Some(GoErr::Multi(merr));
        }
        None
    }
}

struct Boom;

impl Boom {
    fn extract_keys(&self, src: &[EntityRef]) -> Result<Vec<Key>, GoErr> {
        let mut keys = Vec::with_capacity(src.len());
        for s in src {
            let e = s.lock().unwrap();
            if e.kind.is_empty() {
                return Err(GoErr::Msg("boom: kind is missing".to_string()));
            }
            keys.push(Key { kind: e.kind.clone(), id: e.id });
        }
        Ok(keys)
    }

    fn set_struct_key(&self, src: &EntityRef, key: &Key) -> Option<GoErr> {
        let mut e = src.lock().unwrap();
        if e.name == "readonly" {
            return Some(GoErr::Msg(format!("boom: cannot set key on {}", key)));
        }
        e.id = key.id;
        None
    }
}

struct BatchInner {
    early_errors: Vec<GoErr>,
}

struct Batch {
    m: Arc<Mutex<BatchInner>>,
    bm: Arc<Boom>,
    b: DsBatch,
}

impl Batch {
    /// Put Entity operation into the queue.
    /// This operation doesn't Put to Datastore immediately.
    /// If a h is provided, it passes the processing result to the handler, and treats the
    /// return value as the value of the result of Putting.
    fn put(&self, src: EntityRef, h: Option<BatchPutHandler>) {
        let keys = match self.bm.extract_keys(std::slice::from_ref(&src)) {
            Ok(k) => k,
            Err(e) => {
                let mut err = Some(e);
                if let Some(h) = &h {
                    err = h(Key::default(), err);
                }
                if let Some(err) = err {
                    let mut g = self.m.lock().unwrap();
                    g.early_errors.push(err);
                    drop(g);
                }
                return;
            }
        };

        let m = Arc::clone(&self.m);
        let bm = Arc::clone(&self.bm);
        let src2 = Arc::clone(&src);
        self.b.put(
            keys[0].clone(),
            src,
            Some(Box::new(move |key: Key, err: Option<GoErr>| -> Option<GoErr> {
                if err.is_some() {
                    let mut err = err;
                    if let Some(h) = &h {
                        err = h(key, err);
                    }
                    return err;
                }

                let mut err = bm.set_struct_key(&src2, &key);
                if err.is_some() {
                    if let Some(h) = &h {
                        err = h(key, err);
                    }
                    if let Some(e) = &err {
                        let mut g = m.lock().unwrap();
                        g.early_errors.push(e.clone());
                        drop(g);
                    }
                    return err;
                }

                if let Some(h) = &h {
                    return h(key, None);
                }

                None
            })),
        );
    }

    /// Exec will perform all the processing that was queued.
    fn exec(&self) -> Option<GoErr> {
        let err = self.b.exec();

        let mut g = self.m.lock().unwrap();

        if let Some(GoErr::Multi(mut merr)) = err {
            merr.extend(g.early_errors.iter().cloned());
            g.early_errors = Vec::new();
            if merr.is_empty() {
                return None;
            }
            Some(GoErr::Multi(merr))
        } else if err.is_some() {
            err
        } else if !g.early_errors.is_empty() {
            let errs = std::mem::take(&mut g.early_errors);
            Some(GoErr::Multi(errs))
        } else {
            None
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let batch = Batch {
        m: Arc::new(Mutex::new(BatchInner { early_errors: Vec::new() })),
        bm: Arc::new(Boom),
        b: DsBatch { m: Mutex::new(DsInner { puts: Vec::new() }) },
    };
    let ent = |kind: &str, id: i64, name: &str| -> EntityRef {
        Arc::new(Mutex::new(Entity { kind: kind.into(), id, name: name.into() }))
    };
    let mut entities = vec![ent("User", 1, "ann"), ent("User", 2, "bob")];
    match mode.as_str() {
        "nokind" => entities.push(ent("", 3, "nokind")),
        "conflict" => entities.push(ent("User", 4, "conflict")),
        "readonly" => entities.push(ent("User", 5, "readonly")),
        "swallow" => {
            entities.push(ent("", 6, "nokind"));
            entities.push(ent("User", 7, "conflict"));
        }
        _ => {}
    }
    let handled: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
    let h: BatchPutHandler = {
        let handled = Arc::clone(&handled);
        let swallow = mode == "swallow";
        Arc::new(move |key: Key, err: Option<GoErr>| -> Option<GoErr> {
            let mut g = handled.lock().unwrap();
            g.push(format!("{} err={}", key, err.is_some()));
            drop(g);
            if swallow {
                return None;
            }
            err
        })
    };
    std::thread::scope(|s| {
        for e in &entities {
            let (batch, h) = (&batch, Arc::clone(&h));
            let e = Arc::clone(e);
            s.spawn(move || batch.put(e, Some(h)));
        }
    });
    let err = batch.exec();
    let mut hv = handled.lock().unwrap().clone();
    hv.sort();
    for s in &hv {
        println!("handled {}", s);
    }
    println!("exec err {}", err.is_some());
    if let Some(e) = &err {
        println!("{}", e);
    }
    println!("second exec err {}", batch.exec().is_some());
    println!("returned");
}
