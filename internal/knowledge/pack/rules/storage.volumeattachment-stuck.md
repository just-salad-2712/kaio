---
title: "Volume attach or detach stuck"
rule: storage.volumeattachment-stuck
---

## Cause

A VolumeAttachment has neither attached nor detached for more than 10 minutes. The CSI controller reports the error: often the cloud volume is still attached to another (possibly terminated) instance.

## Impact

Pods that need the volume cannot start on the new node.

## References

- <https://kubernetes.io/docs/concepts/storage/volumes/#csi>
