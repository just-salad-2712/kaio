package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/compat"
)

// Effective is the fully defaulted configuration (spec 100 §4.3).
type Effective struct {
	APIVersion string              `json:"apiVersion"`
	Kind       string              `json:"kind"`
	Metadata   v1alpha1.ObjectMeta `json:"metadata"`
	Spec       EffectiveSpec       `json:"spec"`
}

// EffectiveSpec is PlatformSpec with every default applied.
type EffectiveSpec struct {
	Profile   v1alpha1.Profile          `json:"profile"`
	Cluster   v1alpha1.ClusterSpec      `json:"cluster"`
	Registry  *v1alpha1.RegistrySpec    `json:"registry,omitempty"`
	Delivery  v1alpha1.DeliverySpec     `json:"delivery"`
	Addons    map[string]EffectiveAddon `json:"addons"`
	Knowledge *v1alpha1.KnowledgeSpec   `json:"knowledge,omitempty"`
	Audit     v1alpha1.AuditSpec        `json:"audit"`
	Server    *v1alpha1.ServerSpec      `json:"server,omitempty"`
	Metrics   v1alpha1.MetricsSpec      `json:"metrics"`
}

// EffectiveAddon is one addon after defaulting and values merging.
type EffectiveAddon struct {
	Enabled    bool           `json:"enabled"`
	Version    string         `json:"version"`
	AppVersion string         `json:"appVersion,omitempty"`
	Namespace  string         `json:"namespace"`
	Charts     []compat.Chart `json:"charts"`
	// Images are the digest pins of the matrix entry (spec 200 §4.6); not
	// part of the printed configuration.
	Images []compat.Image `json:"-"`
	Values map[string]any `json:"values"`
	// UserValues are the user's layers alone (valuesFiles, then values):
	// what kaio-server's copy of kaio.yaml inlines (ADR-0018).
	UserValues map[string]any `json:"-"`
	// cert-manager only (spec 220): rendered as ClusterIssuers in the wiring phase.
	DefaultIssuer string            `json:"defaultIssuer,omitempty"`
	Issuers       []v1alpha1.Issuer `json:"issuers,omitempty"`
}

// Defaults not owned by an addon.
const (
	defaultArgoNamespace   = "argocd"
	defaultArgoProject     = "default"
	defaultArgoDestination = "https://kubernetes.default.svc"
	defaultServerReplicas  = 2
	defaultScanInterval    = "10m"
)

// computeEffective applies the §4.3 layers (later wins):
// compat defaults → profile → wiring → typed fields → valuesFiles → values.
func computeEffective(doc *document, defs []addonDef, m *compat.Matrix) *Effective {
	p := doc.platform
	s := p.Spec
	e := &Effective{
		APIVersion: p.APIVersion, Kind: p.Kind, Metadata: p.Metadata,
		Spec: EffectiveSpec{
			Profile:   s.Profile,
			Registry:  s.Registry,
			Knowledge: s.Knowledge,
			Addons:    map[string]EffectiveAddon{},
		},
	}
	es := &e.Spec
	if es.Profile == "" {
		es.Profile = v1alpha1.ProfileDev
	}
	if s.Cluster != nil {
		es.Cluster = *s.Cluster
	}
	if s.Delivery != nil {
		es.Delivery = *s.Delivery
	}
	if es.Delivery.Mode == "" {
		es.Delivery.Mode = v1alpha1.DeliveryDirect
	}
	if a := es.Delivery.ArgoCD; a != nil {
		c := *a
		c.Namespace = orDefault(c.Namespace, defaultArgoNamespace)
		c.Project = orDefault(c.Project, defaultArgoProject)
		c.Destination = orDefault(c.Destination, defaultArgoDestination)
		es.Delivery.ArgoCD = &c
	}
	if s.Audit != nil {
		es.Audit = *s.Audit
	}
	if es.Audit.Sink == "" {
		es.Audit.Sink = v1alpha1.AuditStdout
	}
	if s.Metrics != nil {
		es.Metrics = *s.Metrics
	}
	if es.Metrics.Source == "" {
		es.Metrics.Source = v1alpha1.MetricsKAIO
	}
	if s.Server != nil {
		srv := *s.Server
		if srv.Replicas == nil {
			r := defaultServerReplicas
			srv.Replicas = &r
		}
		srv.ScanInterval = orDefault(srv.ScanInterval, defaultScanInterval)
		auth := v1alpha1.ServerAuth{}
		if srv.Auth != nil {
			auth = *srv.Auth
		}
		if auth.Mode == "" {
			auth.Mode = v1alpha1.AuthKubernetes
		}
		srv.Auth = &auth
		es.Server = &srv
	}

	declared := declaredFrom(defs, &s.Addons)
	enabled := map[string]bool{}
	for _, a := range declared {
		enabled[a.name] = a.common.IsEnabled()
	}
	for _, a := range declared {
		ea := EffectiveAddon{
			Enabled:   a.common.IsEnabled(),
			Version:   a.common.Version,
			Namespace: orDefault(a.common.Namespace, a.defaultNamespace),
			Values:    map[string]any{},
		}
		// Layer 1: compat-matrix defaults.
		if entry, ok := m.Lookup(a.name, a.common.Version); ok {
			ea.Version, ea.AppVersion, ea.Charts, ea.Images = entry.Version, entry.AppVersion, entry.Charts, entry.Images
		}
		// Layer 2: profile defaults.
		if a.profile != nil {
			mergeInto(ea.Values, a.profile(es.Profile))
		}
		// Layer 3: wiring defaults.
		if a.wiring != nil {
			for _, c := range a.wiring(enabled) {
				setKey(ea.Values, c.key, c.value)
			}
		}
		// Layer 4: typed fields.
		if a.typed != nil {
			for _, c := range a.typed(p) {
				setKey(ea.Values, c.key, c.value)
			}
		}
		// Layer 5: valuesFiles, in order; layer 6: values.
		ea.UserValues = map[string]any{}
		for _, vf := range doc.valuesFiles[a.name] {
			mergeInto(ea.UserValues, vf.values)
		}
		mergeInto(ea.UserValues, a.common.Values)
		mergeInto(ea.Values, ea.UserValues)
		if cm := s.Addons.CertManager; a.name == "cert-manager" && cm != nil {
			ea.DefaultIssuer, ea.Issuers = cm.DefaultIssuer, cm.Issuers
		}
		es.Addons[a.name] = ea
	}
	return e
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// mergeInto deep-merges src into dst: maps merge recursively, everything
// else (including lists) replaces.
func mergeInto(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				mergeInto(dm, sm)
				continue
			}
			c := map[string]any{}
			mergeInto(c, sm)
			dst[k] = c
			continue
		}
		dst[k] = v
	}
}

// setKey sets a dotted key, creating intermediate maps.
func setKey(m map[string]any, key string, v any) {
	parts := strings.Split(key, ".")
	for _, p := range parts[:len(parts)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[parts[len(parts)-1]] = v
}

// hasKey reports whether a dotted key is set in m.
func hasKey(m map[string]any, key string) bool {
	parts := strings.Split(key, ".")
	for i, p := range parts {
		v, ok := m[p]
		if !ok {
			return false
		}
		if i == len(parts)-1 {
			return true
		}
		if m, ok = v.(map[string]any); !ok {
			return false
		}
	}
	return false
}

// conflicts reports values/valuesFiles keys owned by typed fields or wiring
// (spec 100 §4.4, E_VALUES_CONFLICT).
func conflicts(doc *document, defs []addonDef) Diagnostics {
	var ds Diagnostics
	p := doc.platform
	declared := declaredFrom(defs, &p.Spec.Addons)
	enabled := map[string]bool{}
	for _, a := range declared {
		enabled[a.name] = a.common.IsEnabled()
	}
	for _, a := range declared {
		var owned []controlled
		if a.wiring != nil {
			owned = append(owned, a.wiring(enabled)...)
		}
		if a.typed != nil {
			owned = append(owned, a.typed(p)...)
		}
		for _, c := range owned {
			hint := "remove the key and set " + c.source + " instead"
			if strings.HasPrefix(c.source, "wiring:") {
				hint = "remove the key; KAIO sets it when " + strings.TrimPrefix(c.source, "wiring:") + " is enabled"
			}
			msg := fmt.Sprintf("Helm key %q is controlled by %s", c.key, c.source)
			if hasKey(a.common.Values, c.key) {
				path := "spec.addons." + a.name + ".values." + c.key
				pp := doc.positions[path]
				ds = append(ds, Diagnostic{Code: EValuesConflict, Path: path, Line: pp.Line, Column: pp.Column, Message: msg, Hint: hint})
			}
			for _, vf := range doc.valuesFiles[a.name] {
				if hasKey(vf.values, c.key) {
					n := findNode(vf.root, c.key)
					ds = append(ds, Diagnostic{Code: EValuesConflict, File: vf.display, Path: c.key, Line: n.Line, Column: n.Column, Message: msg, Hint: hint})
				}
			}
		}
	}
	return ds
}

// findNode returns the key node for a dotted key (root if not found).
func findNode(root *yaml.Node, key string) *yaml.Node {
	n := root
	last := root
	for _, part := range strings.Split(key, ".") {
		if n.Kind != yaml.MappingNode {
			return last
		}
		found := false
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == part {
				last, n, found = n.Content[i], n.Content[i+1], true
				break
			}
		}
		if !found {
			return last
		}
	}
	return last
}

// compatChecks verifies addon versions and the Kubernetes version against
// the compat matrix (E_VERSION_UNSUPPORTED, E_K8S_INCOMPATIBLE).
func compatChecks(doc *document, defs []addonDef, m *compat.Matrix, live string) Diagnostics {
	var ds Diagnostics
	at := func(code Code, path, hint, format string, args ...any) {
		pp := doc.positions[path]
		ds = append(ds, Diagnostic{Code: code, Path: path, Line: pp.Line, Column: pp.Column, Message: fmt.Sprintf(format, args...), Hint: hint})
	}
	k8s := ""
	if c := doc.platform.Spec.Cluster; c != nil {
		k8s = c.KubernetesVersion
	}
	if f := formats["k8sMinor"]; !f.re.MatchString(k8s) {
		k8s = "" // malformed: already reported by the schema layer
	}
	what := "Kubernetes version"
	if live != "" {
		k8s, what = live, "the cluster's Kubernetes version ("+live+")"
	}
	if k8s != "" && !m.Kubernetes.Contains(k8s) {
		at(EK8sIncompatible, "spec.cluster.kubernetesVersion", "supported: "+m.Kubernetes.String(),
			"%s is outside the supported range", what)
		k8s = "" // avoid one extra error per addon
	}
	for _, a := range declaredFrom(defs, &doc.platform.Spec.Addons) {
		entry, ok := m.Lookup(a.name, a.common.Version)
		if !ok {
			at(EVersionUnsupported, "spec.addons."+a.name+".version", "supported: "+strings.Join(m.Versions(a.name), ", "),
				"this version of %s is not in the compatibility matrix", a.name)
			continue
		}
		if r := m.KubernetesRange(entry); k8s != "" && a.common.IsEnabled() && !r.Contains(k8s) {
			path := "spec.addons." + a.name
			if a.common.Version != "" {
				path += ".version"
			}
			at(EK8sIncompatible, path, "supported Kubernetes: "+r.String(), "%s %s does not support Kubernetes %s", a.name, entry.Version, k8s)
		}
	}
	return ds
}

// MarshalYAML renders the effective config deterministically (sorted keys,
// two-space indent).
func (e *Effective) MarshalYAML() ([]byte, error) {
	generic, err := toGeneric(e)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(generic); err != nil {
		return nil, fmt.Errorf("encode effective config: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode effective config: %w", err)
	}
	return buf.Bytes(), nil
}

// MarshalJSONIndent renders the effective config as indented JSON.
func (e *Effective) MarshalJSONIndent() ([]byte, error) {
	generic, err := toGeneric(e)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(generic, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode effective config: %w", err)
	}
	return append(b, '\n'), nil
}

// toGeneric converts through JSON so struct fields honor json tags and every
// mapping becomes a map (sorted on output).
func toGeneric(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode effective config: %w", err)
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode effective config: %w", err)
	}
	return numbersToNative(out), nil
}

// numbersToNative turns json.Number into int64 or float64 so YAML output
// does not quote numbers.
func numbersToNative(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range maps.All(t) {
			t[k] = numbersToNative(x)
		}
	case []any:
		for i, x := range t {
			t[i] = numbersToNative(x)
		}
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		f, _ := t.Float64()
		return f
	}
	return v
}
