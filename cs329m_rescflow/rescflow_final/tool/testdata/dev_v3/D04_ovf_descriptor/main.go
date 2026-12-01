// Adapted from vmware/terraform-provider-vsphere
// vsphere/internal/helper/ovfdeploy/ovf_helper.go (GetOvfDescriptor), commit a0dbf7f.
// GetOvfDescriptor and getOvfDescriptorFromOva are unchanged. getClient keeps its
// shape but installs a stand-in RoundTripper that serves "remote" URLs from files
// next to the input (body = the opened *os.File), so no network is used.

package main

import (
	"archive/tar"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var mode string

func GetOvfDescriptor(filePath string, deployOva bool, fromLocal bool, allowUnverifiedSSL bool) (string, error) {
	ovfDescriptor := ""
	if !deployOva {
		if fromLocal {
			filePath = filepath.Clean(filePath)
			fileBuffer, err := os.ReadFile(filePath)
			if err != nil {
				return "", err
			}
			ovfDescriptor = string(fileBuffer)
		} else {
			client := getClient(allowUnverifiedSSL)
			resp, err := client.Get(filePath) // RF:acquire B1
			if err != nil {
				return "", err
			}
			defer func(Body io.ReadCloser) {
				_ = Body.Close()
			}(resp.Body) // RF:defer D1 B1

			if resp.StatusCode == http.StatusOK {
				bodyBytes, err := io.ReadAll(resp.Body)
				if err != nil {
					return "", err
				}
				ovfDescriptor = string(bodyBytes)
			}
		}
	} else {
		if fromLocal {
			filePath = filepath.Clean(filePath)
			ovaFile, err := os.Open(filePath) // RF:acquire F
			if err != nil {
				return "", err
			}
			defer func(ovaFile *os.File) {
				_ = ovaFile.Close()
			}(ovaFile) // RF:defer D2 F
			ovfDescriptor, err = getOvfDescriptorFromOva(ovaFile)
			if err != nil {
				return "", err
			}
		} else {
			client := getClient(allowUnverifiedSSL)
			resp, err := client.Get(filePath) // RF:acquire B2
			if err != nil {
				return "", err
			}
			defer func(Body io.ReadCloser) {
				_ = Body.Close()
			}(resp.Body) // RF:defer D3 B2

			if resp.StatusCode == http.StatusOK {
				ovfDescriptor, err = getOvfDescriptorFromOva(resp.Body)
				if err != nil {
					return "", err
				}
			} else {
				return "", fmt.Errorf("got status %d while getting the file from remote url %s ", resp.StatusCode, filePath)
			}
		}
	}
	return ovfDescriptor, nil
}

func getOvfDescriptorFromOva(ovaFile io.Reader) (string, error) {
	ovaReader := tar.NewReader(ovaFile)
	for {
		fileHdr, err := ovaReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if strings.HasSuffix(fileHdr.Name, ".ovf") {
			content, _ := io.ReadAll(ovaReader)
			ovfDescriptor := string(content)
			return ovfDescriptor, nil
		}
	}
	return "", fmt.Errorf("ovf file not found inside the ova")
}

func getClient(allowUnverifiedSSL bool) *http.Client {
	if allowUnverifiedSSL {
		tr := &localTransport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint (gosec G402)
		}
		return &http.Client{Transport: tr}
	}
	return &http.Client{Transport: &localTransport{}}
}

// ---- stand-in transport: http://ovf.test/<name> is served from serveDir/<name> ----

var serveDir string

type localTransport struct {
	TLSClientConfig *tls.Config
}

func (t *localTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "ovf.test" {
		return nil, fmt.Errorf("dial tcp %s: no such host", req.URL.Host)
	}
	f, err := os.Open(filepath.Join(serveDir, filepath.Base(req.URL.Path)))
	if err != nil {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Status:     "404 Not Found",
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: f, Request: req}, nil
}

// ---- driver ----

func writeOva(path string, entries map[string]string, order []string) {
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	tw := tar.NewWriter(f)
	for _, name := range order {
		body := entries[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			panic(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			panic(err)
		}
	}
	if err := tw.Close(); err != nil {
		panic(err)
	}
	if err := f.Close(); err != nil {
		panic(err)
	}
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	path := os.Args[1]
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	input, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	serveDir = path + ".ovfdeploy"
	defer os.RemoveAll(serveDir)
	if err := os.MkdirAll(serveDir, 0o755); err != nil {
		panic(err)
	}
	ovf := "<Envelope>\n" + string(input) + "</Envelope>\n"
	if err := os.WriteFile(filepath.Join(serveDir, "vm.ovf"), []byte(ovf), 0o644); err != nil {
		panic(err)
	}
	writeOva(filepath.Join(serveDir, "vm.ova"),
		map[string]string{"vm.mf": "SHA256(vm.ovf)= 00\n", "vm.ovf": ovf, "disk1.vmdk": "disk"},
		[]string{"vm.mf", "vm.ovf", "disk1.vmdk"})
	writeOva(filepath.Join(serveDir, "noovf.ova"),
		map[string]string{"vm.mf": "x\n", "disk1.vmdk": "disk"},
		[]string{"vm.mf", "disk1.vmdk"})
	if err := os.WriteFile(filepath.Join(serveDir, "broken.ova"), []byte("not a tar archive at all"), 0o644); err != nil {
		panic(err)
	}

	local := func(name string) string { return filepath.Join(serveDir, ".", name) }
	remote := func(name string) string { return "http://ovf.test/" + name }
	var (
		target               string
		deployOva, fromLocal bool
		allowUnverifiedSSL   bool = mode == "insecure"
	)
	switch mode {
	case "", "insecure":
		target, fromLocal = local("vm.ovf"), true
	case "missing":
		target, fromLocal = local("absent.ovf"), true
	case "remote":
		target = remote("vm.ovf")
	case "remote404":
		target = remote("absent.ovf")
	case "nohost":
		target = "http://unreachable.test/vm.ovf"
	case "ova":
		target, deployOva, fromLocal = local("vm.ova"), true, true
	case "ovamissing":
		target, deployOva, fromLocal = local("absent.ova"), true, true
	case "ovanoovf":
		target, deployOva, fromLocal = local("noovf.ova"), true, true
	case "ovabroken":
		target, deployOva, fromLocal = local("broken.ova"), true, true
	case "ovaremote":
		target, deployOva = remote("vm.ova"), true
	case "ovaremote404":
		target, deployOva = remote("absent.ova"), true
	}

	desc, err := GetOvfDescriptor(target, deployOva, fromLocal, allowUnverifiedSSL)
	fmt.Println("result-error", err != nil)
	if err != nil && strings.Contains(err.Error(), "got status") {
		fmt.Println("error-status", strings.Fields(err.Error())[2])
	}
	fmt.Println("descriptor-bytes", len(desc))
	for _, line := range strings.Split(strings.TrimSpace(desc), "\n") {
		if line != "" {
			fmt.Println("ovf", line)
		}
	}
	fmt.Println("returned")
}
