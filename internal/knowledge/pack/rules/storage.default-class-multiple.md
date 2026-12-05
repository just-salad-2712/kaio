---
title: "Several default StorageClasses"
rule: storage.default-class-multiple
---

## Cause

More than one StorageClass is marked default. Kubernetes then uses the most recently created one for new claims.

## Impact

New PVCs may land on an unexpected class (performance, encryption, cost).

## References

- <https://kubernetes.io/docs/tasks/administer-cluster/change-default-storage-class/>
