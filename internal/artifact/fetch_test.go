package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/errs"
)

var chartBytes = []byte("FAKE-CHART-TGZ-DO-NOT-USE")

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

type repo struct {
	srv      *httptest.Server
	requests atomic.Int32
}

func newRepo(t *testing.T, index string, chart []byte) *repo {
	t.Helper()
	r := &repo{}
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.requests.Add(1)
		switch req.URL.Path {
		case "/charts/index.yaml":
			_, _ = w.Write([]byte(index))
		case "/charts/demo-1.0.0.tgz":
			_, _ = w.Write(chart)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

const index = `apiVersion: v1
entries:
  demo:
    - version: 1.0.0
      urls: [demo-1.0.0.tgz]
    - version: 0.9.0
      urls: [demo-0.9.0.tgz]
  insecure:
    - version: 1.0.0
      urls: ["http://charts.example.com/insecure-1.0.0.tgz"]
`

func chart(r *repo, name, digest string) compat.Chart {
	return compat.Chart{Name: name, Repo: r.srv.URL + "/charts", Version: "1.0.0", Digest: digest}
}

func TestFetchVerifiesAndCaches(t *testing.T) {
	t.Parallel()
	r := newRepo(t, index, chartBytes)
	f := &Fetcher{Client: r.srv.Client(), CacheDir: t.TempDir()}
	c := chart(r, "demo", digestOf(chartBytes))
	for i := range 2 {
		b, err := f.Fetch(context.Background(), c)
		if err != nil || string(b) != string(chartBytes) {
			t.Fatalf("fetch %d = %q, %v", i, b, err)
		}
	}
	if n := r.requests.Load(); n != 2 { // index + chart once; then cache
		t.Fatalf("requests = %d, want 2", n)
	}
	// A corrupted cache entry is detected and re-downloaded.
	p := filepath.Join(f.CacheDir, "sha256-"+strings.TrimPrefix(c.Digest, "sha256:")+".tgz")
	if err := os.WriteFile(p, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := f.Fetch(context.Background(), c); err != nil || string(b) != string(chartBytes) {
		t.Fatalf("refetch = %q, %v", b, err)
	}
}

// 200-AC10: a chart whose digest differs from the matrix is refused and
// never cached.
func TestFetchDigestMismatch(t *testing.T) {
	t.Parallel()
	r := newRepo(t, index, []byte("FAKE-TAMPERED-CHART"))
	f := &Fetcher{Client: r.srv.Client(), CacheDir: t.TempDir()}
	b, err := f.Fetch(context.Background(), chart(r, "demo", digestOf(chartBytes)))
	if errs.CodeOf(err) != errs.EArtifactDigest || b != nil {
		t.Fatalf("Fetch = %q, %v; want E_ARTIFACT_DIGEST", b, err)
	}
	if ents, _ := os.ReadDir(f.CacheDir); len(ents) != 0 {
		t.Fatalf("cache has %d entries after a mismatch", len(ents))
	}
}

func TestFetchErrors(t *testing.T) {
	t.Parallel()
	r := newRepo(t, index, chartBytes)
	ok := digestOf(chartBytes)
	tests := []struct {
		name string
		c    compat.Chart
		f    Fetcher
		want string
	}{
		{"not in index", chart(r, "absent", ok), Fetcher{}, "not found in repository index"},
		{"http repository", compat.Chart{Name: "demo", Repo: "http://charts.example.com", Version: "1.0.0", Digest: ok}, Fetcher{}, "only https://"},
		{"ftp repository", compat.Chart{Name: "demo", Repo: "ftp://charts.example.com", Version: "1.0.0", Digest: ok}, Fetcher{}, "only https://, oci:// and embedded://"},
		{"index points to http", chart(r, "insecure", ok), Fetcher{}, "non-https"},
		{"bad digest", chart(r, "demo", "sha256:XYZ"), Fetcher{}, "not sha256"},
		{"chart too large", chart(r, "demo", ok), Fetcher{MaxChartSize: 4}, "larger than"},
		{"index too large", chart(r, "demo", ok), Fetcher{MaxIndexSize: 4}, "larger than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := tt.f
			f.Client = r.srv.Client()
			_, err := f.Fetch(context.Background(), tt.c)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}
