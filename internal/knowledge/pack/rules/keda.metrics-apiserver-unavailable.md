---
title: "KEDA metrics API server unavailable"
rule: keda.metrics-apiserver-unavailable
---

## Cause

The APIService for external.metrics.k8s.io, served by KEDA's metrics API server, is not Available. The HPA controller reads external metrics through it.

## Impact

HPAs created by KEDA cannot read metrics: workloads scale between zero and one replica (activation) but no further.

## References

- <https://keda.sh/docs/latest/operate/metrics-server/>
- <https://kubernetes.io/docs/tasks/extend-kubernetes/configure-aggregation-layer/>
