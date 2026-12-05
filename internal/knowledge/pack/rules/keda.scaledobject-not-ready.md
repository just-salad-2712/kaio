---
title: "ScaledObject not Ready"
rule: keda.scaledobject-not-ready
---

## Cause

KEDA could not set up scaling for the ScaledObject: the scale target does not exist, a TriggerAuthentication is missing, or a trigger source cannot be reached. The Ready condition holds KEDA's reason.

## Impact

The workload does not scale: it stays at its current replica count (or at zero) whatever the load.

## References

- <https://keda.sh/docs/latest/concepts/scaling-deployments/>
- <https://keda.sh/docs/latest/troubleshooting/>
