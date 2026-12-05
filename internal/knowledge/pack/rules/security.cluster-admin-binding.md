---
title: "cluster-admin bound to a non-admin subject"
rule: security.cluster-admin-binding
---

## Cause

A ClusterRoleBinding grants cluster-admin to a user, group or ServiceAccount other than the built-in administrator groups.

## Impact

Compromise of that identity is compromise of the whole cluster.

## References

- <https://kubernetes.io/docs/concepts/security/rbac-good-practices/>
