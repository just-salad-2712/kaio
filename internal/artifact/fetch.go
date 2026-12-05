// Package artifact downloads pinned chart artifacts and verifies them
// against the compatibility matrix before anything else uses them
// (spec 200 §4.6, AC10).
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/registry"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/errs"
)

// Size limits for downloads.
const (
	DefaultMaxChartSize = 64 << 20  // a chart .tgz
	DefaultMaxIndexSize = 128 << 20 // a repository index.yaml
)

// Fetcher downloads charts over HTTPS and keeps a content-addressed cache.
// HTTPS_PROXY/NO_PROXY are honoured through the default transport.
type Fetcher struct {
	// Client defaults to an http.Client with a 5 minute timeout.
	Client *http.Client
	// CacheDir holds verified charts as sha256-<hex>.tgz; empty disables caching.
	CacheDir string
	// RegistryConfig is the OCI credentials file; empty means Helm's default
	// (written by `helm registry login`) with the Docker config as fallback.
	RegistryConfig string
	// MaxChartSize and MaxIndexSize default to the package constants.
	MaxChartSize, MaxIndexSize int64
	// Offline serves charts only from the cache and the binary (embedded
	// charts); a chart that needs a download is an error (kaio render).
	Offline bool
	// Refresh skips the cache and downloads every chart again, still
	// verifying it (kaio render --verify-artifacts).
	Refresh bool
}

// ErrNotCached is returned by an Offline fetcher for a chart it would have
// to download.
var ErrNotCached = errors.New("chart is not in the local cache")

// Fetch returns the bytes of chart c after verifying them against c.Digest.
// A mismatch is an E_ARTIFACT_DIGEST error and the bytes are discarded.
func (f *Fetcher) Fetch(ctx context.Context, c compat.Chart) ([]byte, error) {
	want, ok := strings.CutPrefix(c.Digest, "sha256:")
	if _, err := hex.DecodeString(want); !ok || err != nil || len(want) != sha256.Size*2 || strings.ToLower(want) != want {
		return nil, fmt.Errorf("chart %s %s: matrix digest is not sha256", c.Name, c.Version)
	}
	if !f.Refresh {
		if b, ok := f.cached(want); ok {
			return b, nil
		}
	}
	if f.Offline && !strings.HasPrefix(c.Repo, EmbeddedScheme) {
		return nil, fmt.Errorf("chart %s %s: %w (offline; download with --verify-artifacts)", c.Name, c.Version, ErrNotCached)
	}
	var b []byte
	switch {
	case strings.HasPrefix(c.Repo, EmbeddedScheme):
		var err error
		if b, err = embedded(c); err != nil {
			return nil, err
		}
	case strings.HasPrefix(c.Repo, "oci://"):
		var err error
		if b, err = f.pull(c); err != nil {
			return nil, err
		}
	case strings.HasPrefix(c.Repo, "https://"):
		chartURL, err := f.resolve(ctx, c)
		if err != nil {
			return nil, err
		}
		if b, err = f.get(ctx, chartURL, f.limit(f.MaxChartSize, DefaultMaxChartSize)); err != nil {
			return nil, fmt.Errorf("chart %s %s: %w", c.Name, c.Version, err)
		}
	default:
		return nil, fmt.Errorf("chart %s %s: only https://, oci:// and embedded:// chart repositories are supported (got %s)", c.Name, c.Version, scheme(c.Repo))
	}
	if got := sha256Hex(b); got != want {
		return nil, errs.New(errs.EArtifactDigest,
			"the published artifact differs from the one KAIO was tested with; do not install it, report it to the KAIO maintainers",
			"chart %s %s has digest sha256:%s, the compatibility matrix pins sha256:%s", c.Name, c.Version, got, want)
	}
	f.store(want, b)
	return b, nil
}

// pull downloads chart c from an OCI registry (a chart mirror, spec 100
// registry.chartMirror) as <repo>/<name>:<version>. Credentials come from
// `helm registry login` or the Docker configuration.
func (f *Fetcher) pull(c compat.Chart) ([]byte, error) {
	opts := []registry.ClientOption{registry.ClientOptWriter(io.Discard)}
	if f.Client != nil {
		opts = append(opts, registry.ClientOptHTTPClient(f.Client))
	}
	if f.RegistryConfig != "" {
		opts = append(opts, registry.ClientOptCredentialsFile(f.RegistryConfig))
	}
	rc, err := registry.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("chart %s %s: registry client: %w", c.Name, c.Version, err)
	}
	ref := strings.TrimSuffix(strings.TrimPrefix(c.Repo, "oci://"), "/") + "/" + c.Name + ":" + c.Version
	res, err := rc.Pull(ref, registry.PullOptWithChart(true))
	if err != nil {
		return nil, fmt.Errorf("chart %s %s: pull %s: %w", c.Name, c.Version, ref, err)
	}
	if int64(len(res.Chart.Data)) > f.limit(f.MaxChartSize, DefaultMaxChartSize) {
		return nil, fmt.Errorf("chart %s %s: larger than %d bytes", c.Name, c.Version, f.limit(f.MaxChartSize, DefaultMaxChartSize))
	}
	return res.Chart.Data, nil
}

// resolve finds the chart URL in the repository index.
func (f *Fetcher) resolve(ctx context.Context, c compat.Chart) (string, error) {
	base, err := url.Parse(strings.TrimSuffix(c.Repo, "/") + "/")
	if err != nil {
		return "", fmt.Errorf("chart %s: invalid repository URL: %w", c.Name, err)
	}
	raw, err := f.get(ctx, base.JoinPath("index.yaml").String(), f.limit(f.MaxIndexSize, DefaultMaxIndexSize))
	if err != nil {
		return "", fmt.Errorf("chart %s: repository index: %w", c.Name, err)
	}
	var idx struct {
		Entries map[string][]struct {
			Version string   `json:"version"`
			URLs    []string `json:"urls"`
		} `json:"entries"`
	}
	if err := yaml.Unmarshal(raw, &idx); err != nil {
		return "", fmt.Errorf("chart %s: parse repository index: %w", c.Name, err)
	}
	for _, e := range idx.Entries[c.Name] {
		if e.Version != c.Version || len(e.URLs) == 0 {
			continue
		}
		u, err := base.Parse(e.URLs[0])
		if err != nil {
			return "", fmt.Errorf("chart %s %s: invalid chart URL in index: %w", c.Name, c.Version, err)
		}
		if u.Scheme != "https" {
			return "", fmt.Errorf("chart %s %s: index points to a non-https URL", c.Name, c.Version)
		}
		return u.String(), nil
	}
	return "", fmt.Errorf("chart %s %s not found in repository index", c.Name, c.Version)
}

func (f *Fetcher) get(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "kaio")
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("download: larger than %d bytes", limit)
	}
	return b, nil
}

func (f *Fetcher) cached(digest string) ([]byte, bool) {
	if f.CacheDir == "" {
		return nil, false
	}
	p := filepath.Join(f.CacheDir, "sha256-"+digest+".tgz")
	b, err := os.ReadFile(p) //nolint:gosec // G304: path is built from a validated hex digest
	if err != nil {
		return nil, false
	}
	if sha256Hex(b) != digest {
		_ = os.Remove(p) // corrupted cache entry: refetch and verify
		return nil, false
	}
	return b, true
}

func (f *Fetcher) store(digest string, b []byte) {
	if f.CacheDir == "" {
		return
	}
	if err := os.MkdirAll(f.CacheDir, 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(f.CacheDir, ".chart-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), filepath.Join(f.CacheDir, "sha256-"+digest+".tgz")); err != nil {
		_ = os.Remove(tmp.Name())
	}
}

func (f *Fetcher) limit(v, def int64) int64 {
	if v > 0 {
		return v
	}
	return def
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func scheme(u string) string {
	if i := strings.Index(u, "://"); i > 0 {
		return u[:i+3]
	}
	return "no scheme"
}
