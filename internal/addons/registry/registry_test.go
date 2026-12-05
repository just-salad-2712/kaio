package registry

import (
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/base"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// fake is a test addon whose dependencies may depend on configuration.
type fake struct {
	base.Addon // Render, Wiring
	name       string
	deps       []addon.Dependency
	dyn        func(*v1alpha1.Platform) []addon.Dependency
}

func (f fake) Meta() addon.Meta { return addon.Meta{Name: f.name, DefaultNamespace: f.name} }

func (f fake) Dependencies(cfg *v1alpha1.Platform) []addon.Dependency {
	if cfg != nil && f.dyn != nil {
		return f.dyn(cfg)
	}
	return f.deps
}

func hard(n string) addon.Dependency { return addon.Dependency{Name: n, Kind: addon.Hard} }
func soft(n string) addon.Dependency { return addon.Dependency{Name: n, Kind: addon.Soft} }

// AC1: a cycle or an unknown dependency fails registration with the path.
func TestNewRejectsInvalidGraphs(t *testing.T) {
	tests := []struct {
		name   string
		addons []addon.Addon
		want   string
		cycle  []string
	}{
		{"cycle", []addon.Addon{
			fake{name: "c", deps: []addon.Dependency{hard("a")}},
			fake{name: "a", deps: []addon.Dependency{soft("b")}},
			fake{name: "b", deps: []addon.Dependency{hard("c")}},
			fake{name: "d"},
		}, "addon dependency cycle: a -> b -> c -> a", []string{"a", "b", "c", "a"}},
		{"cycle reached from an acyclic prefix", []addon.Addon{
			fake{name: "a", deps: []addon.Dependency{hard("b")}},
			fake{name: "b", deps: []addon.Dependency{hard("c")}},
			fake{name: "c", deps: []addon.Dependency{hard("b")}},
		}, "b -> c -> b", []string{"b", "c", "b"}},
		{"self", []addon.Addon{fake{name: "a", deps: []addon.Dependency{soft("a")}}}, "a -> a", []string{"a", "a"}},
		{"unknown dependency", []addon.Addon{fake{name: "a", deps: []addon.Dependency{hard("istio")}}}, `depends on unknown addon "istio"`, nil},
		{"unknown kind", []addon.Addon{fake{name: "a", deps: []addon.Dependency{{Name: "b", Kind: "Maybe"}}}, fake{name: "b"}}, `unknown kind "Maybe"`, nil},
		{"duplicate dependency", []addon.Addon{fake{name: "a", deps: []addon.Dependency{hard("b"), soft("b")}}, fake{name: "b"}}, "twice", nil},
		{"duplicate name", []addon.Addon{fake{name: "a"}, fake{name: "a"}}, "registered twice", nil},
		{"bad name", []addon.Addon{fake{name: "Cert_Manager"}}, "DNS-1123", nil},
		{"nil", []addon.Addon{nil}, "nil", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for range 20 { // independent of registration order
				in := slices.Clone(tt.addons)
				rand.Shuffle(len(in), func(i, j int) { in[i], in[j] = in[j], in[i] })
				r, err := New(in...)
				if err == nil || r != nil {
					t.Fatalf("New() = %v, %v; want error", r, err)
				}
				if !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("error %q does not contain %q", err, tt.want)
				}
				var ce *CycleError
				if errors.As(err, &ce) != (tt.cycle != nil) || (ce != nil && !slices.Equal(ce.Path, tt.cycle)) {
					t.Fatalf("cycle error = %v, want path %v", ce, tt.cycle)
				}
			}
		})
	}
}

func TestBuiltinIsValid(t *testing.T) {
	r, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := r.Names(), []string{"cert-manager", "keda", "kyverno", "monitoring", "storage"}; !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	for _, n := range r.Names() {
		a, _ := r.Get(n)
		if m := a.Meta(); m.DefaultNamespace == "" || !strings.HasPrefix(m.DocsURL, "https://") {
			t.Errorf("%s: incomplete meta %+v", n, m)
		}
	}
}

// mvpOrder is the documented MVP apply order (spec 200 §4.2).
var mvpOrder = []string{"cert-manager", "keda", "kyverno", "storage", "monitoring"}

// AC2: the apply order is identical across runs and equals the MVP order.
func TestBuiltinOrderIsDeterministic(t *testing.T) {
	r, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &v1alpha1.Platform{}
	// Every subset of the MVP addons, enabled in random order.
	for mask := 0; mask < 1<<len(mvpOrder); mask++ {
		var enabled, want []string
		for i, n := range mvpOrder {
			if mask&(1<<i) != 0 {
				enabled, want = append(enabled, n), append(want, n)
			}
		}
		for range 100 {
			rand.Shuffle(len(enabled), func(i, j int) { enabled[i], enabled[j] = enabled[j], enabled[i] })
			got, err := r.Order(cfg, enabled)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("Order(%v) = %v, want %v", enabled, got, want)
			}
		}
	}
}

func TestOrder(t *testing.T) {
	r, err := New(
		fake{name: "z"},
		fake{name: "y", deps: []addon.Dependency{hard("z")}},
		fake{name: "b", deps: []addon.Dependency{soft("y"), hard("z")}},
		fake{name: "a"},
	)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		enabled, want []string
	}{
		{[]string{"a", "b", "y", "z"}, []string{"a", "z", "y", "b"}},
		{[]string{"b", "z"}, []string{"z", "b"}},
		{[]string{"b", "a"}, []string{"a", "b"}}, // disabled deps impose no order
		{nil, nil},
	}
	for _, tt := range tests {
		got, err := r.Order(nil, tt.enabled)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("Order(%v) = %v, want %v", tt.enabled, got, tt.want)
		}
	}
	if _, err := r.Order(nil, []string{"istio"}); err == nil || !strings.Contains(err.Error(), `unknown addon "istio"`) {
		t.Errorf("Order(unknown) error = %v", err)
	}
}

func TestMissing(t *testing.T) {
	needsMon := func(p *v1alpha1.Platform) []addon.Dependency {
		if p.Spec.Profile == v1alpha1.ProfileProduction {
			return []addon.Dependency{hard("monitoring")}
		}
		return nil
	}
	r, err := New(
		fake{name: "monitoring"},
		fake{name: "keda", deps: []addon.Dependency{hard("monitoring")}, dyn: needsMon},
		fake{name: "kyverno", deps: []addon.Dependency{soft("monitoring")}},
	)
	if err != nil {
		t.Fatal(err)
	}
	prod := &v1alpha1.Platform{Spec: v1alpha1.PlatformSpec{Profile: v1alpha1.ProfileProduction}}
	dev := &v1alpha1.Platform{Spec: v1alpha1.PlatformSpec{Profile: v1alpha1.ProfileDev}}
	tests := []struct {
		name    string
		cfg     *v1alpha1.Platform
		enabled []string
		want    []Missing
	}{
		{"hard missing", prod, []string{"keda", "kyverno"}, []Missing{{Addon: "keda", Dependency: "monitoring"}}},
		{"hard present", prod, []string{"keda", "monitoring"}, nil},
		{"soft missing is fine", prod, []string{"kyverno"}, nil},
		{"config drops the edge", dev, []string{"keda"}, nil},
	}
	for _, tt := range tests {
		got, err := r.Missing(tt.cfg, tt.enabled)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: Missing() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestConfigDependenciesMustBeDeclared(t *testing.T) {
	r, err := New(
		fake{name: "a", deps: []addon.Dependency{soft("b")}, dyn: func(*v1alpha1.Platform) []addon.Dependency {
			return []addon.Dependency{hard("b")} // kind differs from registration
		}},
		fake{name: "b"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Missing(&v1alpha1.Platform{}, []string{"a"}); err == nil || !strings.Contains(err.Error(), "not declared at registration") {
		t.Fatalf("Missing() error = %v", err)
	}
	if _, err := r.Order(&v1alpha1.Platform{}, []string{"a", "b"}); err == nil {
		t.Fatal("Order() accepted an undeclared dependency")
	}
}

// 210-AC3 (layers): sync-waves follow the DAG.
func TestBuiltinLayers(t *testing.T) {
	t.Parallel()
	r, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Layers(&v1alpha1.Platform{}, mvpOrder)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"cert-manager": 0, "storage": 0, "keda": 1, "kyverno": 1, "monitoring": 1}
	if !maps.Equal(got, want) {
		t.Fatalf("Layers = %v", got)
	}
	// Without cert-manager, keda has no enabled dependency.
	if got, _ := r.Layers(&v1alpha1.Platform{}, []string{"keda"}); got["keda"] != 0 {
		t.Fatalf("keda alone: %v", got)
	}
}
