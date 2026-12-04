# ADR-0011: Integrate truly open components; build what is KAIO's own value

- **Status:** accepted (§2 "License" row superseded by ADR-0014)
- **Date:** 2026-12-04

## Context
KAIO is open source and must stay freely usable, forkable, and redistributable.
It is not meant to be a bundle of other people's addons: its value is the
platform knowledge on top (dependency graph, wiring, compatibility, doctor,
knowledge, agent harness, render, UI). Some well-known infrastructure
projects have moved to non-open licenses (e.g. HashiCorp Vault under BUSL),
so "popular" is not the same as "open".

## Decision

### 1. Always build (KAIO's core)
Engine (DAG, plan/apply, render), wiring, compat matrix, doctor rules,
knowledge pack and search, MCP server and agent harness, kaio-server and Web UI.

### 2. Integrate a third-party component only if all hold
| Criterion | Requirement |
|---|---|
| License | OSI-approved and compatible with distributing KAIO under Apache-2.0: Apache-2.0, MIT, BSD, ISC, MPL-2.0 (unmodified use). **Not allowed:** BUSL/BSL, SSPL, Elastic License, Commons Clause, AGPL, "source-available". |
| Governance | Neutral foundation (CNCF/LF) preferred; otherwise ≥ 2 maintaining organizations or a clear fork path. |
| Health | Release within the last 6 months; published security policy. |
| Supply chain | Digest-verifiable charts/images; signatures preferred. |
| Fit | Solves the problem without pulling in large surface KAIO does not need. |

Otherwise: **build it** inside KAIO (if within scope) or leave it out.

### 3. Continuous enforcement
- Every compat-matrix entry records `license` (SPDX) and `upstream`; a CI test
  fails if a license is not on the allowlist above.
- On every version bump, the license is re-checked; if upstream relicenses,
  KAIO pins the last open version and an ADR decides: open fork, replacement, or removal.
- External services users bring (e.g. their own Vault) are integrated **by API
  only**; KAIO never ships or installs non-open software.

### 4. Current inventory
| Component | License (SPDX) | Decision |
|---|---|---|
| cert-manager | Apache-2.0 | integrate (CNCF) |
| kube-prometheus-stack / Prometheus Operator | Apache-2.0 | integrate (CNCF) |
| KEDA | Apache-2.0 | integrate (CNCF) |
| Kyverno + kyverno-policies | Apache-2.0 | integrate (CNCF) |
| aws-ebs-csi-driver | Apache-2.0 | integrate |
| local-path-provisioner | Apache-2.0 | integrate |
| pvc-autoresizer | Apache-2.0 | integrate |
| Velero (v0.2 backup) | Apache-2.0 | integrate later (CNCF Sandbox since 2026) |
| Vault server | BUSL-1.1 | **do not ship**; issuer integration by API only; OpenBao (MPL-2.0 fork) supported as the open option |
| Doctor, knowledge, harness, UI, render | — | build |

## Consequences
- Users can always run the full KAIO stack with only open-source software.
- Some upstream changes (relicensing) trigger forced decisions, recorded as ADRs.
- License metadata becomes part of the compat matrix and is tested.
