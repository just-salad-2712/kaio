# ADR-0010: Platform support tiers and beta scope freeze

- **Status:** accepted
- **Date:** 2026-12-04

## Context
The first adopters run self-hosted Kubernetes and Amazon EKS. AKS and GKE
matter later. Beta scope has grown (ADR-0007 Web UI, ADR-0009 GitOps,
spec 220 issuers, spec 230 storage); without a freeze the beta keeps slipping.

## Decision

### 1. Support tiers
| Tier | Platforms | Meaning |
|---|---|---|
| **1** | Self-hosted: kubeadm, k3s, RKE2 · **Amazon EKS** | Tested in CI/nightly; bugs block releases; platform-specific features (e.g. EBS CSI, IRSA, kubeadm cert checks) |
| **2** | AKS, GKE | Best effort; no platform-specific features in beta; bugs fixed when reported |

### 2. Test matrix
- Every PR: kind (stands in for kubeadm) and k3s, three newest Kubernetes minors.
- Nightly + before each beta tag: EKS via a GitHub Actions workflow that
  assumes an AWS IAM role through GitHub OIDC (no static AWS keys), creates a
  short-lived cluster, runs e2e + evals, and always tears down. Requires the
  maintainer to provision the IAM role and budget; until then EKS is
  validated manually and recorded in the release notes.
- RKE2: validated manually before beta tags.

### 3. Beta scope freeze
Beta scope = spec 001, 100, 200, 210, 220, 230, 300, 400, 500 (as amended).
New feature ideas go to the v0.2 backlog unless the maintainer explicitly
overrides this ADR. Bug fixes, security fixes, and spec corrections are not
scope changes.

## Consequences
- Platform-specific code paths are limited to Tier 1 in beta.
- EKS testing costs money and needs one-time AWS setup by the maintainer.
- Predictable path to `v0.1.0-beta.1`.
