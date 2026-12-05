package artifact

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/errs"
	charts "github.com/just-salad-2712/kaio/third_party/charts"
)

// ADR-0015: the pack is independent of file times and walk order.
func TestPackDeterministic(t *testing.T) {
	t.Parallel()
	files := func(mod time.Time) fstest.MapFS {
		return fstest.MapFS{
			"c-1/Chart.yaml":        {Data: []byte("name: c\nversion: 1\n"), ModTime: mod, Mode: 0o600},
			"c-1/templates/cm.yaml": {Data: []byte("kind: ConfigMap\n"), ModTime: mod, Mode: 0o755},
		}
	}
	a, err := Pack(files(time.Unix(1, 0)), "c-1", "c")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Pack(files(time.Now()), "c-1", "c")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("pack depends on file metadata")
	}
	if _, err := Pack(fstest.MapFS{}, "absent", "c"); err == nil {
		t.Fatal("packing a missing directory succeeded")
	}
}

func TestFetchEmbedded(t *testing.T) {
	t.Parallel()
	want, err := Pack(charts.FS, "local-path-provisioner-0.0.38", "local-path-provisioner")
	if err != nil {
		t.Fatal(err)
	}
	c := compat.Chart{Name: "local-path-provisioner", Repo: EmbeddedScheme + "local-path-provisioner-0.0.38", Version: "0.0.38", Digest: digestOf(want)}
	f := &Fetcher{CacheDir: t.TempDir()}
	got, err := f.Fetch(context.Background(), c)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Fetch: %v", err)
	}
	bad := c
	bad.Digest = digestOf([]byte("other"))
	if _, err := (&Fetcher{}).Fetch(context.Background(), bad); errs.CodeOf(err) != errs.EArtifactDigest {
		t.Fatalf("digest mismatch: %v", err)
	}
	for _, repo := range []string{EmbeddedScheme + "other-0.0.38", EmbeddedScheme + "../x", EmbeddedScheme} {
		c := c
		c.Repo = repo
		if _, err := (&Fetcher{}).Fetch(context.Background(), c); err == nil || !strings.Contains(err.Error(), "embedded repository must be") {
			t.Errorf("repo %q: %v", repo, err)
		}
	}
	absent := compat.Chart{Name: "absent", Repo: EmbeddedScheme + "absent-1.0.0", Version: "1.0.0", Digest: c.Digest}
	if _, err := (&Fetcher{}).Fetch(context.Background(), absent); err == nil || !strings.Contains(err.Error(), "not vendored") {
		t.Fatalf("absent: %v", err)
	}
}
