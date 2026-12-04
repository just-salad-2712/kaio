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
	for name, y := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse([]byte(y)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
