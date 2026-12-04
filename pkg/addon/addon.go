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
	// Dependencies returns the addons this addon depends on for cfg.
	//
	// With a nil cfg it returns every dependency the addon can ever
	// declare; the registry validates this superset (unknown names,
	// cycles) at startup. For a non-nil cfg the result must be a subset
	// of it, with the same kind per name. It must be deterministic.
	Dependencies(cfg *v1alpha1.Platform) []Dependency
}
