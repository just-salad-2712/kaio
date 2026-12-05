package registry

import (
	"sync"

	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/certmanager"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// builtinAddons is the MVP graph (spec 200 §4.2): keda and kyverno depend
// softly on cert-manager (webhook certificates); monitoring has no
// dependencies because all wiring runs in a final phase.
func builtinAddons() []addon.Addon {
	certManager := addon.Dependency{Name: certmanager.Name, Kind: addon.Soft}
	return []addon.Addon{
		certmanager.New(),
		base.Addon{M: addon.Meta{Name: "keda", DefaultNamespace: "keda", DocsURL: "https://keda.sh/docs/"}, Deps: []addon.Dependency{certManager}},
		base.Addon{M: addon.Meta{Name: "kyverno", DefaultNamespace: "kyverno", DocsURL: "https://kyverno.io/docs/"}, Deps: []addon.Dependency{certManager}},
		base.Addon{M: addon.Meta{Name: "monitoring", DefaultNamespace: "monitoring", DocsURL: "https://prometheus-operator.dev/docs/"}},
	}
}

var builtin = sync.OnceValues(func() (*Registry, error) { return New(builtinAddons()...) })

// Builtin returns the registry of built-in addons. An error means the
// built-in graph is invalid; callers fail at startup.
func Builtin() (*Registry, error) { return builtin() }
