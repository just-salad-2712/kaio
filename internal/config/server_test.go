package config

import "testing"

// Spec 500 AC4: an enabled server needs allowedGroups, in both auth modes.
func TestServerAuth(t *testing.T) {
	t.Parallel()
	const oidc = "oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio}"
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"oidc with groups", "  server: {enabled: true, auth: {mode: oidc, allowedGroups: [platform-team], " + oidc + "}}\n", nil},
		{"kubernetes with groups", "  server: {enabled: true, auth: {allowedGroups: [platform-team]}}\n", nil},
		{"disabled server needs nothing", "  server: {enabled: false}\n", nil},
		{"oidc without groups", "  server: {enabled: true, auth: {mode: oidc, " + oidc + "}}\n", []want{{code: EServerAuth, path: "spec.server"}}},
		{"oidc with empty groups", "  server: {enabled: true, auth: {mode: oidc, allowedGroups: [], " + oidc + "}}\n", []want{{code: EServerAuth}}},
		{"no auth block", "  server: {enabled: true}\n", []want{{code: EServerAuth, msgContain: "allowedGroups"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}
