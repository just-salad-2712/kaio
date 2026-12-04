package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// spec 220 AC1 (validation half): the §4.1 example validates.
func TestIssuersExample(t *testing.T) {
	t.Parallel()
	r := LoadFile(filepath.Join("testdata", "issuers-example.yaml"), Options{})
	if len(r.Diagnostics) != 0 {
		t.Fatalf("expected no diagnostics:\n%s", dump(r.Diagnostics))
	}
	cm := r.Effective.Spec.Addons["cert-manager"]
	if cm.DefaultIssuer != "letsencrypt" || len(cm.Issuers) != 4 {
		t.Fatalf("issuers not in effective config: %+v", cm)
	}
}

const issuerHeader = header + "spec:\n  addons:\n    cert-manager:\n      enabled: true\n"

func acme(server, email string) string {
	return "acme: {server: " + server + ", email: " + email + ", privateKeySecretRef: {name: acct}, solvers: [{http01: {}}]}"
}

// spec 220 AC2: one table-driven case per §4.3 code; AC3: inline credential.
func TestIssuerValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		extra  string // prepended to spec (top-level spec fields)
		cm     string // appended under cert-manager
		wants  []want
		secret string
	}{
		{
			name:  "E_ISSUER_DUPLICATE",
			cm:    "      issuers:\n        - {name: a, selfSigned: {}}\n        - {name: a, selfSigned: {}}\n",
			wants: []want{{code: EIssuerDuplicate, path: "spec.addons.cert-manager.issuers[1].name", msgContain: "issuers[0]"}},
		},
		{
			name:  "E_ISSUER_TYPE none",
			cm:    "      issuers:\n        - {name: a}\n",
			wants: []want{{code: EIssuerType, path: "spec.addons.cert-manager.issuers[0]", msgContain: "0 issuer types"}},
		},
		{
			name:  "E_ISSUER_TYPE multiple",
			cm:    "      issuers:\n        - {name: a, selfSigned: {}, ca: {secretRef: {name: ca}}}\n",
			wants: []want{{code: EIssuerType, msgContain: "2 issuer types"}},
		},
		{
			name:  "E_ISSUER_TYPE solver",
			cm:    "      issuers:\n        - {name: a, acme: {server: production, email: a@example.com, privateKeySecretRef: {name: k}, solvers: [{http01: {}, dns01: {cloudDNS: {project: p}}}]}}\n",
			wants: []want{{code: EIssuerType, path: "spec.addons.cert-manager.issuers[0].acme.solvers[0]"}},
		},
		{
			name:  "E_ISSUER_TYPE dns01 provider",
			cm:    "      issuers:\n        - {name: a, acme: {server: production, email: a@example.com, privateKeySecretRef: {name: k}, solvers: [{dns01: {}}]}}\n",
			wants: []want{{code: EIssuerType, path: "spec.addons.cert-manager.issuers[0].acme.solvers[0].dns01"}},
		},
		{
			name:  "E_ISSUER_TYPE vault auth",
			cm:    "      issuers:\n        - {name: v, vault: {server: https://vault.example.com, path: pki/sign/x, auth: {}}}\n",
			wants: []want{{code: EIssuerType, path: "spec.addons.cert-manager.issuers[0].vault.auth"}},
		},
		{
			name:  "E_ISSUER_DEFAULT_UNKNOWN",
			cm:    "      defaultIssuer: missing\n      issuers:\n        - {name: a, selfSigned: {}}\n",
			wants: []want{{code: EIssuerDefaultUnknown, path: "spec.addons.cert-manager.defaultIssuer"}},
		},
		{
			name:  "E_ISSUER_ACME_EMAIL",
			cm:    "      issuers:\n        - name: le\n          acme: {server: production, email: \"Ops <ops@example.com>\", privateKeySecretRef: {name: k}, solvers: [{http01: {}}]}\n",
			wants: []want{{code: EIssuerACMEEmail, path: "spec.addons.cert-manager.issuers[0].acme.email"}},
		},
		{
			name:  "E_ISSUER_ACME_EMAIL no domain dot",
			cm:    "      issuers:\n        - name: le\n          " + acme("production", "ops@localhost") + "\n",
			wants: []want{{code: EIssuerACMEEmail}},
		},
		{
			name:  "E_ISSUER_ACME_STAGING_PROD",
			extra: "  profile: production\n",
			cm:    "      defaultIssuer: le\n      issuers:\n        - name: le\n          " + acme("staging", "a@example.com") + "\n",
			wants: []want{{code: EIssuerACMEStagingProd, path: "spec.addons.cert-manager.defaultIssuer"}},
		},
		{
			name:  "staging URL counts as staging",
			extra: "  profile: production\n",
			cm:    "      defaultIssuer: le\n      issuers:\n        - name: le\n          " + acme(ACMEStagingURL, "a@example.com") + "\n",
			wants: []want{{code: EIssuerACMEStagingProd}},
		},
		{
			name: "staging default is fine in dev",
			cm:   "      defaultIssuer: le\n      issuers:\n        - name: le\n          " + acme("staging", "a@example.com") + "\n",
		},
		{
			name:  "E_ISSUER_URL acme",
			cm:    "      issuers:\n        - name: le\n          " + acme("http://acme.example.com/dir", "a@example.com") + "\n",
			wants: []want{{code: EIssuerURL, path: "spec.addons.cert-manager.issuers[0].acme.server"}},
		},
		{
			name:  "E_ISSUER_URL vault",
			cm:    "      issuers:\n        - {name: v, vault: {server: \"http://vault.example.com:8200\", path: pki/sign/x, auth: {kubernetes: {role: r}}}}\n",
			wants: []want{{code: EIssuerURL, path: "spec.addons.cert-manager.issuers[0].vault.server"}},
		},
		{
			name:  "W_ISSUER_ACME_AIRGAP is a warning",
			extra: "  registry: {imageMirror: registry.example.com/kaio}\n",
			cm:    "      issuers:\n        - name: le\n          " + acme("production", "a@example.com") + "\n",
			wants: []want{{code: WIssuerACMEAirgap, path: "spec.addons.cert-manager.issuers[0].acme"}},
		},
		{
			// AC3
			name:   "E_SECRET_IN_CONFIG inline cloudflare token",
			cm:     "      issuers:\n        - name: le\n          acme:\n            server: production\n            email: a@example.com\n            privateKeySecretRef: {name: k}\n            solvers:\n              - dns01:\n                  cloudflare: {apiToken: abc123secretvalue, apiTokenSecretRef: {name: cf}}\n",
			wants:  []want{{code: EUnknownField, path: "spec.addons.cert-manager.issuers[0].acme.solvers[0].dns01.cloudflare.apiToken"}, {code: ESecretInConfig, path: "spec.addons.cert-manager.issuers[0].acme.solvers[0].dns01.cloudflare.apiToken"}},
			secret: "abc123secretvalue",
		},
		{
			name:   "inline TSIG secret and AppRole secret ID rejected",
			cm:     "      issuers:\n        - {name: v, vault: {server: https://vault.example.com, path: p, auth: {appRole: {path: approle, roleId: r, secretRef: {name: s}, secretId: s3cr3t-id}}}}\n",
			wants:  []want{{code: EUnknownField}, {code: ESecretInConfig, path: "spec.addons.cert-manager.issuers[0].vault.auth.appRole.secretId"}},
			secret: "s3cr3t-id",
		},
		{
			name:  "missing required acme fields",
			cm:    "      issuers:\n        - {name: le, acme: {server: production}}\n",
			wants: []want{{code: ESchemaRequired, path: "spec.addons.cert-manager.issuers[0].acme.email"}, {code: ESchemaRequired, path: "spec.addons.cert-manager.issuers[0].acme.privateKeySecretRef"}, {code: ESchemaRequired, path: "spec.addons.cert-manager.issuers[0].acme.solvers"}},
		},
		{
			name:  "acme needs a solver",
			cm:    "      issuers:\n        - {name: le, acme: {server: production, email: a@example.com, privateKeySecretRef: {name: k}, solvers: []}}\n",
			wants: []want{{code: ESchemaRequired, path: "spec.addons.cert-manager.issuers[0].acme.solvers"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := issuerHeader + tc.cm
			if tc.extra != "" {
				src = strings.Replace(src, "spec:\n", "spec:\n"+tc.extra, 1)
			}
			r := Validate([]byte(src), Options{})
			check(t, r.Diagnostics, tc.wants)
			if tc.secret != "" && strings.Contains(dump(r.Diagnostics), tc.secret) {
				t.Error("output echoes the secret value")
			}
		})
	}
}

func TestWarningsDoNotFailValidation(t *testing.T) {
	t.Parallel()
	r := Validate([]byte(strings.Replace(issuerHeader, "spec:\n", "spec:\n  registry: {imageMirror: registry.example.com/kaio}\n", 1)+
		"      issuers:\n        - {name: le, acme: {server: production, email: a@example.com, privateKeySecretRef: {name: k}, solvers: [{http01: {}}]}}\n"), Options{})
	if !r.OK() || r.Effective == nil || len(r.Diagnostics) != 1 || r.Diagnostics[0].Severity != SeverityWarning {
		t.Fatalf("got ok=%v effective=%v diags=%s", r.OK(), r.Effective != nil, dump(r.Diagnostics))
	}
	if !strings.Contains(r.Diagnostics[0].String(), "warning W_ISSUER_ACME_AIRGAP") {
		t.Errorf("text form: %s", r.Diagnostics[0].String())
	}
}
