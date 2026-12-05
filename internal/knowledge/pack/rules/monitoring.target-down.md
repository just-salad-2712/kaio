---
title: "Scrape targets down"
rule: monitoring.target-down
---

## Cause

Prometheus reports up == 0 for the listed targets: the exporter is not running, the Service port or path is wrong, a NetworkPolicy blocks the scrape, or TLS fails.

## Impact

Alerts based on those targets never fire and dashboards show gaps; problems in the affected component go unnoticed.

## References

- <https://prometheus-operator.dev/docs/user-guides/getting-started/>
- <https://prometheus.io/docs/concepts/jobs_instances/>
