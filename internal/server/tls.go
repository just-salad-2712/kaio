package server

import (
	"crypto/tls"
	"fmt"
	"os"
	"sync"
	"time"
)

// certCheckInterval is how often the key pair files are checked for a
// renewed certificate (cert-manager rotates the Secret in place).
const certCheckInterval = 30 * time.Second

// TLSConfig returns a TLS 1.2+ configuration (spec 500 §4.5) serving the
// key pair in certFile and keyFile, reloaded when the files change.
func TLSConfig(certFile, keyFile string) (*tls.Config, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile, now: time.Now}
	if _, err := r.load(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// TLS 1.3 suites are not configurable; these are the TLS 1.2 AEAD
		// suites with forward secrecy.
		CipherSuites: []uint16{
			tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384, tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		},
		NextProtos:     []string{"h2", "http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return r.get() },
	}, nil
}

type certReloader struct {
	certFile, keyFile string
	now               func() time.Time

	mu      sync.Mutex
	cert    *tls.Certificate
	modTime time.Time
	checked time.Time
}

func (r *certReloader) load() (*tls.Certificate, error) {
	st, err := os.Stat(r.certFile)
	if err != nil {
		return nil, fmt.Errorf("tls certificate: %w", err)
	}
	c, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return nil, fmt.Errorf("tls key pair: %w", err)
	}
	r.mu.Lock()
	r.cert, r.modTime, r.checked = &c, st.ModTime(), r.now()
	r.mu.Unlock()
	return &c, nil
}

// get returns the current certificate, reloading it when the file
// changed; a failed reload keeps serving the previous one.
func (r *certReloader) get() (*tls.Certificate, error) {
	r.mu.Lock()
	cert, stale := r.cert, r.now().Sub(r.checked) >= certCheckInterval
	if stale {
		r.checked = r.now()
	}
	mod := r.modTime
	r.mu.Unlock()
	if !stale {
		return cert, nil
	}
	if st, err := os.Stat(r.certFile); err == nil && !st.ModTime().Equal(mod) {
		if c, err := r.load(); err == nil {
			return c, nil
		}
	}
	return cert, nil
}
