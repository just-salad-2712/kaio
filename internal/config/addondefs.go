package config

import (
	"maps"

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
	// deployed reports whether a compat-matrix component is deployed for
	// the configuration (nil: always); others skip the license policy.
	deployed func(component string, p *v1alpha1.Platform) bool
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
		profile: func(p v1alpha1.Profile) map[string]any {
			v := map[string]any{"crds": map[string]any{"enabled": true, "keep": true}}
			if p == v1alpha1.ProfileProduction {
				ha := map[string]any{"replicaCount": 2, "podDisruptionBudget": map[string]any{"enabled": true}}
				maps.Copy(v, ha)
				v["webhook"], v["cainjector"] = maps.Clone(ha), maps.Clone(ha)
			}
			return v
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
		profile: func(p v1alpha1.Profile) map[string]any {
			if p != v1alpha1.ProfileProduction {
				return nil
			}
			two := map[string]any{"replicaCount": 2}
			return map[string]any{"operator": two, "metricsServer": maps.Clone(two), "webhooks": maps.Clone(two)}
		},
		wiring: func(on map[string]bool) []controlled {
			var out []controlled
			if on["cert-manager"] {
				// Webhook and metrics-server certificates from cert-manager,
				// with KEDA's own self-signed CA: independent of defaultIssuer.
				out = append(out, controlled{"wiring:cert-manager", "certificates.certManager.enabled", true})
			}
			if on["monitoring"] {
				out = append(out, controlled{"wiring:monitoring", "prometheus.operator.enabled", true})
			}
			return out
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
		profile: func(p v1alpha1.Profile) map[string]any {
			if p != v1alpha1.ProfileProduction {
				return nil
			}
			return map[string]any{
				"admissionController":  map[string]any{"replicas": 3},
				"backgroundController": map[string]any{"replicas": 2},
				"cleanupController":    map[string]any{"replicas": 2},
				"reportsController":    map[string]any{"replicas": 2},
			}
		},
		wiring: func(on map[string]bool) []controlled {
			if !on["cert-manager"] {
				return nil
			}
			// Webhook certificates from cert-manager with Kyverno's own
			// self-signed CA issuer: independent of defaultIssuer.
			return []controlled{
				{"wiring:cert-manager", "admissionController.certManager.enabled", true},
				{"wiring:cert-manager", "cleanupController.certManager.enabled", true},
			}
		},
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
		profile: monitoringProfile,
		toggles: map[string]func(*v1alpha1.Platform) bool{"grafana.enabled": grafanaEnabled},
	},
	{
		name: "storage", defaultNamespace: "kaio-storage",
		common: func(a *v1alpha1.Addons) *v1alpha1.AddonCommon {
			if a.Storage == nil {
				return nil
			}
			return &a.Storage.AddonCommon
		},
		typed:    storageTyped,
		profile:  storageProfile,
		deployed: storageComponentDeployed,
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
	if g := m.Grafana; g != nil && g.AdminSecretRef != nil {
		out = append(out, controlled{"spec.addons.monitoring.grafana.adminSecretRef", "grafana.admin.existingSecret", g.AdminSecretRef.Name})
	}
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

// monitoringProfile makes Prometheus select every ServiceMonitor,
// PodMonitor, Probe and PrometheusRule (KAIO's wiring objects carry no
// Helm release label); production adds Alertmanager HA.
func monitoringProfile(p v1alpha1.Profile) map[string]any {
	spec := map[string]any{}
	for _, k := range []string{"serviceMonitor", "podMonitor", "probe", "rule", "scrapeConfig"} {
		spec[k+"SelectorNilUsesHelmValues"] = false
	}
	v := map[string]any{"prometheus": map[string]any{"prometheusSpec": spec}}
	if p == v1alpha1.ProfileProduction {
		v["alertmanager"] = map[string]any{"alertmanagerSpec": map[string]any{"replicas": 2}}
	}
	return v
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
