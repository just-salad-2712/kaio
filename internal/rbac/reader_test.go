package rbac

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	rbacv1 "k8s.io/api/rbac/v1"
)

var testMetrics = &MetricsService{Namespace: "monitoring", Name: "prometheus-operated", Port: 9090}

// 200-AC17: the reader role equals the §4.8 inventory (golden file).
func TestReaderGolden(t *testing.T) {
	t.Parallel()
	got, err := YAML(Reader(ReaderOptions{Metrics: testMetrics}))
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "reader.yaml")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("reader RBAC differs from %s (UPDATE_GOLDEN=1 to refresh):\n%s", golden, got)
	}
}

// 200-AC14/AC17: no secrets, no sensitive subresources, no cluster-wide
// configmaps, no write verbs, services/proxy only for one named Service.
func TestReaderIsLeastPrivilege(t *testing.T) {
	t.Parallel()
	forbidden := []string{"secrets", "pods/log", "pods/exec", "pods/attach", "pods/portforward", "nodes/proxy", "*"}
	for _, opts := range []ReaderOptions{{Metrics: testMetrics}, {}, {SystemNamespace: "platform-system", Metrics: testMetrics, ArgoCDNamespace: "argocd"}} {
		var proxyRules int
		for _, o := range Reader(opts) {
			var rules []rbacv1.PolicyRule
			clusterWide := false
			switch r := o.(type) {
			case *rbacv1.ClusterRole:
				rules, clusterWide = r.Rules, true
				if r.AggregationRule != nil {
					t.Error("ClusterRole must not aggregate")
				}
			case *rbacv1.Role:
				rules = r.Rules
				if r.Namespace == "" {
					t.Errorf("Role %s has no namespace", r.Name)
				}
			default:
				t.Fatalf("unexpected object %T", o)
			}
			for _, rule := range rules {
				if len(rule.NonResourceURLs) > 0 || slices.Contains(rule.APIGroups, "*") {
					t.Errorf("rule %+v uses non-resource URLs or a wildcard group", rule)
				}
				for _, res := range rule.Resources {
					if slices.Contains(forbidden, res) {
						t.Errorf("rule grants forbidden resource %q", res)
					}
					if res == "configmaps" && clusterWide {
						t.Error("configmaps granted cluster-wide")
					}
					if res == "services/proxy" {
						proxyRules++
						if clusterWide || len(rule.ResourceNames) != 1 {
							t.Errorf("services/proxy must be namespaced with one resourceName: %+v", rule)
						}
					}
				}
				for _, v := range rule.Verbs {
					sar := slices.Equal(rule.APIGroups, []string{"authorization.k8s.io"}) &&
						slices.Equal(rule.Resources, []string{"selfsubjectaccessreviews"}) && v == "create"
					if !slices.Contains([]string{"get", "list", "watch"}, v) && !sar {
						t.Errorf("rule %v grants write verb %q", rule.Resources, v)
					}
				}
			}
		}
		if want := map[bool]int{true: 1, false: 0}[opts.Metrics != nil]; proxyRules != want {
			t.Errorf("services/proxy rules = %d, want %d", proxyRules, want)
		}
	}
}

func TestReaderMetricsProxyName(t *testing.T) {
	t.Parallel()
	objs := Reader(ReaderOptions{SystemNamespace: "platform-system", Metrics: &MetricsService{Namespace: "obs", Name: "prom", Port: 8080}})
	if len(objs) != 3 {
		t.Fatalf("got %d objects", len(objs))
	}
	cm := objs[1].(*rbacv1.Role)
	m := objs[2].(*rbacv1.Role)
	if cm.Namespace != "platform-system" || m.Namespace != "obs" || m.Name != ReaderMetricsName ||
		!slices.Equal(m.Rules[0].ResourceNames, []string{"prom:8080"}) {
		t.Fatalf("unexpected roles: %+v %+v", cm.ObjectMeta, m)
	}
}

// spec 210 AC10: in gitops mode the reader may get argocd-cm, by name only.
func TestReaderArgoCD(t *testing.T) {
	t.Parallel()
	objs := Reader(ReaderOptions{ArgoCDNamespace: "argocd"})
	a, ok := objs[len(objs)-1].(*rbacv1.Role)
	if !ok || a.Name != ReaderArgoCDName || a.Namespace != "argocd" || len(a.Rules) != 1 ||
		!slices.Equal(a.Rules[0].ResourceNames, []string{"argocd-cm"}) || !slices.Equal(a.Rules[0].Verbs, []string{"get"}) {
		t.Fatalf("unexpected role: %+v", objs[len(objs)-1])
	}
	for _, o := range Reader(ReaderOptions{}) {
		if r, ok := o.(*rbacv1.Role); ok && r.Name == ReaderArgoCDName {
			t.Error("argocd role without gitops mode")
		}
	}
}
