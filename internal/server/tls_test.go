package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeKeyPair writes a throwaway self-signed key pair generated at
// runtime (no key material in the repository).
func writeKeyPair(t *testing.T, dir, cn string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"kaio.example.com"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cf, kf := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err := os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cf, kf
}

func TestTLSConfigAndReload(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cf, kf := writeKeyPair(t, dir, "first")
	tc, err := TLSConfig(cf, kf)
	if err != nil {
		t.Fatal(err)
	}
	if tc.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion %x", tc.MinVersion)
	}
	if _, err := TLSConfig(filepath.Join(dir, "missing.crt"), kf); err == nil {
		t.Error("missing certificate accepted")
	}

	// TLS 1.1 is refused; TLS 1.2+ is served.
	ts := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), TLSConfig: tc, ReadHeaderTimeout: time.Second}
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ts.ServeTLS(l, "", "") }()
	defer func() { _ = ts.Close() }()
	dial := func(maxV uint16) error {
		d := &tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MaxVersion: maxV}}
		c, err := d.DialContext(context.Background(), "tcp", l.Addr().String())
		if err == nil {
			_ = c.Close()
		}
		return err
	}
	if dial(tls.VersionTLS11) == nil {
		t.Error("TLS 1.1 accepted")
	}
	if err := dial(tls.VersionTLS12); err != nil {
		t.Errorf("TLS 1.2: %v", err)
	}

	// A renewed key pair is served after the check interval.
	now := time.Now()
	r := &certReloader{certFile: cf, keyFile: kf, now: func() time.Time { return now }}
	if _, err := r.load(); err != nil {
		t.Fatal(err)
	}
	cn := func() string {
		c, err := r.get()
		if err != nil {
			t.Fatal(err)
		}
		x, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return x.Subject.CommonName
	}
	writeKeyPair(t, dir, "second")
	later := now.Add(time.Second)
	_ = os.Chtimes(cf, later, later)
	if cn() != "first" {
		t.Error("reloaded before the check interval")
	}
	now = now.Add(certCheckInterval)
	if cn() != "second" {
		t.Error("renewed certificate not served")
	}
	// A broken renewal keeps the previous certificate.
	if err := os.WriteFile(kf, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(cf, later.Add(time.Second), later.Add(time.Second))
	now = now.Add(certCheckInterval)
	if cn() != "second" {
		t.Error("broken renewal replaced the certificate")
	}
}
