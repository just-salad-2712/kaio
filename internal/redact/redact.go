// Package redact finds and removes secret material from text, and cleans
// text copied from the cluster before KAIO shows it. Secret rules: the value
// rules of spec 100 §4.5 (modeled on the gitleaks default rule set), used
// to refuse configs and rendered output, plus the response rules of spec
// 300 §4.3 (bearer tokens, kubeconfig blobs, long base64 blobs).
package redact

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Rule is one pattern of secret material.
type Rule struct {
	ID   string
	Desc string
	// Re detects the secret.
	Re *regexp.Regexp
	// Span, when set, is what String replaces; otherwise Re's match is.
	Span *regexp.Regexp
	// Whole makes String replace the whole input: the match only shows
	// that the text is a credential document.
	Whole bool
	// Hints are lower-case substrings one of which every match contains;
	// Pre, when set, is a cheap check every match passes. Both skip the
	// regular expression on text that cannot match.
	Hints []string
	Pre   func(string) bool
	// KeepLead, when set, is how the secret itself starts: a match that
	// starts otherwise begins with a boundary character, which is kept.
	KeepLead string
}

// Rules detect secret values (spec 100 §4.5); a match refuses a config or
// a rendered manifest.
var Rules = []Rule{
	{ID: "private-key", Hints: []string{"private key"}, Desc: "a private key", Re: regexp.MustCompile(`-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY`),
		Span: regexp.MustCompile(`-----BEGIN[ A-Z0-9_-]{0,100}PRIVATE KEY-----(?s:.*?)(?:-----END[ A-Z0-9_-]{0,100}PRIVATE KEY-----|\z)`)},
	{ID: "aws-access-key-id", Hints: []string{"akia", "asia", "abia", "acca", "a3t"}, Desc: "an AWS access key ID", Re: regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|ABIA|ACCA)[A-Z2-7]{16}\b`)},
	{ID: "github-token", Hints: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"}, Desc: "a GitHub token", Re: regexp.MustCompile(`\b(?:gh[pousr]_[0-9A-Za-z]{36}|github_pat_[0-9A-Za-z_]{82})\b`)},
	{ID: "gitlab-token", Hints: []string{"glpat-"}, Desc: "a GitLab token", Re: regexp.MustCompile(`\bglpat-[0-9A-Za-z_-]{20}\b`)},
	{ID: "slack-token", Hints: []string{"xox"}, Desc: "a Slack token", Re: regexp.MustCompile(`\bxox[abposr]-[0-9A-Za-z-]{10,}`)},
	{ID: "slack-webhook", Hints: []string{"hooks.slack.com"}, Desc: "a Slack webhook URL", Re: regexp.MustCompile(`(?:^|[^0-9A-Za-z.-])hooks\.slack\.com/(?:services|workflows)/[A-Za-z0-9+/]{43,}`),
		KeepLead: "hooks."},
	{ID: "gcp-api-key", Hints: []string{"aiza"}, Desc: "a Google API key", Re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
	{ID: "gcp-service-account", Hints: []string{"service_account"}, Desc: "a GCP service account key", Re: regexp.MustCompile(`"type"\s*:\s*"service_account"`), Whole: true},
	{ID: "stripe-key", Hints: []string{"_live_", "_test_"}, Desc: "a Stripe key", Re: regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[0-9A-Za-z]{24,}\b`)},
	{ID: "npm-token", Hints: []string{"npm_"}, Desc: "an npm token", Re: regexp.MustCompile(`\bnpm_[0-9A-Za-z]{36}\b`)},
	{ID: "pypi-token", Hints: []string{"pypi-"}, Desc: "a PyPI token", Re: regexp.MustCompile(`pypi-AgEIcHlwaS5vcmc[0-9A-Za-z_-]{50,}`)},
	{ID: "anthropic-key", Hints: []string{"sk-ant-"}, Desc: "an Anthropic API key", Re: regexp.MustCompile(`\bsk-ant-[0-9A-Za-z_-]{32,}`)},
	{ID: "azure-storage-key", Hints: []string{"accountkey="}, Desc: "an Azure storage account key", Re: regexp.MustCompile(`AccountKey=[0-9A-Za-z+/=]{80,}`)},
	{ID: "jwt", Hints: []string{"eyj"}, Desc: "a JSON Web Token", Re: regexp.MustCompile(`\beyJ[0-9A-Za-z_-]{10,}\.eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}`)},
	{ID: "kubeconfig", Hints: []string{"-data"}, Desc: "kubeconfig credentials", Re: regexp.MustCompile(`(?:client-key-data|client-certificate-data|token-data)\s*:\s*\S`),
		Span: regexp.MustCompile(`(?:client-key-data|client-certificate-data|token-data)\s*:\s*\S+`)},
	{ID: "url-credentials", Hints: []string{"://"}, Desc: "credentials embedded in a URL", Re: regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)},
}

// responseRules are redacted from responses (spec 300 §4.3) but do not
// refuse a config: long base64 strings are legitimate in some values.
var responseRules = []Rule{
	{ID: "bearer-token", Hints: []string{"bearer"}, Desc: "a bearer token", Re: regexp.MustCompile(`(?i)\bbearer\s+[0-9A-Za-z._~+/=-]{8,}`)},
	{ID: "base64-blob", Pre: hasBase64Run, Desc: "a base64 blob", Re: regexp.MustCompile(`[0-9A-Za-z+/]{257,}={0,2}`)},
}

// may reports whether s can match r; lower is s in lower case.
func (r Rule) may(s, lower string) bool {
	if r.Pre != nil && !r.Pre(s) {
		return false
	}
	if len(r.Hints) == 0 {
		return true
	}
	for _, h := range r.Hints {
		if strings.Contains(lower, h) {
			return true
		}
	}
	return false
}

func (r Rule) matches(s, lower string) bool { return r.may(s, lower) && r.Re.MatchString(s) }

// hasBase64Run reports whether s has a run of more than 256 base64 characters.
func hasBase64Run(s string) bool {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '+' || c == '/' {
			if n++; n > 256 {
				return true
			}
			continue
		}
		n = 0
	}
	return false
}

// Match returns the first detection rule matching s.
func Match(s string) (Rule, bool) {
	lower := strings.ToLower(s)
	for _, r := range Rules {
		if r.matches(s, lower) {
			return r, true
		}
	}
	return Rule{}, false
}

// String replaces every secret in s with "[REDACTED:<rule>]" and reports
// whether it replaced anything.
func String(s string) (string, bool) {
	changed := false
	lower := strings.ToLower(s)
	for _, rs := range [][]Rule{Rules, responseRules} {
		for _, r := range rs {
			if !r.matches(s, lower) {
				continue
			}
			changed = true
			mark := "[REDACTED:" + r.ID + "]"
			if r.Whole {
				return mark, true
			}
			span := r.Span
			if span == nil {
				span = r.Re
			}
			s = span.ReplaceAllStringFunc(s, func(m string) string {
				if r.KeepLead != "" && !strings.HasPrefix(m, r.KeepLead) {
					return m[:1] + mark
				}
				return mark
			})
			lower = strings.ToLower(s)
		}
	}
	return s, changed
}

// Contains reports whether s holds secret material by any rule.
func Contains(s string) bool {
	_, changed := String(s)
	return changed
}

// ansiEscape matches CSI and OSC terminal escape sequences.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|\x1b[@-_]`)

// Clean prepares untrusted text (spec 300 §4.3, spec 001 AC12): ANSI
// escapes removed, NFKC-normalized, control (except newline and tab),
// zero-width, bidi and line/paragraph separator characters removed,
// secrets redacted, and truncated to maxBytes on a rune boundary.
// Normalizing before redacting catches secrets spelled with compatibility
// characters (e.g. full-width letters).
func Clean(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = ansiEscape.ReplaceAllString(s, "")
	s = norm.NFKC.String(s)
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
			return -1
		}
		return r
	}, s)
	s, _ = String(s)
	return Truncate(s, maxBytes)
}

// Truncate cuts s to at most n bytes on a rune boundary, marking the cut.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	const mark = "\u2026[truncated]"
	cut := max(n-len(mark), 0)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + mark
}

// Value redacts every string of v, a JSON-encodable value, by encoding it,
// redacting the strings of the decoded tree and decoding the result.
func Value[T any](v T) (T, error) {
	var zero T
	b, err := json.Marshal(v)
	if err != nil {
		return zero, fmt.Errorf("encode: %w", err)
	}
	if !Contains(string(b)) {
		return v, nil
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return zero, fmt.Errorf("decode: %w", err)
	}
	if b, err = json.Marshal(redactTree(tree)); err != nil {
		return zero, fmt.Errorf("encode: %w", err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return zero, fmt.Errorf("decode: %w", err)
	}
	return out, nil
}

func redactTree(v any) any {
	switch t := v.(type) {
	case string:
		s, _ := String(t)
		return s
	case map[string]any:
		for k, e := range t {
			t[k] = redactTree(e)
		}
	case []any:
		for i, e := range t {
			t[i] = redactTree(e)
		}
	}
	return v
}
