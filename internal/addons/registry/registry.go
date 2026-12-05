// Package registry holds the built-in addons and their dependency graph
// (spec 200 §4.1, §4.2). Registration validates the whole graph; apply
// order is a topological sort with ties broken by addon name.
package registry

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

var dns1123Label = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// CycleError reports a dependency cycle. Path starts and ends with the
// same addon, e.g. [a b c a].
type CycleError struct {
	Path []string
}

func (e *CycleError) Error() string {
	return "addon dependency cycle: " + strings.Join(e.Path, " -> ")
}

// Registry is an immutable set of addons with a validated dependency graph.
type Registry struct {
	byName map[string]addon.Addon
	names  []string                                   // sorted
	static map[string]map[string]addon.DependencyKind // superset of edges, per addon
}

// New registers addons and validates the graph: names are unique DNS-1123
// labels, every dependency names a registered addon with a known kind, no
// addon depends on itself and there is no cycle. The result does not depend
// on the order of addons.
func New(addons ...addon.Addon) (*Registry, error) {
	r := &Registry{byName: map[string]addon.Addon{}, static: map[string]map[string]addon.DependencyKind{}}
	for i, a := range addons {
		if a == nil {
			return nil, fmt.Errorf("addon #%d is nil", i)
		}
		name := a.Meta().Name
		if !dns1123Label.MatchString(name) {
			return nil, fmt.Errorf("addon name %q is not a DNS-1123 label", name)
		}
		if _, dup := r.byName[name]; dup {
			return nil, fmt.Errorf("addon %q registered twice", name)
		}
		r.byName[name] = a
		r.names = append(r.names, name)
	}
	slices.Sort(r.names)

	for _, name := range r.names {
		edges := map[string]addon.DependencyKind{}
		for _, d := range r.byName[name].Dependencies(nil) {
			switch {
			case d.Kind != addon.Hard && d.Kind != addon.Soft:
				return nil, fmt.Errorf("addon %q: dependency %q has unknown kind %q", name, d.Name, d.Kind)
			case d.Name == name:
				return nil, &CycleError{Path: []string{name, name}}
			case r.byName[d.Name] == nil:
				return nil, fmt.Errorf("addon %q depends on unknown addon %q", name, d.Name)
			}
			if _, dup := edges[d.Name]; dup {
				return nil, fmt.Errorf("addon %q declares dependency %q twice", name, d.Name)
			}
			edges[d.Name] = d.Kind
		}
		r.static[name] = edges
	}
	if c := r.findCycle(); c != nil {
		return nil, c
	}
	return r, nil
}

// findCycle runs a depth-first search in name order, so the reported
// cycle is the same on every run.
func (r *Registry) findCycle() *CycleError {
	const (
		unvisited = iota
		active
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(string) *CycleError
	visit = func(n string) *CycleError {
		state[n] = active
		stack = append(stack, n)
		for _, d := range sortedKeys(r.static[n]) {
			switch state[d] {
			case active:
				i := slices.Index(stack, d)
				return &CycleError{Path: append(slices.Clone(stack[i:]), d)}
			case unvisited:
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = done
		return nil
	}
	for _, n := range r.names {
		if state[n] == unvisited {
			if c := visit(n); c != nil {
				return c
			}
		}
	}
	return nil
}

// Names returns the registered addon names, sorted.
func (r *Registry) Names() []string { return slices.Clone(r.names) }

// Get returns the addon registered under name.
func (r *Registry) Get(name string) (addon.Addon, bool) {
	a, ok := r.byName[name]
	return a, ok
}

// Missing is a Hard dependency of an enabled addon that is not enabled.
type Missing struct {
	Addon      string
	Dependency string
}

// Missing returns the Hard dependencies of enabled addons that are not
// enabled themselves, sorted by addon then dependency (spec 200 §4.2).
func (r *Registry) Missing(cfg *v1alpha1.Platform, enabled []string) ([]Missing, error) {
	on, deps, err := r.resolve(cfg, enabled)
	if err != nil {
		return nil, err
	}
	var out []Missing
	for _, n := range r.names {
		if !on[n] {
			continue
		}
		for _, d := range deps[n] {
			if d.Kind == addon.Hard && !on[d.Name] {
				out = append(out, Missing{Addon: n, Dependency: d.Name})
			}
		}
	}
	return out, nil
}

// Order returns the enabled addons in apply order: dependencies first, ties
// broken by name. Edges to disabled addons are ignored (a disabled Hard
// dependency is reported by Missing).
func (r *Registry) Order(cfg *v1alpha1.Platform, enabled []string) ([]string, error) {
	on, deps, err := r.resolve(cfg, enabled)
	if err != nil {
		return nil, err
	}
	indegree := map[string]int{}
	dependents := map[string][]string{}
	for _, n := range r.names {
		if !on[n] {
			continue
		}
		indegree[n] = 0
		for _, d := range deps[n] {
			if on[d.Name] {
				indegree[n]++
				dependents[d.Name] = append(dependents[d.Name], n)
			}
		}
	}
	var ready, order []string
	for _, n := range r.names {
		if on[n] && indegree[n] == 0 {
			ready = append(ready, n)
		}
	}
	for len(ready) > 0 {
		slices.Sort(ready)
		n := ready[0]
		ready = ready[1:]
		order = append(order, n)
		for _, m := range dependents[n] {
			if indegree[m]--; indegree[m] == 0 {
				ready = append(ready, m)
			}
		}
	}
	if len(order) != len(indegree) {
		// Unreachable: config edges are a subset of the acyclic static graph.
		return nil, errors.New("addon dependency cycle in configuration")
	}
	return order, nil
}

// Layers returns the DAG layer of each enabled addon: 0 without enabled
// dependencies, else one more than its deepest enabled dependency. GitOps
// sync-waves are layer × 10 (spec 210 §4.3).
func (r *Registry) Layers(cfg *v1alpha1.Platform, enabled []string) (map[string]int, error) {
	order, err := r.Order(cfg, enabled)
	if err != nil {
		return nil, err
	}
	on, deps, err := r.resolve(cfg, enabled)
	if err != nil {
		return nil, err
	}
	layers := map[string]int{}
	for _, n := range order { // dependencies come first
		l := 0
		for _, d := range deps[n] {
			if on[d.Name] {
				l = max(l, layers[d.Name]+1)
			}
		}
		layers[n] = l
	}
	return layers, nil
}

// resolve returns the enabled set and the configuration's dependencies of
// each enabled addon, checking them against the registered superset.
func (r *Registry) resolve(cfg *v1alpha1.Platform, enabled []string) (map[string]bool, map[string][]addon.Dependency, error) {
	on := map[string]bool{}
	for _, n := range enabled {
		if r.byName[n] == nil {
			return nil, nil, fmt.Errorf("unknown addon %q", n)
		}
		on[n] = true
	}
	deps := map[string][]addon.Dependency{}
	for n := range on {
		ds := r.byName[n].Dependencies(cfg)
		for _, d := range ds {
			if k, ok := r.static[n][d.Name]; !ok || k != d.Kind {
				return nil, nil, fmt.Errorf("addon %q: dependency %s was not declared at registration", n, d)
			}
		}
		deps[n] = ds
	}
	return on, deps, nil
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}
