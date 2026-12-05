// Package engine computes and applies the desired addon platform
// (spec 200 §4.3): render → diff (plan) → apply → wire → verify.
package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/addons/server"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/images"
	"github.com/just-salad-2712/kaio/pkg/addon"
)

// Labels set on every object KAIO creates (spec 200 §4.4).
const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelPlatform  = "kaio.io/platform"
	LabelAddon     = "kaio.io/addon"
	ManagedBy      = "kaio"
	// FieldManager is the server-side apply field manager.
	FieldManager = "kaio"
)

// Desired is the rendered platform: releases in apply order and wiring.
type Desired struct {
	Platform string         `json:"platform"`
	Addons   []DesiredAddon `json:"addons"`
	// Wiring objects in apply order (addon order, then kind/namespace/name).
	Wiring []*unstructured.Unstructured `json:"wiring"`
	// WiringHash covers every wiring object.
	WiringHash string `json:"wiringHash"`
	// Early holds, per addon, the wiring objects applied right after the
	// addon's releases (addon.EarlyWirer); they are also part of Wiring.
	Early map[string][]*unstructured.Unstructured `json:"-"`
}

// DesiredAddon is one enabled addon.
type DesiredAddon struct {
	Name      string           `json:"name"`
	Version   string           `json:"version"`
	Namespace string           `json:"namespace"`
	Releases  []DesiredRelease `json:"releases"`
	// Notes explain render decisions taken from cluster facts.
	Notes []string `json:"notes,omitempty"`
}

// DesiredRelease is a Helm release with the hash of its inputs (chart
// digest and values). Equal hashes mean no change (spec 200 §4.4).
type DesiredRelease struct {
	addon.HelmRelease
	Hash string `json:"hash"`
}

// Render computes the desired platform from a validated configuration and
// the cluster facts gathered by the caller (zero for offline renders).
// It is pure: no cluster or network access (spec 200 AC4).
func Render(ctx context.Context, reg *registry.Registry, cfg *v1alpha1.Platform, eff *config.Effective, facts addon.ClusterFacts) (*Desired, error) {
	var enabled []string
	on := map[string]bool{}
	namespaces := map[string]string{}
	for name, a := range eff.Spec.Addons {
		namespaces[name] = a.Namespace
		if a.Enabled {
			enabled = append(enabled, name)
			on[name] = true
		}
	}
	order, err := reg.Order(cfg, enabled)
	if err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	d := &Desired{Platform: eff.Metadata.Name}
	var mirrors v1alpha1.RegistrySpec
	if cfg.Spec.Registry != nil {
		mirrors = *cfg.Spec.Registry
	}
	wiringIn := addon.WiringInput{Config: cfg, Enabled: on, Namespaces: namespaces}
	for _, name := range order {
		a, _ := reg.Get(name)
		ea := eff.Spec.Addons[name]
		in := addon.RenderInput{Config: cfg, Platform: d.Platform, Namespace: ea.Namespace, Values: ea.Values, Facts: facts}
		for _, c := range ea.Charts {
			in.Charts = append(in.Charts, addon.ChartRef{Name: c.Name, Repo: c.Repo, Version: c.Version, Digest: c.Digest})
		}
		rels, err := a.Render(ctx, in)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", name, err)
		}
		da := DesiredAddon{Name: name, Version: ea.Version, Namespace: ea.Namespace}
		if n, ok := a.(addon.Noter); ok {
			da.Notes = n.Notes(ctx, in)
		}
		pins := imagePins(ea.Images, mirrors.ImageMirror)
		for _, r := range rels {
			r.Images = pins
			// Charts embedded in the binary are never fetched from a mirror.
			if mirrors.ChartMirror != "" && !strings.HasPrefix(r.Chart.Repo, artifact.EmbeddedScheme) {
				r.Chart.Repo = mirrors.ChartMirror
			}
			dr, err := desiredRelease(r)
			if err != nil {
				return nil, fmt.Errorf("render %s: %w", name, err)
			}
			da.Releases = append(da.Releases, dr)
		}
		d.Addons = append(d.Addons, da)

		objs, err := a.Wiring(ctx, wiringIn)
		if err != nil {
			return nil, fmt.Errorf("wiring %s: %w", name, err)
		}
		if ew, ok := a.(addon.EarlyWirer); ok {
			early, err := ew.EarlyWiring(ctx, wiringIn)
			if err != nil {
				return nil, fmt.Errorf("wiring %s: %w", name, err)
			}
			slices.SortStableFunc(early, compareObjects)
			if len(early) > 0 {
				if d.Early == nil {
					d.Early = map[string][]*unstructured.Unstructured{}
				}
				d.Early[name] = early
			}
			objs = append(early, objs...)
		}
		slices.SortStableFunc(objs, compareObjects)
		d.addWiring(name, objs)
	}
	// The built-in server is installed last: it reads every addon and its
	// chart may request a certificate from cert-manager (ADR-0018).
	if server.Enabled(eff) {
		r, err := server.Render(cfg, eff)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", server.Name, err)
		}
		dr, err := desiredRelease(r)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", server.Name, err)
		}
		d.Addons = append(d.Addons, DesiredAddon{Name: server.Name, Version: r.Chart.Version, Namespace: r.Namespace, Releases: []DesiredRelease{dr}})
	}
	if d.WiringHash, err = hashJSON(d.Wiring); err != nil {
		return nil, fmt.Errorf("render: %w", err)
	}
	return d, nil
}

// addWiring labels objs as wiring of the named addon and appends them.
func (d *Desired) addWiring(name string, objs []*unstructured.Unstructured) {
	for _, o := range objs {
		labels := o.GetLabels()
		if labels == nil {
			labels = map[string]string{}
		}
		labels[LabelManagedBy] = ManagedBy
		labels[LabelPlatform] = d.Platform
		labels[LabelAddon] = name
		o.SetLabels(labels)
		d.Wiring = append(d.Wiring, o)
	}
}

// desiredRelease hashes the inputs of r (spec 200 §4.4).
func desiredRelease(r addon.HelmRelease) (DesiredRelease, error) {
	h, err := hashJSON(struct {
		Chart  addon.ChartRef
		NS     string
		Values map[string]any
		Images map[string]string `json:",omitempty"`
	}{r.Chart, r.Namespace, r.Values, r.Images})
	if err != nil {
		return DesiredRelease{}, err
	}
	return DesiredRelease{HelmRelease: r, Hash: h}, nil
}

// imagePins maps each matrix image to its digest reference, under mirror
// when set (spec 200 §4.6).
func imagePins(imgs []compat.Image, mirror string) map[string]string {
	if len(imgs) == 0 {
		return nil
	}
	m := make(map[string]string, len(imgs))
	for _, im := range imgs {
		m[im.Ref] = images.Pinned(im.Ref, im.Digest, mirror)
	}
	return m
}

func compareObjects(a, b *unstructured.Unstructured) int {
	return cmp.Or(
		cmp.Compare(a.GetKind(), b.GetKind()),
		cmp.Compare(a.GetNamespace(), b.GetNamespace()),
		cmp.Compare(a.GetName(), b.GetName()),
	)
}

// hashJSON hashes the canonical JSON of v (encoding/json sorts map keys).
func hashJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("hash: %w", err)
	}
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:]), nil
}
