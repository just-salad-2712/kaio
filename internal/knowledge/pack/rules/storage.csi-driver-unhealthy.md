---
title: "CSI driver unhealthy"
rule: storage.csi-driver-unhealthy
---

## Cause

Controller or node pods of a CSI driver are not ready. The controller provisions and attaches volumes; the node plugin mounts them on each node.

## Impact

New volumes are not provisioned, and pods with volumes cannot start on nodes without a ready node plugin.

## References

- <https://kubernetes.io/docs/concepts/storage/volumes/#csi>
