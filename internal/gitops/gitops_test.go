package gitops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/helm"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

const fakeDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func demoChart(t *testing.T) []byte {
	t.Helper()
	b, err := artifact.Pack(os.DirFS("testdata/charts"), "demo", "demo")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func release(name, ns string, values map[string]any) engine.DesiredRelease {
	return engine.DesiredRelease{HelmRelease: addon.HelmRelease{
		Name: name, Namespace: ns, Values: values,
		Chart:  addon.ChartRef{Name: "demo", Repo: "https://charts.example.com", Version: "1.0.0", Digest: fakeDigest},
		Images: map[string]string{"registry.example.com/demo:1.0": "registry.example.com/demo@" + fakeDigest},
	}}
}

// desired is a platform of two addons: "base" (layer 0, one release, with
// an early object) and "app" (layer 1, two releases), plus wiring.
func desired(appValues map[string]any) *engine.Desired {
	issuer := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1", "kind": "ClusterIssuer", "metadata": map[string]any{"name": "selfsigned"},
	}}
	class := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "storage.k8s.io/v1", "kind": "StorageClass", "metadata": map[string]any{"name": "local"},
	}}
	return &engine.Desired{
		Platform: "demo-cluster",
		Addons: []engine.DesiredAddon{
			{Name: "base", Namespace: "base", Releases: []engine.DesiredRelease{release("kaio-base", "base", map[string]any{})}},
			{Name: "app", Namespace: "app", Releases: []engine.DesiredRelease{
				release("kaio-app", "app", appValues), release("kaio-app-extras", "app", map[string]any{}),
			}},
		},
		Wiring: []*unstructured.Unstructured{class, issuer},
		Early:  map[string][]*unstructured.Unstructured{"base": {class}},
	}
}

func effective() *config.Effective {
	e := &config.Effective{}
	e.Metadata.Name = "demo-cluster"
	e.Spec.Delivery = v1alpha1.DeliverySpec{Mode: v1alpha1.DeliveryGitOps, ArgoCD: &v1alpha1.ArgoCDSpec{
		Namespace: "argocd", Project: "platform", Destination: "https://kubernetes.default.svc",
		RepoURL: "https://git.example.com/platform/cluster-config.git", Path: "platform/demo-cluster",
	}}
	return e
}

func render(t *testing.T, f Format, d *engine.Desired) (*Output, error) {
	t.Helper()
	chart := demoChart(t)
	return Render(context.Background(), d, effective(), Options{
		Format:      f,
		Fetch:       func(context.Context, addon.ChartRef) ([]byte, error) { return chart, nil },
		KubeMinor:   "1.37",
		Layers:      map[string]int{"base": 0, "app": 1},
		KAIOVersion: "v0.1.0",
	})
}

func objects(t *testing.T, out *Output, p string) []*unstructured.Unstructured {
	t.Helper()
	b, ok := out.Files[p]
	if !ok {
		t.Fatalf("no file %s in %v", p, slices.Sorted(maps.Keys(out.Files)))
	}
	objs, err := helm.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return objs
}

// 210-AC1, AC3: the argocd tree, sync-waves from DAG layers, wiring last
// with SkipDryRunOnMissingResource, every file generated and pinned.
func TestRenderArgoCD(t *testing.T) {
	t.Parallel()
	out, err := render(t, FormatArgoCD, desired(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"00-base/manifests.yaml", "01-base-early/manifests.yaml", "10-app/manifests.yaml", "11-app-extras/manifests.yaml", "90-wiring/manifests.yaml",
		"apps/00-base.yaml", "apps/01-base-early.yaml", "apps/10-app.yaml", "apps/11-app-extras.yaml", "apps/90-wiring.yaml",
		IndexFile, "root.yaml",
	}
	if got := slices.Sorted(maps.Keys(out.Files)); !slices.Equal(got, want) {
		t.Fatalf("files = %v", got)
	}
	for p, b := range out.Files {
		if !strings.HasPrefix(string(b), Header) {
			t.Errorf("%s lacks the generated header", p)
		}
		if strings.Contains(string(b), "registry.example.com/demo:1.0") {
			t.Errorf("%s deploys an unpinned image", p)
		}
	}
	for _, c := range []struct {
		app, wave, path string
		skipDryRun      bool
	}{
		{"apps/00-base.yaml", "0", "platform/demo-cluster/00-base", false},
		{"apps/01-base-early.yaml", "1", "platform/demo-cluster/01-base-early", true},
		{"apps/10-app.yaml", "10", "platform/demo-cluster/10-app", false},
		{"apps/11-app-extras.yaml", "11", "platform/demo-cluster/11-app-extras", false},
		{"apps/90-wiring.yaml", "90", "platform/demo-cluster/90-wiring", true},
	} {
		app := objects(t, out, c.app)[0]
		if w := app.GetAnnotations()["argocd.argoproj.io/sync-wave"]; w != c.wave {
			t.Errorf("%s wave %s, want %s", c.app, w, c.wave)
		}
		if p, _, _ := unstructured.NestedString(app.Object, "spec", "source", "path"); p != c.path {
			t.Errorf("%s path %s", c.app, p)
		}
		opts, _, _ := unstructured.NestedStringSlice(app.Object, "spec", "syncPolicy", "syncOptions")
		if slices.Contains(opts, "SkipDryRunOnMissingResource=true") != c.skipDryRun || !slices.Contains(opts, "ServerSideApply=true") {
			t.Errorf("%s syncOptions %v", c.app, opts)
		}
		if app.GetNamespace() != "argocd" || app.GetLabels()[engine.LabelManagedBy] != "kaio" {
			t.Errorf("%s metadata %v", c.app, app.Object["metadata"])
		}
	}
	root := objects(t, out, "root.yaml")[0]
	if p, _, _ := unstructured.NestedString(root.Object, "spec", "source", "path"); p != "platform/demo-cluster/apps" {
		t.Errorf("root path %s", p)
	}
	// 220-AC9: issuers are in the last wave; early objects are not repeated there.
	kinds := func(p string) (ks []string) {
		for _, o := range objects(t, out, p) {
			ks = append(ks, o.GetKind())
		}
		return ks
	}
	if got := kinds("90-wiring/manifests.yaml"); !slices.Equal(got, []string{"ClusterIssuer"}) {
		t.Errorf("wiring = %v", got)
	}
	if got := kinds("01-base-early/manifests.yaml"); !slices.Equal(got, []string{"StorageClass"}) {
		t.Errorf("early = %v", got)
	}
	// CRDs first, the namespace object, then the rest; namespaced objects
	// get the release namespace, cluster-scoped ones (also custom) none.
	base := objects(t, out, "00-base/manifests.yaml")
	if got := kinds("00-base/manifests.yaml"); !slices.Equal(got, []string{"CustomResourceDefinition", "Namespace", "Deployment", "Widget"}) {
		t.Fatalf("base kinds = %v", got)
	}
	if base[2].GetNamespace() != "base" || base[3].GetNamespace() != "" || base[2].GetLabels()[engine.LabelPlatform] != "demo-cluster" {
		t.Errorf("namespaces/labels: %v %v", base[2].Object["metadata"], base[3].Object["metadata"])
	}
	if got := kinds("11-app-extras/manifests.yaml"); slices.Contains(got, "Namespace") {
		t.Errorf("second release repeats the namespace: %v", got)
	}
	if len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "argocd-cm") {
		t.Errorf("notes = %v", out.Notes)
	}
}

func TestRenderManifests(t *testing.T) {
	t.Parallel()
	out, err := render(t, FormatManifests, desired(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	for p := range out.Files {
		if strings.HasPrefix(p, "apps/") || p == "root.yaml" {
			t.Errorf("manifests format wrote %s", p)
		}
	}
	if len(out.Notes) != 0 {
		t.Errorf("notes = %v", out.Notes)
	}
}

// 210-AC2: byte-identical output; a value of one addon changes only that
// addon's files and the index.
func TestRenderDeterministic(t *testing.T) {
	t.Parallel()
	a, err := render(t, FormatArgoCD, desired(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	b, err := render(t, FormatArgoCD, desired(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if !maps.EqualFunc(a.Files, b.Files, func(x, y []byte) bool { return string(x) == string(y) }) {
		t.Fatal("render is not deterministic")
	}
	c, err := render(t, FormatArgoCD, desired(map[string]any{"replicas": 3}))
	if err != nil {
		t.Fatal(err)
	}
	var changed []string
	for p := range a.Files {
		if string(a.Files[p]) != string(c.Files[p]) {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	if !slices.Equal(changed, []string{"10-app/manifests.yaml", IndexFile}) {
		t.Fatalf("changed = %v", changed)
	}
	sum := sha256.Sum256(c.Files["10-app/manifests.yaml"])
	if !strings.Contains(string(c.Files[IndexFile]), hex.EncodeToString(sum[:])+"  10-app/manifests.yaml") {
		t.Errorf("index:\n%s", c.Files[IndexFile])
	}
}

// 210-AC6: generated Secret data and secret material in output are
// refused; nothing is returned to write.
func TestRenderSecrets(t *testing.T) {
	t.Parallel()
	out, err := render(t, FormatManifests, desired(map[string]any{"secret": "generated"}))
	if errs.CodeOf(err) != errs.ERenderSecret || out != nil || !strings.Contains(err.Error(), "app/kaio-app") {
		t.Fatalf("generated: %v", err)
	}
	// A fake access key, assembled at runtime so no literal key is committed.
	fakeKey := "AKIA" + strings.Repeat("Z", 16)
	out, err = render(t, FormatManifests, desired(map[string]any{"secret": "static", "staticValue": fakeKey}))
	if errs.CodeOf(err) != errs.ESecretInOutput || out != nil || strings.Contains(err.Error(), fakeKey) {
		t.Fatalf("static key: %v", err)
	}
	// A deterministic Secret without secret material is kept.
	if _, err := render(t, FormatManifests, desired(map[string]any{"secret": "static", "staticValue": "route: default"})); err != nil {
		t.Fatalf("static config: %v", err)
	}
}

func TestRenderNeedsArgoConfig(t *testing.T) {
	t.Parallel()
	e := effective()
	e.Spec.Delivery.ArgoCD = nil
	_, err := Render(context.Background(), desired(nil), e, Options{Format: FormatArgoCD})
	if err == nil || !strings.Contains(err.Error(), "spec.delivery.argocd") {
		t.Fatalf("err = %v", err)
	}
}

// ADR-0018: kaio-server syncs after the wiring, whose issuers its
// Certificate needs.
func TestRenderServerAfterWiring(t *testing.T) {
	t.Parallel()
	d := desired(map[string]any{})
	d.Addons = append(d.Addons, engine.DesiredAddon{Name: "server", Namespace: "kaio-system",
		Releases: []engine.DesiredRelease{release("kaio-server", "kaio-system", map[string]any{})}})
	out, err := render(t, FormatManifests, d)
	if err != nil {
		t.Fatal(err)
	}
	objects(t, out, fmt.Sprintf("%02d-server/manifests.yaml", ServerWave))
	if ServerWave <= WiringWave {
		t.Errorf("server wave %d is not after wiring %d", ServerWave, WiringWave)
	}
}
