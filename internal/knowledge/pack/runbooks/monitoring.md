---
title: "Runbook: monitoring"
addon: monitoring
---

## Targets down

1. In Prometheus (Status → Targets), or with `kaio doctor --addon monitoring`,
   find the down jobs and their error.
2. `connection refused`: the exporter does not listen on the Service port;
   check the pod and the ServiceMonitor's `port` name.
3. `context deadline exceeded`: a NetworkPolicy or firewall blocks the
   scrape; allow traffic from the Prometheus pods.
4. Control-plane jobs (etcd, scheduler, controller-manager) are expected to be
   down on managed control planes and kind; disable them in the monitoring
   values instead of ignoring the alert.

## Alerts reach nobody

Configure a receiver with an AlertmanagerConfig in the application's namespace
or in the Alertmanager configuration values. Reference credentials (webhook
URLs, API keys) from Secrets; never put them in kaio.yaml.

## Persistent storage

The production profile expects persistent volumes for Prometheus and
Alertmanager: set `spec.addons.monitoring.storage` (size and class) and run
`kaio apply`. Changing the volume size later needs a class with
`allowVolumeExpansion: true`.

## Querying through KAIO

`kaio doctor` reaches Prometheus through the API server service proxy with the
`kaio-reader-metrics` Role (`kaio rbac --role reader -f kaio.yaml`). With an
external Prometheus, set `spec.metrics.url` or `spec.metrics.serviceRef`.
