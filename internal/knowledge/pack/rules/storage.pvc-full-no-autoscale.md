---
title: "PVC full and not autoscaled"
rule: storage.pvc-full-no-autoscale
---

## Cause

The PVC is more than 90% full and pvc-autoresizer will not grow it: its class is not in autoscale.classes, it has no storage_limit annotation, or its class does not allow expansion.

## Impact

Writes will fail soon.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims>
- <https://github.com/topolvm/pvc-autoresizer>
