---
spec: 002
title: Personas & use cases
status: accepted
authors: ["@just-salad-2712"]
created: 2026-12-04
related: [spec-000, spec-001, ADR-0006]
---

# Personas & use cases

## 1. Problem
Specs need a shared answer to "who is this for and what are they trying to
do?" so features are judged against real jobs, not wish lists.

## 2. Goals
- Define the primary personas and their top jobs-to-be-done.
- Map each use case to a KAIO capability and the release that delivers it.

## 3. Non-goals
- Market sizing or pricing.
- Personas for application developers (they consume the platform, not KAIO).

## 4. Personas

### P1 — Platform engineer ("builds the platform")
Runs 1–N clusters; owns cert-manager, mesh, autoscaling, observability.
**Pains:** glue between addons, upgrade fear, snowflake clusters.
**Wants:** one declarative file, safe upgrades, the same platform everywhere.

### P2 — Security / DevSecOps engineer ("keeps it safe and compliant")
Owns policies, posture, audits, evidence for auditors.
**Pains:** misconfigurations discovered late, manual evidence collection,
tools that need broad privileges.
**Wants:** posture checks in CI (SARIF), least privilege, audit trail, air-gap.

### P3 — SRE / on-call ("fixes it at 3 a.m.")
Diagnoses incidents across addons.
**Pains:** "pods are Running but it's broken", scattered runbooks.
**Wants:** fast, evidence-backed diagnosis and the right runbook.

### P4 — AI agent / assistant ("acts for a human")
An MCP client (chat assistant or autonomous agent) used by P1–P3.
**Pains (for its operators):** no reliable context, no safe way to act.
**Wants:** structured evidence, knowledge retrieval, tiered permissions,
approvals, audit.

### P5 — Enterprise adopter ("approves the tool")
Architecture/security review board in a regulated organization.
**Wants:** threat model, signed releases, SBOM, support policy, no data
egress, read-only adoption path first.

## 5. Use cases

| ID | Persona | Use case | KAIO capability | Release |
|---|---|---|---|---|
| UC1 | P1 | Bootstrap a new cluster's addon platform | `kaio apply` with DAG + wiring | MVP |
| UC2 | P1 | Know what will change before applying | `kaio plan` diff | MVP |
| UC3 | P1 | Upgrade an addon or Kubernetes safely | compat check in `plan` | MVP (check), v0.2 (guided upgrade) |
| UC4 | P2 | Scan platform posture in CI | `kaio doctor --security -o sarif` | MVP |
| UC5 | P2 | Install in an air-gapped cluster | `kaio mirror` + registry overrides | MVP |
| UC6 | P2 | Prove who changed what | audit log (`AuditSink`) | MVP (local), v0.4 (SIEM) |
| UC7 | P3 | Diagnose a broken addon | `kaio doctor` findings with evidence + remediation | MVP |
| UC8 | P3 | Find the right runbook | knowledge search (BM25) incl. local runbooks | MVP |
| UC9 | P4 | Assistant answers "why is X broken?" | MCP read tools + knowledge, untrusted-data labelling | MVP |
| UC10 | P4 | Agent proposes and applies a fix safely | plan → approve → apply tiers, policy gate | v0.4 |
| UC11 | P1 | Manage via GitOps | `gitops` mode → Argo CD PRs | v0.2 |
| UC12 | P1 | Add an internal addon without forking | private Addon Pack (OCI) | v0.3 |
| UC13 | P5 | Adopt in read-only mode first | Observe step (spec 000 §6) | MVP |

## 6. Security considerations
Personas P4 and P5 drive the security model: every use case must state its
permission tier (read / plan / apply) and what data leaves the cluster
(default: nothing beyond the user's own MCP client).

## 7. Acceptance Criteria
- [ ] AC1: Every MVP use case (UC1, UC2, UC3-check, UC4–UC9, UC13) is covered by
  at least one Acceptance Criterion in spec 001.
- [ ] AC2: Every new spec lists the persona(s) and use case IDs it serves.

## 8. Open questions
- Should P5 get a dedicated "adoption kit" doc (security whitepaper) before v0.1?
