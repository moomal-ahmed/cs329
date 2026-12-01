// Translation of V28_upload_userdata_script (redc App.UploadUserdataScript).
// RescFlow: struct `App` is category C (plan REVIEW): `project` and `customDeploymentService`
// are read under mu in the methods but written without mu in main. Go's behaviour is kept:
// the fields live inside the Mutex, main's writes go through `get_mut` (no goroutine exists
// yet, as in Go) and carry REVIEW markers.
use rescflow_rt::DeferOwn;
use std::collections::HashMap;
use std::sync::{Arc, Mutex, OnceLock};

static MODE: OnceLock<String> = OnceLock::new();

fn mode() -> &'static str {
    MODE.get().map(|s| s.as_str()).unwrap_or("")
}

/// An operand of fmt.Sprint: strings and non-strings (here: error values).
enum Arg {
    Str(String),
    Err(String),
}

/// fmt.Sprint: a space is added between operands when neither is a string.
fn sprint(args: &[Arg]) -> String {
    let mut out = String::new();
    for (i, a) in args.iter().enumerate() {
        let is_str = matches!(a, Arg::Str(_));
        if i > 0 {
            let prev_str = matches!(args[i - 1], Arg::Str(_));
            if !is_str && !prev_str {
                out.push(' ');
            }
        }
        match a {
            Arg::Str(s) | Arg::Err(s) => out.push_str(s),
        }
    }
    out
}

// i18n stand-ins.
fn t(key: &str) -> String {
    key.to_string()
}

fn tf(key: &str, args: &[Arg]) -> String {
    format!("{}: {}", key, sprint(args))
}

/// Go's strconv.Quote for the ASCII strings this program prints.
fn go_quote(s: &str) -> String {
    let mut out = String::from("\"");
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\t' => out.push_str("\\t"),
            '\r' => out.push_str("\\r"),
            c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// filepath.Base (Unix).
fn filepath_base(path: &str) -> String {
    if path.is_empty() {
        return ".".to_string();
    }
    let trimmed = path.trim_end_matches('/');
    if trimmed.is_empty() {
        return "/".to_string();
    }
    match trimmed.rfind('/') {
        Some(i) => trimmed[i + 1..].to_string(),
        None => trimmed.to_string(),
    }
}

struct SshConfig {
    host: String,
    #[allow(dead_code)]
    user: String,
}

#[allow(dead_code)]
struct Case {
    id: String,
    host: String,
}

impl Case {
    fn get_ssh_config(&self) -> Result<SshConfig, String> {
        if self.host.is_empty() {
            return Err("case has no public ip".to_string());
        }
        Ok(SshConfig { host: self.host.clone(), user: "root".into() })
    }
}

struct Project {
    cases: HashMap<String, Case>,
}

impl Project {
    fn get_case(&self, id: &str) -> Result<&Case, String> {
        self.cases.get(id).ok_or_else(|| format!("case {} not found", id))
    }
}

struct CustomDeploymentService {
    hosts: HashMap<String, String>,
}

// sshutil stand-ins.
struct Client {
    #[allow(dead_code)]
    cfg: SshConfig,
}

fn new_client(cfg: SshConfig) -> Result<Client, String> {
    if cfg.host.starts_with("unreachable") {
        println!("ssh connect {} {}", cfg.host, false);
        return Err("dial tcp: i/o timeout".to_string());
    }
    println!("ssh connect {} {}", cfg.host, true);
    Ok(Client { cfg })
}

impl Client {
    fn new_session(&self) -> Result<Session, String> {
        if mode() == "sessfail" {
            println!("ssh session {}", false);
            return Err("administratively prohibited".to_string());
        }
        println!("ssh session {}", true);
        Ok(Session { stdin: Vec::new(), stdout: String::new(), stderr: String::new() })
    }

    fn close(&self) -> Result<(), String> {
        println!("ssh client closed");
        Ok(())
    }
}

struct Session {
    stdin: Vec<u8>,
    #[allow(dead_code)]
    stdout: String,
    stderr: String,
}

impl Session {
    fn run(&mut self, cmd: &str) -> Result<(), String> {
        let data = std::mem::take(&mut self.stdin);
        println!("ssh run {} stdin={} bytes", go_quote(cmd), data.len());
        if mode() == "runfail" {
            self.stderr.push_str("cat: /tmp: Permission denied");
            return Err("Process exited with status 1".to_string());
        }
        Ok(())
    }

    fn close(&self) -> Result<(), String> {
        println!("ssh session closed");
        Ok(())
    }
}

#[derive(Default)]
struct FileTransferResult {
    success: bool,
    error: String,
}

struct AppInner {
    project: Option<Arc<Project>>,
    custom_deployment_service: Option<Arc<CustomDeploymentService>>,
}

struct App {
    mu: Mutex<AppInner>,
}

impl App {
    fn get_deployment_ssh_config(&self, case_id: &str) -> Result<SshConfig, String> {
        let g = self.mu.lock().unwrap();
        let service = g.custom_deployment_service.clone();
        drop(g);
        let service = match service {
            Some(s) => s,
            None => rescflow_rt::go_panic("runtime error: invalid memory address or nil pointer dereference"),
        };
        match service.hosts.get(case_id) {
            None => Err(format!("deployment {} not found", case_id)),
            Some(host) => Ok(SshConfig { host: host.clone(), user: "ubuntu".into() }),
        }
    }

    /// UploadUserdataScript 上传 userdata 脚本内容到远程服务器
    fn upload_userdata_script(&self, case_id: &str, script_content: &[u8], file_name: &str) -> FileTransferResult {
        let g = self.mu.lock().unwrap();
        let project = g.project.clone();
        let service = g.custom_deployment_service.clone();
        drop(g);

        let mut result = FileTransferResult::default();

        let project = match project {
            None => {
                result.error = t("app_project_not_loaded");
                return result;
            }
            Some(p) => p,
        };

        let ssh_config: SshConfig;

        match project.get_case(case_id) {
            Ok(c) => match c.get_ssh_config() {
                Ok(cfg) => ssh_config = cfg,
                Err(err) => {
                    result.error = tf("app_ssh_config_failed", &[Arg::Err(err)]);
                    return result;
                }
            },
            Err(case_err) => {
                if service.is_some() {
                    match self.get_deployment_ssh_config(case_id) {
                        Ok(cfg) => ssh_config = cfg,
                        Err(_) => {
                            result.error = tf("app_case_or_deploy_not_found", &[Arg::Str(case_id.to_string())]);
                            return result;
                        }
                    }
                } else {
                    result.error = tf("app_case_not_found", &[Arg::Err(case_err)]);
                    return result;
                }
            }
        }

        let client = match new_client(ssh_config) {
            Ok(c) => c,
            Err(err) => {
                result.error = tf("app_ssh_connect_failed", &[Arg::Err(err)]);
                return result;
            }
        };
        // defer client.Close()
        let client = DeferOwn::new(client, |c: Client| {
            let _ = c.close();
        });

        let session = match client.new_session() {
            Ok(s) => s,
            Err(err) => {
                result.error = tf("app_ssh_session_failed", &[Arg::Err(err)]);
                return result;
            }
        };
        // defer session.Close()
        let mut session = DeferOwn::new(session, |s: Session| {
            let _ = s.close();
        });

        session.stdin = script_content.to_vec();

        let safe_file_name = filepath_base(file_name);
        let safe_file_name: String = safe_file_name
            .chars()
            .map(|c| if c.is_ascii_alphanumeric() || c == '.' || c == '_' || c == '-' { c.to_string() } else { "_".to_string() })
            .collect();
        let remote_path = format!("/tmp/{}", safe_file_name);
        let command = format!("cat > {} && chmod +x {}", remote_path, remote_path);

        session.stdout = String::new();
        session.stderr = String::new();

        let err = session.run(&command);

        if let Err(err) = err {
            let stderr_buf = session.stderr.clone();
            result.error = tf("app_ssh_upload_failed", &[Arg::Err(err), Arg::Str(" ".into()), Arg::Str(stderr_buf)]);
            return result;
        }

        result.success = true;
        result
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let path = args[1].clone();
    let _ = MODE.set(if args.len() > 2 { args[2].clone() } else { String::new() });
    let script = match std::fs::read(&path) {
        Ok(b) => b,
        Err(_) => {
            println!("input missing");
            return;
        }
    };
    let mut cases = HashMap::new();
    cases.insert("case-1".to_string(), Case { id: "case-1".into(), host: "10.0.0.5".into() });
    cases.insert("case-np".to_string(), Case { id: "case-np".into(), host: String::new() });
    cases.insert("case-un".to_string(), Case { id: "case-un".into(), host: "unreachable.example".into() });
    let mut a = App {
        mu: Mutex::new(AppInner { project: Some(Arc::new(Project { cases })), custom_deployment_service: None }),
    };
    let mut case_id = "case-1";
    let deploy_hosts = || -> HashMap<String, String> {
        let mut m = HashMap::new();
        m.insert("dep-7".to_string(), "172.16.0.9".to_string());
        m
    };
    match mode() {
        "noproject" => {
            // REVIEW: field project is accessed under mu on 2 of 3 accesses but not at main.go:222 write in main: data race, or a deliberate unsynchronized access?
            a.mu.get_mut().unwrap().project = None;
        }
        "noip" => case_id = "case-np",
        "nocase" => case_id = "case-404",
        "deploy" => {
            case_id = "dep-7";
            // REVIEW: field customDeploymentService is accessed under mu on 2 of 4 accesses but not at main.go:229 write in main; main.go:232 write in main: data race, or a deliberate unsynchronized access?
            a.mu.get_mut().unwrap().custom_deployment_service = Some(Arc::new(CustomDeploymentService { hosts: deploy_hosts() }));
        }
        "nodeploy" => {
            case_id = "dep-8";
            // (same REVIEW as above: second unlocked write of customDeploymentService, main.go:232)
            a.mu.get_mut().unwrap().custom_deployment_service = Some(Arc::new(CustomDeploymentService { hosts: deploy_hosts() }));
        }
        "connfail" => case_id = "case-un",
        _ => {}
    }
    let a = a;
    // Go passes string(script): the bytes as they are.
    // Concurrent readers of the app state while the upload runs.
    let res = std::thread::scope(|s| {
        for _ in 0..3 {
            let a = &a;
            s.spawn(move || {
                let g = a.mu.lock().unwrap();
                let _ = &g.project;
                drop(g);
            });
        }
        a.upload_userdata_script(case_id, &script, "../init script (v2).sh")
    });
    println!("success {}", res.success);
    println!("error {}", res.error);
    println!("returned");
}
