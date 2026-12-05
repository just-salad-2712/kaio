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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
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
		if code, _, _ := e.kaio("uninstall", "-f", v2); code != 2 {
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
// writes a kubeconfig with a short-lived token for it.
func (e *env) readerKubeconfig(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader", Namespace: systemNS}}
	objs := []client.Object{sa}
	for _, o := range rbac.Reader(rbac.ReaderOptions{}) {
		objs = append(objs, o.(client.Object))
	}
	subject := []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa.Name, Namespace: systemNS}}
	objs = append(objs,
		&rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader"}, Subjects: subject,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: rbac.ReaderName}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "kaio-e2e-reader", Namespace: systemNS}, Subjects: subject,
			RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: rbac.ReaderName}},
	)
	for _, o := range objs {
		if err := e.c.Create(ctx, o); err != nil {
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
`

// TestAllAddons runs after TestLifecycle, which uninstalled cert-manager but
// kept its CRDs: the first apply also re-adopts them.
func TestAllAddons(t *testing.T) {
	e := newEnv(t)
	on := e.writeConfig("all.yaml", strings.Replace(allAddons, "MONITORING", "true", 1))
	off := e.writeConfig("no-monitoring.yaml", strings.Replace(allAddons, "MONITORING", "false", 1))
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
		out := e.mustKaio("status", "-f", on, "-o", "json")
		for _, a := range []string{"cert-manager", "keda", "kyverno", "monitoring"} {
			if !strings.Contains(out, `"name": "`+a+`"`) {
				t.Fatalf("status lacks %s", a)
			}
		}
		for _, o := range []struct{ kind, ns, name string }{
			{"ServiceMonitor", "cert-manager", "kaio-cert-manager"},
			{"PrometheusRule", "cert-manager", "kaio-cert-manager"},
			{"ServiceMonitor", "keda", "kaio-keda-operator"},
			{"ServiceMonitor", "kyverno", "kaio-kyverno"},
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
		for _, ns := range []string{"cert-manager", "keda", "kyverno", "monitoring"} {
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
