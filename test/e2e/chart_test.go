//go:build e2e

package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	helmNS = "kaio-chart-helm"
	argoNS = "kaio-chart-argo"
)

// chartConfig is the kaio.yaml the chart's server reads.
const chartConfig = `apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  server:
    enabled: true
    image: IMAGE
    scanInterval: 1m
    tls: {secretName: kaio-server-tls}
    auth:
      allowedGroups: ["system:serviceaccounts:` + viewersNS + `"]
`

// TestChartOCI checks spec 210 AC9 with the chart packaged like a release
// (ADR-0020) and pushed to the local registry: cosign verifies it, it
// installs with helm install oci://, and through an Argo CD Application.
func TestChartOCI(t *testing.T) {
	e := newEnv(t)
	chart, version := os.Getenv("KAIO_E2E_CHART"), os.Getenv("KAIO_E2E_CHART_VERSION")
	image := os.Getenv("KAIO_E2E_SERVER_IMAGE")
	if chart == "" || version == "" || image == "" {
		t.Skip("KAIO_E2E_CHART, KAIO_E2E_CHART_VERSION and KAIO_E2E_SERVER_IMAGE not set")
	}
	cfg := strings.Replace(chartConfig, "IMAGE", image, 1)
	step := func(name string, fn func(t *testing.T)) {
		if !t.Run(name, fn) {
			t.FailNow()
		}
	}

	step("cosign verifies the pushed chart", func(t *testing.T) {
		pub := os.Getenv("KAIO_E2E_COSIGN_PUB")
		if pub == "" {
			t.Skip("KAIO_E2E_COSIGN_PUB not set")
		}
		ref := strings.TrimPrefix(chart, "oci://") + ":" + version
		run(t, "cosign", "verify", "--key", pub, "--insecure-ignore-tlog", "--allow-http-registry", ref)
	})

	step("helm install oci:// (210-AC9)", func(t *testing.T) {
		e.waitNoTerminatingNamespaces()
		e.tlsSecret(helmNS)
		values := filepath.Join(e.dir, "config.yaml")
		if err := os.WriteFile(values, []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		run(t, "helm", "install", "kaio-server", chart, "--version", version, "--plain-http",
			"--namespace", helmNS, "--set", "replicas=1", "--set-file", "config="+values, "--wait", "--timeout", "5m")
		e.eventually("kaio-server Available in "+helmNS, e.deploymentAvailable(helmNS))
		// The chart's default image is the one it was packaged with.
		d := &appsv1.Deployment{}
		if err := e.c.Get(context.Background(), client.ObjectKey{Namespace: helmNS, Name: serverName}, d); err != nil {
			t.Fatal(err)
		}
		if got := d.Spec.Template.Spec.Containers[0].Image; got != image {
			t.Errorf("image %s, want the packaged default %s", got, image)
		}
		run(t, "helm", "uninstall", "kaio-server", "--namespace", helmNS, "--wait")
		e.deleteNamespace(helmNS)
	})

	step("Argo CD Application from the OCI registry (210-AC9)", func(t *testing.T) {
		manifest, registry := os.Getenv("KAIO_E2E_ARGOCD_MANIFEST"), os.Getenv("KAIO_E2E_REGISTRY_IN_CLUSTER")
		if manifest == "" || registry == "" {
			t.Skip("KAIO_E2E_ARGOCD_MANIFEST and KAIO_E2E_REGISTRY_IN_CLUSTER not set")
		}
		e.waitNoTerminatingNamespaces()
		e.createNamespace("argocd")
		run(t, "kubectl", "apply", "--server-side", "--namespace", "argocd", "-f", manifest)
		// Later tests need every namespace gone: drop Applications (and a
		// finalizer a stopped controller would never remove), then Argo CD.
		t.Cleanup(func() {
			ctx := context.Background()
			apps := &unstructured.UnstructuredList{}
			apps.SetAPIVersion("argoproj.io/v1alpha1")
			apps.SetKind("ApplicationList")
			if err := e.c.List(ctx, apps, client.InNamespace("argocd")); err == nil {
				for i := range apps.Items {
					a := &apps.Items[i]
					_ = e.c.Delete(ctx, a)
					_ = e.c.Patch(ctx, a, client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"finalizers":null}}`)))
				}
			}
			_ = exec.CommandContext(ctx, "kubectl", "delete", "--namespace", "argocd", "--ignore-not-found", "--timeout=3m", "-f", manifest).Run()
			e.deleteNamespace("argocd")
			e.deleteNamespace(argoNS)
			e.eventuallyLong("Argo CD namespaces deleted", 5*time.Minute, func(ctx context.Context) (bool, error) {
				for _, n := range []string{"argocd", argoNS} {
					err := e.c.Get(ctx, client.ObjectKey{Name: n}, &corev1.Namespace{})
					if !apierrors.IsNotFound(err) {
						return false, &waitErr{"namespace " + n + " still exists"}
					}
				}
				return true, nil
			})
		})
		e.eventually("argocd-repo-server Available", e.deploymentAvailableNamed("argocd", "argocd-repo-server"))
		e.tlsSecret(argoNS)

		repo := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-charts", Namespace: "argocd",
				Labels: map[string]string{"argocd.argoproj.io/secret-type": "repository"}},
			StringData: map[string]string{
				"type": "helm", "name": "kaio-charts", "url": registry + "/charts",
				"enableOCI": "true", "insecureOCIForceHttp": "true",
			},
		}
		if err := e.c.Create(context.Background(), repo); err != nil {
			t.Fatal(err)
		}
		// The core install has no default project (argocd-server makes it):
		// a project limited to this registry, namespace and the chart's
		// cluster-scoped kinds.
		project := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "argoproj.io/v1alpha1", "kind": "AppProject",
			"metadata": map[string]any{"name": "kaio", "namespace": "argocd"},
			"spec": map[string]any{
				"sourceRepos":  []any{registry + "/charts"},
				"destinations": []any{map[string]any{"server": "https://kubernetes.default.svc", "namespace": argoNS}},
				"clusterResourceWhitelist": []any{
					map[string]any{"group": "rbac.authorization.k8s.io", "kind": "ClusterRole"},
					map[string]any{"group": "rbac.authorization.k8s.io", "kind": "ClusterRoleBinding"},
				},
			},
		}}
		if err := e.c.Create(context.Background(), project); err != nil {
			t.Fatal(err)
		}
		app := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
			"metadata": map[string]any{"name": "kaio-server", "namespace": "argocd",
				"finalizers": []any{"resources-finalizer.argocd.argoproj.io"}},
			"spec": map[string]any{
				"project": "kaio",
				"source": map[string]any{
					"repoURL": registry + "/charts", "chart": "kaio-server", "targetRevision": version,
					"helm": map[string]any{"valuesObject": map[string]any{"replicas": int64(1), "config": cfg}},
				},
				"destination": map[string]any{"server": "https://kubernetes.default.svc", "namespace": argoNS},
				"syncPolicy": map[string]any{
					"automated":   map[string]any{},
					"syncOptions": []any{"ServerSideApply=true"},
				},
			},
		}}
		if err := e.c.Create(context.Background(), app); err != nil {
			t.Fatal(err)
		}
		e.eventuallyLong("Application kaio-server Synced and Healthy", 8*time.Minute, func(ctx context.Context) (bool, error) {
			u := app.DeepCopy()
			if err := e.c.Get(ctx, client.ObjectKeyFromObject(app), u); err != nil {
				return false, err
			}
			sync, _, _ := unstructured.NestedString(u.Object, "status", "sync", "status")
			health, _, _ := unstructured.NestedString(u.Object, "status", "health", "status")
			if sync == "Synced" && health == "Healthy" {
				return true, nil
			}
			conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
			b, _ := yaml.Marshal(conds)
			return false, &waitErr{"sync " + sync + ", health " + health + "\n" + string(b)}
		})
		e.eventually("kaio-server Available in "+argoNS, e.deploymentAvailable(argoNS))
		// Deleting the Application prunes what it installed.
		if err := e.c.Delete(context.Background(), app); err != nil {
			t.Fatal(err)
		}
		e.eventually("Application deleted", func(ctx context.Context) (bool, error) {
			err := e.c.Get(ctx, client.ObjectKeyFromObject(app), app.DeepCopy())
			return apierrors.IsNotFound(err), err
		})
	})
}

type waitErr struct{ s string }

func (w *waitErr) Error() string { return w.s }

// run runs a tool from PATH (helm, cosign, kubectl) and fails on error.
func run(t *testing.T, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	t.Logf("%s %s:\n%s", name, strings.Join(args, " "), out)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func (e *env) eventuallyLong(what string, d time.Duration, cond func(context.Context) (bool, error)) {
	e.t.Helper()
	deadline := time.Now().Add(d)
	var last error
	for time.Now().Before(deadline) {
		ok, err := cond(context.Background())
		if ok {
			return
		}
		last = err
		time.Sleep(5 * time.Second)
	}
	e.t.Fatalf("timed out waiting for %s (last error: %v)", what, last)
}

func (e *env) createNamespace(name string) {
	e.t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := e.c.Create(context.Background(), ns); err != nil && !apierrors.IsAlreadyExists(err) {
		e.t.Fatal(err)
	}
}

func (e *env) deleteNamespace(name string) {
	e.t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := e.c.Delete(context.Background(), ns); err != nil && !apierrors.IsNotFound(err) {
		e.t.Fatal(err)
	}
}

func (e *env) deploymentAvailable(ns string) func(context.Context) (bool, error) {
	return e.deploymentAvailableNamed(ns, serverName)
}

func (e *env) deploymentAvailableNamed(ns, name string) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		d := &appsv1.Deployment{}
		if err := e.c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, d); err != nil {
			return false, err
		}
		return d.Status.AvailableReplicas >= 1 && d.Status.AvailableReplicas == d.Status.Replicas, nil
	}
}

// tlsSecret creates the chart's TLS Secret with a self-signed certificate
// made for this run (nothing is checked in).
func (e *env) tlsSecret(ns string) {
	e.t.Helper()
	e.createNamespace(ns)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		e.t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: serverName},
		DNSNames:  []string{serverName, serverName + "." + ns + ".svc"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		e.t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		e.t.Fatal(err)
	}
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: serverTLSName, Namespace: ns},
		Type:       corev1.SecretTypeTLS,
		Data: map[string][]byte{
			corev1.TLSCertKey:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			corev1.TLSPrivateKeyKey: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}),
		},
	}
	if err := e.c.Create(context.Background(), s); err != nil {
		e.t.Fatal(err)
	}
}
