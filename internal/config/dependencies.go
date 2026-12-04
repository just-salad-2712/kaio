package config

import (
	"fmt"

	"github.com/just-salad-2712/kaio/internal/addons/registry"
)

// dependencyChecks reports enabled addons whose Hard dependencies are not
// enabled (spec 200 §4.2, AC3).
func dependencyChecks(doc *document, reg *registry.Registry) Diagnostics {
	var enabled []string
	for _, e := range declaredAddons(&doc.platform.Spec.Addons) {
		if e.common.IsEnabled() {
			enabled = append(enabled, e.name)
		}
	}
	missing, err := reg.Missing(doc.platform, enabled)
	if err != nil {
		return Diagnostics{internalError(err)}
	}
	var ds Diagnostics
	for _, m := range missing {
		path := "spec.addons." + m.Addon
		p := doc.positions[path]
		ds = append(ds, Diagnostic{
			Code: EDependencyMissing, Path: path, Line: p.Line, Column: p.Column,
			Message: fmt.Sprintf("addon %s requires addon %s, which is not enabled", m.Addon, m.Dependency),
			Hint:    fmt.Sprintf("enable spec.addons.%s or disable %s", m.Dependency, m.Addon),
		})
	}
	return ds
}

// internalError reports a KAIO bug, never a problem in the user's file.
func internalError(err error) Diagnostic {
	return Diagnostic{
		Code:    EInternal,
		Message: "internal error: " + err.Error(),
		Hint:    "this is a KAIO bug; please report it",
	}
}
