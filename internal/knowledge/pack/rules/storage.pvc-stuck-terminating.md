---
title: "PVC stuck terminating"
rule: storage.pvc-stuck-terminating
---

## Cause

A PVC was deleted more than 10 minutes ago but still exists. The kubernetes.io/pvc-protection finalizer keeps a claim while a pod uses it; other finalizers can also hold it.

## Impact

The claim and its volume stay; a new claim with the same name cannot be created.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#storage-object-in-use-protection>
