// Package server renders the built-in kaio-server component (spec 500
// §4.1, ADR-0018): release kaio-server in the system namespace from the
// chart embedded in this binary; with tls.certManager the chart requests a
// Certificate from cert-manager's defaultIssuer.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/buildinfo"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/images"
	"github.com/just-salad-2712/kaio/internal/rbac"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Name is the component name in plans, records and status.
const Name = "server"

// Names of the release, its namespace and its TLS Secret.
const (
	Release   = "kaio-server"
	Namespace = rbac.DefaultSystemNamespace
	TLSSecret = "kaio-server-tls" //nolint:gosec // G101: a Secret name, not a credential
)

// Enabled reports whether eff enables the server.
func Enabled(eff *config.Effective) bool {
	s := eff.Spec.Server
	return s != nil && s.Enabled != nil && *s.Enabled
}

// Image returns the server image by digest under mirror: spec.server.image,
// else the image stamped into this release build.
func Image(s *v1alpha1.ServerSpec, mirror string) (string, error) {
	ref := s.Image
	if ref == "" {
		ref = buildinfo.ServerImage()
	}
	name, digest, ok := strings.Cut(ref, "@")
	if !ok || !strings.HasPrefix(digest, "sha256:") {
		return "", errors.New("kaio-server image is not a reference by digest (E_SERVER_IMAGE)")
	}
	if mirror == "" {
		return name + "@" + digest, nil
	}
	return images.Pinned(name, digest, mirror), nil
}

// Render returns the kaio-server release of a validated configuration.
func Render(cfg *v1alpha1.Platform, eff *config.Effective) (addon.HelmRelease, error) {
	s := eff.Spec.Server
	var mirror string
	if cfg.Spec.Registry != nil {
		mirror = cfg.Spec.Registry.ImageMirror
	}
	img, err := Image(s, mirror)
	if err != nil {
		return addon.HelmRelease{}, err
	}
	chart, err := artifact.ServerChart()
	if err != nil {
		return addon.HelmRelease{}, fmt.Errorf("kaio-server chart: %w", err)
	}
	conf, err := Config(cfg, eff)
	if err != nil {
		return addon.HelmRelease{}, err
	}
	values := map[string]any{
		"image":    map[string]any{"ref": img},
		"replicas": int64(*s.Replicas),
		"config":   string(conf),
		"tls":      tlsValues(cfg, s),
	}
	if m := metricsService(cfg, eff); m != nil {
		values["metricsService"] = map[string]any{"namespace": m.Namespace, "name": m.Name, "port": int64(m.Port)}
	}
	if d := eff.Spec.Delivery; d.Mode == v1alpha1.DeliveryGitOps && d.ArgoCD != nil {
		values["argoCDNamespace"] = d.ArgoCD.Namespace
	}
	if a := s.Auth; a != nil && a.Mode == v1alpha1.AuthOIDC && a.OIDC != nil {
		oidc := map[string]any{}
		if r := a.OIDC.SessionKeyRef; r != nil {
			oidc["sessionKeySecret"] = r.Name
		}
		if r := a.OIDC.ClientSecretRef; r != nil {
			oidc["clientSecretSecret"] = r.Name
		}
		values["oidc"] = oidc
	}
	if mon, ok := eff.Spec.Addons["monitoring"]; ok && mon.Enabled {
		values["networkPolicy"] = map[string]any{"metricsFrom": []any{mon.Namespace}}
	}
	return addon.HelmRelease{
		Name: Release, Namespace: Namespace, Values: values,
		Chart: addon.ChartRef{Name: chart.Name, Repo: chart.Repo, Version: chart.Version, Digest: chart.Digest},
	}, nil
}

// metricsService is the Prometheus Service the server reads through the
// API server proxy: an external serviceRef, or KAIO's monitoring addon
// when it is enabled. Otherwise there is none, and no Role for it.
func metricsService(cfg *v1alpha1.Platform, eff *config.Effective) *rbac.MetricsService {
	m := rbac.MetricsFor(cfg)
	if m == nil {
		return nil
	}
	if mc := cfg.Spec.Metrics; mc != nil && mc.Source == v1alpha1.MetricsExternal {
		return m
	}
	if mon, ok := eff.Spec.Addons["monitoring"]; ok && mon.Enabled {
		return m
	}
	return nil
}

// tlsValues selects the TLS Secret: the referenced one, or one the chart's
// Certificate fills from cert-manager's defaultIssuer.
func tlsValues(cfg *v1alpha1.Platform, s *v1alpha1.ServerSpec) map[string]any {
	if s.TLS != nil && s.TLS.SecretName != "" {
		return map[string]any{"secretName": s.TLS.SecretName}
	}
	cm := map[string]any{"issuer": cfg.Spec.Addons.CertManager.DefaultIssuer}
	if in := s.Ingress; in != nil && in.Host != "" {
		cm["dnsNames"] = []any{in.Host}
	}
	return map[string]any{"secretName": TLSSecret, "certManager": cm}
}

// Config is the kaio.yaml the server reads (ADR-0018): the user's
// configuration with each addon's values replaced by its merged
// effective values, and without valuesFiles, knowledge directories or a
// file audit sink, none of which exist in the pod.
func Config(cfg *v1alpha1.Platform, eff *config.Effective) ([]byte, error) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("server config: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("server config: %w", err)
	}
	spec, _ := m["spec"].(map[string]any)
	if spec == nil {
		return nil, errors.New("server config: no spec")
	}
	delete(spec, "knowledge")
	delete(spec, "audit")
	if addons, ok := spec["addons"].(map[string]any); ok {
		for name, v := range addons {
			a, ok := v.(map[string]any)
			if !ok {
				continue
			}
			delete(a, "valuesFiles")
			delete(a, "values")
			if ea, ok := eff.Spec.Addons[name]; ok && len(ea.UserValues) > 0 {
				a["values"] = ea.UserValues
			}
		}
	}
	out, err := yaml.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("server config: %w", err)
	}
	return out, nil
}
