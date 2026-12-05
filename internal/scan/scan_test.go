package scan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"

	"github.com/just-salad-2712/kaio/internal/doctor"
	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/pkg/store/memory"
)

func bigReport(n int) *doctor.Report {
	rep := &doctor.Report{Platform: "demo-cluster", Rules: []string{"storage.pvc-pending"}, Findings: []doctor.Finding{}}
	for i := range n {
		rep.Findings = append(rep.Findings, doctor.Finding{
			ID: "storage.pvc-pending", Severity: doctor.High, Addon: "storage",
			Resource: &doctor.Resource{Kind: "PersistentVolumeClaim", Namespace: "apps", Name: fmt.Sprintf("data-%05d", i)},
			Message:  fmt.Sprintf("PVC apps/data-%05d has been Pending for 2d", i),
			Evidence: []doctor.Evidence{{Source: "event ProvisioningFailed", Text: strings.Repeat("no capacity ", 40), Untrusted: true}},
		})
	}
	return rep
}

// AC17: a scan of more than 2 MiB is stored in chunks of at most 512 KiB,
// read back losslessly, and only the last 3 scans remain.
func TestChunkedScansAndRetention(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	rep := bigReport(5000)
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	var metas []Meta
	for i := range 5 {
		m, err := Save(ctx, s, Meta{ID: NewID(base.Add(time.Duration(i) * time.Minute))}, rep)
		if err != nil {
			t.Fatal(err)
		}
		metas = append(metas, m)
		if err := Prune(ctx, s, Keep); err != nil {
			t.Fatal(err)
		}
	}
	m := metas[4]
	if m.Size <= 2<<20 || m.Chunks < 5 || m.Findings != 5000 || m.BySeverity["high"] != 5000 {
		t.Fatalf("meta = %+v", m)
	}
	objs, err := s.List(ctx, "scans", store.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, o := range objs {
		if len(o.Data) > ChunkSize {
			t.Errorf("%s: %d bytes", o.Key, len(o.Data))
		}
		parts := strings.Split(string(o.Key), "/")
		ids[parts[2]] = true
	}
	if len(ids) != Keep || ids[metas[0].ID] || ids[metas[1].ID] || !ids[metas[2].ID] {
		t.Errorf("kept scans %v", ids)
	}
	ls, err := List(ctx, s)
	if err != nil || len(ls) != Keep || ls[0].ID != m.ID {
		t.Fatalf("list: %v %+v", err, ls)
	}
	got, err := Latest(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Report, rep) {
		t.Error("report not read back losslessly")
	}
}

func TestPruneKeepsNewerIncompleteScans(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	rep := bigReport(1)
	// An old incomplete scan (chunks, no meta), four complete scans, and a
	// newer scan still being written.
	old := NewID(base)
	if err := s.Create(ctx, &store.Object{Key: chunkKey(old, 0), Data: []byte("{")}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := Save(ctx, s, Meta{ID: NewID(base.Add(time.Duration(i) * time.Minute))}, rep); err != nil {
			t.Fatal(err)
		}
	}
	writing := NewID(base.Add(time.Hour))
	if err := s.Create(ctx, &store.Object{Key: chunkKey(writing, 0), Data: []byte("{")}); err != nil {
		t.Fatal(err)
	}
	if err := Prune(ctx, s, Keep); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, chunkKey(old, 0)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("old incomplete scan kept: %v", err)
	}
	if _, err := s.Get(ctx, chunkKey(writing, 0)); err != nil {
		t.Errorf("scan being written was deleted: %v", err)
	}
	if ms, _ := List(ctx, s); len(ms) != Keep {
		t.Errorf("%d scans kept", len(ms))
	}
}

func TestReadDetectsCorruption(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	m, err := Save(ctx, s, Meta{ID: NewID(time.Now())}, bigReport(2))
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.Get(ctx, chunkKey(m.ID, 0))
	if err != nil {
		t.Fatal(err)
	}
	o.Data = append([]byte{}, o.Data...)
	o.Data[1] = 'X'
	if err := s.Update(ctx, o); err != nil {
		t.Fatal(err)
	}
	if _, err := Latest(ctx, s); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v", err)
	}
	if _, err := Latest(ctx, memory.New()); !errors.Is(err, ErrNoScan) {
		t.Errorf("empty store: %v", err)
	}
}

func TestSaveRedacts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	tok := "ey" + "J" + strings.Repeat("A1b2", 4) + ".ey" + "J" + strings.Repeat("A1b2", 4) + "." + strings.Repeat("A1b2", 4)
	rep := bigReport(1)
	rep.Findings[0].Message = "token " + tok
	if _, err := Save(ctx, s, Meta{ID: NewID(time.Now())}, rep); err != nil {
		t.Fatal(err)
	}
	got, err := Latest(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	if got.Report.Findings[0].Message != "token [REDACTED:jwt]" {
		t.Errorf("message = %q", got.Report.Findings[0].Message)
	}
}

func TestScannerOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	runs := 0
	sc := &Scanner{Store: s, Version: "v0.0.0-test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Run: func(context.Context) (*doctor.Report, error) {
			runs++
			if runs == 2 {
				return nil, errors.New("cluster unreachable")
			}
			return bigReport(3), nil
		}}
	if _, err := sc.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.Once(ctx); err == nil {
		t.Fatal("failed run stored")
	}
	ms, _ := List(ctx, s)
	if len(ms) != 1 || ms[0].KAIOVersion != "v0.0.0-test" || ms[0].Findings != 3 || ms[0].FinishedAt.IsZero() {
		t.Errorf("metas = %+v", ms)
	}
}

// AC1 (unit): when the leader stops, another replica leads within the
// lease timing.
func TestLeadTakeover(t *testing.T) {
	t.Parallel()
	cs := fake.NewClientset()
	el := Election{LeaseDuration: 600 * time.Millisecond, RenewDeadline: 400 * time.Millisecond, RetryPeriod: 100 * time.Millisecond}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var mu sync.Mutex
	var leaders []string
	started := make(chan string, 4)
	run := func(ctx context.Context, id string) {
		Lead(ctx, cs, "kaio-system", id, el, log, func(ctx context.Context) {
			mu.Lock()
			leaders = append(leaders, id)
			mu.Unlock()
			started <- id
			<-ctx.Done()
		})
	}
	ctxA, stopA := context.WithCancel(context.Background())
	ctxB, stopB := context.WithCancel(context.Background())
	defer stopB()
	go run(ctxA, "replica-a")
	first := <-started
	go run(ctxB, "replica-b")
	if first != "replica-a" {
		t.Fatalf("first leader %s", first)
	}
	time.Sleep(300 * time.Millisecond)
	stopA()
	t0 := time.Now()
	select {
	case id := <-started:
		if id != "replica-b" {
			t.Fatalf("leader %s", id)
		}
		if d := time.Since(t0); d > 2*el.LeaseDuration {
			t.Errorf("takeover after %s", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no takeover")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(leaders) != 2 {
		t.Errorf("leaders = %v", leaders)
	}
}
