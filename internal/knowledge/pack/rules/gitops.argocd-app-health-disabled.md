---
title: "Argo CD Application health check disabled"
rule: gitops.argocd-app-health-disabled
---

## Cause

Since Argo CD 1.8, Application resources have no built-in health assessment. kaio render orders addons in sync-waves; Argo CD only waits for a wave's child Applications to be healthy when the Application health customization is configured in argocd-cm.

## Impact

Later waves (wiring, policies) sync before earlier addons and their CRDs are ready, causing failed syncs and retries.

## References

- <https://argo-cd.readthedocs.io/en/stable/operator-manual/health/#argocd-app>
- <https://argo-cd.readthedocs.io/en/stable/user-guide/sync-waves/>
