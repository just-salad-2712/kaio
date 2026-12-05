// Package store defines KAIO's persistence interfaces (ADR-0005): runtime
// state behind Store and the append-only audit log behind AuditSink.
// Core code never imports a database driver; backends implement these
// interfaces and pass the shared conformance suite (pkg/store/conformance).
package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Errors returned by every backend. Match them with errors.Is.
var (
	ErrNotFound = errors.New("store: not found")
	// ErrExists: Create on a key that already exists.
	ErrExists = errors.New("store: already exists")
	// ErrConflict: the object's Version is not the current version.
	ErrConflict = errors.New("store: version conflict")
	// ErrTooLarge: the object exceeds the backend's size limit.
	ErrTooLarge = errors.New("store: object too large")
)

// Key names an object: "/"-separated segments of lowercase letters, digits
// and '-', each starting and ending with a letter or digit, e.g.
// "installation/demo-cluster". At most 200 characters.
type Key string

var segment = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// Validate reports whether k is well formed.
func (k Key) Validate() error {
	if k == "" || len(k) > 200 {
		return fmt.Errorf("store: invalid key length %d", len(k))
	}
	for _, s := range strings.Split(string(k), "/") {
		if !segment.MatchString(s) {
			return fmt.Errorf("store: invalid key %q", string(k))
		}
	}
	return nil
}

// HasPrefix reports whether k is prefix or below it ("a" covers "a" and
// "a/b", not "ab"). The empty prefix covers every key.
func (k Key) HasPrefix(prefix Key) bool {
	return prefix == "" || k == prefix || strings.HasPrefix(string(k), string(prefix)+"/")
}

// Object is a stored value. Version is set by the backend; Create ignores
// it, Update and Delete require the current one (optimistic concurrency).
type Object struct {
	Key     Key
	Version string
	Data    []byte
}

// ListOptions bound a List call.
type ListOptions struct {
	// Limit is the maximum number of objects; 0 means no limit.
	Limit int
}

// EventType is the kind of change a Watch reports.
type EventType string

// Event types.
const (
	Added    EventType = "Added"
	Modified EventType = "Modified"
	Deleted  EventType = "Deleted"
)

// Event is one change under a watched prefix.
type Event struct {
	Type   EventType
	Object Object
}

// Store holds runtime state (plans, records, status).
type Store interface {
	Get(ctx context.Context, key Key) (*Object, error)
	// List returns objects under prefix, sorted by key.
	List(ctx context.Context, prefix Key, opts ListOptions) ([]Object, error)
	Create(ctx context.Context, obj *Object) error
	Update(ctx context.Context, obj *Object) error
	Delete(ctx context.Context, key Key, version string) error
	// Watch reports changes under prefix until ctx is done; the channel
	// is closed then.
	Watch(ctx context.Context, prefix Key) (<-chan Event, error)
}

// AuditResult is the outcome an audit record reports.
type AuditResult string

// Audit results.
const (
	AuditStarted  AuditResult = "started"
	AuditSuccess  AuditResult = "success"
	AuditFailure  AuditResult = "failure"
	AuditRollback AuditResult = "rollback"
	AuditRefused  AuditResult = "refused"
)

// AuditEvent is one audit record (spec 001 §4, spec 200 §5). It carries
// hashes, names and codes only, never configuration values or Secret data.
type AuditEvent struct {
	Time        time.Time   `json:"time"`
	Actor       string      `json:"actor"`
	Command     string      `json:"command"`
	ArgsHash    string      `json:"argsHash,omitempty"`
	Platform    string      `json:"platform,omitempty"`
	PlanHash    string      `json:"planHash,omitempty"`
	Addon       string      `json:"addon,omitempty"`
	Result      AuditResult `json:"result"`
	Code        string      `json:"code,omitempty"`
	KAIOVersion string      `json:"kaioVersion,omitempty"`
	// MCP calls (spec 300 §4.5): transport, client name/version from
	// initialize, tool (or resource/prompt) name, duration and bytes
	// returned. Arguments are never recorded, only ArgsHash.
	Transport  string `json:"transport,omitempty"`
	Client     string `json:"client,omitempty"`
	Tool       string `json:"tool,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
}

// AuditSink is an append-only destination for audit records.
type AuditSink interface {
	Write(ctx context.Context, e AuditEvent) error
}
