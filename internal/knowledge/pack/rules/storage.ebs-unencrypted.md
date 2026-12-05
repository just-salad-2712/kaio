---
title: "Unencrypted EBS volumes"
rule: storage.ebs-unencrypted
---

## Cause

An EBS StorageClass does not set parameters.encrypted, and the account does not enforce encryption by default.

## Impact

Data at rest, snapshots and volumes created from them are not encrypted.

## References

- <https://docs.aws.amazon.com/ebs/latest/userguide/ebs-encryption.html>
- <https://github.com/kubernetes-sigs/aws-ebs-csi-driver/blob/master/docs/parameters.md>
