---
title: "PVC almost full"
rule: storage.pvc-near-full
---

## Cause

kubelet volume statistics show the PVC more than 80% full.

## Impact

A full volume makes databases and queues fail writes or crash.

## References

- <https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims>
