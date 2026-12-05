---
title: "Kyverno admission controller has one replica"
rule: kyverno.admission-single-replica
---

## Cause

The production profile expects the admission controller to run highly available, but it runs one replica.

## Impact

While the single pod restarts, admission requests either fail (failurePolicy Fail) and block deployments, or skip policy checks (Ignore).

## References

- <https://kyverno.io/docs/installation/methods/#high-availability>
