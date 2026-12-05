package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/just-salad-2712/kaio/pkg/store"
)

// RingSize is the number of audit records the UI shows (spec 500 §4.2).
const RingSize = 1000

// ringMaxBytes keeps one replica's persisted records inside one store object.
const ringMaxBytes = 800 << 10

const ringPrefix store.Key = "audit/replicas"

// Ring is an AuditSink keeping the last RingSize records of this replica in
// memory; Persist stores them in kaio-system so every replica can show the
// records of all (spec 500 §4.2 audit view).
type Ring struct {
	// Replica names this replica's object (a lower-case DNS label).
	Replica string
	Store   store.Store

	mu   sync.Mutex
	recs []store.AuditEvent
}

var _ store.AuditSink = (*Ring)(nil)

// Write implements store.AuditSink.
func (r *Ring) Write(_ context.Context, e store.AuditEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = append(r.recs, e)
	if n := len(r.recs) - RingSize; n > 0 {
		r.recs = slices.Delete(r.recs, 0, n)
	}
	return nil
}

func (r *Ring) snapshot() []store.AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.recs)
}

func (r *Ring) key() store.Key { return ringPrefix + "/" + store.Key(r.Replica) }

// Persist stores this replica's records, newest kept when they exceed the
// object size limit.
func (r *Ring) Persist(ctx context.Context) error {
	recs := r.snapshot()
	var b []byte
	for {
		var err error
		if b, err = json.Marshal(recs); err != nil {
			return fmt.Errorf("audit ring: encode: %w", err)
		}
		if len(b) <= ringMaxBytes || len(recs) == 0 {
			break
		}
		recs = recs[len(recs)/4+1:]
	}
	o, err := r.Store.Get(ctx, r.key())
	switch {
	case errors.Is(err, store.ErrNotFound):
		err = r.Store.Create(ctx, &store.Object{Key: r.key(), Data: b})
	case err == nil:
		o.Data = b
		err = r.Store.Update(ctx, o)
	}
	if err != nil {
		return fmt.Errorf("audit ring: store: %w", err)
	}
	return nil
}

// Records returns the newest RingSize records of every replica, oldest
// first; this replica's in-memory records replace its stored ones.
func (r *Ring) Records(ctx context.Context) ([]store.AuditEvent, error) {
	all := r.snapshot()
	if r.Store != nil {
		objs, err := r.Store.List(ctx, ringPrefix, store.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("audit ring: list: %w", err)
		}
		for _, o := range objs {
			if o.Key == r.key() {
				continue
			}
			var recs []store.AuditEvent
			if err := json.Unmarshal(o.Data, &recs); err != nil {
				continue
			}
			all = append(all, recs...)
		}
	}
	slices.SortStableFunc(all, func(a, b store.AuditEvent) int { return a.Time.Compare(b.Time) })
	if n := len(all) - RingSize; n > 0 {
		all = all[n:]
	}
	return all, nil
}

// ReplicaName makes a store key segment from a pod name.
func ReplicaName(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "replica"
	}
	return out
}
