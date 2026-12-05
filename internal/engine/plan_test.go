package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

func render(t *testing.T, yaml string) *Desired {
	t.Helper()
	r := config.Validate([]byte(yaml), config.Options{})
	if !r.OK() {
		t.Fatalf("invalid config: %v", r.Diagnostics)
	}
	_, reg := load(t, "spec-example.yaml")
	d, err := Render(context.Background(), reg, r.Platform, r.Effective, addon.ClusterFacts{})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

const head = "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata:\n  name: demo-cluster\nspec:\n  addons:\n"

func actions(p *Plan) string {
	var s []string
	for _, c := range p.Releases {
		s = append(s, string(c.Action)+":"+c.Release)
	}
	return strings.Join(s, " ") + " wiring:" + string(p.Wiring.Action)
}

func TestDiffLifecycle(t *testing.T) {
	t.Parallel()
	both := render(t, head+"    cert-manager:\n      enabled: true\n      issuers: [{name: selfsigned, selfSigned: {}}]\n    keda: {enabled: true}\n")
	p, err := Diff(both, nil, DiffServer)
	if err != nil {
		t.Fatal(err)
	}
	if got := actions(p); got != "install:kaio-cert-manager install:kaio-keda wiring:apply" {
		t.Fatalf("first plan: %s", got)
	}
	rec := NewRecord(both, p, "v0.1.0")

	// 001-AC2 / 200-AC6 (engine part): re-applying the same config is empty.
	p2, _ := Diff(both, rec, DiffServer)
	if !p2.Empty() || p2.BaseRecord != p.Hash {
		t.Fatalf("second plan not empty: %s", actions(p2))
	}

	changed := render(t, head+"    cert-manager:\n      enabled: true\n      issuers: [{name: selfsigned, selfSigned: {}}]\n    keda: {enabled: true, values: {replicaCount: 2}}\n")
	if got := actions(must(Diff(changed, rec, DiffServer))); got != "unchanged:kaio-cert-manager upgrade:kaio-keda wiring:unchanged" {
		t.Fatalf("values change: %s", got)
	}

	// Disabling keda uninstalls it; dropping the issuer prunes its wiring.
	only := render(t, head+"    cert-manager: {enabled: true}\n    keda: {enabled: false}\n")
	p3 := must(Diff(only, rec, DiffServer))
	if got := actions(p3); got != "unchanged:kaio-cert-manager uninstall:kaio-keda wiring:apply" {
		t.Fatalf("disable: %s", got)
	}
	if len(p3.Wiring.Prune) != 1 || p3.Wiring.Prune[0].Name != "selfsigned" {
		t.Fatalf("prune = %+v", p3.Wiring.Prune)
	}
}

func must(p *Plan, err error) *Plan {
	if err != nil {
		panic(err)
	}
	return p
}

func TestPlanHashAndOutput(t *testing.T) {
	t.Parallel()
	d := render(t, head+"    cert-manager: {enabled: true}\n")
	p := must(Diff(d, nil, DiffClient))
	if err := p.Verify(); err != nil {
		t.Fatal(err)
	}
	b, err := p.MarshalIndent()
	if err != nil {
		t.Fatal(err)
	}
	var back Plan
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Verify(); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	back.Releases[0].Action = Unchanged
	if err := back.Verify(); err == nil {
		t.Fatal("edited plan verified")
	}
	var out bytes.Buffer
	if err := p.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"diffMode: client", "install", "cert-manager/kaio-cert-manager", "Note:", "Plan hash: sha256:"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("text plan lacks %q:\n%s", s, out.String())
		}
	}
	if strings.Contains(string(b), "crds") {
		t.Error("plan contains values")
	}
}

func TestDiffUninstallOrder(t *testing.T) {
	t.Parallel()
	all := render(t, head+"    cert-manager: {enabled: true}\n    keda: {enabled: true}\n    kyverno: {enabled: true}\n")
	rec := NewRecord(all, must(Diff(all, nil, DiffServer)), "v0.1.0")
	none := render(t, head+"    cert-manager: {enabled: false}\n")
	got := actions(must(Diff(none, rec, DiffServer)))
	want := "uninstall:kaio-kyverno-policies uninstall:kaio-kyverno uninstall:kaio-keda uninstall:kaio-cert-manager wiring:unchanged"
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func kinds(d *Desired) string {
	var s []string
	for _, o := range d.Wiring {
		s = append(s, o.GetKind()+"/"+o.GetNamespace()+"/"+o.GetName())
	}
	return strings.Join(s, " ")
}

// 001-AC4 and 200-AC7: monitoring wiring follows the monitoring addon.
func TestMonitoringWiring(t *testing.T) {
	t.Parallel()
	const addons = "    cert-manager: {enabled: true}\n    keda: {enabled: true}\n    kyverno: {enabled: true}\n"
	without := render(t, head+addons+"    monitoring: {enabled: false}\n")
	if got := kinds(without); strings.Contains(got, "ServiceMonitor") || strings.Contains(got, "PrometheusRule") || strings.Contains(got, "kaio-prometheus") {
		t.Fatalf("wiring without monitoring: %s", got)
	}
	with := render(t, head+addons+"    monitoring: {enabled: true}\n")
	want := "ConfigMap/keda/kaio-prometheus PrometheusRule/cert-manager/kaio-cert-manager ServiceMonitor/cert-manager/kaio-cert-manager ServiceMonitor/keda/kaio-keda-operator ServiceMonitor/kyverno/kaio-kyverno"
	got := strings.Fields(kinds(with))
	sort.Strings(got)
	if strings.Join(got, " ") != want {
		t.Fatalf("wiring with monitoring:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	for _, o := range with.Wiring {
		if o.GetKind() == "ConfigMap" {
			if addr, _, _ := unstructured.NestedString(o.Object, "data", "serverAddress"); addr != "http://prometheus-operated.monitoring.svc:9090" {
				t.Fatalf("KEDA prometheus address = %q", addr)
			}
		}
	}

	// Enabling then disabling monitoring adds then prunes the wiring.
	rec := NewRecord(without, must(Diff(without, nil, DiffServer)), "v0.1.0")
	p := must(Diff(with, rec, DiffServer))
	if p.Wiring.Action != ApplyWiring || len(p.Wiring.Prune) != 0 {
		t.Fatalf("enable: %+v", p.Wiring)
	}
	rec = NewRecord(with, p, "v0.1.0")
	p = must(Diff(without, rec, DiffServer))
	if len(p.Wiring.Prune) != 5 {
		t.Fatalf("disable should prune 5 objects: %+v", p.Wiring.Prune)
	}
}
