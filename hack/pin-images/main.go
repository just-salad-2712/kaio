// Command pin-images fills the `images` of every compatibility-matrix entry
// (spec 200 §4.6): it renders each addon version offline with all addons
// enabled and the production profile, collects every image reference the
// charts deploy, and resolves each tag to the digest its registry serves
// (an index digest for multi-arch images). It needs network access and is
// a maintainer tool, run when a matrix entry is added or changed; review
// the resulting diff like any other dependency bump.
//
//	go run ./hack/pin-images            # print the pins
//	go run ./hack/pin-images -w         # rewrite internal/compat/matrix.yaml
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
	"github.com/just-salad-2712/kaio/internal/artifact"
	"github.com/just-salad-2712/kaio/internal/compat"
	"github.com/just-salad-2712/kaio/internal/config"
	"github.com/just-salad-2712/kaio/internal/engine"
	"github.com/just-salad-2712/kaio/internal/helm"
	"github.com/just-salad-2712/kaio/internal/images"
)

func main() {
	path := flag.String("matrix", "internal/compat/matrix.yaml", "matrix file")
	write := flag.Bool("w", false, "write the pins into the matrix file")
	cache := flag.String("cache", filepath.Join(os.TempDir(), "kaio-charts"), "chart cache directory")
	flag.Parse()
	if err := run(context.Background(), *path, *cache, *write); err != nil {
		fmt.Fprintln(os.Stderr, "pin-images:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, path, cache string, write bool) error {
	data, err := os.ReadFile(path) //nolint:gosec // maintainer tool reading the matrix path it was given
	if err != nil {
		return fmt.Errorf("read matrix: %w", err)
	}
	m, err := compat.ParseDraft(data)
	if err != nil {
		return err
	}
	reg, err := registry.Builtin()
	if err != nil {
		return err
	}
	pinner := &pinner{
		fetch:  &artifact.Fetcher{CacheDir: cache},
		client: &http.Client{Timeout: time.Minute},
		digest: map[string]string{},
	}
	pins := map[string][]compat.Image{} // addon@version
	names := make([]string, 0, len(m.Addons))
	for n := range m.Addons {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		for _, e := range m.Addons[n].Versions {
			imgs, err := pinner.entry(ctx, m, reg, n, e)
			if err != nil {
				return fmt.Errorf("%s@%s: %w", n, e.Version, err)
			}
			pins[n+"@"+e.Version] = imgs
			fmt.Printf("%s@%s\n", n, e.Version)
			for _, im := range imgs {
				fmt.Printf("  %s %s\n", im.Ref, im.Digest)
			}
		}
	}
	if !write {
		return nil
	}
	out, err := setImages(data, pins)
	if err != nil {
		return err
	}
	if _, err := compat.Parse(out); err != nil {
		return fmt.Errorf("rewritten matrix is invalid: %w", err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil { //nolint:gosec // the matrix is a public, checked-in file
		return fmt.Errorf("write matrix: %w", err)
	}
	return nil
}

type pinner struct {
	fetch  *artifact.Fetcher
	client *http.Client
	digest map[string]string // ref → digest, shared across entries
}

// variants are extra settings, per addon, that together deploy every chart
// of the addon (e.g. one per storage provider). Each is rendered.
var variants = map[string][]string{
	"storage": {
		"provider: aws-ebs, awsEBS: {serviceAccountRoleARN: 'arn:aws:iam::111122223333:role/ebs-csi'}, classes: [{name: gp3}], autoscale: {enabled: true, maxSize: 500Gi, classes: [gp3]}",
		"provider: local-path",
	},
}

// entry renders addon n at version e with every addon enabled, once per
// variant, and returns the pinned images of its releases.
func (p *pinner) entry(ctx context.Context, m *compat.Matrix, reg *registry.Registry, n string, e compat.Entry) ([]compat.Image, error) {
	vs := variants[n]
	if len(vs) == 0 {
		vs = []string{""}
	}
	refs := map[string]bool{}
	for _, v := range vs {
		if err := p.render(ctx, m, reg, n, e, v, refs); err != nil {
			return nil, err
		}
	}
	return p.pin(ctx, refs)
}

func (p *pinner) render(ctx context.Context, m *compat.Matrix, reg *registry.Registry, n string, e compat.Entry, variant string, refs map[string]bool) error {
	kube := m.KubernetesRange(e).Max
	var cfg strings.Builder
	cfg.WriteString("apiVersion: kaio.io/v1alpha1\nkind: Platform\nmetadata: {name: demo-cluster}\nspec:\n  profile: production\n  addons:\n")
	for name := range m.Addons {
		fmt.Fprintf(&cfg, "    %s: {enabled: true", name)
		if name == n {
			fmt.Fprintf(&cfg, ", version: %q", e.Version)
			if variant != "" {
				cfg.WriteString(", " + variant)
			}
		}
		cfg.WriteString("}\n")
	}
	dir, err := os.MkdirTemp("", "pin-images")
	if err != nil {
		return fmt.Errorf("temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "kaio.yaml")
	if err := os.WriteFile(file, []byte(cfg.String()), 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	res := config.LoadFile(file, config.Options{Matrix: m, ClusterVersion: kube})
	if res.Diagnostics.Errors() > 0 || res.Effective == nil {
		return fmt.Errorf("config: %v", res.Diagnostics)
	}
	d, err := engine.Render(ctx, reg, res.Platform, res.Effective)
	if err != nil {
		return err
	}
	before := len(refs)
	for _, a := range d.Addons {
		if a.Name != n {
			continue
		}
		for _, r := range a.Releases {
			r.Images = nil
			chart, err := p.fetch.Fetch(ctx, compat.Chart(r.Chart))
			if err != nil {
				return err
			}
			manifest, err := helm.RenderOffline(ctx, r.HelmRelease, chart, kube)
			if err != nil {
				return err
			}
			objs, err := helm.Decode([]byte(manifest))
			if err != nil {
				return err
			}
			for _, ref := range images.Find(objs, []byte(manifest)) {
				refs[ref] = true
			}
		}
	}
	if len(refs) == before {
		return fmt.Errorf("variant %q rendered no new images", variant)
	}
	return nil
}

func (p *pinner) pin(ctx context.Context, refs map[string]bool) ([]compat.Image, error) {
	out := make([]compat.Image, 0, len(refs))
	for ref := range refs {
		if _, _, tag := images.Split(ref); tag == "" {
			return nil, fmt.Errorf("chart renders %q, which has no tag to pin", ref)
		}
		if _, dg, ok := strings.Cut(ref, "@"); ok {
			// The chart pins it already; keep it so a mirror still applies.
			out = append(out, compat.Image{Ref: ref, Digest: dg})
			continue
		}
		dg, ok := p.digest[ref]
		if !ok {
			var err error
			for attempt := 1; ; attempt++ {
				dg, err = images.Resolve(ctx, p.client, ref)
				if err == nil || attempt == 6 || !strings.Contains(err.Error(), "429") {
					break
				}
				time.Sleep(time.Duration(attempt*attempt) * 5 * time.Second) // registry rate limit
			}
			if err != nil {
				return nil, err
			}
			p.digest[ref] = dg
		}
		out = append(out, compat.Image{Ref: ref, Digest: dg})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// setImages replaces the images list of every version entry in the matrix
// YAML, keeping comments and the order of keys.
func setImages(data []byte, pins map[string][]compat.Image) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse matrix: %w", err)
	}
	addons := child(doc.Content[0], "addons")
	if addons == nil {
		return nil, errors.New("matrix has no addons")
	}
	for i := 0; i+1 < len(addons.Content); i += 2 {
		name := addons.Content[i].Value
		versions := child(addons.Content[i+1], "versions")
		if versions == nil {
			continue
		}
		for _, v := range versions.Content {
			imgs := pins[name+"@"+child(v, "version").Value]
			list := &yaml.Node{Kind: yaml.SequenceNode}
			for _, im := range imgs {
				list.Content = append(list.Content, &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Value: "ref"}, {Kind: yaml.ScalarNode, Value: im.Ref},
					{Kind: yaml.ScalarNode, Value: "digest"}, {Kind: yaml.ScalarNode, Value: im.Digest},
				}})
			}
			if old := child(v, "images"); old != nil {
				*old = *list
				continue
			}
			v.Content = append(v.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "images"}, list)
		}
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode matrix: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode matrix: %w", err)
	}
	return b.Bytes(), nil
}

func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
