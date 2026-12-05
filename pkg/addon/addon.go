// Package addon defines the contract between the KAIO engine and an addon
// (spec 200 §4.1). Addons describe; the engine acts.
//
// This package grows with the engine milestones: Meta, Dependencies and
// ReadClient land with the registry (M3); Render, Wiring, Readiness and Doctor land with the
// Helm executor and the built-in addons.
package addon

import (
	"context"
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

// Meta is static information about an addon.
type Meta struct {
	// Name is the key under spec.addons, a DNS-1123 label.
	Name string
	// DefaultNamespace is used when spec.addons.<name>.namespace is unset.
	DefaultNamespace string
	// DocsURL points at the upstream project documentation.
	DocsURL string
}

// DependencyKind says how strongly an addon depends on another (spec 200 §4.2).
type DependencyKind string

// Dependency kinds.
const (
	// Hard: the dependency must be installed and Ready first. A disabled
	// Hard dependency is a validation error (E_DEPENDENCY_MISSING).
	Hard DependencyKind = "Hard"
	// Soft: ordering and wiring only. A disabled Soft dependency is ignored
	// and its wiring is skipped.
	Soft DependencyKind = "Soft"
)

// Dependency is an edge from an addon to the addon it depends on.
type Dependency struct {
	Name string
	Kind DependencyKind
}

func (d Dependency) String() string { return fmt.Sprintf("%s(%s)", d.Name, d.Kind) }

// ReadClient is the only cluster access an addon gets (spec 200 §4.1): get,
// list and watch, with no write methods. It refuses Secret objects of any
// version, typed, unstructured or metadata-only, at the client layer.
type ReadClient interface {
	Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error
	List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error
	Watch(ctx context.Context, list client.ObjectList, opts ...client.ListOption) (watch.Interface, error)
}

// Addon is implemented by every built-in addon.
type Addon interface {
	// Meta returns static information. It must not depend on configuration.
	Meta() Meta
	// Render returns the Helm releases of the addon. Pure: no cluster or
	// network access, deterministic for the same input (spec 200 AC4).
	Render(ctx context.Context, in RenderInput) ([]HelmRelease, error)
	// Wiring returns the cross-addon objects this addon owns, applied in the
	// wiring phase with server-side apply. Pure, like Render.
	Wiring(ctx context.Context, in WiringInput) ([]*unstructured.Unstructured, error)
	// Dependencies returns the addons this addon depends on for cfg.
	//
	// With a nil cfg it returns every dependency the addon can ever
	// declare; the registry validates this superset (unknown names,
	// cycles) at startup. For a non-nil cfg the result must be a subset
	// of it, with the same kind per name. It must be deterministic.
	Dependencies(cfg *v1alpha1.Platform) []Dependency
}

// EarlyWirer is implemented by addons whose wiring includes objects of
// built-in APIs that later addons need while they install (e.g. a default
// StorageClass for monitoring's PVCs). The engine applies them right
// after the addon's releases, and again in the wiring phase. Pure, like
// Wiring; the objects must not appear in Wiring too.
type EarlyWirer interface {
	EarlyWiring(ctx context.Context, in WiringInput) ([]*unstructured.Unstructured, error)
}

// ChartRef is a pinned chart artifact from the compatibility matrix.
type ChartRef struct {
	Name    string `json:"name"`
	Repo    string `json:"repo"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}

// RenderInput is the effective configuration of one enabled addon.
type RenderInput struct {
	// Config is the validated configuration (read-only), for addons whose
	// charts depend on typed fields.
	Config    *v1alpha1.Platform
	Platform  string
	Namespace string
	// Charts in matrix order; the first is the addon's main chart.
	Charts []ChartRef
	// Values are the merged Helm values (spec 100 §4.3).
	Values map[string]any
	// Facts are read-only observations of the target cluster; empty for
	// offline renders.
	Facts ClusterFacts
}

// ClusterFacts are read-only observations of the target cluster that change
// what an addon renders, e.g. a CSI driver installed by someone else
// (spec 230 §4.1). Render stays pure: facts are inputs, gathered by the
// caller with the read-only client.
type ClusterFacts struct {
	// ForeignCSIDrivers are the CSIDriver names present in the cluster that
	// KAIO did not install for this platform, sorted.
	ForeignCSIDrivers []string `json:"foreignCSIDrivers,omitempty"`
}

// HasForeignCSIDriver reports whether a CSIDriver name was installed by
// someone other than KAIO.
func (f ClusterFacts) HasForeignCSIDriver(name string) bool {
	return slices.Contains(f.ForeignCSIDrivers, name)
}

// Noter is implemented by addons that explain render decisions taken from
// cluster facts; notes are shown in the plan.
type Noter interface {
	Notes(ctx context.Context, in RenderInput) []string
}

// HelmRelease is one Helm release to install.
type HelmRelease struct {
	Name      string         `json:"name"`
	Namespace string         `json:"namespace"`
	Chart     ChartRef       `json:"chart"`
	Values    map[string]any `json:"values"`
	// Images maps every image reference the chart renders (registry/repo:tag)
	// to the reference KAIO deploys (by digest, under the image mirror).
	// Set by the engine from the compatibility matrix; addons leave it empty.
	Images map[string]string `json:"images,omitempty"`
}

// WiringInput describes the whole platform for wiring decisions.
type WiringInput struct {
	Config *v1alpha1.Platform
	// Enabled and Namespaces are keyed by addon name.
	Enabled    map[string]bool
	Namespaces map[string]string
}
