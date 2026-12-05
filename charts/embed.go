// Package charts embeds KAIO's first-party Helm charts (ADR-0018). The
// kaio-server chart is installed by the engine from this copy and
// published to an OCI registry at release.
package charts

import "embed"

// ServerChart is the kaio-server chart directory and name.
const ServerChart = "kaio-server"

// FS holds the first-party chart directories.
//
//go:embed all:kaio-server
var FS embed.FS
