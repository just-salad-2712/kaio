---
title: "Addon image not pinned by digest"
rule: platform.image-not-pinned
---

## Cause

A workload labelled kaio.io/platform runs an image referenced by tag. KAIO renders every addon image with a digest, so the workload was changed outside KAIO (kubectl edit, helm upgrade, a mutating webhook).

## Impact

A tag can be moved to different content; the cluster no longer runs what KAIO verified, and supply-chain checks no longer apply.

## References

- <https://kubernetes.io/docs/concepts/containers/images/#image-names>
