---
title: "PVC autoscale at its limit"
rule: storage.autoscale-at-limit
---

## Cause

The PVC reached the size in its resize.topolvm.io/storage_limit annotation; pvc-autoresizer does not grow it further.

## Impact

The volume fills up like a non-autoscaled one.

## References

- <https://github.com/topolvm/pvc-autoresizer>
