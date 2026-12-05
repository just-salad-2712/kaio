---
title: "Volume in another zone"
rule: storage.volume-node-affinity-conflict
---

## Cause

The scheduler cannot place a pod because a volume it uses is pinned to a zone (PV nodeAffinity) where the pod may not run, or where no node exists. Zonal volumes such as EBS cannot attach across zones.

## Impact

The pod stays Pending; for StatefulSets, the replica never comes back after a node or zone change.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#node-affinity>
- <https://kubernetes.io/docs/concepts/storage/storage-classes/#volume-binding-mode>
