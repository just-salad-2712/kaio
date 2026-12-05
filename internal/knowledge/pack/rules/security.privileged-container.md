---
title: "Privileged container"
rule: security.privileged-container
---

## Cause

A container runs with privileged: true outside kube-system.

## Impact

A privileged container has full access to the node; escaping the container is trivial.

## References

- <https://kubernetes.io/docs/concepts/security/pod-security-standards/>
