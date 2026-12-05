package config

import (
	"fmt"
	"strings"

	"github.com/just-salad-2712/kaio/internal/compat"
)

// licenseChecks applies spec.policy.licenses.deny to every enabled addon
// and to each of its deployed components (ADR-0014 §3, spec 100 AC16).
// Components switched off by their typed toggle are not deployed and are
// skipped.
func licenseChecks(doc *document, defs []addonDef, m *compat.Matrix) Diagnostics {
	pol := doc.platform.Spec.Policy
	if pol == nil || pol.Licenses == nil || len(pol.Licenses.Deny) == 0 {
		return nil
	}
	denied := func(license string) (string, bool) {
		for _, d := range pol.Licenses.Deny {
			if d != "" && compat.LicenseMatches(d, license) {
				return d, true
			}
		}
		return "", false
	}
	var ds Diagnostics
	at := func(path, hint, format string, args ...any) {
		p := doc.positions[path]
		ds = append(ds, Diagnostic{Code: ELicenseDenied, Path: path, Line: p.Line, Column: p.Column, Message: fmt.Sprintf(format, args...), Hint: hint})
	}
	for _, a := range declaredFrom(defs, &doc.platform.Spec.Addons) {
		if !a.common.IsEnabled() {
			continue
		}
		entry, ok := m.Lookup(a.name, a.common.Version)
		if !ok {
			continue // E_VERSION_UNSUPPORTED is reported by compatChecks
		}
		base := "spec.addons." + a.name
		if rule, ok := denied(entry.License); ok {
			at(base, "disable spec.addons."+a.name+" or change spec.policy.licenses.deny",
				"addon %s is licensed %s, which spec.policy.licenses.deny forbids (%s)", a.name, entry.License, rule)
		}
		for _, c := range entry.Components {
			if on, known := a.toggles[c.Disable]; known && !on(doc.platform) {
				continue
			}
			if a.deployed != nil && !a.deployed(c.Name, doc.platform) {
				continue
			}
			rule, ok := denied(c.License)
			if !ok {
				continue
			}
			hint := "disable spec.addons." + a.name + " or change spec.policy.licenses.deny"
			path := base
			if c.Disable != "" {
				hint = fmt.Sprintf("set spec.addons.%s.%s: false", a.name, c.Disable)
				if p := base + "." + c.Disable; hasPosition(doc, p) {
					path = p
				}
			}
			at(path, hint, "component %s of addon %s is licensed %s, which spec.policy.licenses.deny forbids (%s)",
				c.Name, a.name, c.License, rule)
		}
	}
	return ds
}

func hasPosition(doc *document, path string) bool {
	_, ok := doc.positions[path]
	return ok && strings.HasPrefix(path, "spec.")
}
