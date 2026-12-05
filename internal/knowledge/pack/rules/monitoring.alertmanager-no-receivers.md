---
title: "Alertmanager without receivers"
rule: monitoring.alertmanager-no-receivers
---

## Cause

Alertmanager has no configured notification integration (email, chat, paging).

## Impact

Alerts fire but reach nobody.

## References

- <https://prometheus.io/docs/alerting/latest/configuration/>
- <https://prometheus-operator.dev/docs/user-guides/alerting/>
