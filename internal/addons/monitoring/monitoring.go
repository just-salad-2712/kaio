// Package monitoring is the monitoring addon (kube-prometheus-stack) and the
// helpers other addons use for their monitoring wiring (spec 200 §4.7).
package monitoring

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name of the addon.
const Name = "monitoring"

// New returns the monitoring addon. Its wiring is owned by consumers.
func New(deps ...addon.Dependency) base.Addon {
	return base.Addon{M: addon.Meta{Name: Name, DefaultNamespace: "monitoring", DocsURL: "https://prometheus-operator.dev/docs/"}, Deps: deps}
}

// Enabled reports whether the monitoring addon is enabled in this render.
func Enabled(in addon.WiringInput) bool { return in.Enabled[Name] }

// PrometheusURL is the in-cluster query endpoint of KAIO's Prometheus: the
// prometheus-operated Service the Prometheus Operator creates.
func PrometheusURL(in addon.WiringInput) string {
	ns := in.Namespaces[Name]
	if ns == "" {
		ns = Name
	}
	return "http://prometheus-operated." + ns + ".svc:9090"
}

// ServiceMonitor scrapes the Services matching selector in namespace on the
// named port at /metrics.
func ServiceMonitor(namespace, name string, selector map[string]string, port string) *unstructured.Unstructured {
	labels := map[string]any{}
	for k, v := range selector {
		labels[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1",
		"kind":       "ServiceMonitor",
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec": map[string]any{
			"selector":          map[string]any{"matchLabels": labels},
			"namespaceSelector": map[string]any{"matchNames": []any{namespace}},
			"endpoints":         []any{map[string]any{"port": port, "path": "/metrics", "interval": "60s"}},
		},
	}}
}

// Rule is one Prometheus alerting rule.
type Rule struct {
	Alert, Expr, For, Severity, Summary string
}

// PrometheusRule groups alerting rules under one group named name.
func PrometheusRule(namespace, name string, rules []Rule) *unstructured.Unstructured {
	rs := make([]any, 0, len(rules))
	for _, r := range rules {
		rs = append(rs, map[string]any{
			"alert": r.Alert, "expr": r.Expr, "for": r.For,
			"labels":      map[string]any{"severity": r.Severity},
			"annotations": map[string]any{"summary": r.Summary},
		})
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1",
		"kind":       "PrometheusRule",
		"metadata":   map[string]any{"name": name, "namespace": namespace},
		"spec":       map[string]any{"groups": []any{map[string]any{"name": name, "rules": rs}}},
	}}
}
