package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRBACCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, spec string) string {
		p := filepath.Join(dir, name)
		body := "apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata:\n  name: demo-cluster\nspec:\n" + spec
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	external := write("external.yaml", "  metrics: {source: external, url: \"https://prometheus.example.com\"}\n")
	svc := write("svc.yaml", "  metrics: {source: external, serviceRef: {namespace: obs, name: prom, port: 8080}}\n")
	kaio := write("kaio.yaml", "  addons:\n    monitoring: {enabled: true, namespace: observability}\n")
	invalid := write("invalid.yaml", "  bogus: 1\n")
	gitops := write("gitops.yaml", "  delivery:\n    mode: gitops\n    argocd:\n      namespace: argocd\n      project: platform\n      destination: https://kubernetes.default.svc\n      repoURL: https://git.example.com/platform/cluster-config.git\n      path: platform/demo-cluster\n")

	tests := []struct {
		name     string
		args     []string
		code     int
		contains []string
		absent   []string
	}{
		{"default", []string{"rbac"}, ExitOK, []string{"kind: ClusterRole", "namespace: kaio-system", "prometheus-operated:9090", "namespace: monitoring"}, []string{"secrets", "argocd-cm"}},
		{"external url", []string{"rbac", "-f", external}, ExitOK, []string{"kaio-reader"}, []string{"services/proxy"}},
		{"service ref", []string{"rbac", "-f", svc}, ExitOK, []string{"prom:8080", "namespace: obs"}, nil},
		{"kaio namespace", []string{"rbac", "-f", kaio, "--namespace", "platform-system"}, ExitOK, []string{"namespace: observability", "namespace: platform-system"}, nil},
		{"gitops", []string{"rbac", "-f", gitops}, ExitOK, []string{"kaio-reader-argocd", "argocd-cm", "namespace: argocd"}, nil},
		{"invalid config", []string{"rbac", "-f", invalid}, ExitError, nil, []string{"kind: ClusterRole"}},
		{"applier not yet", []string{"rbac", "--role", "applier"}, ExitUsage, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, out, _ := run(tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d; stdout:\n%s", code, tc.code, out)
			}
			for _, s := range tc.contains {
				if !strings.Contains(out, s) {
					t.Errorf("output lacks %q", s)
				}
			}
			for _, s := range tc.absent {
				if strings.Contains(out, s) {
					t.Errorf("output contains %q", s)
				}
			}
		})
	}
}
