//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// Eval scenarios (spec 001 §4.7, spec 230 AC6): each breaks the installed
// platform in one way and asserts that doctor, run with the reader identity,
// reports the expected rule for the broken resource with evidence and a
// remediation. Time-based rules are judged with the hidden --assume-time
// flag instead of waiting minutes or hours.

const evalNS = "kaio-eval"

// pauseImage never listens on a port: a scrape target that is always down.
const pauseImage = "registry.k8s.io/pause:3.10"

type evalFinding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Resource *struct {
		Kind, Namespace, Name string
	} `json:"resource"`
	Evidence []struct {
		Source, Text string
		Untrusted    bool
	} `json:"evidence"`
	Remediation string `json:"remediation"`
}

func (f evalFinding) on(kind, ns, name string) bool {
	return f.Resource != nil && f.Resource.Kind == kind && f.Resource.Namespace == ns && f.Resource.Name == name
}

func (f evalFinding) evidence() string {
	var b strings.Builder
	for _, ev := range f.Evidence {
		fmt.Fprintf(&b, "%s: %s\n", ev.Source, ev.Text)
	}
	return b.String()
}

// doctorAt runs doctor as the reader, evaluating as of now+ahead.
func (e *env) doctorAt(t *testing.T, cfg, kubeconfig string, ahead time.Duration, args ...string) []evalFinding {
	t.Helper()
	at := time.Now().Add(ahead).UTC().Format(time.RFC3339)
	code, out, stderr := e.kaioQuiet(t, append([]string{"doctor", "-f", cfg, "-o", "json", "--kubeconfig", kubeconfig, "--assume-time", at}, args...)...)
	var rep struct {
		Findings []evalFinding
		Errors   []struct{ Rule, Error string }
	}
	if err := json.Unmarshal([]byte(out), &rep); code != 0 || err != nil {
		t.Fatalf("doctor: exit %d, %v\n%s", code, err, stderr)
	}
	if len(rep.Errors) > 0 {
		t.Fatalf("rule errors: %v", rep.Errors)
	}
	return rep.Findings
}

// expect waits until doctor reports rule id on the resource, then checks
// the finding is complete and its evidence contains every snippet.
func (e *env) expect(t *testing.T, cfg, kubeconfig string, ahead time.Duration, id, kind, ns, name string, snippets ...string) evalFinding {
	t.Helper()
	var got evalFinding
	poll(t, id+" on "+kind+" "+ns+"/"+name, func(context.Context) (bool, error) {
		var seen []string
		for _, f := range e.doctorAt(t, cfg, kubeconfig, ahead) {
			if f.on(kind, ns, name) {
				seen = append(seen, f.ID)
				if f.ID == id {
					got = f
					return true, nil
				}
			}
		}
		return false, fmt.Errorf("findings on the resource: %v", seen)
	})
	if len(got.Evidence) == 0 || got.Remediation == "" {
		t.Fatalf("%s: incomplete finding %+v", id, got)
	}
	for _, s := range snippets {
		if !strings.Contains(got.evidence(), s) {
			t.Errorf("%s: evidence lacks %q:\n%s", id, s, got.evidence())
		}
	}
	return got
}

func (e *env) create(t *testing.T, doc string) {
	t.Helper()
	u := &unstructured.Unstructured{}
	if err := yaml.Unmarshal([]byte(doc), &u.Object); err != nil {
		t.Fatalf("%v\n%s", err, doc)
	}
	if err := e.c.Create(context.Background(), u); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create %s %s: %v", u.GetKind(), u.GetName(), err)
	}
}

func (e *env) evalCleanup() {
	ctx := context.Background()
	pvc := &corev1.PersistentVolumeClaim{}
	if err := e.c.Get(ctx, client.ObjectKey{Namespace: evalNS, Name: "e11-leaving"}, pvc); err == nil && len(pvc.Finalizers) > 0 {
		pvc.Finalizers = nil
		_ = e.c.Update(ctx, pvc)
	}
	_ = e.c.Delete(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: evalNS}})
	for _, pv := range []string{"kaio-eval-e9", "kaio-eval-e10"} {
		_ = e.c.Delete(ctx, &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: pv}})
	}
}

// evalScenarios runs E1–E5 and E8–E11 on the platform installed from cfg.
func (e *env) evalScenarios(t *testing.T, cfg, kubeconfig string) {
	ctx := context.Background()
	t.Cleanup(e.evalCleanup)
	if err := e.c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: evalNS}}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	// Break everything first: the slow scenarios (KEDA, Prometheus,
	// Kyverno background reports) converge while the others are checked.
	e.create(t, `apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: e1-expiring, namespace: kaio-eval}
spec:
  secretName: e1-expiring-tls
  commonName: e1.example.com
  duration: 72h
  renewBefore: 1h
  issuerRef: {kind: ClusterIssuer, name: selfsigned}`)
	e.create(t, `apiVersion: apps/v1
kind: Deployment
metadata: {name: e3-app, namespace: kaio-eval}
spec:
  replicas: 0
  selector: {matchLabels: {app: e3-app}}
  template:
    metadata: {labels: {app: e3-app}}
    spec: {containers: [{name: app, image: `+pauseImage+`}]}`)
	e.create(t, `apiVersion: keda.sh/v1alpha1
kind: ScaledObject
metadata: {name: e3-bad-query, namespace: kaio-eval}
spec:
  scaleTargetRef: {name: e3-app}
  pollingInterval: 5
  minReplicaCount: 0
  triggers:
    - type: prometheus
      metadata:
        serverAddress: http://prometheus-operated.monitoring.svc:9090
        query: sum(rate(eval_requests_total[1m]
        threshold: "1"`)
	e.create(t, `apiVersion: v1
kind: Pod
metadata: {name: e4-exporter, namespace: kaio-eval, labels: {app: e4-exporter}}
spec: {containers: [{name: exporter, image: `+pauseImage+`, ports: [{name: metrics, containerPort: 9100}]}]}`)
	e.create(t, `apiVersion: v1
kind: Service
metadata: {name: e4-exporter, namespace: kaio-eval, labels: {app: e4-exporter}}
spec: {selector: {app: e4-exporter}, ports: [{name: metrics, port: 9100}]}`)
	e.create(t, `apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: e4-exporter, namespace: kaio-eval}
spec:
  selector: {matchLabels: {app: e4-exporter}}
  endpoints: [{port: metrics, interval: 10s}]`)
	e.create(t, `apiVersion: apps/v1
kind: Deployment
metadata: {name: e5-privileged, namespace: kaio-eval}
spec:
  replicas: 0
  selector: {matchLabels: {app: e5-privileged}}
  template:
    metadata: {labels: {app: e5-privileged}}
    spec: {containers: [{name: app, image: `+pauseImage+`, securityContext: {privileged: true}}]}`)

	t.Run("E1 certificate expiring in 3 days", func(t *testing.T) {
		poll(t, "Certificate e1-expiring Ready", e.ready("Certificate", evalNS, "e1-expiring"))
		f := e.expect(t, cfg, kubeconfig, 0, "cert-manager.certificate-expiring", "Certificate", evalNS, "e1-expiring")
		if f.Severity != "high" {
			t.Errorf("severity %s, want high", f.Severity)
		}
	})

	t.Run("E2 misconfigured ClusterIssuer", func(t *testing.T) {
		e.expect(t, cfg, kubeconfig, 0, "cert-manager.issuer-not-ready", "ClusterIssuer", "", "unreachable-acme", "acme.example.com")
	})

	t.Run("E8 PVC pending on a missing StorageClass", func(t *testing.T) {
		e.create(t, `apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: e8-pending, namespace: kaio-eval}
spec: {storageClassName: kaio-eval-missing, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Gi}}}`)
		e.expect(t, cfg, kubeconfig, 10*time.Minute, "storage.pvc-pending", "PersistentVolumeClaim", evalNS, "e8-pending", "StorageClass kaio-eval-missing does not exist")
	})

	t.Run("E9 volume in a zone without nodes", func(t *testing.T) {
		pv := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-eval-e9"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
				AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				StorageClassName:              "kaio-eval-static",
				PersistentVolumeSource:        corev1.PersistentVolumeSource{Local: &corev1.LocalVolumeSource{Path: "/tmp"}},
				ClaimRef:                      &corev1.ObjectReference{Namespace: evalNS, Name: "e9-data"},
				NodeAffinity: &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
					MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"zone-nowhere"}}},
				}}}},
			},
		}
		if err := e.c.Create(ctx, pv); err != nil && !apierrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
		e.create(t, `apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: e9-data, namespace: kaio-eval}
spec: {storageClassName: kaio-eval-static, volumeName: kaio-eval-e9, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Gi}}}`)
		e.create(t, `apiVersion: v1
kind: Pod
metadata: {name: e9-pod, namespace: kaio-eval}
spec:
  containers: [{name: app, image: `+pauseImage+`}]
  volumes: [{name: data, persistentVolumeClaim: {claimName: e9-data}}]`)
		poll(t, "PV kaio-eval-e9 Bound", e.pvPhase("kaio-eval-e9", corev1.VolumeBound))
		poll(t, "e9-pod unschedulable", func(ctx context.Context) (bool, error) {
			p := &corev1.Pod{}
			if err := e.c.Get(ctx, client.ObjectKey{Namespace: evalNS, Name: "e9-pod"}, p); err != nil {
				return false, err
			}
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
					t.Logf("e9-pod: PodScheduled=False %s: %s", c.Reason, c.Message)
					return true, nil
				}
			}
			return false, fmt.Errorf("phase %s, conditions %+v", p.Status.Phase, p.Status.Conditions)
		})
		e.expect(t, cfg, kubeconfig, 0, "storage.volume-node-affinity-conflict", "Pod", evalNS, "e9-pod", "zone-nowhere")
	})

	t.Run("E10 released PersistentVolume", func(t *testing.T) {
		dirOrCreate := corev1.HostPathDirectoryOrCreate
		pv := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "kaio-eval-e10"},
			Spec: corev1.PersistentVolumeSpec{
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
				AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				StorageClassName:              "kaio-eval-static",
				PersistentVolumeSource:        corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/tmp/kaio-eval-e10", Type: &dirOrCreate}},
				ClaimRef:                      &corev1.ObjectReference{Namespace: evalNS, Name: "e10-data"},
			},
		}
		if err := e.c.Create(ctx, pv); err != nil && !apierrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
		e.create(t, `apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: e10-data, namespace: kaio-eval}
spec: {storageClassName: kaio-eval-static, volumeName: kaio-eval-e10, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Gi}}}`)
		poll(t, "PV kaio-eval-e10 Bound", e.pvPhase("kaio-eval-e10", corev1.VolumeBound))
		if err := e.c.Delete(ctx, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: evalNS, Name: "e10-data"}}); err != nil {
			t.Fatal(err)
		}
		poll(t, "PV kaio-eval-e10 Released", e.pvPhase("kaio-eval-e10", corev1.VolumeReleased))
		e.expect(t, cfg, kubeconfig, 25*time.Hour, "storage.pv-released-orphan", "PersistentVolume", "", "kaio-eval-e10", "Retain")
	})

	t.Run("E11 PVC stuck terminating", func(t *testing.T) {
		e.create(t, `apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: e11-leaving, namespace: kaio-eval, finalizers: [example.com/hold]}
spec: {storageClassName: kaio-eval-missing, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Gi}}}`)
		if err := e.c.Delete(ctx, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: evalNS, Name: "e11-leaving"}}); err != nil {
			t.Fatal(err)
		}
		e.expect(t, cfg, kubeconfig, 15*time.Minute, "storage.pvc-stuck-terminating", "PersistentVolumeClaim", evalNS, "e11-leaving")
	})

	t.Run("E3 ScaledObject with invalid PromQL", func(t *testing.T) {
		e.expect(t, cfg, kubeconfig, 0, "keda.trigger-query-error", "ScaledObject", evalNS, "e3-bad-query", "sum(rate(eval_requests_total[1m]")
	})

	t.Run("E4 exporter down", func(t *testing.T) {
		e.expect(t, cfg, kubeconfig, 0, "monitoring.target-down", "ScrapeJob", evalNS, "e4-exporter")
	})

	t.Run("E5 Kyverno policy reports a privileged Deployment", func(t *testing.T) {
		e.expectEvidence(t, cfg, kubeconfig, "kyverno.policyreport-failures", "Deployment kaio-eval/e5-privileged", "Privileged mode is disallowed")
	})

	// Last: a later step's apply prunes this wiring object anyway.
	t.Run("drift: a wiring object deleted outside KAIO", func(t *testing.T) {
		sm := &unstructured.Unstructured{}
		sm.SetAPIVersion("monitoring.coreos.com/v1")
		sm.SetKind("ServiceMonitor")
		sm.SetNamespace("keda")
		sm.SetName("kaio-keda-operator")
		if err := e.c.Delete(ctx, sm); err != nil {
			t.Fatal(err)
		}
		e.expect(t, cfg, kubeconfig, 0, "platform.addon-drift", "ServiceMonitor", "keda", "kaio-keda-operator", "it was deleted")
	})
}

// expectEvidence waits until a finding of rule id has evidence containing
// every snippet, for rules whose resource is the policy, not the object.
func (e *env) expectEvidence(t *testing.T, cfg, kubeconfig, id string, snippets ...string) {
	t.Helper()
	poll(t, id+" naming "+snippets[0], func(context.Context) (bool, error) {
		for _, f := range e.doctorAt(t, cfg, kubeconfig, 0) {
			if f.ID != id || f.Remediation == "" {
				continue
			}
			all := true
			for _, s := range snippets {
				all = all && strings.Contains(f.evidence(), s)
			}
			if all && f.Resource != nil && f.Resource.Name != "" {
				return true, nil
			}
		}
		return false, fmt.Errorf("no %s naming %q", id, snippets)
	})
}

func (e *env) pvPhase(name string, phase corev1.PersistentVolumePhase) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		pv := &corev1.PersistentVolume{}
		if err := e.c.Get(ctx, client.ObjectKey{Name: name}, pv); err != nil {
			return false, err
		}
		return pv.Status.Phase == phase, fmt.Errorf("phase %s", pv.Status.Phase)
	}
}

// poll waits for cond like env.eventually, failing t (not the parent test).
func poll(t *testing.T, what string, cond func(context.Context) (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	var last error
	for time.Now().Before(deadline) {
		ok, err := cond(context.Background())
		if ok {
			return
		}
		last = err
		time.Sleep(3 * time.Second)
	}
	t.Fatalf("timed out waiting for %s (last error: %v)", what, last)
}

// kaioQuiet runs the binary like env.kaio but logs its output only when it
// fails: doctor is polled and its JSON is large.
func (e *env) kaioQuiet(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("KAIO_BIN"), args...)
	cmd.Dir = e.dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code = cmd.ProcessState.ExitCode()
	if err != nil && code < 0 {
		t.Fatalf("kaio %v: %v", args, err)
	}
	if code != 0 {
		t.Logf("kaio %s → exit %d\n%s%s", strings.Join(args, " "), code, out.String(), errOut.String())
	}
	return code, out.String(), errOut.String()
}
