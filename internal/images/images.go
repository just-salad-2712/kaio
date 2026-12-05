// Package images pins container image references to digests and rewrites
// them to a mirror (spec 200 §4.6, AC11).
package images

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Split returns the registry host, repository path and tag of ref. Docker
// Hub references without a host get "docker.io"; a missing tag is "".
func Split(ref string) (host, path, tag string) {
	name := ref
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	host, path, ok := strings.Cut(name, "/")
	if !ok || !strings.ContainsAny(host, ".:") && host != "localhost" {
		host, path = "docker.io", name
		if !strings.Contains(path, "/") {
			path = "library/" + path
		}
	}
	return host, path, tag
}

// Pinned returns ref by digest, under mirror when set: the registry host is
// replaced by the mirror prefix and the repository path is kept.
func Pinned(ref, digest, mirror string) string {
	host, path, _ := Split(ref)
	if mirror != "" {
		return strings.TrimSuffix(mirror, "/") + "/" + path + "@" + digest
	}
	return host + "/" + path + "@" + digest
}

// boundary characters around a reference in a manifest: YAML quoting,
// whitespace, flag prefixes (--x=ref) and list separators.
const boundary = `(^|[\s"'=,\[])`

// Rewrite replaces every pinned tag reference in manifest by its pinned
// form. Longer references are replaced first so that a prefix never
// matches inside a longer reference.
func Rewrite(manifest []byte, pins map[string]string) []byte {
	refs := make([]string, 0, len(pins))
	for r := range pins {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool {
		return len(refs[i]) > len(refs[j]) || len(refs[i]) == len(refs[j]) && refs[i] < refs[j]
	})
	for _, r := range refs {
		re := regexp.MustCompile(boundary + regexp.QuoteMeta(r) + `($|[\s"',\]])`)
		manifest = re.ReplaceAll(manifest, []byte("${1}"+pins[r]+"${2}"))
	}
	return manifest
}

// Unpinned returns the image references of objs, found in any field named
// "image", that are not referenced by digest. A Prometheus CR's spec.image
// and container images are covered alike.
func Unpinned(objs []*unstructured.Unstructured) []string {
	seen := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, x := range t {
				if s, ok := x.(string); ok && k == "image" && s != "" && !strings.Contains(s, "@sha256:") {
					seen[s] = true
				}
				walk(x)
			}
		case []any:
			for _, x := range t {
				walk(x)
			}
		}
	}
	for _, o := range objs {
		walk(o.Object)
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

const refPattern = `[a-z0-9.-]+\.[a-z]{2,}(?::[0-9]+)?/[a-z0-9._/-]+:[A-Za-z0-9._-]+(?:@sha256:[0-9a-f]{64})?`

// textRefs find registry references outside "image" fields: flag values
// (--x=ref), list items holding only a reference (args), and "image:"
// lines inside string data such as a ConfigMap holding a Pod template.
var textRefs = []*regexp.Regexp{
	regexp.MustCompile(`=(` + refPattern + `)`),
	regexp.MustCompile(`(?m)^\s*-\s+["']?(` + refPattern + `)["']?\s*$`),
	regexp.MustCompile(`(?m)^\s*(?:-\s+)?image:\s*["']?(` + refPattern + `)["']?\s*$`),
}

// Find lists the image references a rendered manifest deploys: every
// "image" field plus the registry references of textRefs, e.g. the
// Prometheus config reloader flag or a helper Pod template in a ConfigMap.
func Find(objs []*unstructured.Unstructured, manifest []byte) []string {
	set := map[string]bool{}
	for _, o := range objs {
		var walk func(v any)
		walk = func(v any) {
			switch t := v.(type) {
			case map[string]any:
				for k, x := range t {
					if s, ok := x.(string); ok && k == "image" && s != "" {
						set[s] = true
					}
					walk(x)
				}
			case []any:
				for _, x := range t {
					walk(x)
				}
			}
		}
		walk(o.Object)
	}
	for _, re := range textRefs {
		for _, m := range re.FindAllSubmatch(manifest, -1) {
			set[string(m[1])] = true
		}
	}
	out := make([]string, 0, len(set))
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// UnpinnedError lists references a release would deploy without a digest.
type UnpinnedError struct{ Refs []string }

func (e *UnpinnedError) Error() string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%d image(s) not pinned by digest: %s", len(e.Refs), strings.Join(e.Refs, ", "))
	return b.String()
}
