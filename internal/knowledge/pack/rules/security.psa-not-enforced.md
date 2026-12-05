---
title: "Pod Security Admission not enforced"
rule: security.psa-not-enforced
---

## Cause

The namespace has no pod-security.kubernetes.io/enforce label.

## Impact

Any pod spec is admitted, including privileged pods and host namespaces.

## References

- <https://kubernetes.io/docs/concepts/security/pod-security-admission/>
