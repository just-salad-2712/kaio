// Package kyverno is the Kyverno addon (kyverno + kyverno-policies charts).
package kyverno

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/monitoring"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name of the addon.
const Name = "kyverno"

// Addon is Kyverno.
type Addon struct{ base.Addon }

// New returns the Kyverno addon; it depends softly on cert-manager (webhook certificates).
func New(deps ...addon.Dependency) Addon {
	return Addon{base.Addon{M: addon.Meta{Name: Name, DefaultNamespace: "kyverno", DocsURL: "https://kyverno.io/docs/"}, Deps: deps}}
}

// Wiring scrapes every Kyverno controller (their metrics Services share the
// metrics-port port name) when monitoring is enabled.
func (a Addon) Wiring(_ context.Context, in addon.WiringInput) ([]*unstructured.Unstructured, error) {
	if !in.Enabled[Name] || !monitoring.Enabled(in) {
		return nil, nil
	}
	release := "kaio-" + Name
	return []*unstructured.Unstructured{monitoring.ServiceMonitor(in.Namespaces[Name], release,
		map[string]string{"app.kubernetes.io/instance": release, "app.kubernetes.io/part-of": release}, "metrics-port")}, nil
}
