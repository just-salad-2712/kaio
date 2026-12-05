---
title: "RBAC wildcard"
rule: security.rbac-wildcard
---

## Cause

A Role or ClusterRole uses "*" for verbs or resources.

## Impact

The subject can do far more than intended, including on resources added later, such as Secrets or new CRDs.

## References

- <https://kubernetes.io/docs/concepts/security/rbac-good-practices/>
