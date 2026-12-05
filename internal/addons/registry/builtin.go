package registry

import (
	"sync"

	"github.com/just-salad-2712/kaio/internal/addons/certmanager"
	"github.com/just-salad-2712/kaio/internal/addons/keda"
	"github.com/just-salad-2712/kaio/internal/addons/kyverno"
	"github.com/just-salad-2712/kaio/internal/addons/monitoring"
	"github.com/just-salad-2712/kaio/internal/addons/storage"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// builtinAddons is the MVP graph (spec 200 §4.2): keda and kyverno depend
// softly on cert-manager (webhook certificates); monitoring depends softly
// on storage, whose StorageClasses its PVCs may use. Other wiring runs in
// a final phase and needs no edges.
func builtinAddons() []addon.Addon {
	certManager := addon.Dependency{Name: certmanager.Name, Kind: addon.Soft}
	return []addon.Addon{
		certmanager.New(),
		keda.New(certManager),
		kyverno.New(certManager),
		monitoring.New(addon.Dependency{Name: storage.Name, Kind: addon.Soft}),
		storage.New(),
	}
}

var builtin = sync.OnceValues(func() (*Registry, error) { return New(builtinAddons()...) })

// Builtin returns the registry of built-in addons. An error means the
// built-in graph is invalid; callers fail at startup.
func Builtin() (*Registry, error) { return builtin() }
