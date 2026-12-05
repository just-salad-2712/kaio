package redact

import (
	"strings"
	"testing"
)

// Fake secrets are assembled at runtime so the source never contains a
// string that secret scanners would flag.
func fake(prefix string, n int) string { return prefix + strings.Repeat("A1b2", n/4+1)[:n] }

func TestString(t *testing.T) {
	t.Parallel()
	jwt := fake("ey"+"J", 12) + "." + fake("ey"+"J", 12) + "." + fake("", 12)
	key := "-----BEGIN " + "RSA PRIVATE KEY-----\n" + fake("", 64) + "\n-----END " + "RSA PRIVATE KEY-----"
	for _, tc := range []struct{ name, in, want string }{
		{"jwt", "token " + jwt + " expired", "token [REDACTED:jwt] expired"},
		{"bearer", "Authorization: Bear" + "er " + fake("", 20), "Authorization: [REDACTED:bearer-token]"},
		{"private key block", "a\n" + key + "\nb", "a\n[REDACTED:private-key]\nb"},
		{"kubeconfig", "client-key" + "-data: " + fake("", 40) + " next", "[REDACTED:kubeconfig] next"},
		{"url credentials", "https://user:" + fake("", 8) + "@git.example.com/x", "[REDACTED:url-credentials]git.example.com/x"},
		{"base64 blob", "data " + strings.Repeat("QUJD", 70), "data [REDACTED:base64-blob]"},
		{"service account", `{"type": "service_account", "x": 1}`, "[REDACTED:gcp-service-account]"},
		{"github", "use " + fake("gh"+"p_", 36), "use [REDACTED:github-token]"},
		{"slack webhook", "post to https://hooks.slack" + ".com/services/" + fake("T0", 44), "post to https://[REDACTED:slack-webhook]"},
		{"slack webhook at start", "hooks.slack" + ".com/services/" + fake("T0", 44), "[REDACTED:slack-webhook]"},
	} {
		got, changed := String(tc.in)
		if !changed || got != tc.want {
			t.Errorf("%s: String = %q (%v), want %q", tc.name, got, changed, tc.want)
		}
	}
	for _, benign := range []string{"registry.example.com/kaio", "demo-cluster", "0/3 nodes are available", strings.Repeat("QUJD", 60)} {
		if got, changed := String(benign); changed || got != benign {
			t.Errorf("%q redacted to %q", benign, got)
		}
	}
}

func TestMatchIsDetectionOnly(t *testing.T) {
	t.Parallel()
	// Long base64 strings are legitimate config values; only responses
	// redact them.
	if _, ok := Match(strings.Repeat("QUJD", 70)); ok {
		t.Error("base64 blob refused as a config value")
	}
	if !Contains(strings.Repeat("QUJD", 70)) {
		t.Error("base64 blob not redacted")
	}
}
