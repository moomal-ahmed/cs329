// Translation of V24_finish_run (armada AsyncSchedulingRunner.finishRun / trySetupRun).
// RescFlow: struct `AsyncSchedulingRunner` is category C (plan REVIEW): every field is
// guarded by mu except one unlocked read of cycleNumber in main. The fields live inside the
// Mutex; the REVIEW marker sits at that read.
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Condvar, Mutex};

const MILLISECOND: i64 = 1_000_000;
const MICROSECOND: i64 = 1_000;
const SECOND: i64 = 1_000_000_000;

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
    let mut buf: Vec<u8> = Vec::new();
    let neg = d < 0;
    let mut u = if neg { (d as u64).wrapping_neg() } else { d as u64 };
    if u < SECOND as u64 {
        if u == 0 {
            return "0s".to_string();
        }
        buf.push(b's');
        let prec;
        if u < MICROSECOND as u64 {
            prec = 0;
            buf.push(b'n');
        } else if u < MILLISECOND as u64 {
            prec = 3;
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

#[derive(Clone, Copy, PartialEq, Eq)]
#[allow(dead_code)]
enum RunnerState {
    Idle,
    RunRequested,
    Running,
    ResultReady,
    Stopped,
}

impl std::fmt::Display for RunnerState {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let s = match self {
            RunnerState::Idle => "Idle",
            RunnerState::RunRequested => "RunRequested",
            RunnerState::Running => "Running",
            RunnerState::ResultReady => "ResultReady",
            RunnerState::Stopped => "Stopped",
        };
        write!(f, "{}", s)
    }
}

#[derive(Clone)]
struct SchedulerResult {
    scheduled: i64,
    duration: i64,
}

impl SchedulerResult {
    fn get_duration(&self) -> i64 {
        self.duration
    }
}

struct ScheduleResult {
    scheduler_result: Option<SchedulerResult>,
    err: Option<String>,
}

/// A cancellable context (context.WithCancel of Background).
#[derive(Clone)]
struct Ctx {
    cancelled: Arc<AtomicBool>,
}

impl Ctx {
    fn err_is_set(&self) -> bool {
        self.cancelled.load(Ordering::SeqCst)
    }
}

/// context.CancelFunc
#[derive(Clone)]
struct CancelFunc(Arc<AtomicBool>);

impl CancelFunc {
    fn call(&self) {
        self.0.store(true, Ordering::SeqCst);
    }
}

/// chan struct{} that is only ever closed and waited on.
#[derive(Clone)]
struct DoneChan(Arc<(Mutex<bool>, Condvar)>);

impl DoneChan {
    fn new() -> Self {
        DoneChan(Arc::new((Mutex::new(false), Condvar::new())))
    }
    fn close(&self) {
        let mut g = self.0 .0.lock().unwrap();
        if *g {
            rescflow_rt::go_panic("close of closed channel");
        }
        *g = true;
        self.0 .1.notify_all();
    }
    fn recv(&self) {
        let mut g = self.0 .0.lock().unwrap();
        while !*g {
            g = self.0 .1.wait(g).unwrap();
        }
    }
}

/// logCtx stands in for *armadacontext.Context; its logs point at the runner's `logs`
/// field, which lives inside the runner's mutex, so the log methods take that field.
struct LogCtx {
    ctx: Ctx,
}

impl LogCtx {
    fn info(&self, logs: &mut Vec<String>, msg: &str) {
        logs.push(format!("INFO {}", msg));
    }
    fn infof(&self, logs: &mut Vec<String>, msg: String) {
        logs.push(format!("INFO {}", msg));
    }
    fn warnf(&self, logs: &mut Vec<String>, msg: String) {
        logs.push(format!("WARN {}", msg));
    }
}

struct RunDetails {
    ctx: LogCtx,
    cancel: CancelFunc,
    done: DoneChan,
}

struct RunnerInner {
    state: RunnerState,
    cancel_requested: bool,
    cancel_fn: Option<CancelFunc>,
    run_done: Option<DoneChan>,
    result: Option<ScheduleResult>,
    cycle_number: i64,
    logs: Vec<String>,
}

struct AsyncSchedulingRunner {
    mu: Mutex<RunnerInner>,
}

impl AsyncSchedulingRunner {
    fn try_setup_run(&self, ctx: &Ctx) -> Option<RunDetails> {
        let mut g = self.mu.lock().unwrap();

        if g.state != RunnerState::RunRequested {
            return None;
        }

        if ctx.err_is_set() {
            g.state = RunnerState::Stopped;
            return None;
        }

        g.state = RunnerState::Running;
        // context.WithCancel(ctx): the parent (Background) is never cancelled.
        let flag = Arc::new(AtomicBool::new(false));
        let run_ctx = Ctx { cancelled: Arc::clone(&flag) };
        let cancel = CancelFunc(flag);
        g.cycle_number += 1;
        let done = DoneChan::new();
        g.cancel_fn = Some(cancel.clone());
        g.run_done = Some(done.clone());
        Some(RunDetails { ctx: LogCtx { ctx: run_ctx }, cancel, done })
    }

    /// finishRun publishes the completed run's result (or drops it if Reset asked for cancellation)
    fn finish_run(&self, result: Option<SchedulerResult>, err: Option<String>, run: &RunDetails) {
        let mut g = self.mu.lock().unwrap();
        g.cancel_fn = None;
        g.run_done = None;

        if g.cancel_requested {
            g.cancel_requested = false;
            g.state = RunnerState::Idle;
            run.ctx.info(&mut g.logs, "async scheduling cycle cancelled");
        } else {
            g.result = Some(ScheduleResult { scheduler_result: result.clone(), err: err.clone() });
            g.state = RunnerState::ResultReady;
            if let Some(e) = &err {
                run.ctx.warnf(&mut g.logs, format!("async scheduling cycle completed with err {}", e));
            } else if let Some(r) = &result {
                run.ctx.infof(
                    &mut g.logs,
                    format!("async scheduling cycle completed with success in {}", duration_string(r.get_duration())),
                );
            } else {
                run.ctx.info(&mut g.logs, "async scheduling cycle completed with no result");
            }
        }

        run.cancel.call();
        run.done.close();
        drop(g);
    }

    /// Reset asks an in-flight run to be dropped.
    fn reset(&self) {
        let mut g = self.mu.lock().unwrap();
        if g.state == RunnerState::Running {
            g.cancel_requested = true;
            if let Some(c) = &g.cancel_fn {
                c.call();
            }
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let r = AsyncSchedulingRunner {
        mu: Mutex::new(RunnerInner {
            state: RunnerState::RunRequested,
            cancel_requested: false,
            cancel_fn: None,
            run_done: None,
            result: None,
            cycle_number: 0,
            logs: Vec::new(),
        }),
    };
    let background = Ctx { cancelled: Arc::new(AtomicBool::new(false)) };
    let run = r.try_setup_run(&background);
    // REVIEW: field cycleNumber is accessed under mu on 2 of 3 accesses but not at main.go:142 read in main: data race, or a deliberate unsynchronized access?
    // (Go reads r.cycleNumber here without holding mu; Rust can only reach it through the
    // mutex, so this read takes the lock briefly. No other goroutine runs at this point.)
    let cycle = r.mu.lock().unwrap().cycle_number;
    println!("run started {} cycle {}", run.is_some(), cycle);
    let run = match run {
        Some(run) => run,
        None => rescflow_rt::go_panic("runtime error: invalid memory address or nil pointer dereference"),
    };

    let mut result: Option<SchedulerResult> = None;
    let mut err: Option<String> = None;
    match mode.as_str() {
        "error" => err = Some("pool fairness overflow".to_string()),
        "noresult" => {}
        _ => result = Some(SchedulerResult { scheduled: 3, duration: 1500 * MILLISECOND }),
    }

    std::thread::scope(|s| {
        let run = &run;
        s.spawn(move || {
            run.done.recv();
        });
        if mode == "cancel" {
            r.reset();
        }
        let r = &r;
        s.spawn(move || {
            r.finish_run(result, err, run);
        });
    });

    let g = r.mu.lock().unwrap();
    println!("state {}", g.state);
    println!(
        "has result {} cancelFn nil {} runDone nil {}",
        g.result.is_some(),
        g.cancel_fn.is_none(),
        g.run_done.is_none()
    );
    if let Some(res) = &g.result {
        println!(
            "result err {} scheduled {}",
            res.err.is_some(),
            res.scheduler_result.as_ref().map_or(false, |s| s.scheduled == 3)
        );
    }
    for l in &g.logs {
        println!("log {}", l);
    }
    drop(g);
    println!("ctx cancelled {}", run.ctx.ctx.err_is_set());
    println!("returned");
}
