---
title: "Volume expansion disabled"
rule: storage.expansion-disabled
---

## Cause

PVCs on a StorageClass without allowVolumeExpansion are more than 80% full.

## Impact

They cannot be grown in place, neither by hand nor by autoscale.

## References

- <https://kubernetes.io/docs/concepts/storage/storage-classes/#allow-volume-expansion>
