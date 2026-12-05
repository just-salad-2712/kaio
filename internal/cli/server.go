package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/rbac"
	"github.com/just-salad-2712/kaio/internal/scan"
	"github.com/just-salad-2712/kaio/internal/server"
	storekube "github.com/just-salad-2712/kaio/internal/store/kube"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// ringPersistInterval is how often a replica stores its audit ring.
const ringPersistInterval = 30 * time.Second

type serverFlags struct {
	cluster       clusterFlags
	listen        string
	metricsListen string
	tlsCert       string
	tlsKey        string
	namespace     string
	pod           string
	dirs          []string
	scanInterval  time.Duration
	// oidc mode: files mounted from the referenced Secrets (ADR-0019).
	clientSecretFile string
	sessionKeyFile   string
}

func newServerCommand() *cobra.Command {
	var f serverFlags
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Run kaio-server: the read-only REST API and MCP endpoint (in-cluster)",
		Long: `Server runs kaio-server (spec 500): a read-only REST API under
/api/v1alpha1 and MCP over streamable HTTP at /mcp, with Prometheus
metrics and probes on a separate port. The Helm chart installed with
spec.server.enabled runs it; it can also run locally against a kubeconfig.

Callers authenticate with a bearer token and must be in
spec.server.auth.allowedGroups. In kubernetes mode the token is checked
with a TokenReview; in oidc mode it must be a JWT from the issuer for the
client ID, and browsers sign in at /login (session key from
--session-key-file). Replicas elect a leader that
runs doctor every scanInterval and stores the reports in kaio-system.
Nothing else is written to the cluster.

Plain HTTP is only allowed on a loopback address; elsewhere pass
--tls-cert and --tls-key.`,
		Example: `  kaio server -f /etc/kaio/kaio.yaml --tls-cert /tls/tls.crt --tls-key /tls/tls.key
  kaio server -f kaio.yaml --listen 127.0.0.1:8080`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runServer(ctx, &f, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f.cluster.add(cmd, false)
	fl := cmd.Flags()
	fl.StringVar(&f.listen, "listen", ":8443", "address of the API and MCP endpoint")
	fl.StringVar(&f.metricsListen, "metrics-listen", ":9090", "address of /metrics, /healthz and /readyz (plain HTTP; restrict it with a NetworkPolicy)")
	fl.StringVar(&f.tlsCert, "tls-cert", "", "TLS certificate file (reloaded when it changes)")
	fl.StringVar(&f.tlsKey, "tls-key", "", "TLS private key file")
	fl.StringVar(&f.namespace, "namespace", envOr("POD_NAMESPACE", rbac.DefaultSystemNamespace), "namespace of the scan store, audit ring and leader Lease")
	fl.StringVar(&f.pod, "pod-name", envOr("POD_NAME", hostname()), "this replica's name (leader identity, audit ring)")
	fl.StringArrayVar(&f.dirs, "knowledge-dir", nil, "directory of local Markdown runbooks to index (repeatable)")
	fl.DurationVar(&f.scanInterval, "scan-interval", 0, "override spec.server.scanInterval")
	fl.StringVar(&f.clientSecretFile, "oidc-client-secret-file", "", "oidc mode: file with the client secret (omit for a public client)")
	fl.StringVar(&f.sessionKeyFile, "session-key-file", "", "oidc mode: file with the session cookie key (at least 32 bytes)")
	return cmd
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func hostname() string {
	if h, err := os.Hostname(); err == nil {
		return h
	}
	return "kaio-server"
}

// serverSettings checks the configuration and flags before anything
// connects.
func serverSettings(f *serverFlags, r *config.Result) (*v1alpha1.ServerSpec, time.Duration, error) {
	srv := r.Effective.Spec.Server
	if srv == nil || srv.Enabled == nil || !*srv.Enabled {
		return nil, 0, usageError{err: errors.New("spec.server.enabled is not true in the configuration")}
	}
	if srv.Auth.Mode == v1alpha1.AuthOIDC && f.sessionKeyFile == "" {
		return nil, 0, usageError{err: errors.New("oidc mode needs --session-key-file")}
	}
	if (f.tlsCert == "") != (f.tlsKey == "") {
		return nil, 0, usageError{err: errors.New("--tls-cert and --tls-key go together")}
	}
	if err := server.CheckListen(f.listen, f.tlsCert != ""); err != nil {
		return nil, 0, usageError{err: err}
	}
	interval := f.scanInterval
	if interval == 0 {
		d, err := time.ParseDuration(srv.ScanInterval)
		if err != nil {
			return nil, 0, fmt.Errorf("spec.server.scanInterval: %w", err)
		}
		interval = d
	}
	if interval < time.Minute {
		return nil, 0, usageError{err: fmt.Errorf("scan interval %s is below 1m", interval)}
	}
	return srv, interval, nil
}

// runServer logs JSON lines, audit records included, to out: stdout is
// the server's primary audit sink (spec 500 §4.2).
func runServer(ctx context.Context, f *serverFlags, out, errOut io.Writer) error {
	log := slog.New(slog.NewJSONHandler(out, nil))
	r := config.LoadFile(f.cluster.file, config.Options{AllowExternalPaths: f.cluster.allowExternal})
	if !r.OK() {
		return reportInvalid(errOut, r, f.cluster.file)
	}
	srv, interval, err := serverSettings(f, r)
	if err != nil {
		return err
	}
	k := knowledgeFlags{dirs: f.dirs, file: f.cluster.file, allowExternal: f.cluster.allowExternal}
	kb, err := k.load(errOut)
	if err != nil {
		return err
	}
	rc, err := kubeGetter(&f.cluster, r.Platform).ToRESTConfig()
	if err != nil {
		return fmt.Errorf("kubeconfig: %w", err)
	}
	rc.UserAgent = "kaio-server/" + buildinfo.Get().Version
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	s, err := scheme()
	if err != nil {
		return err
	}
	c, err := client.NewWithWatch(rc, client.Options{Scheme: s})
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	st := storekube.New(c, f.namespace)
	metrics := server.NewMetrics()
	live := &mcpBackend{flags: &f.cluster, cfg: r, warn: logWriter{log}, now: now}
	backend := &serverBackend{live: live, store: st, now: now, log: log}
	ring := &server.Ring{Replica: server.ReplicaName(f.pod), Store: st}
	var listening atomic.Bool
	opts := server.Options{Auth: &server.TokenReviewer{Reviews: cs.AuthenticationV1().TokenReviews()}}
	var loops []func(context.Context)
	if srv.Auth.Mode == v1alpha1.AuthOIDC {
		o, err := newOIDC(f, srv)
		if err != nil {
			return err
		}
		opts.Auth, opts.OIDC = nil, o
		loops = append(loops, func(ctx context.Context) { discoverOIDC(ctx, o, log) })
	}
	h, err := server.New(server.Options{
		Backend: backend, Knowledge: kb, Auth: opts.Auth, OIDC: opts.OIDC,
		AllowedGroups: srv.Auth.AllowedGroups, Audit: jsonAuditSink{log: log}, Ring: ring, LatestScan: backend.latestMeta,
		Ready: func() error {
			if !listening.Load() {
				return errors.New("not listening")
			}
			return nil
		},
		Metrics: metrics, Version: buildinfo.Get().Version, Log: log,
	})
	if err != nil {
		return err
	}
	scanner := &scan.Scanner{
		Store: st, Interval: interval, Version: buildinfo.Get().Version, Log: log, OnScan: metrics.ObserveScan,
		Run: func(ctx context.Context) (*doctor.Report, error) {
			return live.Doctor(ctx, doctor.Options{Security: true})
		},
	}
	return serve(ctx, f, h, &listening, log, append(loops,
		func(ctx context.Context) {
			scan.Lead(ctx, cs, f.namespace, f.pod, scan.DefaultElection, log, scanner.Loop)
		},
		func(ctx context.Context) { persistRing(ctx, ring, log) },
	))
}

// newOIDC reads the mounted Secret files (ADR-0019: the server never
// reads Secrets through the API).
func newOIDC(f *serverFlags, srv *v1alpha1.ServerSpec) (*server.OIDC, error) {
	oc := srv.Auth.OIDC
	key, err := os.ReadFile(f.sessionKeyFile)
	if err != nil {
		return nil, fmt.Errorf("session key: %w", err)
	}
	if len(key) < server.MinSessionKeyBytes {
		return nil, fmt.Errorf("session key in %s: %d bytes, want at least %d", f.sessionKeyFile, len(key), server.MinSessionKeyBytes)
	}
	var secret string
	if f.clientSecretFile != "" {
		b, err := os.ReadFile(f.clientSecretFile)
		if err != nil {
			return nil, fmt.Errorf("oidc client secret: %w", err)
		}
		secret = strings.TrimSpace(string(b))
	}
	redirect := oc.RedirectURL
	if redirect == "" && srv.Ingress != nil && srv.Ingress.Host != "" {
		redirect = "https://" + srv.Ingress.Host + "/oauth2/callback"
	}
	return &server.OIDC{
		IssuerURL: oc.IssuerURL, ClientID: oc.ClientID, ClientSecret: secret, RedirectURL: redirect,
		GroupsClaim: oc.GroupsClaim, Scopes: oc.Scopes, SessionKey: key,
	}, nil
}

// discoverOIDC retries discovery with backoff until it succeeds; until
// then /readyz fails, so a wrong issuer stops a rollout.
func discoverOIDC(ctx context.Context, o *server.OIDC, log *slog.Logger) {
	wait := time.Second
	for {
		err := o.Discover(ctx)
		if err == nil {
			log.Info("oidc issuer discovered", "issuer", o.IssuerURL)
			return
		}
		log.Error("oidc discovery failed", "error", err, "retry", wait.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

// serve runs the public and internal listeners and the background loops
// until ctx is done, then shuts down gracefully.
func serve(ctx context.Context, f *serverFlags, h *server.Server, listening *atomic.Bool, log *slog.Logger, loops []func(context.Context)) error {
	pub := server.HTTPServer(f.listen, h.Handler())
	if f.tlsCert != "" {
		tc, err := server.TLSConfig(f.tlsCert, f.tlsKey)
		if err != nil {
			return err
		}
		pub.TLSConfig = tc
	}
	internal := server.HTTPServer(f.metricsListen, h.Internal())
	var lc net.ListenConfig
	pl, err := lc.Listen(ctx, "tcp", f.listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	il, err := lc.Listen(ctx, "tcp", f.metricsListen)
	if err != nil {
		_ = pl.Close()
		return fmt.Errorf("listen: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errc := make(chan error, 2)
	run := func(fn func() error) {
		wg.Go(func() {
			if err := fn(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
				cancel()
			}
		})
	}
	run(func() error {
		if pub.TLSConfig != nil {
			return pub.ServeTLS(pl, "", "")
		}
		return pub.Serve(pl)
	})
	run(func() error { return internal.Serve(il) })
	for _, l := range loops {
		wg.Go(func() { l(ctx) })
	}
	listening.Store(true)
	log.Info("kaio-server listening", "listen", f.listen, "metrics", f.metricsListen, "tls", pub.TLSConfig != nil, "version", buildinfo.Get().Version)
	<-ctx.Done()
	listening.Store(false)
	sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer scancel()
	_ = pub.Shutdown(sctx)
	_ = internal.Shutdown(sctx)
	wg.Wait()
	close(errc)
	if err := <-errc; err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

func persistRing(ctx context.Context, ring *server.Ring, log *slog.Logger) {
	t := time.NewTicker(ringPersistInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			if err := ring.Persist(context.WithoutCancel(ctx)); err != nil {
				log.Error("storing the audit ring failed", "error", err)
			}
			return
		case <-t.C:
			if err := ring.Persist(ctx); err != nil {
				log.Error("storing the audit ring failed", "error", err)
			}
		}
	}
}

// jsonAuditSink writes audit records as log lines marked kind=audit.
type jsonAuditSink struct{ log *slog.Logger }

func (j jsonAuditSink) Write(ctx context.Context, e store.AuditEvent) error {
	j.log.LogAttrs(ctx, slog.LevelInfo, "audit", slog.String("kind", "audit"), slog.Any("record", e))
	return nil
}

type logWriter struct{ log *slog.Logger }

func (l logWriter) Write(p []byte) (int, error) {
	l.log.Warn(string(trimNewline(p)))
	return len(p), nil
}

func trimNewline(p []byte) []byte {
	for len(p) > 0 && (p[len(p)-1] == '\n' || p[len(p)-1] == '\r') {
		p = p[:len(p)-1]
	}
	return p
}

// scanCacheTTL bounds how stale the server's view of the latest scan
// may be.
const scanCacheTTL = 10 * time.Second

// serverBackend serves doctor from the latest stored scan, falling back
// to a live run before the first scan; everything else is live.
type serverBackend struct {
	live  mcpserver.Backend
	store store.Store
	now   func() time.Time
	log   *slog.Logger

	mu      sync.Mutex
	cached  *scan.Scan
	checked time.Time
}

var _ mcpserver.Backend = (*serverBackend)(nil)

func (b *serverBackend) Catalog(ctx context.Context) (*mcpserver.Catalog, error) {
	return b.live.Catalog(ctx)
}

func (b *serverBackend) Config(ctx context.Context) ([]byte, error) { return b.live.Config(ctx) }

func (b *serverBackend) Status(ctx context.Context) (*mcpserver.Status, error) {
	return b.live.Status(ctx)
}

func (b *serverBackend) Plan(ctx context.Context) (*mcpserver.PlanSummary, error) {
	return b.live.Plan(ctx)
}

func (b *serverBackend) Doctor(ctx context.Context, opts doctor.Options) (*doctor.Report, error) {
	sc, err := b.latest(ctx)
	if errors.Is(err, scan.ErrNoScan) {
		return b.live.Doctor(ctx, opts)
	}
	if err != nil {
		return nil, err
	}
	return filterReport(sc.Report, opts), nil
}

func (b *serverBackend) latestMeta(ctx context.Context) (*scan.Meta, error) {
	sc, err := b.latest(ctx)
	if err != nil {
		return nil, err
	}
	m := sc.Meta
	return &m, nil
}

// latest returns the newest stored scan, read again only when a newer
// one was stored.
func (b *serverBackend) latest(ctx context.Context) (*scan.Scan, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cached != nil && b.now().Sub(b.checked) < scanCacheTTL {
		return b.cached, nil
	}
	ms, err := scan.List(ctx, b.store)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, scan.ErrNoScan
	}
	if b.cached == nil || b.cached.Meta.ID != ms[0].ID {
		sc, err := scan.Read(ctx, b.store, ms[0])
		if err != nil {
			return nil, err
		}
		b.cached = sc
	}
	b.checked = b.now()
	return b.cached, nil
}

// filterReport keeps the rules, findings and errors that opts selects;
// the stored report holds every rule.
func filterReport(rep *doctor.Report, opts doctor.Options) *doctor.Report {
	sel := map[string]bool{}
	for _, r := range doctor.Select(doctor.AllRules(), opts) {
		sel[r.ID] = true
	}
	out := &doctor.Report{Platform: rep.Platform, Findings: []doctor.Finding{}, Rules: []string{}}
	for _, id := range rep.Rules {
		if sel[id] {
			out.Rules = append(out.Rules, id)
		}
	}
	for _, f := range rep.Findings {
		if sel[f.ID] {
			out.Findings = append(out.Findings, f)
		}
	}
	for _, e := range rep.Errors {
		if sel[e.Rule] {
			out.Errors = append(out.Errors, e)
		}
	}
	return out
}
