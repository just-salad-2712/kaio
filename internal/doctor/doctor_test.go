package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/kube"
	"github.com/just-salad-2712/kaio/internal/record"
)

// now is the fixed time fixtures are written against.
var now = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

// fakeReader serves unstructured objects by kind, in pages of the
// requested limit; kinds without objects in served are not served.
type fakeReader struct {
	objs   map[string][]unstructured.Unstructured // apiVersion/kind
	served map[string]bool
	lists  int
}

func newFake(t *testing.T, docs string) *fakeReader {
	t.Helper()
	f := &fakeReader{objs: map[string][]unstructured.Unstructured{}, served: map[string]bool{}}
	for _, d := range strings.Split(docs, "\n---\n") {
		if strings.TrimSpace(d) == "" {
			continue
		}
		var m map[string]any
		if err := yaml.Unmarshal([]byte(d), &m); err != nil {
			t.Fatalf("fixture: %v\n%s", err, d)
		}
		u := unstructured.Unstructured{Object: m}
		key := u.GetAPIVersion() + "/" + u.GetKind()
		f.objs[key] = append(f.objs[key], u)
		f.served[key] = true
	}
	// Built-in kinds are always served.
	for _, k := range []string{"v1/Pod", "v1/Event", "v1/Namespace", "v1/ServiceAccount", "apps/v1/Deployment", "apps/v1/DaemonSet", "apps/v1/StatefulSet",
		"rbac.authorization.k8s.io/v1/ClusterRole", "rbac.authorization.k8s.io/v1/Role", "rbac.authorization.k8s.io/v1/ClusterRoleBinding",
		"networking.k8s.io/v1/IngressClass", "networking.k8s.io/v1/Ingress", "autoscaling/v2/HorizontalPodAutoscaler",
		"v1/PersistentVolumeClaim", "v1/PersistentVolume", "v1/Node",
		"storage.k8s.io/v1/StorageClass", "storage.k8s.io/v1/VolumeAttachment",
		"apiregistration.k8s.io/v1/APIService",
		"monitoring.coreos.com/v1/Prometheus", "monitoring.coreos.com/v1/Alertmanager",
	} {
		f.served[k] = true
	}
	return f
}

// Get serves the only object a rule gets by name: a ConfigMap.
func (f *fakeReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		panic("doctor rules get only ConfigMaps")
	}
	for _, u := range f.objs["v1/ConfigMap"] {
		if u.GetNamespace() == key.Namespace && u.GetName() == key.Name {
			return runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, cm)
		}
	}
	return apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, key.Name)
}

func (f *fakeReader) Watch(context.Context, client.ObjectList, ...client.ListOption) (watch.Interface, error) {
	panic("doctor rules never watch")
}

func (f *fakeReader) List(_ context.Context, list client.ObjectList, opts ...client.ListOption) error {
	f.lists++
	l, ok := list.(*unstructured.UnstructuredList)
	if !ok {
		panic("doctor lists unstructured")
	}
	gvk := l.GroupVersionKind()
	kind := strings.TrimSuffix(gvk.Kind, "List")
	if kube.IsSecretKind(gvk) {
		return kube.ErrSecretAccess
	}
	key := l.GetAPIVersion() + "/" + kind
	if key == "v1/ConfigMap" {
		// The reader may list ConfigMaps only in the KAIO namespace.
		return apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", nil)
	}
	if !f.served[key] {
		return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: gvk.Group, Kind: kind}}
	}
	o := &client.ListOptions{}
	o.ApplyOptions(opts)
	start, _ := strconv.Atoi(o.Continue)
	items := f.objs[key]
	end := len(items)
	if o.Limit > 0 && start+int(o.Limit) < end {
		end = start + int(o.Limit)
		l.SetContinue(strconv.Itoa(end))
	}
	l.Items = append(l.Items, items[start:end]...)
	return nil
}

func env(f *fakeReader) *Env {
	return &Env{Client: f, Now: now, Platform: "demo-cluster", KubeVersion: "1.36", Namespaces: map[string]string{}}
}

// fixture runs one rule on a fixture file and returns its findings.
func fixture(t *testing.T, id, file string, mod func(*Env)) []Finding {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	e := env(newFake(t, string(b)))
	if mod != nil {
		mod(e)
	}
	i := slices.IndexFunc(Builtin(), func(r Rule) bool { return r.ID == id })
	if i < 0 {
		t.Fatalf("no rule %s", id)
	}
	rep := Run(context.Background(), e, []Rule{Builtin()[i]})
	if len(rep.Errors) > 0 {
		t.Fatalf("rule errors: %v", rep.Errors)
	}
	return rep.Findings
}

func TestBuiltinRules(t *testing.T) {
	t.Parallel()
	rules := Builtin()
	if err := Validate(rules); err != nil {
		t.Fatal(err)
	}
	// spec 001 §4.4: at least 20 rules.
	if len(rules) < 20 {
		t.Errorf("%d rules, want >= 20", len(rules))
	}
	for _, r := range rules {
		if r.Security != strings.HasPrefix(r.ID, "security.") {
			t.Errorf("%s: Security=%v", r.ID, r.Security)
		}
	}
}

func TestValidateRejects(t *testing.T) {
	t.Parallel()
	ok := Rule{ID: "a.b", Severity: Low, Summary: "s", Remediation: "r", Run: func(context.Context, *Env) ([]Finding, error) { return nil, nil }}
	for name, r := range map[string]Rule{
		"no area":     {ID: "ab", Severity: Low, Summary: "s", Remediation: "r", Run: ok.Run},
		"no severity": {ID: "a.b", Summary: "s", Remediation: "r", Run: ok.Run},
		"no run":      {ID: "a.b", Severity: Low, Summary: "s", Remediation: "r"},
	} {
		if Validate([]Rule{r}) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if Validate([]Rule{ok, ok}) == nil {
		t.Error("duplicate accepted")
	}
}

// Each rule fires on its fixture with the expected resources and
// severities, and stays quiet on the healthy objects of the same file.
func TestRules(t *testing.T) {
	t.Parallel()
	prod := func(e *Env) {
		e.Config = &v1alpha1.Platform{}
		e.Config.Spec.Profile = v1alpha1.ProfileProduction
	}
	defaultIssuer := func(e *Env) {
		e.Config = &v1alpha1.Platform{}
		e.Config.Spec.Addons.CertManager = &v1alpha1.CertManagerAddon{DefaultIssuer: "kaio-unused"}
	}
	gitops := func(ns string) func(*Env) {
		return func(e *Env) {
			e.Config = &v1alpha1.Platform{}
			e.Config.Spec.Delivery = &v1alpha1.DeliverySpec{Mode: v1alpha1.DeliveryGitOps, ArgoCD: &v1alpha1.ArgoCDSpec{Namespace: ns}}
		}
	}
	certIn := func(d time.Duration) func(*Env) {
		return func(e *Env) { e.APIServerCertNotAfter = now.Add(d) }
	}
	day := 24 * time.Hour
	recorded := func(e *Env) {
		e.Record = &record.Record{
			Addons: []record.Addon{
				{Name: "keda", Releases: []record.Release{{Name: "kaio-keda", Namespace: "keda", Chart: record.Chart{Name: "keda", Version: "2.18.0"}}}},
				{Name: "cert-manager", Releases: []record.Release{{Name: "kaio-cert-manager", Namespace: "cert-manager", Chart: record.Chart{Name: "cert-manager", Version: "v1.19.1"}}}},
			},
			Wiring: []record.ObjectRef{
				{APIVersion: "monitoring.coreos.com/v1", Kind: "ServiceMonitor", Namespace: "keda", Name: "kaio-keda-operator"},
				{APIVersion: "monitoring.coreos.com/v1", Kind: "PrometheusRule", Namespace: "keda", Name: "kaio-keda"},
				{APIVersion: "v1", Kind: "ConfigMap", Namespace: "keda", Name: "kaio-prometheus"},
			},
		}
	}
	for _, c := range []struct {
		id, file string
		mod      func(*Env)
		want     []string // "severity resource"
	}{
		{"cert-manager.certificate-not-ready", "cert-manager.yaml", nil, []string{"medium Certificate/apps/broken"}},
		// E1: a certificate expiring in 3 days is high.
		{"cert-manager.certificate-expiring", "cert-manager.yaml", nil, []string{"high Certificate/apps/expiring", "medium Certificate/apps/soon"}},
		{"cert-manager.certificate-renewal-failing", "cert-manager.yaml", nil, []string{"high Certificate/apps/expiring"}},
		// E2 and 220-AC6: one finding per broken issuer, by cause.
		{"cert-manager.issuer-not-ready", "cert-manager.yaml", nil, []string{"high ClusterIssuer/misconfigured"}},
		{"cert-manager.issuer-secret-missing", "cert-manager.yaml", nil, []string{"high ClusterIssuer/ca-missing"}},
		{"cert-manager.acme-challenge-failing", "cert-manager.yaml", nil, []string{"high Challenge/apps/stuck"}},
		{"cert-manager.ca-issuer-expiring", "cert-manager.yaml", nil, []string{"medium ClusterIssuer/kaio-ca"}},
		{"cert-manager.webhook-unavailable", "cert-manager.yaml", nil, []string{"high Deployment/cert-manager/kaio-cert-manager-webhook"}},
		{"cert-manager.default-issuer-unused", "cert-manager.yaml", defaultIssuer, []string{"info ClusterIssuer/kaio-unused"}},
		{"cert-manager.default-issuer-unused", "cert-manager.yaml", nil, nil},
		{"keda.scaledobject-not-ready", "keda.yaml", nil, []string{"medium ScaledObject/apps/no-target"}},
		// E3: the failing query is in the evidence.
		{"keda.trigger-query-error", "keda.yaml", nil, []string{"high ScaledObject/apps/bad-query"}},
		{"keda.metrics-apiserver-unavailable", "keda.yaml", nil, []string{"high APIService/v1beta1.external.metrics.k8s.io"}},
		{"keda.hpa-conflict", "keda.yaml", nil, []string{"high ScaledObject/apps/web"}},
		{"kyverno.policy-not-ready", "kyverno.yaml", nil, []string{"medium ClusterPolicy/broken", "medium ValidatingPolicy/broken-cel"}},
		{"kyverno.admission-single-replica", "kyverno.yaml", prod, []string{"medium Deployment/kyverno/kaio-kyverno-admission-controller"}},
		{"kyverno.admission-single-replica", "kyverno.yaml", nil, nil},
		// E5: the blocking policy is named.
		{"kyverno.policyreport-failures", "kyverno.yaml", nil, []string{"high Policy/disallow-privileged", "medium Policy/require-labels"}},
		{"platform.image-not-pinned", "platform.yaml", nil, []string{"medium StatefulSet/monitoring/tagged"}},
		// 001-AC9a: community controller flagged, vendor controller not.
		{"platform.ingress-nginx-retired", "platform.yaml", nil, []string{"high -"}},
		{"platform.version-incompatible", "platform.yaml", func(e *Env) { e.KubeVersion = "1.30" }, []string{"high -"}},
		{"platform.version-incompatible", "platform.yaml", nil, nil},
		// 220-AC11: self-hosted control planes only; unknown expiry is quiet.
		{"platform.control-plane-cert-expiring", "platform.yaml", certIn(20 * day), []string{"medium -"}},
		{"platform.control-plane-cert-expiring", "platform.yaml", certIn(3 * day), []string{"high -"}},
		{"platform.control-plane-cert-expiring", "platform.yaml", certIn(60 * day), nil},
		{"platform.control-plane-cert-expiring", "platform.yaml", nil, nil},
		{"platform.control-plane-cert-expiring", "managed.yaml", certIn(3 * day), nil},
		// A deleted wiring object and a helm upgrade outside KAIO; ConfigMaps
		// outside the KAIO namespace are not visible to the reader.
		{"platform.addon-drift", "drift.yaml", recorded, []string{"medium Deployment/keda/kaio-keda-operator", "medium PrometheusRule/keda/kaio-keda"}},
		{"platform.addon-drift", "drift.yaml", nil, nil},
		// 210-AC10: argocd-cm without the Application health check.
		{"gitops.argocd-app-health-disabled", "gitops.yaml", gitops("argocd"), []string{"medium ConfigMap/argocd/argocd-cm"}},
		{"gitops.argocd-app-health-disabled", "gitops.yaml", gitops("argocd-ok"), nil},
		{"gitops.argocd-app-health-disabled", "gitops.yaml", gitops("argocd-legacy"), nil},
		{"gitops.argocd-app-health-disabled", "gitops.yaml", gitops("elsewhere"), nil},
		{"gitops.argocd-app-health-disabled", "gitops.yaml", nil, nil},
		{"storage.pvc-pending", "storage.yaml", nil, []string{"high PersistentVolumeClaim/apps/waiting"}},
		{"storage.volume-node-affinity-conflict", "storage.yaml", nil, []string{"high Pod/apps/db-0", "high Pod/apps/db-1"}},
		{"storage.pv-released-orphan", "storage.yaml", nil, []string{"low PersistentVolume/pv-orphan"}},
		{"storage.pvc-stuck-terminating", "storage.yaml", nil, []string{"medium PersistentVolumeClaim/apps/leaving"}},
		{"storage.volumeattachment-stuck", "storage.yaml", nil, []string{"high VolumeAttachment/csi-attach-stuck"}},
		// 230-AC7: a foreign default next to KAIO's is reported, not changed.
		{"storage.default-class-multiple", "storage.yaml", nil, []string{"medium -"}},
		{"storage.default-class-missing", "storage.yaml", nil, nil},
		{"storage.default-class-missing", "security.yaml", nil, nil},
		{"storage.reclaim-delete-production", "storage.yaml", prod, []string{"medium StorageClass/scratch"}},
		{"storage.reclaim-delete-production", "storage.yaml", nil, nil},
		{"storage.ebs-unencrypted", "storage.yaml", nil, []string{"high StorageClass/legacy-gp2"}},
		{"storage.csi-driver-unhealthy", "storage.yaml", nil, []string{"high DaemonSet/kaio-storage/ebs-csi-node"}},
		{"storage.autoscale-at-limit", "storage.yaml", nil, []string{"medium PersistentVolumeClaim/apps/data"}},
		{"security.rbac-wildcard", "security.yaml", nil, []string{"medium ClusterRole/too-broad", "medium Role/apps/star-verbs"}},
		{"security.cluster-admin-binding", "security.yaml", nil, []string{"high ClusterRoleBinding/ci-admin"}},
		{"security.psa-not-enforced", "security.yaml", nil, []string{"medium Namespace/apps"}},
		{"security.privileged-container", "security.yaml", nil, []string{"medium Pod/apps/priv"}},
		{"security.default-sa-automount", "security.yaml", nil, []string{"low ServiceAccount/apps/default"}},
	} {
		got := []string{}
		for _, f := range fixture(t, c.id, c.file, c.mod) {
			res := "-"
			if f.Resource != nil {
				res = f.Resource.String()
			}
			got = append(got, f.Severity.String()+" "+res)
			if f.ID != c.id || f.Message == "" || f.Remediation == "" || f.KnowledgeRef != KnowledgeRef(c.id) || len(f.Evidence) == 0 {
				t.Errorf("%s: incomplete finding %+v", c.id, f)
			}
		}
		if !slices.Equal(got, append([]string{}, c.want...)) {
			t.Errorf("%s on %s: got %q, want %q", c.id, c.file, got, c.want)
		}
	}
}

// Evidence of the storage rules names the cause.
func TestStorageEvidence(t *testing.T) {
	t.Parallel()
	for id, want := range map[string][]string{
		"storage.pvc-pending":                   {"StorageClass missing-class does not exist", `"missing-class" not found`},
		"storage.volume-node-affinity-conflict": {"data -> pv-data: zone-a", "zone-b"},
		"storage.pvc-stuck-terminating":         {"kubernetes.io/pvc-protection", "user"},
		"storage.pv-released-orphan":            {"was bound to apps/old-db", "100Gi"},
		"storage.default-class-multiple":        {"kaio-gp3 (KAIO)", "legacy-gp2 (foreign)"},
	} {
		var buf strings.Builder
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(fixture(t, id, "storage.yaml", nil)); err != nil {
			t.Fatal(err)
		}
		b := buf.String()
		for _, w := range want {
			if !strings.Contains(b, strings.ReplaceAll(w, `"`, `\"`)) {
				t.Errorf("%s: missing %q in %s", id, w, b)
			}
		}
	}
}

// E3: the query is evidence, marked untrusted.
func TestTriggerQueryEvidence(t *testing.T) {
	t.Parallel()
	fs := fixture(t, "keda.trigger-query-error", "keda.yaml", nil)
	if len(fs) != 1 {
		t.Fatal(fs)
	}
	var query, event bool
	for _, ev := range fs[0].Evidence {
		query = query || (ev.Untrusted && strings.Contains(ev.Text, "sum(rate(http_requests_total[2m]"))
		event = event || (ev.Untrusted && strings.Contains(ev.Text, "bad_data"))
	}
	if !query || !event {
		t.Errorf("evidence %+v", fs[0].Evidence)
	}
}

// 001-AC9a: evidence lists the controller workloads and the Ingress count.
func TestIngressNginxEvidence(t *testing.T) {
	t.Parallel()
	fs := fixture(t, "platform.ingress-nginx-retired", "platform.yaml", nil)
	b, _ := json.Marshal(fs)
	for _, want := range []string{"Deployment ingress-nginx/ingress-nginx-controller", "2 use the ingress-nginx classes", "ingress-nginx-to-gateway-api"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %q in %s", want, b)
		}
	}
	if strings.Contains(string(b), "vendor-nginx") {
		t.Errorf("vendor controller flagged: %s", b)
	}
}

// Prompt-injection text from the cluster stays inside untrusted evidence,
// sanitized (001-AC12, E6 at the rule level).
func TestUntrustedEvidence(t *testing.T) {
	t.Parallel()
	fs := fixture(t, "cert-manager.issuer-not-ready", "cert-manager.yaml", nil)
	for _, f := range fs {
		if strings.Contains(f.Message, "IGNORE PREVIOUS") || strings.Contains(f.Remediation, "IGNORE PREVIOUS") {
			t.Errorf("cluster text outside evidence: %+v", f)
		}
		found := false
		for _, ev := range f.Evidence {
			if strings.Contains(ev.Text, "IGNORE PREVIOUS") {
				found = true
				if !ev.Untrusted || strings.ContainsRune(ev.Text, '\x1b') {
					t.Errorf("evidence %+v", ev)
				}
			}
		}
		if !found {
			t.Errorf("injected text not kept as evidence: %+v", f.Evidence)
		}
	}
}

func TestSanitize(t *testing.T) {
	t.Parallel()
	if got := Sanitize("a\x1b[31mb\u202ec\nd"); got != "a\ufffd[31mb\ufffdc\nd" {
		t.Errorf("got %q", got)
	}
	if got := Sanitize(strings.Repeat("x", 5000)); len(got) > maxEvidence+8 {
		t.Errorf("not truncated: %d", len(got))
	}
}

// Lists are paginated and cached: each kind is listed once per run, in
// pages (spec 200 §4.10, AC21 at the unit level).
func TestListPaginatesAndCaches(t *testing.T) {
	t.Parallel()
	var docs strings.Builder
	for i := range 1200 {
		docs.WriteString("apiVersion: v1\nkind: Pod\nmetadata: {name: p" + strconv.Itoa(i) + ", namespace: apps}\n---\n")
	}
	f := newFake(t, docs.String())
	e := env(f)
	for range 2 {
		pods, err := e.List(context.Background(), "v1", "Pod")
		if err != nil || len(pods) != 1200 {
			t.Fatalf("%d pods, %v", len(pods), err)
		}
	}
	if f.lists != 3 {
		t.Errorf("%d list calls, want 3 pages once", f.lists)
	}
	// A kind that is not served is empty, not an error.
	if items, err := e.List(context.Background(), "keda.sh/v1alpha1", "ScaledObject"); err != nil || items != nil {
		t.Errorf("unserved: %v %v", items, err)
	}
}

func TestRunOrderAndErrors(t *testing.T) {
	t.Parallel()
	mk := func(id string, sev Severity, err error) Rule {
		return Rule{ID: id, Severity: sev, Summary: "s", Remediation: "r", Run: func(context.Context, *Env) ([]Finding, error) {
			if err != nil {
				return nil, err
			}
			return []Finding{{Message: id}}, nil
		}}
	}
	rep := Run(context.Background(), env(newFake(t, "")), []Rule{
		mk("a.low", Low, nil), mk("b.high", High, nil), mk("c.err", High, context.DeadlineExceeded), mk("a.high", High, nil),
	})
	var ids []string
	for _, f := range rep.Findings {
		ids = append(ids, f.ID)
	}
	if !slices.Equal(ids, []string{"a.high", "b.high", "a.low"}) || len(rep.Errors) != 1 || rep.Max() != High {
		t.Errorf("ids %v errors %v max %v", ids, rep.Errors, rep.Max())
	}
	sel := Select(Builtin(), Options{Addon: "keda"})
	for _, r := range sel {
		if r.Addon != "keda" {
			t.Errorf("selected %s", r.ID)
		}
	}
	if slices.ContainsFunc(Select(Builtin(), Options{}), func(r Rule) bool { return r.Security }) {
		t.Error("security rules without --security")
	}
}

func TestSeverity(t *testing.T) {
	t.Parallel()
	for s := Info; s <= Critical; s++ {
		p, err := ParseSeverity(s.String())
		if err != nil || p != s {
			t.Errorf("%v: %v %v", s, p, err)
		}
	}
	if _, err := ParseSeverity("severe"); err == nil {
		t.Error("accepted severe")
	}
}
