package config

import "github.com/just-salad-2712/kaio/api/v1alpha1"

// addonEntry is the static view of one declared addon used by validation.
type addonEntry struct {
	name             string
	defaultNamespace string
	common           *v1alpha1.AddonCommon
}

// declaredAddons returns the addons present in the file, in a fixed order.
// Default namespaces are owned by each addon (spec 100 §4.2).
func declaredAddons(a *v1alpha1.Addons) []addonEntry {
	var out []addonEntry
	add := func(name, ns string, c *v1alpha1.AddonCommon) {
		if c != nil {
			out = append(out, addonEntry{name: name, defaultNamespace: ns, common: c})
		}
	}
	if a.CertManager != nil {
		add("cert-manager", "cert-manager", &a.CertManager.AddonCommon)
	}
	if a.KEDA != nil {
		add("keda", "keda", &a.KEDA.AddonCommon)
	}
	if a.Kyverno != nil {
		add("kyverno", "kyverno", &a.Kyverno.AddonCommon)
	}
	if a.Monitoring != nil {
		add("monitoring", "monitoring", &a.Monitoring.AddonCommon)
	}
	return out
}
