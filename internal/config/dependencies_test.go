package config

import (
	"testing"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

type fakeAddon struct {
	base.Addon // Render, Wiring
	name       string
	deps       []addon.Dependency
}

func (f fakeAddon) Meta() addon.Meta                                   { return addon.Meta{Name: f.name} }
func (f fakeAddon) Dependencies(*v1alpha1.Platform) []addon.Dependency { return f.deps }

// 200-AC3: a disabled Hard dependency yields E_DEPENDENCY_MISSING.
func TestDependencyChecks(t *testing.T) {
	t.Parallel()
	reg, err := registry.New(
		fakeAddon{name: "cert-manager"},
		fakeAddon{name: "monitoring"},
		fakeAddon{name: "keda", deps: []addon.Dependency{{Name: "monitoring", Kind: addon.Hard}}},
		fakeAddon{name: "kyverno", deps: []addon.Dependency{{Name: "cert-manager", Kind: addon.Soft}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"hard dependency absent", "  addons:\n    keda: {enabled: true}\n",
			[]want{{code: EDependencyMissing, path: "spec.addons.keda", line: 7, col: 11, msgContain: "requires addon monitoring"}}},
		{"hard dependency disabled", "  addons:\n    monitoring: {enabled: false}\n    keda: {enabled: true}\n",
			[]want{{code: EDependencyMissing, path: "spec.addons.keda", msgContain: "enable spec.addons.monitoring"}}},
		{"hard dependency enabled", "  addons:\n    monitoring: {enabled: true}\n    keda: {enabled: true}\n", nil},
		{"dependent disabled", "  addons:\n    keda: {enabled: false}\n", nil},
		{"soft dependency disabled", "  addons:\n    kyverno: {enabled: true}\n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc, ds := decode([]byte(header + "spec:\n" + tc.spec))
			if len(ds) != 0 {
				t.Fatalf("decode: %s", dump(ds))
			}
			got := dependencyChecks(doc, reg)
			got.finalize()
			check(t, got, tc.wants)
			for _, d := range got {
				if d.Severity != SeverityError {
					t.Errorf("%s severity = %s", d.Code, d.Severity)
				}
			}
		})
	}
}

func TestDependencyChecksInternalError(t *testing.T) {
	t.Parallel()
	reg, err := registry.New(fakeAddon{name: "monitoring"}) // keda not registered
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := decode([]byte(header + "spec:\n  addons:\n    keda: {enabled: true}\n"))
	check(t, dependencyChecks(doc, reg), []want{{code: EInternal, msgContain: "KAIO bug"}})
}

// The built-in MVP graph has no Hard dependencies: any combination of
// enabled addons validates.
func TestBuiltinDependencies(t *testing.T) {
	t.Parallel()
	const spec = "  addons:\n    keda: {enabled: true}\n    kyverno: {enabled: true}\n    cert-manager: {enabled: false}\n"
	check(t, Validate([]byte(header+"spec:\n"+spec), Options{}).Diagnostics, nil)
}

// The config-level addon table and the registry describe the same addons.
func TestAddonDefsMatchRegistry(t *testing.T) {
	t.Parallel()
	reg, err := registry.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	names := reg.Names()
	if len(names) != len(builtinAddons) {
		t.Fatalf("registry has %v, config has %d addons", names, len(builtinAddons))
	}
	for i, d := range builtinAddons {
		a, ok := reg.Get(d.name)
		if !ok || names[i] != d.name {
			t.Fatalf("config addon %d %q not at the same position in the registry %v", i, d.name, names)
		}
		if ns := a.Meta().DefaultNamespace; ns != d.defaultNamespace {
			t.Errorf("%s: default namespace %q in config, %q in registry", d.name, d.defaultNamespace, ns)
		}
	}
}
