---
title: "HPA conflicts with a ScaledObject"
rule: keda.hpa-conflict
---

## Cause

A HorizontalPodAutoscaler that KEDA did not create targets the same workload as a ScaledObject. KEDA manages its own HPA for each ScaledObject.

## Impact

Two controllers set the replica count; the workload flaps between their decisions.

## References

- <https://keda.sh/docs/latest/concepts/scaling-deployments/>
