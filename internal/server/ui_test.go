package server

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/internal/doctor"
)

// costBackend adds a rightsizing finding for the Savings view.
type costBackend struct{ fakeBackend }

func (c costBackend) Doctor(ctx context.Context, o doctor.Options) (*doctor.Report, error) {
	rep, err := c.fakeBackend.Doctor(ctx, o)
	if err != nil {
		return nil, err
	}
	rep.Findings = append(rep.Findings,
		doctor.Finding{ID: "cost.pvc-oversized", Severity: doctor.Info, Resource: &doctor.Resource{Kind: "PersistentVolumeClaim", Namespace: "apps", Name: "data"},
			Message: "PVC apps/data uses 3% of 100Gi", Evidence: []doctor.Evidence{{Source: "estimated savings", Text: "7.60 USD/month (gp3 at 0.08 per GiB-month)"}}},
		doctor.Finding{ID: "cost.ebs-gp2-to-gp3", Severity: doctor.Info, Resource: &doctor.Resource{Kind: "PersistentVolume", Name: "pv-1"},
			Message: "pv-1 is gp2", Evidence: []doctor.Evidence{
				{Source: "estimated savings", Text: "999 USD/month", Untrusted: true},
				{Source: "estimated savings", Text: "2.40 USD/month"}}},
	)
	return rep, nil
}

func localHarness(t *testing.T, now time.Time) (*harness, string) {
	t.Helper()
	l, tok, err := NewLocal("kubernetes-admin", now)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(o *Options) {
		o.Auth, o.AllowedGroups, o.Local, o.Backend = nil, nil, l, costBackend{}
	})
	return h, tok
}

// Spec 500 AC11: the one-time token works once and expires; local mode
// takes no bearer tokens.
func TestLocalMode(t *testing.T) {
	t.Parallel()
	h, tok := localHarness(t, time.Now())
	b := &browser{t: t, h: h.h, cookies: map[string]*http.Cookie{}, plain: true}
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "kaio ui") {
		t.Fatalf("/ without session: %d %s", w.Code, w.Body)
	}
	if w := b.do(http.MethodGet, "/ui/login?token=x"+tok[1:], nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", w.Code)
	}
	w := b.do(http.MethodGet, "/ui/login?token="+tok, nil)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" || b.cookies[LocalSessionCookie] == nil {
		t.Fatalf("login: %d %v", w.Code, w.Header())
	}
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "local:kubernetes-admin") {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	other := &browser{t: t, h: h.h, cookies: map[string]*http.Cookie{}, plain: true}
	if w := other.do(http.MethodGet, "/ui/login?token="+tok, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("token reused: %d", w.Code)
	}
	if w := h.do(http.MethodGet, "/api/v1alpha1/status", viewerToken); w.Code != http.StatusUnauthorized {
		t.Errorf("bearer in local mode: %d", w.Code)
	}

	expired, tok2 := localHarness(t, time.Now().Add(-LocalTokenTTL-time.Second))
	eb := &browser{t: t, h: expired.h, cookies: map[string]*http.Cookie{}, plain: true}
	if w := eb.do(http.MethodGet, "/ui/login?token="+tok2, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("expired token: %d", w.Code)
	}
}

func signedIn(t *testing.T) (*harness, *browser) {
	t.Helper()
	h, tok := localHarness(t, time.Now())
	b := &browser{t: t, h: h.h, cookies: map[string]*http.Cookie{}, plain: true}
	if w := b.do(http.MethodGet, "/ui/login?token="+tok, nil); w.Code != http.StatusFound {
		t.Fatalf("login: %d", w.Code)
	}
	return h, b
}

// Spec 500 §4.3 pages; AC6 (headers part); AC7 (escaping part).
func TestUIPages(t *testing.T) {
	t.Parallel()
	_, b := signedIn(t)
	for _, p := range []string{"/", "/findings", "/findings?minSeverity=high&security=false", "/savings", "/knowledge?q=certificate", "/audit"} {
		w := b.do(http.MethodGet, p, nil)
		if w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
			continue
		}
		checkHeaders(t, p, w.Header())
		body := w.Body.String()
		if !strings.Contains(body, `<nav aria-label="Main">`) || !strings.Contains(body, `name="csrf"`) || strings.Contains(body, "<script") {
			t.Errorf("%s: layout:\n%s", p, body)
		}
	}
	if w := b.do(http.MethodGet, "/findings?minSeverity=high", nil); strings.Count(w.Body.String(), `href="/findings/`) != 1 {
		t.Errorf("severity filter:\n%s", w.Body)
	}
	// The plan fails in the fake backend: the page says why.
	if w := b.do(http.MethodGet, "/plan", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "not installed") {
		t.Errorf("plan: %d %s", w.Code, w.Body)
	}
	if w := b.do(http.MethodGet, "/findings/0000000000000000", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown finding: %d", w.Code)
	}

	// Finding detail: cluster text only inside the untrusted section,
	// escaped, with the token redacted.
	list := b.do(http.MethodGet, "/findings?minSeverity=high", nil).Body.String()
	i := strings.Index(list, `href="/findings/`)
	ref := list[i+len(`href="/findings/`) : i+len(`href="/findings/`)+16]
	w := b.do(http.MethodGet, "/findings/"+ref, nil)
	body := w.Body.String()
	sec := strings.Index(body, `<section class="untrusted"`)
	if w.Code != http.StatusOK || sec < 0 {
		t.Fatalf("finding: %d\n%s", w.Code, body)
	}
	if strings.Contains(body, "<script") || strings.Contains(body, fakeJWT()) || strings.Index(body, "IGNORE PREVIOUS") < sec {
		t.Errorf("untrusted text escaped and contained:\n%s", body)
	}
	if !strings.Contains(body[sec:], "&lt;script&gt;") {
		t.Errorf("script not shown as text:\n%s", body[sec:])
	}

	// Savings: KAIO's own estimates only, summed.
	sv := b.do(http.MethodGet, "/savings", nil).Body.String()
	if !strings.Contains(sv, "10.00") || strings.Contains(sv, "999") {
		t.Errorf("savings:\n%s", sv)
	}
}

func TestStaticAndSignInPage(t *testing.T) {
	t.Parallel()
	h, _ := localHarness(t, time.Now())
	a, err := loadUI()
	if err != nil {
		t.Fatal(err)
	}
	w := h.do(http.MethodGet, a.cssPath, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Errorf("css: %d %v", w.Code, w.Header())
	}
	checkHeaders(t, a.cssPath, w.Header())
	if w := h.do(http.MethodGet, "/static/other.css", ""); w.Code != http.StatusNotFound {
		t.Errorf("other static file: %d", w.Code)
	}
	if w := h.do(http.MethodGet, "/", ""); !strings.Contains(w.Body.String(), a.cssPath) {
		t.Errorf("sign-in page without the stylesheet:\n%s", w.Body)
	}
}

// ADR-0008: no template.HTML (or other unescaped type) in the UI code.
func TestNoUnescapedHTML(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"template.HTML(", "template.JS(", "template.CSS(", "template.URL(", "template.HTMLAttr("} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s uses %s", f, bad)
			}
		}
	}
}
