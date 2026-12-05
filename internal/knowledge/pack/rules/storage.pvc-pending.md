---
title: "PVC Pending"
rule: storage.pvc-pending
---

## Cause

A PersistentVolumeClaim has not been bound for more than 5 minutes: its StorageClass does not exist, the provisioner is not running, a ResourceQuota blocks it, or the zone has no capacity. Classes with volumeBindingMode WaitForFirstConsumer only bind once a pod uses the claim, which is expected.

## Impact

Pods that use the claim cannot start.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/>
- <https://kubernetes.io/docs/concepts/storage/storage-classes/>
