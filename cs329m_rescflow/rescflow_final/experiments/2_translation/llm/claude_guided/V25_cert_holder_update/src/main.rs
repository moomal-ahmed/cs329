// Translation of V25_cert_holder_update (liqo certificateHolder.update / getClientCertificate).
// RescFlow: struct `certificateHolder` is category C (plan REVIEW): `cert` is guarded,
// `config` is never accessed under the lock, `transports` is read under the lock in update but
// without it in main. Struct `transport` is category C: `closed` is read without the lock in main.
// Go's behaviour is kept; REVIEW markers sit at the unlocked reads.
use std::sync::{Arc, Mutex, RwLock};

#[derive(Clone)]
struct Certificate {
    certificate: Vec<Vec<u8>>,
}

/// x509KeyPair stands in for tls.X509KeyPair: the cert is "CERT:<body>", the key
/// "KEY:<body>", and they match when the bodies are equal.
fn x509_key_pair(cert_data: &[u8], key_data: &[u8]) -> Result<Certificate, String> {
    let cs = String::from_utf8_lossy(cert_data).into_owned();
    let ks = String::from_utf8_lossy(key_data).into_owned();
    let c = cs.strip_prefix("CERT:");
    let k = ks.strip_prefix("KEY:");
    let (c, k) = match (c, k) {
        (Some(c), Some(k)) => (c, k),
        _ => return Err("tls: failed to find any PEM data".to_string()),
    };
    if c != k {
        return Err("tls: private key does not match public key".to_string());
    }
    Ok(Certificate { certificate: vec![c.as_bytes().to_vec()] })
}

struct RestConfig {
    cert_data: Vec<u8>,
    key_data: Vec<u8>,
}

struct TransportInner {
    closed: i64,
}

struct Transport {
    mu: Mutex<TransportInner>,
}

impl Transport {
    fn new() -> Self {
        Transport { mu: Mutex::new(TransportInner { closed: 0 }) }
    }
    fn close_idle_connections(&self) {
        let mut g = self.mu.lock().unwrap();
        g.closed += 1;
        drop(g);
    }
}

struct HolderInner {
    cert: Option<Arc<Certificate>>,
}

/// certificateHolder holds a TLS certificate that can be updated atomically.
struct CertificateHolder {
    mu: RwLock<HolderInner>,
    // Go reads and writes h.config (and its fields) without holding mu. Rust cannot write
    // shared data without synchronisation, so the config carries its own mutex; each access
    // below happens at the same point Go performs it (after mu is released).
    config: Arc<Mutex<RestConfig>>,
    // Never written after construction; Go reads it under mu in update and without mu in main.
    transports: Vec<Arc<Transport>>,
}

impl CertificateHolder {
    /// getClientCertificate returns the current certificate for TLS client authentication.
    fn get_client_certificate(&self) -> Result<Arc<Certificate>, String> {
        let g = self.mu.read().unwrap();
        match &g.cert {
            None => Err("no client certificate available".to_string()),
            Some(c) => Ok(Arc::clone(c)),
        }
    }

    /// update replaces the current certificate and closes idle connections to force
    /// new TLS handshakes with the updated certificate. It is a no-op if the
    /// certificate has not changed.
    fn update(&self, cert_data: &[u8], key_data: &[u8]) -> Result<(), String> {
        let cert = match x509_key_pair(cert_data, key_data) {
            Ok(c) => c,
            Err(e) => return Err(format!("failed to parse updated certificate: {}", e)),
        };

        let mut g = self.mu.write().unwrap();
        if let Some(cur) = &g.cert {
            if !cur.certificate.is_empty() && !cert.certificate.is_empty() && cur.certificate[0] == cert.certificate[0] {
                drop(g);
                return Ok(());
            }
        }
        g.cert = Some(Arc::new(cert));
        let transports: Vec<Arc<Transport>> = self.transports.clone();
        drop(g);

        // Update the rest.Config's cert data so that SPDY/exec connections
        // (which read TLSClientConfig directly) also pick up the renewed certificate.
        {
            let mut cfg = self.config.lock().unwrap();
            cfg.cert_data = cert_data.to_vec();
            cfg.key_data = key_data.to_vec();
        }

        // Close idle connections on all transports to force new TLS handshakes.
        for t in &transports {
            t.close_idle_connections();
        }

        println!("Updated remote cluster client certificate");
        Ok(())
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let cfg = RestConfig { cert_data: b"CERT:v1".to_vec(), key_data: b"KEY:v1".to_vec() };
    let initial = x509_key_pair(&cfg.cert_data, &cfg.key_data).unwrap_or(Certificate { certificate: vec![] });
    let h = CertificateHolder {
        mu: RwLock::new(HolderInner { cert: Some(Arc::new(initial)) }),
        config: Arc::new(Mutex::new(cfg)),
        transports: vec![Arc::new(Transport::new()), Arc::new(Transport::new())],
    };

    println!("same cert err {}", h.update(b"CERT:v1", b"KEY:v1").is_err());
    println!("bad pair err {}", h.update(b"CERT:v2", b"KEY:other").is_err());
    println!("rotate err {}", h.update(b"CERT:v2", b"KEY:v2").is_err());

    if mode == "concurrent" {
        // Several secret-watch events deliver the same renewed certificate at once.
        // Exactly one call wins the cert swap, so the printed output is deterministic,
        // but the config writes happen after the lock is released.
        let mut errs: Vec<bool> = std::thread::scope(|s| {
            let hs: Vec<_> = (0..4)
                .map(|_| {
                    let h = &h;
                    s.spawn(move || h.update(b"CERT:v3", b"KEY:v3").is_err())
                })
                .collect();
            // Readers fetch the certificate concurrently with the updates.
            for _ in 0..2 {
                let h = &h;
                s.spawn(move || {
                    let _ = h.get_client_certificate();
                });
            }
            hs.into_iter().map(|j| j.join().unwrap()).collect()
        });
        errs.sort_by_key(|&e| e);
        let parts: Vec<String> = errs.iter().map(|b| b.to_string()).collect();
        println!("concurrent errs [{}]", parts.join(" "));
    }

    let (c, err) = match h.get_client_certificate() {
        Ok(c) => (Some(c), false),
        Err(_) => (None, true),
    };
    let c = match c {
        Some(c) => c,
        None => rescflow_rt::go_panic("runtime error: invalid memory address or nil pointer dereference"),
    };
    println!("current {} {}", String::from_utf8_lossy(&c.certificate[0]), err);
    {
        let cfg = h.config.lock().unwrap();
        println!("config {} {}", String::from_utf8_lossy(&cfg.cert_data), String::from_utf8_lossy(&cfg.key_data));
    }
    // REVIEW: field transports is accessed under mu on 1 of 2 accesses but not at main.go:146 read in main: data race, or a deliberate unsynchronized access?
    for (i, t) in h.transports.iter().enumerate() {
        // REVIEW: field closed is accessed under mu on 2 of 3 accesses but not at main.go:147 read in main: data race, or a deliberate unsynchronized access?
        // (Go reads t.closed without t.mu; Rust reaches it only through the mutex.)
        let closed = t.mu.lock().unwrap().closed;
        println!("transport {} idle-closed {}", i, closed);
    }
    println!("returned");
}
