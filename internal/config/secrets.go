package config

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/just-salad-2712/kaio/internal/redact"
)

// Secret detection (spec 100 §4.5). Findings name the path and the rule,
// never the value.

// sensitiveKey matches key names that usually carry secret material.
var sensitiveKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[-_]?key|private[-_]?key|client[-_]?secret|credentials)`)

// matchSecretValue returns the first value rule matching s.
func matchSecretValue(s string) (redact.Rule, bool) { return redact.Match(s) }

// isReferenceKey reports keys that name a reference rather than a value.
func isReferenceKey(k string) bool {
	return strings.HasSuffix(k, "Ref") || strings.HasSuffix(k, "SecretRef")
}

// scanSecrets walks a YAML tree and reports secret material. refPaths are
// typed fields that hold a reference by name (e.g. spec.server.tls.secretName)
// and are exempt from the key-name rule (the value rules still apply).
func scanSecrets(n *yaml.Node, path string, refPaths map[string]bool) Diagnostics {
	var ds Diagnostics
	var walk func(n *yaml.Node, path, key string)
	walk = func(n *yaml.Node, path, key string) {
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k := n.Content[i]
				walk(n.Content[i+1], joinPath(path, k.Value), k.Value)
			}
		case yaml.SequenceNode:
			for i, c := range n.Content {
				walk(c, fmt.Sprintf("%s[%d]", path, i), key)
			}
		case yaml.ScalarNode:
			if n.Tag == "!!null" || n.Tag == "!!bool" || n.Value == "" {
				return
			}
			if r, ok := matchSecretValue(n.Value); ok {
				ds = append(ds, Diagnostic{
					Code: ESecretInConfig, Path: path, Line: n.Line, Column: n.Column,
					Message: "value looks like " + r.Desc + " (rule " + r.ID + ")",
					Hint:    "remove it and reference a Kubernetes Secret instead (e.g. a *SecretRef field)",
				})
				return
			}
			if key != "" && sensitiveKey.MatchString(key) && !isReferenceKey(key) && !refPaths[path] {
				ds = append(ds, Diagnostic{
					Code: ESecretInConfig, Path: path, Line: n.Line, Column: n.Column,
					Message: fmt.Sprintf("key %q looks sensitive and has a literal value", key),
					Hint:    "KAIO config never holds secrets; use a reference such as " + key + "Ref: {name: ...}",
				})
			}
		}
	}
	walk(n, path, "")
	return ds
}

// MatchSecret reports whether s contains secret material by the spec 100
// value rules, and which rule matched (its description, never the value).
// Used on rendered GitOps output (spec 210 §4.5).
func MatchSecret(s string) (rule string, ok bool) {
	r, ok := matchSecretValue(s)
	return r.Desc, ok
}
