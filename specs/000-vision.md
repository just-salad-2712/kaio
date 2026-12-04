---
spec: 000
title: Vision & scope
status: review
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [ADR-0002, ADR-0003, ADR-0004, ADR-0005]
---

# Vision & scope

## Vision statement
> **KAIO turns platform-addon know-how into code: declare the addons you want,
> and KAIO installs, wires, upgrades and diagnoses them safely — even in
> air-gapped, regulated clusters.**

## 1. Problem
Installing one Helm chart is easy. Running a *platform* of addons is not.
The hard part is the **glue between addons**, which today lives in senior
engineers' heads and internal wikis:

- **Ordering** — cert-manager CRDs and webhook must be ready before Istio
  requests certificates; Prometheus Operator CRDs before any `ServiceMonitor`.
- **Cross-addon wiring** — Istio using cert-manager as CA, KEDA scaling on
  Prometheus metrics, mesh telemetry exported to OpenTelemetry.
- **Compatibility** — addon versions vs. Kubernetes versions vs. each other;
  upgrades break silently.
- **Health ≠ Running** — certificates near expiry, mTLS left `PERMISSIVE`,
  ScaledObjects pointing at broken queries.
- **Restricted environments** — air-gap, audit, least privilege are bolted on.

## 2. Positioning
Helmfile and Argo CD are **delivery tools**: they deploy what you describe but
do not understand what the addons *are*. KAIO is the **platform-knowledge
layer** on top — it generates for them, it does not replace them.

| | Helmfile | Argo CD | KAIO |
|---|---|---|---|
| Deploy many charts | ✅ | ✅ | ✅ (via Helm SDK or Argo CD) |
| Continuous sync / drift | ❌ | ✅ | delegates to Argo CD |
| Built-in addon dependency graph | manual `needs` | manual sync-waves | ✅ |
| Cross-addon wiring | ❌ | ❌ | ✅ |
| Compatibility checks before upgrade | ❌ | ❌ | ✅ |
| Misconfiguration diagnosis (`doctor`) | ❌ | Healthy/Degraded only | ✅ |

**Pillars (in priority order):**
- **A. Platform knowledge (core)** — dependency graph, wiring, compat matrix, doctor rules.
- **C. Regulated-ready (design principle)** — air-gap, audit log, least-privilege
  RBAC, signed artifacts, no Secret exposure. Applies to every feature.
- **B. Ops & AI (built on A)** — `doctor`, troubleshooting, MCP server
  (read-only by default).

## 3. Goals
- One declarative `kaio.yaml` describes the addon platform; desired state lives in Git.
- Dependency-aware `plan` / `apply` with compatibility checks.
- `doctor`: actionable findings per addon and across addons.
- `direct` (Helm SDK) and `gitops` (Argo CD) delivery modes.
- Safe MCP server: read-only by default; writes need an approved plan.
- Extensible without forking: built-in addons, Addon Packs (OCI), gRPC plugins.
- One core API (`pkg/`) shared by CLI, MCP, and future Web UI — no business
  logic in command handlers.

## 4. Non-goals
- Provisioning clusters (Terraform / Cluster API do that).
- Deploying business applications.
- Replacing Argo CD / Flux.
- Breadth over depth: many shallow addons are worse than few deep ones.

## 5. Roadmap shape (not commitments)
| Stage | Scope |
|---|---|
| MVP (`v0.1`) | CLI, 3–4 deep addons, `plan/apply/status/doctor`, `direct` mode, read-only MCP (stdio) |
| `v0.2–0.3` | `gitops` mode, Addon Packs, more addons, compat matrix automation |
| `v0.4+` | `kaio-server`: MCP over HTTP, write tools with approvals, HA (stateless + leader election) |
| later | Web UI, pluggable SQL/etcd storage backends, DR verification (`kaio dr verify`), multi-cluster |

Architecture constraints already decided: Go-first (ADR-0004); desired state
in Git, runtime state behind a pluggable `Store` with Kubernetes CRDs as
default backend (ADR-0005).

## 6. Target users
- Platform / DevOps engineers running 1–N clusters (AKS, EKS, GKE, kind/k3d).
- Teams in regulated environments needing air-gap, audit, least privilege.

## 7. Success criteria (MVP)
- Empty cluster → healthy, correctly wired addon set with one `kaio apply`.
- Re-running `kaio apply` makes no changes (idempotent).
- `kaio doctor` detects the misconfigurations listed in spec 001.
- An MCP client can query status/doctor with read-only RBAC only.
- No Secret values appear in any CLI output, log, or MCP response.

## 8. Open questions
- ~~Q1: Primary differentiator~~ → resolved: §2 (A core, C principle, B on top).
- Q2: MVP addon set — which 3–4? → spec 001.
- Q3: `direct` only in MVP, `gitops` in v0.2? (proposed above)
- Q4: Config format: CRD-style `apiVersion/kind` from day one + JSON Schema? → spec 010.
