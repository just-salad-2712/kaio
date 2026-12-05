package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// MinSessionKeyBytes is the shortest accepted session key (ADR-0019).
const MinSessionKeyBytes = 32

// errNotDiscovered means the issuer has not been reached yet.
var errNotDiscovered = errors.New("oidc: issuer not discovered yet")

// OIDC implements the oidc auth mode (spec 500 §4.4, ADR-0019): bearer
// JWTs from the issuer on the API and MCP, and the browser login whose
// sessions are cookies sealed with SessionKey.
type OIDC struct {
	IssuerURL    string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// GroupsClaim is the claim with the user's groups; "" means groups.
	GroupsClaim string
	// Scopes are requested besides openid; nil means email and profile.
	Scopes []string
	// SessionKey seals cookies; at least MinSessionKeyBytes.
	SessionKey []byte
	// HTTPClient reaches the issuer; nil means a client with a 30s
	// timeout that honours HTTPS_PROXY.
	HTTPClient *http.Client
	Now        func() time.Time

	mu       sync.Mutex
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
	client   *http.Client
	aead     cipher.AEAD
	cache    map[[32]byte]cachedIdentity
}

func (o *OIDC) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Discover reads the issuer's discovery document. Until it succeeds,
// bearer tokens and logins fail and Ready reports an error.
func (o *OIDC) Discover(ctx context.Context) error {
	if len(o.SessionKey) < MinSessionKeyBytes {
		return fmt.Errorf("oidc: the session key has %d bytes, want at least %d", len(o.SessionKey), MinSessionKeyBytes)
	}
	k := sha256.Sum256(o.SessionKey)
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return fmt.Errorf("oidc: session key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("oidc: session key: %w", err)
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second, Transport: http.DefaultTransport}
	}
	// The provider keeps hc (not ctx) for JWKS refreshes.
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, hc), o.IssuerURL)
	if err != nil {
		return fmt.Errorf("oidc: discovery of %s: %w", o.IssuerURL, err)
	}
	scopes := o.Scopes
	if scopes == nil {
		scopes = []string{"email", "profile"}
	}
	conf := &oauth2.Config{
		ClientID: o.ClientID, ClientSecret: o.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: o.RedirectURL,
		Scopes: append([]string{oidc.ScopeOpenID}, scopes...),
	}
	v := p.Verifier(&oidc.Config{ClientID: o.ClientID, Now: o.now})
	o.mu.Lock()
	defer o.mu.Unlock()
	o.verifier, o.oauth, o.client, o.aead = v, conf, hc, aead
	return nil
}

// Ready reports whether discovery has succeeded.
func (o *OIDC) Ready() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.verifier == nil {
		return errNotDiscovered
	}
	return nil
}

type oidcState struct {
	verifier *oidc.IDTokenVerifier
	oauth    *oauth2.Config
	client   *http.Client
	aead     cipher.AEAD
}

func (o *OIDC) state() (oidcState, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.verifier == nil {
		return oidcState{}, errNotDiscovered
	}
	return oidcState{o.verifier, o.oauth, o.client, o.aead}, nil
}

// Authenticate implements Authenticator: token must be a JWT signed by
// the issuer, for ClientID, unexpired. Results are cached by token hash
// for at most a minute and never past the token's expiry.
func (o *OIDC) Authenticate(ctx context.Context, token string) (Identity, error) {
	if token == "" {
		return Identity{}, ErrUnauthenticated
	}
	st, err := o.state()
	if err != nil {
		return Identity{}, err
	}
	key := sha256.Sum256([]byte(token))
	now := o.now()
	o.mu.Lock()
	if c, ok := o.cache[key]; ok && now.Before(c.exp) {
		o.mu.Unlock()
		if !c.ok {
			return Identity{}, ErrUnauthenticated
		}
		return c.id, nil
	}
	o.mu.Unlock()

	id, exp, err := o.verify(oidc.ClientContext(ctx, st.client), st.verifier, token, "")
	if err != nil && !errors.Is(err, ErrUnauthenticated) {
		return Identity{}, err
	}
	ok := err == nil
	until := now.Add(tokenCacheTTL)
	if ok && exp.Before(until) {
		until = exp
	}
	o.mu.Lock()
	if o.cache == nil || len(o.cache) >= tokenCacheMax {
		o.cache = map[[32]byte]cachedIdentity{}
	}
	o.cache[key] = cachedIdentity{id: id, ok: ok, exp: until}
	o.mu.Unlock()
	if !ok {
		return Identity{}, ErrUnauthenticated
	}
	return id, nil
}

// verify checks raw with v and, when nonce is set, its nonce claim. Any
// token problem is ErrUnauthenticated; the reason is never echoed.
func (o *OIDC) verify(ctx context.Context, v *oidc.IDTokenVerifier, raw, nonce string) (Identity, time.Time, error) {
	tok, err := v.Verify(ctx, raw)
	if err != nil {
		return Identity{}, time.Time{}, fmt.Errorf("%w: %w", ErrUnauthenticated, err)
	}
	if nonce != "" && !constantEqual(tok.Nonce, nonce) {
		return Identity{}, time.Time{}, fmt.Errorf("%w: nonce mismatch", ErrUnauthenticated)
	}
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return Identity{}, time.Time{}, fmt.Errorf("%w: claims: %w", ErrUnauthenticated, err)
	}
	name := tok.Subject
	if email, _ := claims["email"].(string); email != "" {
		if verified, _ := claims["email_verified"].(bool); verified {
			name = email
		}
	}
	if name == "" {
		return Identity{}, time.Time{}, fmt.Errorf("%w: no subject", ErrUnauthenticated)
	}
	gc := o.GroupsClaim
	if gc == "" {
		gc = "groups"
	}
	var groups []string
	switch g := claims[gc].(type) {
	case string:
		groups = []string{g}
	case []any:
		for _, v := range g {
			if s, ok := v.(string); ok {
				groups = append(groups, s)
			}
		}
	}
	return Identity{Name: "oidc:" + name, Groups: groups}, tok.Expiry, nil
}
