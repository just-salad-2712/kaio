---
spec: 000
title: Vision & scope
status: draft
authors: ["@just-salad-2712"]
created: 2026-12-04
related: []
---

# Vision & scope

## 1. Problem
Platform teams repeatedly hand-assemble the same Kubernetes addon stack
(cert-manager, service mesh, autoscaling, observability, secrets). The pain is
not installing one chart — it is the **glue**:

- install order and cross-addon wiring (e.g. Istio CA ↔ cert-manager, KEDA ↔ Prometheus)
- version compatibility across addons and Kubernetes versions
- answering "is the platform healthy and correctly configured?"
- doing all of this in restricted / air-gapped environments

> **Open:** sharpen the delta vs. Helmfile, ArgoCD app-of-apps, and
> Rancher/OpenShift-style bundles. What does KAIO do that they don't?

## 2. Goals
- One declarative file (`kaio.yaml`) describes the addon platform.
- Dependency-aware plan/apply with compatibility checks.
- `doctor`: actionable health and misconfiguration findings per addon.
- Works in `direct` (Helm SDK) and `gitops` (ArgoCD) modes.
- Safe AI integration via an MCP server, read-only by default.
- Extensible without forking (Addon Packs, plugins).

## 3. Non-goals (for now)
- Provisioning clusters (use Terraform/Cluster API).
- Deploying business applications.
- Replacing ArgoCD/Flux — KAIO generates for them, not instead of them.
- A web UI (CLI/TUI + MCP first).

## 4. Target users
- Platform / DevOps engineers running 1–N clusters (AKS, EKS, GKE, kind/k3d).
- Regulated environments needing air-gap, audit, and least privilege.

## 5. Success criteria (MVP)
- From empty cluster to healthy cert-manager + monitoring + KEDA in one `kaio apply`.
- `kaio doctor` catches ≥ N common misconfigurations (list in spec 001).
- An MCP client can query status/doctor without any write permission.

## 6. Open questions
- Q1: Primary differentiator vs. Helmfile + ArgoCD?
- Q2: MVP addon set — which 3–4?
- Q3: `direct` and `gitops` both in MVP, or `direct` first?
- Q4: Config format: plain YAML + JSON Schema, or CRD-style (`apiVersion/kind`) from day one?
