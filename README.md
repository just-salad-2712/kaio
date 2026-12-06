# KAIO — Kubernetes All-In-One

> One CLI + MCP server to install, upgrade, and diagnose the Kubernetes platform addons you always end up running: cert-manager, Istio, KEDA, Prometheus/Grafana/Loki, OpenTelemetry, External Secrets, and more.

**Status:** 🚧 Pre-alpha — spec phase. No code yet. See [`specs/`](specs/).

## Why KAIO?

Every platform team rebuilds the same glue: install order, version compatibility, cross-addon wiring (Istio CA ↔ cert-manager, KEDA ↔ Prometheus), and "is it healthy?" checks. KAIO packages that knowledge:

- **Declarative** — one `kaio.yaml` describes your addon stack.
- **Dependency-aware** — addons are applied in DAG order with compatibility checks.
- **Two modes** — `direct` (Helm SDK) or `gitops` (renders ArgoCD Applications, opens PRs).
- **Doctor** — built-in health and misconfiguration checks per addon.
- **Extensible** — built-in addons, declarative Addon Packs (OCI), or gRPC plugins.
- **AI-ready, safely** — `kaio mcp serve` exposes read-only tools by default; writes require an approved plan.
- **Air-gap friendly** — private registries, chart mirrors, digest pinning.

## Quick look

```yaml
# kaio.yaml (kaio init writes a commented one)
apiVersion: kaio.io/v1alpha1
kind: Platform
metadata:
  name: demo-cluster
spec:
  profile: production
  addons:
    cert-manager: { enabled: true }
    monitoring:   { enabled: true }
    keda:         { enabled: true }
    kyverno:      { enabled: true }
```

```bash
kaio plan       # show what will change
kaio apply      # apply in dependency order, with wiring
kaio doctor     # health + misconfiguration checks
kaio mcp serve  # read-only MCP server for AI assistants (stdio)
kaio ui         # read-only Web UI on 127.0.0.1
```

Start with the [quickstart](docs/quickstart.md) (tested in CI on kind);
verify downloads with [docs/user/verify.md](docs/user/verify.md).

## How this project is built

KAIO is **spec-driven**: every feature starts as a spec in [`specs/`](specs/), gets reviewed, and only then is implemented. Architecture decisions are recorded as ADRs in [`docs/adr/`](docs/adr/). See [CONTRIBUTING.md](CONTRIBUTING.md).

## Security

Please do **not** open public issues for vulnerabilities. See [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
