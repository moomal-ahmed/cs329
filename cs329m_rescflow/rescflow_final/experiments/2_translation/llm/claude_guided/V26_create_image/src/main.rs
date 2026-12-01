// Translation of V26_create_image (hypeman manager.CreateImage).
// RescFlow: struct `manager` is category B, plan MUTEX_INNER + LOCKED_HELPER: `images` and
// `queue` move inside `createMu`; the helpers that every caller runs with the lock held take
// the locked inner state (`&mut ManagerInner`) instead of the manager. `ociClient` is never
// accessed under the lock and stays outside.
use std::collections::{BTreeSet, HashMap};
use std::sync::Mutex;

// ---------------------------------------------------------------- sha256 (crypto/sha256)

fn sha256(data: &[u8]) -> [u8; 32] {
    const K: [u32; 64] = [
        0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5, 0xd807aa98,
        0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174, 0xe49b69c1, 0xefbe4786,
        0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da, 0x983e5152, 0xa831c66d, 0xb00327c8,
        0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967, 0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
        0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85, 0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819,
        0xd6990624, 0xf40e3585, 0x106aa070, 0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a,
        0x5b9cca4f, 0x682e6ff3, 0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7,
        0xc67178f2,
    ];
    let mut h: [u32; 8] = [
        0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
    ];
    let mut msg = data.to_vec();
    let bit_len = (data.len() as u64).wrapping_mul(8);
    msg.push(0x80);
    while msg.len() % 64 != 56 {
        msg.push(0);
    }
    msg.extend_from_slice(&bit_len.to_be_bytes());
    for chunk in msg.chunks(64) {
        let mut w = [0u32; 64];
        for i in 0..16 {
            w[i] = u32::from_be_bytes([chunk[4 * i], chunk[4 * i + 1], chunk[4 * i + 2], chunk[4 * i + 3]]);
        }
        for i in 16..64 {
            let s0 = w[i - 15].rotate_right(7) ^ w[i - 15].rotate_right(18) ^ (w[i - 15] >> 3);
            let s1 = w[i - 2].rotate_right(17) ^ w[i - 2].rotate_right(19) ^ (w[i - 2] >> 10);
            w[i] = w[i - 16].wrapping_add(s0).wrapping_add(w[i - 7]).wrapping_add(s1);
        }
        let (mut a, mut b, mut c, mut d, mut e, mut f, mut g, mut hh) = (h[0], h[1], h[2], h[3], h[4], h[5], h[6], h[7]);
        for i in 0..64 {
            let s1 = e.rotate_right(6) ^ e.rotate_right(11) ^ e.rotate_right(25);
            let ch = (e & f) ^ (!e & g);
            let t1 = hh.wrapping_add(s1).wrapping_add(ch).wrapping_add(K[i]).wrapping_add(w[i]);
            let s0 = a.rotate_right(2) ^ a.rotate_right(13) ^ a.rotate_right(22);
            let maj = (a & b) ^ (a & c) ^ (b & c);
            let t2 = s0.wrapping_add(maj);
            hh = g;
            g = f;
            f = e;
            e = d.wrapping_add(t1);
            d = c;
            c = b;
            b = a;
            a = t1.wrapping_add(t2);
        }
        h[0] = h[0].wrapping_add(a);
        h[1] = h[1].wrapping_add(b);
        h[2] = h[2].wrapping_add(c);
        h[3] = h[3].wrapping_add(d);
        h[4] = h[4].wrapping_add(e);
        h[5] = h[5].wrapping_add(f);
        h[6] = h[6].wrapping_add(g);
        h[7] = h[7].wrapping_add(hh);
    }
    let mut out = [0u8; 32];
    for i in 0..8 {
        out[4 * i..4 * i + 4].copy_from_slice(&h[i].to_be_bytes());
    }
    out
}

fn hex_encode(b: &[u8]) -> String {
    b.iter().map(|x| format!("{:02x}", x)).collect()
}

/// Go's strconv.Quote (as used by %q) for the strings this program formats.
fn go_quote(s: &str) -> String {
    let mut out = String::from("\"");
    for ch in s.chars() {
        match ch {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\t' => out.push_str("\\t"),
            '\r' => out.push_str("\\r"),
            '\x07' => out.push_str("\\a"),
            '\x08' => out.push_str("\\b"),
            '\x0c' => out.push_str("\\f"),
            '\x0b' => out.push_str("\\v"),
            c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

const ERR_INVALID_NAME: &str = "invalid image name";

#[derive(Clone, Default)]
#[allow(dead_code)]
struct AuthConfig {
    username: String,
    password: String,
    auth: String,
    identity_token: String,
    registry_token: String,
}

#[derive(Clone, Default, PartialEq, Eq)]
struct Platform {
    os: String,
    arch: String,
}

impl std::fmt::Display for Platform {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}/{}", self.os, self.arch)
    }
}

impl Platform {
    fn to_gcr(&self) -> Platform {
        self.clone()
    }
}

#[derive(Clone, Default)]
struct CreateImageRequest {
    name: String,
    tags: Vec<String>,
    platform: String,
    credentials: Option<AuthConfig>,
}

#[derive(Clone)]
struct Image {
    name: String,
    digest: String,
    status: String,
    tags: Vec<String>,
}

struct ResolvedRef {
    repo: String,
    digest: String,
}

#[derive(Default)]
struct NormalizedRef {
    repo: String,
    tag: String,
    digest: String,
}

impl NormalizedRef {
    fn is_digest(&self) -> bool {
        !self.digest.is_empty()
    }

    fn resolve_digest(&self, ins: &dyn ManifestInspector, p: Platform) -> Result<(Platform, ResolvedRef), String> {
        let (actual, digest) = ins.inspect(&self.repo, &self.digest, &p)?;
        Ok((actual, ResolvedRef { repo: self.repo.clone(), digest }))
    }

    fn resolve_for_platform(&self, ins: &dyn ManifestInspector, p: Platform) -> Result<ResolvedRef, String> {
        match ins.inspect(&self.repo, &self.tag, &p) {
            Err(e) => Err(format!("registry: {}", e)),
            Ok((_, digest)) => Ok(ResolvedRef { repo: self.repo.clone(), digest }),
        }
    }
}

/// ManifestInspector stands in for the registry client seam.
trait ManifestInspector {
    fn inspect(&self, repo: &str, reference: &str, p: &Platform) -> Result<(Platform, String), String>;
}

struct FakeOCIClient;

impl ManifestInspector for FakeOCIClient {
    fn inspect(&self, repo: &str, reference: &str, p: &Platform) -> Result<(Platform, String), String> {
        if repo.contains("missing") {
            return Err("MANIFEST_UNKNOWN".to_string());
        }
        if reference.starts_with("sha256:") {
            return Ok((Platform { os: "linux".into(), arch: "amd64".into() }, reference.to_string()));
        }
        let sum = sha256(format!("{}:{}@{}", repo, reference, p).as_bytes());
        Ok((p.clone(), format!("sha256:{}", hex_encode(&sum[..6]))))
    }
}

struct CredentialedManifestInspector<'a> {
    client: &'a dyn ManifestInspector,
    credentials: AuthConfig,
}

impl ManifestInspector for CredentialedManifestInspector<'_> {
    fn inspect(&self, repo: &str, reference: &str, p: &Platform) -> Result<(Platform, String), String> {
        if self.credentials.username.is_empty() {
            return Err("UNAUTHORIZED".to_string());
        }
        self.client.inspect(repo, reference, p)
    }
}

fn contains_any(s: &str, chars: &str) -> bool {
    s.chars().any(|c| chars.contains(c))
}

fn parse_normalized_ref(name: &str) -> Result<NormalizedRef, String> {
    if name.is_empty() || contains_any(name, " \t") || name.to_lowercase() != name {
        return Err(format!("could not parse reference {}", go_quote(name)));
    }
    if let Some((repo, digest)) = name.split_once('@') {
        return Ok(NormalizedRef { repo: normalize_repo(repo), digest: digest.to_string(), ..Default::default() });
    }
    let (mut repo, mut tag) = (name.to_string(), "latest".to_string());
    let colon = name.rfind(':').map(|i| i as isize).unwrap_or(-1);
    let slash = name.rfind('/').map(|i| i as isize).unwrap_or(-1);
    if colon > slash {
        let i = colon as usize;
        repo = name[..i].to_string();
        tag = name[i + 1..].to_string();
    }
    Ok(NormalizedRef { repo: normalize_repo(&repo), tag, ..Default::default() })
}

fn normalize_repo(repo: &str) -> String {
    let mut repo = repo.to_string();
    if !repo.contains('/') {
        repo = format!("library/{}", repo);
    }
    if !repo.split('/').next().unwrap_or("").contains('.') {
        repo = format!("docker.io/{}", repo);
    }
    repo
}

fn validate_tags(tags: &[String]) -> Result<(), String> {
    let mut seen: HashMap<&str, bool> = HashMap::new();
    for t in tags {
        if t.is_empty() || t.len() > 128 || contains_any(t, "/: ") {
            return Err(format!("invalid tag {}", go_quote(t)));
        }
        if seen.get(t.as_str()).copied().unwrap_or(false) {
            return Err(format!("duplicate tag {}", go_quote(t)));
        }
        seen.insert(t.as_str(), true);
    }
    Ok(())
}

fn go_trim_space(s: &str) -> &str {
    s.trim_matches(|c: char| c.is_whitespace())
}

fn resolve_request_platform(s: &str) -> Result<Platform, String> {
    if go_trim_space(s).is_empty() {
        return Ok(Platform { os: "linux".into(), arch: "amd64".into() });
    }
    let t = go_trim_space(s);
    match t.split_once('/') {
        Some((os_name, arch)) if !os_name.is_empty() && !arch.is_empty() => {
            Ok(Platform { os: os_name.to_string(), arch: arch.to_string() })
        }
        _ => Err(format!("invalid platform {}", go_quote(s))),
    }
}

fn check_machine_platform_host(p: &Platform) -> Result<(), String> {
    if p.os != "linux" {
        return Err(format!("platform {} cannot run on this host", p));
    }
    Ok(())
}

fn validate_digest_platform(requested: &str, want: &Platform, actual: &Platform) -> Result<(), String> {
    if !go_trim_space(requested).is_empty() && want != actual {
        return Err(format!("digest is {}, requested {}", actual, want));
    }
    Ok(())
}

fn credentials_present(c: &Option<AuthConfig>) -> bool {
    match c {
        None => false,
        Some(c) => {
            !c.username.is_empty()
                || !c.password.is_empty()
                || !c.auth.is_empty()
                || !c.identity_token.is_empty()
                || !c.registry_token.is_empty()
        }
    }
}

fn clone_credentials(c: &Option<AuthConfig>) -> Option<AuthConfig> {
    if !credentials_present(c) {
        return None;
    }
    c.clone()
}

fn merge_tags(a: &[String], b: &[String]) -> Vec<String> {
    let set: BTreeSet<String> = a.iter().chain(b.iter()).cloned().collect();
    set.into_iter().collect()
}

/// State guarded by createMu (MUTEX_INNER).
struct ManagerInner {
    images: HashMap<String, Image>, // keyed by digest
    queue: Vec<String>,
}

// LOCKED_HELPER: these run with createMu held by every caller, so they take the locked state.
impl ManagerInner {
    fn check_cached_machine_platform(&self, r: &ResolvedRef, platform: &Platform) -> Result<(), String> {
        if let Some(img) = self.images.get(&r.digest) {
            if img.status == "failed" {
                return Err(format!("cached image for {} failed previously", platform));
            }
        }
        Ok(())
    }

    fn reuse_existing_image(
        &mut self,
        r: &ResolvedRef,
        _creds: &Option<AuthConfig>,
        tags: &[String],
    ) -> (Option<Image>, bool, Result<(), String>) {
        let img = match self.images.get_mut(&r.digest) {
            None => return (None, false, Ok(())),
            Some(img) => img,
        };
        img.tags = merge_tags(&img.tags, tags);
        (Some(img.clone()), true, Ok(()))
    }

    fn create_and_queue_image(&mut self, r: &ResolvedRef, req: &CreateImageRequest, _platform: &Platform) -> Result<Image, String> {
        let img = Image {
            name: r.repo.clone(),
            digest: r.digest.clone(),
            status: "pending".to_string(),
            tags: merge_tags(&[], &req.tags),
        };
        self.images.insert(r.digest.clone(), img.clone());
        self.queue.push(r.digest.clone());
        Ok(img)
    }
}

struct Manager {
    oci_client: FakeOCIClient,
    create_mu: Mutex<ManagerInner>,
}

impl Manager {
    fn create_image(&self, mut req: CreateImageRequest) -> Result<Image, String> {
        req.credentials = clone_credentials(&req.credentials);
        validate_tags(&req.tags)?;

        // Validate the requested platform up front so typos fail fast before any
        // registry round-trip.
        let platform = resolve_request_platform(&req.platform)?;
        check_machine_platform_host(&platform)?;

        // Parse and normalize
        let normalized = match parse_normalized_ref(&req.name) {
            Ok(n) => n,
            Err(e) => return Err(format!("{}: {}", ERR_INVALID_NAME, e)),
        };

        // Resolve to get digest (validates existence). Go derives a 5s timeout context here
        // and defers its cancel; the stand-in inspector never blocks, so no context is modeled.
        let cred_ins;
        let inspector: &dyn ManifestInspector = match &req.credentials {
            Some(c) => {
                cred_ins = CredentialedManifestInspector { client: &self.oci_client, credentials: c.clone() };
                &cred_ins
            }
            None => &self.oci_client,
        };

        let r: ResolvedRef;
        if normalized.is_digest() {
            let (actual, rr) = match normalized.resolve_digest(inspector, platform.to_gcr()) {
                Ok(x) => x,
                Err(e) => return Err(format!("resolve digest manifest: {}", e)),
            };
            r = rr;
            validate_digest_platform(&req.platform, &platform, &actual)?;
            check_machine_platform_host(&actual)?;
        } else {
            r = match normalized.resolve_for_platform(inspector, platform.to_gcr()) {
                Ok(rr) => rr,
                Err(e) => return Err(format!("resolve manifest for platform {}: {}", platform, e)),
            };
        }

        let mut g = self.create_mu.lock().unwrap();

        if !go_trim_space(&req.platform).is_empty() {
            g.check_cached_machine_platform(&r, &platform)?;
        }
        let (img, found, err) = g.reuse_existing_image(&r, &req.credentials, &req.tags);
        if found || err.is_err() {
            return match err {
                Err(e) => Err(e),
                Ok(()) => Ok(img.expect("found image")),
            };
        }
        g.create_and_queue_image(&r, &req, &platform)
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let m = Manager {
        oci_client: FakeOCIClient,
        create_mu: Mutex::new(ManagerInner { images: HashMap::new(), queue: Vec::new() }),
    };
    let mut req = CreateImageRequest { name: "nginx:1.27".into(), tags: vec!["web".into()], ..Default::default() };
    match mode.as_str() {
        "badtag" => req.tags = vec!["web".into(), "web".into()],
        "badplatform" => req.platform = "linux".into(),
        "darwin" => req.platform = "darwin/arm64".into(),
        "badname" => req.name = "Nginx Latest".into(),
        "missing" => req.name = "missing/app:1".into(),
        "digest" => {
            req.name = "alpine@sha256:abc123".into();
            req.platform = "linux/arm64".into();
        }
        "creds" => req.credentials = Some(AuthConfig { password: "only-password".into(), ..Default::default() }),
        _ => {}
    }
    // Concurrent creates of the same image must yield one queued build.
    let results: Vec<Result<Image, String>> = std::thread::scope(|s| {
        let hs: Vec<_> = (0..3)
            .map(|i| {
                let (m, req, mode) = (&m, &req, &mode);
                s.spawn(move || {
                    let mut r = req.clone();
                    let mut tags = req.tags.clone();
                    tags.push(format!("t{}", i));
                    r.tags = tags;
                    if mode == "badtag" {
                        r.tags = req.tags.clone();
                    }
                    m.create_image(r)
                })
            })
            .collect();
        hs.into_iter().map(|h| h.join().unwrap()).collect()
    });
    for (i, res) in results.iter().enumerate() {
        match res {
            Err(e) => println!("create {} err {}", i, e),
            Ok(img) => println!("create {} ok {} {}", i, img.name, img.digest),
        }
    }
    let g = m.create_mu.lock().unwrap();
    println!("queued {} images {}", g.queue.len(), g.images.len());
    for d in &g.queue {
        let img = &g.images[d];
        println!("image {} {} {}", img.name, img.status, img.tags.join(","));
    }
    drop(g);
    println!("returned");
}
