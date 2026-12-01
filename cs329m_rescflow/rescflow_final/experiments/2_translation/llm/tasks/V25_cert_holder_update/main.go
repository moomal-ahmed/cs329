// Adapted from liqotech/liqo pkg/utils/restcfg/cert_watcher.go (certificateHolder.update,
// getClientCertificate). tls.X509KeyPair is replaced by a small PEM-like parser so no real
// key material is needed; rest.Config and http.Transport are minimal stand-ins.
package main

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

var mode string

type Certificate struct {
	Certificate [][]byte
}

// x509KeyPair stands in for tls.X509KeyPair: the cert is "CERT:<body>", the key
// "KEY:<body>", and they match when the bodies are equal.
func x509KeyPair(certData, keyData []byte) (Certificate, error) {
	c, okc := strings.CutPrefix(string(certData), "CERT:")
	k, okk := strings.CutPrefix(string(keyData), "KEY:")
	if !okc || !okk {
		return Certificate{}, fmt.Errorf("tls: failed to find any PEM data")
	}
	if c != k {
		return Certificate{}, fmt.Errorf("tls: private key does not match public key")
	}
	return Certificate{Certificate: [][]byte{[]byte(c)}}, nil
}

type restConfig struct {
	CertData []byte
	KeyData  []byte
}

type transport struct {
	mu     sync.Mutex
	closed int
}

func (t *transport) CloseIdleConnections() {
	t.mu.Lock()
	t.closed++
	t.mu.Unlock()
}

// certificateHolder holds a TLS certificate that can be updated atomically.
type certificateHolder struct {
	mu         sync.RWMutex
	cert       *Certificate
	config     *restConfig
	transports []*transport
}

// getClientCertificate returns the current certificate for TLS client authentication.
func (h *certificateHolder) getClientCertificate() (*Certificate, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.cert == nil {
		return nil, fmt.Errorf("no client certificate available")
	}
	return h.cert, nil
}

// update replaces the current certificate and closes idle connections to force
// new TLS handshakes with the updated certificate. It is a no-op if the
// certificate has not changed.
func (h *certificateHolder) update(certData, keyData []byte) error {
	cert, err := x509KeyPair(certData, keyData)
	if err != nil {
		return fmt.Errorf("failed to parse updated certificate: %w", err)
	}

	h.mu.Lock()
	if h.cert != nil && len(h.cert.Certificate) > 0 && len(cert.Certificate) > 0 &&
		bytes.Equal(h.cert.Certificate[0], cert.Certificate[0]) {
		h.mu.Unlock()
		return nil
	}
	h.cert = &cert
	transports := h.transports
	h.mu.Unlock()

	// Update the rest.Config's cert data so that SPDY/exec connections
	// (which read TLSClientConfig directly) also pick up the renewed certificate.
	h.config.CertData = certData
	h.config.KeyData = keyData

	// Close idle connections on all transports to force new TLS handshakes.
	for _, t := range transports {
		t.CloseIdleConnections()
	}

	fmt.Println("Updated remote cluster client certificate")
	return nil
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	cfg := &restConfig{CertData: []byte("CERT:v1"), KeyData: []byte("KEY:v1")}
	initial, _ := x509KeyPair(cfg.CertData, cfg.KeyData)
	h := &certificateHolder{cert: &initial, config: cfg, transports: []*transport{{}, {}}}

	fmt.Println("same cert err", h.update([]byte("CERT:v1"), []byte("KEY:v1")) != nil)
	fmt.Println("bad pair err", h.update([]byte("CERT:v2"), []byte("KEY:other")) != nil)
	fmt.Println("rotate err", h.update([]byte("CERT:v2"), []byte("KEY:v2")) != nil)

	if mode == "concurrent" {
		// Several secret-watch events deliver the same renewed certificate at once.
		// Exactly one call wins the cert swap, so the printed output is deterministic,
		// but the config writes happen after the lock is released.
		var wg sync.WaitGroup
		errs := make([]bool, 4)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				errs[i] = h.update([]byte("CERT:v3"), []byte("KEY:v3")) != nil
			}(i)
		}
		// Readers fetch the certificate concurrently with the updates.
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = h.getClientCertificate()
			}()
		}
		wg.Wait()
		sort.Slice(errs, func(i, j int) bool { return !errs[i] && errs[j] })
		fmt.Println("concurrent errs", errs)
	}

	c, err := h.getClientCertificate()
	fmt.Println("current", string(c.Certificate[0]), err != nil)
	fmt.Println("config", string(h.config.CertData), string(h.config.KeyData))
	for i, t := range h.transports {
		fmt.Println("transport", i, "idle-closed", t.closed)
	}
	fmt.Println("returned")
}
