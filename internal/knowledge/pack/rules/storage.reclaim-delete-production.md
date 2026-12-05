---
title: "Production data with reclaim policy Delete"
rule: storage.reclaim-delete-production
---

## Cause

In the production profile, a StorageClass with bound claims has reclaimPolicy Delete.

## Impact

Deleting a PVC, for example by uninstalling a chart, deletes the volume and its data immediately.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#reclaiming>
