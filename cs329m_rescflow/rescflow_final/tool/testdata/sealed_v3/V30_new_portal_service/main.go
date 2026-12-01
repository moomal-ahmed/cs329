// Adapted from kubernetes/dns pkg/dns/dns.go (KubeDNS.newPortalService, fqdn).
// The v1.Service type, treecache, skymsg helpers and util functions are small in-file stand-ins.
package main

import (
	"fmt"
	"hash/fnv"
	"os"
	"sort"
	"strings"
	"sync"
)

var mode string

const serviceSubdomain = "svc"

type ServicePort struct {
	Name     string
	Protocol string
	Port     int32
}

type Service struct {
	Name, Namespace string
	ClusterIP       string
	ClusterIPs      []string
	Ports           []ServicePort
}

type skyMsg struct {
	Host     string
	Port     int
	Priority int
	Weight   int
}

// treeCache stand-in: flat map of path -> entries.
type treeCache struct {
	entries   map[string]string
	subCaches map[string]*treeCache
}

func newTreeCache() *treeCache {
	return &treeCache{entries: map[string]string{}, subCaches: map[string]*treeCache{}}
}

func (t *treeCache) SetEntry(key string, val *skyMsg, fqdn string, path ...string) {
	p := strings.Join(append(append([]string{}, path...), key), "/")
	t.entries[p] = fmt.Sprintf("%s:%d -> %s", val.Host, val.Port, fqdn)
}

func (t *treeCache) SetSubCache(key string, sub *treeCache, path ...string) {
	t.subCaches[strings.Join(append(append([]string{}, path...), key), "/")] = sub
}

func (t *treeCache) dump() []string {
	var out []string
	for p, sub := range t.subCaches {
		for k, v := range sub.entries {
			out = append(out, p+"/"+k+" = "+v)
		}
	}
	sort.Strings(out)
	return out
}

func getClusterIPs(s *Service) []string {
	if len(s.ClusterIPs) > 0 {
		return s.ClusterIPs
	}
	if s.ClusterIP != "" && s.ClusterIP != "None" {
		return []string{s.ClusterIP}
	}
	return nil
}

// getSkyMsg returns the record value and a stable hashed label for it.
func getSkyMsg(host string, port int) (*skyMsg, string) {
	msg := &skyMsg{Host: host, Port: port, Priority: 10, Weight: 10}
	h := fnv.New32a()
	h.Write([]byte(fmt.Sprintf("%s:%d", host, port)))
	return msg, fmt.Sprintf("%x", h.Sum32())
}

func reverseArray(arr []string) []string {
	for i := 0; i < len(arr)/2; i++ {
		j := len(arr) - i - 1
		arr[i], arr[j] = arr[j], arr[i]
	}
	return arr
}

func dnsFqdn(s string) string {
	if strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

func getServiceFQDN(domain string, service *Service) string {
	return strings.Join([]string{service.Name, service.Namespace, serviceSubdomain, domain}, ".")
}

type KubeDNS struct {
	domain     string
	domainPath []string

	cache     *treeCache
	cacheLock sync.RWMutex

	reverseRecordMap    map[string]*skyMsg
	clusterIPServiceMap map[string]*Service
}

// fqdn constructs the fqdn for the given service. subpaths is a list of path
// elements rooted at the given service, ending at a service record.
func (kd *KubeDNS) fqdn(service *Service, subpaths ...string) string {
	domainLabels := append(append(kd.domainPath, serviceSubdomain, service.Namespace, service.Name), subpaths...)
	return dnsFqdn(strings.Join(reverseArray(domainLabels), "."))
}

func (kd *KubeDNS) generateSRVRecordValue(svc *Service, portNumber int, labels ...string) *skyMsg {
	host := strings.Join([]string{svc.Name, svc.Namespace, serviceSubdomain, kd.domain}, ".")
	for _, cNameLabel := range labels {
		host = cNameLabel + "." + host
	}
	recordValue, _ := getSkyMsg(host, portNumber)
	return recordValue
}

func (kd *KubeDNS) newPortalService(service *Service) {
	subCache := newTreeCache()
	clusterIPs := getClusterIPs(service)

	for _, ip := range clusterIPs {
		recordValue, recordLabel := getSkyMsg(ip, 0)
		subCache.SetEntry(recordLabel, recordValue, kd.fqdn(service, recordLabel))

		// Generate SRV Records
		for i := range service.Ports {
			port := &service.Ports[i]

			if port.Name == "" || port.Protocol == "" {
				continue
			}

			srvValue := kd.generateSRVRecordValue(service, int(port.Port))

			l := []string{"_" + strings.ToLower(string(port.Protocol)), "_" + port.Name}

			subCache.SetEntry(recordLabel, srvValue, kd.fqdn(service, append(l, recordLabel)...), l...)
		}
	}

	subCachePath := append(kd.domainPath, serviceSubdomain, service.Namespace)
	host := getServiceFQDN(kd.domain, service)
	reverseRecord, _ := getSkyMsg(host, 0)

	kd.cacheLock.Lock()
	defer kd.cacheLock.Unlock()
	kd.cache.SetSubCache(service.Name, subCache, subCachePath...)

	for _, ip := range clusterIPs {
		kd.reverseRecordMap[ip] = reverseRecord
		kd.clusterIPServiceMap[ip] = service
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	domain := "cluster.local"
	kd := &KubeDNS{
		domain:              domain,
		domainPath:          reverseArray(strings.Split(domain, ".")),
		cache:               newTreeCache(),
		reverseRecordMap:    map[string]*skyMsg{},
		clusterIPServiceMap: map[string]*Service{},
	}
	services := []*Service{
		{Name: "web", Namespace: "default", ClusterIP: "10.0.0.10", Ports: []ServicePort{{"http", "TCP", 80}, {"", "TCP", 8080}}},
		{Name: "dns", Namespace: "kube-system", ClusterIPs: []string{"10.0.0.53", "fd00::53"}, Ports: []ServicePort{{"dns", "UDP", 53}}},
	}
	if mode == "headless" {
		services = append(services, &Service{Name: "db", Namespace: "default", ClusterIP: "None", Ports: []ServicePort{{"pg", "TCP", 5432}}})
	}
	var wg sync.WaitGroup
	for _, s := range services {
		wg.Add(1)
		go func(s *Service) {
			defer wg.Done()
			kd.newPortalService(s)
		}(s)
	}
	wg.Wait()
	kd.cacheLock.RLock()
	for _, line := range kd.cache.dump() {
		fmt.Println(line)
	}
	ips := make([]string, 0, len(kd.reverseRecordMap))
	for ip := range kd.reverseRecordMap {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	for _, ip := range ips {
		fmt.Println("reverse", ip, kd.reverseRecordMap[ip].Host, kd.clusterIPServiceMap[ip].Name)
	}
	fmt.Println("subcaches", len(kd.cache.subCaches))
	kd.cacheLock.RUnlock()
	fmt.Println("returned")
}
