---
title: "Runbook: KEDA"
addon: keda
---

## A workload does not scale

1. `kubectl get scaledobject -n <ns>`: READY and ACTIVE columns.
2. `kubectl describe scaledobject -n <ns> <name>`: the Ready condition and
   KEDAScalerFailed events name the failing trigger.
3. KEDA creates one HPA per ScaledObject (`keda-hpa-<name>`). Delete any other
   HPA that targets the same workload.
4. Check the external metrics API: `kubectl get apiservice
   v1beta1.external.metrics.k8s.io` must be Available.

## Prometheus trigger errors

- The query must return one value: a scalar or a single-element vector. Wrap
  it in `sum(...)` if it returns several series.
- With KAIO's monitoring addon, the default server address is
  `http://prometheus-operated.<monitoring namespace>.svc:9090`.
- Test the query in the Prometheus UI before putting it into the trigger.

## Metrics API server unavailable

Check the `keda-operator-metrics-apiserver` pods and that the API server can
reach them (NetworkPolicies, the APIService's caBundle). When cert-manager
manages KEDA's certificates, the Certificate in the keda namespace must be
Ready.
