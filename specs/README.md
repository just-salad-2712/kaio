# Specs

Every non-trivial KAIO feature is specified here **before** it is built.

| # | Spec | Status |
|---|------|--------|
| 000 | [Vision & scope](000-vision.md) | accepted |
| 001 | [MVP scope & acceptance criteria](001-mvp-scope.md) | accepted |
| 002 | [Personas & use cases](002-personas-and-use-cases.md) | accepted |
| 100 | [`kaio.yaml` config schema (v1alpha1)](100-config-schema.md) | implemented |
| 200 | [Addon interface, DAG, wiring & lifecycle engine](200-addon-engine.md) | accepted |
| 210 | [GitOps render & OCI chart for kaio-server](210-gitops-render.md) | accepted |
| 220 | [cert-manager managed ClusterIssuers](220-cert-manager-issuers.md) | accepted |
| 230 | [Storage — CSI, StorageClasses, PVC autoscaling, rightsizing, doctor](230-storage.md) | accepted |
| 300 | [MCP server (read-only tier)](300-mcp-server.md) | accepted |
| 400 | [Threat model (STRIDE)](400-threat-model.md) | accepted |
| 500 | [kaio-server & read-only Web UI (beta)](500-server-and-web-ui.md) | accepted |

## Rules
- Copy [`_template.md`](_template.md) → `NNN-short-title.md`.
- Numbering: `0xx` product/scope, `1xx` config & API, `2xx` addons & plugins, `3xx` MCP, `4xx` security & supply chain, `5xx` server & UI.
- Status: `draft → review → accepted → implemented` (or `rejected`).
- Acceptance Criteria must be testable — they become test cases.
