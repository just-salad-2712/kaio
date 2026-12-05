---
title: "Addon drift since the last apply"
rule: platform.addon-drift
---

## Cause

The cluster no longer matches the installation record of the last `kaio apply`: a wiring object KAIO created (ServiceMonitor, PrometheusRule, issuer) was deleted, or an addon's workloads carry a chart version other than the recorded one, which means someone ran `helm upgrade` outside KAIO.

## Impact

Monitoring, alerts or issuers that KAIO wired up may be missing, and plans are computed against a state that is no longer true.
