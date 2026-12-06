---
spec: 500
title: kaio-server and read-only Web UI (beta)
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-001, spec-200, spec-300, ADR-0005, ADR-0006, ADR-0007, ADR-0008, ADR-0017, ADR-0018, ADR-0019, spec-400]
personas: [P1, P2, P3, P4]
use_cases: [UC4, UC6, UC7, UC8, UC9, UC13]
---

# kaio-server and read-only Web UI (beta)

## 1. Problem
CLI output reaches only the person who ran it. Teams need a shared, always-on
view of platform health and security findings, and AI clients need a network
MCP endpoint — without handing anyone cluster write access or Secrets.

## 2. Goals
- An in-cluster, highly available, **read-only** server exposing:
  Web UI, REST API, MCP over streamable HTTP, Prometheus metrics.
- Strong authentication by default; no anonymous access in any mode except
  loopback-bound local mode with a one-time token.
- Periodic doctor scans so the UI shows fresh results without users running the CLI.

## 3. Non-goals (beta)
- Any write path: apply, approve, uninstall, config edits (ADR-0007).
- Multi-cluster aggregation.
- Fine-grained per-page authorization (single `viewer` role in beta).
- External databases (Kubernetes backend only, ADR-0005).

## 4. Proposal

### 4.1 Deployment
- Built-in component enabled with `spec.server.enabled: true` in `kaio.yaml`
  (spec 100 extended with the `server` block below); installed by the engine
  like an addon, from a signed chart in this repo: `charts/kaio-server`,
  embedded in the binary and installed last as component `server` (ADR-0018).
- Namespace `kaio-system`; Deployment with 2 replicas, PDB `minAvailable: 1`,
  topology spread across nodes. `ServiceAccount` `kaio-server` bound to its own
  ClusterRole `kaio-server` (the `kaio-reader` rules, generated from the same
  code, ADR-0018) plus one namespaced Role in `kaio-system` (see §4.2 and ADR-0013): `leases`
  (get/create/update), `configmaps` (get/list/watch/create/update/delete) for
  KAIO's own reports and audit buffer. No `secrets` access: the OIDC Secrets
  are mounted as files (§5, ADR-0019).
  In `kubernetes` auth mode it may also `create` `tokenreviews`: a review
  persists nothing (ADR-0017).
- Pod security: non-root, read-only root filesystem, `seccompProfile: RuntimeDefault`,
  drop ALL capabilities, no service-account token for anything but the API server,
  `NetworkPolicy`: ingress on the HTTPS port (and metrics/probe ports from
  allowed namespaces); egress only to DNS, the Kubernetes API server, the
  configured Prometheus Service/URL, and — in `oidc` mode — the IdP issuer
  host (discovery, JWKS, token endpoint). Egress to the IdP may go through a
  configured HTTPS proxy.
- Image: distroless static, signed (cosign), digest-pinned; it runs the
  release binary as `kaio server` (ADR-0017). Release builds carry the image
  digest; `server.image` (a reference by `@sha256:` digest) overrides it, and
  with neither validation fails with `E_SERVER_IMAGE` (ADR-0018).

```yaml
spec:
  server:
    enabled: true
    replicas: 2
    scanInterval: 10m
    image: ""                      # optional; <repo>@sha256:<digest> (ADR-0018)
    tls:
      certManager: true            # Certificate from cert-manager's defaultIssuer, in the chart
      secretName: ""               # or bring your own TLS Secret (reference only)
    auth:
      mode: oidc                   # oidc | kubernetes (default)
      allowedGroups: ["platform-team"]   # both modes; required
      oidc:
        issuerURL: https://idp.example.com
        clientID: kaio
        clientSecretRef: { name: kaio-oidc }   # reference only; entry client-secret
        sessionKeyRef: { name: kaio-session }  # required in oidc mode; entry key, >= 32 bytes
        # redirectURL: https://kaio.example.com/oauth2/callback   # default from ingress.host
        # groupsClaim: groups
        # scopes: [email, profile]
    ingress:
      enabled: false
      host: kaio.example.com
```

### 4.2 Architecture
- Stateless HTTP server; **leader election** (Lease `kaio-server-scanner`;
  lease 15 s, renew 10 s, retry 2 s — ADR-0017) elects one replica to run
  scheduled doctor scans.
- Scan results are stored via the `Store` Kubernetes backend in `kaio-system`
  as **chunked** `ConfigMap`s (≤ 512 KiB each, one set per scan, labelled with
  scan ID; the last 3 scans kept, older ones deleted by the leader). Large
  clusters therefore never hit the object size limit; a later CRD can replace
  this without API changes. Reports contain no Secret data (same redaction as spec 300).
- **Audit view:** the server appends its own audit records (logins, API/MCP
  calls) to stdout (primary sink, ship to Loki/SIEM) **and** to a bounded ring
  buffer in `kaio-system` (last 1,000 records, same chunking) that backs the
  UI "Audit log" page. CLI `apply` records are visible there only when the CLI
  is configured with the same sink; otherwise the page links to the external sink.
- The REST API, Web UI handlers, and MCP tools all call the same core package
  (`pkg/`), never each other over HTTP.

### 4.3 Interfaces
| Path | Purpose | Auth |
|---|---|---|
| `/` … | Web UI (server-rendered, ADR-0008) | session cookie |
| `/api/v1alpha1/…` | REST JSON: `status`, `findings`, `findings/{id}`, `plan`, `knowledge/search`, `audit` | bearer |

| `/mcp` | MCP streamable HTTP, tools from spec 300 | bearer |
| `/metrics` | Prometheus metrics | separate port, NetworkPolicy-restricted |
| `/healthz`, `/readyz` | probes | none, separate port |

REST responses use the MCP envelope (spec 300 §4.2): KAIO's data apart from
untrusted cluster text, redacted. A finding's `{id}` is a hash of its rule and
resource, stable across scans; `findings` takes `addon`, `minSeverity`,
`security`, `limit` (≤ 500) and `offset`; `knowledge/search` takes `q` and
`limit`. Errors are `{"error": {code, message, hint}}` with 400, 401, 403, 404,
429, 502 (the server's identity was refused) or 504. Plain HTTP on the
metrics/probe port is allowed: it serves no user data and is restricted by
the NetworkPolicy (amended 2026-12-05, M8b).

**Web UI pages:** Overview (addon health, last scan, finding counts by
severity) · Findings (filter by addon/severity/area) · Finding detail
(evidence, remediation, knowledge doc, untrusted cluster text visibly marked)
· Plan preview (client-mode diff) · Knowledge search · Audit log (viewer sees
records without argument values) · Savings (`cost.*` findings with KAIO's
own monthly estimates, summed per currency and namespace; spec 230 §4.5).
Pages are plain HTML forms and links with no JavaScript: filters are GET
forms, pagination is links (amended 2026-12-06, M9: no htmx is vendored,
see `web/static/VENDOR.md`; the Savings view comes from spec 230).

### 4.4 Authentication & authorization
- **`oidc` mode (UI + API):** Authorization Code + PKCE; ID token validated
  (issuer, audience, signature via JWKS, expiry, nonce). Sessions are
  server-side state encoded in an encrypted, signed cookie (AES-GCM; key from a
  Secret referenced by name, rotated by restart); cookie `HttpOnly`, `Secure`,
  `SameSite=Lax`, 8 h absolute / 1 h idle timeout. Bearer tokens accepted on
  `/api` and `/mcp` are JWTs from the issuer whose audience includes the
  client ID (ID tokens or JWT access tokens; opaque tokens are refused). The
  session cookie is accepted on UI paths only. Routes `GET /login`,
  `GET /oauth2/callback`, `POST /logout`; the redirect URL defaults to
  `https://<ingress.host>/oauth2/callback` (amended 2026-12-05, M8d, ADR-0019).
- **`kubernetes` mode:** bearer tokens validated with `TokenReview`; group
  membership checked against `allowedGroups`. UI login via pasted token is
  **not** offered (tokens in browsers are discouraged).
- **Authorization (beta):** authenticated **and** in `allowedGroups` → `viewer`;
  otherwise 403. Empty `allowedGroups` is a configuration error (no implicit allow-all).
- **Local mode:** `kaio ui` runs the same server on the user's machine using
  their kubeconfig, bound to `127.0.0.1` only, with a random one-time token in
  the printed URL exchanged for a session cookie. The token is single-use
  and expires after 5 minutes; `GET /ui/login?token=` redeems it. The
  session cookie is `HttpOnly`, `SameSite=Strict` and, because the
  loopback listener is plain HTTP, not `Secure`; bearer tokens are refused
  in local mode (amended 2026-12-06, M9).
- CSRF: double-submit token on every state-changing request (login/logout).

### 4.5 Transport & headers
- TLS 1.2+ only (prefer 1.3), modern cipher suites; plain HTTP refused except
  loopback local mode. Certificates from cert-manager (wiring) or a referenced Secret.
- Headers on every response: CSP from ADR-0008, `Strict-Transport-Security`,
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `Permissions-Policy` (all features off), `Cross-Origin-Opener-Policy: same-origin`.
- Request limits: body 1 MiB, header 16 KiB, read/write timeouts, rate limit
  per identity (default 120 req/min UI+API, 60/min MCP).

### 4.6 Observability & audit
- Structured JSON logs (no tokens, cookies, or Authorization headers ever logged).
- Metrics: request counts/latency per route, scan duration, findings by severity,
  auth failures, rate-limit rejections.
- Audit records (AuditSink): logins/logouts, API and MCP calls (spec 300 §4.5 fields).

## 5. Security considerations
- **Blast radius:** server identity is `kaio-reader`; compromise yields read
  access to non-Secret cluster state, nothing more.
- **Secrets:** OIDC client secret and session key come from Secrets
  **referenced by name**, mounted into the pods as read-only files; the
  server has no `secrets` permission at all (amended 2026-12-05, M8d,
  ADR-0019: narrower than a Role with `get` on the two Secrets).
- **Prompt injection / XSS:** untrusted cluster text rendered only through
  `html/template` escaping, inside visually marked blocks; never as HTML.
- **CSRF/clickjacking:** CSRF tokens, `frame-ancestors 'none'`.
- **Session security:** encrypted cookies, rotation on login, idle/absolute timeouts.
- **Supply chain:** no npm and no JavaScript in the UI (amended 2026-12-06, M9: htmx is not needed, so nothing is vendored); image distroless + signed.
- **Threat model:** STRIDE analysis for the server is part of spec 400.

## 6. Acceptance Criteria
- [x] AC1: With `server.enabled: true`, `kaio apply` on kind deploys 2 Ready replicas; deleting the leader causes the other to take over scans within 30 s.
- [x] AC2: The server ServiceAccount can perform no write and no `secrets` access (RBAC test via `SubjectAccessReview`; amended 2026-12-05, M8d: the two OIDC Secrets are mounted, so no exception is needed).
- [x] AC3: Every UI page, API route, and `/mcp` returns 401 without credentials, and 403 for an authenticated identity outside `allowedGroups` (M8b: API, `/mcp` and every other path; UI pages re-checked in M9).
- [x] AC4: Config with `server.enabled: true` and empty `auth.allowedGroups` fails validation with `E_SERVER_AUTH`, in either auth mode (amended 2026-12-05, M8a: `allowedGroups` moved from `auth.oidc` to `auth`, which also serves `kubernetes` mode).
- [x] AC5: OIDC login with a mock IdP succeeds; tokens with wrong audience, issuer, nonce, or expired are rejected.
- [x] AC6: All responses carry the headers in §4.5; CSP blocks an injected inline script (browser test).
- [x] AC7: An event containing `<script>` and injection text renders escaped inside a marked untrusted block (E6 in browser).
- [x] AC8: No response, log line, metric label, or audit record contains canary Secret values, session cookies, or bearer tokens (E7 extended; M8c: API, `/mcp`, logs and metrics on kind; session cookies re-checked in M9).
- [x] AC9: MCP over `/mcp` passes the spec 300 contract tests with bearer auth.
- [x] AC10: Plain HTTP is refused when bound to a non-loopback address.
- [x] AC11: `kaio ui` binds only to 127.0.0.1; the one-time token works once and then expires.
- [x] AC12: Rate limits return 429 with `Retry-After` when exceeded.
- [x] AC13: Container runs as non-root with read-only root filesystem and no capabilities (pod spec test + Kyverno `restricted` policies pass; amended 2026-12-05, M8c: the kind e2e runs the pods in a namespace enforcing the `restricted` Pod Security Standard, which checks the same controls without installing Kyverno).
- [x] AC14: Web UI pages meet WCAG 2.1 AA color contrast and are keyboard navigable (automated check in headless Chrome; amended 2026-12-06, M9: an in-repo script checks contrast of every rendered text against its painted background in light and dark schemes, `lang`, landmarks, headings, labels and names, and Tab order with a visible focus ring, instead of vendoring axe-core; `web/css_test.go` also checks the palette).
- [x] AC15: The server identity can write only `leases` and `configmaps` in `kaio-system`; any write elsewhere is denied (SubjectAccessReview matrix test).
- [ ] AC16: With NetworkPolicy enforced (kind + Calico in CI), egress to any destination other than DNS, API server, Prometheus, and the configured IdP fails.
- [x] AC17: A scan producing > 2 MiB of findings is stored in multiple chunks ≤ 512 KiB, read back losslessly, and only the last 3 scans remain.

## 7. Alternatives considered
- **SPA frontend:** see ADR-0008.
- **Basic auth / static tokens:** weak for shared deployments; not offered.
- **Server with applier identity for richer plans:** violates ADR-0007 read-only beta.

## 8. Open questions
- None blocking; agent-harness write tiers are a post-beta spec.
