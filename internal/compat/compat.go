// Package compat holds the embedded compatibility matrix: supported addon
// versions, pinned chart artifacts and Kubernetes ranges (spec 200 §4.6).
package compat

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"
)

//go:embed matrix.yaml
var matrixYAML []byte

// Matrix is the compatibility matrix.
type Matrix struct {
	SchemaVersion int                      `yaml:"schemaVersion"`
	Kubernetes    Range                    `yaml:"kubernetes"`
	Addons        map[string]AddonVersions `yaml:"addons"`
}

// AddonVersions lists the supported versions of one addon.
type AddonVersions struct {
	Default  string  `yaml:"default"`
	Versions []Entry `yaml:"versions"`
}

// Entry is one supported addon version.
type Entry struct {
	Version    string  `yaml:"version"`
	AppVersion string  `yaml:"appVersion"`
	Charts     []Chart `yaml:"charts"`
	// Kubernetes narrows the global range for this version (optional).
	Kubernetes *Range `yaml:"kubernetes,omitempty"`
}

// Chart is a pinned Helm chart artifact.
type Chart struct {
	Name    string `yaml:"name" json:"name"`
	Repo    string `yaml:"repo" json:"repo"`
	Version string `yaml:"version" json:"version"`
	Digest  string `yaml:"digest" json:"digest"`
}

// Range is an inclusive range of Kubernetes minor versions ("1.35").
type Range struct {
	Min string `yaml:"min"`
	Max string `yaml:"max"`
}

func (r Range) String() string { return r.Min + "–" + r.Max }

// Contains reports whether the minor version v ("1.36") is in range.
func (r Range) Contains(v string) bool {
	m, ok1 := minor(v)
	lo, ok2 := minor(r.Min)
	hi, ok3 := minor(r.Max)
	return ok1 && ok2 && ok3 && m >= lo && m <= hi
}

func minor(v string) (int, bool) {
	major, rest, ok := strings.Cut(strings.TrimPrefix(v, "v"), ".")
	if !ok || major != "1" {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil
}

var (
	loadOnce sync.Once
	loaded   *Matrix
	errLoad  error
)

// Default returns the embedded matrix. It panics only if the embedded file
// is invalid, which TestEmbeddedMatrix prevents.
func Default() *Matrix {
	loadOnce.Do(func() { loaded, errLoad = Parse(matrixYAML) })
	if errLoad != nil {
		panic("compat: invalid embedded matrix: " + errLoad.Error())
	}
	return loaded
}

var (
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	minorRe  = regexp.MustCompile(`^1\.[0-9]{1,3}$`)
)

// Parse decodes and checks a matrix strictly.
func Parse(data []byte) (*Matrix, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	m := &Matrix{}
	if err := dec.Decode(m); err != nil {
		return nil, fmt.Errorf("decode matrix: %w", err)
	}
	return m, m.check()
}

func (m *Matrix) check() error {
	var errs []error
	if m.SchemaVersion != 1 {
		errs = append(errs, fmt.Errorf("unsupported schemaVersion %d", m.SchemaVersion))
	}
	errs = append(errs, checkRange("kubernetes", m.Kubernetes))
	for name, av := range m.Addons {
		seen := map[string]bool{}
		for _, e := range av.Versions {
			where := name + "@" + e.Version
			if e.Version == "" || seen[e.Version] {
				errs = append(errs, fmt.Errorf("%s: empty or duplicate version", where))
			}
			seen[e.Version] = true
			if len(e.Charts) == 0 {
				errs = append(errs, fmt.Errorf("%s: no charts", where))
			}
			for _, c := range e.Charts {
				if c.Name == "" || c.Version == "" || !strings.HasPrefix(c.Repo, "https://") && !strings.HasPrefix(c.Repo, "oci://") {
					errs = append(errs, fmt.Errorf("%s: chart %q needs name, version and an https:// or oci:// repo", where, c.Name))
				}
				if !digestRe.MatchString(c.Digest) {
					errs = append(errs, fmt.Errorf("%s: chart %q digest must be sha256:<64 hex>", where, c.Name))
				}
			}
			if e.Kubernetes != nil {
				errs = append(errs, checkRange(where+".kubernetes", *e.Kubernetes))
			}
		}
		if !seen[av.Default] {
			errs = append(errs, fmt.Errorf("%s: default version %q is not listed", name, av.Default))
		}
	}
	return errors.Join(errs...)
}

func checkRange(where string, r Range) error {
	lo, ok1 := minor(r.Min)
	hi, ok2 := minor(r.Max)
	if !minorRe.MatchString(r.Min) || !minorRe.MatchString(r.Max) || !ok1 || !ok2 || lo > hi {
		return fmt.Errorf("%s: invalid range %q..%q", where, r.Min, r.Max)
	}
	return nil
}

// Lookup returns the entry for addon at version ("" = default).
func (m *Matrix) Lookup(addon, version string) (Entry, bool) {
	av, ok := m.Addons[addon]
	if !ok {
		return Entry{}, false
	}
	if version == "" {
		version = av.Default
	}
	for _, e := range av.Versions {
		if e.Version == version {
			return e, true
		}
	}
	return Entry{}, false
}

// Versions lists the supported versions of addon, sorted.
func (m *Matrix) Versions(addon string) []string {
	var out []string
	for _, e := range m.Addons[addon].Versions {
		out = append(out, e.Version)
	}
	sort.Strings(out)
	return out
}

// KubernetesRange returns the effective Kubernetes range of an entry.
func (m *Matrix) KubernetesRange(e Entry) Range {
	if e.Kubernetes != nil {
		return *e.Kubernetes
	}
	return m.Kubernetes
}
