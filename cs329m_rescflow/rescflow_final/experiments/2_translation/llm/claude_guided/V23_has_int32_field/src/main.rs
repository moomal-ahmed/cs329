// Translation of V23_has_int32_field (telegraf testutil Accumulator).
// RescFlow: struct `Accumulator` is category A, plan MUTEX_INNER: `Metrics` and `nMetrics`
// move inside the Mutex (Go embeds sync.Mutex; a.Lock() becomes acc.mu.lock()).
use std::collections::HashMap;
use std::sync::Mutex;

/// The dynamic values stored in Go's map[string]interface{}.
#[derive(Clone, Copy)]
#[allow(dead_code)]
enum Value {
    Int32(i32),
    Int64(i64),
    Int(i64),
    Float64(f64),
}

#[allow(dead_code)]
struct Metric {
    measurement: String,
    tags: HashMap<String, String>,
    fields: HashMap<String, Value>,
}

struct AccInner {
    metrics: Vec<Metric>,
    n_metrics: u64,
}

struct Accumulator {
    mu: Mutex<AccInner>,
}

impl Accumulator {
    fn add_fields(&self, measurement: &str, fields: &HashMap<String, Value>, tags: Option<HashMap<String, String>>) {
        let mut g = self.mu.lock().unwrap();
        let tags = tags.unwrap_or_default();
        if fields.is_empty() {
            return;
        }
        let fields_copy: HashMap<String, Value> = fields.iter().map(|(k, v)| (k.clone(), *v)).collect();
        g.n_metrics += 1;
        g.metrics.push(Metric { measurement: measurement.to_string(), tags, fields: fields_copy });
    }

    /// HasInt32Field returns true if the measurement has an Int value
    fn has_int32_field(&self, measurement: &str, field: &str) -> bool {
        let g = self.mu.lock().unwrap();
        for p in &g.metrics {
            if p.measurement == measurement {
                for (fieldname, value) in &p.fields {
                    if fieldname == field {
                        return matches!(value, Value::Int32(_));
                    }
                }
            }
        }
        false
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let _mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let acc = Accumulator { mu: Mutex::new(AccInner { metrics: Vec::new(), n_metrics: 0 }) };
    let mk = |xs: &[(&str, Value)]| -> HashMap<String, Value> { xs.iter().map(|(k, v)| (k.to_string(), *v)).collect() };
    let inputs: Vec<(&str, HashMap<String, Value>)> = vec![
        ("cpu", mk(&[("usage", Value::Int32(42)), ("idle", Value::Float64(3.5))])),
        ("mem", mk(&[("used", Value::Int64(1024)), ("free", Value::Int32(7))])),
        ("disk", mk(&[])),
        ("net", mk(&[("drops", Value::Int(5))])),
    ];
    std::thread::scope(|s| {
        for (m, f) in &inputs {
            let acc = &acc;
            s.spawn(move || acc.add_fields(m, f, None));
        }
    });
    let queries = [("cpu", "usage"), ("cpu", "idle"), ("mem", "free"), ("mem", "used"), ("net", "drops"), ("disk", "x"), ("gpu", "temp")];
    let results: Vec<bool> = std::thread::scope(|s| {
        let hs: Vec<_> = queries
            .iter()
            .map(|(m, f)| {
                let acc = &acc;
                s.spawn(move || acc.has_int32_field(m, f))
            })
            .collect();
        hs.into_iter().map(|h| h.join().unwrap()).collect()
    });
    for (i, q) in queries.iter().enumerate() {
        println!("int32 {} {} {}", q.0, q.1, results[i]);
    }
    let g = acc.mu.lock().unwrap();
    let mut names: Vec<String> = Vec::new();
    for m in &g.metrics {
        names.push(m.measurement.clone());
    }
    let n = g.n_metrics;
    drop(g);
    names.sort();
    println!("metrics {} [{}]", n, names.join(" "));
    println!("returned");
}
