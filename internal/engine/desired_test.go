package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

func load(t *testing.T, file string) (*config.Result, *registry.Registry) {
	t.Helper()
	r := config.LoadFile(filepath.Join("..", "config", "testdata", file), config.Options{})
	if !r.OK() {
		t.Fatalf("%s invalid: %v", file, r.Diagnostics)
	}
	reg, err := registry.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	return r, reg
}

// 200-AC4: Render and Wiring of the built-in addons are pure and
// deterministic: golden files, no cluster, no network.
func TestRenderGolden(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"spec-example.yaml", "issuers-example.yaml", "storage-example.yaml"} {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			r, reg := load(t, f)
			var first []byte
			for i := range 20 {
				d, err := Render(context.Background(), reg, r.Platform, r.Effective, addon.ClusterFacts{})
				if err != nil {
					t.Fatal(err)
				}
				b, err := yaml.Marshal(d)
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					first = b
				} else if !bytes.Equal(b, first) {
					t.Fatal("Render is not deterministic")
				}
			}
			golden := filepath.Join("testdata", strings.TrimSuffix(f, ".yaml")+".desired.yaml")
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if err := os.WriteFile(golden, first, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, want) {
				t.Fatalf("render differs from %s (UPDATE_GOLDEN=1 to refresh):\n%s", golden, first)
			}
		})
	}
}

func TestRenderOrderAndLabels(t *testing.T) {
	t.Parallel()
	r, reg := load(t, "issuers-example.yaml")
	d, err := Render(context.Background(), reg, r.Platform, r.Effective, addon.ClusterFacts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Addons) == 0 || d.Addons[0].Name != "cert-manager" || d.Addons[0].Releases[0].Name != "kaio-cert-manager" {
		t.Fatalf("unexpected addons %+v", d.Addons)
	}
	if len(d.Wiring) == 0 {
		t.Fatal("no ClusterIssuers rendered")
	}
	for _, o := range d.Wiring {
		l := o.GetLabels()
		if l[LabelManagedBy] != "kaio" || l[LabelPlatform] != r.Platform.Metadata.Name || l[LabelAddon] != "cert-manager" {
			t.Errorf("%s/%s labels %v", o.GetKind(), o.GetName(), l)
		}
		if o.GetKind() == "Secret" {
			t.Errorf("wiring renders a Secret %s", o.GetName())
		}
	}
}
