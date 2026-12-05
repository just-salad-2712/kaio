---
title: "Monitoring data on ephemeral storage"
rule: monitoring.storage-ephemeral
---

## Cause

In the production profile, Prometheus or Alertmanager keeps its data in an emptyDir.

## Impact

A pod restart or reschedule loses metrics history and Alertmanager silences and notification state.

## References

- <https://prometheus-operator.dev/docs/platform/storage/>
