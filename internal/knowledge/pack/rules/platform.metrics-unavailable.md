---
title: "Metrics unavailable"
rule: platform.metrics-unavailable
---

## Cause

Doctor could not query Prometheus: the monitoring addon is disabled, Prometheus is not running, the reader identity lacks the kaio-reader-metrics Role, or an external URL is unreachable. Rules that need metrics are reported together in this one finding instead of guessing.

## Impact

Disk usage, target health and rightsizing checks did not run; their problems are not reported.

## References

- <https://prometheus-operator.dev/docs/getting-started/introduction/>
