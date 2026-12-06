package server

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/just-salad-2712/kaio/pkg/store"
)

// Local mode cookies: kaio ui serves plain HTTP on loopback, where the
// __Host- prefix (which needs Secure) cannot be used.
const (
	LocalSessionCookie = "kaio-local-session"
	LocalCSRFCookie    = "kaio-local-csrf"
	// LocalTokenTTL bounds how long the printed link works.
	LocalTokenTTL = 5 * time.Minute
	// LocalGroup is the only group in local mode.
	LocalGroup = "kaio:local"
)

// Local is the local mode of kaio ui (spec 500 §4.4): the server runs on
// the user's machine with their kubeconfig, and one browser exchanges the
// one-time token of the printed URL for a session. The session key lives
// in memory only.
type Local struct {
	// User names the kubeconfig identity in audit records.
	User string

	aead    cipher.AEAD
	mu      sync.Mutex
	token   string
	expires time.Time
	used    bool
}

// NewLocal returns a local mode and its one-time token, valid until
// now + LocalTokenTTL.
func NewLocal(user string, now time.Time) (*Local, string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", fmt.Errorf("local session key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, "", fmt.Errorf("local session key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, "", fmt.Errorf("local session key: %w", err)
	}
	tok, err := randomToken()
	if err != nil {
		return nil, "", err
	}
	return &Local{User: user, aead: aead, token: tok, expires: now.Add(LocalTokenTTL)}, tok, nil
}

// redeem accepts tok once, before it expires.
func (l *Local) redeem(tok string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used || now.After(l.expires) || !constantEqual(tok, l.token) {
		return false
	}
	l.used = true
	return true
}

// errNoBearer refuses bearer tokens: in local mode only the browser that
// redeemed the link is let in.
var errNoBearer = fmt.Errorf("%w: local mode takes no bearer tokens", ErrUnauthenticated)

type denyBearer struct{}

func (denyBearer) Authenticate(context.Context, string) (Identity, error) {
	return Identity{}, errNoBearer
}

// localLogin redeems the one-time token for a session (spec 500 AC11).
func (s *Server) localLogin(w http.ResponseWriter, r *http.Request) {
	start := s.opts.Now()
	l := s.opts.Local
	ck, _ := s.uiCookies()
	if !l.redeem(r.URL.Query().Get("token"), start) {
		s.opts.Metrics.authFailures.WithLabelValues("invalid").Inc()
		page(w, http.StatusUnauthorized, "Link expired", ck.signInText, "")
		return
	}
	now := start.Unix()
	v, err := seal(ck.aead, ck.session, session{User: "local:" + l.User, Groups: []string{LocalGroup}, Login: now, Seen: now})
	if err != nil {
		s.opts.Log.Error("local login", "error", errors.Unwrap(err))
		page(w, http.StatusInternalServerError, "Sign-in failed", "Restart kaio ui.", "")
		return
	}
	ck.set(w, ck.session, v, SessionAbsolute)
	s.auditLogin(r.Context(), Identity{Name: "local:" + l.User}, "login", store.AuditSuccess, "", start)
	// Drop the token from the address bar and history.
	http.Redirect(w, r, "/", http.StatusFound)
}
