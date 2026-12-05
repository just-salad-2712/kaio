// Package rbac generates KAIO's least-privilege RBAC (spec 200 §4.8, §5).
package rbac

import (
	"bytes"
	"fmt"
	"strconv"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

// Names and defaults.
const (
	ReaderName        = "kaio-reader"
	ReaderMetricsName = "kaio-reader-metrics"
	ReaderArgoCDName  = "kaio-reader-argocd"
	// ArgoCDConfigMap is the one Argo CD ConfigMap the reader may get
	// (doctor gitops.argocd-app-health-disabled, spec 210 AC10).
	ArgoCDConfigMap        = "argocd-cm"
	DefaultSystemNamespace = "kaio-system"
)

// MetricsService is the one Prometheus Service the reader may reach through
// the API server service proxy (spec 200 §4.9).
type MetricsService struct {
	Namespace string
	Name      string
	Port      int
}

// The Prometheus Service of the monitoring addon.
const (
	monitoringPrometheusService = "prometheus-operated"
	monitoringPrometheusPort    = 9090
	defaultMonitoringNamespace  = "monitoring"
)

// MetricsFor returns the Prometheus Service KAIO reaches through the API
// server proxy for p, or nil when metrics come from an external URL.
func MetricsFor(p *v1alpha1.Platform) *MetricsService {
	m := p.Spec.Metrics
	if m != nil && m.Source == v1alpha1.MetricsExternal {
		if s := m.ServiceRef; s != nil {
			return &MetricsService{Namespace: s.Namespace, Name: s.Name, Port: s.Port}
		}
		return nil
	}
	ns := defaultMonitoringNamespace
	if mon := p.Spec.Addons.Monitoring; mon != nil && mon.Namespace != "" {
		ns = mon.Namespace
	}
	return &MetricsService{Namespace: ns, Name: monitoringPrometheusService, Port: monitoringPrometheusPort}
}

// ProxyName is the services/proxy resource name of s, as it appears in the
// proxy path /api/v1/namespaces/<ns>/services/<name>:<port>/proxy.
func (s MetricsService) ProxyName() string { return s.Name + ":" + strconv.Itoa(s.Port) }

// ReaderOptions parameterize the reader roles.
type ReaderOptions struct {
	// SystemNamespace holds the installation record (default kaio-system).
	SystemNamespace string
	// Metrics is the Prometheus Service for CLI metrics access; nil when
	// metrics come from an external URL (no service proxy access).
	Metrics *MetricsService
	// ArgoCDNamespace, in gitops delivery mode, is where Argo CD runs: the
	// reader may get its argocd-cm ConfigMap (by name only).
	ArgoCDNamespace string
}

var readVerbs = []string{"get", "list", "watch"}

// clusterRules is the §4.8 inventory, in table order.
func clusterRules() []rbacv1.PolicyRule {
	r := func(group string, resources ...string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: []string{group}, Resources: resources, Verbs: readVerbs}
	}
	return []rbacv1.PolicyRule{
		r("", "pods", "services", "endpoints", "nodes", "namespaces", "persistentvolumes",
			"persistentvolumeclaims", "events", "serviceaccounts", "resourcequotas"),
		r("apps", "deployments", "daemonsets", "statefulsets", "replicasets"),
		r("events.k8s.io", "events"),
		r("autoscaling", "horizontalpodautoscalers"),
		r("networking.k8s.io", "ingresses", "ingressclasses"),
		r("apiregistration.k8s.io", "apiservices"),
		r("rbac.authorization.k8s.io", "roles", "rolebindings", "clusterroles", "clusterrolebindings"),
		r("storage.k8s.io", "storageclasses", "volumeattachments", "csidrivers", "csinodes"),
		r("apiextensions.k8s.io", "customresourcedefinitions"),
		r("admissionregistration.k8s.io", "validatingwebhookconfigurations", "mutatingwebhookconfigurations"),
		// Addon CRD groups: resources are listed, never "*".
		r("cert-manager.io", "certificates", "certificaterequests", "issuers", "clusterissuers"),
		r("acme.cert-manager.io", "orders", "challenges"),
		r("monitoring.coreos.com", "prometheuses", "prometheusagents", "alertmanagers", "alertmanagerconfigs",
			"servicemonitors", "podmonitors", "probes", "prometheusrules", "scrapeconfigs", "thanosrulers"),
		r("keda.sh", "scaledobjects", "scaledjobs", "triggerauthentications", "clustertriggerauthentications"),
		r("kyverno.io", "policies", "clusterpolicies", "policyexceptions", "cleanuppolicies",
			"clustercleanuppolicies", "updaterequests", "globalcontextentries"),
		r("policies.kyverno.io", "validatingpolicies", "namespacedvalidatingpolicies", "imagevalidatingpolicies",
			"mutatingpolicies", "generatingpolicies", "deletingpolicies"),
		r("wgpolicyk8s.io", "policyreports", "clusterpolicyreports"),
		r("snapshot.storage.k8s.io", "volumesnapshots", "volumesnapshotcontents", "volumesnapshotclasses"),
		{APIGroups: []string{"authorization.k8s.io"}, Resources: []string{"selfsubjectaccessreviews"}, Verbs: []string{"create"}},
	}
}

func meta(name, namespace string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name: name, Namespace: namespace,
		Labels: map[string]string{
			"app.kubernetes.io/managed-by": "kaio",
			"app.kubernetes.io/part-of":    "kaio",
		},
	}
}

// Reader returns the kaio-reader ClusterRole, the namespaced Role for the
// installation record and, when set, the Role for the metrics service proxy.
// It never grants secrets, pods/log, pods/exec, pods/portforward,
// nodes/proxy, cluster-wide configmaps or any write verb.
func Reader(o ReaderOptions) []any {
	ns := o.SystemNamespace
	if ns == "" {
		ns = DefaultSystemNamespace
	}
	tm := func(kind string) metav1.TypeMeta {
		return metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: kind}
	}
	out := []any{
		&rbacv1.ClusterRole{TypeMeta: tm("ClusterRole"), ObjectMeta: meta(ReaderName, ""), Rules: clusterRules()},
		&rbacv1.Role{TypeMeta: tm("Role"), ObjectMeta: meta(ReaderName, ns), Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: readVerbs},
		}},
	}
	if m := o.Metrics; m != nil {
		out = append(out, &rbacv1.Role{TypeMeta: tm("Role"), ObjectMeta: meta(ReaderMetricsName, m.Namespace), Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"services/proxy"}, ResourceNames: []string{m.ProxyName()}, Verbs: []string{"get"}},
		}})
	}
	if o.ArgoCDNamespace != "" {
		out = append(out, &rbacv1.Role{TypeMeta: tm("Role"), ObjectMeta: meta(ReaderArgoCDName, o.ArgoCDNamespace), Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"configmaps"}, ResourceNames: []string{ArgoCDConfigMap}, Verbs: []string{"get"}},
		}})
	}
	return out
}

// YAML renders objects as a multi-document YAML stream.
func YAML(objs []any) ([]byte, error) {
	var buf bytes.Buffer
	for i, o := range objs {
		b, err := yaml.Marshal(o)
		if err != nil {
			return nil, fmt.Errorf("marshal object %d: %w", i, err)
		}
		buf.WriteString("---\n")
		buf.Write(bytes.ReplaceAll(b, []byte("  creationTimestamp: null\n"), nil))
	}
	return buf.Bytes(), nil
}
