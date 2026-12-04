---
spec: 000
title: Vision & scope
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [ADR-0002, ADR-0003, ADR-0004, ADR-0005, ADR-0006, spec-001, spec-002]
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
- **B. Safe AI operations: knowledge + harness (built on A)** — KAIO is the
  retrieval source and the guardrail layer for AI agents on Kubernetes:
  `doctor` evidence, knowledge search, MCP tools behind tiered permissions,
  approvals, and audit. No embedded LLM (ADR-0006).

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

> Superseded for v0.1 by ADR-0007: the first public milestone is `v0.1.0-beta`
> including a read-only `kaio-server` and Web UI.
> Post-beta themes: v0.2 Security & Ops · v0.3 Traffic & Observability ·
> v0.4 Cost & Scale — see `docs/roadmap/backlog-v0.2.md` (post-beta roadmap).
| Stage | Scope |
|---|---|
| MVP (`v0.1`) | CLI, 3–4 deep addons, `plan/apply/status/doctor`, `direct` mode, read-only MCP (stdio) |
| `v0.2–0.3` | `gitops` mode, Addon Packs, more addons, compat matrix automation |
| `v0.4+` | `kaio-server`: MCP over HTTP, agent harness plan/apply tiers with approvals, vector retrieval (optional), HA (stateless + leader election) |
| later | Web UI, pluggable SQL/etcd storage backends, DR verification (`kaio dr verify`), multi-cluster |

Architecture constraints already decided: Go-first (ADR-0004); desired state
in Git, runtime state behind a pluggable `Store` with Kubernetes CRDs as
default backend (ADR-0005).

## 6. Enterprise adoption path
KAIO is incubated as open source, then adopted by organizations — including
regulated ones. Adoption must be possible **without forking** and in steps of
increasing risk:

| Step | What KAIO does | Cluster changes |
|---|---|---|
| 1. Observe | `doctor`, `doctor --security`, MCP read-only | none |
| 2. Plan | generates plans / GitOps PRs; humans apply via existing pipelines | none by KAIO |
| 3. Apply | applies in dev/staging, then production, via approvals | yes, gated |

**What enterprises need from KAIO (tracked as specs):**
- Threat model, security design docs, vulnerability-disclosure SLA, support/LTS policy.
- Signed releases, SBOM, provenance; OpenSSF Best Practices + Scorecard.
- Control mapping: which KAIO controls support common frameworks
  (e.g. ISO 27001, PCI DSS, local banking regulators).
- Organization-specific content kept **outside** this repo: private Addon
  Packs, policy packs, internal runbooks indexed locally, custom profiles.

Organization-specific identifiers never enter this public repository
(see CONTRIBUTING.md, Leak prevention).

## 7. Target users
- Platform / DevOps engineers running 1–N clusters (AKS, EKS, GKE, kind/k3d).
- Teams in regulated environments needing air-gap, audit, least privilege.

## 8. Success criteria (MVP)
- Empty cluster → healthy, correctly wired addon set with one `kaio apply`.
- Re-running `kaio apply` makes no changes (idempotent).
- `kaio doctor` detects the misconfigurations listed in spec 001.
- An MCP client can query status/doctor with read-only RBAC only.
- No Secret values appear in any CLI output, log, or MCP response.

## 9. Open questions
- ~~Q1: Primary differentiator~~ → resolved: §2 (A core, C principle, B on top).
- ~~Q2: MVP addon set~~ → resolved: cert-manager, kube-prometheus-stack, KEDA, Kyverno (spec 001).
- ~~Q3~~ → `direct` only in MVP; `gitops` in v0.2.
- Q4: Config format: CRD-style `apiVersion/kind` from day one + JSON Schema? → spec 100.
- Q5: Project model (pure OSS / open-core / OSS + services) and governance → ADR-0007 (later).
