---
title: "gp3 volumes with unused IOPS or throughput"
rule: cost.ebs-gp3-overprovisioned
---

## Cause

gp3 volumes are provisioned above the baseline IOPS or throughput, while their p99 usage over the window stays below the baseline.

## Impact

Provisioned performance above the baseline is billed separately.

## References

- <https://docs.aws.amazon.com/ebs/latest/userguide/general-purpose.html>
