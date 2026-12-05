---
title: "Kubernetes version outside the supported range"
rule: platform.version-incompatible
---

## Cause

The cluster's Kubernetes minor version is outside the range in KAIO's compatibility matrix, either for KAIO itself or for the installed version of an addon.

## Impact

Untested combinations: CRDs, webhooks or APIs the addon relies on may be missing or removed, and upgrades may fail.

## References

- <https://kubernetes.io/docs/releases/version-skew-policy/>
