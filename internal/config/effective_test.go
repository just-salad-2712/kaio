package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/compat"
)

// AC6.
func TestValuesConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "kyverno.yaml"), "replicaCount: 1\npolicies:\n  validationFailureAction: Audit\n")
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{
			name: "values set the key controlled by podSecurity.mode (AC6)",
			spec: "  addons:\n    kyverno:\n      enabled: true\n      podSecurity: {mode: Enforce}\n      values:\n        policies:\n          validationFailureAction: Audit\n",
			wants: []want{{code: EValuesConflict, path: "spec.addons.kyverno.values.policies.validationFailureAction", line: 12, col: 36,
				msgContain: "spec.addons.kyverno.podSecurity.mode"}},
		},
		{
			name:  "defaulted typed field still owns its key",
			spec:  "  addons:\n    kyverno:\n      values: {policies: {podSecurityStandard: restricted}}\n",
			wants: []want{{code: EValuesConflict, path: "spec.addons.kyverno.values.policies.podSecurityStandard", msgContain: "podSecurity.level"}},
		},
		{
			name:  "level none releases the keys",
			spec:  "  addons:\n    kyverno:\n      podSecurity: {level: none}\n      values: {policies: {podSecurityStandard: restricted}}\n",
			wants: nil,
		},
		{
			name:  "conflict inside a values file",
			spec:  "  addons:\n    kyverno:\n      valuesFiles: [kyverno.yaml]\n",
			wants: []want{{code: EValuesConflict, path: "policies.validationFailureAction", line: 3, col: 3}},
		},
		{
			name:  "monitoring typed fields",
			spec:  "  addons:\n    monitoring:\n      retention: 15d\n      values: {prometheus: {prometheusSpec: {retention: 30d, replicas: 2}}}\n",
			wants: []want{{code: EValuesConflict, path: "spec.addons.monitoring.values.prometheus.prometheusSpec.retention", msgContain: "retention"}},
		},
		{
			name:  "unset typed field does not own its key",
			spec:  "  addons:\n    monitoring:\n      values: {prometheus: {prometheusSpec: {retention: 30d}}}\n",
			wants: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := Validate([]byte(header+"spec:\n"+tc.spec), Options{BaseDir: dir})
			check(t, r.Diagnostics, tc.wants)
			if len(tc.wants) > 0 && !strings.Contains(r.Diagnostics[0].Message, "controlled by") {
				t.Errorf("message should name both paths: %s", r.Diagnostics[0].Message)
			}
		})
	}
}

// AC8.
func TestCompatChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"default versions", "  addons:\n    keda: {enabled: true}\n", nil},
		{"pinned supported version", "  addons:\n    keda: {enabled: true, version: 2.21.1}\n", nil},
		{"unknown version", "  addons:\n    keda: {enabled: true, version: 0.0.1}\n", []want{{code: EVersionUnsupported, path: "spec.addons.keda.version", msgContain: "2.21.1"}}},
		{"supported kubernetes", "  cluster: {kubernetesVersion: \"1.37\"}\n  addons:\n    keda: {enabled: true}\n", nil},
		{"too old kubernetes", "  cluster: {kubernetesVersion: \"1.30\"}\n", []want{{code: EK8sIncompatible, path: "spec.cluster.kubernetesVersion", msgContain: "1.35"}}},
		{"too new kubernetes", "  cluster: {kubernetesVersion: \"1.99\"}\n", []want{{code: EK8sIncompatible}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}

func TestCompatPerVersionRange(t *testing.T) {
	t.Parallel()
	m, err := compat.Parse([]byte(`schemaVersion: 1
kubernetes: {min: "1.35", max: "1.37"}
addons:
  keda:
    default: "2"
    versions:
      - version: "2"
        kubernetes: {min: "1.36", max: "1.37"}
        license: Apache-2.0
        upstream: https://example.com/keda
        charts: [{name: keda, repo: https://charts.example.com, version: "2", digest: "sha256:` + strings.Repeat("0", 64) + `"}]
        images: [{ref: registry.example.com/keda/keda:2, digest: "sha256:` + strings.Repeat("1", 64) + `"}]
`))
	if err != nil {
		t.Fatal(err)
	}
	doc, ds := decode([]byte(header + "spec:\n  cluster: {kubernetesVersion: \"1.35\"}\n  addons:\n    keda: {enabled: true}\n"))
	if len(ds) > 0 {
		t.Fatal(dump(ds))
	}
	check(t, compatChecks(doc, builtinAddons, m, ""), []want{{code: EK8sIncompatible, path: "spec.addons.keda", msgContain: "keda 2"}})

	// The live cluster version wins over spec.cluster.kubernetesVersion.
	doc, _ = decode([]byte(header + "spec:\n  cluster: {kubernetesVersion: \"1.20\"}\n  addons:\n    keda: {enabled: true}\n"))
	check(t, compatChecks(doc, builtinAddons, m, "1.35"), []want{{code: EK8sIncompatible, path: "spec.addons.keda", msgContain: "Kubernetes 1.35"}})
	check(t, compatChecks(doc, builtinAddons, m, "1.19"), []want{{code: EK8sIncompatible, path: "spec.cluster.kubernetesVersion", msgContain: "cluster's Kubernetes version (1.19)"}})
}

// testDefs exercises every layer with a fake addon.
var testDefs = []addonDef{{
	name: "keda", defaultNamespace: "keda",
	common: builtinAddons[1].common,
	profile: func(p v1alpha1.Profile) map[string]any {
		if p == v1alpha1.ProfileProduction {
			return map[string]any{"layer": "profile", "replicas": 2, "profileOnly": true, "nested": map[string]any{"a": "profile", "b": "profile"}}
		}
		return map[string]any{"layer": "profile", "replicas": 1}
	},
	wiring: func(enabled map[string]bool) []controlled {
		if !enabled["monitoring"] {
			return nil
		}
		return []controlled{{source: "wiring:monitoring", key: "layer", value: "wiring"}, {source: "wiring:monitoring", key: "wiringOnly", value: true}}
	},
	typed: func(p *v1alpha1.Platform) []controlled {
		if p.Spec.Addons.KEDA.Version == "" {
			return nil
		}
		return []controlled{{source: "typed", key: "layer", value: "typed"}}
	},
}, {
	name: "monitoring", defaultNamespace: "monitoring", common: builtinAddons[3].common,
}}

// AC10: one table row per precedence layer (later wins).
func TestEffectiveLayers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.yaml"), "layer: file-a\nnested: {a: file-a}\nlist: [1, 2]\n")
	writeFile(t, filepath.Join(dir, "b.yaml"), "layer: file-b\nlist: [3]\n")
	m := compat.Default()

	tests := []struct {
		name  string
		spec  string
		check map[string]any // dotted key -> expected value (nil = absent)
	}{
		{"1 compat defaults", "  addons:\n    keda: {}\n", map[string]any{"layer": "profile", "replicas": 1}},
		{"2 profile", "  profile: production\n  addons:\n    keda: {}\n", map[string]any{"replicas": 2, "profileOnly": true}},
		{"3 wiring over profile", "  addons:\n    keda: {}\n    monitoring: {enabled: true}\n", map[string]any{"layer": "wiring", "wiringOnly": true}},
		{"3 wiring absent when producer disabled", "  addons:\n    keda: {}\n    monitoring: {enabled: false}\n", map[string]any{"layer": "profile", "wiringOnly": nil}},
		{"4 typed over wiring", "  addons:\n    keda: {version: 2.21.1}\n    monitoring: {enabled: true}\n", map[string]any{"layer": "typed", "wiringOnly": true}},
		{"5 valuesFiles over typed, in order", "  addons:\n    keda: {version: 2.21.1, valuesFiles: [a.yaml, b.yaml]}\n", map[string]any{"layer": "file-b", "list": []any{3}}},
		{"5 deep merge keeps sibling keys", "  profile: production\n  addons:\n    keda: {valuesFiles: [a.yaml]}\n", map[string]any{"nested.a": "file-a", "nested.b": "profile"}},
		{"6 values over valuesFiles", "  addons:\n    keda: {valuesFiles: [a.yaml], values: {layer: values, nested: {b: values}}}\n", map[string]any{"layer": "values", "nested.a": "file-a", "nested.b": "values"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc, ds := decode([]byte(header + "spec:\n" + tc.spec))
			ds = append(ds, checkPaths(doc, Options{BaseDir: dir})...)
			if len(ds) > 0 {
				t.Fatal(dump(ds))
			}
			e := computeEffective(doc, testDefs, m)
			k := e.Spec.Addons["keda"]
			if k.Version != "2.21.1" || len(k.Charts) != 1 || k.Charts[0].Digest == "" || k.Namespace != "keda" {
				t.Errorf("compat layer not applied: %+v", k)
			}
			for key, want := range tc.check {
				got, ok := lookup(k.Values, key)
				if want == nil {
					if ok {
						t.Errorf("%s = %v, want absent", key, got)
					}
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", key, got, want)
				}
			}
		})
	}
}

func lookup(m map[string]any, key string) (any, bool) {
	var cur any = m
	for _, p := range strings.Split(key, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[p]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func TestEffectiveDefaults(t *testing.T) {
	t.Parallel()
	r := Validate([]byte(header+"spec:\n  delivery: {mode: gitops, argocd: {repoURL: https://git.example.com/r.git, path: p}}\n  server: {enabled: true, image: "+testImage+", tls: {secretName: kaio-server-tls}, auth: {allowedGroups: [platform-team]}}\n  addons:\n    kyverno: {enabled: true}\n"), Options{})
	if !r.OK() {
		t.Fatal(dump(r.Diagnostics))
	}
	s := r.Effective.Spec
	if s.Profile != "dev" || s.Audit.Sink != "stdout" || s.Delivery.ArgoCD.Namespace != "argocd" ||
		s.Delivery.ArgoCD.Project != "default" || s.Delivery.ArgoCD.Destination != "https://kubernetes.default.svc" ||
		*s.Server.Replicas != 2 || s.Server.ScanInterval != "10m" || s.Server.Auth.Mode != "kubernetes" {
		t.Errorf("defaults not applied: %+v", s)
	}
	k := s.Addons["kyverno"]
	if v, _ := lookup(k.Values, "policies.podSecurityStandard"); v != "baseline" {
		t.Errorf("podSecurityStandard = %v", v)
	}
	if v, _ := lookup(k.Values, "policies.validationFailureAction"); v != "Audit" {
		t.Errorf("validationFailureAction = %v", v)
	}
	if len(k.Charts) != 2 {
		t.Errorf("kyverno should pin 2 charts, got %d", len(k.Charts))
	}
}

// AC10: byte-identical output across runs, matching a golden file.
func TestEffectiveGolden(t *testing.T) {
	t.Parallel()
	src := filepath.Join("testdata", "spec-example.yaml")
	var first []byte
	for i := range 20 {
		r := LoadFile(src, Options{})
		if !r.OK() {
			t.Fatal(dump(r.Diagnostics))
		}
		out, err := r.Effective.MarshalYAML()
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = out
		} else if !bytes.Equal(first, out) {
			t.Fatalf("run %d differs", i)
		}
	}
	golden := filepath.Join("testdata", "spec-example.effective.yaml")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, first, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, first) {
		t.Errorf("effective output differs from %s (UPDATE_GOLDEN=1 to refresh):\n%s", golden, first)
	}
}
