---
title: "Runbook: change EBS volume type or performance online"
---

## When

`cost.ebs-gp2-to-gp3` or `cost.ebs-gp3-overprovisioned` recommends a change.
EBS Elastic Volumes modifies type, IOPS and throughput while the volume stays
attached; no data is moved.

## Steps

1. Change the StorageClass for new volumes: `type: gp3`, and `iops` /
   `throughput` as recommended. With KAIO, edit
   `spec.addons.storage.classes` and run `kaio apply`.
2. Modify existing volumes, either with the AWS CLI
   (`aws ec2 modify-volume --volume-id <id> --volume-type gp3`) or, with
   Kubernetes 1.34+ and the EBS CSI driver, with a VolumeAttributesClass
   referenced from the PVC.
3. Watch the modification state until `optimizing` or `completed`.

## Notes

- One modification per volume every 6 hours.
- gp3's baseline is 3,000 IOPS and 125 MiB/s regardless of size; gp2 volumes
  smaller than 1 TiB get less, so gp3 is never slower at baseline.
