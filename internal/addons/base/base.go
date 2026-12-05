// Package base provides the default addon behaviour shared by the built-in
// addons: Helm releases rendered straight from the effective config.
package base

import (
	"context"
	"maps"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Addon implements addon.Addon from static data.
type Addon struct {
	M    addon.Meta
	Deps []addon.Dependency
}

var _ addon.Addon = Addon{}

// Meta implements addon.Addon.
func (a Addon) Meta() addon.Meta { return a.M }

// Dependencies implements addon.Addon.
func (a Addon) Dependencies(*v1alpha1.Platform) []addon.Dependency { return a.Deps }

// Render implements addon.Addon. The first chart is released as
// kaio-<addon>; every further chart as kaio-<chart>, receiving the values
// under the reserved key that follows "<first chart>-" in its name (e.g.
// kyverno-policies gets values.policies, spec 100 §4.2).
func (a Addon) Render(_ context.Context, in addon.RenderInput) ([]addon.HelmRelease, error) {
	if len(in.Charts) == 0 {
		return nil, nil
	}
	main := maps.Clone(in.Values)
	if main == nil {
		main = map[string]any{}
	}
	out := make([]addon.HelmRelease, 0, len(in.Charts))
	for _, c := range in.Charts[1:] {
		key := strings.TrimPrefix(c.Name, in.Charts[0].Name+"-")
		sub, _ := main[key].(map[string]any)
		delete(main, key)
		if sub == nil {
			sub = map[string]any{}
		}
		out = append(out, addon.HelmRelease{Name: "kaio-" + c.Name, Namespace: in.Namespace, Chart: c, Values: sub})
	}
	first := addon.HelmRelease{Name: "kaio-" + a.M.Name, Namespace: in.Namespace, Chart: in.Charts[0], Values: main}
	return append([]addon.HelmRelease{first}, out...), nil
}

// Wiring implements addon.Addon: no wiring by default.
func (a Addon) Wiring(context.Context, addon.WiringInput) ([]*unstructured.Unstructured, error) {
	return nil, nil
}
