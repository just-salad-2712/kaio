# ADR-0013: Define "read-only" for kaio-server precisely

- **Status:** accepted (clarifies ADR-0007)
- **Date:** 2026-12-04

## Context
ADR-0007 says nothing in the beta server can change the cluster and that the
server runs as `kaio-reader` only. Implementing spec 500 requires the server to
persist its own state: a leader-election `Lease`, scan reports, and an audit
buffer for the UI (ADR-0005 `Store`, Kubernetes backend). Taken literally,
ADR-0007 forbids this.

## Decision
"Read-only" means: **the server never creates, modifies, or deletes any object
outside its own namespace (`kaio-system`), and never touches workloads,
addons, or user resources.** Concretely:
1. Cluster-wide identity: `kaio-reader` (spec 200 §4.8), unchanged.
2. One namespaced Role in `kaio-system`: `leases` get/create/update;
   `configmaps` get/list/watch/create/update/delete (KAIO-labelled reports and
   audit buffer); `get` on the two named Secrets (OIDC client secret, session key).
3. Tests assert the full permission matrix (spec 500 AC15).
4. Anything that changes the platform (apply, approvals, autoscale actions)
   remains outside the server: CLI with the applier identity, Argo CD, or
   dedicated upstream controllers (e.g. pvc-autoresizer).

## Consequences
- HA and the UI audit/report features are implementable without weakening
  the security model.
- A compromised server can tamper only with KAIO's own derived data, which is
  regenerated each scan and mirrored to an off-cluster audit sink (spec 400 T20).
