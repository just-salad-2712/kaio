# ADR-0008: Web UI is server-rendered (Go `html/template` + htmx), no Node build chain

- **Status:** accepted
- **Date:** 2026-12-04

## Context
The beta Web UI is read-only: dashboards, finding lists and details, plan
preview, knowledge search, audit view. Options:
- **SPA (React/Vue + Vite):** rich interactivity, but hundreds of transitive
  npm dependencies, a second toolchain, client-side XSS surface, and a
  separate API contract to secure.
- **Server-rendered Go templates + htmx:** contextual auto-escaping by
  `html/template`, one language, one binary, tiny vendored JS.

KAIO targets regulated environments where every dependency is reviewed.

## Decision
1. Render HTML on the server with Go `html/template` (contextual escaping).
   No `template.HTML` from untrusted data — enforced by a lint rule.
2. Progressive enhancement with **htmx**, vendored as a single file with its
   SHA-256 recorded in `web/static/VENDOR.md`; no CDN, no npm at build or runtime.
3. CSS: one hand-written stylesheet (no framework); light/dark via
   `prefers-color-scheme`.
4. Strict CSP: `default-src 'self'; script-src 'self'; style-src 'self';
   img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`.
   No inline scripts or styles; htmx configured with `allowEval=false`,
   `selfRequestsOnly=true`.
5. Assets embedded with `go:embed` and served with immutable cache headers.
6. Revisit (new ADR) if post-beta features need rich client state
   (e.g. interactive graph editing).

## Consequences
- Near-zero frontend supply chain; UI ships inside the signed binary/image.
- Less interactivity than an SPA; acceptable for a read-only beta.
- Accessibility and responsive layout must be handled in our own CSS.
