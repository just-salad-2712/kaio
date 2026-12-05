// Package memory is the in-process Store backend, for tests and
// single-run CLI use (ADR-0005).
package memory

import (
	"context"
	"slices"
	"strconv"
	"sync"

	"github.com/just-salad-2712/kaio/pkg/store"
)

// Store is a concurrency-safe in-memory store.Store.
type Store struct {
	mu       sync.Mutex
	objects  map[store.Key]store.Object
	version  int
	watchers map[*watcher]struct{}
	// MaxSize limits Data; 0 means 1 MiB.
	MaxSize int
}

type watcher struct {
	prefix store.Key
	ch     chan store.Event
}

var _ store.Store = (*Store)(nil)

// New returns an empty store.
func New() *Store {
	return &Store{objects: map[store.Key]store.Object{}, watchers: map[*watcher]struct{}{}}
}

func clone(o store.Object) store.Object {
	o.Data = slices.Clone(o.Data)
	return o
}

func (s *Store) check(o *store.Object) error {
	if err := o.Key.Validate(); err != nil {
		return err
	}
	limit := s.MaxSize
	if limit == 0 {
		limit = 1 << 20
	}
	if len(o.Data) > limit {
		return store.ErrTooLarge
	}
	return nil
}

// Get implements store.Store.
func (s *Store) Get(_ context.Context, key store.Key) (*store.Object, error) {
	if err := key.Validate(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	c := clone(o)
	return &c, nil
}

// List implements store.Store.
func (s *Store) List(_ context.Context, prefix store.Key, opts store.ListOptions) ([]store.Object, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []store.Object
	for k, o := range s.objects {
		if k.HasPrefix(prefix) {
			out = append(out, clone(o))
		}
	}
	slices.SortFunc(out, func(a, b store.Object) int {
		switch {
		case a.Key < b.Key:
			return -1
		case a.Key > b.Key:
			return 1
		}
		return 0
	})
	if opts.Limit > 0 && len(out) > opts.Limit {
		out = out[:opts.Limit]
	}
	return out, nil
}

// Create implements store.Store.
func (s *Store) Create(_ context.Context, obj *store.Object) error {
	if err := s.check(obj); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.objects[obj.Key]; ok {
		return store.ErrExists
	}
	s.put(obj, store.Added)
	return nil
}

// Update implements store.Store.
func (s *Store) Update(_ context.Context, obj *store.Object) error {
	if err := s.check(obj); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.objects[obj.Key]
	if !ok {
		return store.ErrNotFound
	}
	if cur.Version != obj.Version {
		return store.ErrConflict
	}
	s.put(obj, store.Modified)
	return nil
}

// Delete implements store.Store.
func (s *Store) Delete(_ context.Context, key store.Key, version string) error {
	if err := key.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.objects[key]
	if !ok {
		return store.ErrNotFound
	}
	if cur.Version != version {
		return store.ErrConflict
	}
	delete(s.objects, key)
	s.notify(store.Event{Type: store.Deleted, Object: clone(cur)})
	return nil
}

// Watch implements store.Store. Slow watchers do not block writers: the
// channel is buffered and events beyond the buffer are dropped.
func (s *Store) Watch(ctx context.Context, prefix store.Key) (<-chan store.Event, error) {
	w := &watcher{prefix: prefix, ch: make(chan store.Event, 256)}
	s.mu.Lock()
	s.watchers[w] = struct{}{}
	s.mu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		delete(s.watchers, w)
		close(w.ch)
		s.mu.Unlock()
	}()
	return w.ch, nil
}

// put stores obj with a new version and notifies watchers; s.mu is held.
func (s *Store) put(obj *store.Object, t store.EventType) {
	s.version++
	obj.Version = strconv.Itoa(s.version)
	stored := clone(*obj)
	s.objects[obj.Key] = stored
	s.notify(store.Event{Type: t, Object: clone(stored)})
}

func (s *Store) notify(e store.Event) {
	for w := range s.watchers {
		if e.Object.Key.HasPrefix(w.prefix) {
			select {
			case w.ch <- e:
			default:
			}
		}
	}
}
