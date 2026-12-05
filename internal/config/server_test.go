package config

import "testing"

// Spec 500 AC4: an enabled server needs allowedGroups, in both auth modes.
func TestServerAuth(t *testing.T) {
	t.Parallel()
	const oidc = "oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, sessionKeyRef: {name: kaio-session}, redirectURL: \"https://kaio.example.com/oauth2/callback\"}"
	// deploy holds what every enabled server needs besides auth (ADR-0018).
	const deploy = "image: " + testImage + ", tls: {secretName: kaio-server-tls}, "
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"oidc with groups", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, allowedGroups: [platform-team], " + oidc + "}}\n", nil},
		{"kubernetes with groups", "  server: {enabled: true, " + deploy + "auth: {allowedGroups: [platform-team]}}\n", nil},
		{"disabled server needs nothing", "  server: {enabled: false}\n", nil},
		{"oidc without groups", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, " + oidc + "}}\n", []want{{code: EServerAuth, path: "spec.server"}}},
		{"oidc with empty groups", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, allowedGroups: [], " + oidc + "}}\n", []want{{code: EServerAuth}}},
		{"no auth block", "  server: {enabled: true, " + deploy + "}\n", []want{{code: EServerAuth, msgContain: "allowedGroups"}}},
		// ADR-0019: oidc needs a session key and an external URL.
		{"oidc without session key", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, allowedGroups: [g], oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, redirectURL: \"https://kaio.example.com/oauth2/callback\"}}}\n",
			[]want{{code: EServerAuth, path: "spec.server.auth.oidc", msgContain: "sessionKeyRef"}}},
		{"oidc without external URL", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, allowedGroups: [g], oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, sessionKeyRef: {name: s}}}}\n",
			[]want{{code: EServerAuth, path: "spec.server.auth.oidc", msgContain: "external URL"}}},
		{"oidc redirect from ingress host", "  server: {enabled: true, " + deploy + "ingress: {enabled: true, host: kaio.example.com}, auth: {mode: oidc, allowedGroups: [g], oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, sessionKeyRef: {name: s}}}}\n", nil},
		{"oidc plain http redirect", "  server: {enabled: true, " + deploy + "auth: {mode: oidc, allowedGroups: [g], oidc: {issuerURL: \"https://idp.example.com\", clientID: kaio, sessionKeyRef: {name: s}, redirectURL: \"http://kaio.example.com/cb\"}}}\n",
			[]want{{code: ESchemaType, path: "spec.server.auth.oidc.redirectURL"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}

const testImage = "registry.example.com/kaio@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// ADR-0018: an enabled server needs an image by digest and one TLS source.
func TestServerDeploy(t *testing.T) {
	t.Parallel()
	const auth = "auth: {allowedGroups: [platform-team]}"
	const cm = "  addons:\n    cert-manager: {enabled: true, defaultIssuer: selfsigned, issuers: [{name: selfsigned, selfSigned: {}}]}\n"
	tests := []struct {
		name  string
		spec  string
		wants []want
	}{
		{"secret TLS", "  server: {enabled: true, image: " + testImage + ", tls: {secretName: s}, " + auth + "}\n", nil},
		{"cert-manager TLS", "  server: {enabled: true, image: " + testImage + ", tls: {certManager: true}, " + auth + "}\n" + cm, nil},
		{"tagged image", "  server: {enabled: true, image: registry.example.com/kaio:v1, tls: {secretName: s}, " + auth + "}\n",
			[]want{{code: EServerImage, path: "spec.server.image"}}},
		{"no image in a dev build", "  server: {enabled: true, tls: {secretName: s}, " + auth + "}\n",
			[]want{{code: EServerImage, msgContain: "development build"}}},
		{"no TLS", "  server: {enabled: true, image: " + testImage + ", " + auth + "}\n",
			[]want{{code: EServerTLS, msgContain: "no certificate source"}}},
		{"both TLS sources", "  server: {enabled: true, image: " + testImage + ", tls: {certManager: true, secretName: s}, " + auth + "}\n" + cm,
			[]want{{code: EServerTLS, msgContain: "both"}}},
		{"cert-manager disabled", "  server: {enabled: true, image: " + testImage + ", tls: {certManager: true}, " + auth + "}\n",
			[]want{{code: EServerTLS, msgContain: "needs the cert-manager addon"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			check(t, Validate([]byte(header+"spec:\n"+tc.spec), Options{}).Diagnostics, tc.wants)
		})
	}
}
