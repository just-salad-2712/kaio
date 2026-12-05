package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/errs"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// packageChart builds a chart archive from testdata/<name>.
func packageChart(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	root := filepath.Join("testdata", name)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if err := tw.WriteHeader(&tar.Header{Name: name + "/" + filepath.ToSlash(rel), Mode: 0o644, Size: int64(len(b))}); err != nil {
			return err
		}
		_, err = tw.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fixture struct {
	exec *Executor
	kube *kubefake.FailingKubeClient
	mem  *driver.Memory
}

func newFixture(t *testing.T, objs ...client.Object) *fixture {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	f := &fixture{kube: &kubefake.FailingKubeClient{PrintingKubeClient: kubefake.PrintingKubeClient{Out: io.Discard}}, mem: driver.NewMemory()}
	f.exec = &Executor{
		Platform: "demo-cluster",
		Refresh:  func() {},
		Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).WithInterceptorFuncs(interceptor.Funcs{
			// The fake API server never establishes CRDs; pretend it did.
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				err := c.Get(ctx, key, obj, opts...)
				if crd, ok := obj.(*apiextensionsv1.CustomResourceDefinition); ok && err == nil {
					crd.Status.Conditions = append(crd.Status.Conditions, apiextensionsv1.CustomResourceDefinitionCondition{
						Type: apiextensionsv1.Established, Status: apiextensionsv1.ConditionTrue})
				}
				return err
			},
		}).Build(),
		Config: func(ns string) (*action.Configuration, error) {
			f.mem.SetNamespace(ns)
			cfg := action.NewConfiguration()
			cfg.Releases, cfg.KubeClient, cfg.Capabilities = storage.Init(f.mem), f.kube, common.DefaultCapabilities
			return cfg, nil
		},
	}
	return f
}

func rel(values map[string]any) addon.HelmRelease {
	return addon.HelmRelease{Name: "kaio-demo", Namespace: "demo", Chart: addon.ChartRef{Name: "demo", Version: "0.1.0"}, Values: values}
}

func summary(cs []engine.ObjectChange) string {
	var s []string
	for _, c := range cs {
		s = append(s, c.Action+":"+c.Kind+"/"+c.Name)
	}
	return strings.Join(s, " ")
}

func TestReleaseLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	chart := packageChart(t, "demo")

	st, err := f.exec.ReleaseState(ctx, "demo", "kaio-demo")
	if err != nil || st.Exists {
		t.Fatalf("state before install: %+v %v", st, err)
	}

	// Server dry-run of an install lists the CRD and every object.
	changes, err := f.exec.Install(ctx, rel(nil), chart, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := summary(changes); got != "create:CustomResourceDefinition/widgets.demo.example.com create:ConfigMap/kaio-demo-config create:Secret/kaio-demo-token" {
		t.Fatalf("dry-run install = %s", got)
	}
	if st, _ := f.exec.ReleaseState(ctx, "demo", "kaio-demo"); st.Exists {
		t.Fatal("dry-run created a release")
	}

	if _, err := f.exec.Install(ctx, rel(nil), chart, false); err != nil {
		t.Fatal(err)
	}
	st, err = f.exec.ReleaseState(ctx, "demo", "kaio-demo")
	if err != nil || !st.Exists || !st.ManagedByKAIO || st.Status != "deployed" || st.ChartVersion != "0.1.0" {
		t.Fatalf("state after install: %+v %v", st, err)
	}
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := f.exec.Client.Get(ctx, client.ObjectKey{Name: "widgets.demo.example.com"}, crd); err != nil {
		t.Fatalf("CRD not applied: %v", err)
	}
	if crd.Labels[engine.LabelManagedBy] != engine.ManagedBy || crd.Labels[engine.LabelPlatform] != "demo-cluster" {
		t.Fatalf("CRD labels = %v", crd.Labels)
	}
	cur, err := f.exec.get("demo", "kaio-demo")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(cur.Manifest, "kaio.io/platform: demo-cluster") != 2 || strings.Contains(cur.Manifest, "managed-by: kaio") {
		t.Fatalf("objects not labelled:\n%s", cur.Manifest)
	}

	// Server dry-run of an upgrade lists only changed objects; Secret data
	// changes appear by name only.
	changes, err = f.exec.Upgrade(ctx, rel(map[string]any{"token": "FAKE-TOKEN-2-DO-NOT-USE", "extra": true}), chart, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := summary(changes); got != "update:Secret/kaio-demo-token create:ServiceAccount/kaio-demo-extra" {
		t.Fatalf("dry-run upgrade = %s", got)
	}
	if strings.Contains(summary(changes), "FAKE-TOKEN") {
		t.Fatal("secret data in diff")
	}

	if _, err := f.exec.Upgrade(ctx, rel(map[string]any{"extra": true}), chart, false); err != nil {
		t.Fatal(err)
	}
	if err := f.exec.Rollback(ctx, "demo", "kaio-demo"); err != nil {
		t.Fatal(err)
	}
	cur, _ = f.exec.get("demo", "kaio-demo")
	if cur.Version != 3 || strings.Contains(cur.Manifest, "kaio-demo-extra") {
		t.Fatalf("rollback: version %d", cur.Version)
	}

	if err := f.exec.Uninstall(ctx, "demo", "kaio-demo"); err != nil {
		t.Fatal(err)
	}
	if st, _ := f.exec.ReleaseState(ctx, "demo", "kaio-demo"); st.Exists {
		t.Fatal("release still exists")
	}
	if err := f.exec.Uninstall(ctx, "demo", "kaio-demo"); err != nil {
		t.Fatalf("second uninstall: %v", err)
	}
	if err := f.exec.Client.Get(ctx, client.ObjectKey{Name: "widgets.demo.example.com"}, crd); err != nil {
		t.Fatal("uninstall removed the CRD")
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	chart := packageChart(t, "demo")

	t.Run("wait timeout", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		f.kube.WaitError = errors.New("context deadline exceeded")
		if _, err := f.exec.Install(ctx, rel(nil), chart, false); err == nil {
			t.Fatal("install succeeded")
		}
		st, _ := f.exec.ReleaseState(ctx, "demo", "kaio-demo")
		if st.Status != "failed" {
			t.Fatalf("state = %+v", st)
		}
	})

	t.Run("foreign CRD", func(t *testing.T) {
		t.Parallel()
		foreign := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "widgets.demo.example.com"}}
		f := newFixture(t, foreign)
		_, err := f.exec.Install(ctx, rel(nil), chart, true)
		if errs.CodeOf(err) != errs.EForeignRelease {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("foreign release", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		cfg, _ := f.exec.Config("demo")
		i := action.NewInstall(cfg)
		i.ReleaseName, i.Namespace, i.SkipCRDs = "kaio-demo", "demo", true
		ch, err := load(chart)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := i.RunWithContext(ctx, ch, nil); err != nil {
			t.Fatal(err)
		}
		st, err := f.exec.ReleaseState(ctx, "demo", "kaio-demo")
		if err != nil || !st.Exists || st.ManagedByKAIO {
			t.Fatalf("state = %+v %v", st, err)
		}
	})

	t.Run("bad chart", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		if _, err := f.exec.Install(ctx, rel(nil), []byte("not a chart"), false); err == nil {
			t.Fatal("loaded garbage")
		}
	})
}

func TestWiring(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	foreign := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "theirs", Namespace: "demo"}}
	f := newFixture(t, foreign)
	sa := &unstructured.Unstructured{}
	sa.SetAPIVersion("v1")
	sa.SetKind("ServiceAccount")
	sa.SetNamespace("demo")
	sa.SetName("ours")
	sa.SetLabels(map[string]string{engine.LabelManagedBy: engine.ManagedBy})
	if err := f.exec.ApplyObjects(ctx, []*unstructured.Unstructured{sa}); err != nil {
		t.Fatal(err)
	}
	got := &corev1.ServiceAccount{}
	if err := f.exec.Client.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "ours"}, got); err != nil {
		t.Fatal(err)
	}
	refs := []record.ObjectRef{
		{APIVersion: "v1", Kind: "ServiceAccount", Namespace: "demo", Name: "ours"},
		{APIVersion: "v1", Kind: "ServiceAccount", Namespace: "demo", Name: "theirs"},
		{APIVersion: "v1", Kind: "ServiceAccount", Namespace: "demo", Name: "gone"},
		{APIVersion: "demo.example.com/v1", Kind: "Widget", Namespace: "demo", Name: "unserved"},
	}
	if err := f.exec.DeleteObjects(ctx, refs); err != nil {
		t.Fatal(err)
	}
	if err := f.exec.Client.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "ours"}, got); err == nil {
		t.Fatal("KAIO object not pruned")
	}
	if err := f.exec.Client.Get(ctx, client.ObjectKey{Namespace: "demo", Name: "theirs"}, got); err != nil {
		t.Fatal("foreign object deleted")
	}
	// spec 230 AC10: volumes are never deleted, even when recorded.
	for _, kind := range []string{"PersistentVolumeClaim", "PersistentVolume"} {
		if err := f.exec.DeleteObjects(ctx, []record.ObjectRef{{APIVersion: "v1", Kind: kind, Namespace: "demo", Name: "data"}}); err == nil {
			t.Errorf("%s deleted", kind)
		}
	}
}

// spec 230 AC10: a chart that would make Helm own volumes is refused, so
// neither uninstall nor upgrade can delete them.
func TestLabelerRefusesVolumes(t *testing.T) {
	t.Parallel()
	l := labeler{labels: map[string]string{engine.LabelPlatform: "demo-cluster"}}
	for name, doc := range map[string]string{
		"pvc":         "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: {name: data}\n",
		"pv":          "apiVersion: v1\nkind: PersistentVolume\nmetadata: {name: data}\n",
		"sts deleted": "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: db}\nspec: {persistentVolumeClaimRetentionPolicy: {whenDeleted: Delete}}\n",
		"sts scaled":  "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: db}\nspec: {persistentVolumeClaimRetentionPolicy: {whenScaled: Delete}}\n",
	} {
		if _, err := l.Run(bytes.NewBufferString(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok := "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: db}\nspec: {persistentVolumeClaimRetentionPolicy: {whenDeleted: Retain}}\n"
	if _, err := l.Run(bytes.NewBufferString(ok)); err != nil {
		t.Errorf("retained StatefulSet refused: %v", err)
	}
}

func TestRetryTransient(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	webhook := errors.New(`Internal error occurred: failed calling webhook "webhook.cert-manager.io": connection refused`)
	n := 0
	err := retryTransient(ctx, 10*time.Second, func(context.Context) error {
		if n++; n < 3 {
			return webhook
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("err=%v n=%d", err, n)
	}
	n = 0
	permanent := errors.New("forbidden")
	if err := retryTransient(ctx, 10*time.Second, func(context.Context) error { n++; return permanent }); !errors.Is(err, permanent) || n != 1 {
		t.Fatalf("permanent: err=%v n=%d", err, n)
	}
	n = 0
	if err := retryTransient(ctx, 0, func(context.Context) error { n++; return webhook }); err == nil || n != 1 {
		t.Fatalf("no budget: err=%v n=%d", err, n)
	}
}

func TestWebhookDown(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]bool{
		`failed calling webhook "validate-policy.kyverno.svc": dial tcp 192.0.2.10:443: connect: connection refused`: true,
		`failed calling webhook "x": service "x" has no endpoints available`:                                         true,
		`failed calling webhook "x": admission denied: hostPath is not allowed`:                                      false,
		`resource Deployment/kyverno/kaio-kyverno not ready. status: InProgress`:                                     false,
	} {
		if got := webhookDown(errors.New(msg)); got != want {
			t.Errorf("webhookDown(%q) = %v", msg, got)
		}
	}
}

func TestMissingKinds(t *testing.T) {
	t.Parallel()
	for err, want := range map[error]bool{
		nil:                     false,
		errors.New("forbidden"): false,
		errors.New(`resource mapping not found for name: "x" namespace: "" from "": no matches for kind "ServiceMonitor" in version "monitoring.coreos.com/v1"`): true,
	} {
		if got := missingKinds(err); got != want {
			t.Errorf("missingKinds(%v) = %v", err, got)
		}
	}
}
