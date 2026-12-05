package compat

import (
	"strings"
	"testing"
)

func TestEmbeddedMatrix(t *testing.T) {
	t.Parallel()
	m, err := Parse(matrixYAML)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cert-manager", "keda", "kyverno", "monitoring"} {
		if _, ok := m.Lookup(name, ""); !ok {
			t.Errorf("addon %s has no default entry", name)
		}
	}
	if Default() == nil {
		t.Fatal("Default() returned nil")
	}
}

func TestRange(t *testing.T) {
	t.Parallel()
	r := Range{Min: "1.35", Max: "1.37"}
	for v, want := range map[string]bool{"1.34": false, "1.35": true, "1.36": true, "1.37": true, "1.38": false, "2.0": false, "x": false, "v1.36": true} {
		if got := r.Contains(v); got != want {
			t.Errorf("Contains(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestParseRejectsBadMatrices(t *testing.T) {
	t.Parallel()
	const okChart = `{name: c, repo: https://charts.example.com, version: "1", digest: "sha256:` + "0000000000000000000000000000000000000000000000000000000000000000" + `"}`
	tests := map[string]string{
		"unknown field":   "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\nbogus: 1\n",
		"schema version":  "schemaVersion: 2\nkubernetes: {min: '1.35', max: '1.37'}\n",
		"inverted range":  "schemaVersion: 1\nkubernetes: {min: '1.37', max: '1.35'}\n",
		"missing default": "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '2', versions: [{version: '1', charts: [" + okChart + "]}]}\n",
		"tag-only chart":  "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '1', versions: [{version: '1', charts: [{name: c, repo: https://x, version: '1'}]}]}\n",
		"http repo":       "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '1', versions: [{version: '1', charts: [" + strings.Replace(okChart, "https", "http", 1) + "]}]}\n",
		"no charts":       "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '1', versions: [{version: '1'}]}\n",
	}
	const okImage = `{ref: registry.example.com/a/b:v1, digest: "sha256:` + "1111111111111111111111111111111111111111111111111111111111111111" + `"}`
	entry := func(fields string) string {
		return "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '1', versions: [{version: '1', " + fields + ", charts: [" + okChart + "], images: [" + okImage + "]}]}\n"
	}
	const lic = "license: Apache-2.0, upstream: https://example.com/a"
	if _, err := Parse([]byte(entry(lic))); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}
	for name, fields := range map[string]string{
		"no license":          "upstream: https://example.com/a",
		"no upstream":         "license: Apache-2.0",
		"http upstream":       "license: Apache-2.0, upstream: http://example.com/a",
		"BUSL":                "license: BUSL-1.1, upstream: https://example.com/a",
		"SSPL":                "license: SSPL-1.0, upstream: https://example.com/a",
		"Elastic":             "license: Elastic-2.0, upstream: https://example.com/a",
		"Commons Clause":      "license: LicenseRef-Commons-Clause, upstream: https://example.com/a",
		"deprecated SPDX id":  "license: AGPL-3.0, upstream: https://example.com/a",
		"wrong case":          "license: apache-2.0, upstream: https://example.com/a",
		"component license":   lic + ", components: [{name: b, license: SSPL-1.0, upstream: https://example.com/b}]",
		"component upstream":  lic + ", components: [{name: b, license: MIT}]",
		"component no name":   lic + ", components: [{license: MIT, upstream: https://example.com/b}]",
		"component duplicate": lic + ", components: [{name: b, license: MIT, upstream: https://example.com/b}, {name: b, license: MIT, upstream: https://example.com/b}]",
	} {
		tests[name] = entry(fields)
	}
	img := func(images string) string {
		return "schemaVersion: 1\nkubernetes: {min: '1.35', max: '1.37'}\naddons:\n  a: {default: '1', versions: [{version: '1', " + lic + ", charts: [" + okChart + "]" + images + "}]}\n"
	}
	noImages := img("")
	if _, err := ParseDraft([]byte(noImages)); err != nil {
		t.Errorf("ParseDraft rejected an entry without images: %v", err)
	}
	tests["no images"] = noImages
	tests["image without digest"] = img(", images: [{ref: registry.example.com/a/b:v1}]")
	tests["image without tag"] = img(", images: [{ref: registry.example.com/a/b, digest: 'sha256:" + strings.Repeat("1", 64) + "'}]")
	tests["image without registry"] = img(", images: [{ref: 'b:v1', digest: 'sha256:" + strings.Repeat("1", 64) + "'}]")
	tests["duplicate image"] = img(", images: [" + okImage + ", " + okImage + "]")
	for name, y := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse([]byte(y)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

// ADR-0011 §3 / ADR-0014 §2: every component of the embedded matrix has
// an allowed license; copyleft is allowed for deployed components, non-OSI
// licenses never are.
func TestLicenseAllowlist(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"Apache-2.0": true, "MIT": true, "BSD-3-Clause": true, "MPL-2.0": true,
		"GPL-3.0-only": true, "AGPL-3.0-only": true, "AGPL-3.0-or-later": true,
		"BUSL-1.1": false, "SSPL-1.0": false, "Elastic-2.0": false, "LicenseRef-Commons-Clause": false,
		"": false, "AGPL-3.0": false, "apache-2.0": false,
	} {
		if got := LicenseAllowed(id); got != want {
			t.Errorf("LicenseAllowed(%q) = %v, want %v", id, got, want)
		}
	}
	m := Default()
	for name, av := range m.Addons {
		for _, e := range av.Versions {
			if !LicenseAllowed(e.License) || !strings.HasPrefix(e.Upstream, "https://") {
				t.Errorf("%s@%s: license %q upstream %q", name, e.Version, e.License, e.Upstream)
			}
			for _, c := range e.Components {
				if !LicenseAllowed(c.License) || !strings.HasPrefix(c.Upstream, "https://") {
					t.Errorf("%s@%s/%s: license %q upstream %q", name, e.Version, c.Name, c.License, c.Upstream)
				}
			}
		}
	}
	// ADR-0014 §4: Grafana is recorded so the deny policy can see it.
	e, _ := m.Lookup("monitoring", "")
	found := false
	for _, c := range e.Components {
		found = found || (c.Name == "grafana" && c.License == "AGPL-3.0-only" && c.Disable == "grafana.enabled")
	}
	if !found {
		t.Error("monitoring does not record grafana as AGPL-3.0-only with disable grafana.enabled")
	}
}

func TestLicenseMatches(t *testing.T) {
	t.Parallel()
	tests := []struct {
		pattern, license string
		want             bool
	}{
		{"AGPL-3.0-only", "AGPL-3.0-only", true},
		{"agpl-3.0-only", "AGPL-3.0-only", true},
		{"AGPL-3.0", "AGPL-3.0-only", true},
		{"AGPL-3.0", "AGPL-3.0-or-later", true},
		{"AGPL-3.0-or-later", "AGPL-3.0-only", false},
		{"GPL-3.0", "AGPL-3.0-only", false},
		{"Apache-2.0", "MIT", false},
	}
	for _, tt := range tests {
		if got := LicenseMatches(tt.pattern, tt.license); got != tt.want {
			t.Errorf("LicenseMatches(%q, %q) = %v, want %v", tt.pattern, tt.license, got, tt.want)
		}
	}
}
