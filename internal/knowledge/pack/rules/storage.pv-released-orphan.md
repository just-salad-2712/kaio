---
title: "Released PersistentVolume"
rule: storage.pv-released-orphan
---

## Cause

A PV with reclaim policy Retain has been Released (its claim was deleted) for more than a day. Kubernetes keeps the volume and its data and will not bind it to a new claim automatically.

## Impact

The storage is still provisioned and billed; it may also hold data that should be backed up or wiped.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#retain>
