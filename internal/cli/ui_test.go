package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var uiURL = regexp.MustCompile(`http://\S+/ui/login\?token=\S+`)

// Spec 500 AC11: kaio ui binds to 127.0.0.1 only; the token works once.
func TestUICommand(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(lifecycleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	var out, errOut lockedBuffer
	done := make(chan error, 1)
	f := &uiFlags{cluster: clusterFlags{file: cfg}, auditLog: filepath.Join(dir, "audit.jsonl")}
	go func() { done <- runUI(ctx, f, &out, &errOut) }()
	var link string
	for deadline := time.Now().Add(10 * time.Second); link == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		link = uiURL.FindString(out.String())
	}
	if link == "" {
		cancel()
		t.Fatalf("no URL: %q %q (%v)", out.String(), errOut.String(), <-done)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if host, _, _ := net.SplitHostPort(u.Host); host != "127.0.0.1" {
		t.Errorf("listens on %s", u.Host)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// get returns the status and the number of cookies set.
	get := func(s string) (int, int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, len(resp.Cookies())
	}
	if code, n := get(link); code != http.StatusFound || n == 0 {
		t.Errorf("first use: %d, %d cookies", code, n)
	}
	if code, _ := get(link); code != http.StatusUnauthorized {
		t.Errorf("second use: %d", code)
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("runUI: %v", err)
	}
	if b, err := os.ReadFile(f.auditLog); err != nil || !bytes.Contains(b, []byte("login")) {
		t.Errorf("audit log: %s %v", b, err)
	}
}
