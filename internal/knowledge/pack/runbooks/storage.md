---
title: "Runbook: storage"
addon: storage
---

## A PVC stays Pending

1. `kubectl describe pvc -n <ns> <name>`: the events name the cause.
2. The StorageClass must exist and its provisioner must run
   (`kubectl get csidrivers`, the CSI controller pods).
3. `WaitForFirstConsumer` classes bind only when a pod using the PVC is
   scheduled; that is expected.
4. A ResourceQuota on `requests.storage` or per-class quotas can block it.

## A pod is Pending with "volume node affinity conflict"

Zonal volumes (EBS) attach only to nodes in their zone. Run the pod in the
volume's zone, or move the data with a snapshot restored in the other zone.
Use `WaitForFirstConsumer` classes so new volumes are created where the pod
is scheduled.

## Released volumes

A Released PV keeps its data and is still billed. Back up what is needed, then
delete the PV and, with reclaim policy Retain, the cloud volume. KAIO never
deletes volumes.

## Growing volumes

With the class's `allowVolumeExpansion: true`, edit the PVC's
`spec.resources.requests.storage`; filesystems grow online on most CSI drivers.
For autoscale, the class must be in `spec.addons.storage.autoscale.classes`
and the PVC needs `resize.topolvm.io/storage_limit`.

## Default StorageClass

Exactly one class should carry `storageclass.kubernetes.io/is-default-class:
"true"`. KAIO marks only its own classes; remove the annotation from foreign
classes yourself.
