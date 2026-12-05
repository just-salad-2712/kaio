package images

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const fakeToken = "FAKE-TOKEN-DO-NOT-USE"

// Resolve follows the anonymous Bearer token flow and returns the digest
// the registry serves for the tag.
func TestResolve(t *testing.T) {
	t.Parallel()
	const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.URL.Query().Get("scope") != "repository:demo/app:pull" {
				http.Error(w, "bad scope", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"token":"` + fakeToken + `"}`))
		case "/v2/demo/app/manifests/v1":
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="demo",scope="repository:demo/app:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if !strings.Contains(r.Header.Get("Accept"), "image.index") {
				http.Error(w, "index not accepted", http.StatusBadRequest)
				return
			}
			w.Header().Set("Docker-Content-Digest", digest)
		case "/v2/demo/bad/manifests/v1":
			w.Header().Set("Docker-Content-Digest", "md5:nope")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")

	got, err := Resolve(context.Background(), srv.Client(), host+"/demo/app:v1")
	if err != nil || got != digest {
		t.Fatalf("Resolve = %q, %v; want %s", got, err, digest)
	}
	for ref, want := range map[string]string{
		host + "/demo/app":       "no tag",
		host + "/demo/absent:v1": "404",
		host + "/demo/bad:v1":    "no sha256 digest",
	} {
		if _, err := Resolve(context.Background(), srv.Client(), ref); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Resolve(%s) error = %v, want %q", ref, err, want)
		}
	}
}
