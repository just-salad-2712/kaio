package cli

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/just-salad-2712/kaio/internal/rbac"
)

// The service proxy path names the Service exactly as the
// kaio-reader-metrics Role's resourceNames entry (spec 200 §4.8).
func TestServiceProxyMatchesRBACName(t *testing.T) {
	t.Parallel()
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + "?" + r.URL.RawQuery
		_, _ = w.Write([]byte(`{"status":"success"}`))
	}))
	defer srv.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	svc := rbac.MetricsService{Namespace: "monitoring", Name: "prometheus-operated", Port: 9090}
	b, err := serviceProxy(cs)(svc)(t.Context(), "/api/v1/query", url.Values{"query": {"up"}})
	if err != nil || string(b) != `{"status":"success"}` {
		t.Fatalf("%s %v", b, err)
	}
	want := "/api/v1/namespaces/monitoring/services/" + svc.ProxyName() + "/proxy/api/v1/query?query=up"
	if got != want {
		t.Errorf("path %q, want %q", got, want)
	}
}

// spec 220 AC11: the API server certificate expiry is taken from the TLS
// handshakes the client already makes.
func TestServingCertRecorder(t *testing.T) {
	t.Parallel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	s := &servingCert{}
	c := &http.Client{Transport: s.wrap(srv.Client().Transport)}
	if !s.notAfter().IsZero() {
		t.Fatal("expiry known before any handshake")
	}
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if got, want := s.notAfter(), srv.Certificate().NotAfter; !got.Equal(want) {
		t.Errorf("notAfter = %v, want %v", got, want)
	}
}
