// Adapted from kernel/hypeman lib/images/manager.go (manager.CreateImage). The OCI
// client, reference parser, tag validator, platform checks and image store are small
// in-file stand-ins; the createMu critical section and all early returns are kept.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

var mode string

var ErrInvalidName = errors.New("invalid image name")

type AuthConfig struct {
	Username, Password, Auth, IdentityToken, RegistryToken string
}

type Platform struct{ OS, Arch string }

func (p Platform) String() string { return p.OS + "/" + p.Arch }
func (p Platform) ToGCR() Platform { return p }

type CreateImageRequest struct {
	Name        string
	Tags        []string
	Platform    string
	Credentials *AuthConfig
}

type Image struct {
	Name   string
	Digest string
	Status string
	Tags   []string
}

type ResolvedRef struct {
	Repo   string
	Digest string
}

type NormalizedRef struct {
	Repo   string
	Tag    string
	Digest string
}

func (n NormalizedRef) IsDigest() bool { return n.Digest != "" }

// ManifestInspector stands in for the registry client seam.
type ManifestInspector interface {
	Inspect(ctx context.Context, repo, reference string, p Platform) (Platform, string, error)
}

type fakeOCIClient struct{}

func (fakeOCIClient) Inspect(ctx context.Context, repo, reference string, p Platform) (Platform, string, error) {
	if strings.Contains(repo, "missing") {
		return Platform{}, "", errors.New("MANIFEST_UNKNOWN")
	}
	if strings.HasPrefix(reference, "sha256:") {
		return Platform{OS: "linux", Arch: "amd64"}, reference, nil
	}
	sum := sha256.Sum256([]byte(repo + ":" + reference + "@" + p.String()))
	return p, "sha256:" + hex.EncodeToString(sum[:6]), nil
}

type credentialedManifestInspector struct {
	client      ManifestInspector
	credentials *AuthConfig
}

func (c *credentialedManifestInspector) Inspect(ctx context.Context, repo, reference string, p Platform) (Platform, string, error) {
	if c.credentials.Username == "" {
		return Platform{}, "", errors.New("UNAUTHORIZED")
	}
	return c.client.Inspect(ctx, repo, reference, p)
}

func (n NormalizedRef) ResolveDigest(ctx context.Context, ins ManifestInspector, p Platform) (Platform, *ResolvedRef, error) {
	actual, digest, err := ins.Inspect(ctx, n.Repo, n.Digest, p)
	if err != nil {
		return Platform{}, nil, err
	}
	return actual, &ResolvedRef{Repo: n.Repo, Digest: digest}, nil
}

func (n NormalizedRef) ResolveForPlatform(ctx context.Context, ins ManifestInspector, p Platform) (*ResolvedRef, error) {
	_, digest, err := ins.Inspect(ctx, n.Repo, n.Tag, p)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	return &ResolvedRef{Repo: n.Repo, Digest: digest}, nil
}

func ParseNormalizedRef(name string) (NormalizedRef, error) {
	if name == "" || strings.ContainsAny(name, " \t") || strings.ToLower(name) != name {
		return NormalizedRef{}, fmt.Errorf("could not parse reference %q", name)
	}
	if repo, digest, ok := strings.Cut(name, "@"); ok {
		return NormalizedRef{Repo: normalizeRepo(repo), Digest: digest}, nil
	}
	repo, tag := name, "latest"
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		repo, tag = name[:i], name[i+1:]
	}
	return NormalizedRef{Repo: normalizeRepo(repo), Tag: tag}, nil
}

func normalizeRepo(repo string) string {
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	if !strings.Contains(strings.Split(repo, "/")[0], ".") {
		repo = "docker.io/" + repo
	}
	return repo
}

func validateTags(tags []string) error {
	seen := map[string]bool{}
	for _, t := range tags {
		if t == "" || len(t) > 128 || strings.ContainsAny(t, "/: ") {
			return fmt.Errorf("invalid tag %q", t)
		}
		if seen[t] {
			return fmt.Errorf("duplicate tag %q", t)
		}
		seen[t] = true
	}
	return nil
}

func resolveRequestPlatform(s string) (Platform, error) {
	if strings.TrimSpace(s) == "" {
		return Platform{OS: "linux", Arch: "amd64"}, nil
	}
	osName, arch, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok || osName == "" || arch == "" {
		return Platform{}, fmt.Errorf("invalid platform %q", s)
	}
	return Platform{OS: osName, Arch: arch}, nil
}

func checkMachinePlatformHost(p Platform) error {
	if p.OS != "linux" {
		return fmt.Errorf("platform %s cannot run on this host", p)
	}
	return nil
}

func validateDigestPlatform(requested string, want, actual Platform) error {
	if strings.TrimSpace(requested) != "" && want != actual {
		return fmt.Errorf("digest is %s, requested %s", actual, want)
	}
	return nil
}

func credentialsPresent(credentials *AuthConfig) bool {
	return credentials != nil && (credentials.Username != "" || credentials.Password != "" || credentials.Auth != "" || credentials.IdentityToken != "" || credentials.RegistryToken != "")
}

func cloneCredentials(credentials *AuthConfig) *AuthConfig {
	if !credentialsPresent(credentials) {
		return nil
	}
	cloned := *credentials
	return &cloned
}

type manager struct {
	ociClient ManifestInspector
	createMu  sync.Mutex
	images    map[string]*Image // keyed by digest
	queue     []string
}

func (m *manager) checkCachedMachinePlatform(ref *ResolvedRef, platform Platform) error {
	if img, ok := m.images[ref.Digest]; ok && img.Status == "failed" {
		return fmt.Errorf("cached image for %s failed previously", platform)
	}
	return nil
}

func (m *manager) reuseExistingImage(ref *ResolvedRef, creds *AuthConfig, tags []string) (*Image, bool, error) {
	img, ok := m.images[ref.Digest]
	if !ok {
		return nil, false, nil
	}
	img.Tags = mergeTags(img.Tags, tags)
	return img, true, nil
}

func (m *manager) createAndQueueImage(ref *ResolvedRef, req CreateImageRequest, platform Platform) (*Image, error) {
	img := &Image{Name: ref.Repo, Digest: ref.Digest, Status: "pending", Tags: mergeTags(nil, req.Tags)}
	m.images[ref.Digest] = img
	m.queue = append(m.queue, ref.Digest)
	return img, nil
}

func mergeTags(a, b []string) []string {
	set := map[string]bool{}
	for _, t := range append(append([]string{}, a...), b...) {
		set[t] = true
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func (m *manager) CreateImage(ctx context.Context, req CreateImageRequest) (*Image, error) {
	req.Credentials = cloneCredentials(req.Credentials)
	if err := validateTags(req.Tags); err != nil {
		return nil, err
	}

	// Validate the requested platform up front so typos fail fast before any
	// registry round-trip.
	platform, err := resolveRequestPlatform(req.Platform)
	if err != nil {
		return nil, err
	}
	if err := checkMachinePlatformHost(platform); err != nil {
		return nil, err
	}

	// Parse and normalize
	normalized, err := ParseNormalizedRef(req.Name)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidName, err.Error())
	}

	// Resolve to get digest (validates existence)
	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var inspector ManifestInspector = m.ociClient
	if req.Credentials != nil {
		inspector = &credentialedManifestInspector{client: m.ociClient, credentials: req.Credentials}
	}

	var ref *ResolvedRef
	if normalized.IsDigest() {
		var actual Platform
		actual, ref, err = normalized.ResolveDigest(resolveCtx, inspector, platform.ToGCR())
		if err != nil {
			return nil, fmt.Errorf("resolve digest manifest: %w", err)
		}
		if err := validateDigestPlatform(req.Platform, platform, actual); err != nil {
			return nil, err
		}
		if err := checkMachinePlatformHost(actual); err != nil {
			return nil, err
		}
	} else {
		ref, err = normalized.ResolveForPlatform(resolveCtx, inspector, platform.ToGCR())
		if err != nil {
			return nil, fmt.Errorf("resolve manifest for platform %s: %w", platform, err)
		}
	}

	m.createMu.Lock()
	defer m.createMu.Unlock()

	if strings.TrimSpace(req.Platform) != "" {
		if err := m.checkCachedMachinePlatform(ref, platform); err != nil {
			return nil, err
		}
	}
	if img, found, err := m.reuseExistingImage(ref, req.Credentials, req.Tags); found || err != nil {
		return img, err
	}
	return m.createAndQueueImage(ref, req, platform)
}

func main() {
	if len(os.Args) < 2 {
		panic("pass input file path")
	}
	if len(os.Args) > 2 {
		mode = os.Args[2]
	}
	m := &manager{ociClient: fakeOCIClient{}, images: map[string]*Image{}}
	req := CreateImageRequest{Name: "nginx:1.27", Tags: []string{"web"}}
	switch mode {
	case "badtag":
		req.Tags = []string{"web", "web"}
	case "badplatform":
		req.Platform = "linux"
	case "darwin":
		req.Platform = "darwin/arm64"
	case "badname":
		req.Name = "Nginx Latest"
	case "missing":
		req.Name = "missing/app:1"
	case "digest":
		req.Name = "alpine@sha256:abc123"
		req.Platform = "linux/arm64"
	case "creds":
		req.Credentials = &AuthConfig{Password: "only-password"}
	}
	// Concurrent creates of the same image must yield one queued build.
	var wg sync.WaitGroup
	errs := make([]error, 3)
	imgs := make([]*Image, 3)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := req
			r.Tags = append(append([]string{}, req.Tags...), fmt.Sprintf("t%d", i))
			if mode == "badtag" {
				r.Tags = req.Tags
			}
			imgs[i], errs[i] = m.CreateImage(context.Background(), r)
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			fmt.Println("create", i, "err", errs[i])
		} else {
			fmt.Println("create", i, "ok", imgs[i].Name, imgs[i].Digest)
		}
	}
	m.createMu.Lock()
	fmt.Println("queued", len(m.queue), "images", len(m.images))
	for _, d := range m.queue {
		fmt.Println("image", m.images[d].Name, m.images[d].Status, strings.Join(m.images[d].Tags, ","))
	}
	m.createMu.Unlock()
	fmt.Println("returned")
}
