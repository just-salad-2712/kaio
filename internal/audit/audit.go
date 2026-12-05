// Package audit writes audit records as JSON lines to stdout or a file
// (spec 001 §4, ADR-0005 AuditSink).
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Writer is an AuditSink that appends one JSON object per line to w.
type Writer struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
}

var _ store.AuditSink = (*Writer)(nil)

// NewWriter returns a sink writing to w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w, now: time.Now} }

// Write implements store.AuditSink. Time and KAIOVersion are filled in
// when empty.
func (s *Writer) Write(_ context.Context, e store.AuditEvent) error {
	if e.Time.IsZero() {
		e.Time = s.now().UTC()
	}
	if e.KAIOVersion == "" {
		e.KAIOVersion = buildinfo.Get().Version
	}
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("audit: encode: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("audit: write: %w", err)
	}
	return nil
}

// OpenFile opens path for appending (created with mode 0600). Symlinks are
// refused so the audit log cannot be redirected.
func OpenFile(path string) (*os.File, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("audit: %s is a symlink", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600) //nolint:gosec // G304: path comes from the operator's kaio.yaml (spec.audit.path)
	if err != nil {
		return nil, fmt.Errorf("audit: open: %w", err)
	}
	return f, nil
}

// FromConfig returns the sink selected by spec.audit (default stdout) and
// a close function.
func FromConfig(spec *v1alpha1.AuditSpec, stdout io.Writer) (*Writer, func() error, error) {
	if spec == nil || spec.Sink == "" || spec.Sink == v1alpha1.AuditStdout {
		return NewWriter(stdout), func() error { return nil }, nil
	}
	f, err := OpenFile(spec.Path)
	if err != nil {
		return nil, nil, err
	}
	return NewWriter(f), f.Close, nil
}

// HashArgs returns a stable sha256 of command arguments, so records can be
// correlated without storing argument values.
func HashArgs(args []string) string {
	s := sha256.Sum256([]byte(strings.Join(args, "\x00")))
	return "sha256:" + hex.EncodeToString(s[:])
}
