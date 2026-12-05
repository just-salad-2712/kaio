---
title: "KEDA Prometheus trigger failing"
rule: keda.trigger-query-error
---

## Cause

A Prometheus trigger's query fails: the PromQL does not parse, returns more than one series, or serverAddress is unreachable. KEDA marks the trigger Failing and emits KEDAScalerFailed events.

## Impact

The ScaledObject scales on stale or missing data; with fallback configured it uses the fallback replica count.

## References

- <https://keda.sh/docs/latest/scalers/prometheus/>
- <https://prometheus.io/docs/prometheus/latest/querying/basics/>
