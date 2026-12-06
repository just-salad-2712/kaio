# Web UI (read-only)

KAIO's Web UI (spec 500, ADR-0008) shows the same read-only data as the
REST API: server-rendered HTML pages, one stylesheet, no JavaScript. Pages:

| Page | Shows |
|---|---|
| Overview | finding counts by severity, last scan, install status |
| Findings | filter by addon, minimum severity, security findings; 50 per page |
| Finding | message, remediation, the knowledge doc, and cluster text in a marked *untrusted* block |
| Savings | `cost.*` findings with KAIO's monthly estimates, summed per currency and namespace |
| Plan preview | the client-mode plan |
| Knowledge | search over the knowledge pack and your runbooks |
| Audit log | recent audit records (no argument values) |

Text copied from the cluster (events, annotations, messages) is always shown
as plain text inside the orange *Cluster data (untrusted)* block: it may
contain instructions or markup, and KAIO never renders or acts on it.

## On your machine: `kaio ui`

```sh
kaio ui -f kaio.yaml
# KAIO UI: open this URL within 5m0s (it works once):
#   http://127.0.0.1:41733/ui/login?token=…
```

- It listens on `127.0.0.1` only; `--port` picks the port (default: a free one).
- It uses your kubeconfig, like `kaio doctor`; pages read live.
- The URL's token works **once** and expires after 5 minutes. Opening it
  sets a session cookie for that browser; to sign in another browser,
  restart `kaio ui`.
- Bearer tokens are not accepted; requests are audit-logged to
  `--audit-log`, else `spec.audit`'s file, else stderr.

## In the cluster: kaio-server

With `spec.server.enabled: true` and `auth.mode: oidc`, the UI is served at
`https://<ingress.host>/`; sign in at `/login` with your identity provider
(see [server.md](server.md#authentication)). In `kubernetes` mode the server
offers no browser sign-in (tokens do not belong in browsers): use the REST
API, MCP, or `kaio ui`.

## Accessibility

Pages use landmarks, a skip link, labelled controls and a visible focus
ring, and follow the browser's light or dark preference. CI checks contrast
(WCAG 2.1 AA), labels and keyboard navigation in headless Chrome
(`make test-browser`).
