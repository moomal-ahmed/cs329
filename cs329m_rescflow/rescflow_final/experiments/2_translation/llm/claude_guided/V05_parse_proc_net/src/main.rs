// Translation of V05_parse_proc_net (adapted from karol-broda/snitch collector_linux.go).
// RescFlow: resource `file` is category A, plan OWNED_GUARD.

use rescflow_rt::{go, Defer, DeferClose};
use std::collections::HashMap;
use std::fs::File;

#[derive(Default)]
#[allow(dead_code)]
struct Connection {
    proto: String,
    ip_version: String,
    state: String,
    laddr: String,
    lport: i64,
    raddr: String,
    rport: i64,
    inode: i64,
    pid: i64,
    process: String,
    cmdline: String,
    cwd: String,
    uid: i64,
    user: String,
    interface: String,
}

#[allow(dead_code)]
struct ProcessInfo {
    pid: i64,
    command: String,
    cmdline: String,
    cwd: String,
    uid: i64,
    user: String,
}

/// errutil.Close stand-in: close and ignore (but report) the error.
fn close_quiet(f: File, name: &str) {
    let err = rescflow_rt::close(f);
    println!("close {} {}", base(name), err.is_ok());
}

/// `strconv.ParseInt(s, base, bits)` (explicit base: no prefix, no underscores).
fn parse_int(s: &str, radix: u32, bits: u32) -> Result<i64, ()> {
    let v = i64::from_str_radix(s, radix).map_err(|_| ())?;
    if bits < 64 {
        let lim = 1i64 << (bits - 1);
        if v < -lim || v >= lim {
            return Err(());
        }
    }
    Ok(v)
}

fn parse_proc_net(path: &str, proto: &str, ip_version: i64, inode_map: &HashMap<i64, ProcessInfo>) -> (Vec<Connection>, bool) {
    let opened = File::open(path);
    println!("open {} {}", base(path), opened.is_ok());
    let file = match opened {
        Ok(f) => f,
        Err(_) => return (Vec::new(), true),
    };
    // defer closeQuiet(file): the argument is fixed at registration; the guard owns the file.
    let name = path.to_string();
    let file = DeferClose::with(file, move |f: File| close_quiet(f, &name));

    let mut connections: Vec<Connection> = Vec::new();
    let mut scanner = go::new_scanner(Some(&*file));

    scanner.scan();

    while scanner.scan() {
        let text = scanner.text();
        let line = text.trim_matches(go_is_space);
        if line.is_empty() {
            continue;
        }

        let fields: Vec<&str> = line.split(go_is_space).filter(|s| !s.is_empty()).collect();
        if fields.len() < 10 {
            continue;
        }

        let (local_addr, local_port) = match parse_hex_addr(fields[1]) {
            Ok(v) => v,
            Err(_) => continue,
        };

        let (remote_addr, remote_port) = match parse_hex_addr(fields[2]) {
            Ok(v) => v,
            Err(_) => continue,
        };

        let state_hex = fields[3];
        let mut state = parse_state(state_hex, proto);

        let inode = parse_int(fields[9], 10, 64).unwrap_or(0);

        // refine udp state: if unconnected and remote is wildcard, it's listening
        if proto.starts_with("udp") && state == "UNCONNECTED" && remote_addr == "*" && remote_port == 0 {
            state = "LISTEN".to_string();
        }

        let mut conn = Connection {
            proto: proto.to_string(),
            ip_version: format!("IPv{}", ip_version),
            state,
            laddr: local_addr.clone(),
            lport: local_port,
            raddr: remote_addr,
            rport: remote_port,
            inode,
            ..Default::default()
        };

        if let Some(proc_info) = inode_map.get(&inode) {
            conn.pid = proc_info.pid;
            conn.process = proc_info.command.clone();
            conn.cmdline = proc_info.cmdline.clone();
            conn.cwd = proc_info.cwd.clone();
            conn.uid = proc_info.uid;
            conn.user = proc_info.user.clone();
        }

        conn.interface = guess_network_interface(&local_addr);

        connections.push(conn);
    }

    let err = scanner.err().is_some();
    (connections, err)
}

fn parse_state(hex_state: &str, proto: &str) -> String {
    let state = match parse_int(hex_state, 16, 32) {
        Ok(v) => v,
        Err(_) => return String::new(),
    };

    let tcp_states: HashMap<i64, &str> = [
        (0x01, "ESTABLISHED"),
        (0x02, "SYN_SENT"),
        (0x03, "SYN_RECV"),
        (0x04, "FIN_WAIT1"),
        (0x05, "FIN_WAIT2"),
        (0x06, "TIME_WAIT"),
        (0x07, "CLOSE"),
        (0x08, "CLOSE_WAIT"),
        (0x09, "LAST_ACK"),
        (0x0A, "LISTEN"),
        (0x0B, "CLOSING"),
    ]
    .into_iter()
    .collect();

    if proto.starts_with("tcp") {
        return tcp_states.get(&state).map(|s| s.to_string()).unwrap_or_default();
    }

    let udp_states: HashMap<i64, &str> = [(0x01, "ESTABLISHED"), (0x07, "UNCONNECTED")].into_iter().collect();

    udp_states.get(&state).map(|s| s.to_string()).unwrap_or_default()
}

/// Byte slice `s[a:b]` as Go takes it.
fn sub(s: &str, a: usize, b: usize) -> String {
    String::from_utf8_lossy(&s.as_bytes()[a..b]).into_owned()
}

fn parse_hex_addr(hex_addr: &str) -> Result<(String, i64), String> {
    let parts: Vec<&str> = hex_addr.split(':').collect();
    if parts.len() != 2 {
        return Err("invalid address format".to_string());
    }

    let hex_ip = parts[0];

    let port = parse_int(parts[1], 16, 32).map_err(|_| "invalid port".to_string())?;

    if hex_ip.len() == 8 {
        let ip1 = parse_int(&sub(hex_ip, 6, 8), 16, 32).unwrap_or(0);
        let ip2 = parse_int(&sub(hex_ip, 4, 6), 16, 32).unwrap_or(0);
        let ip3 = parse_int(&sub(hex_ip, 2, 4), 16, 32).unwrap_or(0);
        let ip4 = parse_int(&sub(hex_ip, 0, 2), 16, 32).unwrap_or(0);
        let mut addr = format!("{}.{}.{}.{}", ip1, ip2, ip3, ip4);

        if addr == "0.0.0.0" {
            addr = "*".to_string();
        }

        return Ok((addr, port));
    } else if hex_ip.len() == 32 {
        let mut ipv6_parts: Vec<String> = Vec::new();
        let mut i = 0;
        while i < 32 {
            let word = sub(hex_ip, i, i + 8);
            let p1 = format!("{}{}{}{}", sub(&word, 6, 8), sub(&word, 4, 6), sub(&word, 2, 4), sub(&word, 0, 2));
            ipv6_parts.push(p1);
            i += 8;
        }

        let full_addr = ipv6_parts.join("");
        let mut formatted: Vec<String> = Vec::new();
        let mut i = 0;
        while i < full_addr.len() {
            formatted.push(sub(&full_addr, i, (i + 4).min(full_addr.len())));
            i += 4;
        }
        let mut addr = formatted.join(":");

        addr = simplify_ipv6(&addr);

        if addr == "::" || addr == "0:0:0:0:0:0:0:0" {
            addr = "*".to_string();
        }

        return Ok((addr, port));
    }

    Err("unsupported address format".to_string())
}

/// simplifyIPv6 stand-in: strip leading zeros of each group and collapse an all-zero address.
fn simplify_ipv6(addr: &str) -> String {
    let mut groups: Vec<String> = addr.split(':').map(|s| s.to_string()).collect();
    let mut all_zero = true;
    for g in groups.iter_mut() {
        let mut t = g.to_lowercase().trim_start_matches('0').to_string();
        if t.is_empty() {
            t = "0".to_string();
        } else {
            all_zero = false;
        }
        *g = t;
    }
    if all_zero {
        return "::".to_string();
    }
    groups.join(":")
}

/// guessNetworkInterface stand-in.
fn guess_network_interface(addr: &str) -> String {
    if addr == "*" {
        String::new()
    } else if addr.starts_with("127.") || addr == "0:0:0:0:0:0:0:1" {
        "lo".to_string()
    } else {
        "eth0".to_string()
    }
}

const TCP_TABLE: &str = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0CEA 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 4242 1
   1: 0F02000A:D2B4 2E01A8C0:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 5151 1
   2: short line
   3: ZZZZ:0050 00000000:0000 0A 00000000:00000000 00:00000000 00000000  0        0 99 1

";

const UDP6_TABLE: &str = "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:0035 00000000000000000000000000000000:0000 07 00000000:00000000 00:00000000 00000000   101        0 7777 2
   1: 00000000000000000000000001000000:1F90 00000000000000000000000001000000:A000 01 00000000:00000000 00:00000000 00000000   101        0 8888 2
";

fn real_main() {
    let argv = go::args();
    if argv.len() < 2 {
        go::panic("pass input file path".to_string());
    }
    let path = argv[1].clone();
    let mode = if argv.len() > 2 { argv[2].clone() } else { String::new() };
    let (mut table, mut proto, mut ver) = (TCP_TABLE, "tcp", 4);
    if mode == "udp6" {
        (table, proto, ver) = (UDP6_TABLE, "udp6", 6);
    }
    let mut net_file = format!("{}.net", path);
    let _ = write_file(&net_file, table.as_bytes(), 0o644);
    let nf = net_file.clone(); // defer os.Remove(netFile): argument fixed now
    let _remove = Defer::new(move || {
        let _ = go::remove(&nf);
    });
    if mode == "missing" {
        net_file.push_str(".missing");
    }
    let mut inode_map: HashMap<i64, ProcessInfo> = HashMap::new();
    inode_map.insert(
        4242,
        ProcessInfo {
            pid: 10,
            command: "redis".into(),
            cmdline: "redis-server".into(),
            cwd: "/srv".into(),
            uid: 1000,
            user: "app".into(),
        },
    );
    inode_map.insert(
        7777,
        ProcessInfo { pid: 20, command: "dnsd".into(), cmdline: String::new(), cwd: String::new(), uid: 101, user: "dns".into() },
    );
    let (conns, err) = parse_proc_net(&net_file, proto, ver, &inode_map);
    println!("parsed {} err {}", conns.len(), err);
    for c in &conns {
        println!(
            "{} {} {} {}:{} -> {}:{} inode={} pid={} proc={} user={} if={}",
            c.proto,
            c.ip_version,
            c.state,
            c.laddr,
            c.lport,
            c.raddr,
            c.rport,
            c.inode,
            c.pid,
            go_quote(c.process.as_bytes()),
            go_quote(c.user.as_bytes()),
            go_quote(c.interface.as_bytes())
        );
    }
    println!("returned");
}

fn main() {
    go::main(real_main);
}

// ------------------------------------------------------------------ Go library helpers

/// The text Go prints for a syscall errno (`syscall.Errno.Error()`): the C strerror text with
/// a lowercase first letter, without Rust's " (os error N)" suffix.
#[allow(dead_code)]
fn errno_text(e: &std::io::Error) -> String {
    let s = e.to_string();
    let s = match s.rfind(" (os error ") {
        Some(i) if e.raw_os_error().is_some() => s[..i].to_string(),
        _ => s,
    };
    let mut c = s.chars();
    match c.next() {
        Some(f) => f.to_lowercase().collect::<String>() + c.as_str(),
        None => s,
    }
}

/// Go's `*PathError` text: "op path: errno".
#[allow(dead_code)]
fn path_err(op: &str, path: &str, e: &std::io::Error) -> String {
    format!("{} {}: {}", op, path, errno_text(e))
}

/// `filepath.Clean`
#[allow(dead_code)]
fn clean(p: &str) -> String {
    if p.is_empty() {
        return ".".to_string();
    }
    let rooted = p.starts_with('/');
    let mut out: Vec<&str> = Vec::new();
    for comp in p.split('/') {
        match comp {
            "" | "." => {}
            ".." => {
                if let Some(l) = out.last() {
                    if *l != ".." {
                        out.pop();
                        continue;
                    }
                }
                if !rooted {
                    out.push("..");
                }
            }
            c => out.push(c),
        }
    }
    let s = out.join("/");
    if rooted {
        format!("/{}", s)
    } else if s.is_empty() {
        ".".to_string()
    } else {
        s
    }
}

/// `filepath.Join`
#[allow(dead_code)]
fn join(elems: &[&str]) -> String {
    let parts: Vec<&str> = elems.iter().copied().filter(|e| !e.is_empty()).collect();
    if parts.is_empty() {
        return String::new();
    }
    clean(&parts.join("/"))
}

/// `filepath.Dir`
#[allow(dead_code)]
fn dir_of(p: &str) -> String {
    match p.rfind('/') {
        Some(i) => clean(&p[..i + 1]),
        None => ".".to_string(),
    }
}

/// `filepath.Base`
#[allow(dead_code)]
fn base(p: &str) -> String {
    if p.is_empty() {
        return ".".to_string();
    }
    let t = p.trim_end_matches('/');
    if t.is_empty() {
        return "/".to_string();
    }
    match t.rfind('/') {
        Some(i) => t[i + 1..].to_string(),
        None => t.to_string(),
    }
}

/// `os.WriteFile(path, data, perm)`: open (create, truncate), write, close.
#[allow(dead_code)]
fn write_file(p: &str, data: &[u8], perm: u32) -> std::io::Result<()> {
    use std::io::Write;
    use std::os::unix::fs::OpenOptionsExt;
    let mut f = std::fs::OpenOptions::new().write(true).create(true).truncate(true).mode(perm).open(p)?;
    let w = f.write_all(data);
    let c = rescflow_rt::close(f);
    w.and(c)
}

/// `os.MkdirAll(path, perm)`, following Go's algorithm so that the error names the same path.
#[allow(dead_code)]
fn mkdir_all(path: &str, perm: u32) -> Result<(), String> {
    use std::os::unix::fs::DirBuilderExt;
    if let Ok(m) = std::fs::metadata(path) {
        if m.is_dir() {
            return Ok(());
        }
        return Err(format!("mkdir {}: not a directory", path));
    }
    let b = path.as_bytes();
    let mut i = b.len();
    while i > 0 && b[i - 1] == b'/' {
        i -= 1;
    }
    let mut j = i;
    while j > 0 && b[j - 1] != b'/' {
        j -= 1;
    }
    if j > 1 {
        mkdir_all(&path[..j - 1], perm)?;
    }
    match std::fs::DirBuilder::new().mode(perm).create(path) {
        Ok(()) => Ok(()),
        Err(e) => {
            if let Ok(m) = std::fs::symlink_metadata(path) {
                if m.is_dir() {
                    return Ok(());
                }
            }
            Err(path_err("mkdir", path, &e))
        }
    }
}

/// `os.RemoveAll(path)` (result ignored by every caller here).
#[allow(dead_code)]
fn remove_all(path: &str) {
    match std::fs::symlink_metadata(path) {
        Ok(m) if m.is_dir() => {
            let _ = std::fs::remove_dir_all(path);
        }
        Ok(_) => {
            let _ = std::fs::remove_file(path);
        }
        Err(_) => {}
    }
}

/// `os.ReadDir(dir)`: entry names sorted by name; an error yields no entries.
#[allow(dead_code)]
fn read_dir_names(dir: &str) -> Vec<String> {
    let mut names: Vec<String> = match std::fs::read_dir(dir) {
        Ok(rd) => rd.filter_map(|e| e.ok()).map(|e| e.file_name().to_string_lossy().into_owned()).collect(),
        Err(_) => Vec::new(),
    };
    names.sort();
    names
}

/// Go's `unicode.IsPrint`, approximated for non-ASCII (control and format characters are
/// not printable).
#[allow(dead_code)]
fn go_is_print(c: char) -> bool {
    let u = c as u32;
    if u < 0x80 {
        return (0x20..0x7f).contains(&u);
    }
    if c.is_control() || (c.is_whitespace() && u != 0x20) {
        return false;
    }
    !matches!(u, 0xAD | 0x600..=0x605 | 0x61C | 0x6DD | 0x70F | 0x180E | 0x200B..=0x200F | 0x2028..=0x202E
        | 0x2060..=0x206F | 0xD800..=0xDFFF | 0xE000..=0xF8FF | 0xFEFF | 0xFFF9..=0xFFFB | 0xFFFE | 0xFFFF)
}

/// `strconv.Quote` (Go's `%q` of a string), over raw bytes so invalid UTF-8 becomes `\xNN`.
#[allow(dead_code)]
fn go_quote(b: &[u8]) -> String {
    let mut out = String::from("\"");
    let mut rest = b;
    while !rest.is_empty() {
        let (c, n) = match std::str::from_utf8(rest) {
            Ok(s) => {
                let c = s.chars().next().unwrap();
                (Some(c), c.len_utf8())
            }
            Err(e) if e.valid_up_to() > 0 => {
                let s = std::str::from_utf8(&rest[..e.valid_up_to()]).unwrap();
                let c = s.chars().next().unwrap();
                (Some(c), c.len_utf8())
            }
            Err(_) => (None, 1),
        };
        match c {
            None => out.push_str(&format!("\\x{:02x}", rest[0])),
            Some(c) => match c {
                '"' => out.push_str("\\\""),
                '\\' => out.push_str("\\\\"),
                '\u{7}' => out.push_str("\\a"),
                '\u{8}' => out.push_str("\\b"),
                '\u{c}' => out.push_str("\\f"),
                '\n' => out.push_str("\\n"),
                '\r' => out.push_str("\\r"),
                '\t' => out.push_str("\\t"),
                '\u{b}' => out.push_str("\\v"),
                c if go_is_print(c) => out.push(c),
                c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
                c if (c as u32) < 0x10000 => out.push_str(&format!("\\u{:04x}", c as u32)),
                c => out.push_str(&format!("\\U{:08x}", c as u32)),
            },
        }
        rest = &rest[n..];
    }
    out.push('"');
    out
}

/// Go's `unicode.IsSpace`.
#[allow(dead_code)]
fn go_is_space(c: char) -> bool {
    matches!(c, '\t' | '\n' | '\u{b}' | '\u{c}' | '\r' | ' ' | '\u{85}' | '\u{a0}') || ((c as u32) > 0xff && c.is_whitespace())
}

/// `strings.TrimSpace` over raw bytes.
#[allow(dead_code)]
fn trim_space(b: &[u8]) -> &[u8] {
    match std::str::from_utf8(b) {
        Ok(s) => s.trim_matches(go_is_space).as_bytes(),
        Err(_) => {
            let is_sp = |x: &u8| matches!(*x, b'\t' | b'\n' | 0x0b | 0x0c | b'\r' | b' ');
            let mut s = 0;
            let mut e = b.len();
            while s < e && is_sp(&b[s]) {
                s += 1;
            }
            while e > s && is_sp(&b[e - 1]) {
                e -= 1;
            }
            &b[s..e]
        }
    }
}

/// `os.CreateTemp(dir, pattern)`: O_RDWR|O_CREATE|O_EXCL, mode 0600, random part in place of
/// the last "*", retried while the name exists.
#[allow(dead_code)]
fn create_temp(dir: &str, pattern: &str) -> Result<(std::fs::File, String), String> {
    use std::os::unix::fs::OpenOptionsExt;
    let dir = if dir.is_empty() { std::env::temp_dir().to_string_lossy().into_owned() } else { dir.to_string() };
    let (prefix, suffix) = match pattern.rfind('*') {
        Some(i) => (&pattern[..i], &pattern[i + 1..]),
        None => (pattern, ""),
    };
    let jp = |name: String| if dir.ends_with('/') { format!("{}{}", dir, name) } else { format!("{}/{}", dir, name) };
    let mut seed = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_nanos() as u64).unwrap_or(1)
        ^ ((std::process::id() as u64) << 32);
    let mut tries = 0;
    loop {
        seed = seed.wrapping_mul(6364136223846793005).wrapping_add(1442695040888963407);
        let r = (seed >> 32) as u32;
        let name = jp(format!("{}{}{}", prefix, r, suffix));
        match std::fs::OpenOptions::new().read(true).write(true).create_new(true).mode(0o600).open(&name) {
            Ok(f) => return Ok((f, name)),
            Err(e) => {
                tries += 1;
                if e.kind() == std::io::ErrorKind::AlreadyExists && tries < 10000 {
                    continue;
                }
                return Err(path_err("createtemp", &jp(format!("{}*{}", prefix, suffix)), &e));
            }
        }
    }
}
