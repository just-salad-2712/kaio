// Package conformance is the shared test suite every store.Store backend
// must pass (ADR-0005 §3).
package conformance

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/pkg/store"
)

// Run runs the suite. newStore must return an empty store per call.
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Helper()
	t.Run("CRUD", func(t *testing.T) { testCRUD(t, newStore(t)) })
	t.Run("OptimisticConcurrency", func(t *testing.T) { testConcurrency(t, newStore(t)) })
	t.Run("List", func(t *testing.T) { testList(t, newStore(t)) })
	t.Run("InvalidKeys", func(t *testing.T) { testInvalidKeys(t, newStore(t)) })
	t.Run("Watch", func(t *testing.T) { testWatch(t, newStore(t)) })
}

func testCRUD(t *testing.T, s store.Store) {
	ctx := context.Background()
	if _, err := s.Get(ctx, "records/a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get missing = %v, want ErrNotFound", err)
	}
	o := &store.Object{Key: "records/a", Data: []byte(`{"v":1}`)}
	if err := s.Create(ctx, o); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if o.Version == "" {
		t.Fatal("Create did not set Version")
	}
	if err := s.Create(ctx, &store.Object{Key: "records/a"}); !errors.Is(err, store.ErrExists) {
		t.Fatalf("Create duplicate = %v, want ErrExists", err)
	}
	got, err := s.Get(ctx, "records/a")
	if err != nil || string(got.Data) != `{"v":1}` || got.Version != o.Version {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	got.Data[0] = 'X' // callers own returned data
	if again, _ := s.Get(ctx, "records/a"); string(again.Data) != `{"v":1}` {
		t.Fatal("mutating a returned object changed the store")
	}
	prev := o.Version
	o.Data = []byte(`{"v":2}`)
	if err := s.Update(ctx, o); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if o.Version == prev {
		t.Fatal("Update did not change Version")
	}
	if err := s.Update(ctx, &store.Object{Key: "records/absent", Version: "1"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Update missing = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, "records/a", prev); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("Delete stale = %v, want ErrConflict", err)
	}
	if err := s.Delete(ctx, "records/a", o.Version); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := s.Delete(ctx, "records/a", o.Version); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete again = %v, want ErrNotFound", err)
	}
}

func testConcurrency(t *testing.T, s store.Store) {
	ctx := context.Background()
	const n = 8
	count := func(f func(i int) error, want error) (ok, conflicts int) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				err := f(i)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ok++
				case errors.Is(err, want):
					conflicts++
				default:
					t.Errorf("unexpected error: %v", err)
				}
			}()
		}
		wg.Wait()
		return ok, conflicts
	}
	ok, lost := count(func(i int) error {
		return s.Create(ctx, &store.Object{Key: "locks/apply", Data: []byte(fmt.Sprint(i))})
	}, store.ErrExists)
	if ok != 1 || lost != n-1 {
		t.Fatalf("concurrent Create: %d succeeded, %d ErrExists", ok, lost)
	}
	base, err := s.Get(ctx, "locks/apply")
	if err != nil {
		t.Fatal(err)
	}
	ok, lost = count(func(i int) error {
		return s.Update(ctx, &store.Object{Key: "locks/apply", Version: base.Version, Data: []byte(fmt.Sprint(i))})
	}, store.ErrConflict)
	if ok != 1 || lost != n-1 {
		t.Fatalf("concurrent Update: %d succeeded, %d ErrConflict", ok, lost)
	}
}

func testList(t *testing.T, s store.Store) {
	ctx := context.Background()
	for _, k := range []store.Key{"plans/b", "plans/a", "plans/a/x", "plansx/c", "records/z"} {
		if err := s.Create(ctx, &store.Object{Key: k, Data: []byte(k)}); err != nil {
			t.Fatal(err)
		}
	}
	keys := func(prefix store.Key, limit int) []store.Key {
		objs, err := s.List(ctx, prefix, store.ListOptions{Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		var out []store.Key
		for _, o := range objs {
			if string(o.Data) != string(o.Key) {
				t.Errorf("object %s has data %q", o.Key, o.Data)
			}
			out = append(out, o.Key)
		}
		return out
	}
	if got := fmt.Sprint(keys("plans", 0)); got != "[plans/a plans/a/x plans/b]" {
		t.Errorf("List(plans) = %s", got)
	}
	if got := fmt.Sprint(keys("plans", 2)); got != "[plans/a plans/a/x]" {
		t.Errorf("List(plans, 2) = %s", got)
	}
	if got := len(keys("", 0)); got != 5 {
		t.Errorf("List(\"\") returned %d objects", got)
	}
	if got := keys("absent", 0); len(got) != 0 {
		t.Errorf("List(absent) = %v", got)
	}
}

func testInvalidKeys(t *testing.T, s store.Store) {
	ctx := context.Background()
	for _, k := range []store.Key{"", "/a", "a/", "a//b", "A", "a.b", "a_b", "-a", "a/../b"} {
		if err := s.Create(ctx, &store.Object{Key: k}); err == nil {
			t.Errorf("Create(%q) succeeded", k)
		}
		if _, err := s.Get(ctx, k); err == nil || errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get(%q) = %v, want a validation error", k, err)
		}
	}
}

func testWatch(t *testing.T, s store.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := s.Watch(ctx, "plans")
	if err != nil {
		t.Fatal(err)
	}
	o := &store.Object{Key: "plans/a", Data: []byte("1")}
	other := &store.Object{Key: "records/a", Data: []byte("x")}
	if err := s.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, o); err != nil {
		t.Fatal(err)
	}
	o.Data = []byte("2")
	if err := s.Update(ctx, o); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, o.Key, o.Version); err != nil {
		t.Fatal(err)
	}
	want := []store.EventType{store.Added, store.Modified, store.Deleted}
	for i, w := range want {
		select {
		case e := <-ch:
			if e.Type != w || e.Object.Key != "plans/a" {
				t.Fatalf("event %d = %s %s, want %s plans/a", i, e.Type, e.Object.Key, w)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for event %d (%s)", i, w)
		}
	}
	cancel()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case _, open := <-ch:
			if !open {
				return
			}
		case <-deadline:
			t.Fatal("watch channel not closed after cancel")
		}
	}
}
