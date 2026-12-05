---
title: "Runbook: Kyverno"
addon: kyverno
---

## Reading policy reports

`kubectl get policyreports -A` and `kubectl get clusterpolicyreports` list
results per resource. `kaio doctor --addon kyverno` groups failures by policy
and names the resources.

KAIO installs the upstream Pod Security policies (`baseline` by default) in
Audit mode: violations are reported, not blocked. Move to Enforce with
`spec.addons.kyverno.podSecurity.mode: Enforce` after the reports are clean.

## Exceptions

For workloads that legitimately need an exception (node agents, CSI node
plugins), create a PolicyException scoped to the namespace and the rule, with a
reason in its annotations. Avoid disabling a policy for everyone.

## Policy not Ready

`kubectl describe clusterpolicy <name>` shows why Kyverno could not load the
policy: an invalid expression, a kind the cluster does not serve, or missing
permissions for generate and mutate-existing rules (grant them to Kyverno's
background controller through aggregated ClusterRoles).

## Admission availability

In production run three admission controller replicas. With
`failurePolicy: Fail` an unavailable admission controller blocks matching API
requests; with `Ignore` it lets them through unchecked.
