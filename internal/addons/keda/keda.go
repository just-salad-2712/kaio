// Package keda is the KEDA addon.
package keda

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/monitoring"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name of the addon.
const Name = "keda"

// PrometheusConfigMap holds the default Prometheus address for KEDA's
// prometheus scaler when monitoring is enabled (spec 200 §4.7).
const PrometheusConfigMap = "kaio-prometheus"

// Addon is KEDA.
type Addon struct{ base.Addon }

// New returns the KEDA addon; it depends softly on cert-manager (webhook certificates).
func New(deps ...addon.Dependency) Addon {
	return Addon{base.Addon{M: addon.Meta{Name: Name, DefaultNamespace: "keda", DocsURL: "https://keda.sh/docs/"}, Deps: deps}}
}

// Wiring scrapes the KEDA operator and publishes KAIO's Prometheus address
// when monitoring is enabled.
func (a Addon) Wiring(_ context.Context, in addon.WiringInput) ([]*unstructured.Unstructured, error) {
	if !in.Enabled[Name] || !monitoring.Enabled(in) {
		return nil, nil
	}
	ns := in.Namespaces[Name]
	cm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": PrometheusConfigMap, "namespace": ns},
		"data":     map[string]any{"serverAddress": monitoring.PrometheusURL(in)},
	}}
	return []*unstructured.Unstructured{
		cm,
		monitoring.ServiceMonitor(ns, "kaio-keda-operator", map[string]string{"app.kubernetes.io/name": "keda-operator"}, "metrics"),
	}, nil
}
