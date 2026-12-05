package record

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/pkg/store"
	"github.com/just-salad-2712/kaio/pkg/store/memory"
)

func TestSaveLoad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := memory.New()
	if _, err := Load(ctx, s, "demo-cluster"); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("Load before apply = %v", err)
	}
	r := &Record{Platform: "demo-cluster", KAIOVersion: "v0.1.0", AppliedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), PlanHash: "sha256:00",
		Addons: []Addon{{Name: "cert-manager", Version: "v1.21.3", Namespace: "cert-manager",
			Releases: []Release{{Name: "kaio-cert-manager", Namespace: "cert-manager", Hash: "sha256:22",
				Chart: Chart{Name: "cert-manager", Version: "v1.21.3", Digest: "sha256:11"}}}}}}
	for range 2 { // create, then update
		if err := Save(ctx, s, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load(ctx, s, "demo-cluster")
	if err != nil || got.Addons[0].Releases[0].Chart.Digest != "sha256:11" || got.SchemaVersion != SchemaVersion {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if string(Key("demo-cluster")) != "installation/demo-cluster" {
		t.Fatal("unexpected key")
	}
	future := &store.Object{Key: Key("future"), Data: []byte(`{"schemaVersion": 99}`)}
	if err := s.Create(ctx, future); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, s, "future"); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("Load future schema = %v", err)
	}
}

// 200-AC20 (engine part): a record from a newer KAIO minor blocks apply.
func TestCheckDowngrade(t *testing.T) {
	t.Parallel()
	tests := []struct {
		record, current string
		blocked         bool
	}{
		{"v0.2.0", "v0.1.5", true},
		{"v1.0.0", "v0.9.0", true},
		{"v0.1.9", "v0.1.0", false}, // patch skew is fine
		{"v0.1.0", "v0.2.0", false},
		{"v0.2.0-beta.1", "v0.1.0", true},
		{"v0.2.0", "dev", false},
		{"abc123", "v0.1.0", false},
	}
	for _, tt := range tests {
		err := CheckDowngrade(&Record{Platform: "demo-cluster", KAIOVersion: tt.record}, tt.current)
		if got := errs.CodeOf(err) == errs.EKAIODowngrade; got != tt.blocked {
			t.Errorf("record %s, current %s: err = %v", tt.record, tt.current, err)
		}
	}
}
