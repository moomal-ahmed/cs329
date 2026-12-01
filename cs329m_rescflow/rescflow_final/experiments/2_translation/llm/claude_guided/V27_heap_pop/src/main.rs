// Translation of V27_heap_pop (client-go tools/cache Heap.Pop, Add, Close and heapData).
// RescFlow: struct `Heap` is category C (plan REVIEW): `closed` and the heap data are guarded by
// `lock` except one unlocked read of h.data (its keyFunc) in Add. Go's behaviour is kept:
// the queue/items/closed state lives inside the lock, while keyFunc (never written) is read
// without it, with a REVIEW marker at that read.
//
// Go's lock is a sync.RWMutex, but every access (and the sync.Cond) uses the write lock only,
// so a Mutex + Condvar has the same behaviour.
use std::collections::HashMap;
use std::sync::{Condvar, Mutex};

const CLOSED_MSG: &str = "heap is closed";

#[derive(Clone)]
struct Job {
    name: String,
    priority: i64,
}

type KeyFunc = Box<dyn Fn(&Job) -> Result<String, String> + Send + Sync>;
type LessFunc = Box<dyn Fn(&Job, &Job) -> bool + Send + Sync>;

struct HeapItem {
    obj: Job,
    index: usize,
}

struct HeapData {
    items: HashMap<String, HeapItem>,
    queue: Vec<String>,
    less_func: LessFunc,
}

impl HeapData {
    fn less(&self, i: usize, j: usize) -> bool {
        if i > self.queue.len() || j > self.queue.len() {
            return false;
        }
        let itemi = match self.items.get(&self.queue[i]) {
            Some(x) => x,
            None => return false,
        };
        let itemj = match self.items.get(&self.queue[j]) {
            Some(x) => x,
            None => return false,
        };
        (self.less_func)(&itemi.obj, &itemj.obj)
    }

    fn len(&self) -> usize {
        self.queue.len()
    }

    fn swap(&mut self, i: usize, j: usize) {
        self.queue.swap(i, j);
        if let Some(item) = self.items.get_mut(&self.queue[i]) {
            item.index = i;
        }
        if let Some(item) = self.items.get_mut(&self.queue[j]) {
            item.index = j;
        }
    }

    fn push(&mut self, key: String, obj: Job) {
        let n = self.queue.len();
        self.items.insert(key.clone(), HeapItem { obj, index: n });
        self.queue.push(key);
    }

    fn pop(&mut self) -> Option<Job> {
        let key = self.queue.pop().expect("index out of range");
        let item = self.items.remove(&key)?;
        Some(item.obj)
    }
}

// container/heap over HeapData.
mod heap {
    use super::{HeapData, Job};

    fn up(h: &mut HeapData, mut j: usize) {
        loop {
            let i = if j == 0 { 0 } else { (j - 1) / 2 }; // parent
            if i == j || !h.less(j, i) {
                break;
            }
            h.swap(i, j);
            j = i;
        }
    }

    fn down(h: &mut HeapData, i0: usize, n: usize) -> bool {
        let mut i = i0;
        loop {
            let j1 = 2 * i + 1;
            if j1 >= n {
                break;
            }
            let mut j = j1; // left child
            let j2 = j1 + 1;
            if j2 < n && h.less(j2, j1) {
                j = j2; // right child
            }
            if !h.less(j, i) {
                break;
            }
            h.swap(i, j);
            i = j;
        }
        i > i0
    }

    pub fn push(h: &mut HeapData, key: String, obj: Job) {
        h.push(key, obj);
        let n = h.len() - 1;
        up(h, n);
    }

    pub fn pop(h: &mut HeapData) -> Option<Job> {
        let n = h.len() - 1;
        h.swap(0, n);
        down(h, 0, n);
        h.pop()
    }

    pub fn fix(h: &mut HeapData, i: usize) {
        if !down(h, i, h.len()) {
            up(h, i);
        }
    }
}

struct HeapInner {
    data: HeapData,
    closed: bool,
}

struct Heap {
    lock: Mutex<HeapInner>,
    cond: Condvar,
    // h.data.keyFunc: part of h.data in Go, never written after NewHeap.
    key_func: KeyFunc,
}

impl Heap {
    fn new(key_fn: KeyFunc, less_fn: LessFunc) -> Heap {
        Heap {
            lock: Mutex::new(HeapInner {
                data: HeapData { items: HashMap::new(), queue: Vec::new(), less_func: less_fn },
                closed: false,
            }),
            cond: Condvar::new(),
            key_func: key_fn,
        }
    }

    fn close(&self) {
        let mut g = self.lock.lock().unwrap();
        g.closed = true;
        self.cond.notify_all();
    }

    fn add(&self, obj: Job) -> Result<(), String> {
        // REVIEW: field data is accessed under lock on 7 of 8 accesses but not at main.go:94 read in (*Heap).Add: data race, or a deliberate unsynchronized access?
        let key = (self.key_func)(&obj)?;
        let mut g = self.lock.lock().unwrap();
        if g.closed {
            return Err(CLOSED_MSG.to_string());
        }
        if g.data.items.contains_key(&key) {
            let idx = {
                let item = g.data.items.get_mut(&key).unwrap();
                item.obj = obj;
                item.index
            };
            heap::fix(&mut g.data, idx);
        } else {
            heap::push(&mut g.data, key, obj);
        }
        self.cond.notify_all();
        Ok(())
    }

    /// Pop waits until an item is ready. If multiple items are
    /// ready, they are returned in the order given by Heap.data.lessFunc.
    fn pop(&self) -> Result<Job, String> {
        let mut g = self.lock.lock().unwrap();
        while g.data.queue.is_empty() {
            // When the queue is empty, invocation of Pop() is blocked until new item is enqueued.
            // When Close() is called, the h.closed is set and the condition is broadcast,
            // which causes this loop to continue and return from the Pop().
            if g.closed {
                return Err("heap is closed".to_string());
            }
            g = self.cond.wait(g).unwrap();
        }
        match heap::pop(&mut g.data) {
            None => Err("object was removed from heap data".to_string()),
            Some(obj) => Ok(obj),
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let h = Heap::new(Box::new(|o: &Job| Ok(o.name.clone())), Box::new(|a: &Job, b: &Job| a.priority < b.priority));
    let jobs = vec![
        Job { name: "sync-a".into(), priority: 3 },
        Job { name: "sync-b".into(), priority: 1 },
        Job { name: "sync-c".into(), priority: 2 },
        Job { name: "sync-d".into(), priority: 5 },
    ];
    let pop_mu: Mutex<Vec<String>> = Mutex::new(Vec::with_capacity(jobs.len()));
    std::thread::scope(|s| {
        // A consumer blocks in Pop until producers enqueue.
        s.spawn(|| {
            for _ in 0..jobs.len() {
                let obj = match h.pop() {
                    Ok(o) => o,
                    Err(_) => return,
                };
                pop_mu.lock().unwrap().push(obj.name.clone());
            }
        });
        for j in &jobs {
            let h = &h;
            s.spawn(move || {
                let _ = h.add(j.clone());
            });
        }
    });
    let mut popped = pop_mu.into_inner().unwrap();
    popped.sort();
    println!("popped [{}]", popped.join(" "));

    if mode == "ordered" {
        for j in &jobs {
            let _ = h.add(j.clone());
        }
        for _ in &jobs {
            match h.pop() {
                Ok(obj) => println!("pop {} {}", obj.name, false),
                Err(_) => rescflow_rt::go_panic(
                    "interface conversion: interface {} is nil, not main.job",
                ),
            }
        }
    }
    if mode == "blocked" {
        // A Pop blocked on an empty heap is released by Close.
        let res: Result<Job, String> = std::thread::scope(|s| {
            let t = s.spawn(|| h.pop());
            h.close();
            t.join().unwrap()
        });
        match res {
            Err(e) => println!("blocked pop err true {}", e),
            Ok(_) => println!("blocked pop err false <nil>"),
        }
    }
    h.close();
    let err = h.pop().err();
    println!("pop after close err {}", err.is_some());
    println!("add after close err {}", h.add(Job { name: "late".into(), priority: 0 }).is_err());
    println!("returned");
}
