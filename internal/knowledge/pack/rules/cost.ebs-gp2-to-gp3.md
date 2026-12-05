---
title: "gp2 volumes that could be gp3"
rule: cost.ebs-gp2-to-gp3
---

## Cause

Volumes use the gp2 type. gp3 gives the same baseline (3,000 IOPS, 125 MiB/s) independent of size, at a lower price per GiB.

## Impact

Paying more for the same or lower performance.

## References

- <https://docs.aws.amazon.com/ebs/latest/userguide/general-purpose.html>
- <https://docs.aws.amazon.com/ebs/latest/userguide/requesting-ebs-volume-modifications.html>
