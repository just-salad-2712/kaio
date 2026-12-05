package config

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Secret detection (spec 100 §4.5). Findings name the path and the rule,
// never the value.

// sensitiveKey matches key names that usually carry secret material.
var sensitiveKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[-_]?key|private[-_]?key|client[-_]?secret|credentials)`)

// secretRule is a value pattern modeled on the gitleaks default rule set.
type secretRule struct {
	id   string
	desc string
	re   *regexp.Regexp
}

var secretRules = []secretRule{
	{"private-key", "a private key", regexp.MustCompile(`-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY`)},
	{"aws-access-key-id", "an AWS access key ID", regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16}\b`)},
	{"github-token", "a GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[0-9A-Za-z]{36}|github_pat_[0-9A-Za-z_]{82})\b`)},
	{"gitlab-token", "a GitLab token", regexp.MustCompile(`\bglpat-[0-9A-Za-z_-]{20}\b`)},
	{"slack-token", "a Slack token", regexp.MustCompile(`\bxox[abposr]-[0-9A-Za-z-]{10,}`)},
	{"slack-webhook", "a Slack webhook URL", regexp.MustCompile(`(?:^|[^0-9A-Za-z.-])hooks\.slack\.com/(?:services|workflows)/[A-Za-z0-9+/]{43,}`)},
	{"gcp-api-key", "a Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{"gcp-service-account", "a GCP service account key", regexp.MustCompile(`"type"\s*:\s*"service_account"`)},
	{"stripe-key", "a Stripe key", regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{24,}\b`)},
	{"npm-token", "an npm token", regexp.MustCompile(`\bnpm_[0-9A-Za-z]{36}\b`)},
	{"pypi-token", "a PyPI token", regexp.MustCompile(`pypi-AgEIcHlwaS5vcmc[0-9A-Za-z_-]{50,}`)},
	{"anthropic-key", "an Anthropic API key", regexp.MustCompile(`\bsk-ant-[0-9A-Za-z_-]{32,}`)},
	{"azure-storage-key", "an Azure storage account key", regexp.MustCompile(`AccountKey=[0-9A-Za-z+/=]{80,}`)},
	{"jwt", "a JSON Web Token", regexp.MustCompile(`\beyJ[0-9A-Za-z_-]{10,}\.eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}`)},
	{"kubeconfig", "kubeconfig credentials", regexp.MustCompile(`(?:client-key-data|client-certificate-data|token-data)\s*:\s*\S`)},
	{"url-credentials", "credentials embedded in a URL", regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)},
}

// matchSecretValue returns the first rule matching s.
func matchSecretValue(s string) (secretRule, bool) {
	for _, r := range secretRules {
		if r.re.MatchString(s) {
			return r, true
		}
	}
	return secretRule{}, false
}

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
					Message: "value looks like " + r.desc + " (rule " + r.id + ")",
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
	return r.desc, ok
}
