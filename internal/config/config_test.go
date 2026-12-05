package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const header = "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata:\n  name: demo-cluster\n"

type want struct {
	code       Code
	path       string
	line, col  int // 0 = don't check
	msgContain string
}

func check(t *testing.T, got Diagnostics, wants []want) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("got %d diagnostics, want %d:\n%s", len(got), len(wants), dump(got))
	}
	for i, w := range wants {
		g := got[i]
		if g.Code != w.code || (w.path != "" && g.Path != w.path) {
			t.Errorf("diag[%d] = %s %s, want %s %s", i, g.Code, g.Path, w.code, w.path)
		}
		if w.line != 0 && (g.Line != w.line || g.Column != w.col) {
			t.Errorf("diag[%d] position = %d:%d, want %d:%d", i, g.Line, g.Column, w.line, w.col)
		}
		if w.msgContain != "" && !strings.Contains(g.Message+" "+g.Hint, w.msgContain) {
			t.Errorf("diag[%d] %q does not contain %q", i, g.Message+" "+g.Hint, w.msgContain)
		}
	}
}

func dump(ds Diagnostics) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString("  " + d.String() + "\n")
	}
	return b.String()
}

// AC1 (+ AC9 amended, spec 500 server block).
func TestValidFiles(t *testing.T) {
	t.Parallel()
	for _, f := range []string{"spec-example.yaml", "gitops-server.yaml"} {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			r := LoadFile(filepath.Join("testdata", f), Options{})
			if !r.OK() {
				t.Fatalf("expected valid, got:\n%s", dump(r.Diagnostics))
			}
		})
	}
}

func TestSpecExampleDecodes(t *testing.T) {
	t.Parallel()
	r := LoadFile(filepath.Join("testdata", "spec-example.yaml"), Options{})
	p := r.Platform
	if p == nil || p.Metadata.Name != "demo-cluster" || p.Spec.Profile != "production" {
		t.Fatalf("unexpected platform: %+v", p)
	}
	a := p.Spec.Addons
	if !a.CertManager.IsEnabled() || a.Monitoring.Retention != "15d" || a.Monitoring.Storage.Size != "50Gi" ||
		a.Kyverno.PodSecurity.Mode != "Audit" || p.Spec.Registry.PullSecretRef.Name != "registry-pull" ||
		len(p.Spec.Knowledge.Dirs) != 1 || p.Spec.Cluster.KubernetesVersion != "1.36" {
		t.Errorf("fields not decoded: %+v", p.Spec)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		yaml  string
		wants []want
	}{
		{
			// AC2
			name:  "unknown addon field with position",
			yaml:  header + "spec:\n  addons:\n    keda:\n      enabled: true\n      replicaz: 2\n",
			wants: []want{{code: EUnknownField, path: "spec.addons.keda.replicaz", line: 9, col: 7}},
		},
		{
			// AC3
			name: "three independent errors in one run",
			yaml: header + "spec:\n  profile: prod\n  addons:\n    istio: {}\n    keda:\n      enabled: yes-please\n",
			wants: []want{
				{code: ESchemaEnum, path: "spec.profile", line: 6, col: 12},
				{code: EUnknownAddon, path: "spec.addons.istio", line: 8, col: 5},
				{code: ESchemaType, path: "spec.addons.keda.enabled", line: 10, col: 16},
			},
		},
		{
			// AC7: explicit namespace collides with another addon's default.
			name:  "namespace conflict",
			yaml:  header + "spec:\n  addons:\n    cert-manager: {enabled: true}\n    keda:\n      enabled: true\n      namespace: cert-manager\n",
			wants: []want{{code: ENamespaceConflict, path: "spec.addons.keda.namespace", msgContain: "cert-manager"}},
		},
		{
			name:  "namespace conflict between explicit namespaces",
			yaml:  header + "spec:\n  addons:\n    keda: {namespace: shared}\n    kyverno: {namespace: shared}\n",
			wants: []want{{code: ENamespaceConflict, path: "spec.addons.kyverno.namespace"}},
		},
		{
			// AC9 amended: gitops is valid, unknown mode is an enum error.
			name:  "gitops mode is valid",
			yaml:  header + "spec:\n  delivery:\n    mode: gitops\n    argocd: {repoURL: https://git.example.com/r.git, path: p}\n",
			wants: nil,
		},
		{
			name:  "unknown delivery mode",
			yaml:  header + "spec:\n  delivery:\n    mode: flux\n",
			wants: []want{{code: ESchemaEnum, path: "spec.delivery.mode"}},
		},
		{
			name:  "argocd requires repoURL and path",
			yaml:  header + "spec:\n  delivery:\n    mode: gitops\n    argocd: {namespace: argocd}\n",
			wants: []want{{code: ESchemaRequired, path: "spec.delivery.argocd.path"}, {code: ESchemaRequired, path: "spec.delivery.argocd.repoURL"}},
		},
		{
			name:  "missing required top-level fields",
			yaml:  "kind: Platform\nspec: {}\n",
			wants: []want{{code: ESchemaRequired, path: "apiVersion"}, {code: ESchemaRequired, path: "metadata"}},
		},
		{
			name:  "wrong apiVersion and kind",
			yaml:  "apiVersion: kaio.io/v1\nkind: Cluster\nmetadata: {name: x}\nspec: {}\n",
			wants: []want{{code: ESchemaEnum, path: "apiVersion"}, {code: ESchemaEnum, path: "kind"}},
		},
		{
			name:  "metadata.name must be DNS-1123",
			yaml:  "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: Demo_Cluster}\nspec: {}\n",
			wants: []want{{code: ESchemaType, path: "metadata.name", msgContain: "DNS-1123"}},
		},
		{
			name:  "unquoted kubernetesVersion is a number",
			yaml:  header + "spec:\n  cluster: {kubernetesVersion: 1.34}\n",
			wants: []want{{code: ESchemaType, path: "spec.cluster.kubernetesVersion", msgContain: "quote"}},
		},
		{
			name:  "typo suggestion",
			yaml:  header + "spec:\n  adons: {}\n",
			wants: []want{{code: EUnknownField, path: "spec.adons", msgContain: `did you mean "addons"`}},
		},
		{
			name:  "duplicate key",
			yaml:  header + "spec:\n  profile: dev\n  profile: production\n",
			wants: []want{{code: EYAML, path: "spec.profile", line: 7, col: 3, msgContain: "duplicate"}},
		},
		{
			name:  "anchors are rejected",
			yaml:  header + "spec:\n  addons:\n    keda: &k {enabled: true}\n    kyverno: *k\n",
			wants: []want{{code: EYAML, path: "spec.addons.keda"}, {code: EYAML, path: "spec.addons.kyverno"}},
		},
		{
			name:  "values must be a mapping and keys unique",
			yaml:  header + "spec:\n  addons:\n    keda:\n      values: {a: 1, a: 2}\n",
			wants: []want{{code: EYAML, path: "spec.addons.keda.values.a"}},
		},
		{
			name:  "duration and quantity formats",
			yaml:  header + "spec:\n  addons:\n    monitoring:\n      retention: 2weeks\n      storage: {size: lots}\n",
			wants: []want{{code: ESchemaType, path: "spec.addons.monitoring.retention"}, {code: ESchemaType, path: "spec.addons.monitoring.storage.size"}},
		},
		{
			name:  "mirror formats",
			yaml:  header + "spec:\n  registry: {imageMirror: 'https://registry.example.com/kaio', chartMirror: 'https://registry.example.com/charts'}\n",
			wants: []want{{code: ESchemaType, path: "spec.registry.imageMirror"}, {code: ESchemaType, path: "spec.registry.chartMirror"}},
		},
		{
			name:  "audit file sink requires path",
			yaml:  header + "spec:\n  audit: {sink: file}\n",
			wants: []want{{code: ESchemaRequired, path: "spec.audit"}},
		},
		{
			name:  "server replicas minimum and oidc required",
			yaml:  header + "spec:\n  server:\n    replicas: 0\n    auth: {mode: oidc}\n",
			wants: []want{{code: ESchemaType, path: "spec.server.replicas"}, {code: ESchemaRequired, path: "spec.server.auth"}},
		},
		{
			name:  "urls must be https without credentials",
			yaml:  header + "spec:\n  server:\n    auth:\n      mode: oidc\n      oidc: {issuerURL: \"http://user:pw@idp.example.com\", clientID: kaio}\n",
			wants: []want{{code: ESchemaType, path: "spec.server.auth.oidc.issuerURL"}, {code: ESecretInConfig, path: "spec.server.auth.oidc.issuerURL"}},
		},
		{
			name:  "multiple documents",
			yaml:  header + "spec: {}\n---\n" + header + "spec: {}\n",
			wants: []want{{code: EYAML, msgContain: "multiple"}},
		},
		{
			name:  "empty file",
			yaml:  "# nothing\n",
			wants: []want{{code: EYAML, msgContain: "empty"}},
		},
		{
			name:  "syntax error",
			yaml:  header + "spec:\n  addons: [\n",
			wants: []want{{code: EYAML, msgContain: "invalid YAML"}},
		},
		{
			name:  "root must be a mapping",
			yaml:  "- a\n- b\n",
			wants: []want{{code: ESchemaType, msgContain: "mapping"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(tc.yaml), Options{}).Diagnostics, tc.wants)
		})
	}
}

func TestLoadFileErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, []byte(strings.Repeat("#", MaxFileSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, path string
		code       Code
	}{
		{"missing", filepath.Join(dir, "nope.yaml"), EFileNotFound},
		{"directory", dir, EFileNotFound},
		{"too large", big, EFileNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := LoadFile(tc.path, Options{})
			if len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != tc.code || r.Diagnostics[0].File != tc.path {
				t.Fatalf("got %v", r.Diagnostics)
			}
		})
	}
}

func TestDiagnosticsNeverEchoValues(t *testing.T) {
	t.Parallel()
	const canary = "CANARY-VALUE-DO-NOT-ECHO"
	yaml := header + "spec:\n  profile: " + canary + "\n  cluster: {kubernetesVersion: " + canary + "}\n  delivery: {mode: " + canary + "}\n"
	r := Validate([]byte(yaml), Options{})
	if r.OK() {
		t.Fatal("expected errors")
	}
	if s := dump(r.Diagnostics); strings.Contains(s, canary) {
		t.Fatalf("diagnostics echo the value:\n%s", s)
	}
}
