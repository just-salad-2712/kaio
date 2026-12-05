# ADR-0017: kaio-server is the `kaio server` command, built on the standard library

- **Status:** accepted
- **Date:** 2026-12-05

## Context
Spec 500 describes an in-cluster, read-only server: leader-elected doctor
scans stored in chunked ConfigMaps, a REST API, MCP over streamable HTTP, a
server-rendered Web UI (ADR-0008), TokenReview or OIDC authentication, rate
limits and metrics. §4.2 requires the REST API, UI and MCP tools to call the
same core code. Several runtime choices are left open:

| Question | Options | Choice |
|---|---|---|
| Binary | separate `cmd/kaio-server` · subcommand of `kaio` | subcommand |
| HTTP | stdlib `net/http` (method + path patterns) · a router framework | stdlib |
| Leader election | client-go `leaderelection` on a Lease · controller-runtime manager | client-go `leaderelection` |
| Scan storage | `Store` Kubernetes backend (ADR-0005) · a CRD | `Store` backend, chunked |
| Rate limiting | `golang.org/x/time/rate` · hand-written | `x/time/rate` |
| Metrics | `prometheus/client_golang` · OpenTelemetry | `client_golang` |
| MCP over HTTP | go-sdk `StreamableHTTPHandler` | go-sdk, stateless |

## Decision
- **One binary.** The server is `kaio server`; the `kaio-server` image runs
  the release binary with that command. Sessions, doctor, the MCP server
  (`internal/mcpserver`) and the knowledge base are the same code as the
  CLI's, so one build, one SBOM and one signature cover both.
- **Standard library HTTP.** `net/http` with method and path patterns and
  explicit middleware (authentication, rate limit, headers, limits, audit).
  No router dependency.
- **Leader election** with client-go `tools/leaderelection` on the Lease
  `kaio-server-scanner` in `kaio-system`: lease 15 s, renew deadline 10 s,
  retry 2 s, so a replica takes over scans within 30 s of the leader's
  loss (spec 500 AC1). Only the leader scans and prunes.
- **Scan storage** through `store.Store` (ADR-0005), Kubernetes backend:
  - `scans/data/<id>/<n>` hold the report JSON in chunks of at most 512 KiB.
  - `scans/meta/<id>` is written last, so its presence marks a complete
    scan. It holds the chunk count, size, SHA-256 and counts by severity.
  - Scan IDs sort by time. The leader keeps the last 3 complete scans and
    deletes everything older, including chunks of incomplete scans.
  - Reports are redacted before they are stored (spec 300 §4.3).
  - Store ConfigMaps carry the label `kaio.io/store-group` (the first two
    key segments), so listing `scans/meta` is selected on the API server
    and never transfers the chunks.
- **Rate limits** per authenticated identity with `golang.org/x/time/rate`
  (BSD-3-Clause; already in the module graph). **Metrics** with
  `prometheus/client_golang` (Apache-2.0; already in the graph through
  controller-runtime), on the separate metrics port.
- **MCP** at `/mcp` is the go-sdk streamable HTTP handler in stateless mode,
  serving the same `internal/mcpserver` server as stdio, behind the same
  authentication and audit.
- **Review APIs are not writes.** In `kubernetes` auth mode the server
  creates `TokenReview`s to authenticate bearer tokens. Like the CLI's
  `SelfSubjectReview`, a review persists nothing. Its ServiceAccount is
  granted `create` on `tokenreviews.authentication.k8s.io` and nothing else
  outside `kaio-system`. The write matrix of spec 500 AC2 and AC15 covers
  stored resources only.

## Consequences
- Spec 500 §4.1 is amended: the server Role adds `create` on
  `tokenreviews` in kubernetes mode; the image runs `kaio server`.
- The CLI binary grows by the server code (templates, handlers). We accept
  that for a single supply chain.
- A CRD for scan results remains possible later behind the same `Store`
  keys without API changes (spec 500 §4.2).
