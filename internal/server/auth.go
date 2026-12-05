package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Identity is an authenticated caller.
type Identity struct {
	Name   string   `json:"name"`
	Groups []string `json:"groups,omitempty"`
}

// Authenticator turns a bearer token into an identity.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Identity, error)
}

// ErrUnauthenticated means the token is missing, invalid or expired.
var ErrUnauthenticated = errors.New("unauthenticated")

// TokenReviewCreator is the part of the Kubernetes client a TokenReviewer
// needs (cs.AuthenticationV1().TokenReviews()).
type TokenReviewCreator interface {
	Create(ctx context.Context, tr *authenticationv1.TokenReview, opts metav1.CreateOptions) (*authenticationv1.TokenReview, error)
}

// tokenCacheTTL bounds how long a reviewed token is trusted without a new
// review; tokenCacheMax bounds the cache.
const (
	tokenCacheTTL = time.Minute
	tokenCacheMax = 1024
)

// TokenReviewer authenticates Kubernetes bearer tokens with TokenReview
// (spec 500 §4.4 kubernetes mode). Results are cached by token hash for a
// minute; tokens themselves are never stored.
type TokenReviewer struct {
	Reviews TokenReviewCreator
	// Audiences, when set, are the audiences a token must be valid for.
	Audiences []string
	Now       func() time.Time

	mu    sync.Mutex
	cache map[[32]byte]cachedIdentity
}

type cachedIdentity struct {
	id  Identity
	ok  bool
	exp time.Time
}

func (t *TokenReviewer) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Authenticate implements Authenticator.
func (t *TokenReviewer) Authenticate(ctx context.Context, token string) (Identity, error) {
	if token == "" {
		return Identity{}, ErrUnauthenticated
	}
	key := sha256.Sum256([]byte(token))
	t.mu.Lock()
	if c, ok := t.cache[key]; ok && t.now().Before(c.exp) {
		t.mu.Unlock()
		if !c.ok {
			return Identity{}, ErrUnauthenticated
		}
		return c.id, nil
	}
	t.mu.Unlock()
	r, err := t.Reviews.Create(ctx, &authenticationv1.TokenReview{Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: t.Audiences}}, metav1.CreateOptions{})
	if err != nil {
		// Not cached: the API server may be briefly unavailable.
		return Identity{}, fmt.Errorf("token review: %w", err)
	}
	c := cachedIdentity{exp: t.now().Add(tokenCacheTTL)}
	if r.Status.Authenticated && r.Status.Error == "" {
		c.ok = true
		c.id = Identity{Name: r.Status.User.Username, Groups: slices.Clone(r.Status.User.Groups)}
	}
	t.mu.Lock()
	if t.cache == nil || len(t.cache) >= tokenCacheMax {
		t.cache = map[[32]byte]cachedIdentity{}
	}
	t.cache[key] = c
	t.mu.Unlock()
	if !c.ok {
		return Identity{}, ErrUnauthenticated
	}
	return c.id, nil
}

// bearer returns the token of an "Authorization: Bearer" header.
func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// authorized reports whether id may view (spec 500 §4.4: a member of one
// of allowed). An empty allowed list authorizes nobody.
func authorized(id Identity, allowed []string) bool {
	for _, g := range id.Groups {
		if slices.Contains(allowed, g) {
			return true
		}
	}
	return false
}
