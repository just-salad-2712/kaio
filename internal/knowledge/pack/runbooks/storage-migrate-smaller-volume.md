---
title: "Runbook: move data to a smaller volume"
---

## When

`cost.pvc-oversized` recommends a smaller size. Kubernetes cannot shrink a
volume in place, so the data must be copied.

## Steps

1. Agree on a maintenance window: the workload stops writing during the copy.
2. Create a new PVC of the recommended size on the same class.
3. Scale the workload to zero.
4. Copy the data with a one-off pod that mounts both PVCs
   (`rsync -aHAX /old/ /new/` or `cp -a`), and verify the copy.
5. Point the workload at the new PVC. For a StatefulSet's volumeClaimTemplate,
   recreate the StatefulSet (`kubectl delete sts --cascade=orphan`) with the
   new size, keeping the claim names.
6. Start the workload and verify it.
7. Keep the old PVC until a backup cycle has passed, then delete it.

## Notes

Databases usually offer a better path (replica on a smaller volume, then
fail-over). KAIO only recommends; it never moves or deletes data.
