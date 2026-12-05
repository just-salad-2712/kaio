package config

import (
	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

// controlled is a Helm value owned by a typed field or a wiring default
// (spec 100 §4.4). Users may not set key through values/valuesFiles.
type controlled struct {
	source string // config path (typed field) or "wiring:<producer>"
	key    string // dotted Helm key
	value  any
}

// addonDef is the static, config-level description of a built-in addon.
// It is the seed of the spec 200 Addon interface (M3), which will own this
// data via Meta() and ControlledKeys().
type addonDef struct {
	name             string
	defaultNamespace string
	common           func(*v1alpha1.Addons) *v1alpha1.AddonCommon
	// typed returns Helm values set by typed fields (layer 4).
	typed func(*v1alpha1.Platform) []controlled
	// profile returns profile defaults (layer 2).
	profile func(v1alpha1.Profile) map[string]any
	// wiring returns wiring defaults given the enabled addons (layer 3).
	wiring func(enabled map[string]bool) []controlled
	// toggles maps a compat-matrix component `disable` field (relative to
	// spec.addons.<name>) to whether it is on (ADR-0014 license policy).
	toggles map[string]func(*v1alpha1.Platform) bool
}

// builtinAddons is ordered by name. Profile and wiring defaults arrive with
// the addon implementations (M5); the layering is already in place.
var builtinAddons = []addonDef{
	{
		name: "cert-manager", defaultNamespace: "cert-manager",
		common: func(a *v1alpha1.Addons) *v1alpha1.AddonCommon {
			if a.CertManager == nil {
				return nil
			}
			return &a.CertManager.AddonCommon
		},
		// CRDs are rendered by the chart (crds.enabled) and kept on uninstall
		// (helm.sh/resource-policy: keep; spec 001 AC6).
		profile: func(v1alpha1.Profile) map[string]any {
			return map[string]any{"crds": map[string]any{"enabled": true, "keep": true}}
		},
	},
	{
		name: "keda", defaultNamespace: "keda",
		common: func(a *v1alpha1.Addons) *v1alpha1.AddonCommon {
			if a.KEDA == nil {
				return nil
			}
			return &a.KEDA.AddonCommon
		},
	},
	{
		name: "kyverno", defaultNamespace: "kyverno",
		common: func(a *v1alpha1.Addons) *v1alpha1.AddonCommon {
			if a.Kyverno == nil {
				return nil
			}
			return &a.Kyverno.AddonCommon
		},
		typed: kyvernoTyped,
	},
	{
		name: "monitoring", defaultNamespace: "monitoring",
		common: func(a *v1alpha1.Addons) *v1alpha1.AddonCommon {
			if a.Monitoring == nil {
				return nil
			}
			return &a.Monitoring.AddonCommon
		},
		typed:   monitoringTyped,
		toggles: map[string]func(*v1alpha1.Platform) bool{"grafana.enabled": grafanaEnabled},
	},
}

// Kyverno defaults (spec 100 §4.1).
const (
	defaultPodSecurityLevel = "baseline"
	defaultPodSecurityMode  = "Audit"
)

// kyvernoTyped maps podSecurity to the upstream kyverno-policies chart,
// whose values live under the reserved `policies` key of the kyverno addon.
func kyvernoTyped(p *v1alpha1.Platform) []controlled {
	ps := effectivePodSecurity(p.Spec.Addons.Kyverno)
	if ps.Level == "none" {
		return nil
	}
	return []controlled{
		{source: "spec.addons.kyverno.podSecurity.level", key: "policies.podSecurityStandard", value: ps.Level},
		{source: "spec.addons.kyverno.podSecurity.mode", key: "policies.validationFailureAction", value: ps.Mode},
	}
}

func effectivePodSecurity(k *v1alpha1.KyvernoAddon) v1alpha1.PodSecuritySpec {
	ps := v1alpha1.PodSecuritySpec{Level: defaultPodSecurityLevel, Mode: defaultPodSecurityMode}
	if k != nil && k.PodSecurity != nil {
		if k.PodSecurity.Level != "" {
			ps.Level = k.PodSecurity.Level
		}
		if k.PodSecurity.Mode != "" {
			ps.Mode = k.PodSecurity.Mode
		}
	}
	return ps
}

// monitoringTyped maps typed fields to kube-prometheus-stack values.
func monitoringTyped(p *v1alpha1.Platform) []controlled {
	m := p.Spec.Addons.Monitoring
	// Always owned: the license policy (ADR-0014) relies on the typed field.
	out := []controlled{{"spec.addons.monitoring.grafana.enabled", "grafana.enabled", grafanaEnabled(p)}}
	if m.Retention != "" {
		out = append(out, controlled{"spec.addons.monitoring.retention", "prometheus.prometheusSpec.retention", m.Retention})
	}
	if s := m.Storage; s != nil {
		const vct = "prometheus.prometheusSpec.storageSpec.volumeClaimTemplate.spec."
		if s.Size != "" {
			out = append(out, controlled{"spec.addons.monitoring.storage.size", vct + "resources.requests.storage", s.Size})
		}
		if s.StorageClassName != "" {
			out = append(out, controlled{"spec.addons.monitoring.storage.storageClassName", vct + "storageClassName", s.StorageClassName})
		}
	}
	return out
}

// grafanaEnabled reports whether kube-prometheus-stack deploys Grafana
// (default true, as upstream).
func grafanaEnabled(p *v1alpha1.Platform) bool {
	m := p.Spec.Addons.Monitoring
	return m == nil || m.Grafana == nil || m.Grafana.Enabled == nil || *m.Grafana.Enabled
}

// addonEntry is one declared addon.
type addonEntry struct {
	addonDef
	common *v1alpha1.AddonCommon
}

// declaredAddons returns the addons present in the file, ordered by name.
func declaredAddons(a *v1alpha1.Addons) []addonEntry {
	return declaredFrom(builtinAddons, a)
}

func declaredFrom(defs []addonDef, a *v1alpha1.Addons) []addonEntry {
	var out []addonEntry
	for _, d := range defs {
		if c := d.common(a); c != nil {
			out = append(out, addonEntry{addonDef: d, common: c})
		}
	}
	return out
}
