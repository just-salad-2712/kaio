---
title: "defaultIssuer not used"
rule: cert-manager.default-issuer-unused
---

## Cause

spec.addons.cert-manager.defaultIssuer names an issuer, but no Certificate references it.

## Impact

No direct impact; it often means applications still reference an older issuer, or the default was configured but never adopted.

## References

- <https://cert-manager.io/docs/usage/ingress/>
