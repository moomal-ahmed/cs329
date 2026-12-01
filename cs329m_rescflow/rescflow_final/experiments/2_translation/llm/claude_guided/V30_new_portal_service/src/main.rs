// Translation of V30_new_portal_service (kubernetes/dns KubeDNS.newPortalService, fqdn).
// RescFlow: struct `KubeDNS` is category A, plan MUTEX_INNER: `cache`, `reverseRecordMap` and
// `clusterIPServiceMap` move inside the RwLock; `domain` and `domainPath` are only read
// without it and stay outside.
use std::collections::HashMap;
use std::sync::{Arc, RwLock};

const SERVICE_SUBDOMAIN: &str = "svc";

#[allow(dead_code)]
struct ServicePort {
    name: String,
    protocol: String,
    port: i32,
}

#[derive(Default)]
struct Service {
    name: String,
    namespace: String,
    cluster_ip: String,
    cluster_ips: Vec<String>,
    ports: Vec<ServicePort>,
}

#[derive(Clone)]
#[allow(dead_code)]
struct SkyMsg {
    host: String,
    port: i64,
    priority: i64,
    weight: i64,
}

/// treeCache stand-in: flat map of path -> entries.
struct TreeCache {
    entries: HashMap<String, String>,
    sub_caches: HashMap<String, TreeCache>,
}

impl TreeCache {
    fn new() -> TreeCache {
        TreeCache { entries: HashMap::new(), sub_caches: HashMap::new() }
    }

    fn set_entry(&mut self, key: &str, val: &SkyMsg, fqdn: &str, path: &[String]) {
        let mut parts: Vec<String> = path.to_vec();
        parts.push(key.to_string());
        let p = parts.join("/");
        self.entries.insert(p, format!("{}:{} -> {}", val.host, val.port, fqdn));
    }

    fn set_sub_cache(&mut self, key: &str, sub: TreeCache, path: &[String]) {
        let mut parts: Vec<String> = path.to_vec();
        parts.push(key.to_string());
        self.sub_caches.insert(parts.join("/"), sub);
    }

    fn dump(&self) -> Vec<String> {
        let mut out = Vec::new();
        for (p, sub) in &self.sub_caches {
            for (k, v) in &sub.entries {
                out.push(format!("{}/{} = {}", p, k, v));
            }
        }
        out.sort();
        out
    }
}

fn get_cluster_ips(s: &Service) -> Vec<String> {
    if !s.cluster_ips.is_empty() {
        return s.cluster_ips.clone();
    }
    if !s.cluster_ip.is_empty() && s.cluster_ip != "None" {
        return vec![s.cluster_ip.clone()];
    }
    Vec::new()
}

fn fnv32a(data: &[u8]) -> u32 {
    let mut h: u32 = 2166136261;
    for &b in data {
        h ^= b as u32;
        h = h.wrapping_mul(16777619);
    }
    h
}

/// getSkyMsg returns the record value and a stable hashed label for it.
fn get_sky_msg(host: &str, port: i64) -> (SkyMsg, String) {
    let msg = SkyMsg { host: host.to_string(), port, priority: 10, weight: 10 };
    let h = fnv32a(format!("{}:{}", host, port).as_bytes());
    (msg, format!("{:x}", h))
}

fn reverse_array(mut arr: Vec<String>) -> Vec<String> {
    arr.reverse();
    arr
}

fn dns_fqdn(s: &str) -> String {
    if s.ends_with('.') {
        s.to_string()
    } else {
        format!("{}.", s)
    }
}

fn get_service_fqdn(domain: &str, service: &Service) -> String {
    [service.name.as_str(), service.namespace.as_str(), SERVICE_SUBDOMAIN, domain].join(".")
}

struct KubeDnsInner {
    cache: TreeCache,
    reverse_record_map: HashMap<String, SkyMsg>,
    cluster_ip_service_map: HashMap<String, Arc<Service>>,
}

struct KubeDns {
    domain: String,
    domain_path: Vec<String>,
    cache_lock: RwLock<KubeDnsInner>,
}

impl KubeDns {
    /// fqdn constructs the fqdn for the given service. subpaths is a list of path
    /// elements rooted at the given service, ending at a service record.
    fn fqdn(&self, service: &Service, subpaths: &[String]) -> String {
        let mut domain_labels = self.domain_path.clone();
        domain_labels.push(SERVICE_SUBDOMAIN.to_string());
        domain_labels.push(service.namespace.clone());
        domain_labels.push(service.name.clone());
        domain_labels.extend(subpaths.iter().cloned());
        dns_fqdn(&reverse_array(domain_labels).join("."))
    }

    fn generate_srv_record_value(&self, svc: &Service, port_number: i64, labels: &[String]) -> SkyMsg {
        let mut host = [svc.name.as_str(), svc.namespace.as_str(), SERVICE_SUBDOMAIN, self.domain.as_str()].join(".");
        for c_name_label in labels {
            host = format!("{}.{}", c_name_label, host);
        }
        let (record_value, _) = get_sky_msg(&host, port_number);
        record_value
    }

    fn new_portal_service(&self, service: &Arc<Service>) {
        let mut sub_cache = TreeCache::new();
        let cluster_ips = get_cluster_ips(service);

        for ip in &cluster_ips {
            let (record_value, record_label) = get_sky_msg(ip, 0);
            sub_cache.set_entry(&record_label, &record_value, &self.fqdn(service, &[record_label.clone()]), &[]);

            // Generate SRV Records
            for port in &service.ports {
                if port.name.is_empty() || port.protocol.is_empty() {
                    continue;
                }

                let srv_value = self.generate_srv_record_value(service, port.port as i64, &[]);

                let l = vec![format!("_{}", port.protocol.to_lowercase()), format!("_{}", port.name)];
                let mut sub = l.clone();
                sub.push(record_label.clone());
                sub_cache.set_entry(&record_label, &srv_value, &self.fqdn(service, &sub), &l);
            }
        }

        let mut sub_cache_path = self.domain_path.clone();
        sub_cache_path.push(SERVICE_SUBDOMAIN.to_string());
        sub_cache_path.push(service.namespace.clone());
        let host = get_service_fqdn(&self.domain, service);
        let (reverse_record, _) = get_sky_msg(&host, 0);

        let mut g = self.cache_lock.write().unwrap();
        g.cache.set_sub_cache(&service.name, sub_cache, &sub_cache_path);

        for ip in &cluster_ips {
            g.reverse_record_map.insert(ip.clone(), reverse_record.clone());
            g.cluster_ip_service_map.insert(ip.clone(), Arc::clone(service));
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() < 2 {
        rescflow_rt::go_panic("pass input file path");
    }
    let mode = if args.len() > 2 { args[2].clone() } else { String::new() };
    let domain = "cluster.local";
    let kd = KubeDns {
        domain: domain.to_string(),
        domain_path: reverse_array(domain.split('.').map(String::from).collect()),
        cache_lock: RwLock::new(KubeDnsInner {
            cache: TreeCache::new(),
            reverse_record_map: HashMap::new(),
            cluster_ip_service_map: HashMap::new(),
        }),
    };
    let port = |n: &str, p: &str, num: i32| ServicePort { name: n.into(), protocol: p.into(), port: num };
    let mut services: Vec<Arc<Service>> = vec![
        Arc::new(Service {
            name: "web".into(),
            namespace: "default".into(),
            cluster_ip: "10.0.0.10".into(),
            ports: vec![port("http", "TCP", 80), port("", "TCP", 8080)],
            ..Default::default()
        }),
        Arc::new(Service {
            name: "dns".into(),
            namespace: "kube-system".into(),
            cluster_ips: vec!["10.0.0.53".into(), "fd00::53".into()],
            ports: vec![port("dns", "UDP", 53)],
            ..Default::default()
        }),
    ];
    if mode == "headless" {
        services.push(Arc::new(Service {
            name: "db".into(),
            namespace: "default".into(),
            cluster_ip: "None".into(),
            ports: vec![port("pg", "TCP", 5432)],
            ..Default::default()
        }));
    }
    std::thread::scope(|s| {
        for svc in &services {
            let kd = &kd;
            s.spawn(move || kd.new_portal_service(svc));
        }
    });
    let g = kd.cache_lock.read().unwrap();
    for line in g.cache.dump() {
        println!("{}", line);
    }
    let mut ips: Vec<&String> = g.reverse_record_map.keys().collect();
    ips.sort();
    for ip in ips {
        println!("reverse {} {} {}", ip, g.reverse_record_map[ip].host, g.cluster_ip_service_map[ip].name);
    }
    println!("subcaches {}", g.cache.sub_caches.len());
    drop(g);
    println!("returned");
}
