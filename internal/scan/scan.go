// Package scan stores doctor reports for kaio-server (spec 500 §4.2,
// ADR-0017): each scan is chunked into objects of at most ChunkSize bytes
// under scans/data/<id>/, then described by scans/meta/<id>, written last.
// Only the last Keep complete scans are retained.
package scan

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/internal/redact"
	"github.com/just-salad-2712/kaio/pkg/store"
)

// Limits (spec 500 §4.2, AC17).
const (
	ChunkSize = 512 << 10
	Keep      = 3
)

const (
	metaPrefix store.Key = "scans/meta"
	dataPrefix store.Key = "scans/data"
)

// ErrNoScan is returned by Latest when no complete scan is stored.
var ErrNoScan = errors.New("scan: no complete scan stored")

// Meta describes a stored scan.
type Meta struct {
	ID          string         `json:"id"`
	StartedAt   time.Time      `json:"startedAt"`
	FinishedAt  time.Time      `json:"finishedAt"`
	KAIOVersion string         `json:"kaioVersion,omitempty"`
	Chunks      int            `json:"chunks"`
	Size        int            `json:"size"`
	SHA256      string         `json:"sha256"`
	Rules       int            `json:"rules"`
	Findings    int            `json:"findings"`
	RuleErrors  int            `json:"ruleErrors"`
	BySeverity  map[string]int `json:"bySeverity"`
}

// Scan is a stored scan read back.
type Scan struct {
	Meta   Meta
	Report *doctor.Report
}

// NewID returns a scan ID that sorts by start time.
func NewID(t time.Time) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return t.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func metaKey(id string) store.Key { return metaPrefix + "/" + store.Key(id) }
func dataKey(id string) store.Key { return dataPrefix + "/" + store.Key(id) }
func chunkKey(id string, n int) store.Key {
	return dataKey(id) + store.Key(fmt.Sprintf("/%04d", n))
}

// Save redacts rep and stores it under m.ID: chunks first, then the meta
// object, so a reader never sees a partial scan.
func Save(ctx context.Context, s store.Store, m Meta, rep *doctor.Report) (Meta, error) {
	rep, err := redact.Value(rep)
	if err != nil {
		return m, fmt.Errorf("scan: redact report: %w", err)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		return m, fmt.Errorf("scan: encode report: %w", err)
	}
	sum := sha256.Sum256(b)
	m.Size, m.SHA256 = len(b), hex.EncodeToString(sum[:])
	m.Rules, m.Findings, m.RuleErrors = len(rep.Rules), len(rep.Findings), len(rep.Errors)
	m.BySeverity = map[string]int{}
	for _, f := range rep.Findings {
		m.BySeverity[f.Severity.String()]++
	}
	m.Chunks = 0
	for off := 0; off < len(b) || m.Chunks == 0; off += ChunkSize {
		end := min(off+ChunkSize, len(b))
		if err := s.Create(ctx, &store.Object{Key: chunkKey(m.ID, m.Chunks), Data: b[off:end]}); err != nil {
			return m, fmt.Errorf("scan: store chunk %d: %w", m.Chunks, err)
		}
		m.Chunks++
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return m, fmt.Errorf("scan: encode meta: %w", err)
	}
	if err := s.Create(ctx, &store.Object{Key: metaKey(m.ID), Data: mb}); err != nil {
		return m, fmt.Errorf("scan: store meta: %w", err)
	}
	return m, nil
}

// List returns the metas of the complete scans, newest first.
func List(ctx context.Context, s store.Store) ([]Meta, error) {
	objs, err := s.List(ctx, metaPrefix, store.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("scan: list: %w", err)
	}
	var out []Meta
	for _, o := range objs {
		var m Meta
		if err := json.Unmarshal(o.Data, &m); err != nil {
			return nil, fmt.Errorf("scan: meta %s: %w", o.Key, err)
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Meta) int { return strings.Compare(b.ID, a.ID) })
	return out, nil
}

// Latest reads the newest complete scan.
func Latest(ctx context.Context, s store.Store) (*Scan, error) {
	ms, err := List(ctx, s)
	if err != nil {
		return nil, err
	}
	if len(ms) == 0 {
		return nil, ErrNoScan
	}
	return Read(ctx, s, ms[0])
}

// Read reassembles the report of m and checks its hash.
func Read(ctx context.Context, s store.Store, m Meta) (*Scan, error) {
	objs, err := s.List(ctx, dataKey(m.ID), store.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("scan: read %s: %w", m.ID, err)
	}
	if len(objs) != m.Chunks {
		return nil, fmt.Errorf("scan: %s has %d of %d chunks", m.ID, len(objs), m.Chunks)
	}
	var buf bytes.Buffer
	for i, o := range objs {
		if o.Key != chunkKey(m.ID, i) {
			return nil, fmt.Errorf("scan: %s: unexpected chunk %s", m.ID, o.Key)
		}
		buf.Write(o.Data)
	}
	sum := sha256.Sum256(buf.Bytes())
	if hex.EncodeToString(sum[:]) != m.SHA256 {
		return nil, fmt.Errorf("scan: %s: checksum mismatch", m.ID)
	}
	var rep doctor.Report
	if err := json.Unmarshal(buf.Bytes(), &rep); err != nil {
		return nil, fmt.Errorf("scan: decode %s: %w", m.ID, err)
	}
	return &Scan{Meta: m, Report: &rep}, nil
}

// Prune keeps the newest keep complete scans and deletes the rest,
// including the chunks of incomplete scans older than the oldest kept one
// (newer incomplete scans may still be being written).
func Prune(ctx context.Context, s store.Store, keep int) error {
	ms, err := List(ctx, s)
	if err != nil {
		return err
	}
	if len(ms) <= keep {
		return nil
	}
	oldestKept := ms[keep-1].ID
	for _, m := range ms[keep:] {
		if err := del(ctx, s, metaKey(m.ID)); err != nil {
			return err
		}
	}
	objs, err := s.List(ctx, dataPrefix, store.ListOptions{})
	if err != nil {
		return fmt.Errorf("scan: list chunks: %w", err)
	}
	for _, o := range objs {
		id, _, _ := strings.Cut(strings.TrimPrefix(string(o.Key), string(dataPrefix)+"/"), "/")
		if id < oldestKept {
			if err := s.Delete(ctx, o.Key, o.Version); err != nil && !errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("scan: delete %s: %w", o.Key, err)
			}
		}
	}
	return nil
}

func del(ctx context.Context, s store.Store, k store.Key) error {
	o, err := s.Get(ctx, k)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("scan: get %s: %w", k, err)
	}
	if err := s.Delete(ctx, k, o.Version); err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("scan: delete %s: %w", k, err)
	}
	return nil
}
