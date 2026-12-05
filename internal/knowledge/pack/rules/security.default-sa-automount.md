---
title: "Default ServiceAccount token mounted"
rule: security.default-sa-automount
---

## Cause

Pods run as the namespace's default ServiceAccount and mount its token.

## Impact

Any permission later granted to the default ServiceAccount is available to every such pod, and the token is exposed to code that does not need it.

## References

- <https://kubernetes.io/docs/tasks/configure-pod-container/configure-service-account/>
