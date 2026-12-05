package artifact

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/errs"
)

// newOCIRegistry serves demo:1.0.0 under /charts as an OCI chart artifact
// whose chart layer is layer.
func newOCIRegistry(t *testing.T, layer []byte) *httptest.Server {
	t.Helper()
	config := []byte(`{"name":"demo","version":"1.0.0","apiVersion":"v2"}`)
	blobs := map[string][]byte{digestOf(config): config, digestOf(layer): layer}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config":        map[string]any{"mediaType": "application/vnd.cncf.helm.config.v1+json", "digest": digestOf(config), "size": len(config)},
		"layers":        []any{map[string]any{"mediaType": "application/vnd.cncf.helm.chart.content.v1.tar+gzip", "digest": digestOf(layer), "size": len(layer)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		switch p := r.URL.Path; {
		case p == "/v2/":
		case p == "/v2/charts/demo/manifests/1.0.0" || p == "/v2/charts/demo/manifests/"+digestOf(manifest):
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Header().Set("Docker-Content-Digest", digestOf(manifest))
			body = manifest
		case strings.HasPrefix(p, "/v2/charts/demo/blobs/"):
			b, ok := blobs[strings.TrimPrefix(p, "/v2/charts/demo/blobs/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Docker-Content-Digest", digestOf(b))
			body = b
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A chart mirror (registry.chartMirror) is pulled over OCI and verified
// against the matrix digest like an HTTPS chart (spec 200 AC10, AC11).
func TestFetchOCI(t *testing.T) {
	t.Parallel()
	srv := newOCIRegistry(t, chartBytes)
	repo := "oci://" + strings.TrimPrefix(srv.URL, "https://") + "/charts"
	creds := filepath.Join(t.TempDir(), "registry.json") // no credentials: anonymous pull

	f := &Fetcher{Client: srv.Client(), RegistryConfig: creds}
	b, err := f.Fetch(context.Background(), compat.Chart{Name: "demo", Repo: repo, Version: "1.0.0", Digest: digestOf(chartBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(chartBytes) {
		t.Fatalf("got %q", b)
	}

	_, err = f.Fetch(context.Background(), compat.Chart{Name: "demo", Repo: repo, Version: "1.0.0", Digest: digestOf([]byte("other"))})
	if errs.CodeOf(err) != errs.EArtifactDigest {
		t.Fatalf("err = %v, want E_ARTIFACT_DIGEST", err)
	}
	_, err = f.Fetch(context.Background(), compat.Chart{Name: "absent", Repo: repo, Version: "1.0.0", Digest: digestOf(chartBytes)})
	if err == nil || !strings.Contains(err.Error(), "pull") {
		t.Fatalf("err = %v, want a pull error", err)
	}
}
