package config

import (
	"fmt"
	"net/mail"
	"strings"

	"github.com/just-salad-2712/kaio/api/v1alpha1"
)

// ACME server keywords (spec 220 §4.1) and their Let's Encrypt directories.
const (
	acmeProduction = "production"
	acmeStaging    = "staging"
	// ACMEStagingURL is Let's Encrypt's staging directory.
	ACMEStagingURL = "https://acme-staging-v02.api.letsencrypt.org/directory"
	// ACMEProductionURL is Let's Encrypt's production directory.
	ACMEProductionURL = "https://acme-v02.api.letsencrypt.org/directory"
)

// issuerChecks implements spec 220 §4.3 (layer 3). Schema-level problems
// (required fields, unknown fields, formats) are reported by the decoder.
func issuerChecks(doc *document) Diagnostics {
	cm := doc.platform.Spec.Addons.CertManager
	if cm == nil {
		return nil
	}
	var ds Diagnostics
	at := func(code Code, path, hint, format string, args ...any) {
		p := doc.positions[path]
		ds = append(ds, Diagnostic{Code: code, Path: path, Line: p.Line, Column: p.Column, Message: fmt.Sprintf(format, args...), Hint: hint})
	}
	const base = "spec.addons.cert-manager"
	byName := map[string]int{}
	for i, is := range cm.Issuers {
		path := fmt.Sprintf("%s.issuers[%d]", base, i)
		if is.Name != "" {
			if j, dup := byName[is.Name]; dup {
				at(EIssuerDuplicate, path+".name", "issuer names must be unique", "issuer name is already used by %s.issuers[%d]", base, j)
			} else {
				byName[is.Name] = i
			}
		}
		if n := countSet(is.SelfSigned != nil, is.CA != nil, is.ACME != nil, is.Vault != nil); n != 1 {
			at(EIssuerType, path, "set exactly one of selfSigned, ca, acme, vault", "issuer has %d issuer types set", n)
		}
		if a := is.ACME; a != nil {
			ds = append(ds, acmeChecks(doc, a, path+".acme")...)
		}
		if v := is.Vault; v != nil {
			if v.Server != "" && !isHTTPSURL(v.Server) {
				at(EIssuerURL, path+".vault.server", "use an https:// URL without credentials", "Vault server must be an https:// URL")
			}
			if n := countSet(v.Auth.Kubernetes != nil, v.Auth.AppRole != nil); n != 1 {
				at(EIssuerType, path+".vault.auth", "set exactly one of kubernetes (preferred) or appRole", "Vault auth has %d methods set", n)
			}
		}
	}

	if cm.DefaultIssuer != "" {
		i, ok := byName[cm.DefaultIssuer]
		switch {
		case !ok:
			at(EIssuerDefaultUnknown, base+".defaultIssuer", "name one of spec.addons.cert-manager.issuers", "defaultIssuer does not match any issuer")
		case cm.Issuers[i].ACME != nil && isStaging(cm.Issuers[i].ACME.Server) && doc.platform.Spec.Profile == v1alpha1.ProfileProduction:
			at(EIssuerACMEStagingProd, base+".defaultIssuer", "use an ACME issuer with server: production, or profile: dev",
				"defaultIssuer uses the ACME staging server with profile production")
		}
	}
	if r := doc.platform.Spec.Registry; r != nil && r.ImageMirror != "" {
		for i, is := range cm.Issuers {
			if is.ACME != nil {
				at(WIssuerACMEAirgap, fmt.Sprintf("%s.issuers[%d].acme", base, i),
					"air-gapped clusters usually cannot reach public ACME servers; consider a ca or vault issuer",
					"ACME issuer configured while registry.imageMirror is set")
			}
		}
	}
	return ds
}

func acmeChecks(doc *document, a *v1alpha1.ACMEIssuer, path string) Diagnostics {
	var ds Diagnostics
	at := func(code Code, p, hint, msg string) {
		pp := doc.positions[p]
		ds = append(ds, Diagnostic{Code: code, Path: p, Line: pp.Line, Column: pp.Column, Message: msg, Hint: hint})
	}
	switch a.Server {
	case "", acmeProduction, acmeStaging:
	default:
		if !isHTTPSURL(a.Server) {
			at(EIssuerURL, path+".server", "use production, staging or an https:// directory URL", "ACME server must be production, staging or an https:// URL")
		}
	}
	if a.Email != "" && !validEmail(a.Email) {
		at(EIssuerACMEEmail, path+".email", "use a plain address such as platform@example.com", "ACME email is not a valid address")
	}
	for i, s := range a.Solvers {
		sp := fmt.Sprintf("%s.solvers[%d]", path, i)
		if n := countSet(s.HTTP01 != nil, s.DNS01 != nil); n != 1 {
			at(EIssuerType, sp, "set exactly one of http01 or dns01", fmt.Sprintf("solver has %d challenge types set", n))
			continue
		}
		if d := s.DNS01; d != nil {
			if n := countSet(d.Route53 != nil, d.Cloudflare != nil, d.AzureDNS != nil, d.CloudDNS != nil, d.RFC2136 != nil); n != 1 {
				at(EIssuerType, sp+".dns01", "set exactly one of route53, cloudflare, azureDNS, cloudDNS, rfc2136",
					fmt.Sprintf("dns01 solver has %d providers set", n))
			}
		}
	}
	if len(a.Solvers) == 0 && doc.positions[path+".solvers"] != (pos{}) {
		at(ESchemaRequired, path+".solvers", "add at least one http01 or dns01 solver", "ACME issuer needs at least one solver")
	}
	return ds
}

func countSet(bs ...bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

func isHTTPSURL(s string) bool {
	f := formats["url"]
	return len(s) <= f.max && f.re.MatchString(s)
}

func isStaging(server string) bool {
	return server == acmeStaging || strings.HasPrefix(server, strings.TrimSuffix(ACMEStagingURL, "/directory"))
}

func validEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s && strings.Contains(s[strings.LastIndex(s, "@"):], ".")
}
