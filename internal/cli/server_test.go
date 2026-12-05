package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/scan"
	"github.com/just-salad-2712/kaio/internal/server"
	"github.com/just-salad-2712/kaio/pkg/store/memory"
)

const serverConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  server:
    enabled: ENABLED
    image: registry.example.com/kaio@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
    tls: {secretName: kaio-server-tls}
    ingress: {enabled: true, host: kaio.example.com}
    scanInterval: 5m
    auth:
      mode: MODE
      allowedGroups: [platform-team]
  addons:
    cert-manager:
      enabled: true
      issuers: [{name: selfsigned, selfSigned: {}}]
`

func loadServerConfig(t *testing.T, enabled, mode string) *config.Result {
	t.Helper()
	p := filepath.Join(t.TempDir(), "kaio.yaml")
	body := strings.NewReplacer("ENABLED", enabled, "MODE", mode).Replace(serverConfig)
	if mode == "oidc" {
		body = strings.Replace(body, "      allowedGroups:", "      oidc: {issuerURL: https://idp.example.com, clientID: kaio, clientSecretRef: {name: kaio-oidc}, sessionKeyRef: {name: kaio-session}}\n      allowedGroups:", 1)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	r := config.LoadFile(p, config.Options{})
	if !r.OK() {
		t.Fatalf("config: %+v", r.Diagnostics)
	}
	return r
}

func TestServerSettings(t *testing.T) {
	t.Parallel()
	ok := loadServerConfig(t, "true", "kubernetes")
	for _, tc := range []struct {
		name string
		r    *config.Result
		f    serverFlags
		want string // error substring; "" for success
	}{
		{"loopback plain HTTP", ok, serverFlags{listen: "127.0.0.1:8080"}, ""},
		{"TLS everywhere", ok, serverFlags{listen: ":8443", tlsCert: "c", tlsKey: "k"}, ""},
		{"plain HTTP everywhere", ok, serverFlags{listen: ":8443"}, server.ErrPlainHTTP.Error()},
		{"half TLS", ok, serverFlags{listen: ":8443", tlsCert: "c"}, "go together"},
		{"disabled", loadServerConfig(t, "false", "kubernetes"), serverFlags{listen: "127.0.0.1:8080"}, "spec.server.enabled"},
		{"oidc without session key", loadServerConfig(t, "true", "oidc"), serverFlags{listen: "127.0.0.1:8080"}, "--session-key-file"},
		{"oidc", loadServerConfig(t, "true", "oidc"), serverFlags{listen: "127.0.0.1:8080", sessionKeyFile: "key"}, ""},
		{"short interval", ok, serverFlags{listen: "127.0.0.1:8080", scanInterval: time.Second}, "below 1m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, interval, err := serverSettings(&tc.f, tc.r)
			if tc.want == "" {
				if err != nil || interval != 5*time.Minute || srv.Auth.AllowedGroups[0] != "platform-team" {
					t.Fatalf("%v %v %+v", err, interval, srv)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			var ue usageError
			if !errors.As(err, &ue) {
				t.Errorf("not a usage error: %v", err)
			}
		})
	}
}

// ADR-0019: secrets come from mounted files; the redirect URL defaults
// to the ingress host.
func TestNewOIDC(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	srv := loadServerConfig(t, "true", "oidc").Effective.Spec.Server
	f := &serverFlags{sessionKeyFile: write("key", strings.Repeat("k", 32)), clientSecretFile: write("secret", "FAKE-SECRET-DO-NOT-USE\n")}
	o, err := newOIDC(f, srv)
	if err != nil {
		t.Fatal(err)
	}
	if o.RedirectURL != "https://kaio.example.com/oauth2/callback" || o.ClientSecret != "FAKE-SECRET-DO-NOT-USE" || o.ClientID != "kaio" {
		t.Errorf("%+v", o)
	}
	f.sessionKeyFile = write("short", "short")
	if _, err := newOIDC(f, srv); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Errorf("short key: %v", err)
	}
}

type liveBackend struct {
	mcpserver.Backend
	runs int
}

func (l *liveBackend) Doctor(context.Context, doctor.Options) (*doctor.Report, error) {
	l.runs++
	return &doctor.Report{Platform: "demo-cluster", Findings: []doctor.Finding{}, Rules: []string{"live"}}, nil
}

func TestServerBackendServesLatestScan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	live := &liveBackend{}
	b := &serverBackend{live: live, store: st, now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Before the first scan, doctor runs live.
	rep, err := b.Doctor(ctx, doctor.Options{})
	if err != nil || live.runs != 1 || rep.Rules[0] != "live" {
		t.Fatalf("fallback: %v %+v", err, rep)
	}
	if _, err := b.latestMeta(ctx); !errors.Is(err, scan.ErrNoScan) {
		t.Errorf("latestMeta: %v", err)
	}

	stored := &doctor.Report{Platform: "demo-cluster",
		Rules: []string{"cert-manager.certificate-expiring", "security.cluster-admin-binding", "storage.pvc-pending"},
		Findings: []doctor.Finding{
			{ID: "cert-manager.certificate-expiring", Severity: doctor.High, Addon: "cert-manager", Message: "expires"},
			{ID: "security.cluster-admin-binding", Severity: doctor.Critical, Message: "privileged"},
			{ID: "storage.pvc-pending", Severity: doctor.Medium, Addon: "storage", Message: "pending"},
		},
		Errors: []doctor.RuleError{{Rule: "storage.pvc-pending", Error: "forbidden"}},
	}
	first, err := scan.Save(ctx, st, scan.Meta{ID: scan.NewID(now)}, stored)
	if err != nil {
		t.Fatal(err)
	}
	// Within the cache TTL the "no scan" answer is not cached, so the
	// stored scan is seen at once.
	rep, err = b.Doctor(ctx, doctor.Options{Security: true})
	if err != nil || len(rep.Findings) != 3 || live.runs != 1 {
		t.Fatalf("scan: %v %+v runs %d", err, rep, live.runs)
	}
	rep, _ = b.Doctor(ctx, doctor.Options{})
	if len(rep.Findings) != 2 || len(rep.Rules) != 2 {
		t.Errorf("without security: %+v", rep)
	}
	rep, _ = b.Doctor(ctx, doctor.Options{Addon: "storage"})
	if len(rep.Findings) != 1 || len(rep.Errors) != 1 || rep.Rules[0] != "storage.pvc-pending" {
		t.Errorf("addon filter: %+v", rep)
	}
	if len(stored.Findings) != 3 {
		t.Error("filter changed the cached report")
	}

	// A newer scan is picked up once the cache TTL has passed.
	second, err := scan.Save(ctx, st, scan.Meta{ID: scan.NewID(now.Add(time.Minute))}, &doctor.Report{Platform: "demo-cluster", Findings: []doctor.Finding{}, Rules: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := b.latestMeta(ctx); m.ID != first.ID {
		t.Errorf("cache ignored: %s", m.ID)
	}
	now = now.Add(scanCacheTTL)
	if m, _ := b.latestMeta(ctx); m.ID != second.ID {
		t.Errorf("newer scan not seen: %s", m.ID)
	}
}
