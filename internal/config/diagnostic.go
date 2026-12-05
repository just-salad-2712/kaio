// Package config loads, decodes and validates kaio.yaml files (spec 100).
package config

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Code identifies a class of configuration error (spec 100 §4.7).
type Code string

// Error codes. The set is part of the public, stable output contract.
const (
	EYAML               Code = "E_YAML"
	ESchemaType         Code = "E_SCHEMA_TYPE"
	ESchemaEnum         Code = "E_SCHEMA_ENUM"
	ESchemaRequired     Code = "E_SCHEMA_REQUIRED"
	EUnknownField       Code = "E_UNKNOWN_FIELD"
	EUnknownAddon       Code = "E_UNKNOWN_ADDON"
	ENamespaceConflict  Code = "E_NAMESPACE_CONFLICT"
	EVersionUnsupported Code = "E_VERSION_UNSUPPORTED"
	EK8sIncompatible    Code = "E_K8S_INCOMPATIBLE"
	EValuesConflict     Code = "E_VALUES_CONFLICT"
	ESecretInConfig     Code = "E_SECRET_IN_CONFIG" //nolint:gosec // G101: error code name, not a credential
	EUnsupported        Code = "E_UNSUPPORTED"
	EFileNotFound       Code = "E_FILE_NOT_FOUND"
	EPathExternal       Code = "E_PATH_EXTERNAL"
	EMetricsSource      Code = "E_METRICS_SOURCE"
	EServerAuth         Code = "E_SERVER_AUTH"
	EServerImage        Code = "E_SERVER_IMAGE"
	EServerTLS          Code = "E_SERVER_TLS"
	EDependencyMissing  Code = "E_DEPENDENCY_MISSING"
	EInternal           Code = "E_INTERNAL"
	ELicenseDenied      Code = "E_LICENSE_DENIED"

	// cert-manager issuers (spec 220 §4.3).
	// Storage (spec 230).
	EStorageClass                Code = "E_STORAGE_CLASS"
	EStorageExpansionUnsupported Code = "E_STORAGE_EXPANSION_UNSUPPORTED"
	EStorageUnencrypted          Code = "E_STORAGE_UNENCRYPTED"
	WStorageLocalPathProd        Code = "W_STORAGE_LOCAL_PATH_PROD"
	WStorageImmediateBinding     Code = "W_STORAGE_IMMEDIATE_BINDING"

	EIssuerDuplicate       Code = "E_ISSUER_DUPLICATE"
	EIssuerType            Code = "E_ISSUER_TYPE"
	EIssuerDefaultUnknown  Code = "E_ISSUER_DEFAULT_UNKNOWN"
	EIssuerACMEEmail       Code = "E_ISSUER_ACME_EMAIL"
	EIssuerACMEStagingProd Code = "E_ISSUER_ACME_STAGING_PROD"
	EIssuerURL             Code = "E_ISSUER_URL"
	WIssuerACMEAirgap      Code = "W_ISSUER_ACME_AIRGAP"
)

// Severity of a diagnostic.
type Severity string

// Severities. Warnings never make validation fail.
const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// Severity is derived from the code: W_* codes are warnings.
func (c Code) Severity() Severity {
	if strings.HasPrefix(string(c), "W_") {
		return SeverityWarning
	}
	return SeverityError
}

// AllCodes lists every code, for documentation and the published error schema.
var AllCodes = []Code{
	EYAML, ESchemaType, ESchemaEnum, ESchemaRequired, EUnknownField, EUnknownAddon,
	ENamespaceConflict, EVersionUnsupported, EK8sIncompatible, EValuesConflict,
	ESecretInConfig, EUnsupported, EFileNotFound, EPathExternal, EMetricsSource, EServerAuth, EServerImage, EServerTLS,
	EDependencyMissing, EInternal, ELicenseDenied,
	EIssuerDuplicate, EIssuerType, EIssuerDefaultUnknown, EIssuerACMEEmail,
	EIssuerACMEStagingProd, EIssuerURL, WIssuerACMEAirgap,
	EStorageClass, EStorageExpansionUnsupported, EStorageUnencrypted,
	WStorageLocalPathProd, WStorageImmediateBinding,
}

// Diagnostic is one validation error. It never contains configuration
// values that could be secret.
type Diagnostic struct {
	Code     Code     `json:"code"`
	Severity Severity `json:"severity"`
	File     string   `json:"file,omitempty"`
	Path     string   `json:"path"`
	Line     int      `json:"line"`
	Column   int      `json:"column"`
	Message  string   `json:"message"`
	Hint     string   `json:"hint,omitempty"`
}

func (d Diagnostic) String() string {
	loc := d.File
	if d.Line > 0 {
		loc = fmt.Sprintf("%s:%d:%d", d.File, d.Line, d.Column)
	}
	s := fmt.Sprintf("%s: %s", loc, d.Code)
	if d.Code.Severity() == SeverityWarning {
		s = fmt.Sprintf("%s: warning %s", loc, d.Code)
	}
	if d.Path != "" {
		s += " " + d.Path
	}
	s += ": " + d.Message
	if d.Hint != "" {
		s += " (hint: " + d.Hint + ")"
	}
	return s
}

// Diagnostics is an ordered list of diagnostics.
type Diagnostics []Diagnostic

// Errors counts diagnostics with error severity.
func (ds Diagnostics) Errors() int {
	n := 0
	for _, d := range ds {
		if d.Code.Severity() == SeverityError {
			n++
		}
	}
	return n
}

// finalize sets severities and sorts.
func (ds Diagnostics) finalize() {
	for i := range ds {
		ds[i].Severity = ds[i].Code.Severity()
	}
	ds.Sort()
}

// Sort orders diagnostics by file, position, code and path so output is
// deterministic.
func (ds Diagnostics) Sort() {
	slices.SortStableFunc(ds, func(a, b Diagnostic) int {
		return cmp.Or(
			cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.Path, b.Path),
		)
	})
}

// pos is a 1-based source position.
type pos struct{ Line, Column int }
