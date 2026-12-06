// Package web holds the Web UI's templates and static assets (ADR-0008),
// embedded in the binary. The UI needs no JavaScript: every page works
// with plain links and GET forms.
package web

import "embed"

// Templates are the html/template sources: layout.html and one file per page.
//
//go:embed templates/*.html
var Templates embed.FS

// Static holds the stylesheet.
//
//go:embed static/kaio.css
var Static embed.FS
