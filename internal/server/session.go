package server

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/just-salad-2712/kaio/internal/mcpserver"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Cookie names: the __Host- prefix pins them to this origin, Secure and
// Path=/ (ADR-0019).
const (
	SessionCookie = "__Host-kaio-session"
	LoginCookie   = "__Host-kaio-login"
	CSRFCookie    = "__Host-kaio-csrf"
)

// Session lifetimes (spec 500 §4.4).
const (
	SessionAbsolute = 8 * time.Hour
	SessionIdle     = time.Hour
	loginTTL        = 10 * time.Minute
	// seenEvery bounds how often a request re-seals the session.
	seenEvery = time.Minute
)

// session is the sealed content of SessionCookie. Groups keeps only the
// allowed groups the user is in, so the cookie stays small.
type session struct {
	User   string   `json:"u"`
	Groups []string `json:"g,omitempty"`
	Login  int64    `json:"l"`
	Seen   int64    `json:"s"`
}

// loginState is the sealed content of LoginCookie during a login.
type loginState struct {
	State    string `json:"st"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Exp      int64  `json:"e"`
}

func constantEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// seal encrypts and authenticates v for the cookie name (bound as
// additional data, so one cookie cannot stand in for another).
func seal(aead cipher.AEAD, name string, v any) (string, error) {
	pt, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("seal: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("seal: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, pt, []byte(name))), nil
}

var errBadCookie = errors.New("cookie: invalid")

func unseal(aead cipher.AEAD, name, value string, v any) error {
	b, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(b) < aead.NonceSize() {
		return errBadCookie
	}
	pt, err := aead.Open(nil, b[:aead.NonceSize()], b[aead.NonceSize():], []byte(name))
	if err != nil {
		return errBadCookie
	}
	if err := json.Unmarshal(pt, v); err != nil {
		return errBadCookie
	}
	return nil
}

func setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, newCookie(name, value, maxAge))
}

func newCookie(name, value string, maxAge time.Duration) *http.Cookie {
	c := &http.Cookie{Name: name, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode}
	if maxAge < 0 {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(maxAge.Seconds())
	}
	return c
}

// uiCookies names and seals the session and CSRF cookies of one mode.
type uiCookies struct {
	aead          cipher.AEAD
	session, csrf string
	// plainHTTP is set only for kaio ui on loopback, which serves plain
	// HTTP: its cookies cannot be Secure.
	plainHTTP bool
	// signIn is the 401 page's link and text.
	signIn, signInText string
}

func (u uiCookies) set(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	c := newCookie(name, value, maxAge)
	if u.plainHTTP {
		// kaio ui serves plain HTTP on 127.0.0.1 only (spec 500 §4.5), where
		// not every browser stores a Secure cookie; HttpOnly and
		// SameSite=Strict still hold.
		c = &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: c.MaxAge, HttpOnly: true, SameSite: http.SameSiteStrictMode} //nolint:gosec // G124: loopback plain HTTP, see above
	}
	http.SetCookie(w, c)
}

// uiCookies returns the cookies of the UI's mode: oidc or local.
func (s *Server) uiCookies() (uiCookies, error) {
	if l := s.opts.Local; l != nil {
		return uiCookies{aead: l.aead, session: LocalSessionCookie, csrf: LocalCSRFCookie, plainHTTP: true,
			signInText: "Open the link kaio ui printed. Each link works once; restart kaio ui for a new one."}, nil
	}
	st, err := s.opts.OIDC.state()
	if err != nil {
		return uiCookies{}, err
	}
	return uiCookies{aead: st.aead, session: SessionCookie, csrf: CSRFCookie, signIn: "/login",
		signInText: "Sign in with your identity provider to view KAIO."}, nil
}

// currentSession returns the valid session of r, if any.
func (s *Server) currentSession(r *http.Request, ck uiCookies) (session, bool) {
	c, err := r.Cookie(ck.session)
	if err != nil {
		return session{}, false
	}
	var ss session
	if unseal(ck.aead, ck.session, c.Value, &ss) != nil {
		return session{}, false
	}
	now := s.opts.Now()
	if now.Sub(time.Unix(ss.Login, 0)) > SessionAbsolute || now.Sub(time.Unix(ss.Seen, 0)) > SessionIdle {
		return session{}, false
	}
	return ss, true
}

type csrfKey struct{}

// csrfToken returns the CSRF token the UI chain put in the context.
func csrfToken(ctx context.Context) string {
	t, _ := ctx.Value(csrfKey{}).(string)
	return t
}

// uiChain authenticates a Web UI route by session cookie (oidc mode),
// then authorizes, rate-limits and measures like chain. Without a
// session it answers 401 with a sign-in link.
func (s *Server) uiChain(route string, h http.Handler) http.Handler {
	m := s.opts.Metrics
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.opts.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		defer func() { m.observe(route, r.Method, rec.code, s.opts.Now().Sub(start)) }()
		ck, err := s.uiCookies()
		if err != nil {
			page(rec, http.StatusServiceUnavailable, "Sign-in unavailable", "The identity provider has not been reached yet. Try again shortly.", "")
			return
		}
		ss, ok := s.currentSession(r, ck)
		if !ok {
			reason := "missing"
			if _, err := r.Cookie(ck.session); err == nil {
				reason = "invalid"
				ck.set(rec, ck.session, "", -1)
			}
			m.authFailures.WithLabelValues(reason).Inc()
			page(rec, http.StatusUnauthorized, "Sign in", ck.signInText, ck.signIn)
			return
		}
		id := Identity{Name: ss.User, Groups: ss.Groups}
		if !authorized(id, s.opts.AllowedGroups) {
			m.authFailures.WithLabelValues("forbidden").Inc()
			s.writeAudit(r.Context(), id, r, route, store.AuditFailure, mcpserver.EForbidden, start)
			page(rec, http.StatusForbidden, "Not allowed", "Your account is not in a group allowed to view KAIO.", "")
			return
		}
		if wait, ok := s.apiRate.allow(id.Name); !ok {
			m.rateLimited.WithLabelValues(route).Inc()
			rec.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			page(rec, http.StatusTooManyRequests, "Too many requests", "Wait a moment and reload.", "")
			return
		}
		now := s.opts.Now()
		if now.Sub(time.Unix(ss.Seen, 0)) >= seenEvery {
			ss.Seen = now.Unix()
			if v, err := seal(ck.aead, ck.session, ss); err == nil {
				ck.set(rec, ck.session, v, SessionAbsolute)
			}
		}
		token := ""
		if c, err := r.Cookie(ck.csrf); err == nil && len(c.Value) >= 32 {
			token = c.Value
		} else if token, err = randomToken(); err == nil {
			ck.set(rec, ck.csrf, token, SessionAbsolute)
		}
		ctx := context.WithValue(context.WithValue(r.Context(), identityKey{}, id), csrfKey{}, token)
		h.ServeHTTP(rec, r.WithContext(ctx))
	})
}

// anonChain measures and rate-limits the unauthenticated login routes by
// client address.
func (s *Server) anonChain(route string, h http.HandlerFunc) http.Handler {
	m := s.opts.Metrics
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.opts.Now()
		rec := &statusRecorder{ResponseWriter: w, code: http.StatusOK}
		defer func() { m.observe(route, r.Method, rec.code, s.opts.Now().Sub(start)) }()
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if wait, ok := s.apiRate.allow("addr:" + host); !ok {
			m.rateLimited.WithLabelValues(route).Inc()
			rec.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			page(rec, http.StatusTooManyRequests, "Too many requests", "Wait a moment and try again.", "")
			return
		}
		h(rec, r)
	})
}

// login starts Authorization Code + PKCE (ADR-0019).
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	st, err := s.opts.OIDC.state()
	if err != nil {
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "The identity provider has not been reached yet. Try again shortly.", "")
		return
	}
	state, err1 := randomToken()
	nonce, err2 := randomToken()
	if err := errors.Join(err1, err2); err != nil {
		s.opts.Log.Error("login", "error", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Try again.", "/login")
		return
	}
	ls := loginState{State: state, Nonce: nonce, Verifier: oauth2.GenerateVerifier(), Exp: s.opts.Now().Add(loginTTL).Unix()}
	v, err := seal(st.aead, LoginCookie, ls)
	if err != nil {
		s.opts.Log.Error("login", "error", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Try again.", "/login")
		return
	}
	setCookie(w, LoginCookie, v, loginTTL)
	http.Redirect(w, r, st.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(ls.Verifier)), http.StatusFound)
}

// callback completes the login: state, code exchange with the PKCE
// verifier, ID token (issuer, audience, signature, expiry, nonce), then
// allowedGroups. Every outcome with an identity is audited.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	start := s.opts.Now()
	fail := func(reason string) {
		s.opts.Metrics.authFailures.WithLabelValues("invalid").Inc()
		s.opts.Log.Warn("login failed", "reason", reason)
		page(w, http.StatusUnauthorized, "Sign-in failed", "The sign-in could not be completed. Start again.", "/login")
	}
	st, err := s.opts.OIDC.state()
	if err != nil {
		page(w, http.StatusServiceUnavailable, "Sign-in unavailable", "The identity provider has not been reached yet. Try again shortly.", "")
		return
	}
	c, err := r.Cookie(LoginCookie)
	setCookie(w, LoginCookie, "", -1)
	var ls loginState
	if err != nil || unseal(st.aead, LoginCookie, c.Value, &ls) != nil || s.opts.Now().Unix() > ls.Exp {
		fail("no or expired login state")
		return
	}
	q := r.URL.Query()
	if q.Get("error") != "" {
		fail("the identity provider returned an error")
		return
	}
	if !constantEqual(q.Get("state"), ls.State) || q.Get("code") == "" {
		fail("state mismatch")
		return
	}
	ctx := oidc.ClientContext(r.Context(), st.client)
	tok, err := st.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(ls.Verifier))
	if err != nil {
		fail("code exchange failed")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	id, _, err := s.opts.OIDC.verify(ctx, st.verifier, raw, ls.Nonce)
	if err != nil {
		fail("invalid ID token")
		return
	}
	if !authorized(id, s.opts.AllowedGroups) {
		s.opts.Metrics.authFailures.WithLabelValues("forbidden").Inc()
		s.auditLogin(r.Context(), id, "login", store.AuditFailure, mcpserver.EForbidden, start)
		page(w, http.StatusForbidden, "Not allowed", "Your account is not in a group allowed to view KAIO.", "")
		return
	}
	now := s.opts.Now()
	ss := session{User: id.Name, Login: now.Unix(), Seen: now.Unix()}
	for _, g := range id.Groups {
		if slices.Contains(s.opts.AllowedGroups, g) {
			ss.Groups = append(ss.Groups, g)
		}
	}
	v, err := seal(st.aead, SessionCookie, ss)
	if err != nil {
		s.opts.Log.Error("login", "error", err)
		page(w, http.StatusInternalServerError, "Sign-in failed", "Try again.", "/login")
		return
	}
	setCookie(w, SessionCookie, v, SessionAbsolute)
	s.auditLogin(r.Context(), id, "login", store.AuditSuccess, "", start)
	http.Redirect(w, r, "/", http.StatusFound)
}

// logout clears the session; it needs the CSRF double-submit token.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	start := s.opts.Now()
	ck, err := s.uiCookies()
	if err != nil {
		page(w, http.StatusServiceUnavailable, "Sign-out unavailable", "Try again shortly.", "")
		return
	}
	c, err := r.Cookie(ck.csrf)
	sent := r.Header.Get("X-CSRF-Token")
	if sent == "" {
		sent = r.PostFormValue("csrf")
	}
	if err != nil || len(c.Value) < 32 || !constantEqual(sent, c.Value) {
		page(w, http.StatusForbidden, "Sign-out refused", "The request was not sent from KAIO. Reload the page and try again.", "")
		return
	}
	if ss, ok := s.currentSession(r, ck); ok {
		s.auditLogin(r.Context(), Identity{Name: ss.User}, "logout", store.AuditSuccess, "", start)
	}
	ck.set(w, ck.session, "", -1)
	ck.set(w, ck.csrf, "", -1)
	page(w, http.StatusOK, "Signed out", "You are signed out of KAIO.", ck.signIn)
}

func (s *Server) auditLogin(ctx context.Context, id Identity, command string, res store.AuditResult, code string, start time.Time) {
	ev := store.AuditEvent{
		Actor: id.Name, Command: command, Transport: "http", Result: res, Code: code,
		DurationMs: s.opts.Now().Sub(start).Milliseconds(), KAIOVersion: s.opts.Version,
	}
	if err := s.audit.Write(context.WithoutCancel(ctx), ev); err != nil {
		s.opts.Log.Error("audit write failed", "error", err)
	}
}
