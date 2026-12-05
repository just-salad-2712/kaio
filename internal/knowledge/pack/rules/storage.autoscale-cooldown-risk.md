---
title: "Autoscale cannot keep up with growth"
rule: storage.autoscale-cooldown-risk
---

## Cause

EBS allows one modification per volume every 6 hours. The PVC's growth over 6 hours exceeds one resize step (resize.topolvm.io/increase).

## Impact

After one resize the volume can fill up before the next modification is allowed.

## References

- <https://docs.aws.amazon.com/ebs/latest/userguide/modify-volume-requirements.html>
