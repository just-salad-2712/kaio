# ADR-0014: License policy by distribution mode (supersedes ADR-0011 §2 "License" row)

- **Status:** accepted
- **Date:** 2026-12-04

## Context
ADR-0011 disallowed AGPL for every integrated component. But the beta's
`monitoring` addon (kube-prometheus-stack) deploys **Grafana**, which is
AGPL-3.0 since 2021 (as are Loki and Tempo). AGPL-3.0 is OSI-approved free
software; its network clause matters when a *modified* version is offered
over a network. KAIO never modifies or links these components — it installs
unmodified upstream charts/images that run as separate programs. The rule
was therefore both self-contradictory and stricter than "open source" requires.
Separately, some organizations (e.g. regulated ones) forbid AGPL internally.

## Decision
1. **Code inside KAIO** (Go modules linked into binaries, vendored assets such
   as htmx, anything in KAIO images): permissive only — Apache-2.0, MIT,
   BSD-2/3-Clause, ISC; MPL-2.0 allowed at file level, unmodified. No GPL/AGPL/LGPL.
   Enforced by dependency review (CI) and SBOM checks.
2. **Separately deployed components** installed by KAIO from upstream,
   unmodified (charts/images): any **OSI-approved** license, including
   copyleft (GPL, AGPL, MPL). Still **never** non-OSI licenses: BUSL/BSL,
   SSPL, Elastic License, Commons Clause, "source-available".
3. **Organization policy:** `spec.policy.licenses.deny` (SPDX list, e.g.
   `[AGPL-3.0-only, AGPL-3.0-or-later]`). Validation fails with
   `E_LICENSE_DENIED` naming the component, and suggests the alternative
   where KAIO has one (e.g. `monitoring.grafana.enabled: false`).
4. The compat matrix records the SPDX license of every component **and**
   sub-component that ships its own image (e.g. Grafana inside
   kube-prometheus-stack) so the deny policy is accurate.
5. Rules of ADR-0011 §1, §3, §4 remain; this ADR replaces only the
   "License" criterion of §2 and updates the inventory below.

| Component | License | Allowed under (2) |
|---|---|---|
| Grafana (in kube-prometheus-stack) | AGPL-3.0 | yes; deny-able, can be disabled |
| Loki, Tempo (future logs/traces options) | AGPL-3.0 | yes; deny-able; Apache-2.0 alternatives offered |
| Vault | BUSL-1.1 | **no** (non-OSI) — API integration only |

## Consequences
- The beta monitoring stack is consistent with policy; banks that forbid AGPL
  can disable Grafana and use other dashboards.
- Every observability choice in v0.2 offers at least one permissive-licensed option.
- Spec 100 gains `spec.policy.licenses.deny` and `monitoring.grafana.enabled`;
  implementation tracked in the compat-matrix milestone.
