package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/just-salad-2712/kaio/pkg/store"
)

const testClientID = "kaio"

// mockIDP is an OIDC provider with discovery, JWKS and a token endpoint
// that enforces PKCE (spec 500 AC5).
type mockIDP struct {
	srv    *httptest.Server
	signer jose.Signer
	// other signs with a key the JWKS does not publish.
	other jose.Signer

	mu     sync.Mutex
	grants map[string]grant
}

type grant struct {
	challenge string
	claims    map[string]any
}

func newSigner(t *testing.T, kid string) (jose.Signer, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: kid}}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	return s, key
}

func newMockIDP(t *testing.T) *mockIDP {
	t.Helper()
	idp := &mockIDP{grants: map[string]grant{}}
	var key *rsa.PrivateKey
	idp.signer, key = newSigner(t, "k1")
	idp.other, _ = newSigner(t, "k2")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		u := idp.srv.URL
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": u, "authorization_endpoint": u + "/authorize", "token_endpoint": u + "/token", "jwks_uri": u + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"}, "response_types_supported": []string{"code"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		g, ok := idp.grants[r.PostFormValue("code")]
		delete(idp.grants, r.PostFormValue("code"))
		idp.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if !ok || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "opaque-access", "token_type": "Bearer", "expires_in": 3600,
			"id_token": idp.sign(t, idp.signer, g.claims),
		})
	})
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func (idp *mockIDP) sign(t *testing.T, s jose.Signer, claims map[string]any) string {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// claims returns valid claims for a member of platform-team.
func (idp *mockIDP) claims(nonce string) map[string]any {
	now := time.Now()
	c := map[string]any{
		"iss": idp.srv.URL, "aud": testClientID, "sub": "user-1", "email": "alice@example.com", "email_verified": true,
		"groups": []string{"platform-team", "other"}, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	if nonce != "" {
		c["nonce"] = nonce
	}
	return c
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func oidcHarness(t *testing.T, idp *mockIDP, clk *clock) *harness {
	t.Helper()
	o := &OIDC{
		IssuerURL: idp.srv.URL, ClientID: testClientID, ClientSecret: "FAKE-SECRET-DO-NOT-USE",
		RedirectURL: "https://kaio.example.com/oauth2/callback", HTTPClient: idp.srv.Client(),
		SessionKey: []byte(strings.Repeat("k", MinSessionKeyBytes)),
	}
	if err := o.Discover(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, func(opts *Options) {
		opts.Auth, opts.OIDC = nil, o
		if clk != nil {
			opts.Now = clk.now
		}
	})
	return h
}

type browser struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
	// plain: kaio ui's loopback cookies (not Secure, SameSite=Strict).
	plain bool
}

func (b *browser) do(method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	b.t.Helper()
	r := httptest.NewRequestWithContext(context.Background(), method, target, nil)
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
			continue
		}
		wantSecure, wantSite := true, http.SameSiteLaxMode
		if b.plain {
			wantSecure, wantSite = false, http.SameSiteStrictMode
		}
		if c.Name != "" && (c.Secure != wantSecure || !c.HttpOnly || c.SameSite != wantSite || c.Path != "/") {
			b.t.Errorf("cookie %s attributes: %+v", c.Name, c)
		}
		b.cookies[c.Name] = c
	}
	return w
}

// login runs the flow up to the callback; mutate changes the ID token
// claims the IdP will issue.
func (b *browser) login(idp *mockIDP, mutate func(map[string]any)) *httptest.ResponseRecorder {
	b.t.Helper()
	w := b.do(http.MethodGet, "/login", nil)
	if w.Code != http.StatusFound {
		b.t.Fatalf("/login: %d %s", w.Code, w.Body)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		b.t.Fatal(err)
	}
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" ||
		q.Get("client_id") != testClientID || !strings.Contains(q.Get("scope"), "openid") || q.Get("redirect_uri") != "https://kaio.example.com/oauth2/callback" {
		b.t.Fatalf("authorize URL %s", loc)
	}
	claims := idp.claims(q.Get("nonce"))
	if mutate != nil {
		mutate(claims)
	}
	code := "code-" + q.Get("state")[:8]
	idp.mu.Lock()
	idp.grants[code] = grant{challenge: q.Get("code_challenge"), claims: claims}
	idp.mu.Unlock()
	return b.do(http.MethodGet, "/oauth2/callback?code="+code+"&state="+url.QueryEscape(q.Get("state")), nil)
}

func newBrowser(t *testing.T, h *harness) *browser {
	return &browser{t: t, h: h.h, cookies: map[string]*http.Cookie{}}
}

// Spec 500 AC5: a login with the mock IdP succeeds; ID tokens with the
// wrong audience, issuer, nonce or an expired one are rejected.
func TestOIDCLogin(t *testing.T) {
	t.Parallel()
	idp := newMockIDP(t)
	h := oidcHarness(t, idp, nil)

	b := newBrowser(t, h)
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), `href="/login"`) {
		t.Fatalf("/ without session: %d %s", w.Code, w.Body)
	}
	w := b.login(idp, nil)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/" || b.cookies[SessionCookie] == nil {
		t.Fatalf("callback: %d %v", w.Code, w.Header())
	}
	if b.cookies[LoginCookie] != nil {
		t.Error("login cookie kept after the callback")
	}
	w = b.do(http.MethodGet, "/", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "oidc:alice@example.com") {
		t.Fatalf("/ with session: %d %s", w.Code, w.Body)
	}
	checkHeaders(t, "/", w.Header())
	// The session is for the UI only: the API takes bearer tokens.
	if w := b.do(http.MethodGet, "/api/v1alpha1/status", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("API with a session cookie: %d", w.Code)
	}
	recs := h.sink.all()
	if len(recs) == 0 || recs[len(recs)-1].Command != "login" || recs[len(recs)-1].Actor != "oidc:alice@example.com" || recs[len(recs)-1].Result != store.AuditSuccess {
		t.Errorf("audit %+v", recs)
	}

	for name, mutate := range map[string]func(map[string]any){
		"wrong audience": func(c map[string]any) { c["aud"] = "someone-else" },
		"wrong issuer":   func(c map[string]any) { c["iss"] = "https://idp.example.com" },
		"wrong nonce":    func(c map[string]any) { c["nonce"] = "not-the-nonce" },
		"no nonce":       func(c map[string]any) { delete(c, "nonce") },
		"expired":        func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() },
	} {
		b := newBrowser(t, h)
		if w := b.login(idp, mutate); w.Code != http.StatusUnauthorized || b.cookies[SessionCookie] != nil {
			t.Errorf("%s: %d, session %v", name, w.Code, b.cookies[SessionCookie] != nil)
		}
	}

	t.Run("outside allowedGroups", func(t *testing.T) {
		b := newBrowser(t, h)
		if w := b.login(idp, func(c map[string]any) { c["groups"] = []string{"other"} }); w.Code != http.StatusForbidden || b.cookies[SessionCookie] != nil {
			t.Fatalf("callback: %d", w.Code)
		}
		recs := h.sink.all()
		if last := recs[len(recs)-1]; last.Command != "login" || last.Result != store.AuditFailure {
			t.Errorf("audit %+v", last)
		}
	})
	t.Run("state mismatch and missing login state", func(t *testing.T) {
		b := newBrowser(t, h)
		b.do(http.MethodGet, "/login", nil)
		if w := b.do(http.MethodGet, "/oauth2/callback?code=x&state=forged", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("forged state: %d", w.Code)
		}
		if w := newBrowser(t, h).do(http.MethodGet, "/oauth2/callback?code=x&state=y", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("no login cookie: %d", w.Code)
		}
	})
	t.Run("tampered and foreign cookies", func(t *testing.T) {
		b := newBrowser(t, h)
		b.login(idp, nil)
		v := []byte(b.cookies[SessionCookie].Value)
		v[len(v)/2] ^= 1
		b.cookies[SessionCookie].Value = string(v)
		if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("tampered session: %d", w.Code)
		}
		// A login cookie is not a session, even though both are sealed.
		b2 := newBrowser(t, h)
		b2.do(http.MethodGet, "/login", nil)
		b2.cookies[SessionCookie] = &http.Cookie{Name: SessionCookie, Value: b2.cookies[LoginCookie].Value}
		if w := b2.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("login cookie as session: %d", w.Code)
		}
	})
}

// Bearer JWTs on the API (ADR-0019).
func TestOIDCBearer(t *testing.T) {
	t.Parallel()
	idp := newMockIDP(t)
	h := oidcHarness(t, idp, nil)
	tok := func(s jose.Signer, mutate func(map[string]any)) string {
		c := idp.claims("")
		if mutate != nil {
			mutate(c)
		}
		return idp.sign(t, s, c)
	}
	if w := h.do(http.MethodGet, "/api/v1alpha1/status", tok(idp.signer, nil)); w.Code != http.StatusOK {
		t.Fatalf("valid token: %d %s", w.Code, w.Body)
	}
	for name, raw := range map[string]string{
		"wrong audience": tok(idp.signer, func(c map[string]any) { c["aud"] = "someone-else" }),
		"wrong issuer":   tok(idp.signer, func(c map[string]any) { c["iss"] = "https://idp.example.com" }),
		"expired":        tok(idp.signer, func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }),
		"unknown key":    tok(idp.other, nil),
		"opaque":         "opaque-access",
		"jwt-shaped":     fakeJWT(),
	} {
		if w := h.do(http.MethodGet, "/api/v1alpha1/status", raw); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if w := h.do(http.MethodGet, "/mcp", tok(idp.signer, func(c map[string]any) { c["groups"] = "other" })); w.Code != http.StatusForbidden {
		t.Errorf("outsider: %d", w.Code)
	}
	// Unverified email: the subject is the identity.
	h.do(http.MethodGet, "/api/v1alpha1/status", tok(idp.signer, func(c map[string]any) { c["email_verified"] = false }))
	recs := h.sink.all()
	if last := recs[len(recs)-1]; last.Actor != "oidc:user-1" {
		t.Errorf("actor %q", last.Actor)
	}
	if strings.Contains(h.logs.String(), "alice@example.com") {
		t.Error("identity details in the logs")
	}
}

// Spec 500 §4.4: 8 h absolute and 1 h idle session timeouts.
func TestOIDCSessionLifetime(t *testing.T) {
	t.Parallel()
	idp := newMockIDP(t)
	clk := &clock{t: time.Now()}
	h := oidcHarness(t, idp, clk)

	b := newBrowser(t, h)
	b.login(idp, nil)
	clk.add(SessionIdle + time.Minute)
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized || b.cookies[SessionCookie] != nil {
		t.Errorf("idle session: %d", w.Code)
	}

	b = newBrowser(t, h)
	b.login(idp, nil)
	for elapsed := time.Duration(0); elapsed < SessionAbsolute-time.Hour; elapsed += 50 * time.Minute {
		clk.add(50 * time.Minute)
		if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusOK {
			t.Fatalf("active session after %s: %d", elapsed, w.Code)
		}
	}
	clk.add(SessionAbsolute)
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("session past the absolute timeout: %d", w.Code)
	}
}

// Spec 500 §4.4: logout needs the CSRF double-submit token.
func TestOIDCLogoutCSRF(t *testing.T) {
	t.Parallel()
	idp := newMockIDP(t)
	h := oidcHarness(t, idp, nil)
	b := newBrowser(t, h)
	b.login(idp, nil)
	if w := b.do(http.MethodGet, "/", nil); !strings.Contains(w.Body.String(), `name="csrf" value="`+b.cookies[CSRFCookie].Value+`"`) {
		t.Fatalf("no CSRF token in the page: %s", w.Body)
	}
	if w := b.do(http.MethodPost, "/logout", nil); w.Code != http.StatusForbidden || b.cookies[SessionCookie] == nil {
		t.Fatalf("logout without token: %d", w.Code)
	}
	if w := b.do(http.MethodPost, "/logout", map[string]string{"X-CSRF-Token": "x" + b.cookies[CSRFCookie].Value[1:]}); w.Code != http.StatusForbidden {
		t.Fatalf("logout with a wrong token: %d", w.Code)
	}
	if w := b.do(http.MethodPost, "/logout", map[string]string{"X-CSRF-Token": b.cookies[CSRFCookie].Value}); w.Code != http.StatusOK || b.cookies[SessionCookie] != nil {
		t.Fatalf("logout: %d", w.Code)
	}
	recs := h.sink.all()
	if last := recs[len(recs)-1]; last.Command != "logout" || last.Actor != "oidc:alice@example.com" {
		t.Errorf("audit %+v", last)
	}
	if w := b.do(http.MethodGet, "/", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", w.Code)
	}
}

func TestOIDCReadiness(t *testing.T) {
	t.Parallel()
	idp := newMockIDP(t)
	o := &OIDC{IssuerURL: idp.srv.URL, ClientID: testClientID, HTTPClient: idp.srv.Client(), SessionKey: []byte("short")}
	if err := o.Discover(context.Background()); err == nil {
		t.Error("short session key accepted")
	}
	h := newHarness(t, func(opts *Options) { opts.Auth, opts.OIDC = nil, o })
	probe := func() int {
		w := httptest.NewRecorder()
		h.srv.Internal().ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil))
		return w.Code
	}
	if probe() != http.StatusServiceUnavailable {
		t.Error("ready before discovery")
	}
	if w := h.do(http.MethodGet, "/login", ""); w.Code != http.StatusServiceUnavailable {
		t.Errorf("login before discovery: %d", w.Code)
	}
	o.SessionKey = []byte(strings.Repeat("k", MinSessionKeyBytes))
	o.IssuerURL = idp.srv.URL + "/wrong"
	if err := o.Discover(context.Background()); err == nil || probe() != http.StatusServiceUnavailable {
		t.Error("wrong issuer discovered")
	}
	o.IssuerURL = idp.srv.URL
	if err := o.Discover(context.Background()); err != nil || probe() != http.StatusOK {
		t.Errorf("discover: %v", err)
	}
}
