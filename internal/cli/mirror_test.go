package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/engine"
)

const mirrorConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  profile: production
  registry:
    imageMirror: registry.example.com/kaio
    chartMirror: oci://registry.example.com/charts
  addons:
    cert-manager: {enabled: true}
    monitoring: {enabled: true}
    keda: {enabled: true}
    kyverno: {enabled: true}
`

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// spec 001 AC5: with registry mirrors set, every image and chart
// reference of the plan points to the mirror, images by digest.
// Not parallel: it replaces the package-level connect function.
func TestPlanJSONUsesMirrors(t *testing.T) {
	cfg := writeConfig(t, mirrorConfig)
	canApply := false
	useFakeCluster(t, &canApply)
	code, out, errOut := run("plan", "-f", cfg, "-o", "json")
	if code != ExitOK {
		t.Fatalf("plan: %d %s", code, errOut)
	}
	var p engine.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Releases) < 5 {
		t.Fatalf("expected the releases of four addons, got %d", len(p.Releases))
	}
	for _, r := range p.Releases {
		if r.Chart.Repo != "oci://registry.example.com/charts" {
			t.Errorf("%s: chart repo %s is not the mirror", r.Release, r.Chart.Repo)
		}
		if len(r.Images) == 0 {
			t.Errorf("%s: no images listed", r.Release)
		}
		for _, im := range r.Images {
			if !strings.HasPrefix(im, "registry.example.com/kaio/") || !strings.Contains(im, "@sha256:") {
				t.Errorf("%s: image %s is not a pinned mirror reference", r.Release, im)
			}
		}
	}
}

func TestMirrorList(t *testing.T) {
	t.Parallel()
	cfg := writeConfig(t, mirrorConfig)
	code, out, errOut := run("mirror", "list", "-f", cfg, "-o", "json")
	if code != ExitOK {
		t.Fatalf("mirror list: %d %s", code, errOut)
	}
	var l mirrorList
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Charts) != 5 || len(l.Images) < 20 {
		t.Fatalf("got %d charts and %d images", len(l.Charts), len(l.Images))
	}
	for _, c := range l.Charts {
		if c.Target != "oci://registry.example.com/charts/"+c.Name+":"+c.Version || !strings.HasPrefix(c.Digest, "sha256:") {
			t.Errorf("chart %+v", c)
		}
	}
	for _, im := range l.Images {
		_, digest, _ := strings.Cut(im.Source, "@")
		if !strings.HasPrefix(im.Target, "registry.example.com/kaio/") || !strings.HasSuffix(im.Target, "@"+digest) || len(im.Addons) == 0 {
			t.Errorf("image %+v", im)
		}
	}

	// Only enabled addons are listed; without mirrors there is no target.
	cfg = writeConfig(t, lifecycleConfig)
	code, out, _ = run("mirror", "list", "-f", cfg)
	if code != ExitOK || !strings.Contains(out, "cert-manager-controller") || strings.Contains(out, "keda") || !strings.Contains(out, "-\n") {
		t.Fatalf("mirror list without mirrors: %d\n%s", code, out)
	}

	// --all lists the whole matrix and does not read a config file.
	code, out, _ = run("mirror", "list", "--all", "-f", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != ExitOK || !strings.Contains(out, "kube-prometheus-stack") || !strings.Contains(out, "keda@") {
		t.Fatalf("mirror list --all: %d\n%s", code, out)
	}
	if code, _, _ = run("mirror", "list", "-o", "yaml", "--all"); code != ExitUsage {
		t.Fatalf("-o yaml: exit %d", code)
	}
	if code, _, _ = run("mirror", "list", "-f", filepath.Join(t.TempDir(), "missing.yaml")); code != ExitError {
		t.Fatalf("missing config: exit %d", code)
	}
}
