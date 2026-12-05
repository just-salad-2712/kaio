---
title: "No default StorageClass"
rule: storage.default-class-missing
---

## Cause

No StorageClass carries storageclass.kubernetes.io/is-default-class: "true".

## Impact

PVCs created without storageClassName stay Pending; many Helm charts rely on the default class.

## References

- <https://kubernetes.io/docs/tasks/administer-cluster/change-default-storage-class/>
