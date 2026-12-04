package registry

import (
	"sync"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// static is a built-in addon described by data only. The addon
// implementations (Render, Wiring, Readiness, Doctor) replace it as they
// land; Meta and the dependency graph stay as declared here.
type static struct {
	meta addon.Meta
	deps []addon.Dependency
}

func (s static) Meta() addon.Meta { return s.meta }

func (s static) Dependencies(*v1alpha1.Platform) []addon.Dependency { return s.deps }

// builtinAddons is the MVP graph (spec 200 §4.2): keda and kyverno depend
// softly on cert-manager (webhook certificates); monitoring has no
// dependencies because all wiring runs in a final phase.
func builtinAddons() []addon.Addon {
	certManager := addon.Dependency{Name: "cert-manager", Kind: addon.Soft}
	return []addon.Addon{
		static{meta: addon.Meta{Name: "cert-manager", DefaultNamespace: "cert-manager", DocsURL: "https://cert-manager.io/docs/"}},
		static{meta: addon.Meta{Name: "keda", DefaultNamespace: "keda", DocsURL: "https://keda.sh/docs/"}, deps: []addon.Dependency{certManager}},
		static{meta: addon.Meta{Name: "kyverno", DefaultNamespace: "kyverno", DocsURL: "https://kyverno.io/docs/"}, deps: []addon.Dependency{certManager}},
		static{meta: addon.Meta{Name: "monitoring", DefaultNamespace: "monitoring", DocsURL: "https://prometheus-operator.dev/docs/"}},
	}
}

var builtin = sync.OnceValues(func() (*Registry, error) { return New(builtinAddons()...) })

// Builtin returns the registry of built-in addons. An error means the
// built-in graph is invalid; callers fail at startup.
func Builtin() (*Registry, error) { return builtin() }
