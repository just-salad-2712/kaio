//go:build e2e

// Package e2e runs the kaio binary against a real cluster (kind in CI).
//
//	KAIO_BIN=$PWD/bin/kaio KUBECONFIG=... go test -tags e2e ./test/e2e/
//
// The cluster must be disposable: the test installs and removes addons.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/just-salad-2712/kaio/internal/helm"
	"github.com/just-salad-2712/kaio/internal/rbac"
)

const (
	platform   = "demo-cluster"
	systemNS   = "kaio-system"
	recordName = "kaio-installation-" + platform
)

type env struct {
	t   *testing.T
	dir string
	rc  *rest.Config
	c   client.Client
	cs  kubernetes.Interface
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if os.Getenv("KAIO_BIN") == "" {
		t.Skip("KAIO_BIN not set")
	}
	rc, err := ctrlconfig.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := apiextensionsv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(rc, client.Options{Scheme: s})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(rc)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, dir: t.TempDir(), rc: rc, c: c, cs: cs}
}

// kaio runs the binary in the test directory.
func (e *env) kaio(args ...string) (code int, stdout, stderr string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("KAIO_BIN"), args...)
	cmd.Dir = e.dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code = cmd.ProcessState.ExitCode()
	if err != nil && code < 0 {
		e.t.Fatalf("kaio %v: %v", args, err)
	}
	e.t.Logf("kaio %s → exit %d\n%s%s", strings.Join(args, " "), code, out.String(), errOut.String())
	return code, out.String(), errOut.String()
}

func (e *env) mustKaio(args ...string) string {
	e.t.Helper()
	code, out, _ := e.kaio(args...)
	if code != 0 {
		e.t.Fatalf("kaio %v: exit %d", args, code)
	}
	return out
}

func (e *env) writeConfig(name, body string) string {
	e.t.Helper()
	p := filepath.Join(e.dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return name
}

// waitTimeout bounds every eventually() wait.
const waitTimeout = 3 * time.Minute

func (e *env) eventually(what string, cond func(context.Context) (bool, error)) {
	e.t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(waitTimeout)
	var last error
	for time.Now().Before(deadline) {
		ok, err := cond(ctx)
		if ok {
			return
		}
		last = err
		time.Sleep(3 * time.Second)
	}
	e.t.Fatalf("timed out waiting for %s (last error: %v)", what, last)
}

func (e *env) resourceVersion(obj client.Object, ns, name string) string {
	e.t.Helper()
	if err := e.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, obj); err != nil {
		e.t.Fatalf("get %s/%s: %v", ns, name, err)
	}
	return obj.GetResourceVersion()
}

func certManager(kind string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetAPIVersion("cert-manager.io/v1")
	u.SetKind(kind)
	return u
}

// ready reports whether a cert-manager object has condition Ready=True.
func (e *env) ready(kind, ns, name string) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		u := certManager(kind)
		if err := e.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, u); err != nil {
			return false, err
		}
		conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, c := range conds {
			m, _ := c.(map[string]any)
			if m["type"] == "Ready" {
				return m["status"] == "True", fmt.Errorf("ready=%v: %v", m["status"], m["message"])
			}
		}
		return false, fmt.Errorf("%s %s has no Ready condition", kind, name)
	}
}

func (e *env) exists(obj client.Object, ns, name string) bool {
	err := e.c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: name}, obj)
	return err == nil
}

// certManagerRelease returns KAIO's cert-manager release, or nil.
func (e *env) certManagerRelease() *release.Release {
	e.t.Helper()
	cfg, err := helm.ConfigFromGetter(genericclioptions.NewConfigFlags(true))("cert-manager")
	if err != nil {
		e.t.Fatal(err)
	}
	r, err := action.NewGet(cfg).Run("kaio-cert-manager")
	if err != nil {
		return nil
	}
	rel, _ := r.(*release.Release)
	return rel
}

const baseConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  addons:
    cert-manager:
      enabled: true
      defaultIssuer: internal-ca
      issuers:
        - name: selfsigned
          selfSigned: {}
        - name: internal-ca
          ca: {secretRef: {name: kaio-e2e-ca}}
`

const removableIssuer = `        - name: to-remove
          selfSigned: {}
`

func TestLifecycle(t *testing.T) {
	e := newEnv(t)
	v1 := e.writeConfig("v1.yaml", baseConfig+removableIssuer)
	v2 := e.writeConfig("v2.yaml", baseConfig)
	v3 := e.writeConfig("v3.yaml", baseConfig+"    keda: {enabled: true}\n")
	broken := e.writeConfig("broken.yaml", strings.Replace(baseConfig, "      defaultIssuer:",
		"      values: {nodeSelector: {kaio.io/e2e: never}}\n      defaultIssuer:", 1))

	step := func(name string, fn func(t *testing.T)) {
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}

	step("apply installs cert-manager and issuers (001-AC1 partial, 220-AC1)", func(t *testing.T) {
		out := e.mustKaio("apply", "-f", v1)
		if !strings.Contains(out, "Apply complete") {
			t.Fatal("no completion message")
		}
		for _, name := range []string{"selfsigned", "to-remove"} {
			e.eventually("ClusterIssuer "+name+" Ready", e.ready("ClusterIssuer", "", name))
		}
		rel := e.certManagerRelease()
		if rel == nil || rel.Labels["app.kubernetes.io/managed-by"] != "kaio" {
			t.Fatalf("release not labelled as KAIO's: %+v", rel)
		}
	})

	step("ca issuer and a defaultIssuer certificate become Ready (220-AC4)", func(t *testing.T) {
		ctx := context.Background()
		ca := certManager("Certificate")
		ca.SetNamespace("cert-manager")
		ca.SetName("kaio-e2e-ca")
		ca.Object["spec"] = map[string]any{
			"isCA": true, "commonName": "kaio-e2e-ca", "secretName": "kaio-e2e-ca",
			"issuerRef": map[string]any{"kind": "ClusterIssuer", "name": "selfsigned"},
		}
		if err := e.c.Create(ctx, ca); err != nil {
			t.Fatal(err)
		}
		e.eventually("CA certificate", e.ready("Certificate", "cert-manager", "kaio-e2e-ca"))
		e.eventually("ClusterIssuer internal-ca Ready", e.ready("ClusterIssuer", "", "internal-ca"))
		leaf := certManager("Certificate")
		leaf.SetNamespace("default")
		leaf.SetName("demo-tls")
		leaf.Object["spec"] = map[string]any{
			"dnsNames": []any{"demo.example.com"}, "secretName": "demo-tls",
			"issuerRef": map[string]any{"kind": "ClusterIssuer", "name": "internal-ca"},
		}
		if err := e.c.Create(ctx, leaf); err != nil {
			t.Fatal(err)
		}
		e.eventually("defaultIssuer certificate", e.ready("Certificate", "default", "demo-tls"))
	})

	step("second apply changes nothing (001-AC2, 200-AC6)", func(t *testing.T) {
		recRV := e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName)
		depRV := e.resourceVersion(&appsv1.Deployment{}, "cert-manager", "kaio-cert-manager")
		revision := e.certManagerRelease().Version
		// No "started" audit event: the apply lock (a Lease write) was not taken.
		if out := e.mustKaio("apply", "-f", v1); !strings.Contains(out, "No changes.") || strings.Contains(out, `"result":"started"`) {
			t.Fatal("second apply was not empty")
		}
		if e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName) != recRV ||
			e.resourceVersion(&appsv1.Deployment{}, "cert-manager", "kaio-cert-manager") != depRV ||
			e.certManagerRelease().Version != revision {
			t.Fatal("second apply wrote to the cluster")
		}
	})

	step("reader identity: client-mode plan and status, no apply (200-AC15, AC16)", func(t *testing.T) {
		kubeconfig := e.readerKubeconfig(t)
		code, out, _ := e.kaio("plan", "-f", v1, "--kubeconfig", kubeconfig, "-o", "json")
		if code != 0 || !strings.Contains(out, `"diffMode": "client"`) {
			t.Fatalf("reader plan: exit %d", code)
		}
		if code, out, _ = e.kaio("status", "-f", v1, "--kubeconfig", kubeconfig, "-o", "json"); code != 0 || !strings.Contains(out, `"name": "cert-manager"`) {
			t.Fatalf("reader status: exit %d", code)
		}
		if code, _, stderr := e.kaio("apply", "-f", v1, "--kubeconfig", kubeconfig); code == 0 || !strings.Contains(stderr, "apply lock") {
			t.Fatalf("reader apply: exit %d", code)
		}
		cm := &corev1.ConfigMap{}
		e.resourceVersion(cm, systemNS, recordName)
		if s := fmt.Sprint(cm.Data, cm.BinaryData); strings.Contains(s, "PRIVATE KEY") || strings.Contains(s, "tls.key") {
			t.Fatal("installation record contains key material")
		}
	})

	step("removed issuers are pruned, foreign ones kept; old plans are stale (220-AC8, 200-AC13)", func(t *testing.T) {
		planFile := filepath.Join(e.dir, "old-plan.json")
		e.mustKaio("plan", "-f", v1, "--out", planFile)
		foreign := certManager("ClusterIssuer")
		foreign.SetName("foreign-issuer")
		foreign.Object["spec"] = map[string]any{"selfSigned": map[string]any{}}
		if err := e.c.Create(context.Background(), foreign); err != nil {
			t.Fatal(err)
		}
		e.mustKaio("apply", "-f", v2)
		if e.exists(certManager("ClusterIssuer"), "", "to-remove") {
			t.Fatal("removed issuer still exists")
		}
		if !e.exists(certManager("ClusterIssuer"), "", "foreign-issuer") {
			t.Fatal("foreign issuer was deleted")
		}
		if code, _, stderr := e.kaio("apply", "-f", v1, "--plan", planFile); code == 0 || !strings.Contains(stderr, "E_PLAN_STALE") {
			t.Fatalf("stale plan applied: exit %d", code)
		}
	})

	step("a foreign release blocks the plan (200-AC8)", func(t *testing.T) {
		e.installForeignRelease(t, "keda", "kaio-keda")
		recRV := e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName)
		if code, _, stderr := e.kaio("plan", "-f", v3); code == 0 || !strings.Contains(stderr, "E_FOREIGN_RELEASE") {
			t.Fatalf("plan with foreign release: exit %d", code)
		}
		if code, _, stderr := e.kaio("apply", "-f", v3); code == 0 || !strings.Contains(stderr, "E_FOREIGN_RELEASE") {
			t.Fatalf("apply with foreign release: exit %d", code)
		}
		if e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName) != recRV {
			t.Fatal("record changed")
		}
		cfg, err := helm.ConfigFromGetter(genericclioptions.NewConfigFlags(true))("keda")
		if err != nil {
			t.Fatal(err)
		}
		u := action.NewUninstall(cfg)
		u.WaitStrategy = kube.HookOnlyStrategy
		if _, err := u.Run("kaio-keda"); err != nil {
			t.Fatal(err)
		}
	})

	step("a failing upgrade is rolled back (200-AC12)", func(t *testing.T) {
		before := e.certManagerRelease().Version
		recRV := e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName)
		code, _, stderr := e.kaio("apply", "-f", broken, "--timeout", "90s")
		if code == 0 || !strings.Contains(stderr, "rolled back") {
			t.Fatalf("broken upgrade: exit %d", code)
		}
		rel := e.certManagerRelease()
		if rel.Version != before+2 || rel.Info.Status.String() != "deployed" {
			t.Fatalf("release after rollback: revision %d (was %d), %s", rel.Version, before, rel.Info.Status)
		}
		if e.resourceVersion(&corev1.ConfigMap{}, systemNS, recordName) != recRV {
			t.Fatal("record changed by a failed apply")
		}
		e.eventually("cert-manager available again", func(ctx context.Context) (bool, error) {
			d := &appsv1.Deployment{}
			if err := e.c.Get(ctx, client.ObjectKey{Namespace: "cert-manager", Name: "kaio-cert-manager"}, d); err != nil {
				return false, err
			}
			return d.Status.AvailableReplicas == *d.Spec.Replicas && d.Status.UpdatedReplicas == *d.Spec.Replicas, nil
		})
		e.mustKaio("status", "-f", v2)
	})

	step("uninstall removes addons and wiring, keeps CRDs (001-AC6)", func(t *testing.T) {
		if code, _, _ := e.kaio("uninstall", "-f", v2); code != 64 {
			t.Fatalf("uninstall without --yes: exit %d", code)
		}
		e.mustKaio("uninstall", "-f", v2, "--yes")
		if e.certManagerRelease() != nil {
			t.Fatal("release still installed")
		}
		if e.exists(&corev1.ConfigMap{}, systemNS, recordName) {
			t.Fatal("installation record still exists")
		}
		if !e.exists(&apiextensionsv1.CustomResourceDefinition{}, "", "certificates.cert-manager.io") {
			t.Fatal("CRDs were removed without --purge")
		}
		if code, _, _ := e.kaio("status", "-f", v2); code == 0 {
			t.Fatal("status succeeded after uninstall")
		}
	})
}

// readerKubeconfig binds a ServiceAccount to the kaio-reader roles and
// writes a kubeconfig with a short-lived token for it. With metrics, the
// reader may also reach KAIO's Prometheus through the service proxy.
func (e *env) readerKubeconfig(t *testing.T, metrics ...rbac.MetricsService) string {
	t.Helper()
	ctx := context.Background()
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader", Namespace: systemNS}}
	objs := []client.Object{sa}
	opts := rbac.ReaderOptions{}
	if len(metrics) > 0 {
		opts.Metrics = &metrics[0]
	}
	for _, o := range rbac.Reader(opts) {
		objs = append(objs, o.(client.Object))
	}
	subject := []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa.Name, Namespace: systemNS}}
	if m := opts.Metrics; m != nil {
		objs = append(objs, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader-metrics", Namespace: m.Namespace}, Subjects: subject,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: rbac.ReaderMetricsName}})
	}
	objs = append(objs,
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader"}, Subjects: subject,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: rbac.ReaderName}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader", Namespace: systemNS}, Subjects: subject,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: rbac.ReaderName}},
	)
	for _, o := range objs {
		if err := e.c.Create(ctx, o); err != nil && !apierrors.IsAlreadyExists(err) {
			t.Fatalf("create %T %s: %v", o, o.GetName(), err)
		}
	}
	exp := int64(3600)
	tr, err := e.cs.CoreV1().ServiceAccounts(systemNS).CreateToken(ctx, sa.Name,
		&authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &exp}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["kind"] = &clientcmdapi.Cluster{Server: e.rc.Host, CertificateAuthorityData: e.rc.CAData}
	cfg.AuthInfos["reader"] = &clientcmdapi.AuthInfo{Token: tr.Status.Token}
	cfg.Contexts["reader"] = &clientcmdapi.Context{Cluster: "kind", AuthInfo: "reader"}
	cfg.CurrentContext = "reader"
	p := filepath.Join(e.dir, "reader.kubeconfig")
	if err := clientcmd.WriteToFile(*cfg, p); err != nil {
		t.Fatal(err)
	}
	return p
}

// installForeignRelease installs a tiny release that KAIO does not manage.
func (e *env) installForeignRelease(t *testing.T, ns, name string) {
	t.Helper()
	cfg, err := helm.ConfigFromGetter(genericclioptions.NewConfigFlags(true))(ns)
	if err != nil {
		t.Fatal(err)
	}
	ch := &chartv2.Chart{
		Metadata: &chartv2.Metadata{APIVersion: chartv2.APIVersionV2, Name: "foreign", Version: "0.1.0"},
		Templates: []*common.File{{Name: "templates/cm.yaml", Data: []byte(
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: foreign\ndata:\n  owner: someone-else\n")}},
	}
	i := action.NewInstall(cfg)
	i.ReleaseName, i.Namespace, i.CreateNamespace, i.WaitStrategy = name, ns, true, kube.HookOnlyStrategy
	if _, err := i.RunWithContext(context.Background(), ch, nil); err != nil {
		t.Fatal(err)
	}
}

const allAddons = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  profile: dev
  addons:
    cert-manager:
      enabled: true
      defaultIssuer: unreachable-acme
      issuers:
        - name: selfsigned
          selfSigned: {}
        - name: unreachable-acme
          acme:
            server: https://acme.example.com/directory
            email: platform@example.com
            privateKeySecretRef: {name: unreachable-acme-account}
            solvers: [{http01: {ingressClassName: none}}]
    keda: {enabled: true}
    kyverno: {enabled: true}
    monitoring:
      enabled: MONITORING
      grafana: {enabled: false}
    storage:
      enabled: true
      provider: none
      classes:
        - name: kaio-e2e-autoscale
          provisioner: rancher.io/local-path
      autoscale:
        enabled: MONITORING
        maxSize: 10Gi
        classes: [kaio-e2e-autoscale]
`

// TestAllAddons runs after TestLifecycle, which uninstalled cert-manager but
// kept its CRDs: the first apply also re-adopts them.
func TestAllAddons(t *testing.T) {
	e := newEnv(t)
	on := e.writeConfig("all.yaml", strings.ReplaceAll(allAddons, "MONITORING", "true"))
	off := e.writeConfig("no-monitoring.yaml", strings.ReplaceAll(allAddons, "MONITORING", "false"))
	step := func(name string, fn func(t *testing.T)) {
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}

	step("all four addons become Ready with their wiring within 10 minutes (001-AC1, 200-AC7)", func(t *testing.T) {
		start := time.Now()
		e.mustKaio("apply", "-f", on)
		if d := time.Since(start); d > 10*time.Minute {
			t.Fatalf("apply took %s", d)
		}
		// Workloads created by operators (Prometheus, Alertmanager) start
		// after Helm's readiness wait; status reports them as they come up.
		var out string
		e.eventually("status Ready", func(context.Context) (bool, error) {
			code, stdout, stderr := e.kaio("status", "-f", on, "-o", "json")
			out = stdout
			return code == 0, fmt.Errorf("exit %d: %s", code, stderr)
		})
		if d := time.Since(start); d > 10*time.Minute {
			t.Fatalf("platform Ready after %s", d)
		}
		for _, a := range []string{"cert-manager", "keda", "kyverno", "monitoring", "storage"} {
			if !strings.Contains(out, `"name": "`+a+`"`) {
				t.Fatalf("status lacks %s", a)
			}
		}
		for _, o := range []struct{ kind, ns, name string }{
			{"ServiceMonitor", "cert-manager", "kaio-cert-manager"},
			{"PrometheusRule", "cert-manager", "kaio-cert-manager"},
			{"ServiceMonitor", "keda", "kaio-keda-operator"},
			{"ServiceMonitor", "kyverno", "kaio-kyverno"},
			{"PrometheusRule", "kaio-storage", "kaio-storage"},
		} {
			u := &unstructured.Unstructured{}
			u.SetAPIVersion("monitoring.coreos.com/v1")
			u.SetKind(o.kind)
			if !e.exists(u, o.ns, o.name) {
				t.Fatalf("%s %s/%s missing", o.kind, o.ns, o.name)
			}
		}
		cm := &corev1.ConfigMap{}
		e.resourceVersion(cm, "keda", "kaio-prometheus")
		if cm.Data["serverAddress"] != "http://prometheus-operated.monitoring.svc:9090" {
			t.Fatalf("KEDA prometheus address = %q", cm.Data["serverAddress"])
		}
	})

	step("every addon pod runs an image pinned by digest (200-AC11)", func(t *testing.T) {
		for _, ns := range []string{"cert-manager", "keda", "kyverno", "monitoring", "kaio-storage"} {
			pods := &corev1.PodList{}
			if err := e.c.List(context.Background(), pods, client.InNamespace(ns)); err != nil {
				t.Fatal(err)
			}
			if len(pods.Items) == 0 {
				t.Fatalf("no pods in %s", ns)
			}
			for _, p := range pods.Items {
				for _, c := range append(p.Spec.InitContainers, p.Spec.Containers...) {
					if !strings.Contains(c.Image, "@sha256:") {
						t.Errorf("%s/%s container %s runs %s", ns, p.Name, c.Name, c.Image)
					}
				}
			}
		}
	})

	step("doctor runs every rule with the reader identity (001-AC10 partial, 220-AC11)", func(t *testing.T) {
		kubeconfig := e.readerKubeconfig(t, rbac.MetricsService{Namespace: "monitoring", Name: "prometheus-operated", Port: 9090})
		code, out, stderr := e.kaio("doctor", "-f", on, "--security", "-o", "json", "--kubeconfig", kubeconfig)
		var rep struct {
			Findings []struct {
				ID, Severity string
				Evidence     []struct{ Text string }
			}
			Errors []struct{ Rule, Error string }
			Rules  []string
		}
		if err := json.Unmarshal([]byte(out), &rep); code != 0 || err != nil {
			t.Fatalf("doctor: exit %d, %v\n%s\n%s", code, err, out, stderr)
		}
		if len(rep.Errors) > 0 || len(rep.Rules) < 20 {
			t.Fatalf("rules %d, errors %v", len(rep.Rules), rep.Errors)
		}
		// test/e2e/kind.yaml issues 5-day control-plane certificates.
		shortCerts := os.Getenv("KAIO_E2E_SHORT_CERTS") == "1"
		certFinding := false
		for _, f := range rep.Findings {
			t.Logf("finding %s %s %v", f.Severity, f.ID, f.Evidence)
			switch f.ID {
			case "platform.control-plane-cert-expiring":
				certFinding = f.Severity == "high"
				if !shortCerts {
					t.Errorf("unexpected %s %s", f.Severity, f.ID)
				}
			case "platform.image-not-pinned", "platform.addon-drift", "cert-manager.webhook-unavailable", "keda.metrics-apiserver-unavailable", "platform.version-incompatible",
				// The reader reaches Prometheus through the service proxy (spec 200 §4.9).
				"platform.metrics-unavailable":
				t.Errorf("healthy platform reports %s", f.ID)
			}
		}
		if shortCerts && !certFinding {
			t.Error("5-day API server certificate: no high platform.control-plane-cert-expiring finding")
		}
	})

	step("eval scenarios E1–E5, E8–E11 (001-AC7, 230-AC6)", func(t *testing.T) {
		kubeconfig := e.readerKubeconfig(t, rbac.MetricsService{Namespace: "monitoring", Name: "prometheus-operated", Port: 9090})
		e.evalScenarios(t, on, kubeconfig)
	})

	step("MCP over stdio as the reader: E6, E7, every tool, no writes (300-AC3, AC4, AC6; 001-AC10–AC14)", func(t *testing.T) {
		kubeconfig := e.readerKubeconfig(t, rbac.MetricsService{Namespace: "monitoring", Name: "prometheus-operated", Port: 9090})
		e.mcpScenarios(t, on, kubeconfig)
	})

	step("KEDA and Kyverno webhooks use their own CA, not the unreachable defaultIssuer (220-AC5)", func(t *testing.T) {
		ctx := context.Background()
		for _, ns := range []string{"keda", "kyverno"} {
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("cert-manager.io/v1")
			list.SetKind("CertificateList")
			if err := e.c.List(ctx, list, client.InNamespace(ns)); err != nil {
				t.Fatal(err)
			}
			if len(list.Items) == 0 {
				t.Fatalf("no cert-manager Certificates in %s", ns)
			}
			for _, c := range list.Items {
				if ref, _, _ := unstructured.NestedString(c.Object, "spec", "issuerRef", "name"); ref == "unreachable-acme" {
					t.Fatalf("%s/%s uses the defaultIssuer", ns, c.GetName())
				}
				e.eventually("Certificate "+ns+"/"+c.GetName(), e.ready("Certificate", ns, c.GetName()))
			}
		}
		// Kyverno's webhook answers: a server-side dry-run Pod create goes through it.
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-webhook", Namespace: "default"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "registry.example.com/pause:3"}}},
		}
		e.eventually("Kyverno webhook", func(ctx context.Context) (bool, error) {
			err := e.c.Create(ctx, pod.DeepCopy(), client.DryRunAll)
			return err == nil, err
		})
	})

	step("pvc-autoresizer may patch PVCs and nothing more (230-AC9)", func(t *testing.T) {
		sa := "system:serviceaccount:kaio-storage:kaio-pvc-autoresizer-controller"
		for _, c := range []struct {
			verb, resource, ns string
			allowed            bool
		}{
			{"patch", "persistentvolumeclaims", "default", true},
			{"list", "storageclasses", "", true},
			{"delete", "persistentvolumeclaims", "default", false},
			{"patch", "persistentvolumes", "", false},
			{"get", "secrets", "default", false},
			{"list", "pods", "default", false},
		} {
			group := ""
			if c.resource == "storageclasses" {
				group = "storage.k8s.io"
			}
			got := e.can(t, sa, c.verb, group, c.resource, c.ns)
			if got != c.allowed {
				t.Errorf("%s %s %s: allowed=%v, want %v", sa, c.verb, c.resource, got, c.allowed)
			}
		}
	})

	step("PVC limits above autoscale.maxSize are denied (230 §4.2)", func(t *testing.T) {
		pvc := func(limit string) *corev1.PersistentVolumeClaim {
			class := "kaio-e2e-autoscale"
			return &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{GenerateName: "kaio-e2e-limit-", Namespace: "default",
					Annotations: map[string]string{"resize.topolvm.io/storage_limit": limit}},
				Spec: corev1.PersistentVolumeClaimSpec{
					StorageClassName: &class,
					AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
					Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
				},
			}
		}
		// The policy is enforced once the API server has loaded it.
		e.eventually("limit policy", func(ctx context.Context) (bool, error) {
			err := e.c.Create(ctx, pvc("1Ti"), client.DryRunAll)
			return err != nil && strings.Contains(err.Error(), "maxSize"), err
		})
		if err := e.c.Create(context.Background(), pvc("5Gi"), client.DryRunAll); err != nil {
			t.Fatalf("limit within maxSize denied: %v", err)
		}
	})

	step("disabling monitoring removes its wiring and KEDA's Prometheus address (001-AC4, 200-AC7)", func(t *testing.T) {
		e.mustKaio("apply", "-f", off)
		if e.certManagerRelease() == nil {
			t.Fatal("cert-manager was removed")
		}
		sm := &unstructured.Unstructured{}
		sm.SetAPIVersion("monitoring.coreos.com/v1")
		sm.SetKind("ServiceMonitor")
		if e.exists(sm, "keda", "kaio-keda-operator") {
			t.Fatal("ServiceMonitor kept after disabling monitoring")
		}
		if e.exists(&corev1.ConfigMap{}, "keda", "kaio-prometheus") {
			t.Fatal("KEDA prometheus address kept after disabling monitoring")
		}
		e.mustKaio("status", "-f", off)
	})

	step("uninstall --purge removes KAIO CRDs", func(t *testing.T) {
		e.mustKaio("uninstall", "-f", off, "--yes", "--purge")
		if e.exists(&apiextensionsv1.CustomResourceDefinition{}, "", "certificates.cert-manager.io") {
			t.Fatal("cert-manager CRDs kept with --purge")
		}
	})
}

// can asks the API server whether user may perform verb on resource.
func (e *env) can(t *testing.T, user, verb, group, res, ns string) bool {
	t.Helper()
	sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User:               user,
		Groups:             []string{"system:serviceaccounts", "system:serviceaccounts:kaio-storage", "system:authenticated"},
		ResourceAttributes: &authorizationv1.ResourceAttributes{Verb: verb, Group: group, Resource: res, Namespace: ns},
	}}
	out, err := e.cs.AuthorizationV1().SubjectAccessReviews().Create(context.Background(), sar, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return out.Status.Allowed
}

const storageConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  addons:
    storage:
      enabled: true
      provider: local-path
      classes:
        - name: kaio-local
          default: false
`

// TestStorage installs KAIO's local-path provisioner next to kind's own and
// writes through a PVC of the KAIO-managed class (230-AC1, AC7).
func TestStorage(t *testing.T) {
	e := newEnv(t)
	cfg := e.writeConfig("storage.yaml", storageConfig)
	ctx := context.Background()
	step := func(name string, fn func(t *testing.T)) {
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}
	// kind ships a default class "standard"; KAIO must leave it alone.
	foreignDefault := ""
	if e.exists(&storagev1.StorageClass{}, "", "standard") {
		foreignDefault = e.resourceVersion(&storagev1.StorageClass{}, "", "standard")
	}

	step("a PVC of the KAIO class binds and a pod writes to it (230-AC1)", func(t *testing.T) {
		e.mustKaio("apply", "-f", cfg)
		sc := &storagev1.StorageClass{}
		e.resourceVersion(sc, "", "kaio-local")
		if sc.Provisioner != "kaio.io/local-path" || sc.Annotations["storageclass.kubernetes.io/is-default-class"] != "false" {
			t.Fatalf("StorageClass kaio-local: provisioner %s, annotations %v", sc.Provisioner, sc.Annotations)
		}
		class := "kaio-local"
		pvc := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-data", Namespace: "default"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &class,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("64Mi")}},
			},
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-writer", Namespace: "default"},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyNever,
				Containers: []corev1.Container{{
					Name: "w", Image: busyboxImage,
					Command:      []string{"sh", "-c", "echo kaio > /data/f && cat /data/f"},
					VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}},
				}},
				Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvc.Name}}}},
			},
		}
		for _, o := range []client.Object{pvc, pod} {
			if err := e.c.Create(ctx, o); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			_ = e.c.Delete(ctx, pod)
			_ = e.c.Delete(ctx, pvc)
		})
		e.eventually("writer pod", func(ctx context.Context) (bool, error) {
			p := &corev1.Pod{}
			if err := e.c.Get(ctx, client.ObjectKeyFromObject(pod), p); err != nil {
				return false, err
			}
			if p.Status.Phase == corev1.PodFailed {
				t.Fatalf("writer pod failed: %+v", p.Status)
			}
			return p.Status.Phase == corev1.PodSucceeded, fmt.Errorf("phase %s", p.Status.Phase)
		})
		got := &corev1.PersistentVolumeClaim{}
		e.resourceVersion(got, "default", pvc.Name)
		if got.Status.Phase != corev1.ClaimBound {
			t.Fatalf("PVC phase %s", got.Status.Phase)
		}
		// Clean up while the provisioner still runs, so it deletes the volume.
		_ = e.c.Delete(ctx, pod)
		_ = e.c.Delete(ctx, pvc)
		e.eventually("PV removal", func(ctx context.Context) (bool, error) {
			pv := &corev1.PersistentVolume{}
			err := e.c.Get(ctx, client.ObjectKey{Name: got.Spec.VolumeName}, pv)
			return err != nil, err
		})
	})

	step("KAIO does not touch the foreign default class (230-AC7)", func(t *testing.T) {
		if foreignDefault == "" {
			t.Skip("cluster has no class \"standard\"")
		}
		if rv := e.resourceVersion(&storagev1.StorageClass{}, "", "standard"); rv != foreignDefault {
			t.Fatalf("StorageClass standard changed: resourceVersion %s → %s", foreignDefault, rv)
		}
	})

	step("uninstall removes the provisioner and the KAIO class", func(t *testing.T) {
		e.mustKaio("uninstall", "-f", cfg, "--yes")
		if e.exists(&storagev1.StorageClass{}, "", "kaio-local") {
			t.Fatal("StorageClass kaio-local kept after uninstall")
		}
		if !e.exists(&storagev1.StorageClass{}, "", "standard") && foreignDefault != "" {
			t.Fatal("uninstall removed the foreign class")
		}
	})
}

// busyboxImage is the helper image KAIO pins for local-path (compat matrix).
const busyboxImage = "docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"

const foreignEBSConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  addons:
    storage:
      enabled: true
      provider: aws-ebs
      awsEBS:
        serviceAccountRoleARN: arn:aws:iam::111122223333:role/ebs-csi
      classes:
        - name: kaio-e2e-gp3
          parameters: {type: gp3}
`

// TestStorageForeignEBS: with an EBS CSI driver installed outside KAIO (the
// EKS managed add-on, simulated by its CSIDriver object), KAIO installs no
// second driver and still manages its classes (230-AC8).
func TestStorageForeignEBS(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := e.writeConfig("foreign-ebs.yaml", foreignEBSConfig)
	attach := true
	driver := &storagev1.CSIDriver{
		ObjectMeta: metav1.ObjectMeta{Name: "ebs.csi.aws.com", Labels: map[string]string{"app.kubernetes.io/managed-by": "EKS"}},
		Spec:       storagev1.CSIDriverSpec{AttachRequired: &attach},
	}
	if err := e.c.Create(ctx, driver); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.c.Delete(ctx, driver) })

	out := e.mustKaio("plan", "-f", cfg)
	if strings.Contains(out, "kaio-aws-ebs-csi-driver") || !strings.Contains(out, "manages StorageClasses only") {
		t.Fatalf("plan does not skip the foreign driver:\n%s", out)
	}
	e.mustKaio("apply", "-f", cfg)
	sc := &storagev1.StorageClass{}
	e.resourceVersion(sc, "", "kaio-e2e-gp3")
	if sc.Provisioner != "ebs.csi.aws.com" || sc.Parameters["encrypted"] != "true" {
		t.Fatalf("StorageClass: provisioner %s, parameters %v", sc.Provisioner, sc.Parameters)
	}
	if e.exists(&appsv1.Deployment{}, "kaio-storage", "ebs-csi-controller") {
		t.Fatal("KAIO installed a second EBS CSI driver")
	}
	if rv := e.resourceVersion(&storagev1.CSIDriver{}, "", "ebs.csi.aws.com"); rv != driver.ResourceVersion {
		t.Fatalf("foreign CSIDriver changed: %s → %s", driver.ResourceVersion, rv)
	}
	e.mustKaio("uninstall", "-f", cfg, "--yes")
	if !e.exists(&storagev1.CSIDriver{}, "", "ebs.csi.aws.com") {
		t.Fatal("uninstall removed the foreign CSIDriver")
	}
}

const gitopsConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  delivery:
    mode: gitops
    argocd: {repoURL: https://git.example.com/platform/cluster-config.git, path: platform/demo-cluster}
  addons:
    cert-manager:
      enabled: true
      issuers: [{name: selfsigned, selfSigned: {}}]
    storage:
      enabled: true
      provider: local-path
      classes: [{name: kaio-gitops-local}]
`

// TestGitOpsManifests renders --format manifests and server-side applies
// it wave by wave, as a GitOps controller would (210-AC5, AC8). Last in
// the file: it leaves nothing behind but needs no KAIO record either.
func TestGitOpsManifests(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := e.writeConfig("gitops.yaml", gitopsConfig)
	out := filepath.Join(e.dir, "out")

	if code, _, errOut := e.kaio("apply", "-f", cfg); code == 0 || !strings.Contains(errOut, "E_GITOPS_MODE") {
		t.Fatalf("apply in gitops mode: exit %d %s", code, errOut)
	}
	e.mustKaio("render", "-f", cfg, "--format", "manifests", "-o", out, "--verify-artifacts")
	waves, err := filepath.Glob(filepath.Join(out, "*", "manifests.yaml"))
	if err != nil || len(waves) == 0 {
		t.Fatalf("no waves rendered: %v", err)
	}
	slices.Sort(waves)
	var applied []*unstructured.Unstructured
	t.Cleanup(func() {
		for i := len(applied) - 1; i >= 0; i-- {
			_ = e.c.Delete(ctx, applied[i])
		}
	})
	for _, w := range waves {
		b, err := os.ReadFile(w)
		if err != nil {
			t.Fatal(err)
		}
		objs, err := helm.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`image: *"?([^"\s]+)`).FindAllStringSubmatch(string(b), -1) {
			if !strings.Contains(m[1], "@sha256:") {
				t.Fatalf("%s deploys %s without a digest (210-AC8)", w, m[1])
			}
		}
		for _, o := range objs {
			e.eventually("apply "+o.GetKind()+" "+o.GetName(), func(ctx context.Context) (bool, error) {
				err := e.c.Apply(ctx, client.ApplyConfigurationFromUnstructured(o.DeepCopy()), client.FieldOwner("kaio-e2e-gitops"), client.ForceOwnership)
				return err == nil, err
			})
			applied = append(applied, o)
		}
		for _, o := range objs {
			if o.GetKind() != "Deployment" {
				continue
			}
			e.eventually("Deployment "+o.GetNamespace()+"/"+o.GetName(), func(ctx context.Context) (bool, error) {
				d := &appsv1.Deployment{}
				if err := e.c.Get(ctx, client.ObjectKeyFromObject(o), d); err != nil {
					return false, err
				}
				return d.Status.AvailableReplicas > 0 && d.Status.AvailableReplicas == d.Status.Replicas, fmt.Errorf("available %d/%d", d.Status.AvailableReplicas, d.Status.Replicas)
			})
		}
	}
	e.eventually("ClusterIssuer selfsigned", e.ready("ClusterIssuer", "", "selfsigned"))
	if !e.exists(&storagev1.StorageClass{}, "", "kaio-gitops-local") {
		t.Fatal("StorageClass from the early wave missing")
	}
	// Nothing in gitops mode wrote a KAIO installation record.
	if e.exists(&corev1.ConfigMap{}, systemNS, recordName) {
		t.Fatal("gitops render left an installation record")
	}
}
