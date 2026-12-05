package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/record"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// fakeCluster records release operations; it never fails.
type fakeCluster struct {
	releases map[string]bool
	calls    []string
}

func (f *fakeCluster) ReleaseState(_ context.Context, ns, name string) (engine.ReleaseState, error) {
	return engine.ReleaseState{Exists: f.releases[ns+"/"+name], ManagedByKAIO: true}, nil
}

func (f *fakeCluster) Install(_ context.Context, r addon.HelmRelease, _ []byte, dry bool) ([]engine.ObjectChange, error) {
	if !dry {
		f.calls = append(f.calls, "install:"+r.Name)
		f.releases[r.Namespace+"/"+r.Name] = true
	}
	return nil, nil
}

func (f *fakeCluster) Upgrade(_ context.Context, r addon.HelmRelease, _ []byte, dry bool) ([]engine.ObjectChange, error) {
	if !dry {
		f.calls = append(f.calls, "upgrade:"+r.Name)
	}
	return nil, nil
}

func (f *fakeCluster) Rollback(context.Context, string, string) error { return nil }

func (f *fakeCluster) Uninstall(_ context.Context, ns, name string) error {
	f.calls = append(f.calls, "uninstall:"+name)
	delete(f.releases, ns+"/"+name)
	return nil
}

func (f *fakeCluster) ApplyObjects(context.Context, []*unstructured.Unstructured) error { return nil }

func (f *fakeCluster) DeleteObjects(context.Context, []record.ObjectRef) error { return nil }

func useFakeCluster(t *testing.T, canApply *bool, objs ...client.Object) (client.WithWatch, *fakeCluster) {
	t.Helper()
	s, err := scheme()
	if err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).Build()
	fc := &fakeCluster{releases: map[string]bool{}}
	prev := connect
	connect = func(context.Context, *clusterFlags, *v1alpha1.Platform) (*clusterConn, error) {
		return &clusterConn{
			Client: c, Cluster: fc, Version: "1.36", Actor: "kubernetes-admin", CanApply: *canApply,
			Fetch: func(context.Context, addon.ChartRef) ([]byte, error) { return []byte("chart"), nil },
		}, nil
	}
	t.Cleanup(func() { connect = prev })
	return c, fc
}

const lifecycleConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  addons:
    cert-manager:
      enabled: true
      issuers: [{name: selfsigned, selfSigned: {}}]
`

// Not parallel: it replaces the package-level connect function.
func TestPlanApplyStatusUninstall(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(lifecycleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{engine.LabelManagedBy: engine.ManagedBy, engine.LabelPlatform: "demo-cluster"}
	one := int32(1)
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cert-manager", Namespace: "cert-manager", Labels: labels},
		Spec:       appsv1.DeploymentSpec{Replicas: &one},
		Status:     appsv1.DeploymentStatus{UpdatedReplicas: 1, AvailableReplicas: 1},
	}
	ours := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "certificates.cert-manager.io", Labels: labels}}
	theirs := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "widgets.demo.example.com"}}
	canApply := false
	c, fc := useFakeCluster(t, &canApply, deploy, ours, theirs)
	ctx := context.Background()

	// A reader gets a client-mode plan (AC15) and cannot apply.
	code, out, errOut := run("plan", "-f", cfg, "-o", "json")
	if code != ExitOK {
		t.Fatalf("plan: %d %s", code, errOut)
	}
	var p engine.Plan
	if err := json.Unmarshal([]byte(out), &p); err != nil || p.DiffMode != engine.DiffClient {
		t.Fatalf("plan json: %v %s", err, out)
	}
	if code, _, errOut = run("plan", "-f", cfg, "--diff-mode", "server"); code != ExitError || !strings.Contains(errOut, "applier") {
		t.Fatalf("server plan as reader: %d %s", code, errOut)
	}
	if code, _, errOut = run("apply", "-f", cfg); code != ExitError || !strings.Contains(errOut, "apply lock") {
		t.Fatalf("apply as reader: %d %s", code, errOut)
	}
	if code, _, errOut = run("status", "-f", cfg); code != ExitError || !strings.Contains(errOut, "not installed") {
		t.Fatalf("status before apply: %d %s", code, errOut)
	}

	// The applier saves a server plan and applies exactly that plan.
	canApply = true
	planFile := filepath.Join(dir, "plan.json")
	if code, out, errOut = run("plan", "-f", cfg, "--out", planFile); code != ExitOK || !strings.Contains(out, "diffMode: server") {
		t.Fatalf("plan --out: %d %s %s", code, out, errOut)
	}
	code, out, errOut = run("apply", "-f", cfg, "--plan", planFile)
	if code != ExitOK || !strings.Contains(out, "Apply complete") || !strings.Contains(out, `"result":"success"`) {
		t.Fatalf("apply: %d %s %s", code, out, errOut)
	}
	if strings.Join(fc.calls, " ") != "install:kaio-cert-manager" {
		t.Fatalf("calls = %v", fc.calls)
	}
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: "kaio-system", Name: "kaio-installation-demo-cluster"}, &cm); err != nil {
		t.Fatalf("installation record: %v", err)
	}

	// 001-AC2: a second apply changes nothing.
	fc.calls = nil
	if code, out, _ = run("apply", "-f", cfg); code != ExitOK || !strings.Contains(out, "No changes.") || len(fc.calls) != 0 {
		t.Fatalf("second apply: %d %s %v", code, out, fc.calls)
	}
	// AC13: the saved plan is stale now.
	if code, _, errOut = run("apply", "-f", cfg, "--plan", planFile); code != ExitError || !strings.Contains(errOut, "E_PLAN_STALE") || !strings.Contains(errOut, "Hint:") {
		t.Fatalf("stale plan: %d %s", code, errOut)
	}

	// AC16: status reads the record, also as a reader.
	canApply = false
	code, out, errOut = run("status", "-f", cfg, "-o", "json")
	if code != ExitOK {
		t.Fatalf("status: %d %s", code, errOut)
	}
	var rep statusReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil || len(rep.Addons) != 1 || !rep.Addons[0].Ready || rep.Addons[0].Workloads != 1 {
		t.Fatalf("status json: %v %s", err, out)
	}
	deploy.Status.AvailableReplicas = 0
	if err := c.Status().Update(ctx, deploy); err != nil {
		t.Fatal(err)
	}
	if code, out, _ = run("status", "-f", cfg); code != ExitError || !strings.Contains(out, "cert-manager") {
		t.Fatalf("unready status: %d %s", code, out)
	}

	// 001-AC6: uninstall needs --yes, keeps foreign CRDs, deletes KAIO CRDs only with --purge.
	canApply = true
	if code, _, _ = run("uninstall", "-f", cfg); code != ExitUsage {
		t.Fatalf("uninstall without --yes: %d", code)
	}
	if code, out, errOut = run("uninstall", "-f", cfg, "--yes", "--purge"); code != ExitOK || !strings.Contains(out, "deleted CRD certificates.cert-manager.io") {
		t.Fatalf("uninstall: %d %s %s", code, out, errOut)
	}
	if err := c.Get(ctx, client.ObjectKey{Name: theirs.Name}, &apiextensionsv1.CustomResourceDefinition{}); err != nil {
		t.Fatal("foreign CRD deleted")
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "kaio-system", Name: "kaio-installation-demo-cluster"}, &cm); err == nil {
		t.Fatal("record not deleted")
	}
}

func TestPlanUsageErrors(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"plan", "-o", "yaml"},
		{"plan", "--diff-mode", "magic"},
		{"status", "-o", "yaml"},
		{"apply", "extra"},
	} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if code, _, errOut := run("plan", "-f", filepath.Join(t.TempDir(), "missing.yaml")); code != ExitError || !strings.Contains(errOut, "invalid") {
		t.Errorf("missing file: %d %s", code, errOut)
	}
}

// 001-AC3: an unsupported live Kubernetes version fails plan before any change.
// Not parallel: it replaces the package-level connect function.
func TestPlanIncompatibleCluster(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "kaio.yaml")
	if err := os.WriteFile(cfg, []byte(lifecycleConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	canApply := true
	_, fc := useFakeCluster(t, &canApply)
	inner := connect
	connect = func(ctx context.Context, f *clusterFlags, p *v1alpha1.Platform) (*clusterConn, error) {
		c, err := inner(ctx, f, p)
		if c != nil {
			c.Version = "1.30"
		}
		return c, err
	}
	code, _, errOut := run("plan", "-f", cfg)
	if code != ExitError || !strings.Contains(errOut, "E_K8S_INCOMPATIBLE") || !strings.Contains(errOut, "1.30") {
		t.Fatalf("plan on 1.30: %d %s", code, errOut)
	}
	if code, _, _ = run("apply", "-f", cfg); code != ExitError || len(fc.calls) != 0 {
		t.Fatalf("apply on 1.30: %d %v", code, fc.calls)
	}
}

// 210-AC5: apply (and uninstall) in gitops mode exit with E_GITOPS_MODE
// before connecting: no API calls at all.
// Not parallel: it replaces the package-level connect function.
func TestGitOpsModeRefusesWrites(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "kaio.yaml")
	gitops := strings.Replace(lifecycleConfig, "spec:\n", "spec:\n  delivery:\n    mode: gitops\n    argocd: {repoURL: https://git.example.com/platform/cluster-config.git, path: platform/demo-cluster}\n", 1)
	if err := os.WriteFile(cfg, []byte(gitops), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := connect
	connected := 0
	connect = func(context.Context, *clusterFlags, *v1alpha1.Platform) (*clusterConn, error) {
		connected++
		return nil, errors.New("no cluster in this test")
	}
	t.Cleanup(func() { connect = prev })
	for _, args := range [][]string{{"apply", "-f", cfg}, {"uninstall", "--yes", "-f", cfg}} {
		if code, _, errOut := run(args...); code != ExitError || !strings.Contains(errOut, "E_GITOPS_MODE") {
			t.Errorf("%v: exit %d: %s", args, code, errOut)
		}
	}
	if connected != 0 {
		t.Fatalf("connected %d times", connected)
	}
	// Read-only commands still connect.
	if run("plan", "-f", cfg); connected != 1 {
		t.Fatalf("plan connected %d times", connected)
	}
}
