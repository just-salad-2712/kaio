package lock

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/just-salad-2712/kaio/internal/errs"
)

func opts(holder string, now time.Time) Options {
	return Options{Namespace: "kaio-system", Holder: holder, TTL: 5 * time.Minute, Now: func() time.Time { return now }}
}

// 200-AC9: of two concurrent applies exactly one proceeds; the other gets
// E_LOCKED naming the holder.
func TestConcurrentApplies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		held     []*Lock
		lockErrs []error
	)
	for _, h := range []string{"alice@host-a", "bob@host-b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := Acquire(ctx, c, opts(h, now))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				lockErrs = append(lockErrs, err)
				return
			}
			held = append(held, l)
		}()
	}
	wg.Wait()
	if len(held) != 1 || len(lockErrs) != 1 || errs.CodeOf(lockErrs[0]) != errs.ELocked {
		t.Fatalf("held %d, errors %v", len(held), lockErrs)
	}
	if !strings.Contains(lockErrs[0].Error(), "held by") {
		t.Errorf("E_LOCKED does not name the holder: %v", lockErrs[0])
	}
	if err := held[0].Release(ctx); err != nil {
		t.Fatal(err)
	}
	l, err := Acquire(ctx, c, opts("bob@host-b", now))
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	_ = l.Release(ctx)
}

func TestStaleLockIsTakenOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	old, err := Acquire(ctx, c, opts("crashed@host-a", t0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(ctx, c, opts("bob@host-b", t0.Add(4*time.Minute))); errs.CodeOf(err) != errs.ELocked {
		t.Fatalf("fresh lock taken: %v", err)
	}
	l, err := Acquire(ctx, c, opts("bob@host-b", t0.Add(6*time.Minute)))
	if err != nil {
		t.Fatalf("stale lock not taken over: %v", err)
	}
	// The crashed apply's late release must not delete the new holder's lock.
	_ = old.Release(ctx)
	if _, err := Acquire(ctx, c, opts("carol@host-c", t0.Add(7*time.Minute))); errs.CodeOf(err) != errs.ELocked {
		t.Fatalf("stale holder released the new lock: %v", err)
	}
	if err := l.Release(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidTTL(t *testing.T) {
	t.Parallel()
	o := opts("a", time.Now())
	o.TTL = 0
	if _, err := Acquire(context.Background(), fake.NewClientBuilder().Build(), o); err == nil {
		t.Fatal("zero TTL accepted")
	}
}
