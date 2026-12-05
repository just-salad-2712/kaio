package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/compat"
)

// Result is the outcome of loading and validating a kaio.yaml file.
type Result struct {
	// Platform is the decoded config; nil if the file could not be parsed.
	Platform *v1alpha1.Platform
	// Diagnostics holds every error found, sorted by position.
	Diagnostics Diagnostics
	// Effective is the fully defaulted config; set only when valid.
	Effective *Effective
}

// OK reports whether the config is valid (warnings allowed).
func (r *Result) OK() bool { return r.Diagnostics.Errors() == 0 }

// Options tunes validation.
type Options struct {
	// BaseDir is the directory referenced paths are resolved against. When
	// empty (e.g. config submitted over MCP), no file is read.
	BaseDir string
	// AllowExternalPaths permits valuesFiles / knowledge.dirs outside BaseDir.
	AllowExternalPaths bool
	// ClusterVersion is the live cluster's Kubernetes minor ("1.36"), set by
	// commands that contact the cluster; it takes precedence over
	// spec.cluster.kubernetesVersion for compatibility checks.
	ClusterVersion string
	// Matrix replaces the embedded compatibility matrix (maintainer tooling).
	Matrix *compat.Matrix
}

// LoadFile reads and validates the config at path (layers 1–3, offline).
// opts.BaseDir defaults to the directory of path.
func LoadFile(path string, opts Options) *Result {
	data, err := readBounded(path)
	if err != nil {
		ds := Diagnostics{{Code: EFileNotFound, File: path, Message: err.Error()}}
		ds.finalize()
		return &Result{Diagnostics: ds}
	}
	if opts.BaseDir == "" {
		opts.BaseDir = filepath.Dir(path)
	}
	r := Validate(data, opts)
	for i := range r.Diagnostics {
		if r.Diagnostics[i].File == "" {
			r.Diagnostics[i].File = path
		} else if !filepath.IsAbs(r.Diagnostics[i].File) {
			// Diagnostics inside values files: show them relative to the config.
			r.Diagnostics[i].File = filepath.Join(filepath.Dir(path), r.Diagnostics[i].File)
		}
	}
	r.Diagnostics.finalize()
	return r
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: reading the user-selected config file is the purpose
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("file not found")
		}
		return nil, fmt.Errorf("cannot read file: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cannot stat file: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	if st.Size() > MaxFileSize {
		return nil, fmt.Errorf("file is larger than %d bytes", MaxFileSize)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read file: %w", err)
	}
	return data, nil
}

// Validate decodes data and runs the schema and semantic layers,
// including the secret rule and path checks.
func Validate(data []byte, opts Options) *Result {
	doc, diags := decode(data)
	r := &Result{Diagnostics: diags}
	if doc != nil {
		r.Platform = doc.platform
		r.Diagnostics = append(r.Diagnostics, semantic(doc)...)
		r.Diagnostics = append(r.Diagnostics, scanSecrets(doc.root, "", doc.refPaths)...)
		r.Diagnostics = append(r.Diagnostics, checkPaths(doc, opts)...)
		m := opts.Matrix
		if m == nil {
			m = compat.Default()
		}
		r.Diagnostics = append(r.Diagnostics, compatChecks(doc, builtinAddons, m, opts.ClusterVersion)...)
		r.Diagnostics = append(r.Diagnostics, conflicts(doc, builtinAddons)...)
		r.Diagnostics = append(r.Diagnostics, licenseChecks(doc, builtinAddons, m)...)
		r.Diagnostics = append(r.Diagnostics, issuerChecks(doc)...)
		r.Diagnostics = append(r.Diagnostics, storageChecks(doc)...)
		reg, err := registry.Builtin()
		if err != nil {
			r.Diagnostics = append(r.Diagnostics, internalError(err))
		} else {
			r.Diagnostics = append(r.Diagnostics, dependencyChecks(doc, reg)...)
		}
		if r.Diagnostics.Errors() == 0 {
			r.Effective = computeEffective(doc, builtinAddons, m)
		}
	}
	r.Diagnostics.finalize()
	return r
}

// semantic runs cross-field checks (spec 100 §4.6 layer 3).
func semantic(doc *document) Diagnostics {
	var ds Diagnostics
	at := func(code Code, path, hint, format string, args ...any) {
		p := doc.positions[path]
		ds = append(ds, Diagnostic{Code: code, Path: path, Line: p.Line, Column: p.Column, Message: fmt.Sprintf(format, args...), Hint: hint})
	}
	spec := &doc.platform.Spec

	if s := spec.Server; s != nil && s.Auth != nil && s.Auth.Mode == v1alpha1.AuthOIDC && s.Auth.OIDC == nil {
		at(ESchemaRequired, "spec.server.auth", "add spec.server.auth.oidc (issuerURL, clientID)", "auth.oidc is required when auth.mode is oidc")
	}
	// Spec 500 §4.4: an enabled server needs allowedGroups; there is no
	// implicit allow-all.
	if s := spec.Server; s != nil && s.Enabled != nil && *s.Enabled && (s.Auth == nil || len(s.Auth.AllowedGroups) == 0) {
		at(EServerAuth, "spec.server", "set spec.server.auth.allowedGroups to the groups allowed to view",
			"server.auth.allowedGroups is empty: nobody could be authorized")
	}
	if spec.Audit != nil && spec.Audit.Sink == v1alpha1.AuditFile && spec.Audit.Path == "" {
		at(ESchemaRequired, "spec.audit", "set spec.audit.path", "audit.path is required when audit.sink is file")
	}

	if m := spec.Metrics; m != nil {
		hasURL, hasSvc := m.URL != "", m.ServiceRef != nil
		switch m.Source {
		case v1alpha1.MetricsExternal:
			if hasURL == hasSvc {
				at(EMetricsSource, "spec.metrics", "set exactly one of url (https) or serviceRef",
					"metrics.source external needs exactly one of url or serviceRef")
			}
		case "", v1alpha1.MetricsKAIO:
			if hasURL || hasSvc {
				at(EMetricsSource, "spec.metrics", "remove url/serviceRef or set source: external",
					"metrics.source kaio uses the monitoring addon; url and serviceRef apply only to source external")
			}
			if mon := spec.Addons.Monitoring; mon == nil || !mon.IsEnabled() {
				at(EMetricsSource, "spec.metrics", "enable spec.addons.monitoring or set source: external",
					"metrics.source kaio requires the monitoring addon to be enabled")
			}
		}
	}

	owner := map[string]string{}
	for _, a := range declaredAddons(&spec.Addons) {
		ns, nsPath := a.common.Namespace, "spec.addons."+a.name+".namespace"
		if ns == "" {
			ns, nsPath = a.defaultNamespace, "spec.addons."+a.name
		}
		if other, ok := owner[ns]; ok {
			at(ENamespaceConflict, nsPath, "give each addon its own namespace",
				"namespace %q is also used by addon %q (spec.addons.%s)", ns, other, other)
			continue
		}
		owner[ns] = a.name
	}
	return ds
}
