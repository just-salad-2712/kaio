# kaio-server: the shared, read-only API (preview)

`kaio server` runs kaio-server (spec 500): a read-only REST API and an MCP
endpoint that a team shares, with doctor scans run in the background. The Helm
chart installed by `spec.server.enabled: true` runs it in `kaio-system` (M8c);
you can also run it locally against a kubeconfig to try it.

```yaml
spec:
  server:
    enabled: true
    scanInterval: 10m
    auth:
      mode: kubernetes             # default; oidc arrives later
      allowedGroups: ["platform-team"]
```

```sh
# Locally, plain HTTP on loopback only:
kaio server -f kaio.yaml --listen 127.0.0.1:8080 --metrics-listen 127.0.0.1:9090
# Anywhere else, TLS is required (the files are reloaded when they change):
kaio server -f kaio.yaml --tls-cert tls.crt --tls-key tls.key
```

## Authentication

Every path, including unknown ones, needs `Authorization: Bearer <token>`.
In `kubernetes` mode the token is checked with a `TokenReview` (results are
cached for a minute by token hash; tokens are never stored or logged) and the
user must be in one of `allowedGroups`:

| Situation | Status |
|---|---|
| no or invalid token | 401 with `WWW-Authenticate: Bearer` |
| valid token, not in `allowedGroups` | 403 (audited) |
| over the rate limit (120/min API, 60/min MCP, per identity) | 429 with `Retry-After` |

## REST API (`/api/v1alpha1`)

| Route | Returns |
|---|---|
| `GET status` | installation record and addon readiness |
| `GET findings?addon=&minSeverity=&security=&limit=&offset=` | findings of the latest scan (all rules; `security=false` hides security rules) |
| `GET findings/{id}` | one finding with its knowledge document; IDs are stable across scans |
| `GET plan` | a client-mode plan summary |
| `GET knowledge/search?q=&limit=` | knowledge pack search |
| `GET audit` | the last 1,000 audit records of all replicas, without argument values |

Responses use the same envelope as MCP: KAIO's data in `data`, text copied
from the cluster in `clusterData` (untrusted, cleaned and redacted). Errors are
`{"error": {"code", "message", "hint"}}`.

## MCP over HTTP

`/mcp` serves the tools of `kaio mcp serve` over streamable HTTP (stateless),
with the same bearer authentication. Each call is audited with the
authenticated user as actor.

## Scans, audit and metrics

- Replicas elect a leader (Lease `kaio-server-scanner`) that runs doctor every
  `scanInterval` and stores the last 3 reports in ConfigMaps in `kaio-system`.
  Before the first scan, findings come from a live run.
- Logs are JSON lines on stdout; audit records are the lines with `"kind":"audit"`.
- `/metrics`, `/healthz` and `/readyz` are on `--metrics-listen` (plain HTTP;
  restrict it with a NetworkPolicy). Metric labels are routes, methods,
  status codes and severities only.
