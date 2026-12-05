package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"golang.org/x/time/rate"

	"github.com/just-salad-2712/kaio/internal/audit"
	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// CSP is ADR-0008's Content-Security-Policy.
const CSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// securityHeaders sets the spec 500 §4.5 headers on every response.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", CSP)
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "accelerometer=(), camera=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), payment=(), usb=(), interest-cohort=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

type identityKey struct{}

// identityFrom returns the identity chain put in the context.
func identityFrom(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// chain authenticates, authorizes, rate-limits, measures and (for API
// routes) audits a route. route is the registered pattern, the only
// request-derived metric label.
func (s *Server) chain(route string, lim *limiter, auditCall bool, h http.Handler) http.Handler {
	m := s.opts.Metrics
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.opts.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		defer func() { m.observe(route, r.Method, rec.code, s.opts.Now().Sub(start)) }()

		id, err := s.opts.Auth.Authenticate(r.Context(), bearer(r))
		if err != nil {
			reason := "invalid"
			if !errors.Is(err, ErrUnauthenticated) {
				reason = "error"
				s.opts.Log.Error("authentication failed", "route", route, "error", err)
			} else if bearer(r) == "" {
				reason = "missing"
			}
			m.authFailures.WithLabelValues(reason).Inc()
			rec.Header().Set("WWW-Authenticate", `Bearer realm="kaio"`)
			writeError(rec, http.StatusUnauthorized, &mcpserver.Error{Code: "E_UNAUTHENTICATED", Message: "a valid bearer token is required"})
			return
		}
		if !authorized(id, s.opts.AllowedGroups) {
			m.authFailures.WithLabelValues("forbidden").Inc()
			s.writeAudit(r.Context(), id, r, route, store.AuditFailure, mcpserver.EForbidden, start)
			writeError(rec, http.StatusForbidden, &mcpserver.Error{Code: mcpserver.EForbidden, Message: "the identity is not in an allowed group"})
			return
		}
		if wait, ok := lim.allow(id.Name); !ok {
			m.rateLimited.WithLabelValues(route).Inc()
			rec.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			writeError(rec, http.StatusTooManyRequests, &mcpserver.Error{Code: mcpserver.ERateLimited, Message: "too many requests", Hint: "retry after the Retry-After seconds"})
			return
		}
		ctx := context.WithValue(r.Context(), identityKey{}, id)
		h.ServeHTTP(rec, r.WithContext(ctx))
		if auditCall {
			res := store.AuditSuccess
			if rec.code >= 400 {
				res = store.AuditFailure
			}
			s.writeAudit(ctx, id, r, route, res, rec.errCode, start)
		}
	})
}

func (s *Server) writeAudit(ctx context.Context, id Identity, r *http.Request, route string, res store.AuditResult, code string, start time.Time) {
	ev := store.AuditEvent{
		Actor: id.Name, Command: "api " + route, Transport: "http", Result: res, Code: code,
		DurationMs: s.opts.Now().Sub(start).Milliseconds(), KAIOVersion: s.opts.Version,
		// The query holds the arguments: recorded as a hash only.
		ArgsHash: audit.HashArgs([]string{r.URL.Path, r.URL.RawQuery}),
	}
	if err := s.audit.Write(context.WithoutCancel(ctx), ev); err != nil {
		s.opts.Log.Error("audit write failed", "error", err)
	}
}

// withTokenInfo hands the authenticated identity to the MCP SDK, whose
// requests then carry it as TokenInfo.UserID (the audit actor).
func withTokenInfo(next http.Handler) http.Handler {
	verify := func(ctx context.Context, _ string, _ *http.Request) (*auth.TokenInfo, error) {
		id, ok := identityFrom(ctx)
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: id.Name, Expiration: time.Now().Add(tokenCacheTTL)}, nil
	}
	return auth.RequireBearerToken(verify, nil)(next)
}

type statusRecorder struct {
	http.ResponseWriter
	code    int
	errCode string
	wrote   bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wrote {
		s.code, s.wrote = code, true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wrote = true
	n, err := s.ResponseWriter.Write(b)
	if err != nil {
		return n, fmt.Errorf("write response: %w", err)
	}
	return n, nil
}

// Flush supports streamed MCP responses.
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// writeError writes a JSON error body.
func writeError(w http.ResponseWriter, code int, e *mcpserver.Error) {
	if rec, ok := w.(*statusRecorder); ok {
		rec.errCode = e.Code
	}
	writeJSON(w, code, struct {
		Error *mcpserver.Error `json:"error"`
	}{e})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		code = http.StatusInternalServerError
		b = []byte(`{"error":{"code":"E_INTERNAL","message":"encode response"}}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

// limiterMax bounds the identities tracked; idle ones are dropped first.
const limiterMax = 10000

// limiter is a token bucket per identity.
type limiter struct {
	perMinute int
	now       func() time.Time

	mu sync.Mutex
	m  map[string]*bucket
}

type bucket struct {
	lim  *rate.Limiter
	seen time.Time
}

func newLimiter(perMinute int, now func() time.Time) *limiter {
	return &limiter{perMinute: perMinute, now: now, m: map[string]*bucket{}}
}

// allow takes a token for key, or reports how long until one is free.
func (l *limiter) allow(key string) (time.Duration, bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.m[key]
	if !ok {
		if len(l.m) >= limiterMax {
			for k, v := range l.m {
				if now.Sub(v.seen) > time.Minute {
					delete(l.m, k)
				}
			}
		}
		b = &bucket{lim: rate.NewLimiter(rate.Limit(float64(l.perMinute)/60), l.perMinute)}
		l.m[key] = b
	}
	b.seen = now
	r := b.lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return d, false
	}
	return 0, true
}
