package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/just-salad-2712/kaio/internal/compat"
)

// 100-AC16 (ADR-0014): the license deny-list applies to addons and their
// components; disabling a component removes it from the check.
func TestLicensePolicy(t *testing.T) {
	t.Parallel()
	const agpl = "  policy:\n    licenses:\n      deny: [AGPL-3.0-only, AGPL-3.0-or-later]\n"
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"grafana enabled", agpl + "  addons:\n    monitoring:\n      enabled: true\n      grafana: {enabled: true}\n",
			[]want{{code: ELicenseDenied, path: "spec.addons.monitoring.grafana.enabled", line: 12, col: 26, msgContain: "grafana.enabled: false"}}},
		{"grafana by default", agpl + "  addons:\n    monitoring: {enabled: true}\n",
			[]want{{code: ELicenseDenied, path: "spec.addons.monitoring", msgContain: "component grafana of addon monitoring is licensed AGPL-3.0-only"}}},
		{"grafana disabled", agpl + "  addons:\n    monitoring:\n      enabled: true\n      grafana: {enabled: false}\n", nil},
		{"monitoring disabled", agpl + "  addons:\n    monitoring: {enabled: false}\n", nil},
		{"deprecated id", "  policy: {licenses: {deny: [agpl-3.0]}}\n  addons:\n    monitoring: {enabled: true}\n",
			[]want{{code: ELicenseDenied, msgContain: "(agpl-3.0)"}}},
		{"addon license denied", "  policy: {licenses: {deny: [Apache-2.0]}}\n  addons:\n    keda: {enabled: true}\n",
			[]want{{code: ELicenseDenied, path: "spec.addons.keda", msgContain: "disable spec.addons.keda"}}},
		{"empty policy", "  policy: {licenses: {deny: []}}\n  addons:\n    monitoring: {enabled: true}\n", nil},
		{"bad SPDX id", "  policy: {licenses: {deny: [\"AGPL 3\"]}}\n", []want{{code: ESchemaType, path: "spec.policy.licenses.deny[0]"}}},
		{"values cannot bypass the toggle", agpl + "  addons:\n    monitoring:\n      enabled: true\n      grafana: {enabled: false}\n      values: {grafana: {enabled: true}}\n",
			[]want{{code: EValuesConflict, path: "spec.addons.monitoring.values.grafana.enabled"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := Validate([]byte(header+"spec:\n"+tc.spec), Options{})
			check(t, r.Diagnostics, tc.wants)
		})
	}
}

// Every component toggle named in the compat matrix is known to its addon.
func TestMatrixTogglesAreTypedFields(t *testing.T) {
	t.Parallel()
	m := compat.Default()
	for _, d := range builtinAddons {
		for _, v := range m.Versions(d.name) {
			e, _ := m.Lookup(d.name, v)
			for _, c := range e.Components {
				if _, ok := d.toggles[c.Disable]; c.Disable != "" && !ok {
					t.Errorf("%s@%s: component %s toggle %q has no typed field", d.name, v, c.Name, c.Disable)
				}
			}
		}
	}
}

// testdata/spec-example.yaml is the spec 100 §4.1 example, verbatim.
func TestSpecExampleIsVerbatim(t *testing.T) {
	t.Parallel()
	spec, err := os.ReadFile(filepath.Join("..", "..", "specs", "100-config-schema.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(spec)
	i := strings.Index(s, "### 4.1")
	j := strings.Index(s[i:], "```yaml\n")
	if i < 0 || j < 0 {
		t.Fatal("spec 100 §4.1 example not found")
	}
	block, _, ok := strings.Cut(s[i+j+len("```yaml\n"):], "```")
	if !ok {
		t.Fatal("spec 100 §4.1 example is not closed")
	}
	got, err := os.ReadFile(filepath.Join("testdata", "spec-example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := bytes.Cut(got, []byte("\n")) // first line is a comment
	if string(body) != block {
		t.Fatal("testdata/spec-example.yaml differs from the spec 100 §4.1 example")
	}
}
