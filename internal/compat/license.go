package compat

import "strings"

// License policy for components KAIO deploys (ADR-0011 §3, ADR-0014 §2).
// Separately deployed, unmodified upstream components may use any
// OSI-approved license, copyleft included. Non-OSI licenses (BUSL, SSPL,
// Elastic License, Commons Clause, source-available) are never allowed.
// Code linked into KAIO itself is checked by dependency review, not here.
var allowedLicenses = map[string]bool{
	// Permissive.
	"Apache-2.0": true, "MIT": true, "BSD-2-Clause": true, "BSD-3-Clause": true, "ISC": true,
	// Weak copyleft.
	"MPL-2.0": true, "LGPL-2.1-only": true, "LGPL-2.1-or-later": true, "LGPL-3.0-only": true, "LGPL-3.0-or-later": true,
	// Copyleft (allowed for separately deployed components only, ADR-0014 §2).
	"GPL-2.0-only": true, "GPL-2.0-or-later": true, "GPL-3.0-only": true, "GPL-3.0-or-later": true,
	"AGPL-3.0-only": true, "AGPL-3.0-or-later": true,
}

// LicenseAllowed reports whether the SPDX identifier id may be deployed
// by KAIO. Only exact, current SPDX identifiers are accepted.
func LicenseAllowed(id string) bool { return allowedLicenses[id] }

// deprecatedSPDX maps deprecated SPDX identifiers to the identifiers they
// cover, so a policy written with the old form still matches.
var deprecatedSPDX = map[string][]string{
	"gpl-2.0":  {"GPL-2.0-only", "GPL-2.0-or-later"},
	"gpl-3.0":  {"GPL-3.0-only", "GPL-3.0-or-later"},
	"lgpl-2.1": {"LGPL-2.1-only", "LGPL-2.1-or-later"},
	"lgpl-3.0": {"LGPL-3.0-only", "LGPL-3.0-or-later"},
	"agpl-3.0": {"AGPL-3.0-only", "AGPL-3.0-or-later"},
}

// LicenseMatches reports whether license (an SPDX identifier) is covered by
// the policy entry pattern. Matching is case-insensitive (SPDX §10), and a
// deprecated identifier such as AGPL-3.0 covers both its -only and
// -or-later forms.
func LicenseMatches(pattern, license string) bool {
	if strings.EqualFold(pattern, license) {
		return true
	}
	for _, id := range deprecatedSPDX[strings.ToLower(pattern)] {
		if strings.EqualFold(id, license) {
			return true
		}
	}
	return false
}
