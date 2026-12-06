// Package server is kaio-server's HTTP layer (spec 500, ADR-0017): the
// REST API and MCP over streamable HTTP behind authentication,
// authorization, rate limits, security headers, request limits, audit and
// metrics. Handlers call the same core code as the CLI and the stdio MCP
// server (mcpserver.Backend, the knowledge base); nothing here writes to
// the cluster.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/just-salad-2712/kaio/internal/knowledge"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/internal/scan"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Default limits (spec 500 §4.5).
const (
	DefaultAPIPerMinute = 120
	DefaultMCPPerMinute = 60
	MaxBodyBytes        = 1 << 20
	MaxHeaderBytes      = 16 << 10
)

// Options configures a Server.
type Options struct {
	Backend   mcpserver.Backend
	Knowledge *knowledge.Base
	// Auth authenticates bearer tokens; AllowedGroups authorizes them
	// (spec 500 §4.4). An empty list authorizes nobody.
	Auth          Authenticator
	AllowedGroups []string
	// OIDC, in oidc mode, adds the browser login and the session-cookie
	// UI routes (ADR-0019); it is the Authenticator when Auth is nil.
	OIDC *OIDC
	// Local, for kaio ui, serves the Web UI to one browser on loopback; it
	// excludes OIDC.
	Local *Local
	// Audit is the primary audit sink (stdout); Ring, when set, also
	// receives every record and backs the audit API.
	Audit store.AuditSink
	Ring  *Ring
	// LatestScan, when set, describes the scan findings come from.
	LatestScan func(ctx context.Context) (*scan.Meta, error)
	// Ready reports readiness for /readyz; nil means ready.
	Ready func() error
	// APIPerMinute and MCPPerMinute are the per-identity rate limits; 0
	// means the default.
	APIPerMinute, MCPPerMinute int
	// MCPTimeout bounds one MCP call; 0 means mcpserver's default.
	MCPTimeout time.Duration
	Metrics    *Metrics
	Version    string
	Log        *slog.Logger
	Now        func() time.Time
}

// Server serves the public and internal handlers.
type Server struct {
	opts    Options
	audit   store.AuditSink
	apiRate *limiter
	mcpRate *limiter
	public  http.Handler
}

// New checks o and builds the handlers.
func New(o Options) (*Server, error) {
	if o.Auth == nil && o.OIDC != nil {
		o.Auth = o.OIDC
	}
	if o.Local != nil {
		if o.OIDC != nil {
			return nil, errors.New("server: Local and OIDC exclude each other")
		}
		if o.Auth == nil {
			o.Auth = denyBearer{}
		}
		if len(o.AllowedGroups) == 0 {
			o.AllowedGroups = []string{LocalGroup}
		}
	}
	if o.Backend == nil || o.Knowledge == nil || o.Auth == nil || o.Audit == nil {
		return nil, errors.New("server: Backend, Knowledge, Auth and Audit are required")
	}
	if len(o.AllowedGroups) == 0 {
		return nil, errors.New("server: allowedGroups is empty (E_SERVER_AUTH)")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Metrics == nil {
		o.Metrics = NewMetrics()
	}
	if o.APIPerMinute == 0 {
		o.APIPerMinute = DefaultAPIPerMinute
	}
	if o.MCPPerMinute == 0 {
		o.MCPPerMinute = DefaultMCPPerMinute
	}
	s := &Server{
		opts:    o,
		apiRate: newLimiter(o.APIPerMinute, o.Now),
		mcpRate: newLimiter(o.MCPPerMinute, o.Now),
	}
	s.audit = store.AuditSink(teeSink{now: o.Now, sinks: []store.AuditSink{o.Audit}})
	if o.Ring != nil {
		s.audit = teeSink{now: o.Now, sinks: []store.AuditSink{o.Audit, o.Ring}}
	}
	mcpSrv, err := mcpserver.New(mcpserver.Options{
		Backend: o.Backend, Knowledge: o.Knowledge, Audit: s.audit, Actor: "unknown",
		Transport: "http", Version: o.Version, Timeout: o.MCPTimeout, Warn: logWriter{o.Log}, Now: o.Now,
	})
	if err != nil {
		return nil, fmt.Errorf("server: mcp: %w", err)
	}
	s.public = s.routes(mcpSrv)
	return s, nil
}

// Handler is the public handler (API, MCP; the Web UI in M9).
func (s *Server) Handler() http.Handler { return s.public }

func (s *Server) routes(mcpSrv *mcp.Server) http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, s.chain(pattern, s.apiRate, true, h))
	}
	api("GET /api/v1alpha1/status", s.status)
	api("GET /api/v1alpha1/findings", s.findings)
	api("GET /api/v1alpha1/findings/{id}", s.finding)
	api("GET /api/v1alpha1/plan", s.plan)
	api("GET /api/v1alpha1/knowledge/search", s.search)
	api("GET /api/v1alpha1/audit", s.auditRecords)
	// The MCP calls are audited by mcpserver, one record per call.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: s.opts.Log})
	mux.Handle("/mcp", s.chain("/mcp", s.mcpRate, false, withTokenInfo(mcpHandler)))
	if s.opts.OIDC != nil {
		mux.Handle("GET /login", s.anonChain("/login", s.login))
		mux.Handle("GET /oauth2/callback", s.anonChain("/oauth2/callback", s.callback))
	}
	if s.opts.Local != nil {
		mux.Handle("GET /ui/login", s.anonChain("/ui/login", s.localLogin))
	}
	if s.opts.OIDC != nil || s.opts.Local != nil {
		mux.Handle("POST /logout", s.anonChain("/logout", s.logout))
		s.uiRoutes(mux)
	}
	// Everything else is authenticated too, so an anonymous client learns
	// nothing about which paths exist.
	mux.Handle("/", s.chain("/", s.apiRate, true, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, &mcpserver.Error{Code: mcpserver.ENotFound, Message: "no such route"})
	})))
	return securityHeaders(mux)
}

func (s *Server) oidcReady() error {
	if s.opts.OIDC == nil {
		return nil
	}
	return s.opts.OIDC.Ready()
}

// Internal is the handler of the separate metrics and probe port.
func (s *Server) Internal() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", s.opts.Metrics.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		for _, ready := range []func() error{s.opts.Ready, s.oidcReady} {
			if ready == nil {
				continue
			}
			if err := ready(); err != nil {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	return mux
}

// HTTPServer returns an http.Server for h with the spec 500 §4.5 limits.
func HTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr: addr, Handler: h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Long enough for a live doctor run behind an MCP call.
		WriteTimeout:   90 * time.Second,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: MaxHeaderBytes,
	}
}

// ErrPlainHTTP is returned by CheckListen for plain HTTP on a non-loopback
// address (spec 500 §4.5, AC10).
var ErrPlainHTTP = errors.New("plain HTTP is only allowed on a loopback address; configure TLS")

// CheckListen refuses plain HTTP on any address but loopback. An empty or
// unspecified host (":8443", "0.0.0.0:8443") listens everywhere and is not
// loopback.
func CheckListen(addr string, tls bool) error {
	if tls {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen address %q: %w", addr, ErrPlainHTTP)
}

// teeSink writes each record to every sink, with one timestamp.
type teeSink struct {
	now   func() time.Time
	sinks []store.AuditSink
}

func (t teeSink) Write(ctx context.Context, e store.AuditEvent) error {
	if e.Time.IsZero() {
		e.Time = t.now().UTC()
	}
	var errs []error
	for _, s := range t.sinks {
		errs = append(errs, s.Write(ctx, e))
	}
	return errors.Join(errs...)
}

// logWriter turns mcpserver warnings into log lines.
type logWriter struct{ log *slog.Logger }

func (l logWriter) Write(p []byte) (int, error) {
	l.log.Warn(string(trimNL(p)))
	return len(p), nil
}

func trimNL(p []byte) []byte {
	for len(p) > 0 && (p[len(p)-1] == '\n' || p[len(p)-1] == '\r') {
		p = p[:len(p)-1]
	}
	return p
}
