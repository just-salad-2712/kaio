# ADR-0009: Beta adds GitOps render and an OCI chart for kaio-server

- **Status:** accepted (extends ADR-0007)
- **Date:** 2026-12-04

## Context
Target organizations deploy everything through Helm and Argo CD; tools that
need their own write credentials or manual CLI installs are hard to adopt.
ADR-0007 scoped the beta without any GitOps support (planned for v0.2).

## Decision
1. The beta additionally includes:
   - `kaio render --format argocd|manifests` and `delivery.mode: gitops` (spec 210);
   - the `kaio-server` Helm chart published as a signed OCI artifact.
2. In gitops mode KAIO has no write identity; Argo CD (or Flux/kubectl for
   `manifests`) applies changes.
3. Still v0.2: automated PRs, sync-status and drift reporting.
4. Spec 100 is amended: `delivery.mode: gitops` and `delivery.argocd` become
   valid in v1alpha1 (AC9 of spec 100 changes accordingly).

## Consequences
- Adoption path step 2 ("Plan") is available at beta for GitOps shops.
- The pure `Render`/`Wiring` design of spec 200 is reused; little new engine code.
- More release artifacts to sign and verify (chart).
