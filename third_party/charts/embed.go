// Package charts embeds upstream Helm charts that are not published in a
// Helm repository (ADR-0015). Each directory is <chart>-<version>, vendored
// unmodified with its upstream LICENSE and a PROVENANCE file by
// hack/vendor-chart. Do not edit vendored files by hand.
package charts

import "embed"

// FS holds the vendored chart directories.
//
//go:embed all:local-path-provisioner-0.0.38
var FS embed.FS
